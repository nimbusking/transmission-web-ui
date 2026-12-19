import { expect, test } from './session-helper';
import type { Page } from '@playwright/test';

function makeDefaultConfig() {
  return {
    floor_kbps: 30,
    instant: { enabled: true, max_kbps: 500 },
    periods: {
      enabled: true,
      slots: [
        { start_hour: 0, end_hour: 7, max_kbps: 500, budget_percent: 40 },
        { start_hour: 7, end_hour: 18, max_kbps: 400, budget_percent: 40 },
        { start_hour: 18, end_hour: 24, max_kbps: 150, budget_percent: 20 },
      ],
    },
    hourly: { enabled: true, budget_bytes: 1_000_000_000 },
    sustained: {
      enabled: true,
      high_speed_kbps: 200,
      window_minutes: 75,
      trigger_minutes: 60,
      cooldown_minutes: 30,
      daily_high_speed_minutes: 240,
    },
    daily: { enabled: true, budget_bytes: 10_000_000_000 },
    multi_day: { enabled: true, threshold_percent: 75, consecutive_days: 2, factor: 0.5 },
    monthly: { enabled: true, budget_bytes: 250_000_000_000 },
    peer_limit: { enabled: true, max_peers: 200 },
  };
}

function makePolicy(overrides: Record<string, any> = {}) {
  return {
    enabled: false,
    phase: 'off',
    status: 'off',
    throttled_mode: false,
    config: makeDefaultConfig(),
    runtime: {
      target_speed_kbps: 0,
      target_peer_limit: 0,
      limiting_layer: '',
      at_floor: false,
      effective_speed_kbps: 500,
      effective_unlimited: false,
      effective_source: 'normal',
      observed_at: '2026-12-18T16:35:51Z',
      last_written_speed_kbps: 0,
      last_written_peer_limit: 0,
      actual_speed_kbps: 42,
      unrestricted_torrents: 0,
      multi_day_halved: false,
      day_budget_factor: 1,
      month_budget_factor: 1,
      ledger_reset: false,
    },
    windows: {
      period: {
        raw_bytes: 500_000_000,
        estimated_bytes: 550_000_000,
        budget_bytes: 4_000_000_000,
        base_budget_bytes: 4_000_000_000,
        allowed_kbps: 400,
        start_hour: 7,
        end_hour: 18,
      },
      hourly: {
        raw_bytes: 200_000_000,
        estimated_bytes: 220_000_000,
        budget_bytes: 1_000_000_000,
        base_budget_bytes: 1_000_000_000,
        allowed_kbps: 866,
      },
      daily: {
        raw_bytes: 3_000_000_000,
        estimated_bytes: 3_300_000_000,
        budget_bytes: 10_000_000_000,
        base_budget_bytes: 10_000_000_000,
        allowed_kbps: 185,
      },
      monthly: {
        raw_bytes: 40_000_000_000,
        estimated_bytes: 44_000_000_000,
        budget_bytes: 250_000_000_000,
        base_budget_bytes: 250_000_000_000,
        allowed_kbps: 385,
      },
    },
    recovery: { active: false, week: 0, factor: 1 },
    warnings: [],
    ...overrides,
  };
}

function makeReport(hours = 48) {
  return {
    v: 1,
    generated_at: '2026-12-18T16:36:08Z',
    verdict: 'insufficient',
    requested_hours: hours,
    requested_start: '2026-12-16T16:36:08Z',
    requested_end: '2026-12-18T16:36:08Z',
    active_seconds: 3600,
    covered_seconds: 3600,
    coverage_percent: 2.1,
    corrupt_lines: 1,
    checks: [
      {
        id: 'unlimited_duration',
        level: 'pass',
        measured: 0,
        limit: 120,
        unit: 'seconds',
        anomalies: [],
        anomaly_total: 0,
      },
      {
        id: 'window_30d',
        level: 'not_covered',
        measured: 0,
        limit: 0,
        unit: 'bytes',
        anomalies: [],
        anomaly_total: 0,
      },
      {
        id: 'data_coverage',
        level: 'warn',
        measured: 2.1,
        limit: 95,
        unit: 'percent',
        anomalies: [
          {
            start: '2026-12-16T16:36:08Z',
            end: '2026-12-18T15:36:08Z',
            measured: 169200,
            detail: 'gap 169200s',
          },
        ],
        anomaly_total: 1,
      },
      {
        id: 'state_anomalies',
        level: 'fail',
        measured: 1,
        limit: 0,
        unit: 'count',
        anomalies: [{ start: '2026-12-18T16:00:00Z', detail: 'snapshot_invalid' }],
        anomaly_total: 1,
      },
    ],
    gaps: [],
    gap_total: 0,
    event_counts: {},
    summary: {
      total_raw_bytes: 1_500_000_000,
      total_estimated_bytes: 1_650_000_000,
      avg_speed_kbps: 120.5,
      max_speed_kbps: 240.0,
      layer_share: { daily: 1 },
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
      interval_count: 12,
    },
  };
}

