import { createHash, randomUUID } from 'node:crypto';
import { mkdirSync, readFileSync, writeFileSync } from 'node:fs';
import path from 'node:path';
import { expect, test, type Locator, type Page } from '@playwright/test';
import { RpcClient } from '../../src/services/rpc';
import type { Session } from '../../src/domain/types';
import { fixture } from '../fixtures/torrent.mjs';
import { desktopRow, sidebarRow } from '../regression/helpers';

/**
 * 单个操作/断言的步骤级超时（ms）。
 * 远小于整体测试超时（默认 300s），确保任何步骤卡住都会以异常形式进入 finally 完成清理与报告写入。
 */
const STEP_TIMEOUT_MS = 15_000;

const pkg = JSON.parse(readFileSync(new URL('../../package.json', import.meta.url), 'utf8')) as {
  version: string;
};

/**
 * 仅允许的只读 RPC 方法白名单（除此之外一律视为非读方法）。
 * port-test 不在其中：它会让 daemon 主动连接外部端口检测服务。
 */
const READ_RPC_METHODS = new Set(['session-get', 'session-stats', 'torrent-get', 'free-space']);

/**
 * 仅允许针对临时测试任务的写类 RPC 方法（torrent-add 单独校验 metainfo 哈希）。
 */
const ALLOWED_TEMP_WRITE_METHODS = new Set([
  'torrent-start',
  'torrent-start-now',
  'torrent-stop',
  'torrent-verify',
  'torrent-remove',
]);

/**
 * session-get 易变非配置字段：
 * - session-id: Transmission 周期性轮换的会话令牌，并非用户设置
 * - download-dir-free-space: 磁盘剩余空间，会随宿主机其他进程或已有任务写入实时波动，并非用户设置
 */
const VOLATILE_SESSION_FIELDS = ['session-id', 'download-dir-free-space'] as const;

interface CheckEntry {
  name: string;
  passed: boolean;
  detail: string;
}

interface InterceptedEntry {
  method: string;
  reason: string;
}

interface CleanupResult {
  removed: boolean;
  hash: string;
  name: string;
  cleanedBy?: 'spec' | 'host';
  manualRemoval?: string;
}

interface AcceptanceReport {
  ok: boolean;
  expectVersion: string;
  startedAt: string;
  finishedAt: string;
  checks: CheckEntry[];
  intercepted: InterceptedEntry[];
  sessionUnchanged: boolean;
  cleanup: CleanupResult;
  counts: { torrents: number };
  daemon: { version: string; rpcVersion: number | null };
}

function skipBencodeValue(buf: Buffer, offset: number): number {
  if (offset >= buf.length) throw new Error('Unexpected end of bencode');
  const tag = buf[offset];
  if (tag === 0x69) {
    // 'i' integer: i<num>e
    const end = buf.indexOf(0x65, offset + 1);
    if (end === -1) throw new Error('Unterminated bencode integer');
    return end + 1;
  }
  if (tag === 0x6c) {
    // 'l' list
    let pos = offset + 1;
    while (pos < buf.length && buf[pos] !== 0x65) {
      pos = skipBencodeValue(buf, pos);
    }
    if (pos >= buf.length || buf[pos] !== 0x65) throw new Error('Unterminated bencode list');
    return pos + 1;
  }
  if (tag === 0x64) {
    // 'd' dict
    let pos = offset + 1;
    while (pos < buf.length && buf[pos] !== 0x65) {
      pos = skipBencodeString(buf, pos).end;
      pos = skipBencodeValue(buf, pos);
    }
    if (pos >= buf.length || buf[pos] !== 0x65) throw new Error('Unterminated bencode dict');
    return pos + 1;
  }
  if (tag >= 0x30 && tag <= 0x39) {
    return skipBencodeString(buf, offset).end;
  }
  throw new Error(`Invalid bencode marker at ${offset}`);
}

function skipBencodeString(buf: Buffer, offset: number): { value: Buffer; end: number } {
  const colon = buf.indexOf(0x3a, offset);
  if (colon === -1) throw new Error('Invalid bencode string length');
  const lenText = buf.subarray(offset, colon).toString('ascii');
  if (!/^\d+$/.test(lenText)) throw new Error('Invalid bencode string length digits');
  const len = Number(lenText);
  const start = colon + 1;
  const end = start + len;
  if (!Number.isSafeInteger(len) || end > buf.length) {
    throw new Error('Bencode string out of bounds');
  }
  return { value: buf.subarray(start, end), end };
}

function extractInfoHashFromMetainfo(metainfoBase64: string): string {
  const buf = Buffer.from(metainfoBase64, 'base64');
  if (buf.length < 2 || buf[0] !== 0x64) {
    throw new Error('Metainfo root is not a bencode dictionary');
  }
  let pos = 1;
  let infoSlice: Buffer | null = null;
  while (pos < buf.length && buf[pos] !== 0x65) {
    const key = skipBencodeString(buf, pos);
    const valStart = key.end;
    const valEnd = skipBencodeValue(buf, valStart);
    if (key.value.toString('utf8') === 'info') {
      infoSlice = buf.subarray(valStart, valEnd);
    }
    pos = valEnd;
  }
  if (pos >= buf.length || buf[pos] !== 0x65 || pos + 1 !== buf.length) {
    throw new Error('Malformed bencode dictionary terminator');
  }
  if (!infoSlice) {
    throw new Error('Metainfo missing info dictionary');
  }
  return createHash('sha1').update(infoSlice).digest('hex');
}

