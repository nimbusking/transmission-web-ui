import { expect, test, type Page } from '@playwright/test';

interface MockTorrent {
  id: number;
  hashString: string;
  name: string;
  downloadDir: string;
  status: number;
  totalSize?: number;
  percentDone?: number;
  files?: { name: string; length: number; bytesCompleted: number }[];
  fileStats?: { bytesCompleted: number; wanted: boolean; priority: number }[];
}

function makeTorrents(count = 5): MockTorrent[] {
  return Array.from({ length: count }, (_, idx) => ({
    id: idx + 1,
    hashString: String(idx + 1).repeat(40),
    name: `Transfer ${idx + 1}`,
    downloadDir: '/srv/twui-a',
    status: 6,
    totalSize: (idx + 1) * 10 * 1024 * 1024,
    percentDone: idx === 4 ? 0.5 : 1,
    files: [{ name: `file-${idx + 1}.bin`, length: 1024, bytesCompleted: 1024 }],
    fileStats: [{ bytesCompleted: 1024, wanted: true, priority: 0 }],
  }));
}

async function setupRpc(
  page: Page,
  rows: MockTorrent[],
  onWrite?: (
    method: string,
    args: Record<string, any>,
  ) => Promise<'timeout' | void> | 'timeout' | void,
) {
  await page.route('**/app-config.json', (route) =>
    route.fulfill({ json: { rpcUrl: '../rpc', refreshIntervalMs: 60000 } }),
  );
  await page.route('**/rpc', async (route) => {
    const body = route.request().postDataJSON();
    if (
      [
        'torrent-set-location',
        'torrent-verify',
        'torrent-remove',
        'torrent-start',
        'torrent-stop',
        'torrent-rename-path',
      ].includes(body.method)
    ) {
      const decision = await onWrite?.(body.method, body.arguments ?? {});
      if (decision === 'timeout') {
        await route.abort('timedout');
        return;
      }
    }
    let args: Record<string, unknown> = {};
    if (body.method === 'session-get') {
      args = { version: '4.1.5', 'rpc-version': 19, 'download-dir': '/srv/twui-a' };
    } else if (body.method === 'torrent-get') {
      const ids = body.arguments?.ids;
      const list = Array.isArray(ids)
        ? rows.filter((r) => ids.includes(r.id) || ids.includes(r.hashString))
        : rows;
      args = { torrents: list };
    } else if (body.method === 'session-stats') {
      args = { downloadSpeed: 0, uploadSpeed: 0 };
    } else if (body.method === 'free-space') {
      args = { 'size-bytes': 10 * 1024 * 1024 * 1024 };
    }
    await route.fulfill({ json: { result: 'success', tag: body.tag, arguments: args } });
  });
}

async function signIn(page: Page, lang = 'zh-CN') {
  await page.goto(`/?lang=${lang}`);
  const loginBtn = page.getByRole('button', {
    name: lang === 'zh-CN' ? '进入工作台' : 'Enter workspace',
    exact: true,
  });
  const connection = page.locator('.connection');
  await expect(loginBtn.or(connection)).toBeVisible({ timeout: 15000 });
  if (await loginBtn.isVisible()) {
    await page.getByLabel(lang === 'zh-CN' ? '用户名' : 'Username', { exact: true }).fill('lab');
    await page
      .getByLabel(lang === 'zh-CN' ? '密码' : 'Password', { exact: true })
      .fill('lab-only-password');
    await loginBtn.click();
  }
  await expect(connection).toContainText(lang === 'zh-CN' ? '已连接' : 'Connected', {
    timeout: 15000,
  });
}