async function setupBaseRpc(page: Page, sessionWrites: any[], sessionState: Record<string, any>) {
  await page.route('**/app-config.json', (route) =>
    route.fulfill({ json: { rpcUrl: '../rpc', refreshIntervalMs: 60000 } }),
  );
  await page.route('**/rpc', async (route) => {
    const body = route.request().postDataJSON();
    if (body.method === 'session-set') {
      sessionWrites.push(body.arguments ?? {});
      Object.assign(sessionState, body.arguments ?? {});
      await route.fulfill({ json: { result: 'success', tag: body.tag, arguments: {} } });
      return;
    }
    if (body.method === 'session-get') {
      await route.fulfill({ json: { result: 'success', tag: body.tag, arguments: sessionState } });
      return;
    }
    if (body.method === 'torrent-get') {
      await route.fulfill({
        json: { result: 'success', tag: body.tag, arguments: { torrents: [] } },
      });
      return;
    }
    if (body.method === 'session-stats') {
      await route.fulfill({
        json: { result: 'success', tag: body.tag, arguments: { downloadSpeed: 0, uploadSpeed: 0 } },
      });
      return;
    }
    await route.fulfill({ json: { result: 'success', tag: body.tag, arguments: {} } });
  });
}

async function openBandwidthTab(page: Page, lang: 'zh-CN' | 'en' = 'zh-CN') {
  await page.goto(`/?lang=${lang}`);
  await page
    .getByRole('button', { name: lang === 'zh-CN' ? '设置' : 'Settings', exact: true })
    .click();
  await page
    .locator('.n-tabs-tab')
    .getByText(lang === 'zh-CN' ? '带宽限制' : 'Bandwidth limits', { exact: true })
    .click();
  await expect(page.getByTestId('upload-policy-section')).toBeVisible();
}

