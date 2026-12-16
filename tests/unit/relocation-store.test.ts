// @vitest-environment jsdom
import 'fake-indexeddb/auto';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { createPinia, setActivePinia } from 'pinia';
import { useAppStore } from '../../src/stores/app';
import type { RelocationJobSummary } from '../../src/services/helper';

vi.mock('../../src/i18n', () => ({ setLanguage: async () => {} }));

const jsonRes = (body: unknown, status = 200) =>
  new Response(JSON.stringify(body), {
    status,
    headers: { 'Content-Type': 'application/json' },
  });

let app: ReturnType<typeof useAppStore>;
let helperHealthCalls: number;
let helperStatusCalls: number;
let helperListCalls: number;
let helperJobsData: RelocationJobSummary[];
let helperEnabled: boolean;
let helperStatusCode: number;
let rpcCalls: { method: string; arguments: Record<string, any> }[];
let rpcRows: any[];
let rpcIntercept:
  ((body: any, init?: RequestInit) => Promise<Response> | Response | undefined) | undefined;

function setupFetchMock() {
  helperHealthCalls = 0;
  helperStatusCalls = 0;
  helperListCalls = 0;
  helperJobsData = [];
  helperEnabled = true;
  helperStatusCode = 200;
  rpcCalls = [];
  rpcRows = [
    { id: 1, hashString: '1'.repeat(40), name: 'Task 1', downloadDir: '/srv/twui-a', status: 6 },
    { id: 2, hashString: '2'.repeat(40), name: 'Task 2', downloadDir: '/srv/twui-a', status: 6 },
    { id: 3, hashString: '3'.repeat(40), name: 'Task 3', downloadDir: '/srv/twui-a', status: 6 },
    { id: 4, hashString: '4'.repeat(40), name: 'Task 4', downloadDir: '/srv/twui-a', status: 6 },
    { id: 5, hashString: '5'.repeat(40), name: 'Task 5', downloadDir: '/srv/twui-a', status: 6 },
  ];
  rpcIntercept = undefined;

  vi.stubGlobal(
    'fetch',
    vi.fn(async (input: string | URL | Request, init?: RequestInit) => {
      const url = String(input);
      if (url.includes('/transmission/helper/v1/health')) {
        helperHealthCalls++;
        if (helperStatusCode !== 200) return new Response('err', { status: helperStatusCode });
        return jsonRes({ service: 'twui-helper', version: '1.0.0', api: 1 });
      }
      if (url.includes('/transmission/helper/v1/status')) {
        helperStatusCalls++;
        if (helperStatusCode !== 200) return new Response('err', { status: helperStatusCode });
        return jsonRes({
          service: 'twui-helper',
          version: '1.0.0',
          api: 1,
          enabled: helperEnabled,
          limit_mbps: 0,
          delete_source_default: true,
          roots: [
            { path: '/srv/twui-a', status: 'ok' },
            { path: '/srv/twui-b', status: 'ok' },
          ],
          active_jobs: helperJobsData.filter((j) =>
            [
              'queued',
              'preflight',
              'copying',
              'publishing',
              'switching',
              'verifying',
              'starting',
              'cleaning',
            ].includes(j.phase),
          ).length,
        });
      }
      if (url.includes('/transmission/helper/v1/relocations')) {
        helperListCalls++;
        if (helperStatusCode !== 200) return new Response('err', { status: helperStatusCode });
        return jsonRes({ jobs: helperJobsData });
      }
      const body = JSON.parse(String(init?.body ?? '{}'));
      rpcCalls.push({ method: body.method, arguments: body.arguments });
      const intercepted = rpcIntercept?.(body, init);
      if (intercepted) return intercepted;
      if (body.method === 'session-get') {
        return jsonRes({
          result: 'success',
          tag: body.tag,
          arguments: { version: '4.1.5', 'rpc-version': 19, 'session-id': 's1' },
        });
      }
      if (body.method === 'torrent-get') {
        return jsonRes({
          result: 'success',
          tag: body.tag,
          arguments: { torrents: rpcRows },
        });
      }
      return jsonRes({ result: 'success', tag: body.tag, arguments: {} });
    }),
  );
}

beforeEach(() => {
  setActivePinia(createPinia());
  setupFetchMock();
  app = useAppStore();
});