test('settings extra tab displays all six helper states, root guidance, and setting save/error retention', async ({
  page,
}) => {
  const rows = makeTorrents(1);
  await setupRpc(page, rows);

  type Mode = 'absent' | 'offline' | 'unauthorized' | 'incompatible' | 'disabled' | 'ready';
  let mode: Mode = 'absent';
  let statusCalls = 0;
  let helperSettings = { enabled: true, limit_mbps: 15, delete_source_default: true };
  let failNextPut = false;

  await page.route('**/transmission/helper/v1/**', async (route) => {
    const url = route.request().url();
    const method = route.request().method();
    if (url.endsWith('/health')) {
      if (mode === 'absent') return route.fulfill({ status: 404, body: 'not found' });
      if (mode === 'offline') return route.fulfill({ status: 503, body: 'offline' });
      if (mode === 'incompatible')
        return route.fulfill({ json: { service: 'twui-helper', version: '2.0.0', api: 2 } });
      return route.fulfill({ json: { service: 'twui-helper', version: '1.0.0', api: 1 } });
    }
    if (url.endsWith('/status')) {
      statusCalls++;
      if (mode === 'unauthorized')
        return route.fulfill({
          status: 401,
          json: { error: { code: 'unauthorized', message: 'rejected' } },
        });
      return route.fulfill({
        json: {
          service: 'twui-helper',
          version: '1.0.0',
          api: 1,
          enabled: mode === 'disabled' ? false : helperSettings.enabled,
          limit_mbps: helperSettings.limit_mbps,
          delete_source_default: helperSettings.delete_source_default,
          roots: [
            { path: '/srv/twui-a', status: 'ok' },
            { path: '/volumeUSB1/usb1', status: 'missing', error: 'no such file' },
            { path: '/volume1/private', status: 'denied', error: 'permission denied' },
          ],
          active_jobs: 0,
          attention_jobs: 0,
        },
      });
    }
    if (url.endsWith('/settings') && method === 'PUT') {
      if (failNextPut) {
        failNextPut = false;
        return route.fulfill({
          status: 400,
          json: { error: { code: 'invalid_settings', message: 'limit_mbps invalid' } },
        });
      }
      const patch = route.request().postDataJSON();
      helperSettings = { ...helperSettings, ...patch };
      return route.fulfill({ json: helperSettings });
    }
    if (url.includes('/relocations/batches')) {
      return route.fulfill({ json: { batches: [], next_before: '' } });
    }
    if (url.includes('/relocations')) {
      return route.fulfill({ json: { jobs: [] } });
    }
    return route.fulfill({ status: 404, body: 'missing' });
  });

  const openExtra = async () => {
    await page.getByRole('button', { name: '设置', exact: true }).click();
    await page.locator('.n-tabs-tab').getByText('额外设置', { exact: true }).click();
    return page.getByTestId('helper-settings');
  };

  // 1. absent: zero new entries, only install guide link.
  await signIn(page, 'zh-CN');
  await expect(page.getByTestId('toolbar-relocations')).toHaveCount(0);
  await expect(page.getByTestId('statusbar-relocation')).toHaveCount(0);
  let section = await openExtra();
  await expect(section.getByTestId('helper-state')).toContainText('未安装');
  await expect(section.getByTestId('helper-install-guide')).toHaveAttribute(
    'href',
    /docs\/helper\.md$/,
  );
  await expect(section.getByTestId('helper-save-settings')).toHaveCount(0);
  await page.keyboard.press('Escape');

  // 2. incompatible: must not call /status.
  mode = 'incompatible';
  statusCalls = 0;
  await page.reload();
  await expect(page.locator('.connection')).toContainText('已连接');
  section = await openExtra();
  await expect(section.getByTestId('helper-state')).toContainText('版本不兼容');
  await expect(section).toContainText('升级');
  expect(statusCalls).toBe(0);
  await page.keyboard.press('Escape');

  // 3. offline
  mode = 'offline';
  await page.reload();
  await expect(page.locator('.connection')).toContainText('已连接');
  section = await openExtra();
  await expect(section.getByTestId('helper-state')).toContainText('离线');
  await page.keyboard.press('Escape');

  // 4. unauthorized
  mode = 'unauthorized';
  await page.reload();
  await expect(page.locator('.connection')).toContainText('已连接');
  section = await openExtra();
  await expect(section.getByTestId('helper-state')).toContainText('认证失败');
  await page.keyboard.press('Escape');

  // 5. disabled (idle: no toolbar entry, no statusbar badge, settings still has view jobs button)
  mode = 'disabled';
  await page.reload();
  await expect(page.locator('.connection')).toContainText('已连接');
  await expect(page.getByTestId('toolbar-relocations')).toHaveCount(0);
  await expect(page.getByTestId('statusbar-relocation')).toHaveCount(0);
  section = await openExtra();
  await expect(section.getByTestId('helper-state')).toContainText('已停用');
  await expect(section.getByTestId('helper-save-settings')).toBeVisible();
  await expect(section.getByTestId('helper-view-jobs')).toBeVisible();
  await page.keyboard.press('Escape');

  // 6. ready (idle: toolbar entry visible, statusbar badge hidden) + root guidance + save/error retention.
  mode = 'ready';
  await page.reload();
  await expect(page.locator('.connection')).toContainText('已连接');
  await expect(page.getByTestId('toolbar-relocations')).toBeVisible();
  await expect(page.getByTestId('statusbar-relocation')).toHaveCount(0);
  section = await openExtra();
  await expect(section.getByTestId('helper-state')).toContainText('已就绪');
  await expect(section.getByTestId('helper-version')).toContainText('1.0.0');
  await expect(section.locator('[data-root-status="missing"]')).toContainText('挂载');
  await expect(section.locator('[data-root-status="denied"]')).toContainText('共享文件夹');

  const limitInput = section.getByRole('textbox', { name: /限速/ });
  await expect(limitInput).toHaveValue('15');
  await limitInput.fill('40');
  await section.getByTestId('helper-save-settings').click();
  await expect(limitInput).toHaveValue('40');
  expect(helperSettings.limit_mbps).toBe(40);

  failNextPut = true;
  await limitInput.fill('99');
  await section.getByTestId('helper-save-settings').click();
  await expect(section.getByTestId('helper-settings-error')).toContainText('limit_mbps invalid');
  await expect(limitInput).toHaveValue('40');
});

