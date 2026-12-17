import { afterEach, describe, expect, it, vi } from 'vitest';
import {
  HelperClient,
  HelperError,
  parseHelperApiError,
  type PreflightResult,
  type RelocationJobSummary,
} from '../../src/services/helper';
import { deriveHelperBaseUrl } from '../../src/services/config';
import {
  formatRelocationWarning,
  groupPreflightItems,
  isActivePhase,
  isCancellablePhase,
  summarizeRelocationBatches,
} from '../../src/domain/relocation';
import { en, zh } from '../../src/i18n/messages';

const jsonResponse = (body: unknown, status = 200) =>
  new Response(JSON.stringify(body), {
    status,
    headers: { 'Content-Type': 'application/json' },
  });

const validHealth = { service: 'twui-helper', version: '1.0.0', api: 1 };
const validStatus = {
  ...validHealth,
  enabled: true,
  limit_mbps: 0,
  delete_source_default: true,
  roots: [{ path: '/srv/twui-a', status: 'ok' }],
  active_jobs: 0,
  attention_jobs: 0,
};

afterEach(() => {
  vi.useRealTimers();
  vi.restoreAllMocks();
});

describe('deriveHelperBaseUrl', () => {
  it('derives same-origin /transmission/helper/v1 and returns null for cross-origin RPC', () => {
    expect(
      deriveHelperBaseUrl(
        'http://nas.local:9091/transmission/rpc',
        'http://nas.local:9091',
        'http://nas.local:9091/transmission/web/',
      ),
    ).toBe('http://nas.local:9091/transmission/helper/v1');
    expect(
      deriveHelperBaseUrl('../rpc', 'http://127.0.0.1:4173', 'http://127.0.0.1:4173/index.html'),
    ).toBe('http://127.0.0.1:4173/transmission/helper/v1');
    expect(
      deriveHelperBaseUrl(
        'http://other-host:9091/transmission/rpc',
        'http://nas.local:9091',
        'http://nas.local:9091/transmission/web/',
      ),
    ).toBeNull();
    expect(
      deriveHelperBaseUrl(
        'http://user:pass@nas.local:9091/transmission/rpc',
        'http://nas.local:9091',
      ),
    ).toBeNull();
  });
});

describe('parseHelperApiError', () => {
  it('parses structured helper error responses and rejects invalid payloads', () => {
    expect(
      parseHelperApiError(
        JSON.stringify({ error: { code: 'cannot_cancel', message: 'too late' } }),
      ),
    ).toEqual({ code: 'cannot_cancel', message: 'too late' });
    expect(parseHelperApiError('<html>502 Bad Gateway</html>')).toBeNull();
    expect(parseHelperApiError(JSON.stringify({ message: 'plain' }))).toBeNull();
    expect(parseHelperApiError('')).toBeNull();
  });
});