test('unavailable states (unsupported old helper, upstream_unavailable) and independent operation when relocation disabled', async ({
  page,
}) => {
  const sessionWrites: any[] = [];
  const sessionState = {
    version: '4.1.5',
    'rpc-version': 19,
    'download-dir': '/downloads',
    'speed-limit-down-enabled': true,
    'speed-limit-down': 5000,
    'speed-limit-up-enabled': true,
    'speed-limit-up': 500,
    'peer-limit-global': 300,
    'alt-speed-enabled': false,
    'alt-speed-time-enabled': false,
  };
  await setupBaseRpc(page, sessionWrites, sessionState);

  let mode: 'unsupported' | 'upstream' | 'ready_reloc_disabled' = 'unsupported';
  const activePolicy = makePolicy({
    enabled: true,
    phase: 'active',
    status: 'ok',
    runtime: {
      ...makePolicy().runtime,
      target_speed_kbps: 185,
      target_peer_limit: 200,
      limiting_layer: 'daily',
      effective_speed_kbps: 185,
      effective_unlimited: false,
      effective_source: 'policy',
      unrestricted_torrents: 2,
    },
    recovery: {
      active: true,
      week: 1,
      factor: 0.4,
      started_at: '2026-12-18T00:00:00Z',
      ends_at: '2027-01-01T00:00:00Z',
    },
    warnings: ['unrestricted_torrents', 'alt_speed_time_enabled'],
  });

  const putBodies: any[] = [];
  await page.route('**/transmission/helper/v1/**', async (route) => {
    const url = route.request().url();
    const method = route.request().method();
    if (url.endsWith('/health')) {
      return route.fulfill({ json: { service: 'twui-helper', version: '1.1.0', api: 1 } });
    }
    if (url.endsWith('/status')) {
      if (mode === 'upstream') {
        return route.fulfill({
          status: 502,
          json: { error: { code: 'upstream_unavailable', message: 'cannot reach Transmission' } },
        });
      }
      const payload: Record<string, any> = {
        service: 'twui-helper',
        version: mode === 'unsupported' ? '1.0.0' : '1.1.0',
        api: 1,
        enabled: mode === 'ready_reloc_disabled' ? false : true,
        limit_mbps: 0,
        delete_source_default: true,
        roots: [],
        active_jobs: 0,
        attention_jobs: 0,
      };
      if (mode !== 'unsupported') {
        payload.capabilities = ['relocation', 'upload-policy'];
      }
      return route.fulfill({ json: payload });
    }
    if (url.endsWith('/upload-policy') && method === 'PUT') {
      const body = route.request().postDataJSON();
      putBodies.push(body);
      if (body.skip_recovery) {
        activePolicy.recovery = { active: false, week: 0, factor: 1 };
      }
      return route.fulfill({ json: activePolicy });
    }
    if (url.endsWith('/upload-policy')) {
      if (mode === 'upstream') {
        return route.fulfill({
          status: 502,
          json: { error: { code: 'upstream_unavailable', message: 'cannot reach Transmission' } },
        });
      }
      return route.fulfill({ json: activePolicy });
    }
    return route.fulfill({ json: { jobs: [], batches: [], next_before: '' } });
  });

  await openBandwidthTab(page, 'zh-CN');
  // 1. Old helper without capabilities -> unsupported, never fetched -> "状态未知" instead of off switch
  await expect(page.getByTestId('upload-policy-unavailable')).toHaveAttribute(
    'data-availability',
    'unsupported',
  );
  await expect(page.getByTestId('upload-policy-unavailable')).toContainText('版本过旧');
  await expect(page.getByTestId('upload-policy-state-unknown')).toContainText('状态未知');
  await expect(page.getByTestId('upload-policy-enable-switch')).toHaveCount(0);

  // 2. Upstream unavailable -> explicit message
  mode = 'upstream';
  await page.getByTestId('upload-policy-refresh').click();
  await expect(page.getByTestId('upload-policy-unavailable')).toHaveAttribute(
    'data-availability',
    'upstream_unavailable',
  );
  await expect(page.getByTestId('upload-policy-unavailable')).toContainText('Transmission 不可达');

  // 3. Ready even when relocation is disabled
  mode = 'ready_reloc_disabled';
  await page.getByTestId('upload-policy-refresh').click();
  await expect(page.getByTestId('upload-policy-status-tag')).toContainText('运行中');
  await expect(page.getByTestId('upload-policy-effective-speed')).toContainText('185 KB/s');
  await expect(page.getByTestId('upload-policy-limiting-reason')).toContainText('24 小时预算');
  await expect(page.getByTestId('upload-policy-recovery-banner')).toContainText('第 1 周');
  await expect(page.getByTestId('upload-policy-warning-unrestricted_torrents')).toContainText('2');
  await expect(page.getByTestId('upload-policy-warning-alt_speed_time_enabled')).toBeVisible();

  // 4. Skip recovery requires confirmation modal before sending PUT
  await page.getByTestId('upload-policy-skip-recovery').click();
  await expect(page.getByTestId('upload-policy-skip-recovery-modal')).toBeVisible();
  expect(putBodies).toHaveLength(0);
  await page.getByTestId('upload-policy-skip-recovery-cancel').click();
  await expect(page.getByTestId('upload-policy-skip-recovery-modal')).toBeHidden();
  expect(putBodies).toHaveLength(0);
  await page.getByTestId('upload-policy-skip-recovery').click();
  await page.getByTestId('upload-policy-skip-recovery-confirm').click();
  await expect(page.getByTestId('upload-policy-skip-recovery-modal')).toBeHidden();
  expect(putBodies).toEqual([{ skip_recovery: true }]);

  // 5. Going unavailable after known managed -> shows disabled checked switch + "上次已知状态"
  mode = 'upstream';
  await page.getByTestId('upload-policy-refresh').click();
  await expect(page.getByTestId('upload-policy-unavailable')).toBeVisible();
  await expect(page.getByTestId('upload-policy-last-known-state')).toContainText('上次已知状态');
  await expect(page.getByTestId('upload-policy-enable-switch')).toHaveAttribute(
    'aria-checked',
    'true',
  );
  await expect(page.getByTestId('upload-policy-enable-switch')).toHaveClass(/n-switch--disabled/);
});

