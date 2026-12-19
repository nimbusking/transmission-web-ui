// @vitest-environment jsdom
import 'fake-indexeddb/auto';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { createPinia, setActivePinia } from 'pinia';
import { useAppStore } from '../../src/stores/app';
import {
  defaultUploadPolicyConfig,
  type AuditReport,
  type UploadPolicyHistoryResponse,
  type UploadPolicyResponse,
} from '../../src/domain/upload-policy';

vi.mock('../../src/i18n', () => ({ setLanguage: async () => {} }));

const jsonRes = (body: unknown, status = 200) =>
  new Response(JSON.stringify(body), {
    status,
    headers: { 'Content-Type': 'application/json' },
  });

function makePolicy(overrides: Partial<UploadPolicyResponse> = {}): UploadPolicyResponse {
  return {
    enabled: false,
    phase: 'off',
    status: 'off',
    throttled_mode: false,
    config: defaultUploadPolicyConfig(),
    runtime: {
      target_speed_kbps: 0,
      target_peer_limit: 0,
      at_floor: false,
      effective_speed_kbps: 500,
      effective_unlimited: false,
      effective_source: 'normal',
      last_written_speed_kbps: 0,
      last_written_peer_limit: 0,
      actual_speed_kbps: 0,
      unrestricted_torrents: 0,
      multi_day_halved: false,
      day_budget_factor: 1,
      month_budget_factor: 1,
      ledger_reset: false,
    },
    windows: {},
    recovery: { active: false, week: 0, factor: 1 },
    warnings: [],
    ...overrides,
  };
}

let app: ReturnType<typeof useAppStore>;
let healthStatus: number;
let statusStatus: number;
let statusBodyError: { code: string; message: string } | undefined;
let statusCapabilities: string[] | undefined;
let relocationEnabled: boolean;
let policyGetStatus: number;
let policyGetError: { code: string; message: string } | undefined;
let policyState: UploadPolicyResponse;
let policyGetCalls: number;
let policyGetHandler: (() => Promise<Response> | Response) | undefined;
let policyPutCalls: { body: any; at: number }[];
let policyPutHandler: ((body: any) => Promise<Response> | Response) | undefined;
let rpcCalls: { method: string; arguments: Record<string, any>; at: number }[];
let sessionSetShouldFail: boolean;
let callSeq: number;