test('mixed batch preflight grouping submits background batch before native same-fs items and opens panel', async ({
  page,
}) => {
  const rows = makeTorrents(5);
  const events: string[] = [];
  let submittedPayload: any = null;
  let jobs: any[] = [];

  await setupRpc(page, rows, (method, args) => {
    events.push(`rpc:${method}:${(args.ids ?? []).join(',')}`);
  });

  await page.route('**/transmission/helper/v1/**', async (route) => {
    const url = route.request().url();
    const method = route.request().method();
    if (url.endsWith('/health'))
      return route.fulfill({ json: { service: 'twui-helper', version: '1.0.0', api: 1 } });
    if (url.endsWith('/status'))
      return route.fulfill({
        json: {
          service: 'twui-helper',
          version: '1.0.0',
          api: 1,
          enabled: true,
          limit_mbps: 0,
          delete_source_default: true,
          roots: [
            { path: '/srv/twui-a', status: 'ok' },
            { path: '/srv/twui-b', status: 'ok' },
          ],
          active_jobs: jobs.length,
          attention_jobs: 0,
        },
      });
    if (url.endsWith('/relocations/preflight')) {
      return route.fulfill({
        json: {
          target: '/srv/twui-b',
          target_free_bytes: 500 * 1024 * 1024 * 1024,
          total_bytes: 150 * 1024 * 1024,
          helper_bytes: 90 * 1024 * 1024,
          summary: {
            total: 5,
            helper: 3,
            native_same_fs: 1,
            unsupported: 1,
            helper_bytes: 90 * 1024 * 1024,
          },
          items: [
            { hash: '1'.repeat(40), name: 'Transfer 1', route: 'helper', bytes: 30 * 1024 * 1024 },
            { hash: '2'.repeat(40), name: 'Transfer 2', route: 'helper', bytes: 30 * 1024 * 1024 },
            { hash: '3'.repeat(40), name: 'Transfer 3', route: 'helper', bytes: 30 * 1024 * 1024 },
            {
              hash: '4'.repeat(40),
              name: 'Transfer 4',
              route: 'native_same_fs',
              bytes: 30 * 1024 * 1024,
            },
            {
              hash: '5'.repeat(40),
              name: 'Transfer 5',
              route: 'unsupported',
              reason: 'incomplete',
              bytes: 30 * 1024 * 1024,
            },
          ],
        },
      });
    }
    if (url.endsWith('/relocations') && method === 'POST') {
      submittedPayload = route.request().postDataJSON();
      events.push(`helper:submit:${submittedPayload.hashes.length}`);
      jobs = submittedPayload.hashes.map((hash: string, i: number) => ({
        id: `job-${i + 1}`,
        batch_id: 'batch-mix',
        hash,
        name: `Transfer ${i + 1}`,
        source_dir: '/srv/twui-a',
        target_dir: '/srv/twui-b',
        verify: submittedPayload.verify,
        delete_source: submittedPayload.delete_source,
        phase: i === 0 ? 'copying' : 'queued',
        total_bytes: 30 * 1024 * 1024,
        copied_bytes: i === 0 ? 15 * 1024 * 1024 : 0,
        speed_bps: i === 0 ? 5 * 1024 * 1024 : 0,
        eta_seconds: i === 0 ? 3 : 0,
        created_at: '2026-12-16T00:00:00Z',
        updated_at: '2026-12-16T00:00:00Z',
      }));
      return route.fulfill({
        status: 202,
        json: { batch_id: 'batch-mix', request_id: submittedPayload.request_id, jobs },
      });
    }
    if (url.includes('/relocations/job-')) {
      const id = url.split('/').at(-1);
      const found = jobs.find((j) => j.id === id) ?? jobs[0];
      return route.fulfill({
        json: { ...found, events: [{ at: '2026-12-16T00:00:01Z', msg: 'copying started' }] },
      });
    }
    if (url.includes('/relocations/batches')) {
      return route.fulfill({ json: { batches: [], next_before: '' } });
    }
    if (url.includes('/relocations?state=attention')) {
      return route.fulfill({ json: { jobs: [] } });
    }
    if (url.includes('/relocations')) {
      return route.fulfill({ json: { jobs } });
    }
    return route.fulfill({ status: 404, body: 'missing' });
  });

  await signIn(page, 'zh-CN');
  await page.getByRole('checkbox', { name: '全选当前页', exact: true }).check();
  await page.locator('.toolbar').getByRole('button', { name: '更改目录', exact: true }).click();
  const dialog = page.getByRole('dialog');
  await dialog.getByRole('textbox', { name: '保存目录', exact: true }).fill('/srv/twui-b');
  await dialog.getByRole('checkbox', { name: '将文件移动到新目录' }).check();

  await expect(dialog.getByTestId('preflight-group-helper')).toContainText('3 项');
  await expect(dialog.getByTestId('preflight-group-helper')).toContainText('90.0 MB');
  await expect(dialog.getByTestId('preflight-group-same-fs')).toContainText('1 项');
  await expect(dialog.getByTestId('preflight-group-unsupported')).toContainText('未下载完成');
  await expect(dialog.getByRole('checkbox', { name: '完成后删除源文件' })).toBeChecked();

  // Check and uncheck native move for unsupported item to verify blocking warning.
  const nativeUnsupported = dialog.getByRole('checkbox', { name: /改用 Transmission 原生移动/ });
  await nativeUnsupported.check();
  await expect(dialog.getByTestId('preflight-native-warning')).toBeVisible();
  await nativeUnsupported.uncheck();

  await dialog.getByRole('button', { name: '确认', exact: true }).click();
  await expect(page.getByTestId('relocation-panel')).toBeVisible();

  // Background batch submitted strictly before native same-fs item; unsupported item skipped.
  expect(events).toEqual(['helper:submit:3', `rpc:torrent-set-location:${'4'.repeat(40)}`]);
  expect(submittedPayload.request_id).toBeTruthy();
  expect(submittedPayload.delete_source).toBe(true);
});