test('D6 alt-speed conflict stale-GET re-sync, managed field sync from old draft, and import skip', async ({
  page,
}) => {
  const sessionWrites: any[] = [];
  const events: string[] = [];
  const sessionState = {
    version: '4.1.5',
    'rpc-version': 19,
    'download-dir': '/downloads',
    'speed-limit-down-enabled': true,
    'speed-limit-down': 5000,
    'speed-limit-up-enabled': true,
    'speed-limit-up': 500,
    'peer-limit-global': 300,
    'alt-speed-enabled': true,
    'alt-speed-time-enabled': true,
    'alt-speed-up': 50,
  };
  await setupBaseRpc(page, sessionWrites, sessionState);

  let policy = makePolicy({
    runtime: {
      ...makePolicy().runtime,
      effective_speed_kbps: 0,
      effective_unlimited: false,
      effective_source: '',
    },
  });
  // Cached GET snapshot simulates helper returning stale overridden cache until PUT re-reads
  let cachedGetPolicy = policy;
  await page.route('**/transmission/helper/v1/**', async (route) => {
    const url = route.request().url();
    const method = route.request().method();
    if (url.endsWith('/health')) {
      return route.fulfill({ json: { service: 'twui-helper', version: '1.1.0', api: 1 } });
    }
    if (url.endsWith('/status')) {
      return route.fulfill({
        json: {
          service: 'twui-helper',
          version: '1.1.0',
          api: 1,
          capabilities: ['relocation', 'upload-policy'],
          enabled: true,
          limit_mbps: 0,
          delete_source_default: true,
          roots: [],
          active_jobs: 0,
          attention_jobs: 0,
        },
      });
    }
    if (url.endsWith('/upload-policy') && method === 'GET') {
      return route.fulfill({ json: cachedGetPolicy });
    }
    if (url.endsWith('/upload-policy') && method === 'PUT') {
      const body = route.request().postDataJSON();
      const altActive = sessionState['alt-speed-enabled'] || sessionState['alt-speed-time-enabled'];
      if (body.enabled && !body.accept_alt_override && altActive) {
        events.push('put:conflict');
        return route.fulfill({
          status: 409,
          json: {
            error: {
              code: 'alt_speed_conflict',
              message: 'alt speed enabled',
            },
          },
        });
      }
      if (body.enabled && body.accept_alt_override) {
        events.push('put:accept_alt_override');
        sessionState['speed-limit-up'] = 400;
        sessionState['speed-limit-up-enabled'] = true;
        sessionState['peer-limit-global'] = 200;
        policy = makePolicy({
          enabled: true,
          phase: 'active',
          status: 'overridden',
          runtime: {
            ...makePolicy().runtime,
            target_speed_kbps: 400,
            target_peer_limit: 200,
            limiting_layer: 'period',
            effective_speed_kbps: 50,
            effective_unlimited: false,
            effective_source: 'alt_speed',
          },
        });
        cachedGetPolicy = policy;
        return route.fulfill({ json: policy });
      }
      if (body.enabled && !altActive) {
        events.push('put:resync');
        policy = makePolicy({
          enabled: true,
          phase: 'active',
          status: 'ok',
          runtime: {
            ...makePolicy().runtime,
            target_speed_kbps: 400,
            target_peer_limit: 200,
            limiting_layer: 'period',
            effective_speed_kbps: 400,
            effective_unlimited: false,
            effective_source: 'policy',
          },
        });
        // Keep cachedGetPolicy stale as overridden 50 KB/s to prove UI uses PUT response, not GET cache
        return route.fulfill({ json: policy });
      }
      return route.fulfill({ json: policy });
    }
    return route.fulfill({ json: { jobs: [], batches: [], next_before: '' } });
  });

  await openBandwidthTab(page, 'zh-CN');

  // While off, effective speed is derived from session (alt-speed 50 KB/s, NOT 0 KB/s)
  await expect(page.getByTestId('upload-policy-effective-speed')).toContainText('50 KB/s');

  // Edit managed fields before enabling (old draft 777 / 321)
  const upInput = page.locator('[data-setting="speed-limit-up"] input');
  await upInput.fill('777');
  await upInput.blur();
  const peerInput = page.locator('[data-setting="peer-limit-global"] input');
  await peerInput.fill('321');
  await peerInput.blur();

  // Toggle enable -> triggers 409 alt_speed_conflict modal
  await page.getByTestId('upload-policy-enable-switch').click();
  await expect(page.getByTestId('upload-policy-alt-conflict-modal')).toBeVisible();
  expect(sessionWrites).toHaveLength(0);

  // Confirm -> helper takeover PUT, then session-set disables alt-speed, then PUT { enabled: true } re-syncs
  await page.getByTestId('upload-policy-alt-conflict-confirm').click();
  await expect(page.getByTestId('upload-policy-alt-conflict-modal')).toBeHidden();
  expect(events).toEqual(['put:conflict', 'put:accept_alt_override', 'put:resync']);
  expect(sessionWrites).toContainEqual({
    'alt-speed-time-enabled': false,
    'alt-speed-enabled': false,
  });

  // Immediately shows fresh active 400 KB/s (NOT stale overridden 50 KB/s)
  await expect(page.getByTestId('upload-policy-status-tag')).toContainText('运行中');
  await expect(page.getByTestId('upload-policy-effective-speed')).toContainText('400 KB/s');

  // Managed fields are read-only, synced to 400/200 (not old draft 777/321), and produce no unsaved changes
  await expect(page.getByTestId('policy-managed-badge').first()).toBeVisible();
  await expect(upInput).toBeDisabled();
  await expect(upInput).toHaveValue('400');
  await expect(peerInput).toBeDisabled();
  await expect(peerInput).toHaveValue('200');
  await expect(page.getByRole('button', { name: '保存服务端参数', exact: true })).toBeDisabled();

  // Modifying download limit and saving only sends download limit
  const downInput = page.locator('[data-setting="speed-limit-down"] input');
  await downInput.fill('8000');
  await downInput.blur();
  const prevWrites = sessionWrites.length;
  await page.getByRole('button', { name: '保存服务端参数', exact: true }).click();
  await expect.poll(() => sessionWrites.length).toBe(prevWrites + 1);
  expect(sessionWrites.at(-1)).toEqual({ 'speed-limit-down': 8000 });

  // Import preview skips managed fields and warns user
  await page.getByRole('button', { name: '导入与导出', exact: true }).click();
  const importPayload = {
    format: 'transmission-web-ui',
    formatVersion: 1,
    sections: {
      server: {
        'speed-limit-down': 9000,
        'speed-limit-up': 999,
        'peer-limit-global': 500,
        'alt-speed-enabled': true,
      },
    },
  };
  await page.getByTestId('config-import').setInputFiles({
    name: 'server-import.json',
    mimeType: 'application/json',
    buffer: Buffer.from(JSON.stringify(importPayload)),
  });
  await expect(page.getByTestId('import-managed-skipped')).toBeVisible();
});