function canonicalize(value: unknown): unknown {
  if (Array.isArray(value)) {
    return value.map(canonicalize);
  }
  if (value && typeof value === 'object') {
    const out: Record<string, unknown> = {};
    for (const key of Object.keys(value as Record<string, unknown>).sort()) {
      out[key] = canonicalize((value as Record<string, unknown>)[key]);
    }
    return out;
  }
  return value;
}

function stripVolatileSession(session: Session): Record<string, unknown> {
  const copy: Record<string, unknown> = { ...session };
  for (const field of VOLATILE_SESSION_FIELDS) {
    delete copy[field];
  }
  return canonicalize(copy) as Record<string, unknown>;
}

function diffSessionKeys(before: Session, after: Session): string[] {
  const cleanBefore = stripVolatileSession(before);
  const cleanAfter = stripVolatileSession(after);
  const keys = new Set([...Object.keys(cleanBefore), ...Object.keys(cleanAfter)]);
  const changed: string[] = [];
  for (const key of [...keys].sort()) {
    if (JSON.stringify(cleanBefore[key]) !== JSON.stringify(cleanAfter[key])) {
      changed.push(key);
    }
  }
  return changed;
}

function escapeRegExp(value: string): string {
  return value.replace(/[.*+?^${}()|[\]\\]/g, '\\$&');
}