afterEach(() => {
  app.dispose();
  vi.unstubAllGlobals();
  vi.useRealTimers();
  vi.restoreAllMocks();
});

describe('store helper timers, visibility, logout, and task locks', () => {
  it('probes on connect, re-probes every 60s when visible, pauses when hidden, and resumes immediately on visible', async () => {
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout', 'Date'] });
    let hidden = false;
    vi.spyOn(document, 'hidden', 'get').mockImplementation(() => hidden);

    await app.initialize({
      rpcUrl: `${location.origin}/transmission/rpc`,
      defaultLocale: 'en',
      refreshIntervalMs: 5000,
    });
    await app.updateUi({ autoRefresh: false });
    await vi.advanceTimersByTimeAsync(0);

    expect(app.helperState).toBe('ready');
    const initialHealth = helperHealthCalls;
    expect(initialHealth).toBe(1);

    await vi.advanceTimersByTimeAsync(59999);
    expect(helperHealthCalls).toBe(initialHealth);
    await vi.advanceTimersByTimeAsync(1);
    expect(helperHealthCalls).toBe(initialHealth + 1);

    // Hide page: 60s probe pauses.
    hidden = true;
    document.dispatchEvent(new Event('visibilitychange'));
    await vi.advanceTimersByTimeAsync(120000);
    expect(helperHealthCalls).toBe(initialHealth + 1);

    // Become visible again: immediately re-probes.
    hidden = false;
    document.dispatchEvent(new Event('visibilitychange'));
    await vi.advanceTimersByTimeAsync(0);
    expect(helperHealthCalls).toBe(initialHealth + 2);
  });

  it('polls every 2s when active jobs or panel open, 15s when hidden, stops when idle, and clears on logout', async () => {
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout', 'Date'] });
    let hidden = false;
    vi.spyOn(document, 'hidden', 'get').mockImplementation(() => hidden);

    await app.initialize({
      rpcUrl: `${location.origin}/transmission/rpc`,
      defaultLocale: 'en',
      refreshIntervalMs: 5000,
    });
    await app.updateUi({ autoRefresh: false });
    await vi.advanceTimersByTimeAsync(0);

    // No active jobs & panel closed -> no polling after initial list fetch.
    const baselineLists = helperListCalls;
    await vi.advanceTimersByTimeAsync(10000);
    expect(helperListCalls).toBe(baselineLists);

    // Open panel -> immediate fetch + 2s polling.
    app.setRelocationPanelOpen(true);
    await vi.advanceTimersByTimeAsync(0);
    expect(helperListCalls).toBe(baselineLists + 1);
    await vi.advanceTimersByTimeAsync(2000);
    expect(helperListCalls).toBe(baselineLists + 2);

    // Hide page -> 15s polling.
    hidden = true;
    document.dispatchEvent(new Event('visibilitychange'));
    const hiddenBase = helperListCalls;
    await vi.advanceTimersByTimeAsync(14999);
    expect(helperListCalls).toBe(hiddenBase);
    await vi.advanceTimersByTimeAsync(1);
    expect(helperListCalls).toBe(hiddenBase + 1);

    // Logout clears state and stops all timers.
    app.requestAuthentication();
    expect(app.helperState).toBe('absent');
    expect(app.relocationJobs).toEqual([]);
    expect(app.relocationPanelOpen).toBe(false);
    expect(vi.getTimerCount()).toBe(0);
    const afterLogout = helperListCalls;
    await vi.advanceTimersByTimeAsync(60000);
    expect(helperListCalls).toBe(afterLogout);
  });

  it('treats cross-origin RPC URL as absent without issuing helper requests', async () => {
    await app.initialize({
      rpcUrl: 'http://cross-origin.example/transmission/rpc',
      defaultLocale: 'en',
      refreshIntervalMs: 5000,
    });
    expect(app.helperState).toBe('absent');
    expect(helperHealthCalls).toBe(0);
    expect(helperStatusCalls).toBe(0);
  });

  it('tracks active relocation hashes as task locks, blocks restricted commands, and allows start/stop', async () => {
    helperJobsData = [
      {
        id: 'job-active',
        hash: '1'.repeat(40).toUpperCase(),
        name: 'Task 1',
        source_dir: '/srv/twui-a',
        target_dir: '/srv/twui-b',
        verify: false,
        delete_source: true,
        phase: 'copying',
        total_bytes: 1000,
        copied_bytes: 200,
        created_at: '2026-01-01T00:00:00Z',
        updated_at: '2026-01-01T00:00:00Z',
      },
      {
        id: 'job-done',
        hash: '2'.repeat(40),
        name: 'Task 2',
        source_dir: '/srv/twui-a',
        target_dir: '/srv/twui-b',
        verify: false,
        delete_source: true,
        phase: 'done',
        total_bytes: 1000,
        copied_bytes: 1000,
        created_at: '2026-01-01T00:00:00Z',
        updated_at: '2026-01-01T00:00:00Z',
      },
    ];

    await app.initialize({
      rpcUrl: `${location.origin}/transmission/rpc`,
      defaultLocale: 'en',
      refreshIntervalMs: 5000,
    });
    await app.updateUi({ autoRefresh: false });
    await vi.waitFor(() => expect(app.relocationLockedHashes.size).toBe(1));

    expect(app.isRelocationLocked('1'.repeat(40))).toBe(true);
    expect(app.isRelocationLocked('2'.repeat(40))).toBe(false);

    const lockedTarget = app.targets([1]);
    for (const [method, args] of [
      ['torrent-remove', { 'delete-local-data': false }],
      ['torrent-set-location', { location: '/srv/twui-b', move: true }],
      ['torrent-rename-path', { path: 'Task 1', name: 'Renamed' }],
      ['torrent-verify', {}],
    ] as const) {
      await expect(app.command(method, lockedTarget, args)).rejects.toThrow(
        'background relocation',
      );
    }
    // Start and stop remain unrestricted during background relocation.
    await expect(app.command('torrent-stop', lockedTarget)).resolves.toEqual({});
    await expect(app.command('torrent-start', lockedTarget)).resolves.toEqual({});
  });
});