test('phase=off unlimited without error warning, overridden reason, and effective_unlimited warning', async ({
  page,
}) => {
  const sessionWrites: any[] = [];
  const sessionState = {
    version: '4.1.5',
    'rpc-version': 19,
    'download-dir': '/downloads',
    'speed-limit-down-enabled': false,
    'speed-limit-down': 5000,
    'speed-limit-up-enabled': false,
    'speed-limit-up': 0,
    'peer-limit-global': 300,
    'alt-speed-enabled': false,
    'alt-speed-time-enabled': false,
    'alt-speed-up': 50,
  };
  await setupBaseRpc(page, sessionWrites, sessionState);

  let policy = makePolicy({
    enabled: false,
    phase: 'off',
    status: 'off',
    runtime: {
      ...makePolicy().runtime,
      effective_speed_kbps: 0,
      effective_unlimited: false,
      effective_source: '',
    },
  });

  await page.route('**/transmission/helper/v1/**', async (route) => {
    const url = route.request().url();
    if (url.endsWith('/health')) {
      return route.fulfill({ json: { service: 'twui-helper', version: '1.1.0', api: 1 } });
    }
    if (url.endsWith('/status')) {
      return route.fulfill({
        json: {
          service: 'twui-helper',
          version: '1.1.0',
          api: 1,
          capabilities: ['relocation', 'upload-policy'],
          enabled: true,
          limit_mbps: 0,
          delete_source_default: true,
          roots: [],
          active_jobs: 0,
          attention_jobs: 0,
        },
      });
    }
    if (url.endsWith('/upload-policy')) {
      return route.fulfill({ json: policy });
    }
    return route.fulfill({ json: { jobs: [], batches: [], next_before: '' } });
  });

  await openBandwidthTab(page, 'zh-CN');
  // 1. phase=off with unlimited session -> shows "不限速", NEVER "0 KB/s", NO error alert
  await expect(page.getByTestId('upload-policy-effective-speed')).toContainText('不限速');
  await expect(page.getByTestId('upload-policy-effective-speed')).not.toContainText('0 KB/s');
  await expect(page.getByTestId('upload-policy-unlimited-warning')).toHaveCount(0);

  // 2. active & overridden with effective_unlimited -> shows unlimited warning + alt-speed reason (NOT period)
  policy = makePolicy({
    enabled: true,
    phase: 'active',
    status: 'overridden',
    runtime: {
      ...makePolicy().runtime,
      target_speed_kbps: 400,
      target_peer_limit: 200,
      limiting_layer: 'period',
      effective_speed_kbps: 0,
      effective_unlimited: true,
      effective_source: 'alt_speed',
    },
  });
  await page.getByTestId('upload-policy-refresh').click();
  await expect(page.getByTestId('upload-policy-unlimited-warning')).toBeVisible();
  await expect(page.getByTestId('upload-policy-effective-speed')).toContainText('不限速');
  await expect(page.getByTestId('upload-policy-limiting-reason')).toContainText('备用限速');
  await expect(page.getByTestId('upload-policy-limiting-reason')).not.toContainText('时段');
});

