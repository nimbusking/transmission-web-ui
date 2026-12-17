import { execFileSync } from 'node:child_process';
import { expect, test, type Page } from '@playwright/test';

const ENABLED = process.env.TWUI_HELPER_LAB === '1';
const BASE_URL = (process.env.TWUI_HELPER_BASE_URL || 'http://127.0.0.1:19085').replace(/\/+$/, '');
const RPC_URL = `${BASE_URL}/transmission/rpc`;
const HELPER_URL = `${BASE_URL}/transmission/helper/v1`;
const USER = process.env.TWUI_LAB_USER || 'lab';
const PASS = process.env.TWUI_LAB_PASSWORD || 'lab-only-password';
const AUTH = `Basic ${Buffer.from(`${USER}:${PASS}`).toString('base64')}`;
const ROOT_A = '/srv/twui-a';
const ROOT_B = '/srv/twui-b';

function compose(args: string[], timeout = 120000): string {
  return execFileSync('docker', ['compose', '-p', 'twui-lab', '-f', 'lab/compose.yaml', ...args], {
    encoding: 'utf8',
    stdio: ['ignore', 'pipe', 'pipe'],
    timeout,
  });
}

function execInService(service: string, cmd: string[], timeout = 120000): string {
  return compose(['exec', '-T', service, ...cmd], timeout);
}

let sessionId = '';
async function rpcCall(method: string, args: Record<string, unknown> = {}) {
  for (let i = 0; i < 3; i++) {
    const headers: Record<string, string> = {
      Authorization: AUTH,
      'Content-Type': 'application/json',
    };
    if (sessionId) headers['X-Transmission-Session-Id'] = sessionId;
    const res = await fetch(RPC_URL, {
      method: 'POST',
      headers,
      body: JSON.stringify({ method, arguments: args }),
    });
    if (res.status === 409) {
      sessionId = res.headers.get('x-transmission-session-id') || '';
      continue;
    }
    if (!res.ok) throw new Error(`RPC ${method} HTTP ${res.status}`);
    const data = (await res.json()) as { result: string; arguments?: Record<string, any> };
    if (data.result !== 'success') throw new Error(`RPC ${method} failed: ${data.result}`);
    return data.arguments ?? {};
  }
  throw new Error(`RPC ${method} exhausted 409 retries`);
}

async function helperPutSettings(patch: Record<string, unknown>) {
  const res = await fetch(`${HELPER_URL}/settings`, {
    method: 'PUT',
    headers: { Authorization: AUTH, 'Content-Type': 'application/json' },
    body: JSON.stringify(patch),
  });
  if (!res.ok) throw new Error(`helper PUT /settings HTTP ${res.status}`);
  return res.json();
}

function createFixtureTorrent(top: string, mib: number): string {
  const py = `
import base64, json, os, shutil, subprocess, sys
top, mib = sys.argv[1], int(sys.argv[2])
root = "/srv/twui-a"
full = os.path.join(root, top)
if os.path.isdir(full):
    shutil.rmtree(full)
elif os.path.exists(full):
    os.remove(full)
chunk = 4 << 20
left = mib * (1 << 20)
with open(full, "wb") as out:
    while left > 0:
        n = min(left, chunk)
        out.write(os.urandom(n))
        left -= n
os.chown(full, 1500, 1500)
os.chmod(full, 0o644)
tpath = f"/tmp/{top}.torrent"
if os.path.exists(tpath):
    os.remove(tpath)
subprocess.run(["transmission-create", "-o", tpath, full], check=True, stdout=subprocess.DEVNULL, stderr=subprocess.PIPE)
with open(tpath, "rb") as tf:
    b64 = base64.b64encode(tf.read()).decode("ascii")
os.remove(tpath)
sys.stdout.write(b64)
`;
  return execInService('tr415-helper', ['python3', '-c', py, top, String(mib)]).trim();
}

async function addTorrent(metainfo: string, verifyAndStart: boolean): Promise<string> {
  const added = await rpcCall('torrent-add', {
    metainfo,
    'download-dir': ROOT_A,
    paused: true,
  });
  const torrent = added['torrent-added'] || added['torrent-duplicate'];
  const hash = String(torrent.hashString);
  if (verifyAndStart) {
    await rpcCall('torrent-verify', { ids: [hash] });
    await expect
      .poll(
        async () => {
          const res = await rpcCall('torrent-get', {
            ids: [hash],
            fields: ['status', 'percentDone', 'leftUntilDone'],
          });
          const t = res.torrents?.[0];
          return Boolean(
            t && t.status !== 1 && t.status !== 2 && t.percentDone >= 1 && t.leftUntilDone === 0,
          );
        },
        { timeout: 60000, intervals: [250] },
      )
      .toBe(true);
    await rpcCall('torrent-start', { ids: [hash] });
  }
  return hash;
}