test('preflight failure falls back to native move requiring second confirmation', async ({
  page,
}) => {
  const rows = makeTorrents(2);
  const rpcMoves: string[] = [];

  await setupRpc(page, rows, (method, args) => {
    if (method === 'torrent-set-location') rpcMoves.push(...(args.ids ?? []));
  });

  await page.route('**/transmission/helper/v1/**', async (route) => {
    const url = route.request().url();
    if (url.endsWith('/health'))
      return route.fulfill({ json: { service: 'twui-helper', version: '1.0.0', api: 1 } });
    if (url.endsWith('/status'))
      return route.fulfill({
        json: {
          service: 'twui-helper',
          version: '1.0.0',
          api: 1,
          enabled: true,
          limit_mbps: 0,
          delete_source_default: true,
          roots: [{ path: '/srv/twui-a', status: 'ok' }],
          active_jobs: 0,
          attention_jobs: 0,
        },
      });
    if (url.endsWith('/relocations/preflight'))
      return route.fulfill({
        status: 503,
        json: { error: { code: 'rpc_error', message: 'daemon unreachable' } },
      });
    if (url.includes('/relocations/batches'))
      return route.fulfill({ json: { batches: [], next_before: '' } });
    return route.fulfill({ json: { jobs: [] } });
  });

  await signIn(page, 'zh-CN');
  await page.locator('[data-torrent-id="1"]').getByRole('checkbox').check();
  await page.locator('.toolbar').getByRole('button', { name: '更改目录', exact: true }).click();
  const dialog = page.getByRole('dialog');
  await dialog.getByRole('textbox', { name: '保存目录', exact: true }).fill('/srv/twui-b');
  await dialog.getByRole('checkbox', { name: '将文件移动到新目录' }).check();

  await expect(dialog.getByTestId('preflight-fallback')).toContainText('daemon unreachable');
  expect(rpcMoves).toEqual([]);

  // User confirms again on native flow.
  await dialog.getByRole('button', { name: '确认', exact: true }).click();
  await expect(dialog).toHaveCount(0);
  expect(rpcMoves).toEqual(['1'.repeat(40)]);
});

test('D12 native move stops on first unknown outcome and distinguishes confirmed, unknown, unsent', async ({
  page,
}) => {
  const rows = makeTorrents(5);
  const sentIds: string[] = [];

  await setupRpc(page, rows, (method, args) => {
    if (method === 'torrent-set-location') {
      sentIds.push(...(args.ids ?? []));
      return 'timeout';
    }
  });
  await page.route('**/transmission/helper/v1/**', (route) =>
    route.fulfill({ status: 404, body: 'not found' }),
  );

  await signIn(page, 'zh-CN');
  await page.getByRole('checkbox', { name: '全选当前页', exact: true }).check();
  await page.locator('.toolbar').getByRole('button', { name: '更改目录', exact: true }).click();
  const dialog = page.getByRole('dialog');
  await dialog.getByRole('textbox', { name: '保存目录', exact: true }).fill('/srv/twui-b');
  await dialog.getByRole('checkbox', { name: '将文件移动到新目录' }).check();
  await dialog.getByRole('button', { name: '确认', exact: true }).click();

  const outcome = dialog.getByTestId('move-outcome');
  await expect(outcome).toBeVisible();
  await expect(outcome).toContainText('结果未知，请待 Transmission 恢复后核对目录');
  await expect(outcome).toContainText('未发送 (4)');
  await expect(dialog.getByRole('button', { name: '确认', exact: true })).toBeDisabled();
  expect(sentIds).toEqual(['1'.repeat(40)]);
});