test('advanced settings validation, server 400, history CSV, acceptance report, and 390px mobile layout', async ({
  page,
}) => {
  const sessionWrites: any[] = [];
  const sessionState = {
    version: '4.1.5',
    'rpc-version': 19,
    'download-dir': '/downloads',
    'speed-limit-down-enabled': false,
    'speed-limit-down': 5000,
    'speed-limit-up-enabled': true,
    'speed-limit-up': 185,
    'peer-limit-global': 200,
    'alt-speed-enabled': false,
    'alt-speed-time-enabled': false,
  };
  await setupBaseRpc(page, sessionWrites, sessionState);

  let policy = makePolicy({
    enabled: true,
    phase: 'active',
    status: 'ok',
    runtime: {
      ...makePolicy().runtime,
      target_speed_kbps: 185,
      effective_speed_kbps: 185,
      limiting_layer: 'daily',
    },
  });
  let rejectNextConfig = true;
  let lastReportHours = 0;

  await page.route('**/transmission/helper/v1/**', async (route) => {
    const url = route.request().url();
    const method = route.request().method();
    if (url.endsWith('/health')) {
      return route.fulfill({ json: { service: 'twui-helper', version: '1.1.0', api: 1 } });
    }
    if (url.endsWith('/status')) {
      return route.fulfill({
        json: {
          service: 'twui-helper',
          version: '1.1.0',
          api: 1,
          capabilities: ['relocation', 'upload-policy'],
          enabled: true,
          limit_mbps: 0,
          delete_source_default: true,
          roots: [],
          active_jobs: 0,
          attention_jobs: 0,
        },
      });
    }
    if (url.includes('/upload-policy/history')) {
      return route.fulfill({
        json: {
          days: 90,
          items: [
            {
              date: '2026-12-18',
              raw_bytes: 5_000_000_000,
              estimated_bytes: 5_500_000_000,
              estimated_raw_bytes: 500_000_000,
              has_estimated: true,
            },
          ],
        },
      });
    }
    if (url.includes('/upload-policy/audit/report')) {
      const parsed = new URL(url);
      lastReportHours = Number(parsed.searchParams.get('hours') || 48);
      return route.fulfill({ json: makeReport(lastReportHours) });
    }
    if (url.includes('/upload-policy/audit')) {
      return route.fulfill({
        status: 200,
        contentType: 'application/x-ndjson; charset=utf-8',
        body: '{"v":1,"type":"event","ts":"2026-12-18T16:00:00Z"}\n',
      });
    }
    if (url.endsWith('/upload-policy') && method === 'GET') {
      return route.fulfill({ json: policy });
    }
    if (url.endsWith('/upload-policy') && method === 'PUT') {
      const body = route.request().postDataJSON();
      if (body.config && rejectNextConfig) {
        rejectNextConfig = false;
        return route.fulfill({
          status: 400,
          json: {
            error: {
              code: 'invalid_policy',
              message: 'daily.budget_bytes too low for floor_kbps',
            },
          },
        });
      }
      if (body.reset_defaults) {
        policy = { ...policy, config: makeDefaultConfig() };
      }
      return route.fulfill({ json: policy });
    }
    return route.fulfill({ json: { jobs: [], batches: [], next_before: '' } });
  });

  await openBandwidthTab(page, 'zh-CN');

  // Advanced settings collapsed by default
  await expect(page.getByTestId('upload-policy-save-advanced')).toBeHidden();
  await page
    .getByTestId('upload-policy-advanced-panel')
    .locator('.n-collapse-item__header')
    .click();
  await expect(page.getByTestId('upload-policy-save-advanced')).toBeVisible();

  // Client validation blocks invalid daily budget (5 GB < 8.748 GB at 30 KB/s floor)
  const dailyInput = page.getByTestId('upload-policy-input-daily-gb').locator('input');
  await dailyInput.fill('5');
  await dailyInput.blur();
  await expect(page.getByTestId('upload-policy-validation-errors')).toBeVisible();
  await expect(page.getByTestId('upload-policy-save-advanced')).toBeDisabled();

  // Valid value triggers save -> first attempt returns server 400 and shows error
  await dailyInput.fill('12');
  await dailyInput.blur();
  await expect(page.getByTestId('upload-policy-validation-errors')).toBeHidden();
  await page.getByTestId('upload-policy-save-advanced').click();
  await expect(page.getByTestId('upload-policy-config-error')).toContainText('daily.budget_bytes');

  // Restore defaults requires confirmation
  await page.getByTestId('upload-policy-reset-defaults').click();
  await expect(page.getByTestId('upload-policy-reset-confirm-modal')).toBeVisible();
  await page.getByTestId('upload-policy-reset-confirm-btn').click();
  await expect(page.getByTestId('upload-policy-reset-confirm-modal')).toBeHidden();

  // History table & CSV
  await page.getByTestId('upload-policy-history-panel').locator('.n-collapse-item__header').click();
  await expect(page.getByTestId('upload-policy-history-table')).toContainText('2026-12-18');
  await expect(page.getByTestId('upload-policy-history-table')).toContainText('5.00 GB');
  await expect(page.getByTestId('upload-policy-export-csv')).toBeEnabled();

  // Acceptance report
  await page.getByTestId('upload-policy-report-panel').locator('.n-collapse-item__header').click();
  await expect(page.getByTestId('upload-policy-report-disclaimer')).toContainText(
    '不代表运营商不会限速',
  );
  const verdict = page.getByTestId('upload-policy-report-verdict');
  await expect(verdict).toHaveAttribute('data-verdict', 'insufficient');
  await expect(verdict).not.toHaveClass(/success/);
  // Checks sorted: fail first, then warn, then not_covered, then pass
  const checkIds = await page
    .locator('[data-testid="upload-policy-report-checks"] > li')
    .evaluateAll((els) => els.map((el) => el.getAttribute('data-check-id')));
  expect(checkIds).toEqual([
    'state_anomalies',
    'data_coverage',
    'window_30d',
    'unlimited_duration',
  ]);
  await expect(page.getByTestId('upload-policy-check-level-window_30d')).not.toHaveClass(/success/);

  // Mobile 390px: no horizontal overflow
  await page.setViewportSize({ width: 390, height: 844 });
  await page.waitForTimeout(100);
  const overflow = await page.evaluate(() => {
    const dialog = document.querySelector('.settings-dialog');
    return {
      docOverflow: document.documentElement.scrollWidth - document.documentElement.clientWidth,
      dialogOverflow: dialog ? dialog.scrollWidth - dialog.clientWidth : 0,
    };
  });
  expect(overflow.docOverflow).toBeLessThanOrEqual(1);
  expect(overflow.dialogOverflow).toBeLessThanOrEqual(1);
});