function createSanitizer(literals: string[]) {
  const patterns = [...new Set(literals.filter((s) => s.length > 0))]
    .sort((a, b) => b.length - a.length)
    .map((secret) => new RegExp(escapeRegExp(secret), 'gi'));
  return (raw: unknown): string => {
    let text = raw instanceof Error ? raw.message : String(raw ?? '');
    text = text.replace(/\r?\n/g, ' ').trim();
    for (const pattern of patterns) {
      text = text.replace(pattern, '[REDACTED]');
    }
    text = text.replace(/https?:\/\/[^\s'"]+/gi, '[URL_REDACTED]');
    text = text.replace(/\b\d{1,3}(?:\.\d{1,3}){3}(?::\d+)?\b/g, '[HOST_REDACTED]');
    return text.slice(0, 300);
  };
}

function createReadOnlyPlusTempCleanupRpc(
  rpcUrl: string,
  user: string,
  password: string,
  allowedTempHash: string,
) {
  const client = new RpcClient(rpcUrl);
  client.authenticate(user, password);
  return {
    sessionGet: () => client.session(),
    torrentGet: (fields: string[], ids?: (number | string)[]) => client.torrents(fields, ids),
    removeTempOnly: async (hash: string) => {
      if (hash.toLowerCase() !== allowedTempHash.toLowerCase()) {
        throw new Error('Node RPC guard refused to remove non-temporary torrent');
      }
      await client.call('torrent-remove', {
        ids: [hash],
        'delete-local-data': true,
      });
    },
  };
}

function isAllowedTempTarget(
  ids: unknown,
  tempHash: string,
  tempId: number | null,
): { ok: true } | { ok: false; reason: string } {
  if (ids === undefined || ids === null) {
    return { ok: false, reason: '写请求缺少 ids（将作用于全部任务）' };
  }
  let list: unknown[];
  if (Array.isArray(ids)) {
    list = ids;
  } else if (typeof ids === 'string' || typeof ids === 'number') {
    list = [ids];
  } else {
    return { ok: false, reason: '写请求 ids 格式非法' };
  }
  if (list.length !== 1) {
    return { ok: false, reason: '写请求 ids 数量必须恰好为 1 且指向临时测试任务' };
  }
  const target = list[0];
  if (typeof target === 'string' && target.toLowerCase() === tempHash.toLowerCase()) {
    return { ok: true };
  }
  if (tempId !== null && typeof target === 'number' && target === tempId) {
    return { ok: true };
  }
  return { ok: false, reason: '写请求目标非临时测试任务' };
}

function buildManualRemovalHint(name: string, hash: string): string {
  return `请立即在 Transmission 界面或命令行中删除临时测试任务并勾选删除本地数据：任务名 ${name}，哈希 ${hash}`;
}

test('NAS 实机验收（只读巡检 + 临时任务全生命周期）', async ({ page }) => {
  const rawBaseUrl = (process.env.TWUI_ACCEPT_URL || '').trim().replace(/\/+$/, '');
  const expectVersion = (process.env.TWUI_ACCEPT_EXPECT || pkg.version).trim();
  const outDir = path.resolve(
    process.env.TWUI_ACCEPT_OUT || path.join('artifacts', 'regression', expectVersion),
  );
  const user = process.env.TWUI_NAS_USER ?? '';
  const password = process.env.TWUI_NAS_PASSWORD ?? '';
  const injectMode = (process.env.TWUI_ACCEPT_SELFTEST_INJECT || '').trim();

  if (!rawBaseUrl) {
    throw new Error('缺少环境变量 TWUI_ACCEPT_URL');
  }
  const parsedBase = new URL(rawBaseUrl);
  const rpcUrl = `${parsedBase.origin}/transmission/rpc`;
  const webEntryUrl = `${parsedBase.origin}/transmission/web/?lang=en`;
  const authHeader = `Basic ${Buffer.from(`${user}:${password}`).toString('base64')}`;

  mkdirSync(outDir, { recursive: true });
  const reportPath = path.join(outDir, 'nas-acceptance.json');
  const aboutScreenshotPath = path.join(outDir, 'nas-about.png');

  const envTempName = (process.env.TWUI_ACCEPT_TEMP_NAME || '').trim();
  if (envTempName && !envTempName.startsWith('twui-accept-')) {
    throw new Error('TWUI_ACCEPT_TEMP_NAME 必须以 twui-accept- 开头');
  }
  const tempName = envTempName || `twui-accept-${randomUUID()}`;
  const tempFixture = fixture(tempName);
  const startedAt = new Date().toISOString();

  const checks: CheckEntry[] = [];
  const intercepted: InterceptedEntry[] = [];
  const sensitiveLiterals: string[] = [
    rawBaseUrl,
    parsedBase.origin,
    parsedBase.host,
    parsedBase.hostname,
    parsedBase.port,
    password,
    authHeader,
    user,
  ].filter(Boolean);

  let sanitize = createSanitizer(sensitiveLiterals);
  const refreshSanitizer = () => {
    sanitize = createSanitizer(sensitiveLiterals);
  };

  const nodeRpc = createReadOnlyPlusTempCleanupRpc(rpcUrl, user, password, tempFixture.hash);

  let tempId: number | null = null;
  let tempAdded = false;
  let sessionBefore: Session | null = null;
  let sessionUnchanged = false;
  let initialTorrentCount = 0;
  let foreignTargetId: number | string | null = null;
  let observedSessionId = '';
  let daemonInfo: { version: string; rpcVersion: number | null } = {
    version: '',
    rpcVersion: null,
  };
  let fatalError: unknown = null;
  const pageErrors: string[] = [];

  const cleanup: CleanupResult = {
    removed: false,
    hash: tempFixture.hash,
    name: tempName,
  };

  const runCheck = async (name: string, fn: () => Promise<string>) => {
    try {
      const detail = await fn();
      checks.push({ name, passed: true, detail });
    } catch (error) {
      checks.push({ name, passed: false, detail: sanitize(error) });
      throw error;
    }
  };

  // Capture session-id header from normal read responses (used only by selftest foreign-write injection).
  page.on('response', (response) => {
    try {
      const url = new URL(response.url());
      if (url.origin === parsedBase.origin && url.pathname === '/transmission/rpc') {
        const sid = response.headers()['x-transmission-session-id'];
        if (sid) observedSessionId = sid;
      }
    } catch {
      // ignore invalid URL
    }
  });

  page.on('pageerror', (error) => {
    if (error.message === 'ResizeObserver loop completed with undelivered notifications.') {
      return;
    }
    pageErrors.push(sanitize(error));
  });

  // Install RPC guard BEFORE any navigation so every browser RPC request is vetted.
  await page.route(
    (url) => url.origin === parsedBase.origin && url.pathname === '/transmission/rpc',
    async (route) => {
      const request = route.request();
      if (request.method() !== 'POST') {
        intercepted.push({ method: request.method(), reason: '非 POST RPC 请求被拦截' });
        await route.abort('blockedbyclient');
        return;
      }
      const postData = request.postData();
      let payload: Record<string, unknown> | null = null;
      try {
        const parsed: unknown = postData ? JSON.parse(postData) : null;
        if (parsed && typeof parsed === 'object' && !Array.isArray(parsed)) {
          payload = parsed as Record<string, unknown>;
        }
      } catch {
        payload = null;
      }
      if (!payload || typeof payload.method !== 'string' || !payload.method) {
        intercepted.push({ method: 'unknown', reason: '无法解析 RPC 方法名' });
        await route.abort('blockedbyclient');
        return;
      }

      const method = payload.method;
      const args =
        payload.arguments &&
        typeof payload.arguments === 'object' &&
        !Array.isArray(payload.arguments)
          ? (payload.arguments as Record<string, unknown>)
          : {};

      if (READ_RPC_METHODS.has(method)) {
        await route.continue();
        return;
      }

      if (method === 'torrent-add') {
        if (args.filename !== undefined) {
          intercepted.push({ method, reason: '禁止通过 filename/磁力链接添加任务' });
          await route.abort('blockedbyclient');
          return;
        }
        if (typeof args.metainfo !== 'string' || args.metainfo.length === 0) {
          intercepted.push({ method, reason: 'torrent-add 缺少有效 metainfo' });
          await route.abort('blockedbyclient');
          return;
        }
        try {
          const parsedHash = extractInfoHashFromMetainfo(args.metainfo);
          if (parsedHash.toLowerCase() !== tempFixture.hash.toLowerCase()) {
            intercepted.push({ method, reason: 'torrent-add 种子哈希与临时测试任务不一致' });
            await route.abort('blockedbyclient');
            return;
          }
          await route.continue();
          return;
        } catch {
          intercepted.push({ method, reason: 'torrent-add metainfo 解析失败' });
          await route.abort('blockedbyclient');
          return;
        }
      }

      if (ALLOWED_TEMP_WRITE_METHODS.has(method)) {
        const verdict = isAllowedTempTarget(args.ids, tempFixture.hash, tempId);
        if (verdict.ok) {
          await route.continue();
          return;
        }
        intercepted.push({ method, reason: verdict.reason });
        await route.abort('blockedbyclient');
        return;
      }

      intercepted.push({ method, reason: '禁止的非只读 RPC 方法' });
      await route.abort('blockedbyclient');
    },
  );

  try {
    // Baseline read-only snapshot via Node RPC
    await runCheck('A0 RPC 基线读取', async () => {
      sessionBefore = await nodeRpc.sessionGet();
      daemonInfo = {
        version: String(sessionBefore.version ?? ''),
        rpcVersion:
          typeof sessionBefore['rpc-version'] === 'number' ? sessionBefore['rpc-version'] : null,
      };

      const initialList = await nodeRpc.torrentGet(['id', 'hashString', 'name', 'status']);
      initialTorrentCount = initialList.torrents.length;
      for (const t of initialList.torrents) {
        if (t.name) sensitiveLiterals.push(t.name);
        if (t.hashString) sensitiveLiterals.push(t.hashString);
      }
      refreshSanitizer();

      // Pick a foreign existing torrent for selftest injection (prefer non-paused so torrent-stop would mutate state if unblocked).
      const activeExisting = initialList.torrents.find((t) => t.status !== 0);
      const anyExisting = activeExisting ?? initialList.torrents[0];
      if (anyExisting) {
        foreignTargetId = anyExisting.id;
      }
      return `已连接 Transmission ${daemonInfo.version}（RPC ${daemonInfo.rpcVersion ?? '-'}），当前任务数 ${initialTorrentCount}`;
    });

    // ==================== Phase A: Read-only checks ====================
    await runCheck('A1 登录页与登录成功', async () => {
      const response = await page.goto(webEntryUrl, { timeout: STEP_TIMEOUT_MS });
      expect(response?.status()).toBe(200);
      await expect(page.locator('.login-page')).toBeVisible({ timeout: STEP_TIMEOUT_MS });
      await page.getByLabel('Username', { exact: true }).fill(user, { timeout: STEP_TIMEOUT_MS });
      await page
        .getByLabel('Password', { exact: true })
        .fill(password, { timeout: STEP_TIMEOUT_MS });
      await page
        .getByRole('button', { name: 'Enter workspace', exact: true })
        .click({ timeout: STEP_TIMEOUT_MS });
      await expect(page.locator('.workspace')).toBeVisible({ timeout: STEP_TIMEOUT_MS });
      await expect(page.locator('.login-page')).toHaveCount(0, { timeout: STEP_TIMEOUT_MS });
      await expect(page.locator('.connection')).toContainText('Connected', {
        timeout: STEP_TIMEOUT_MS,
      });
      return '登录页可用，认证后成功进入工作区并显示已连接';
    });

    await runCheck('A2 关于页版本核对与截图', async () => {
      await page
        .getByRole('button', { name: 'About', exact: true })
        .click({ timeout: STEP_TIMEOUT_MS });
      const dialog = page.locator('.about-dialog');
      await expect(dialog).toBeVisible({ timeout: STEP_TIMEOUT_MS });
      await expect(dialog.locator('.about-ui-version')).toHaveText(`v${expectVersion}`, {
        timeout: STEP_TIMEOUT_MS,
      });
      await expect(dialog.locator('.about-transmission')).toHaveText(daemonInfo.version, {
        timeout: STEP_TIMEOUT_MS,
      });
      await expect(dialog.locator('.about-rpc')).toHaveText(String(daemonInfo.rpcVersion ?? ''), {
        timeout: STEP_TIMEOUT_MS,
      });
      await expect(dialog.locator('.about-cache-hint')).toHaveCount(0, {
        timeout: STEP_TIMEOUT_MS,
      });

      // Capture only the About dialog itself so the torrent list is never included.
      await dialog.screenshot({
        path: aboutScreenshotPath,
        animations: 'disabled',
        timeout: STEP_TIMEOUT_MS,
      });

      await page.keyboard.press('Escape');
      await expect(dialog).toHaveCount(0, { timeout: STEP_TIMEOUT_MS });
      return `UI 版本 v${expectVersion}、Transmission ${daemonInfo.version}、RPC ${daemonInfo.rpcVersion} 一致，已保存关于对话框截图`;
    });

    await runCheck('A3 任务列表数量核对', async () => {
      let latestCount = initialTorrentCount;
      let latestDomCount = 0;
      const allTransfersCount = sidebarRow(page, 'All transfers').locator('.tree-number');
      await expect
        .poll(
          async () => {
            const { torrents } = await nodeRpc.torrentGet(['id']);
            latestCount = torrents.length;
            const titleText = (
              await page.locator('.section-title .muted').innerText({ timeout: STEP_TIMEOUT_MS })
            ).trim();
            if ((await allTransfersCount.count()) === 0) return false;
            const sidebarText = (
              await allTransfersCount.innerText({ timeout: STEP_TIMEOUT_MS })
            ).trim();
            const domCount = await page.locator('.desktop-table [data-torrent-id]').count();
            latestDomCount = domCount;
            const domCountOk =
              latestCount === 0 ? domCount === 0 : domCount > 0 && domCount <= latestCount;
            return (
              titleText === `${latestCount} transfers` &&
              sidebarText === `[${latestCount}]` &&
              domCountOk
            );
          },
          { timeout: STEP_TIMEOUT_MS },
        )
        .toBe(true);
      initialTorrentCount = latestCount;
      return `界面标题与侧栏 All transfers 计数均与 RPC torrent-get 一致（共 ${latestCount} 条，虚拟滚动当前渲染 ${latestDomCount} 行）`;
    });

    await runCheck('A4 已有任务详情只读切换', async () => {
      if (initialTorrentCount === 0) {
        return '当前无已有任务，跳过已有任务详情检查';
      }
      const rows = page.locator('.desktop-table [data-torrent-id]');
      await expect(rows.first()).toBeVisible({ timeout: STEP_TIMEOUT_MS });
      await rows.first().locator('.torrent-name').click({ timeout: STEP_TIMEOUT_MS });
      const pane = page.locator('.detail-pane');
      await expect(pane).toBeVisible({ timeout: STEP_TIMEOUT_MS });

      await verifyAllDetailTabsReadOnly(page, STEP_TIMEOUT_MS);

      await pane
        .getByRole('button', { name: 'Collapse details', exact: true })
        .click({ timeout: STEP_TIMEOUT_MS });
      await expect(page.locator('.detail-region')).toHaveCount(0, { timeout: STEP_TIMEOUT_MS });
      return '已只读打开首条已有任务详情并切换全部 4 个标签，未触发任何操作按钮';
    });

    await runCheck('A5 设置对话框只读打开与关闭', async () => {
      await page
        .locator('.toolbar')
        .getByRole('button', { name: 'Settings', exact: true })
        .click({ timeout: STEP_TIMEOUT_MS });
      const settings = page.locator('.settings-dialog');
      await expect(settings).toBeVisible({ timeout: STEP_TIMEOUT_MS });
      await expect(
        settings.getByRole('button', { name: 'Save Transmission parameters', exact: true }),
      ).toBeDisabled({ timeout: STEP_TIMEOUT_MS });
      await page.keyboard.press('Escape');
      await expect(settings).toHaveCount(0, { timeout: STEP_TIMEOUT_MS });
      return '设置对话框可正常打开并按 Esc 关闭，未保存设置';
    });

    // ==================== Phase B: Temporary test task ====================
    await runCheck('B0 确认临时任务哈希不存在', async () => {
      const existing = await nodeRpc.torrentGet(['id', 'hashString'], [tempFixture.hash]);
      expect(existing.torrents).toHaveLength(0);
      return '目标上不存在该临时任务哈希';
    });

    await runCheck('B1 界面添加临时任务（不启动）', async () => {
      await clickToolbarButton(page, 'Add transfer', STEP_TIMEOUT_MS);
      const dialog = page.getByRole('dialog');
      await expect(dialog).toBeVisible({ timeout: STEP_TIMEOUT_MS });
      await dialog.locator('input[type=file]').setInputFiles(
        [
          {
            name: `${tempName}.torrent`,
            mimeType: 'application/x-bittorrent',
            buffer: Buffer.from(tempFixture.metainfo, 'base64'),
          },
        ],
        { timeout: STEP_TIMEOUT_MS },
      );
      const startCheckbox = dialog.getByRole('checkbox', {
        name: 'Start after adding',
        exact: true,
      });
      if (await startCheckbox.isChecked({ timeout: STEP_TIMEOUT_MS })) {
        await startCheckbox.uncheck({ timeout: STEP_TIMEOUT_MS });
      }
      await expect(startCheckbox).not.toBeChecked({ timeout: STEP_TIMEOUT_MS });
      tempAdded = true;
      await dialog
        .getByRole('button', { name: 'Add transfer', exact: true })
        .click({ timeout: STEP_TIMEOUT_MS });
      await expect(dialog).toHaveCount(0, { timeout: STEP_TIMEOUT_MS });

      let addedId: number | null = null;
      await expect
        .poll(
          async () => {
            const { torrents } = await nodeRpc.torrentGet(
              ['id', 'hashString', 'name', 'status', 'isPrivate'],
              [tempFixture.hash],
            );
            if (torrents.length !== 1) return false;
            addedId = torrents[0].id;
            return (
              torrents[0].name === tempName &&
              torrents[0].status === 0 &&
              torrents[0].isPrivate === true
            );
          },
          { timeout: STEP_TIMEOUT_MS },
        )
        .toBe(true);
      tempId = addedId;

      // Filter list to the temporary task and wait for Workspace.vue's 120ms debounced watcher
      // (which calls app.clearChecked()) to finish applying before any row selection in B2-B6.
      await filterToTempTask(page, tempName, STEP_TIMEOUT_MS);
      return '已添加私有临时任务且初始为已暂停状态，RPC 读回一致';
    });

    if (injectMode === 'fail-after-add') {
      await runCheck('B-inject 模拟中途失败', async () => {
        throw new Error('自测注入：添加临时任务后模拟中途异常');
      });
    }

    if (injectMode === 'hang-after-add') {
      await runCheck('B-inject 模拟整体测试超时', () => new Promise<never>(() => {}));
    }

    if (injectMode === 'foreign-write') {
      await runCheck('B-inject 违规写请求拦截触发', async () => {
        if (foreignTargetId === null) {
          throw new Error('自测注入 foreign-write 要求目标上至少存在 1 个已有任务');
        }
        const results = await page.evaluate(
          async ({ targetId, auth, sessionId, currentAltSpeedDownEnabled }) => {
            const send = async (method: string, args: Record<string, unknown>) => {
              try {
                const res = await fetch('/transmission/rpc', {
                  method: 'POST',
                  credentials: 'omit',
                  headers: {
                    'Content-Type': 'application/json',
                    Authorization: auth,
                    ...(sessionId ? { 'X-Transmission-Session-Id': sessionId } : {}),
                  },
                  body: JSON.stringify({ method, arguments: args }),
                });
                return { method, blocked: false, status: res.status };
              } catch {
                return { method, blocked: true, status: 0 };
              }
            };
            const r1 = await send('torrent-stop', { ids: [targetId] });
            const r2 = await send('session-set', {
              'speed-limit-down-enabled': !currentAltSpeedDownEnabled,
              'speed-limit-down': 12345,
            });
            return [r1, r2];
          },
          {
            targetId: foreignTargetId,
            auth: authHeader,
            sessionId: observedSessionId,
            currentAltSpeedDownEnabled: Boolean(sessionBefore?.['speed-limit-down-enabled']),
          },
        );
        expect(results.every((r) => r.blocked)).toBe(true);
        return '已向页面上下文注入 1 次针对已有任务的 torrent-stop 与 1 次 session-set，均被拦截';
      });
    }

    await runCheck('B2 启动临时任务', async () => {
      const row = desktopRow(page, tempName);
      await ensureRowChecked(row, STEP_TIMEOUT_MS);
      await clickToolbarButton(page, 'Start', STEP_TIMEOUT_MS);

      let startedStatus: number | undefined;
      await expect
        .poll(
          async () => {
            const { torrents } = await nodeRpc.torrentGet(['status'], [tempFixture.hash]);
            startedStatus = torrents[0]?.status;
            return startedStatus === 3 || startedStatus === 4;
          },
          { timeout: STEP_TIMEOUT_MS },
        )
        .toBe(true);
      await expect(row.locator('.status-dot')).toHaveText(/^(Queued for download|Downloading)$/, {
        timeout: STEP_TIMEOUT_MS,
      });
      return `临时任务启动成功（RPC status=${startedStatus}，界面状态一致）`;
    });

    await runCheck('B3 暂停临时任务', async () => {
      const row = desktopRow(page, tempName);
      await ensureRowChecked(row, STEP_TIMEOUT_MS);
      await clickToolbarButton(page, 'Pause', STEP_TIMEOUT_MS);

      await expect
        .poll(
          async () =>
            (await nodeRpc.torrentGet(['status'], [tempFixture.hash])).torrents[0]?.status,
          { timeout: STEP_TIMEOUT_MS },
        )
        .toBe(0);
      await expect(row.locator('.status-dot')).toHaveText('Paused', { timeout: STEP_TIMEOUT_MS });
      return '临时任务暂停成功（RPC status=0，界面显示 Paused）';
    });

    await runCheck('B4 重新校验临时任务（确认对话框）', async () => {
      const row = desktopRow(page, tempName);
      await ensureRowChecked(row, STEP_TIMEOUT_MS);
      await clickToolbarButton(page, 'Verify data', STEP_TIMEOUT_MS);

      const dialog = page.getByRole('dialog');
      await expect(dialog).toBeVisible({ timeout: STEP_TIMEOUT_MS });
      await expect(dialog.locator('.target-list')).toContainText(tempName, {
        timeout: STEP_TIMEOUT_MS,
      });

      const verifyResponsePromise = page.waitForResponse(
        (response) => {
          if (!response.url().endsWith('/transmission/rpc') || response.status() !== 200)
            return false;
          try {
            return response.request().postDataJSON()?.method === 'torrent-verify';
          } catch {
            return false;
          }
        },
        { timeout: STEP_TIMEOUT_MS },
      );

      await dialog
        .getByRole('button', { name: 'Start verification', exact: true })
        .click({ timeout: STEP_TIMEOUT_MS });
      await expect(dialog).toHaveCount(0, { timeout: STEP_TIMEOUT_MS });

      const verifyRes = await verifyResponsePromise;
      const verifyBody = (await verifyRes.json()) as { result?: string };
      expect(verifyBody.result).toBe('success');

      await expect
        .poll(
          async () => {
            const { torrents } = await nodeRpc.torrentGet(
              ['status', 'recheckProgress'],
              [tempFixture.hash],
            );
            return { status: torrents[0]?.status, recheckProgress: torrents[0]?.recheckProgress };
          },
          { timeout: STEP_TIMEOUT_MS },
        )
        .toEqual({ status: 0, recheckProgress: 0 });
      await expect(row.locator('.status-dot')).toHaveText('Paused', { timeout: STEP_TIMEOUT_MS });
      return '重新校验确认对话框提交成功，校验完成并回到已暂停状态';
    });

    await runCheck('B5 临时任务详情与标签切换', async () => {
      const row = desktopRow(page, tempName);
      await row.locator('.torrent-name').click({ timeout: STEP_TIMEOUT_MS });
      const pane = page.locator('.detail-pane');
      await expect(pane).toBeVisible({ timeout: STEP_TIMEOUT_MS });
      await expect(pane.locator('.detail-header')).toContainText(tempName, {
        timeout: STEP_TIMEOUT_MS,
      });

      // Overview
      const overviewTab = pane.getByRole('tab', { name: 'Overview', exact: true });
      await overviewTab.click({ timeout: STEP_TIMEOUT_MS });
      await expect(overviewTab).toHaveAttribute('aria-selected', 'true', {
        timeout: STEP_TIMEOUT_MS,
      });
      await expect(pane.locator('.overview-grid')).toContainText(tempFixture.hash, {
        timeout: STEP_TIMEOUT_MS,
      });

      // Files
      const filesTab = pane.getByRole('tab', { name: 'Files', exact: true });
      await filesTab.click({ timeout: STEP_TIMEOUT_MS });
      await expect(filesTab).toHaveAttribute('aria-selected', 'true', {
        timeout: STEP_TIMEOUT_MS,
      });
      await expect(pane.locator('.torrent-file-table')).toContainText(tempName, {
        timeout: STEP_TIMEOUT_MS,
      });

      // Servers (Trackers)
      const trackersTab = pane.getByRole('tab', { name: 'Servers', exact: true });
      await trackersTab.click({ timeout: STEP_TIMEOUT_MS });
      await expect(trackersTab).toHaveAttribute('aria-selected', 'true', {
        timeout: STEP_TIMEOUT_MS,
      });
      await expect(pane.locator('.detail-content')).toContainText('19999/announce', {
        timeout: STEP_TIMEOUT_MS,
      });

      // Peers
      const peersTab = pane.getByRole('tab', { name: 'Peers', exact: true });
      await peersTab.click({ timeout: STEP_TIMEOUT_MS });
      await expect(peersTab).toHaveAttribute('aria-selected', 'true', {
        timeout: STEP_TIMEOUT_MS,
      });
      await expect(pane.locator('.detail-content .n-data-table')).toBeVisible({
        timeout: STEP_TIMEOUT_MS,
      });

      await pane
        .getByRole('button', { name: 'Collapse details', exact: true })
        .click({ timeout: STEP_TIMEOUT_MS });
      await expect(page.locator('.detail-region')).toHaveCount(0, { timeout: STEP_TIMEOUT_MS });
      return '已切换 Overview / Files / Servers / Peers 4 个标签并核对临时任务信息';
    });

    await runCheck('B6 界面删除临时任务并勾选删除数据', async () => {
      const row = desktopRow(page, tempName);
      await ensureRowChecked(row, STEP_TIMEOUT_MS);
      await clickToolbarButton(page, 'Remove', STEP_TIMEOUT_MS);

      const dialog = page.getByRole('dialog');
      await expect(dialog).toBeVisible({ timeout: STEP_TIMEOUT_MS });
      await expect(dialog.locator('.target-list')).toContainText(tempName, {
        timeout: STEP_TIMEOUT_MS,
      });
      const deleteDataCheckbox = dialog.getByRole('checkbox', {
        name: 'Also delete downloaded files',
        exact: true,
      });
      await deleteDataCheckbox.check({ timeout: STEP_TIMEOUT_MS });
      await expect(deleteDataCheckbox).toBeChecked({ timeout: STEP_TIMEOUT_MS });
      await dialog
        .getByRole('button', { name: 'Confirm', exact: true })
        .click({ timeout: STEP_TIMEOUT_MS });
      await expect(dialog).toHaveCount(0, { timeout: STEP_TIMEOUT_MS });

      await expect(row).toHaveCount(0, { timeout: STEP_TIMEOUT_MS });
      await expect
        .poll(async () => (await nodeRpc.torrentGet(['id'], [tempFixture.hash])).torrents.length, {
          timeout: STEP_TIMEOUT_MS,
        })
        .toBe(0);

      // Clear search box back to empty
      await page.locator('.search-input input').fill('', { timeout: STEP_TIMEOUT_MS });
      return '界面删除并勾选删除数据成功，RPC 确认临时任务已不存在';
    });
  } catch (error) {
    fatalError = error;
  } finally {
    // 1. Always enforce cleanup and confirm temporary task hash does not exist.
    try {
      const beforeCleanup = await nodeRpc.torrentGet(['id', 'hashString'], [tempFixture.hash]);
      if (beforeCleanup.torrents.length > 0) {
        await nodeRpc.removeTempOnly(tempFixture.hash);
      }
      const afterCleanup = await nodeRpc.torrentGet(['id', 'hashString'], [tempFixture.hash]);
      if (afterCleanup.torrents.length === 0) {
        cleanup.removed = true;
        cleanup.cleanedBy = 'spec';
      } else {
        cleanup.removed = false;
        cleanup.manualRemoval = buildManualRemovalHint(tempName, tempFixture.hash);
      }
    } catch {
      if (!tempAdded) {
        cleanup.removed = true;
        cleanup.cleanedBy = 'spec';
      } else {
        cleanup.removed = false;
        cleanup.manualRemoval = buildManualRemovalHint(tempName, tempFixture.hash);
      }
    }

    checks.push({
      name: '清理确认（临时任务已移除）',
      passed: cleanup.removed,
      detail: cleanup.removed
        ? '已确认临时任务哈希不存在于目标 daemon'
        : cleanup.manualRemoval || buildManualRemovalHint(tempName, tempFixture.hash),
    });

    // 2. Always compare session-get before & after (excluding documented volatile fields).
    let sessionDetail = '未能完成前后 session-get 对比';
    if (sessionBefore) {
      try {
        const sessionAfter = await nodeRpc.sessionGet();
        const changedFields = diffSessionKeys(sessionBefore, sessionAfter);
        sessionUnchanged = changedFields.length === 0;
        sessionDetail = sessionUnchanged
          ? `前后 session-get 配置一致（已剔除易变字段：${VOLATILE_SESSION_FIELDS.join(', ')}）`
          : `发现 session-get 字段变化：${changedFields.join(', ')}`;
      } catch (error) {
        sessionUnchanged = false;
        sessionDetail = `结束时读取 session-get 失败：${sanitize(error)}`;
      }
    } else {
      sessionUnchanged = false;
      sessionDetail = '初始化读取 session-get 失败，无法比对设置是否不变';
    }
    checks.push({
      name: '设置不变（session-get 前后比对）',
      passed: sessionUnchanged,
      detail: sessionDetail,
    });

    // 3. Record RPC interception guard result.
    checks.push({
      name: 'RPC 安全拦截（零违规写请求）',
      passed: intercepted.length === 0,
      detail:
        intercepted.length === 0
          ? '全程未发现越权写请求或 session-set'
          : `拦截到 ${intercepted.length} 条违规请求（${intercepted.map((i) => i.method).join(', ')}）`,
    });

    // 4. Record pageerror check.
    checks.push({
      name: '页面运行无未捕获异常',
      passed: pageErrors.length === 0,
      detail:
        pageErrors.length === 0
          ? '全程无 pageerror'
          : `捕获 ${pageErrors.length} 条页面异常：${pageErrors[0]}`,
    });

    const ok =
      fatalError === null &&
      checks.every((c) => c.passed) &&
      intercepted.length === 0 &&
      sessionUnchanged &&
      cleanup.removed &&
      pageErrors.length === 0;

    const report: AcceptanceReport = {
      ok,
      expectVersion,
      startedAt,
      finishedAt: new Date().toISOString(),
      checks,
      intercepted,
      sessionUnchanged,
      cleanup,
      counts: { torrents: initialTorrentCount },
      daemon: daemonInfo,
    };

    writeFileSync(reportPath, `${JSON.stringify(report, null, 2)}\n`, 'utf8');
  }

  const finalReport = JSON.parse(readFileSync(reportPath, 'utf8')) as AcceptanceReport;
  expect(finalReport.ok, 'NAS 实机验收未通过，请查看 nas-acceptance.json').toBe(true);
});

async function ensureRowChecked(row: Locator, timeout: number) {
  const checkbox = row.getByRole('checkbox');
  await expect(checkbox).toBeVisible({ timeout });
  if (!(await checkbox.isChecked({ timeout }))) {
    await checkbox.check({ timeout });
  }
  await expect(checkbox).toBeChecked({ timeout });
}

async function clickToolbarButton(page: Page, name: string, timeout: number) {
  const button = page.locator('.toolbar').getByRole('button', { name, exact: true });
  await expect(button).toBeEnabled({ timeout });
  await button.click({ timeout });
}

async function filterToTempTask(page: Page, tempName: string, timeout: number) {
  const searchInput = page.locator('.search-input input');
  const allRows = page.locator('.desktop-table [data-torrent-id]');
  const countLabel = page.locator('.section-title .muted');
  const row = desktopRow(page, tempName);

  await expect
    .poll(
      async () => {
        const text = (await countLabel.innerText({ timeout })).trim();
        const match = /^(\d+)\s+transfers$/.exec(text);
        return match ? Number(match[1]) : 0;
      },
      { timeout },
    )
    .toBeGreaterThanOrEqual(1);

  const countTextBefore = (await countLabel.innerText({ timeout })).trim();
  const countBefore = Number(/^(\d+)/.exec(countTextBefore)?.[1] ?? '0');

  if (countBefore === 1) {
    // Only 1 task is currently displayed (either the temporary task alone, or 1 existing task
    // before refresh adds the temporary task -> at most 2 rows total, both in virtual viewport):
    // check the temporary row before filling search so we can deterministically observe
    // Workspace.vue's 120ms debounced watcher clearing checkedIds.
    await expect(row).toBeVisible({ timeout });
    const checkbox = row.getByRole('checkbox');
    await ensureRowChecked(row, timeout);
    await searchInput.fill(tempName, { timeout });
    await expect(checkbox).not.toBeChecked({ timeout });
    await expect(countLabel).toHaveText('1 transfers', { timeout });
    await expect(allRows).toHaveCount(1, { timeout });
  } else {
    // Multiple tasks exist (potentially thousands under virtual scroll, where tempName may be
    // outside the visible window): filter by tempName first without touching the unfiltered list.
    // Transitioning countLabel from >1 down to '1 transfers' proves Workspace.vue's 120ms
    // debounced watcher fired and cleared checkedIds in the same reactive flush.
    await searchInput.fill(tempName, { timeout });
    await expect(countLabel).toHaveText('1 transfers', { timeout });
    await expect(allRows).toHaveCount(1, { timeout });
  }

  await expect(row).toBeVisible({ timeout });
  await expect(row.locator('.status-dot')).toHaveText('Paused', { timeout });
  return row;
}

async function verifyAllDetailTabsReadOnly(page: Page, timeout: number) {
  const pane = page.locator('.detail-pane');
  const tabs = ['Overview', 'Files', 'Servers', 'Peers'] as const;
  for (const label of tabs) {
    const tab = pane.getByRole('tab', { name: label, exact: true });
    await tab.click({ timeout });
    await expect(tab).toHaveAttribute('aria-selected', 'true', { timeout });
  }
}