async function getTorrentDir(hash: string): Promise<string> {
  const res = await rpcCall('torrent-get', { ids: [hash], fields: ['downloadDir'] });
  return String(res.torrents?.[0]?.downloadDir ?? '').replace(/\/+$/, '');
}

async function signInLab(page: Page) {
  await page.goto(`${BASE_URL}/transmission/web/?lang=zh-CN`);
  const loginBtn = page.getByRole('button', { name: '进入工作台', exact: true });
  const connection = page.locator('.connection');
  await expect(loginBtn.or(connection)).toBeVisible({ timeout: 20000 });
  if (await loginBtn.isVisible()) {
    await page.getByLabel('用户名', { exact: true }).fill(USER);
    await page.getByLabel('密码', { exact: true }).fill(PASS);
    await loginBtn.click();
  }
  await expect(connection).toContainText('已连接', { timeout: 20000 });
  await expect(page.getByTestId('toolbar-relocations')).toBeVisible({ timeout: 20000 });
}

async function waitForRecentJobPhase(
  panel: ReturnType<Page['getByTestId']>,
  jobName: string,
  expectedPhase: string,
  timeout = 60000,
) {
  await expect(
    panel.locator('[data-testid="relocation-section-active"] .relocation-job-card', {
      hasText: jobName,
    }),
  ).toHaveCount(0, { timeout });
  const recentSection = panel.getByTestId('relocation-section-recent');
  await expect(recentSection).toBeVisible({ timeout: 15000 });
  const firstToggle = recentSection.getByTestId('relocation-batch-toggle').first();
  if ((await firstToggle.getAttribute('aria-expanded')) !== 'true') {
    await firstToggle.click();
  }
  const jobCard = recentSection.locator('.relocation-job-card', { hasText: jobName }).first();
  await expect(jobCard.getByTestId('relocation-job-phase')).toContainText(expectedPhase, {
    timeout: 15000,
  });
}