test('relocation panel offline notice, snapshot retention, phases, terminal residuals, reopen restore, and task locks', async ({
  page,
}) => {
  const rows = makeTorrents(3);
  await setupRpc(page, rows);

  let helperOffline = false;
  const activeJobs = [
    {
      id: 'job-copy',
      batch_id: 'b-panel',
      hash: '1'.repeat(40),
      name: 'Transfer 1',
      source_dir: '/srv/twui-a',
      target_dir: '/srv/twui-b',
      verify: true,
      delete_source: true,
      phase: 'copying',
      total_bytes: 100 * 1024 * 1024,
      copied_bytes: 40 * 1024 * 1024,
      speed_bps: 10 * 1024 * 1024,
      eta_seconds: 6,
      created_at: '2026-12-16T00:00:00Z',
      updated_at: '2026-12-16T00:00:05Z',
    },
    {
      id: 'job-switch',
      batch_id: 'b-panel',
      hash: '2'.repeat(40),
      name: 'Transfer 2',
      source_dir: '/srv/twui-a',
      target_dir: '/srv/twui-b',
      verify: false,
      delete_source: true,
      phase: 'switching',
      total_bytes: 50 * 1024 * 1024,
      copied_bytes: 50 * 1024 * 1024,
      created_at: '2026-12-16T00:00:01Z',
      updated_at: '2026-12-16T00:00:06Z',
    },
  ];
  const attentionJobs = [
    {
      id: 'job-warn',
      batch_id: 'b-old',
      hash: '3'.repeat(40),
      name: 'Transfer 3',
      source_dir: '/srv/twui-a',
      target_dir: '/srv/twui-b',
      verify: false,
      delete_source: true,
      phase: 'done_with_warnings',
      error: '',
      warnings: ['could not remove leftover file'],
      residual_files: ['/srv/twui-a/Transfer 3/leftover.tmp'],
      total_bytes: 20 * 1024 * 1024,
      copied_bytes: 20 * 1024 * 1024,
      created_at: '2026-12-15T23:00:00Z',
      updated_at: '2026-12-15T23:05:00Z',
    },
  ];
  const allJobs = [...activeJobs, ...attentionJobs];

  await page.route('**/transmission/helper/v1/**', async (route) => {
    const url = route.request().url();
    if (helperOffline) return route.fulfill({ status: 503, body: 'offline' });
    if (url.endsWith('/health'))
      return route.fulfill({ json: { service: 'twui-helper', version: '1.0.0', api: 1 } });
    if (url.endsWith('/status'))
      return route.fulfill({
        json: {
          service: 'twui-helper',
          version: '1.0.0',
          api: 1,
          enabled: true,
          limit_mbps: 0,
          delete_source_default: true,
          roots: [{ path: '/srv/twui-a', status: 'ok' }],
          active_jobs: activeJobs.length,
          attention_jobs: attentionJobs.length,
        },
      });
    if (url.includes('/relocations/batches'))
      return route.fulfill({ json: { batches: [], next_before: '' } });
    if (url.includes('/relocations?state=attention'))
      return route.fulfill({ json: { jobs: attentionJobs } });
    if (url.includes('/relocations?state=active'))
      return route.fulfill({ json: { jobs: activeJobs } });
    if (url.includes('/relocations/job-')) {
      const id = url.split('/').at(-1);
      const found = allJobs.find((j) => j.id === id) ?? allJobs[0];
      return route.fulfill({
        json: { ...found, events: [{ at: '2026-12-16T00:00:02Z', msg: 'phase updated' }] },
      });
    }
    return route.fulfill({
      status: 400,
      json: { error: { code: 'invalid_request', message: 'bad' } },
    });
  });

  await signIn(page, 'zh-CN');

  // Task lock tags on table rows and detail pane.
  await expect(page.locator('[data-torrent-id="1"] [data-relocating-tag]')).toContainText('迁移中');
  await expect(page.locator('[data-torrent-id="2"] [data-relocating-tag]')).toContainText('迁移中');
  await expect(page.locator('[data-torrent-id="3"] [data-relocating-tag]')).toHaveCount(0);

  // Batch selection including a locked task disables restricted toolbar actions & shows explicit notice.
  await page.locator('[data-torrent-id="1"]').getByRole('checkbox').check();
  await page.locator('[data-torrent-id="3"]').getByRole('checkbox').check();
  await expect(page.getByTestId('relocation-lock-notice')).toContainText('正在后台迁移中');
  const toolbar = page.locator('.toolbar');
  for (const name of ['移除', '更改目录', '重命名', '校验数据']) {
    await expect(toolbar.getByRole('button', { name, exact: true })).toBeDisabled();
  }
  await expect(toolbar.getByRole('button', { name: '开始', exact: true })).toBeEnabled();
  await expect(toolbar.getByRole('button', { name: '暂停', exact: true })).toBeEnabled();

  // Context menu disables locked actions and keeps start/stop enabled.
  await page.locator('[data-torrent-id="1"] .torrent-name').click({ button: 'right' });
  const menu = page.locator('.n-dropdown-menu');
  await expect(
    menu.locator('.n-dropdown-option-body--disabled', { hasText: '移除' }),
  ).toBeVisible();
  await expect(
    menu.locator('.n-dropdown-option-body--disabled', { hasText: '更改目录' }),
  ).toBeVisible();
  await expect(
    menu.locator('.n-dropdown-option-body--disabled', { hasText: '查找已有数据' }),
  ).toBeVisible();
  await page.keyboard.press('Escape');

  // Detail pane shows relocating tag and disables file rename.
  await page.locator('[data-torrent-id="1"] .torrent-name').click();
  await expect(page.getByTestId('detail-relocating-tag')).toContainText('迁移中');
  await page.locator('.detail-pane').getByRole('tab', { name: '文件', exact: true }).click();
  await expect(
    page.locator('.detail-pane').getByRole('button', { name: '重命名', exact: true }),
  ).toBeDisabled();

  // Open relocation panel via statusbar badge.
  await expect(page.getByTestId('statusbar-relocation')).toContainText('迁移 0/2');
  await page.getByTestId('statusbar-relocation').click();
  const panel = page.getByTestId('relocation-panel');
  await expect(panel).toBeVisible();

  // copying has cancel button; switching does NOT have cancel button and does not claim completed.
  const copyCard = panel.locator('[data-relocation-job="job-copy"]');
  const switchCard = panel.locator('[data-relocation-job="job-switch"]');
  const warnCard = panel.locator('[data-relocation-job="job-warn"]');
  await expect(copyCard.getByTestId('relocation-cancel-btn')).toBeVisible();
  await expect(switchCard.getByTestId('relocation-job-phase')).toContainText('正在切换目录');
  await expect(switchCard.getByTestId('relocation-cancel-btn')).toHaveCount(0);
  await expect(warnCard.getByTestId('relocation-residuals')).toContainText(
    '/srv/twui-a/Transfer 3/leftover.tmp',
  );

  // Offline mid-flight keeps snapshot and shows D11 required text.
  helperOffline = true;
  await panel.getByRole('button', { name: '刷新', exact: true }).click();
  await expect(panel.getByTestId('relocation-offline-alert')).toContainText(
    '后台服务离线，作业会在服务恢复后继续，不会重复提交',
  );
  await expect(copyCard).toBeVisible();

  // Reopen page recovers server job list without resubmitting.
  helperOffline = false;
  await page.reload();
  await expect(page.locator('.connection')).toContainText('已连接');
  await page.getByTestId('toolbar-relocations').click();
  await expect(
    page.getByTestId('relocation-panel').locator('[data-relocation-job="job-copy"]'),
  ).toBeVisible();
});

