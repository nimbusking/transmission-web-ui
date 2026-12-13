import { mkdirSync } from 'node:fs';
import path from 'node:path';
import { expect, test } from '@playwright/test';
import { selectDaemons } from '../../scripts/lib/matrix.mjs';
import { formatBytes } from '../../src/domain/torrents';
import { RpcError } from '../../src/services/rpc';
import {
  EXPECT_UI_VERSION,
  LAB_PASSWORD,
  LAB_USER,
  REGRESSION_OUT_DIR,
  addTorrentsViaUi,
  attachPageMonitor,
  cleanupTrackedTorrents,
  createRpc,
  desktopRow,
  loginWorkspace,
  makeFixture,
  openWorkspace,
  readRpcCategoryCounts,
  readUiSidebarCounts,
  sidebarRow,
  startAuthGateway,
  statusLabel,
  webUrl,
  type PageMonitor,
  type TrackedTorrent,
} from './helpers';

const daemons = selectDaemons();

for (const daemon of daemons) {
  test.describe(`Transmission ${daemon.version}`, () => {
    let tracked: TrackedTorrent[] = [];
    let monitor: PageMonitor;

    test.beforeEach(({ page }) => {
      tracked = [];
      monitor = attachPageMonitor(page);
    });

    test.afterEach(async ({ page: _page }, testInfo) => {
      const cleanupErrors = await cleanupTrackedTorrents(tracked);
      if (monitor.resizeNotifications.length > 0) {
        await testInfo.attach('resize-observer-notifications.json', {
          body: JSON.stringify(monitor.resizeNotifications),
          contentType: 'application/json',
        });
      }
      expect(cleanupErrors, '测试任务清理必须成功').toEqual([]);
      expect(monitor.pageErrors, 'R14: 运行期间不允许产生 pageerror').toEqual([]);
      expect(monitor.externalRequests, 'R14: 运行期间不允许发出非 127.0.0.1 请求').toEqual([]);
    });

    test('R1 登录（认证实例）', async ({ page }) => {
      test.skip(daemon.authPort === null, `Transmission ${daemon.version} 未配置认证实例`);
      const authPort = daemon.authPort!;

      // Confirm daemon rejects wrong password at RPC level as well.
      const badRpc = createRpc(authPort, {
        user: LAB_USER,
        password: `${LAB_PASSWORD}-wrong`,
      });
      await expect(badRpc.session()).rejects.toThrow(RpcError);

      // Same gateway semantics as release/login-nginx.conf: static web assets from daemon's
      // /transmission/web/ are public, while /transmission/rpc forwards browser credentials verbatim
      // and suppresses WWW-Authenticate to avoid native browser Basic Auth dialogs.
      const gateway = await startAuthGateway(authPort, LAB_USER, LAB_PASSWORD);
      try {
        const response = await page.goto(webUrl(gateway.port, '?lang=en'));
        expect(response?.status()).toBe(200);
        await expect(page.locator('.login-page')).toBeVisible();
        await expect(page.locator('.workspace')).toHaveCount(0);

        await page.getByLabel('Username', { exact: true }).fill(LAB_USER);
        await page.getByLabel('Password', { exact: true }).fill(`${LAB_PASSWORD}-wrong`);
        await page.getByRole('button', { name: 'Enter workspace', exact: true }).click();

        await expect(page.getByRole('alert')).toContainText('Sign-in failed');
        await expect(page.locator('.login-page')).toBeVisible();
        await expect(page.locator('.workspace')).toHaveCount(0);
        await expect(page.getByLabel('Password', { exact: true })).toHaveValue('');

        await page.getByLabel('Password', { exact: true }).fill(LAB_PASSWORD);
        await page.getByRole('button', { name: 'Enter workspace', exact: true }).click();

        await expect(page.locator('.workspace')).toBeVisible();
        await expect(page.locator('.login-page')).toHaveCount(0);
        await expect(page.locator('.connection')).toContainText('Connected');

        const rpc = createRpc(authPort, { user: LAB_USER, password: LAB_PASSWORD });
        const { torrents } = await rpc.torrents(['id']);
        await expect(page.locator('.section-title')).toContainText(`${torrents.length} transfers`);
      } finally {
        await gateway.close();
      }
    });

    test('R2 列表加载', async ({ page }) => {
      const rpc = createRpc(daemon.port);
      const data = makeFixture('r2');
      tracked.push({ port: daemon.port, hash: data.hash, name: data.name });
      await rpc.call('torrent-add', { metainfo: data.metainfo, paused: true });

      await openWorkspace(page, daemon.port);
      await expect(desktopRow(page, data.name)).toBeVisible();

      const snapshot = await readRpcCategoryCounts(rpc);
      await expect(page.locator('.section-title')).toContainText(
        `${snapshot.torrents.length} transfers`,
      );
      await expect(page.locator('.desktop-table [data-torrent-id]')).toHaveCount(
        snapshot.torrents.length,
      );

      await expect
        .poll(async () => {
          const live = await readRpcCategoryCounts(rpc);
          const ui = await readUiSidebarCounts(page);
          return {
            countsMatch: JSON.stringify(ui.counts) === JSON.stringify(live.counts),
            downloadMatch:
              JSON.stringify(ui.downloadLabels) ===
              JSON.stringify([
                `${live.downloading.total} total`,
                `${live.downloading.running} running`,
                `${live.downloading.queued} queued`,
              ]),
          };
        })
        .toEqual({ countsMatch: true, downloadMatch: true });
    });

    test('R3 添加任务（不自动开始）', async ({ page }) => {
      const rpc = createRpc(daemon.port);
      const data = makeFixture('r3');
      await openWorkspace(page, daemon.port);

      await addTorrentsViaUi(page, [data], tracked, daemon.port);

      const row = desktopRow(page, data.name);
      await expect(row).toBeVisible();
      await expect(row.locator('.status-dot')).toHaveText('Paused');

      const { torrents } = await rpc.torrents(
        ['id', 'hashString', 'name', 'status', 'isPrivate'],
        [data.hash],
      );
      expect(torrents).toHaveLength(1);
      expect(torrents[0].name).toBe(data.name);
      expect(torrents[0].status).toBe(0);
      expect(torrents[0].isPrivate).toBe(true);
    });

    test('R4 启动', async ({ page }) => {
      const rpc = createRpc(daemon.port);
      const data = makeFixture('r4');
      await openWorkspace(page, daemon.port);
      await addTorrentsViaUi(page, [data], tracked, daemon.port);

      const row = desktopRow(page, data.name);
      await expect(row).toBeVisible();
      await expect(row.locator('.status-dot')).toHaveText('Paused');

      const before = await readRpcCategoryCounts(rpc);
      const pausedBefore = before.counts.Paused;
      await expect(sidebarRow(page, 'Paused').locator('.tree-number')).toHaveText(
        `[${pausedBefore}]`,
      );

      await row.getByRole('checkbox').check();
      await page.locator('.toolbar').getByRole('button', { name: 'Start', exact: true }).click();

      let startedStatus: number | undefined;
      await expect
        .poll(async () => {
          const { torrents } = await rpc.torrents(['status'], [data.hash]);
          startedStatus = torrents[0]?.status;
          return startedStatus === 3 || startedStatus === 4;
        })
        .toBe(true);

      await expect(row.locator('.status-dot')).toHaveText(statusLabel(startedStatus));
      await expect(sidebarRow(page, 'Paused').locator('.tree-number')).toHaveText(
        `[${pausedBefore - 1}]`,
      );

      await expect
        .poll(async () => {
          await page
            .locator('.toolbar')
            .getByRole('button', { name: 'Refresh', exact: true })
            .click();
          const live = await readRpcCategoryCounts(rpc);
          const ui = await readUiSidebarCounts(page);
          return (
            live.counts.Paused === pausedBefore - 1 &&
            JSON.stringify(ui.counts) === JSON.stringify(live.counts) &&
            JSON.stringify(ui.downloadLabels) ===
              JSON.stringify([
                `${live.downloading.total} total`,
                `${live.downloading.running} running`,
                `${live.downloading.queued} queued`,
              ])
          );
        })
        .toBe(true);
    });

    test('R5 暂停', async ({ page }) => {
      const rpc = createRpc(daemon.port);
      const data = makeFixture('r5');
      await openWorkspace(page, daemon.port);
      await addTorrentsViaUi(page, [data], tracked, daemon.port);

      const row = desktopRow(page, data.name);
      await expect(row).toBeVisible();
      await row.getByRole('checkbox').check();
      await page.locator('.toolbar').getByRole('button', { name: 'Start', exact: true }).click();
      await expect
        .poll(async () => {
          const { torrents } = await rpc.torrents(['status'], [data.hash]);
          return torrents[0]?.status === 3 || torrents[0]?.status === 4;
        })
        .toBe(true);

      await page.locator('.toolbar').getByRole('button', { name: 'Pause', exact: true }).click();
      await expect
        .poll(async () => (await rpc.torrents(['status'], [data.hash])).torrents[0]?.status)
        .toBe(0);

      await expect(row.locator('.status-dot')).toHaveText('Paused');

      await sidebarRow(page, 'Paused').locator('.tree-select').click();
      await expect(page.locator('.section-title h1')).toHaveText('Paused');
      await expect(desktopRow(page, data.name)).toBeVisible();
      const live = await readRpcCategoryCounts(rpc);
      await expect(sidebarRow(page, 'Paused').locator('.tree-number')).toHaveText(
        `[${live.counts.Paused}]`,
      );
    });

    test('R6 重新校验（含二次确认）', async ({ page }) => {
      const rpc = createRpc(daemon.port);
      const data = makeFixture('r6');
      await openWorkspace(page, daemon.port);
      await addTorrentsViaUi(page, [data], tracked, daemon.port);

      const verifyRequests: { ids?: unknown }[] = [];
      page.on('request', (request) => {
        if (!request.url().endsWith('/transmission/rpc') || request.method() !== 'POST') return;
        try {
          const body = request.postDataJSON();
          if (body?.method === 'torrent-verify') verifyRequests.push(body.arguments ?? {});
        } catch {
          // ignore non-JSON request body
        }
      });

      const row = desktopRow(page, data.name);
      await row.getByRole('checkbox').check();

      // Cancel in confirmation dialog: must not send torrent-verify.
      await page
        .locator('.toolbar')
        .getByRole('button', { name: 'Verify data', exact: true })
        .click();
      const dialog = page.getByRole('dialog');
      await expect(dialog).toBeVisible();
      await expect(dialog.locator('.target-list')).toContainText(data.name);
      expect(verifyRequests).toHaveLength(0);
      await dialog.getByRole('button', { name: 'Cancel', exact: true }).click();
      await expect(dialog).toHaveCount(0);
      expect(verifyRequests).toHaveLength(0);

      // Confirm in confirmation dialog: sends torrent-verify and finishes cleanly.
      await page
        .locator('.toolbar')
        .getByRole('button', { name: 'Verify data', exact: true })
        .click();
      await expect(dialog).toBeVisible();
      const verifyResponsePromise = page.waitForResponse((response) => {
        if (!response.url().endsWith('/transmission/rpc') || response.status() !== 200)
          return false;
        try {
          return response.request().postDataJSON()?.method === 'torrent-verify';
        } catch {
          return false;
        }
      });
      await dialog.getByRole('button', { name: 'Start verification', exact: true }).click();
      await expect(dialog).toHaveCount(0);

      const verifyResponse = await verifyResponsePromise;
      const verifyPayload = (await verifyResponse.json()) as { result?: string };
      expect(verifyPayload.result).toBe('success');
      expect(verifyRequests).toHaveLength(1);
      expect(verifyRequests[0].ids).toEqual([data.hash]);
      await expect(
        page.locator('.n-message', { hasText: 'Verification request submitted' }),
      ).toBeVisible();

      // Wait for verification to complete (recheck ends and task returns to Paused).
      await expect
        .poll(async () => {
          const { torrents } = await rpc.torrents(['status', 'recheckProgress'], [data.hash]);
          return { status: torrents[0]?.status, recheckProgress: torrents[0]?.recheckProgress };
        })
        .toEqual({ status: 0, recheckProgress: 0 });
      await expect(row.locator('.status-dot')).toHaveText('Paused');
    });

    test('R7 详情', async ({ page }) => {
      const rpc = createRpc(daemon.port);
      const data = makeFixture('r7');
      await openWorkspace(page, daemon.port);
      await addTorrentsViaUi(page, [data], tracked, daemon.port);

      const { torrents } = await rpc.torrents(
        ['id', 'hashString', 'name', 'totalSize', 'downloadDir', 'files', 'trackers', 'peers'],
        [data.hash],
      );
      expect(torrents).toHaveLength(1);
      const rpcTorrent = torrents[0];

      const row = desktopRow(page, data.name);
      await row.getByRole('checkbox').check();
      await expect(row.getByRole('checkbox')).toBeChecked();

      await row.locator('.torrent-name').click();
      const pane = page.locator('.detail-pane');
      await expect(pane).toBeVisible();
      await expect(pane.locator('.detail-header')).toContainText(data.name);

      // Overview tab
      const overviewTab = pane.getByRole('tab', { name: 'Overview', exact: true });
      await expect(overviewTab).toHaveAttribute('aria-selected', 'true');
      await expect(pane.locator('.overview-grid')).toContainText(data.hash);
      await expect(pane.locator('.overview-grid')).toContainText(
        String(rpcTorrent.downloadDir ?? ''),
      );
      await expect(pane.locator('.overview-grid')).toContainText(
        formatBytes(rpcTorrent.totalSize ?? NaN),
      );

      // Files tab
      const filesTab = pane.getByRole('tab', { name: 'Files', exact: true });
      await filesTab.click();
      await expect(filesTab).toHaveAttribute('aria-selected', 'true');
      expect(rpcTorrent.files?.length).toBeGreaterThan(0);
      const firstFile = rpcTorrent.files![0];
      await expect(pane.locator('.torrent-file-table')).toContainText(firstFile.name);
      await expect(pane.locator('.torrent-file-table')).toContainText(
        formatBytes(firstFile.length),
      );

      // Trackers (Servers) tab
      const trackersTab = pane.getByRole('tab', { name: 'Servers', exact: true });
      await trackersTab.click();
      await expect(trackersTab).toHaveAttribute('aria-selected', 'true');
      expect(rpcTorrent.trackers?.length).toBeGreaterThan(0);
      await expect(pane.locator('.detail-content')).toContainText(rpcTorrent.trackers![0].announce);

      // Peers tab
      const peersTab = pane.getByRole('tab', { name: 'Peers', exact: true });
      await peersTab.click();
      await expect(peersTab).toHaveAttribute('aria-selected', 'true');
      await expect(pane.locator('.detail-content .n-data-table')).toBeVisible();
      await expect(pane.locator('.detail-content tbody .n-data-table-tr')).toHaveCount(
        rpcTorrent.peers?.length ?? 0,
      );

      // Collapse details and verify checkbox selection is preserved.
      await pane.getByRole('button', { name: 'Collapse details', exact: true }).click();
      await expect(page.locator('.detail-region')).toHaveCount(0);
      await expect(row.getByRole('checkbox')).toBeChecked();
    });

    test('R8 限速（torrent 级设置与恢复）', async ({ page }) => {
      const rpc = createRpc(daemon.port);
      const data = makeFixture('r8');
      await openWorkspace(page, daemon.port);
      await addTorrentsViaUi(page, [data], tracked, daemon.port);

      const sessionSetCalls: unknown[] = [];
      page.on('request', (request) => {
        if (!request.url().endsWith('/transmission/rpc') || request.method() !== 'POST') return;
        try {
          const body = request.postDataJSON();
          if (body?.method === 'session-set') sessionSetCalls.push(body.arguments);
        } catch {
          // ignore
        }
      });

      const initial = (await rpc.torrents(['downloadLimited', 'downloadLimit'], [data.hash]))
        .torrents[0];
      expect(initial.downloadLimited).toBe(false);

      const row = desktopRow(page, data.name);
      await row.getByRole('checkbox').check();
      await page
        .locator('.toolbar')
        .getByRole('button', { name: 'Transfer limits', exact: true })
        .click();

      const dialog = page.getByRole('dialog');
      await expect(dialog).toBeVisible();
      await expect(dialog).toContainText('KB/s');

      // Set torrent-level download limit to 256 KB/s
      await dialog.locator('.n-select').first().click();
      await page
        .locator('.n-base-select-option')
        .filter({ hasText: /^Limit to$/ })
        .click();
      const input = dialog.locator('.n-input-number input').first();
      await input.fill('256');
      await input.press('Tab');
      await dialog.getByRole('button', { name: 'Confirm', exact: true }).click();
      await expect(dialog).toContainText('Completed');

      // Double-check via RPC
      await expect
        .poll(async () => {
          const t = (await rpc.torrents(['downloadLimited', 'downloadLimit'], [data.hash]))
            .torrents[0];
          return { limited: t.downloadLimited, limit: t.downloadLimit };
        })
        .toEqual({ limited: true, limit: 256 });

      // Close, reopen, verify UI reflects 256 KB/s, then disable task limit to restore
      await dialog.getByRole('button', { name: 'Cancel', exact: true }).click();
      await expect(dialog).toHaveCount(0);

      await page
        .locator('.toolbar')
        .getByRole('button', { name: 'Transfer limits', exact: true })
        .click();
      await expect(dialog).toBeVisible();
      await expect(dialog).toContainText('Limit to: 256 KB/s');

      await dialog.locator('.n-select').first().click();
      await page
        .locator('.n-base-select-option')
        .filter({ hasText: /^Disable this task limit$/ })
        .click();
      await dialog.getByRole('button', { name: 'Confirm', exact: true }).click();
      await expect(dialog).toContainText('Completed');

      await expect
        .poll(
          async () =>
            (await rpc.torrents(['downloadLimited'], [data.hash])).torrents[0]?.downloadLimited,
        )
        .toBe(false);

      await dialog.getByRole('button', { name: 'Cancel', exact: true }).click();
      await expect(dialog).toHaveCount(0);

      // Reopen once more to confirm UI displays disabled limit
      await page
        .locator('.toolbar')
        .getByRole('button', { name: 'Transfer limits', exact: true })
        .click();
      await expect(dialog).toContainText('Disable this task limit:');
      await dialog.getByRole('button', { name: 'Cancel', exact: true }).click();
      await expect(dialog).toHaveCount(0);
      expect(sessionSetCalls).toEqual([]);
    });

    test('R9 队列移动', async ({ page }) => {
      const rpc = createRpc(daemon.port);
      const fixtures = [makeFixture('r9-a'), makeFixture('r9-b'), makeFixture('r9-c')];
      await openWorkspace(page, daemon.port);
      await addTorrentsViaUi(page, fixtures, tracked, daemon.port);

      for (const item of fixtures) {
        await expect(desktopRow(page, item.name)).toBeVisible();
      }

      const hashes = fixtures.map((f) => f.hash);
      const before = (await rpc.torrents(['id', 'hashString', 'name', 'queuePosition'], hashes))
        .torrents;
      expect(before).toHaveLength(3);
      const sorted = [...before].sort((a, b) => (a.queuePosition ?? 0) - (b.queuePosition ?? 0));
      const target = sorted[sorted.length - 1];
      const others = sorted.slice(0, -1);
      const targetName = target.name ?? '';
      const otherNames = others.map((o) => o.name ?? '');
      expect(targetName).not.toBe('');
      expect(target.queuePosition).toBeGreaterThan(others[0].queuePosition ?? 0);

      // Move target to top
      const targetRow = desktopRow(page, targetName);
      await targetRow.getByRole('checkbox').check();
      await page.locator('.toolbar').getByRole('button', { name: 'Queue', exact: true }).click();
      await page.locator('.n-dropdown-menu').getByText('Move to top', { exact: true }).click();

      await expect
        .poll(async () => {
          const rows = (await rpc.torrents(['hashString', 'queuePosition'], hashes)).torrents;
          const pos = (h: string) => rows.find((r) => r.hashString === h)?.queuePosition;
          return {
            targetPos: pos(target.hashString!),
            lessThanOthers: others.every((o) => pos(target.hashString!)! < pos(o.hashString!)!),
          };
        })
        .toEqual({ targetPos: 0, lessThanOthers: true });

      // UI table default sort is queuePosition ascending: target must appear before both others.
      await expect
        .poll(async () => {
          const names = await page
            .locator('.desktop-table [data-torrent-id] .torrent-name')
            .allInnerTexts();
          const idxTarget = names.indexOf(targetName);
          return idxTarget === 0 && otherNames.every((name) => idxTarget < names.indexOf(name));
        })
        .toBe(true);

      // Move target to bottom
      await expect(targetRow.getByRole('checkbox')).toBeChecked();
      await page.locator('.toolbar').getByRole('button', { name: 'Queue', exact: true }).click();
      await page.locator('.n-dropdown-menu').getByText('Move to bottom', { exact: true }).click();

      await expect
        .poll(async () => {
          const all = (await rpc.torrents(['hashString', 'queuePosition'])).torrents;
          const maxPos = Math.max(...all.map((r) => r.queuePosition ?? -1));
          const pos = (h: string) => all.find((r) => r.hashString === h)?.queuePosition;
          return {
            atBottom: pos(target.hashString!) === maxPos,
            greaterThanOthers: others.every((o) => pos(target.hashString!)! > pos(o.hashString!)!),
          };
        })
        .toEqual({ atBottom: true, greaterThanOthers: true });

      await expect
        .poll(async () => {
          const names = await page
            .locator('.desktop-table [data-torrent-id] .torrent-name')
            .allInnerTexts();
          const idxTarget = names.indexOf(targetName);
          return idxTarget >= 0 && otherNames.every((name) => idxTarget > names.indexOf(name));
        })
        .toBe(true);
    });

    test('R10 设置对话框（只读）', async ({ page }) => {
      const rpc = createRpc(daemon.port);
      const sessionBefore = await rpc.session();

      const sessionSetCalls: unknown[] = [];
      page.on('request', (request) => {
        if (!request.url().endsWith('/transmission/rpc') || request.method() !== 'POST') return;
        try {
          const body = request.postDataJSON();
          if (body?.method === 'session-set') sessionSetCalls.push(body.arguments);
        } catch {
          // ignore
        }
      });

      await openWorkspace(page, daemon.port);
      await page.locator('.toolbar').getByRole('button', { name: 'Settings', exact: true }).click();

      const settings = page.locator('.settings-dialog');
      await expect(settings).toBeVisible();

      // Basic settings tab
      await expect(settings.locator('[data-setting="download-dir"] input')).toHaveValue(
        String(sessionBefore['download-dir'] ?? ''),
      );
      await expect(
        settings.getByLabel('Transmission configuration directory (read-only)', { exact: true }),
      ).toHaveValue(String(sessionBefore['config-dir'] ?? ''));
      await expect(
        settings.getByRole('button', { name: 'Save Transmission parameters', exact: true }),
      ).toBeDisabled();

      // Network tab
      await settings.locator('.n-tabs-tab').getByText('Network', { exact: true }).click();
      await expect(settings.locator('[data-setting="peer-port"] input')).toHaveValue(
        String(sessionBefore['peer-port'] ?? ''),
      );
      await expect(
        settings.getByRole('button', { name: 'Save Transmission parameters', exact: true }),
      ).toBeDisabled();

      // Close without saving
      await page.keyboard.press('Escape');
      await expect(settings).toHaveCount(0);
      expect(sessionSetCalls).toEqual([]);

      const sessionAfter = await rpc.session();
      expect(sessionAfter['download-dir']).toBe(sessionBefore['download-dir']);
      expect(sessionAfter['peer-port']).toBe(sessionBefore['peer-port']);
      expect(sessionAfter['config-dir']).toBe(sessionBefore['config-dir']);
    });

    test('R11 删除并删除数据', async ({ page }) => {
      const rpc = createRpc(daemon.port);
      const data = makeFixture('r11');
      await openWorkspace(page, daemon.port);
      await addTorrentsViaUi(page, [data], tracked, daemon.port);

      const row = desktopRow(page, data.name);
      await expect(row).toBeVisible();
      expect((await rpc.torrents(['id'], [data.hash])).torrents).toHaveLength(1);

      const removeRequests: Record<string, unknown>[] = [];
      page.on('request', (request) => {
        if (!request.url().endsWith('/transmission/rpc') || request.method() !== 'POST') return;
        try {
          const body = request.postDataJSON();
          if (body?.method === 'torrent-remove') removeRequests.push(body.arguments ?? {});
        } catch {
          // ignore
        }
      });

      await row.getByRole('checkbox').check();
      await page.locator('.toolbar').getByRole('button', { name: 'Remove', exact: true }).click();

      const dialog = page.getByRole('dialog');
      await expect(dialog).toBeVisible();
      await expect(dialog.locator('.target-list')).toContainText(data.name);
      const deleteDataCheckbox = dialog.getByRole('checkbox', {
        name: 'Also delete downloaded files',
        exact: true,
      });
      await deleteDataCheckbox.check();
      await expect(deleteDataCheckbox).toBeChecked();
      await dialog.getByRole('button', { name: 'Confirm', exact: true }).click();
      await expect(dialog).toHaveCount(0);

      await expect(row).toHaveCount(0);
      expect(removeRequests).toHaveLength(1);
      expect(removeRequests[0]).toEqual({
        ids: [data.hash],
        'delete-local-data': true,
      });
      expect((await rpc.torrents(['id'], [data.hash])).torrents).toHaveLength(0);
    });

    test('R12 关于', async ({ page }, testInfo) => {
      const rpc = createRpc(daemon.port);
      const session = await rpc.session();

      await openWorkspace(page, daemon.port);
      await page.getByRole('button', { name: 'About', exact: true }).click();

      const dialog = page.locator('.about-dialog');
      await expect(dialog).toBeVisible();
      await expect(dialog.locator('.about-ui-version')).toHaveText(`v${EXPECT_UI_VERSION}`);
      await expect(dialog.locator('.about-transmission')).toHaveText(String(session.version));
      await expect(dialog.locator('.about-rpc')).toHaveText(String(session['rpc-version']));
      await expect(dialog.locator('.about-cache-hint')).toHaveCount(0);

      mkdirSync(REGRESSION_OUT_DIR, { recursive: true });
      const screenshotPath = path.join(
        REGRESSION_OUT_DIR,
        `about-${daemon.version}-${testInfo.project.name}.png`,
      );
      await page.screenshot({ path: screenshotPath, animations: 'disabled' });

      await page.keyboard.press('Escape');
      await expect(dialog).toHaveCount(0);
    });

    test('R13 移动端入口 390×844', async ({ page }) => {
      const rpc = createRpc(daemon.port);
      const data = makeFixture('r13');

      await page.setViewportSize({ width: 390, height: 844 });
      await page.goto(webUrl(daemon.port, 'index.mobile.html?lang=en'));
      await expect(page).toHaveURL(/index\.html\?lang=en#\/torrents$/);

      await loginWorkspace(page);
      await addTorrentsViaUi(page, [data], tracked, daemon.port);

      const row = page.locator('.mobile-transfer').filter({ hasText: data.name });
      await expect(row).toBeVisible();
      await expect(row).toContainText('Paused');
      expect((await rpc.torrents(['status'], [data.hash])).torrents[0]?.status).toBe(0);

      await row.getByRole('checkbox').check();
      await page.locator('.toolbar').getByRole('button', { name: 'Start', exact: true }).click();
      let startedStatus: number | undefined;
      await expect
        .poll(async () => {
          const { torrents } = await rpc.torrents(['status'], [data.hash]);
          startedStatus = torrents[0]?.status;
          return startedStatus === 3 || startedStatus === 4;
        })
        .toBe(true);
      await expect(row).toContainText(statusLabel(startedStatus));

      await page.locator('.toolbar').getByRole('button', { name: 'Pause', exact: true }).click();
      await expect
        .poll(async () => (await rpc.torrents(['status'], [data.hash])).torrents[0]?.status)
        .toBe(0);
      await expect(row).toContainText('Paused');
    });
  });
}
