// @vitest-environment jsdom
import 'fake-indexeddb/auto';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { createPinia, setActivePinia } from 'pinia';
import { useAppStore } from '../../src/stores/app';
import type { RelocationBatchSummary, RelocationJobSummary } from '../../src/services/helper';

vi.mock('../../src/i18n', () => ({ setLanguage: async () => {} }));

const jsonRes = (body: unknown, status = 200) =>
  new Response(JSON.stringify(body), {
    status,
    headers: { 'Content-Type': 'application/json' },
  });

let app: ReturnType<typeof useAppStore>;
let helperHealthCalls: number;
let helperStatusCalls: number;
let helperActiveCalls: number;
let helperAttentionCalls: number;
let helperBatchCalls: string[];
let helperActiveJobs: RelocationJobSummary[];
let helperAttentionJobs: RelocationJobSummary[];
let helperBatchesPages: Record<string, { batches: RelocationBatchSummary[]; next_before: string }>;
let helperClearRemoved: number;
let helperEnabled: boolean;
let helperStatusCode: number;
let rpcCalls: { method: string; arguments: Record<string, any> }[];
let rpcRows: any[];
let rpcIntercept:
  ((body: any, init?: RequestInit) => Promise<Response> | Response | undefined) | undefined;

function makeJob(overrides: Partial<RelocationJobSummary> = {}): RelocationJobSummary {
  return {
    id: 'job-1',
    batch_id: 'b-1',
    hash: '1'.repeat(40),
    name: 'Task 1',
    source_dir: '/srv/twui-a',
    target_dir: '/srv/twui-b',
    verify: false,
    delete_source: true,
    phase: 'copying',
    total_bytes: 1000,
    copied_bytes: 200,
    created_at: new Date().toISOString(),
    updated_at: new Date().toISOString(),
    ...overrides,
  };
}

function makeBatch(overrides: Partial<RelocationBatchSummary> = {}): RelocationBatchSummary {
  const nowIso = new Date().toISOString();
  return {
    batch_id: 'b-done',
    target_dir: '/srv/twui-b',
    created_at: nowIso,
    finished_at: nowIso,
    total_bytes: 1000,
    counts: {
      done: 1,
      done_with_warnings: 0,
      failed: 0,
      cancelled: 0,
      needs_review: 0,
    },
    jobs: [makeJob({ id: 'job-done', batch_id: 'b-done', phase: 'done', copied_bytes: 1000 })],
    ...overrides,
  };
}