test('supports English/Chinese switching, narrow viewport without horizontal overflow, and light/dark screenshots', async ({
  page,
}, testInfo) => {
  const rows = makeTorrents(2);
  await setupRpc(page, rows);
  await page.route('**/transmission/helper/v1/**', async (route) => {
    const url = route.request().url();
    if (url.endsWith('/health'))
      return route.fulfill({ json: { service: 'twui-helper', version: '1.0.0', api: 1 } });
    if (url.endsWith('/status'))
      return route.fulfill({
        json: {
          service: 'twui-helper',
          version: '1.0.0',
          api: 1,
          enabled: true,
          limit_mbps: 0,
          delete_source_default: true,
          roots: [{ path: '/srv/twui-a', status: 'ok' }],
          active_jobs: 1,
          attention_jobs: 0,
        },
      });
    if (url.includes('/relocations/batches'))
      return route.fulfill({ json: { batches: [], next_before: '' } });
    if (url.includes('/relocations?state=attention')) return route.fulfill({ json: { jobs: [] } });
    return route.fulfill({
      json: {
        jobs: [
          {
            id: 'job-en',
            batch_id: 'b-en',
            hash: '1'.repeat(40),
            name: 'Transfer 1',
            source_dir: '/srv/twui-a',
            target_dir: '/srv/twui-b',
            verify: false,
            delete_source: true,
            phase: 'copying',
            total_bytes: 100 * 1024 * 1024,
            copied_bytes: 50 * 1024 * 1024,
            speed_bps: 10 * 1024 * 1024,
            eta_seconds: 5,
            created_at: '2026-12-16T00:00:00Z',
            updated_at: '2026-12-16T00:00:05Z',
          },
        ],
      },
    });
  });

  // English + narrow viewport (390px) + light/dark themes.
  await page.setViewportSize({ width: 390, height: 800 });
  for (const mode of ['light', 'dark'] as const) {
    await page.emulateMedia({ colorScheme: mode });
    await signIn(page, 'en');
    await expect(page.getByTestId('statusbar-relocation')).toContainText('Relocating 0/1');
    await page.getByTestId('statusbar-relocation').click();
    const panel = page.getByTestId('relocation-panel');
    await expect(panel).toContainText('Background relocation jobs');
    await expect(panel).toContainText('Copying');
    const overflow = await page.evaluate(
      () => document.documentElement.scrollWidth > window.innerWidth,
    );
    expect(overflow).toBe(false);
    await testInfo.attach(`relocation-panel-${mode}-390.png`, {
      body: await page.screenshot(),
      contentType: 'image/png',
    });
    await page.keyboard.press('Escape');
    await expect(panel).toHaveCount(0);
  }
});

test('active job completion shows 5s done badge then hides, and finished batch collapses under Recent', async ({
  page,
}) => {
  const rows = makeTorrents(1);
  await setupRpc(page, rows);

  let finished = false;
  const nowIso = new Date().toISOString();
  const activeJob = {
    id: 'job-finish',
    batch_id: 'b-finish',
    hash: '1'.repeat(40),
    name: 'Transfer 1',
    source_dir: '/srv/twui-a',
    target_dir: '/srv/twui-b',
    verify: false,
    delete_source: true,
    phase: 'copying',
    total_bytes: 20 * 1024 * 1024,
    copied_bytes: 10 * 1024 * 1024,
    speed_bps: 5 * 1024 * 1024,
    eta_seconds: 2,
    created_at: nowIso,
    updated_at: nowIso,
  };
  const finishedBatch = {
    batch_id: 'b-finish',
    target_dir: '/srv/twui-b',
    created_at: nowIso,
    finished_at: nowIso,
    total_bytes: 20 * 1024 * 1024,
    counts: { done: 1, done_with_warnings: 0, failed: 0, cancelled: 0, needs_review: 0 },
    jobs: [{ ...activeJob, phase: 'done', copied_bytes: 20 * 1024 * 1024 }],
  };

  await page.route('**/transmission/helper/v1/**', async (route) => {
    const url = route.request().url();
    if (url.endsWith('/health'))
      return route.fulfill({ json: { service: 'twui-helper', version: '1.0.0', api: 1 } });
    if (url.endsWith('/status'))
      return route.fulfill({
        json: {
          service: 'twui-helper',
          version: '1.0.0',
          api: 1,
          enabled: true,
          limit_mbps: 0,
          delete_source_default: true,
          roots: [{ path: '/srv/twui-a', status: 'ok' }],
          active_jobs: finished ? 0 : 1,
          attention_jobs: 0,
        },
      });
    if (url.includes('/relocations?state=active'))
      return route.fulfill({ json: { jobs: finished ? [] : [activeJob] } });
    if (url.includes('/relocations?state=attention')) return route.fulfill({ json: { jobs: [] } });
    if (url.includes('/relocations/batches'))
      return route.fulfill({
        json: { batches: finished ? [finishedBatch] : [], next_before: '' },
      });
    return route.fulfill({ json: { ...activeJob, events: [] } });
  });

  await signIn(page, 'zh-CN');
  const badge = page.getByTestId('statusbar-relocation');
  await expect(badge).toContainText('迁移 0/1');

  // Finish the job: next 2s poll detects completion -> shows "迁移完成" then hides after 5s.
  finished = true;
  await expect(badge).toContainText('迁移完成', { timeout: 6000 });
  await expect(badge).toHaveAttribute('data-relocation-badge', 'done');
  await expect(badge).toHaveCount(0, { timeout: 8000 });
  await expect(page.getByTestId('toolbar-relocations')).toBeVisible();

  // Open panel from toolbar -> finished batch is collapsed in Recent, expands on click.
  await page.getByTestId('toolbar-relocations').click();
  const panel = page.getByTestId('relocation-panel');
  const recentRow = panel
    .getByTestId('relocation-section-recent')
    .getByTestId('relocation-batch-row');
  await expect(recentRow).toContainText('/srv/twui-b');
  await expect(recentRow).toContainText('完成 1');
  await expect(recentRow.getByTestId('relocation-batch-jobs')).toHaveCount(0);
  await recentRow.getByTestId('relocation-batch-toggle').click();
  await expect(recentRow.getByTestId('relocation-batch-jobs')).toContainText('Transfer 1');
});