test.describe('Real helper lab end-to-end flows', () => {
  test.skip(!ENABLED, 'Set TWUI_HELPER_LAB=1 to run real helper lab e2e tests');

  const hashes: Record<string, string> = {};

  test.beforeAll(async () => {
    // Ensure helper is running and reset torrents and directories cleanly.
    compose(['start', 'helper']);
    await expect
      .poll(
        async () => {
          try {
            const res = await fetch(`${HELPER_URL}/health`);
            return res.status;
          } catch {
            return 0;
          }
        },
        { timeout: 30000, intervals: [500] },
      )
      .toBe(200);

    const existing = await rpcCall('torrent-get', { fields: ['id'] });
    if (existing.torrents?.length) {
      await rpcCall('torrent-remove', {
        ids: existing.torrents.map((t: { id: number }) => t.id),
        'delete-local-data': true,
      });
    }
    execInService('tr415-helper', [
      'sh',
      '-c',
      'rm -rf /srv/twui-a/* /srv/twui-a/.[!.]* /srv/twui-b/* /srv/twui-b/.[!.]*',
    ]);
    await helperPutSettings({ enabled: true, limit_mbps: 0, delete_source_default: true });

    // Create deterministic fixture torrents.
    hashes.success = await addTorrent(createFixtureTorrent('E2eSuccess.bin', 20), true);
    hashes.sameFs = await addTorrent(createFixtureTorrent('E2eSameFs.bin', 4), true);
    hashes.mixedHelper = await addTorrent(createFixtureTorrent('E2eMixedHelper.bin', 12), true);

    // Incomplete torrent: create metainfo then remove backing file before adding paused.
    const incompleteMeta = createFixtureTorrent('E2eIncomplete.bin', 4);
    execInService('tr415-helper', ['rm', '-f', '/srv/twui-a/E2eIncomplete.bin']);
    hashes.incomplete = await addTorrent(incompleteMeta, false);

    hashes.cancel = await addTorrent(createFixtureTorrent('E2eCancel.bin', 50), true);
    hashes.offline = await addTorrent(createFixtureTorrent('E2eOffline.bin', 50), true);
  });

  test.afterAll(async () => {
    try {
      compose(['start', 'helper']);
      await expect
        .poll(
          async () => {
            try {
              return (await fetch(`${HELPER_URL}/health`)).status;
            } catch {
              return 0;
            }
          },
          { timeout: 20000, intervals: [500] },
        )
        .toBe(200);
      await helperPutSettings({ enabled: true, limit_mbps: 0, delete_source_default: true });
    } catch {
      // Best-effort cleanup.
    }
  });

  test('background relocation succeeds and moves task to /srv/twui-b', async ({ page }) => {
    await signInLab(page);
    const row = page.locator('tr', { hasText: 'E2eSuccess.bin' });
    await expect(row).toBeVisible();
    await row.getByRole('checkbox').check();
    await page.locator('.toolbar').getByRole('button', { name: '更改目录', exact: true }).click();
    const dialog = page.getByRole('dialog');
    const dirInput = dialog.getByRole('textbox', { name: '保存目录', exact: true });
    await dirInput.fill(ROOT_B);
    await dirInput.press('Tab');
    await dialog.getByRole('checkbox', { name: '将文件移动到新目录' }).check();
    await expect(dialog.getByTestId('preflight-group-helper')).toContainText('1 项');
    await dialog.getByRole('button', { name: '确认', exact: true }).click();

    const panel = page.getByTestId('relocation-panel');
    await expect(panel).toBeVisible();
    await waitForRecentJobPhase(panel, 'E2eSuccess.bin', '已完成', 60000);
    expect(await getTorrentDir(hashes.success)).toBe(ROOT_B);
  });

  test('same-fs target routes through native_same_fs', async ({ page }) => {
    await signInLab(page);
    const row = page.locator('tr', { hasText: 'E2eSameFs.bin' });
    await expect(row).toBeVisible();
    await row.getByRole('checkbox').check();
    await page.locator('.toolbar').getByRole('button', { name: '更改目录', exact: true }).click();
    const dialog = page.getByRole('dialog');
    const dirInput = dialog.getByRole('textbox', { name: '保存目录', exact: true });
    await dirInput.fill(`${ROOT_A}/sub`);
    await dirInput.press('Tab');
    await dialog.getByRole('checkbox', { name: '将文件移动到新目录' }).check();
    await expect(dialog.getByTestId('preflight-group-same-fs')).toContainText('1 项');
    await dialog.getByRole('button', { name: '确认', exact: true }).click();
    await expect(dialog).toHaveCount(0);
    await expect.poll(() => getTorrentDir(hashes.sameFs)).toBe(`${ROOT_A}/sub`);
  });

  test('unsupported incomplete item is skipped by default while eligible item relocates', async ({
    page,
  }) => {
    await signInLab(page);
    await page.locator('tr', { hasText: 'E2eMixedHelper.bin' }).getByRole('checkbox').check();
    await page.locator('tr', { hasText: 'E2eIncomplete.bin' }).getByRole('checkbox').check();
    await page.locator('.toolbar').getByRole('button', { name: '更改目录', exact: true }).click();
    const dialog = page.getByRole('dialog');
    const dirInput = dialog.getByRole('textbox', { name: '保存目录', exact: true });
    await dirInput.fill(ROOT_B);
    await dirInput.press('Tab');
    await dialog.getByRole('checkbox', { name: '将文件移动到新目录' }).check();

    await expect(dialog.getByTestId('preflight-group-helper')).toContainText('1 项');
    await expect(dialog.getByTestId('preflight-group-unsupported')).toContainText('未下载完成');
    await dialog.getByRole('button', { name: '确认', exact: true }).click();

    const panel = page.getByTestId('relocation-panel');
    await expect(panel).toBeVisible();
    await waitForRecentJobPhase(panel, 'E2eMixedHelper.bin', '已完成', 60000);
    expect(await getTorrentDir(hashes.mixedHelper)).toBe(ROOT_B);
    expect(await getTorrentDir(hashes.incomplete)).toBe(ROOT_A);
  });

  test('task lock disables destructive actions during copying and cancel stops the job cleanly', async ({
    page,
  }) => {
    await helperPutSettings({ limit_mbps: 5 });
    try {
      await signInLab(page);
      const row = page.locator('tr', { hasText: 'E2eCancel.bin' });
      await expect(row).toBeVisible();
      await row.getByRole('checkbox').check();
      await page.locator('.toolbar').getByRole('button', { name: '更改目录', exact: true }).click();
      const dialog = page.getByRole('dialog');
      const dirInput = dialog.getByRole('textbox', { name: '保存目录', exact: true });
      await dirInput.fill(ROOT_B);
      await dirInput.press('Tab');
      await dialog.getByRole('checkbox', { name: '将文件移动到新目录' }).check();
      await expect(dialog.getByTestId('preflight-group-helper')).toContainText('1 项');
      await dialog.getByRole('button', { name: '确认', exact: true }).click();

      const panel = page.getByTestId('relocation-panel');
      await expect(panel).toBeVisible();
      const jobCard = panel.locator('.relocation-job-card', { hasText: 'E2eCancel.bin' }).first();
      await expect(jobCard.getByTestId('relocation-job-phase')).toContainText('正在复制', {
        timeout: 30000,
      });

      // Close panel and verify task locks on table row & toolbar.
      await page.keyboard.press('Escape');
      await expect(panel).toHaveCount(0);
      await expect(row.locator('[data-relocating-tag]')).toContainText('迁移中');
      const toolbar = page.locator('.toolbar');
      for (const name of ['移除', '更改目录', '重命名', '校验数据']) {
        await expect(toolbar.getByRole('button', { name, exact: true })).toBeDisabled();
      }
      await expect(toolbar.getByRole('button', { name: '暂停', exact: true })).toBeEnabled();
      await expect(page.getByTestId('relocation-lock-notice')).toBeVisible();

      // Reopen panel via statusbar badge and cancel the job.
      await page.getByTestId('statusbar-relocation').click();
      await expect(panel).toBeVisible();
      await jobCard.getByTestId('relocation-cancel-btn').click();
      await waitForRecentJobPhase(panel, 'E2eCancel.bin', '已取消', 30000);

      await page.keyboard.press('Escape');
      await expect(row.locator('[data-relocating-tag]')).toHaveCount(0);
      expect(await getTorrentDir(hashes.cancel)).toBe(ROOT_A);
    } finally {
      await helperPutSettings({ limit_mbps: 0 });
    }
  });

  test('helper stops mid-copying, panel shows offline notice, and job completes after restart', async ({
    page,
  }) => {
    await helperPutSettings({ limit_mbps: 5 });
    let helperStopped = false;
    try {
      await signInLab(page);
      const row = page.locator('tr', { hasText: 'E2eOffline.bin' });
      await expect(row).toBeVisible();
      await row.getByRole('checkbox').check();
      await page.locator('.toolbar').getByRole('button', { name: '更改目录', exact: true }).click();
      const dialog = page.getByRole('dialog');
      const dirInput = dialog.getByRole('textbox', { name: '保存目录', exact: true });
      await dirInput.fill(ROOT_B);
      await dirInput.press('Tab');
      await dialog.getByRole('checkbox', { name: '将文件移动到新目录' }).check();
      await expect(dialog.getByTestId('preflight-group-helper')).toContainText('1 项');
      await dialog.getByRole('button', { name: '确认', exact: true }).click();

      const panel = page.getByTestId('relocation-panel');
      await expect(panel).toBeVisible();
      const jobCard = panel.locator('.relocation-job-card', { hasText: 'E2eOffline.bin' }).first();
      await expect(jobCard.getByTestId('relocation-job-phase')).toContainText('正在复制', {
        timeout: 30000,
      });

      // Stop helper container mid-copying.
      compose(['stop', 'helper']);
      helperStopped = true;

      // Panel shows D11 offline message and retains the job card snapshot.
      await expect(panel.getByTestId('relocation-offline-alert')).toContainText(
        '后台服务离线，作业会在服务恢复后继续，不会重复提交',
        { timeout: 20000 },
      );
      await expect(jobCard).toBeVisible();

      // Restart helper and remove speed limit so recovery finishes quickly.
      compose(['start', 'helper']);
      helperStopped = false;
      await expect
        .poll(
          async () => {
            try {
              return (await fetch(`${HELPER_URL}/health`)).status;
            } catch {
              return 0;
            }
          },
          { timeout: 30000, intervals: [500] },
        )
        .toBe(200);
      await helperPutSettings({ limit_mbps: 0 });

      // Panel automatically resumes polling and shows completion.
      await expect(panel.getByTestId('relocation-offline-alert')).toHaveCount(0, {
        timeout: 30000,
      });
      await waitForRecentJobPhase(panel, 'E2eOffline.bin', '已完成', 90000);
      expect(await getTorrentDir(hashes.offline)).toBe(ROOT_B);
    } finally {
      if (helperStopped) compose(['start', 'helper']);
      try {
        await helperPutSettings({ limit_mbps: 0 });
      } catch {
        // Ignore if helper is still restarting.
      }
    }
  });
});