function setupMocks() {
  healthStatus = 200;
  statusStatus = 200;
  statusBodyError = undefined;
  statusCapabilities = ['relocation', 'upload-policy'];
  relocationEnabled = true;
  policyGetStatus = 200;
  policyGetError = undefined;
  policyState = makePolicy();
  policyGetCalls = 0;
  policyGetHandler = undefined;
  policyPutCalls = [];
  policyPutHandler = undefined;
  rpcCalls = [];
  sessionSetShouldFail = false;
  callSeq = 0;

  vi.stubGlobal(
    'fetch',
    vi.fn(async (input: string | URL | Request, init?: RequestInit) => {
      const url = String(input);
      const method = init?.method ?? 'GET';

      if (url.endsWith('/app-config.json') || url.includes('app-config.json')) {
        return jsonRes({ rpcUrl: '/transmission/rpc', refreshIntervalMs: 60000 });
      }

      if (url.includes('/transmission/helper/v1/health')) {
        if (healthStatus !== 200) return new Response('err', { status: healthStatus });
        return jsonRes({ service: 'twui-helper', version: '1.1.0', api: 1 });
      }

      if (url.includes('/transmission/helper/v1/status')) {
        if (statusStatus !== 200) {
          return statusBodyError
            ? jsonRes({ error: statusBodyError }, statusStatus)
            : new Response('err', { status: statusStatus });
        }
        const payload: Record<string, unknown> = {
          service: 'twui-helper',
          version: '1.1.0',
          api: 1,
          enabled: relocationEnabled,
          limit_mbps: 0,
          delete_source_default: true,
          roots: [],
          active_jobs: 0,
          attention_jobs: 0,
        };
        if (statusCapabilities !== undefined) {
          payload.capabilities = statusCapabilities;
        }
        return jsonRes(payload);
      }

      if (url.includes('/transmission/helper/v1/upload-policy/history')) {
        const res: UploadPolicyHistoryResponse = {
          days: 90,
          items: [
            {
              date: '2026-12-18',
              raw_bytes: 2_000_000_000,
              estimated_bytes: 2_200_000_000,
              estimated_raw_bytes: 0,
              has_estimated: false,
            },
          ],
        };
        return jsonRes(res);
      }

      if (url.includes('/transmission/helper/v1/upload-policy/audit/report')) {
        const rep: AuditReport = {
          v: 1,
          generated_at: '2026-12-18T16:36:08Z',
          verdict: 'insufficient',
          requested_hours: 48,
          requested_start: '2026-12-16T16:36:08Z',
          requested_end: '2026-12-18T16:36:08Z',
          active_seconds: 1200,
          covered_seconds: 1200,
          coverage_percent: 0.7,
          corrupt_lines: 0,
          checks: [],
          gaps: [],
          gap_total: 0,
          event_counts: {},
          summary: {
            total_raw_bytes: 0,
            total_estimated_bytes: 0,
            avg_speed_kbps: 0,
            max_speed_kbps: 0,
            layer_share: {},
            max_window_usage: {
              hourly: {
                raw_bytes: 0,
                estimated_bytes: 0,
                budget_bytes: 0,
                upper_bound_bytes: 0,
                covered: false,
              },
              daily: {
                raw_bytes: 0,
                estimated_bytes: 0,
                budget_bytes: 0,
                upper_bound_bytes: 0,
                covered: false,
              },
              monthly: {
                raw_bytes: 0,
                estimated_bytes: 0,
                budget_bytes: 0,
                upper_bound_bytes: 0,
                covered: false,
              },
            },
            interval_count: 0,
          },
        };
        return jsonRes(rep);
      }

      if (url.includes('/transmission/helper/v1/upload-policy/audit')) {
        return new Response('{"v":1,"type":"event","ts":"2026-12-18T00:00:00Z"}\n', {
          status: 200,
          headers: { 'Content-Type': 'application/x-ndjson; charset=utf-8' },
        });
      }

      if (url.includes('/transmission/helper/v1/upload-policy')) {
        if (method === 'GET') {
          policyGetCalls++;
          if (policyGetHandler) return policyGetHandler();
          if (policyGetStatus !== 200) {
            return policyGetError
              ? jsonRes({ error: policyGetError }, policyGetStatus)
              : new Response('err', { status: policyGetStatus });
          }
          return jsonRes(policyState);
        }
        if (method === 'PUT') {
          const body = JSON.parse(String(init?.body ?? '{}'));
          policyPutCalls.push({ body, at: ++callSeq });
          if (policyPutHandler) return policyPutHandler(body);
          if (typeof body.enabled === 'boolean') {
            policyState = makePolicy({
              ...policyState,
              enabled: body.enabled,
              phase: body.enabled ? 'active' : 'off',
              status: body.enabled ? 'ok' : 'off',
            });
          }
          return jsonRes(policyState);
        }
      }

      if (url.includes('/transmission/helper/v1/relocations')) {
        if (url.includes('/batches')) return jsonRes({ batches: [], next_before: '' });
        return jsonRes({ jobs: [] });
      }

      // Transmission RPC
      const rpcBody = JSON.parse(String(init?.body ?? '{}'));
      rpcCalls.push({ method: rpcBody.method, arguments: rpcBody.arguments ?? {}, at: ++callSeq });
      if (rpcBody.method === 'session-set' && sessionSetShouldFail) {
        return new Response('rpc fail', { status: 500 });
      }
      if (rpcBody.method === 'session-get') {
        return jsonRes({
          result: 'success',
          tag: rpcBody.tag,
          arguments: {
            version: '4.1.5',
            'rpc-version': 19,
            'download-dir': '/downloads',
            'speed-limit-up': 185,
            'speed-limit-up-enabled': true,
            'speed-limit-down': 5000,
            'speed-limit-down-enabled': false,
            'peer-limit-global': 200,
            'alt-speed-enabled': false,
            'alt-speed-time-enabled': false,
          },
        });
      }
      if (rpcBody.method === 'torrent-get') {
        return jsonRes({ result: 'success', tag: rpcBody.tag, arguments: { torrents: [] } });
      }
      if (rpcBody.method === 'session-stats') {
        return jsonRes({
          result: 'success',
          tag: rpcBody.tag,
          arguments: { downloadSpeed: 0, uploadSpeed: 0 },
        });
      }
      return jsonRes({ result: 'success', tag: rpcBody.tag, arguments: {} });
    }),
  );
}