test('attention jobs can be acknowledged, clear finished prompts confirmation and preserves unacked jobs', async ({
  page,
}) => {
  const rows = makeTorrents(3);
  await setupRpc(page, rows);

  const nowIso = new Date().toISOString();
  let attentionJobs = [
    {
      id: 'job-fail',
      batch_id: 'b-att',
      hash: '1'.repeat(40),
      name: 'Transfer 1',
      source_dir: '/srv/twui-a',
      target_dir: '/srv/twui-b',
      verify: false,
      delete_source: true,
      phase: 'failed',
      error: 'target disk full',
      total_bytes: 10 * 1024 * 1024,
      copied_bytes: 0,
      created_at: nowIso,
      updated_at: nowIso,
    },
    {
      id: 'job-warn',
      batch_id: 'b-att',
      hash: '2'.repeat(40),
      name: 'Transfer 2',
      source_dir: '/srv/twui-a',
      target_dir: '/srv/twui-b',
      verify: false,
      delete_source: true,
      phase: 'done_with_warnings',
      warnings: ['could not remove file'],
      residual_files: ['/srv/twui-a/Transfer 2/remnant.bin'],
      total_bytes: 10 * 1024 * 1024,
      copied_bytes: 10 * 1024 * 1024,
      created_at: nowIso,
      updated_at: nowIso,
    },
  ];
  let recentBatches = [
    {
      batch_id: 'b-done-clear',
      target_dir: '/srv/twui-b/done',
      created_at: nowIso,
      finished_at: nowIso,
      total_bytes: 5 * 1024 * 1024,
      counts: { done: 1, done_with_warnings: 0, failed: 0, cancelled: 0, needs_review: 0 },
      jobs: [
        {
          id: 'job-done-clear',
          batch_id: 'b-done-clear',
          hash: '3'.repeat(40),
          name: 'Transfer 3',
          source_dir: '/srv/twui-a',
          target_dir: '/srv/twui-b/done',
          verify: false,
          delete_source: true,
          phase: 'done',
          total_bytes: 5 * 1024 * 1024,
          copied_bytes: 5 * 1024 * 1024,
          created_at: nowIso,
          updated_at: nowIso,
        },
      ],
    },
  ];
  let ackCount = 0;
  let clearCalls = 0;

  await page.route('**/transmission/helper/v1/**', async (route) => {
    const url = route.request().url();
    const method = route.request().method();
    if (url.endsWith('/health'))
      return route.fulfill({ json: { service: 'twui-helper', version: '1.0.0', api: 1 } });
    if (url.endsWith('/status'))
      return route.fulfill({
        json: {
          service: 'twui-helper',
          version: '1.0.0',
          api: 1,
          enabled: true,
          limit_mbps: 0,
          delete_source_default: true,
          roots: [{ path: '/srv/twui-a', status: 'ok' }],
          active_jobs: 0,
          attention_jobs: attentionJobs.length,
        },
      });
    if (url.includes('/relocations?state=active')) return route.fulfill({ json: { jobs: [] } });
    if (url.includes('/relocations?state=attention'))
      return route.fulfill({ json: { jobs: attentionJobs } });
    if (url.includes('/relocations/batches'))
      return route.fulfill({ json: { batches: recentBatches, next_before: '' } });
    const ackMatch = url.match(/\/relocations\/([^/]+)\/ack$/);
    if (ackMatch && method === 'POST') {
      ackCount++;
      const id = ackMatch[1];
      const found = attentionJobs.find((j) => j.id === id);
      attentionJobs = attentionJobs.filter((j) => j.id !== id);
      return route.fulfill({ json: { ...found, acknowledged_at: nowIso } });
    }
    if (url.endsWith('/relocations/clear') && method === 'POST') {
      clearCalls++;
      const removed = recentBatches.reduce((sum, b) => sum + b.jobs.length, 0);
      recentBatches = [];
      return route.fulfill({ json: { removed } });
    }
    return route.fulfill({ status: 404, body: 'missing' });
  });

  await signIn(page, 'zh-CN');
  const badge = page.getByTestId('statusbar-relocation');
  await expect(badge).toContainText('迁移 · 2 项需处理');
  await expect(badge).toHaveAttribute('data-relocation-badge', 'attention');

  await badge.click();
  const panel = page.getByTestId('relocation-panel');
  const attSection = panel.getByTestId('relocation-section-attention');
  await expect(attSection.locator('[data-relocation-job="job-fail"]')).toContainText(
    'target disk full',
  );
  await expect(attSection.locator('[data-relocation-job="job-warn"]')).toContainText(
    '/srv/twui-a/Transfer 2/remnant.bin',
  );

  // Acknowledge job-fail -> badge drops to 1.
  await attSection
    .locator('[data-relocation-job="job-fail"]')
    .getByTestId('relocation-ack-btn')
    .click();
  expect(ackCount).toBe(1);
  await expect(attSection.locator('[data-relocation-job="job-fail"]')).toHaveCount(0);
  await expect(badge).toContainText('迁移 · 1 项需处理');

  // Clear finished with confirmation dialog -> removes recent done batch, keeps unacked job-warn.
  await expect(panel.getByTestId('relocation-section-recent')).toBeVisible();
  await panel.getByTestId('relocation-clear-btn').click();
  const confirmDialog = page.getByTestId('relocation-clear-confirm');
  await expect(confirmDialog).toBeVisible();
  await confirmDialog.getByTestId('relocation-clear-confirm-btn').click();
  expect(clearCalls).toBe(1);
  await expect(panel.getByTestId('relocation-section-recent')).toHaveCount(0);
  await expect(attSection.locator('[data-relocation-job="job-warn"]')).toBeVisible();
  await expect(page.getByText('已清除 1 条迁移记录')).toBeVisible();

  // Acknowledge remaining job-warn -> statusbar badge hides.
  await attSection
    .locator('[data-relocation-job="job-warn"]')
    .getByTestId('relocation-ack-btn')
    .click();
  await expect(panel.getByTestId('relocation-section-attention')).toHaveCount(0);
  await expect(badge).toHaveCount(0);
});