describe('HelperClient probe states and transport contract', () => {
  it.each([404, 502])('maps HTTP %s on /health to absent', async (status) => {
    const transport = vi.fn<typeof fetch>(async () => new Response('missing', { status }));
    const client = new HelperClient('/transmission/helper/v1', () => 'Basic abc', transport);
    const result = await client.probe();
    expect(result.state).toBe('absent');
    expect(transport).toHaveBeenCalledTimes(1);
    expect(transport.mock.calls[0][1]?.credentials).toBe('omit');
    expect(
      (transport.mock.calls[0][1]?.headers as Record<string, string>)?.Authorization,
    ).toBeUndefined();
  });

  it('maps non-JSON 200 HTML fallback on /health to absent', async () => {
    const transport = vi.fn(async () => new Response('<!doctype html>', { status: 200 }));
    const client = new HelperClient('/transmission/helper/v1', () => '', transport);
    expect((await client.probe()).state).toBe('absent');
  });

  it.each([503, 504])('maps HTTP %s on /health to offline', async (status) => {
    const transport = vi.fn(async () => new Response('busy', { status }));
    const client = new HelperClient('/transmission/helper/v1', () => 'Basic abc', transport);
    expect((await client.probe()).state).toBe('offline');
  });

  it('maps network error and timeout on /health to offline', async () => {
    const netTransport = vi.fn(async () => {
      throw new TypeError('Failed to fetch');
    });
    const netClient = new HelperClient('/transmission/helper/v1', () => '', netTransport);
    expect((await netClient.probe()).state).toBe('offline');

    vi.useFakeTimers();
    const hangTransport = vi.fn(
      (_url: string | URL | Request, init?: RequestInit) =>
        new Promise<Response>((_resolve, reject) => {
          init?.signal?.addEventListener('abort', () =>
            reject(new DOMException('aborted', 'AbortError')),
          );
        }),
    );
    const timeoutClient = new HelperClient(
      '/transmission/helper/v1',
      () => '',
      hangTransport,
      5000,
    );
    const pending = timeoutClient.probe();
    await vi.advanceTimersByTimeAsync(5001);
    expect((await pending).state).toBe('offline');
  });

  it('maps incompatible API version or service name without calling /status', async () => {
    for (const payload of [
      { service: 'twui-helper', version: '2.0.0', api: 2 },
      { service: 'other-service', version: '1.0.0', api: 1 },
    ]) {
      const transport = vi.fn(async () => jsonResponse(payload));
      const client = new HelperClient('/transmission/helper/v1', () => 'Basic abc', transport);
      const res = await client.probe();
      expect(res.state).toBe('incompatible');
      expect(transport).toHaveBeenCalledTimes(1);
    }
  });

  it('maps 401 on /status to unauthorized and passes Authorization header', async () => {
    const transport = vi
      .fn()
      .mockResolvedValueOnce(jsonResponse(validHealth))
      .mockResolvedValueOnce(
        jsonResponse({ error: { code: 'unauthorized', message: 'bad creds' } }, 401),
      );
    const client = new HelperClient(
      '/transmission/helper/v1',
      () => 'Basic dXNlcjpwYXNz',
      transport,
    );
    const res = await client.probe();
    expect(res.state).toBe('unauthorized');
    expect(res.error).toBe('bad creds');
    expect(transport).toHaveBeenCalledTimes(2);
    expect(
      (transport.mock.calls[0][1]?.headers as Record<string, string>)?.Authorization,
    ).toBeUndefined();
    expect((transport.mock.calls[1][1]?.headers as Record<string, string>)?.Authorization).toBe(
      'Basic dXNlcjpwYXNz',
    );
    expect(transport.mock.calls[1][1]?.credentials).toBe('omit');
  });

  it('maps enabled=false to disabled and enabled=true to ready', async () => {
    const disabledTransport = vi
      .fn()
      .mockResolvedValueOnce(jsonResponse(validHealth))
      .mockResolvedValueOnce(jsonResponse({ ...validStatus, enabled: false }));
    const disabledClient = new HelperClient(
      '/transmission/helper/v1',
      () => 'Basic a',
      disabledTransport,
    );
    const disabledRes = await disabledClient.probe();
    expect(disabledRes.state).toBe('disabled');
    expect(disabledRes.status?.enabled).toBe(false);

    const readyTransport = vi
      .fn()
      .mockResolvedValueOnce(jsonResponse(validHealth))
      .mockResolvedValueOnce(jsonResponse(validStatus));
    const readyClient = new HelperClient(
      '/transmission/helper/v1',
      () => 'Basic a',
      readyTransport,
    );
    const readyRes = await readyClient.probe();
    expect(readyRes.state).toBe('ready');
    expect(readyRes.status?.version).toBe('1.0.0');
  });

  it('covers settings, preflight, submit, list, get, cancel, error parsing, and 5s timeout', async () => {
    const calls: {
      url: string;
      method?: string;
      headers?: Record<string, string>;
      body?: string;
    }[] = [];
    const transport = vi.fn(async (input: string | URL | Request, init?: RequestInit) => {
      const url = String(input);
      calls.push({
        url,
        method: init?.method,
        headers: init?.headers as Record<string, string>,
        body: typeof init?.body === 'string' ? init.body : undefined,
      });
      if (url.endsWith('/settings'))
        return jsonResponse({ enabled: true, limit_mbps: 25, delete_source_default: false });
      if (url.endsWith('/relocations/preflight'))
        return jsonResponse({
          target: '/srv/twui-b',
          total_bytes: 100,
          helper_bytes: 100,
          summary: { total: 1, helper: 1, native_same_fs: 0, unsupported: 0, helper_bytes: 100 },
          items: [{ hash: 'a'.repeat(40), name: 'A', route: 'helper', bytes: 100 }],
        });
      if (url.endsWith('/relocations') && init?.method === 'POST')
        return jsonResponse({ batch_id: 'b1', request_id: 'req-1', jobs: [] }, 202);
      if (url.includes('/relocations?state=active')) return jsonResponse({ jobs: [] });
      if (url.includes('/relocations?state=attention'))
        return jsonResponse({
          jobs: [
            {
              id: 'job-err',
              hash: 'b'.repeat(40),
              name: 'Err',
              source_dir: '/a',
              target_dir: '/b',
              verify: false,
              delete_source: false,
              phase: 'failed',
              error: 'disk full',
              total_bytes: 10,
              copied_bytes: 0,
              created_at: '2026-01-01T00:00:00Z',
              updated_at: '2026-01-01T00:01:00Z',
            },
          ],
        });
      if (url.includes('/relocations/batches'))
        return jsonResponse({
          batches: [
            {
              batch_id: 'b-done',
              target_dir: '/srv/twui-b',
              created_at: '2026-01-01T00:00:00Z',
              finished_at: '2026-01-01T00:05:00Z',
              total_bytes: 100,
              counts: {
                done: 1,
                done_with_warnings: 0,
                failed: 0,
                cancelled: 0,
                needs_review: 0,
              },
              jobs: [],
            },
          ],
          next_before: 'cursor-1',
        });
      if (url.endsWith('/relocations/job-err/ack') && init?.method === 'POST')
        return jsonResponse({
          id: 'job-err',
          phase: 'failed',
          acknowledged_at: '2026-01-01T00:10:00Z',
        });
      if (url.endsWith('/relocations/clear') && init?.method === 'POST')
        return jsonResponse({ removed: 3 });
      if (url.endsWith('/relocations/job-1') && init?.method === 'GET')
        return jsonResponse({ id: 'job-1', phase: 'copying', events: [] });
      if (url.endsWith('/relocations/job-1/cancel'))
        return jsonResponse(
          { error: { code: 'cannot_cancel', message: 'already switching' } },
          409,
        );
      return jsonResponse({}, 404);
    });

    const client = new HelperClient(
      '/transmission/helper/v1',
      () => 'Basic dGVzdDp0ZXN0',
      transport,
    );
    const st = await client.updateSettings({ limit_mbps: 25, delete_source_default: false });
    expect(st.limit_mbps).toBe(25);
    const pf = await client.preflight(['a'.repeat(40)], '/srv/twui-b');
    expect(pf.summary.helper).toBe(1);
    const batch = await client.submit({
      hashes: ['a'.repeat(40)],
      target: '/srv/twui-b',
      verify: true,
      delete_source: true,
      request_id: 'req-1',
    });
    expect(batch.batch_id).toBe('b1');
    expect(await client.listActive()).toEqual([]);
    const attention = await client.listAttention();
    expect(attention).toHaveLength(1);
    expect(attention[0].id).toBe('job-err');
    const batches = await client.listBatches(20, 'prev-cursor');
    expect(batches.batches).toHaveLength(1);
    expect(batches.next_before).toBe('cursor-1');
    expect(calls.at(-1)?.url).toContain('/relocations/batches?limit=20&before=prev-cursor');
    const acked = await client.ackJob('job-err');
    expect(acked.acknowledged_at).toBe('2026-01-01T00:10:00Z');
    const cleared = await client.clearFinished();
    expect(cleared).toEqual({ removed: 3 });
    const detail = await client.get('job-1');
    expect(detail.id).toBe('job-1');
    await expect(client.cancel('job-1')).rejects.toMatchObject({
      name: 'HelperError',
      kind: 'api',
      status: 409,
      code: 'cannot_cancel',
      message: 'already switching',
    });

    // Every authenticated call forwards Authorization and POST/PUT uses application/json.
    for (const c of calls) {
      expect(c.headers?.Authorization).toBe('Basic dGVzdDp0ZXN0');
      if (c.method === 'POST' || c.method === 'PUT') {
        expect(c.headers?.['Content-Type']).toBe('application/json');
      }
    }

    vi.useFakeTimers();
    const slowClient = new HelperClient(
      '/transmission/helper/v1',
      () => 'Basic dGVzdDp0ZXN0',
      (_url, init) =>
        new Promise((_resolve, reject) => {
          init?.signal?.addEventListener('abort', () => reject(new Error('abort')));
        }),
    );
    const req = expect(slowClient.status()).rejects.toBeInstanceOf(HelperError);
    await vi.advanceTimersByTimeAsync(5000);
    await req;
  });
});