async function initStore() {
  setActivePinia(createPinia());
  app = useAppStore();
  await app.initialize(
    {
      rpcUrl: `${location.origin}/transmission/rpc`,
      defaultLocale: 'en',
      refreshIntervalMs: 60000,
    },
    false,
  );
  await app.connect('user', 'pass', 'manual');
  await app.updateUi({ autoRefresh: false });
  await vi.waitFor(() => {
    expect(app.uploadPolicyAvailability).not.toBe('unknown');
  });
}

beforeEach(() => {
  setupMocks();
});

afterEach(() => {
  app?.dispose();
  vi.useRealTimers();
  vi.unstubAllGlobals();
  localStorage.clear();
});

describe('upload policy store integration', () => {
  it('stays ready and writable even when relocation is disabled', async () => {
    relocationEnabled = false;
    await initStore();

    expect(app.helperState).toBe('disabled');
    expect(app.uploadPolicyAvailability).toBe('ready');
    expect(policyGetCalls).toBeGreaterThanOrEqual(1);

    await app.updateUploadPolicy({ enabled: true });
    expect(app.uploadPolicy?.enabled).toBe(true);
    expect(app.uploadPolicyManaged).toBe(true);
  });

  it('marks upload policy unsupported on old helper without capabilities while relocation stays ready', async () => {
    statusCapabilities = undefined;
    await initStore();

    expect(app.helperState).toBe('ready');
    expect(app.uploadPolicyAvailability).toBe('unsupported');
    expect(app.uploadPolicyManaged).toBe(false);
  });

  it('distinguishes upstream_unavailable from offline and treats transient 502 after ready as offline', async () => {
    await initStore();
    expect(app.uploadPolicyAvailability).toBe('ready');

    // Transient 502 on health after previously confirmed ready -> offline (not absent)
    healthStatus = 502;
    await app.probeHelper();
    expect(app.uploadPolicyAvailability).toBe('offline');
    expect(app.helperState).toBe('offline');

    // Upstream unavailable on status -> upstream_unavailable
    healthStatus = 200;
    statusStatus = 502;
    statusBodyError = { code: 'upstream_unavailable', message: 'cannot reach Transmission' };
    await app.probeHelper();
    expect(app.uploadPolicyAvailability).toBe('upstream_unavailable');
  });

  it('polls every 10s only while panel is visible and document is not hidden', async () => {
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout', 'Date'] });
    let hidden = false;
    vi.spyOn(document, 'hidden', 'get').mockImplementation(() => hidden);
    await initStore();
    const baseline = policyGetCalls;

    // Panel closed -> no 10s polling
    await vi.advanceTimersByTimeAsync(25_000);
    expect(policyGetCalls).toBe(baseline);

    // Panel visible -> immediate refresh + every 10s
    app.setUploadPolicyPanelVisible(true);
    await vi.advanceTimersByTimeAsync(100);
    const afterOpen = policyGetCalls;
    expect(afterOpen).toBeGreaterThan(baseline);

    await vi.advanceTimersByTimeAsync(10_000);
    expect(policyGetCalls).toBe(afterOpen + 1);

    // Page hidden -> stops polling
    hidden = true;
    document.dispatchEvent(new Event('visibilitychange'));
    const beforeHidden = policyGetCalls;
    await vi.advanceTimersByTimeAsync(25_000);
    expect(policyGetCalls).toBe(beforeHidden);

    // Restore visible and close panel -> stops polling
    hidden = false;
    app.setUploadPolicyPanelVisible(false);
    const afterClose = policyGetCalls;
    await vi.advanceTimersByTimeAsync(25_000);
    expect(policyGetCalls).toBe(afterClose);
  });

  it('blocks duplicate concurrent PUT requests', async () => {
    await initStore();
    let release!: () => void;
    policyPutHandler = () =>
      new Promise((resolve) => {
        release = () =>
          resolve(jsonRes(makePolicy({ enabled: true, phase: 'active', status: 'ok' })));
      });

    const p1 = app.updateUploadPolicy({ enabled: true });
    await expect(app.updateUploadPolicy({ throttled_mode: true })).rejects.toThrow(
      /already in progress/i,
    );
    expect(policyPutCalls).toHaveLength(1);
    release();
    await p1;
  });

  it('filters managed fields in saveSession, detects cross-tab enablement, and fails closed when unreachable', async () => {
    await initStore();
    expect(app.uploadPolicyManaged).toBe(false);

    // Simulate another tab enabling the policy before saveSession runs
    policyState = makePolicy({ enabled: true, phase: 'active', status: 'ok' });

    rpcCalls = [];
    const res1 = await app.saveSession({
      'speed-limit-down': 2000,
      'speed-limit-up': 999,
      'speed-limit-up-enabled': false,
      'peer-limit-global': 500,
      'alt-speed-enabled': true,
      'alt-speed-time-enabled': true,
    });
    expect(res1.applied).toEqual(['speed-limit-down']);
    expect(res1.omitted.sort()).toEqual([
      'alt-speed-enabled',
      'alt-speed-time-enabled',
      'peer-limit-global',
      'speed-limit-up',
      'speed-limit-up-enabled',
    ]);
    const setCalls = rpcCalls.filter((c) => c.method === 'session-set');
    expect(setCalls).toHaveLength(1);
    expect(setCalls[0].arguments).toEqual({ 'speed-limit-down': 2000 });

    // Fail-closed: helper now fails with 502 while policy was known managed -> still omit!
    policyGetStatus = 502;
    rpcCalls = [];
    const res2 = await app.saveSession({ 'speed-limit-up': 888 });
    expect(res2.applied).toEqual([]);
    expect(res2.omitted).toEqual(['speed-limit-up']);
    expect(rpcCalls.filter((c) => c.method === 'session-set')).toHaveLength(0);
  });

  it('executes D6 alt-speed override in strict order: helper takeover first, then disable alt-speed', async () => {
    await initStore();
    rpcCalls = [];
    policyPutCalls = [];
    policyPutHandler = (body) => {
      if (policyPutCalls.length === 1) {
        expect(body).toEqual({ enabled: true, accept_alt_override: true });
        policyState = makePolicy({ enabled: true, phase: 'active', status: 'overridden' });
      } else {
        expect(body).toEqual({ enabled: true });
        policyState = makePolicy({ enabled: true, phase: 'active', status: 'ok' });
      }
      return jsonRes(policyState);
    };

    const okRes = await app.enableUploadPolicyWithAltOverride();
    expect(okRes.altDisableFailed).toBe(false);
    const putSeq = policyPutCalls[0].at;
    const setCall = rpcCalls.find((c) => c.method === 'session-set');
    expect(setCall).toBeDefined();
    expect(setCall!.arguments).toEqual({
      'alt-speed-time-enabled': false,
      'alt-speed-enabled': false,
    });
    expect(putSeq).toBeLessThan(setCall!.at);
  });

  it('never disables alt-speed if helper takeover fails, and keeps policy enabled if alt-speed disable fails', async () => {
    await initStore();
    rpcCalls = [];
    policyPutCalls = [];

    // Case 1: helper takeover fails -> session-set must NEVER be called
    policyPutHandler = () =>
      jsonRes({ error: { code: 'rpc_error', message: 'takeover failed' } }, 502);
    await expect(app.enableUploadPolicyWithAltOverride()).rejects.toThrow(/takeover failed/i);
    expect(rpcCalls.filter((c) => c.method === 'session-set')).toHaveLength(0);

    // Case 2: helper takeover succeeds, then disabling alt-speed fails -> policy stays enabled & overridden
    policyPutHandler = () => {
      policyState = makePolicy({ enabled: true, phase: 'active', status: 'overridden' });
      return jsonRes(policyState);
    };
    sessionSetShouldFail = true;
    const failRes = await app.enableUploadPolicyWithAltOverride();
    expect(failRes.altDisableFailed).toBe(true);
    expect(failRes.policy.enabled).toBe(true);
    expect(failRes.policy.status).toBe('overridden');
    // Must not have sent a rollback PUT { enabled: false }
    expect(policyPutCalls.every((c) => c.body.enabled !== false)).toBe(true);
  });

  it('fetches history, audit report, and raw audit JSONL', async () => {
    await initStore();
    const hist = await app.fetchUploadPolicyHistory(90);
    expect(hist.items).toHaveLength(1);
    const rep = await app.fetchUploadPolicyAuditReport(48);
    expect(rep.verdict).toBe('insufficient');
    const raw = await app.downloadUploadPolicyAuditLog(48);
    expect(raw).toContain('"type":"event"');
  });

  it('re-syncs via PUT { enabled: true } after disabling alt-speed when GET returns stale overridden cache', async () => {
    await initStore();
    rpcCalls = [];
    policyPutCalls = [];
    const staleOverridden = makePolicy({
      enabled: true,
      phase: 'active',
      status: 'overridden',
      runtime: {
        ...makePolicy().runtime,
        target_speed_kbps: 400,
        effective_speed_kbps: 50,
        effective_source: 'alt_speed',
        limiting_layer: 'period',
      },
    });
    const freshActive = makePolicy({
      enabled: true,
      phase: 'active',
      status: 'ok',
      runtime: {
        ...makePolicy().runtime,
        target_speed_kbps: 400,
        effective_speed_kbps: 400,
        effective_source: 'policy',
        limiting_layer: 'period',
      },
    });
    // Simulate helper GET returning stale cached state until next 30s sample or PUT re-read
    policyGetHandler = () => jsonRes(staleOverridden);
    policyPutHandler = (body) => {
      if (body.accept_alt_override) {
        policyState = staleOverridden;
        return jsonRes(staleOverridden);
      }
      if (body.enabled === true) {
        policyState = freshActive;
        return jsonRes(freshActive);
      }
      return jsonRes(policyState);
    };

    const res = await app.enableUploadPolicyWithAltOverride();
    expect(res.altDisableFailed).toBe(false);
    expect(policyPutCalls.map((c) => c.body)).toEqual([
      { enabled: true, accept_alt_override: true },
      { enabled: true },
    ]);
    expect(res.policy.status).toBe('ok');
    expect(res.policy.runtime.effective_speed_kbps).toBe(400);
    expect(app.uploadPolicy?.status).toBe('ok');
    expect(app.uploadPolicy?.runtime.effective_speed_kbps).toBe(400);
  });

  it('does not treat enabling as failed when post-alt-disable PUT { enabled: true } fails, and waits for polling', async () => {
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout', 'Date'] });
    await initStore();
    app.setUploadPolicyPanelVisible(true);
    await vi.advanceTimersByTimeAsync(100);
    rpcCalls = [];
    policyPutCalls = [];

    const staleOverridden = makePolicy({
      enabled: true,
      phase: 'active',
      status: 'overridden',
      runtime: {
        ...makePolicy().runtime,
        target_speed_kbps: 400,
        effective_speed_kbps: 50,
        effective_source: 'alt_speed',
      },
    });
    const freshActive = makePolicy({
      enabled: true,
      phase: 'active',
      status: 'ok',
      runtime: {
        ...makePolicy().runtime,
        target_speed_kbps: 400,
        effective_speed_kbps: 400,
        effective_source: 'policy',
      },
    });

    policyPutHandler = (body) => {
      if (body.accept_alt_override) {
        policyState = staleOverridden;
        return jsonRes(staleOverridden);
      }
      return jsonRes({ error: { code: 'rpc_error', message: 'transient sync failure' } }, 502);
    };
    policyGetHandler = () => jsonRes(freshActive);

    const res = await app.enableUploadPolicyWithAltOverride();
    expect(res.altDisableFailed).toBe(false);
    expect(policyPutCalls.map((c) => c.body)).toEqual([
      { enabled: true, accept_alt_override: true },
      { enabled: true },
    ]);
    expect(app.uploadPolicy?.enabled).toBe(true);

    // Waiting for poll updates to freshActive
    await vi.advanceTimersByTimeAsync(10_500);
    expect(app.uploadPolicy?.status).toBe('ok');
    expect(app.uploadPolicy?.runtime.effective_speed_kbps).toBe(400);
  });

  it('discards stale GET response started before a newer PUT write', async () => {
    await initStore();
    let resolveStaleGet!: (res: Response) => void;
    policyGetHandler = () =>
      new Promise<Response>((resolve) => {
        resolveStaleGet = resolve;
      });
    const staleOff = makePolicy({ enabled: false, phase: 'off', status: 'off' });
    const freshActive = makePolicy({ enabled: true, phase: 'active', status: 'ok' });
    policyPutHandler = () => jsonRes(freshActive);

    const getPromise = app.refreshUploadPolicy();
    await app.updateUploadPolicy({ enabled: true });
    expect(app.uploadPolicy?.phase).toBe('active');

    // Stale GET started before PUT resolves afterwards -> must be discarded
    resolveStaleGet(jsonRes(staleOff));
    await getPromise;
    expect(app.uploadPolicy?.phase).toBe('active');
    expect(app.uploadPolicy?.enabled).toBe(true);
    expect(app.uploadPolicyManaged).toBe(true);
  });

  it('discards stale saveSession verification GET started before a newer PUT write', async () => {
    await initStore();
    let resolveVerifyGet!: (res: Response) => void;
    policyGetHandler = () =>
      new Promise<Response>((resolve) => {
        resolveVerifyGet = resolve;
      });
    const staleOff = makePolicy({ enabled: false, phase: 'off', status: 'off' });
    const freshActive = makePolicy({ enabled: true, phase: 'active', status: 'ok' });
    policyPutHandler = () => jsonRes(freshActive);

    rpcCalls = [];
    const savePromise = app.saveSession({
      'speed-limit-up': 999,
      'speed-limit-down': 3000,
    });
    // PUT starts and finishes while saveSession verification GET is still in flight
    await app.updateUploadPolicy({ enabled: true });
    expect(app.uploadPolicy?.phase).toBe('active');

    // Stale verification GET returns 'off' -> must be discarded
    resolveVerifyGet(jsonRes(staleOff));
    const saveResult = await savePromise;

    expect(app.uploadPolicy?.phase).toBe('active');
    expect(app.uploadPolicyManaged).toBe(true);
    expect(saveResult.applied).toEqual(['speed-limit-down']);
    expect(saveResult.omitted).toEqual(['speed-limit-up']);
    const setCalls = rpcCalls.filter((c) => c.method === 'session-set');
    expect(setCalls).toHaveLength(1);
    expect(setCalls[0].arguments).toEqual({ 'speed-limit-down': 3000 });
  });

  it('treats policy as managed and filters managed fields in saveSession while uploadPolicySaving is true', async () => {
    await initStore();
    expect(app.uploadPolicy?.phase).toBe('off');
    expect(app.uploadPolicyManaged).toBe(false);

    let resolvePut!: (res: Response) => void;
    policyPutHandler = () =>
      new Promise<Response>((resolve) => {
        resolvePut = resolve;
      });

    rpcCalls = [];
    const putPromise = app.updateUploadPolicy({ enabled: true });
    expect(app.uploadPolicySaving).toBe(true);
    expect(app.uploadPolicyManaged).toBe(true);

    const saveResult = await app.saveSession({
      'speed-limit-up': 777,
      'peer-limit-global': 321,
      'speed-limit-down': 4000,
    });
    expect(saveResult.applied).toEqual(['speed-limit-down']);
    expect(saveResult.omitted.sort()).toEqual(['peer-limit-global', 'speed-limit-up']);
    const setCalls = rpcCalls.filter((c) => c.method === 'session-set');
    expect(setCalls).toHaveLength(1);
    expect(setCalls[0].arguments).toEqual({ 'speed-limit-down': 4000 });

    resolvePut(jsonRes(makePolicy({ enabled: true, phase: 'active', status: 'ok' })));
    await putPromise;
  });
});