test('history view paginates batches with Load more and disabled helper keeps entry while attention job exists', async ({
  page,
}) => {
  const rows = makeTorrents(1);
  await setupRpc(page, rows);

  const oldIso = new Date(Date.now() - 48 * 60 * 60 * 1000).toISOString();
  const makeHistoryBatch = (idx: number) => ({
    batch_id: `b-hist-${idx}`,
    target_dir: `/srv/twui-b/hist-${idx}`,
    created_at: oldIso,
    finished_at: oldIso,
    total_bytes: 1024 * idx,
    counts: { done: 1, done_with_warnings: 0, failed: 0, cancelled: 0, needs_review: 0 },
    jobs: [
      {
        id: `job-hist-${idx}`,
        batch_id: `b-hist-${idx}`,
        hash: '1'.repeat(40),
        name: `History Item ${idx}`,
        source_dir: '/srv/twui-a',
        target_dir: `/srv/twui-b/hist-${idx}`,
        verify: false,
        delete_source: true,
        phase: 'done',
        total_bytes: 1024 * idx,
        copied_bytes: 1024 * idx,
        created_at: oldIso,
        updated_at: oldIso,
      },
    ],
  });
  const page1 = Array.from({ length: 20 }, (_, i) => makeHistoryBatch(i + 1));
  const page2 = [makeHistoryBatch(21), makeHistoryBatch(22)];
  let attentionJobs = [
    {
      id: 'job-disabled-att',
      batch_id: 'b-dis',
      hash: '1'.repeat(40),
      name: 'Disabled Attention Job',
      source_dir: '/srv/twui-a',
      target_dir: '/srv/twui-b',
      verify: false,
      delete_source: true,
      phase: 'needs_review',
      error: 'inspect target',
      total_bytes: 1024,
      copied_bytes: 1024,
      created_at: oldIso,
      updated_at: oldIso,
    },
  ];

  await page.route('**/transmission/helper/v1/**', async (route) => {
    const url = route.request().url();
    const method = route.request().method();
    if (url.endsWith('/health'))
      return route.fulfill({ json: { service: 'twui-helper', version: '1.0.0', api: 1 } });
    if (url.endsWith('/status'))
      return route.fulfill({
        json: {
          service: 'twui-helper',
          version: '1.0.0',
          api: 1,
          enabled: false,
          limit_mbps: 0,
          delete_source_default: true,
          roots: [{ path: '/srv/twui-a', status: 'ok' }],
          active_jobs: 0,
          attention_jobs: attentionJobs.length,
        },
      });
    if (url.includes('/relocations?state=active')) return route.fulfill({ json: { jobs: [] } });
    if (url.includes('/relocations?state=attention'))
      return route.fulfill({ json: { jobs: attentionJobs } });
    if (url.includes('/relocations/batches')) {
      const parsed = new URL(url);
      const before = parsed.searchParams.get('before') ?? '';
      if (!before) return route.fulfill({ json: { batches: page1, next_before: 'cursor-p2' } });
      if (before === 'cursor-p2')
        return route.fulfill({ json: { batches: page2, next_before: '' } });
      return route.fulfill({ json: { batches: [], next_before: '' } });
    }
    if (url.endsWith('/relocations/job-disabled-att/ack') && method === 'POST') {
      const target = attentionJobs[0];
      attentionJobs = [];
      return route.fulfill({ json: { ...target, acknowledged_at: new Date().toISOString() } });
    }
    return route.fulfill({ status: 404, body: 'missing' });
  });

  await signIn(page, 'zh-CN');
  // Disabled helper WITH an attention job still shows both toolbar and statusbar entries.
  await expect(page.getByTestId('toolbar-relocations')).toBeVisible();
  await expect(page.getByTestId('statusbar-relocation')).toContainText('迁移 · 1 项需处理');

  await page.getByTestId('toolbar-relocations').click();
  const panel = page.getByTestId('relocation-panel');

  // Switch to History view -> 20 items on page 1, click Load more -> 22 items and button disappears.
  await panel.getByTestId('relocation-view-history').click();
  const historyRows = panel.getByTestId('relocation-history-batch-row');
  await expect(historyRows).toHaveCount(20);
  await panel.getByTestId('relocation-load-more').click();
  await expect(historyRows).toHaveCount(22);
  await expect(panel.getByTestId('relocation-load-more')).toHaveCount(0);

  // Switch back to Current and acknowledge the attention job -> disabled helper now hides both toolbar & statusbar entries.
  await panel.getByTestId('relocation-view-overview').click();
  await panel.getByTestId('relocation-ack-btn').click();
  await page.keyboard.press('Escape');
  await expect(page.getByTestId('toolbar-relocations')).toHaveCount(0);
  await expect(page.getByTestId('statusbar-relocation')).toHaveCount(0);
});