describe('D12 native torrent-set-location minimal protection', () => {
  it('stops dispatching after first item times out: 1 unknown, 4 unsent, only 1 RPC sent', async () => {
    helperStatusCode = 404;
    await app.initialize({
      rpcUrl: `${location.origin}/transmission/rpc`,
      defaultLocale: 'en',
      refreshIntervalMs: 5000,
    });
    await app.updateUi({ autoRefresh: false });
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout', 'Date'] });

    rpcIntercept = (body, init) => {
      if (body.method !== 'torrent-set-location') return undefined;
      return new Promise<Response>((_resolve, reject) => {
        init?.signal?.addEventListener('abort', () =>
          reject(new DOMException('timeout', 'AbortError')),
        );
      });
    };

    const targets = app.targets([1, 2, 3, 4, 5]);
    const pending = app.execute('torrent-set-location', targets, {
      location: '/srv/twui-b',
      move: true,
    });
    await vi.advanceTimersByTimeAsync(20001);
    const result = await pending;

    const moveCalls = rpcCalls.filter((c) => c.method === 'torrent-set-location');
    expect(moveCalls).toHaveLength(1);
    expect(moveCalls[0].arguments.ids).toEqual(['1'.repeat(40)]);
    expect(result.items.map((x) => x.status)).toEqual([
      'unknown',
      'unsent',
      'unsent',
      'unsent',
      'unsent',
    ]);
  });

  it('reports confirmed, unknown, and unsent separately when second item hits network error', async () => {
    helperStatusCode = 404;
    await app.initialize({
      rpcUrl: `${location.origin}/transmission/rpc`,
      defaultLocale: 'en',
      refreshIntervalMs: 5000,
    });
    await app.updateUi({ autoRefresh: false });

    let moveCount = 0;
    rpcIntercept = (body) => {
      if (body.method !== 'torrent-set-location') return undefined;
      moveCount++;
      if (moveCount === 2) return Promise.reject(new TypeError('network reset'));
      return jsonRes({ result: 'success', tag: body.tag, arguments: {} });
    };

    const result = await app.execute('torrent-set-location', app.targets([1, 2, 3, 4]), {
      location: '/srv/twui-b',
      move: true,
    });
    expect(moveCount).toBe(2);
    expect(result.items.map((x) => x.status)).toEqual(['success', 'unknown', 'unsent', 'unsent']);
  });
});