describe('HelperClient heavy request timeout', () => {
  afterEach(() => {
    vi.useRealTimers();
  });
  it('gives preflight and submit 30s instead of the 5s read timeout', async () => {
    vi.useFakeTimers();
    const hang = (_url: string | URL | Request, init?: RequestInit) =>
      new Promise<Response>((_resolve, reject) => {
        init?.signal?.addEventListener('abort', () => reject(new Error('abort')));
      });
    const client = new HelperClient('/transmission/helper/v1', () => '', hang);
    for (const call of [
      () => client.preflight(['a'.repeat(40)], '/volume1/x'),
      () => client.submit({ hashes: ['a'.repeat(40)], target: '/volume1/x', verify: false }),
    ]) {
      let settled = false;
      const pending = call().catch((e: unknown) => {
        settled = true;
        return e;
      });
      await vi.advanceTimersByTimeAsync(5001);
      expect(settled).toBe(false);
      await vi.advanceTimersByTimeAsync(25000);
      const err = await pending;
      expect(err).toBeInstanceOf(HelperError);
      expect((err as HelperError).kind).toBe('timeout');
    }
  });
});

describe('relocation domain grouping and batch summaries', () => {
  it('groups preflight items by route and aggregates unsupported reasons and bytes', () => {
    const pf: PreflightResult = {
      target: '/srv/twui-b',
      target_free_bytes: 5000,
      total_bytes: 1600,
      helper_bytes: 1000,
      summary: { total: 5, helper: 2, native_same_fs: 1, unsupported: 2, helper_bytes: 1000 },
      items: [
        { hash: '1'.repeat(40), name: 'H1', route: 'helper', bytes: 400 },
        { hash: '2'.repeat(40), name: 'H2', route: 'helper', bytes: 600 },
        { hash: '3'.repeat(40), name: 'S1', route: 'native_same_fs', bytes: 300 },
        {
          hash: '4'.repeat(40),
          name: 'U1',
          route: 'unsupported',
          reason: 'incomplete',
          bytes: 200,
        },
        {
          hash: '5'.repeat(40),
          name: 'U2',
          route: 'unsupported',
          reason: 'incomplete',
          bytes: 100,
        },
      ],
    };
    const grouped = groupPreflightItems(pf);
    expect(grouped.helper).toHaveLength(2);
    expect(grouped.helperBytes).toBe(1000);
    expect(grouped.nativeSameFs).toHaveLength(1);
    expect(grouped.nativeSameFsBytes).toBe(300);
    expect(grouped.unsupported).toHaveLength(2);
    expect(grouped.unsupportedBytes).toBe(300);
    expect(grouped.unsupportedByReason).toHaveLength(1);
    expect(grouped.unsupportedByReason[0]).toMatchObject({
      reason: 'incomplete',
      count: 2,
      bytes: 300,
    });
  });

  it('distinguishes active, terminal, cancellable phases and computes batch progress', () => {
    expect(isActivePhase('copying')).toBe(true);
    expect(isActivePhase('switching')).toBe(true);
    expect(isActivePhase('done')).toBe(false);
    expect(isActivePhase('needs_review')).toBe(false);
    expect(isCancellablePhase('queued')).toBe(true);
    expect(isCancellablePhase('preflight')).toBe(true);
    expect(isCancellablePhase('copying')).toBe(true);
    expect(isCancellablePhase('publishing')).toBe(false);
    expect(isCancellablePhase('switching')).toBe(false);

    const base: Omit<RelocationJobSummary, 'id' | 'phase' | 'copied_bytes'> = {
      batch_id: 'b1',
      hash: 'a'.repeat(40),
      name: 'Job',
      source_dir: '/a',
      target_dir: '/b',
      verify: false,
      delete_source: true,
      total_bytes: 1000,
      created_at: '2026-01-01T00:00:00Z',
      updated_at: '2026-01-01T00:00:00Z',
    };
    const batches = summarizeRelocationBatches([
      { ...base, id: 'j1', phase: 'done', copied_bytes: 1000 },
      { ...base, id: 'j2', phase: 'copying', copied_bytes: 500 },
      { ...base, id: 'j3', phase: 'queued', copied_bytes: 0 },
    ]);
    expect(batches).toHaveLength(1);
    expect(batches[0]).toMatchObject({
      totalCount: 3,
      activeCount: 2,
      doneCount: 1,
      totalBytes: 3000,
      copiedBytes: 1500,
      percent: 50,
    });
  });

  it('localizes only the known mtime target warning prefix and preserves raw text in title', () => {
    const rawMtime =
      'warning: cannot preserve mtime on target (chtimes /volumeUSB1/usbshare1-2/a.mkv: operation not permitted); continuing';
    expect(formatRelocationWarning(rawMtime, (key) => zh[key])).toEqual({
      text: '目标盘不支持保留文件修改时间（常见于 NTFS/USB），不影响数据完整性',
      title: rawMtime,
    });
    expect(formatRelocationWarning(rawMtime, (key) => en[key])).toEqual({
      text: en.relocationWarningMtimeNotPreserved,
      title: rawMtime,
    });

    for (const other of [
      'warning: source root unavailable during cleanup; source files left behind',
      'warning: failed to remove source file /volume1/a.mkv: permission denied',
      'could not remove leftover file',
      'copying -> publishing',
      'warning: cannot preserve mtime on target without parens',
    ]) {
      expect(formatRelocationWarning(other, (key) => zh[key])).toEqual({ text: other });
    }
  });
});