function setupFetchMock() {
  helperHealthCalls = 0;
  helperStatusCalls = 0;
  helperActiveCalls = 0;
  helperAttentionCalls = 0;
  helperBatchCalls = [];
  helperActiveJobs = [];
  helperAttentionJobs = [];
  helperBatchesPages = {
    '': { batches: [], next_before: '' },
  };
  helperClearRemoved = 0;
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
          active_jobs: helperActiveJobs.length,
          attention_jobs: helperAttentionJobs.length,
        });
      }
      if (url.includes('/transmission/helper/v1/relocations/batches')) {
        helperBatchCalls.push(url);
        if (helperStatusCode !== 200) return new Response('err', { status: helperStatusCode });
        const parsed = new URL(url, location.origin);
        const before = parsed.searchParams.get('before') ?? '';
        const page = helperBatchesPages[before] ?? { batches: [], next_before: '' };
        return jsonRes(page);
      }
      if (url.endsWith('/transmission/helper/v1/relocations/clear') && init?.method === 'POST') {
        if (helperStatusCode !== 200) return new Response('err', { status: helperStatusCode });
        const removed = helperClearRemoved;
        helperBatchesPages[''] = { batches: [], next_before: '' };
        return jsonRes({ removed });
      }
      const ackMatch = url.match(/\/transmission\/helper\/v1\/relocations\/([^/]+)\/ack$/);
      if (ackMatch && init?.method === 'POST') {
        if (helperStatusCode !== 200) return new Response('err', { status: helperStatusCode });
        const id = decodeURIComponent(ackMatch[1]);
        const target = helperAttentionJobs.find((j) => j.id === id);
        if (!target) {
          return jsonRes({ error: { code: 'not_found', message: 'no such job' } }, 404);
        }
        const acked: RelocationJobSummary = {
          ...target,
          acknowledged_at: new Date().toISOString(),
        };
        helperAttentionJobs = helperAttentionJobs.filter((j) => j.id !== id);
        return jsonRes(acked);
      }
      if (url.includes('/transmission/helper/v1/relocations?state=active')) {
        helperActiveCalls++;
        if (helperStatusCode !== 200) return new Response('err', { status: helperStatusCode });
        return jsonRes({ jobs: helperActiveJobs });
      }
      if (url.includes('/transmission/helper/v1/relocations?state=attention')) {
        helperAttentionCalls++;
        if (helperStatusCode !== 200) return new Response('err', { status: helperStatusCode });
        return jsonRes({ jobs: helperAttentionJobs });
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

describe('store helper timers, visibility, entry rules, ack/clear/history, and task locks', () => {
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
    expect(helperAttentionCalls).toBe(1);
    expect(helperBatchCalls).toHaveLength(1);

    await vi.advanceTimersByTimeAsync(59999);
    expect(helperHealthCalls).toBe(initialHealth);
    await vi.advanceTimersByTimeAsync(1);
    expect(helperHealthCalls).toBe(initialHealth + 1);
    expect(helperAttentionCalls).toBe(2);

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

  it('does not poll periodically when idle (even with panel open), polls active every 2s/15s, triggers 5s justFinished window, and clears on logout', async () => {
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

    // Idle ready: no statusbar badge, toolbar entry visible.
    expect(app.showRelocationEntry).toBe(false);
    expect(app.showRelocationToolbarEntry).toBe(true);

    // Opening panel fetches once (active + attention + recent), then does NOT poll periodically when idle.
    const activeBeforeOpen = helperActiveCalls;
    const attBeforeOpen = helperAttentionCalls;
    app.setRelocationPanelOpen(true);
    await vi.advanceTimersByTimeAsync(0);
    expect(helperActiveCalls).toBe(activeBeforeOpen + 1);
    expect(helperAttentionCalls).toBe(attBeforeOpen + 1);
    await vi.advanceTimersByTimeAsync(10000);
    expect(helperActiveCalls).toBe(activeBeforeOpen + 1);
    expect(helperAttentionCalls).toBe(attBeforeOpen + 1);

    // Introduce an active job and refresh -> starts 2s active polling (without spamming attention/batches).
    helperActiveJobs = [makeJob({ id: 'job-run', phase: 'copying' })];
    await app.refreshRelocationJobs();
    expect(app.showRelocationEntry).toBe(true);
    const activeAfterStart = helperActiveCalls;
    const attAfterStart = helperAttentionCalls;

    await vi.advanceTimersByTimeAsync(2000);
    expect(helperActiveCalls).toBe(activeAfterStart + 1);
    expect(helperAttentionCalls).toBe(attAfterStart);

    // Hidden -> 15s polling.
    hidden = true;
    document.dispatchEvent(new Event('visibilitychange'));
    const hiddenBase = helperActiveCalls;
    await vi.advanceTimersByTimeAsync(14999);
    expect(helperActiveCalls).toBe(hiddenBase);
    await vi.advanceTimersByTimeAsync(1);
    expect(helperActiveCalls).toBe(hiddenBase + 1);

    // Active job completes -> fetches attention/recent once, stops polling, shows 5s justFinished badge.
    hidden = false;
    helperActiveJobs = [];
    helperBatchesPages[''] = { batches: [makeBatch({ batch_id: 'b-just-done' })], next_before: '' };
    await app.refreshActiveRelocationJobs();
    expect(app.activeRelocationJobs).toEqual([]);
    expect(app.recentRelocationBatches).toHaveLength(1);
    expect(app.relocationJustFinished).toBe(true);
    expect(app.showRelocationEntry).toBe(true);
    const activeAfterDone = helperActiveCalls;

    // 4999ms later: still within 5s window, and no active polling occurred.
    await vi.advanceTimersByTimeAsync(4999);
    expect(app.relocationJustFinished).toBe(true);
    expect(app.showRelocationEntry).toBe(true);
    expect(helperActiveCalls).toBe(activeAfterDone);

    // At 5000ms: badge hides automatically.
    await vi.advanceTimersByTimeAsync(1);
    expect(app.relocationJustFinished).toBe(false);
    expect(app.showRelocationEntry).toBe(false);

    // Logout clears state and stops all timers.
    app.requestAuthentication();
    expect(app.helperState).toBe('absent');
    expect(app.activeRelocationJobs).toEqual([]);
    expect(app.attentionRelocationJobs).toEqual([]);
    expect(app.recentRelocationBatches).toEqual([]);
    expect(app.relocationPanelOpen).toBe(false);
    expect(vi.getTimerCount()).toBe(0);
  });

  it('enforces entry visibility rules for disabled state with and without active/attention jobs', async () => {
    helperEnabled = false;
    await app.initialize({
      rpcUrl: `${location.origin}/transmission/rpc`,
      defaultLocale: 'en',
      refreshIntervalMs: 5000,
    });
    await app.updateUi({ autoRefresh: false });
    await vi.waitFor(() => expect(app.helperState).toBe('disabled'));

    // Disabled with no jobs: neither statusbar badge nor toolbar button.
    expect(app.showRelocationEntry).toBe(false);
    expect(app.showRelocationToolbarEntry).toBe(false);

    // Disabled with an unacknowledged attention job: both entries stay visible until acked.
    helperAttentionJobs = [makeJob({ id: 'job-att', phase: 'failed', error: 'io error' })];
    await app.probeHelper();
    expect(app.attentionRelocationJobs).toHaveLength(1);
    expect(app.showRelocationEntry).toBe(true);
    expect(app.showRelocationToolbarEntry).toBe(true);

    // Acking the attention job hides both entries when disabled.
    await app.ackRelocationJob('job-att');
    expect(app.attentionRelocationJobs).toHaveLength(0);
    expect(app.showRelocationEntry).toBe(false);
    expect(app.showRelocationToolbarEntry).toBe(false);
  });

  it('supports ack, clearFinished, recent 24h filtering, and paginated history accumulation', async () => {
    const now = Date.now();
    const recentIso = new Date(now - 2 * 60 * 60 * 1000).toISOString();
    const oldIso = new Date(now - 48 * 60 * 60 * 1000).toISOString();
    const attJob = makeJob({
      id: 'job-warn',
      batch_id: 'b-recent',
      phase: 'done_with_warnings',
      warnings: ['leftover'],
    });
    helperAttentionJobs = [attJob];
    helperBatchesPages = {
      '': {
        batches: [
          makeBatch({
            batch_id: 'b-recent',
            finished_at: recentIso,
            jobs: [attJob],
          }),
          makeBatch({
            batch_id: 'b-old-1',
            finished_at: oldIso,
          }),
        ],
        next_before: 'cursor-2',
      },
      'cursor-2': {
        batches: [
          makeBatch({
            batch_id: 'b-old-2',
            finished_at: oldIso,
          }),
        ],
        next_before: '',
      },
    };
    helperClearRemoved = 2;

    await app.initialize({
      rpcUrl: `${location.origin}/transmission/rpc`,
      defaultLocale: 'en',
      refreshIntervalMs: 5000,
    });
    await app.updateUi({ autoRefresh: false });
    await vi.waitFor(() => expect(app.helperState).toBe('ready'));

    // Recent batches filters strictly to last 24 hours.
    expect(app.recentRelocationBatches.map((b) => b.batch_id)).toEqual(['b-recent']);
    expect(app.attentionRelocationJobs.map((j) => j.id)).toEqual(['job-warn']);

    // Load history page 1 then page 2.
    await app.loadRelocationHistory(true);
    expect(app.historyRelocationBatches.map((b) => b.batch_id)).toEqual(['b-recent', 'b-old-1']);
    expect(app.historyRelocationNextBefore).toBe('cursor-2');

    await app.loadRelocationHistory(false);
    expect(app.historyRelocationBatches.map((b) => b.batch_id)).toEqual([
      'b-recent',
      'b-old-1',
      'b-old-2',
    ]);
    expect(app.historyRelocationNextBefore).toBe('');

    // Ack updates attention list and stamps acknowledged_at on batch jobs.
    await app.ackRelocationJob('job-warn');
    expect(app.attentionRelocationJobs).toEqual([]);
    expect(app.recentRelocationBatches[0].jobs[0].acknowledged_at).toBeTruthy();
    expect(app.historyRelocationBatches[0].jobs[0].acknowledged_at).toBeTruthy();

    // Clear finished removes finished batches and refreshes both recent & history.
    const res = await app.clearFinishedRelocations();
    expect(res).toEqual({ removed: 2 });
    expect(app.recentRelocationBatches).toEqual([]);
    expect(app.historyRelocationBatches).toEqual([]);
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

  it('tracks only active relocation hashes as task locks (not attention jobs), blocks restricted commands, and allows start/stop', async () => {
    helperActiveJobs = [
      makeJob({
        id: 'job-active',
        hash: '1'.repeat(40).toUpperCase(),
        phase: 'copying',
      }),
    ];
    helperAttentionJobs = [
      makeJob({
        id: 'job-failed',
        hash: '2'.repeat(40),
        phase: 'failed',
        error: 'failed',
      }),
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
