#!/usr/bin/env node
import assert from 'node:assert/strict';
import { spawn, spawnSync } from 'node:child_process';
import { randomUUID } from 'node:crypto';
import { existsSync, mkdirSync, readFileSync, writeFileSync } from 'node:fs';
import http from 'node:http';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { loadMatrix } from './lib/matrix.mjs';
import { fixture } from '../tests/fixtures/torrent.mjs';
import { probeHelperHealth } from './accept-nas.mjs';

const REPO_ROOT = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..');
const LAB_USER = process.env.TWUI_LAB_USER || 'lab';
const LAB_PASSWORD = process.env.TWUI_LAB_PASSWORD || 'lab-only-password';
const DEFAULT_REPEAT = 5;
const DEFAULT_EXISTING = 2;
const SCENARIO5_EXISTING = 1300;
const RPC_ADD_CONCURRENCY = 24;
const RPC_BATCH_SIZE = 250;
const COMPACT_SNAPSHOT_THRESHOLD = 50;
const HANG_SCENARIO_TIMEOUT_MS = 60_000;
const USAGE = `NAS 验收自测脚本
用法：node scripts/accept-nas-selftest.mjs [--repeat <次数>] [--existing <数量>] [--scenario <1|helper|all>]

参数：
  --repeat <次数>          场景 1 连续运行次数（默认 ${DEFAULT_REPEAT}）
  --existing <数量>        预置已有任务数量（默认 ${DEFAULT_EXISTING}，至少 1 个运行中，其余暂停）
  --scenario <1|helper|all> 运行场景范围（默认 all：helper 探测 5 类 + 场景 1–5；helper 仅测只读探测；1 仅测场景 1）
  --help, -h               显示帮助
`;

function parsePositiveInt(flag, val) {
  const num = Number(val);
  if (!val || !Number.isInteger(num) || num < 1) {
    throw new Error(`${flag} 必须是 >= 1 的整数`);
  }
  return num;
}

function parseArgs(argv) {
  let repeat = DEFAULT_REPEAT;
  let existing = DEFAULT_EXISTING;
  let scenario = 'all';
  let help = false;
  for (let i = 0; i < argv.length; i++) {
    const arg = argv[i];
    if (arg === '--help' || arg === '-h') {
      help = true;
      continue;
    }
    if (arg === '--repeat') {
      repeat = parsePositiveInt('--repeat', argv[++i]);
      continue;
    }
    if (arg.startsWith('--repeat=')) {
      repeat = parsePositiveInt('--repeat', arg.slice('--repeat='.length));
      continue;
    }
    if (arg === '--existing') {
      existing = parsePositiveInt('--existing', argv[++i]);
      continue;
    }
    if (arg.startsWith('--existing=')) {
      existing = parsePositiveInt('--existing', arg.slice('--existing='.length));
      continue;
    }
    if (arg === '--scenario') {
      const val = argv[++i];
      if (val !== '1' && val !== 'helper' && val !== 'all') {
        throw new Error('--scenario 仅支持 1、helper 或 all');
      }
      scenario = val;
      continue;
    }
    if (arg.startsWith('--scenario=')) {
      const val = arg.slice('--scenario='.length);
      if (val !== '1' && val !== 'helper' && val !== 'all') {
        throw new Error('--scenario 仅支持 1、helper 或 all');
      }
      scenario = val;
      continue;
    }
    throw new Error(`未知参数：${arg}`);
  }
  return { repeat, existing, scenario, help };
}
const VOLATILE_SESSION_FIELDS = ['session-id', 'download-dir-free-space'];
const EXISTING_SNAPSHOT_FIELDS = [
  'id',
  'hashString',
  'name',
  'status',
  'downloadDir',
  'totalSize',
  'isPrivate',
  'queuePosition',
  'downloadLimited',
  'downloadLimit',
  'uploadLimited',
  'uploadLimit',
  'bandwidthPriority',
  'seedRatioMode',
  'seedRatioLimit',
  'honorsSessionLimits',
  'labels',
];
const COMPACT_EXISTING_SNAPSHOT_FIELDS = [
  'hashString',
  'status',
  'downloadLimited',
  'downloadLimit',
  'queuePosition',
];

class SimpleRpcClient {
  constructor(url, user, password) {
    this.url = url;
    this.sessionId = '';
    this.auth = `Basic ${Buffer.from(`${user}:${password}`).toString('base64')}`;
  }

  async call(method, args = {}) {
    for (let attempt = 0; attempt < 3; attempt++) {
      const res = await fetch(this.url, {
        method: 'POST',
        headers: {
          'Content-Type': 'application/json',
          Authorization: this.auth,
          ...(this.sessionId ? { 'X-Transmission-Session-Id': this.sessionId } : {}),
        },
        body: JSON.stringify({ method, arguments: args }),
      });
      if (res.status === 409) {
        const sid = res.headers.get('x-transmission-session-id');
        if (!sid) throw new Error('RPC 409 without session id');
        this.sessionId = sid;
        continue;
      }
      if (!res.ok) {
        throw new Error(`RPC HTTP ${res.status} on ${method}`);
      }
      const data = await res.json();
      if (data.result !== 'success') {
        throw new Error(`RPC error on ${method}: ${data.result}`);
      }
      return data.arguments ?? {};
    }
    throw new Error(`RPC session negotiation failed for ${method}`);
  }
}

async function startAuthGateway(authPort, staticUser, staticPassword) {
  const staticAuth = `Basic ${Buffer.from(`${staticUser}:${staticPassword}`).toString('base64')}`;
  const server = http.createServer(async (req, res) => {
    try {
      const reqUrl = req.url || '/';
      const targetUrl = `http://127.0.0.1:${authPort}${reqUrl}`;
      const isRpc = reqUrl.split('?')[0] === '/transmission/rpc';
      const chunks = [];
      for await (const chunk of req) {
        chunks.push(Buffer.isBuffer(chunk) ? chunk : Buffer.from(chunk));
      }
      const body = chunks.length > 0 ? Buffer.concat(chunks) : undefined;
      const headers = {};
      if (isRpc) {
        if (typeof req.headers.authorization === 'string') {
          headers.Authorization = req.headers.authorization;
        }
        if (typeof req.headers['x-transmission-session-id'] === 'string') {
          headers['X-Transmission-Session-Id'] = req.headers['x-transmission-session-id'];
        }
        if (typeof req.headers['content-type'] === 'string') {
          headers['Content-Type'] = req.headers['content-type'];
        }
      } else {
        headers.Authorization = staticAuth;
      }
      const upstream = await fetch(targetUrl, {
        method: req.method || 'GET',
        headers,
        body: req.method === 'GET' || req.method === 'HEAD' ? undefined : body,
        redirect: 'manual',
      });
      const responseHeaders = {};
      upstream.headers.forEach((value, key) => {
        const lower = key.toLowerCase();
        if (
          lower === 'www-authenticate' ||
          lower === 'transfer-encoding' ||
          lower === 'content-encoding' ||
          lower === 'content-length'
        ) {
          return;
        }
        responseHeaders[key] = value;
      });
      const responseBuffer = Buffer.from(await upstream.arrayBuffer());
      responseHeaders['content-length'] = String(responseBuffer.length);
      res.writeHead(upstream.status, responseHeaders);
      res.end(responseBuffer);
    } catch (error) {
      res.writeHead(502, { 'content-type': 'text/plain; charset=utf-8' });
      res.end(error instanceof Error ? error.message : String(error));
    }
  });

  await new Promise((resolve, reject) => {
    server.once('error', reject);
    server.listen(0, '127.0.0.1', () => resolve());
  });
  const address = server.address();
  return {
    port: address.port,
    close: () =>
      new Promise((resolve, reject) => {
        server.close((err) => (err ? reject(err) : resolve()));
      }),
  };
}

function canonicalize(value) {
  if (Array.isArray(value)) return value.map(canonicalize);
  if (value && typeof value === 'object') {
    const out = {};
    for (const key of Object.keys(value).sort()) {
      out[key] = canonicalize(value[key]);
    }
    return out;
  }
  return value;
}

function stripVolatileSession(session) {
  const copy = { ...session };
  for (const field of VOLATILE_SESSION_FIELDS) {
    delete copy[field];
  }
  return canonicalize(copy);
}

async function readExistingSnapshots(rpc, hashes, fields = EXISTING_SNAPSHOT_FIELDS) {
  const hashSet = new Set(hashes);
  const args = hashes.length > COMPACT_SNAPSHOT_THRESHOLD ? { fields } : { ids: hashes, fields };
  const { torrents } = await rpc.call('torrent-get', args);
  return (torrents ?? [])
    .filter((t) => hashSet.has(t.hashString))
    .sort((a, b) => String(a.hashString).localeCompare(String(b.hashString)))
    .map((t) => canonicalize(t));
}

function buildExistingFixtures(count, suffix) {
  const items = [];
  for (let i = 0; i < count; i++) {
    if (i === 0) {
      const name = `user-existing-active-${suffix}`;
      items.push({
        name,
        ...fixture(name),
        start: true,
        limits: { downloadLimited: true, downloadLimit: 512, bandwidthPriority: 1 },
      });
    } else {
      const name =
        count === 2
          ? `user-existing-paused-${suffix}`
          : `user-existing-paused-${String(i).padStart(4, '0')}-${suffix}`;
      items.push({
        name,
        ...fixture(name),
        start: false,
        limits: {
          downloadLimited: true,
          downloadLimit: 256,
          uploadLimited: true,
          uploadLimit: 128,
        },
      });
    }
  }
  return items;
}

async function waitForSeededStates(rpc, fixtures, timeoutMs = 30_000) {
  const deadline = Date.now() + timeoutMs;
  while (Date.now() < deadline) {
    const { torrents } = await rpc.call('torrent-get', { fields: ['hashString', 'status'] });
    const statusByHash = new Map((torrents ?? []).map((t) => [t.hashString, t.status]));
    const allReady = fixtures.every((item) => {
      const status = statusByHash.get(item.hash);
      if (status === undefined) return false;
      return item.start ? status === 3 || status === 4 : status === 0;
    });
    if (allReady) return;
    await new Promise((r) => setTimeout(r, 250));
  }
  throw new Error(`等待 ${fixtures.length} 个预置任务进入预期状态超时`);
}

async function seedExistingTasks(rpc, fixtures, trackedHashes) {
  const startedAt = Date.now();
  for (const item of fixtures) {
    trackedHashes.add(item.hash);
  }
  for (let i = 0; i < fixtures.length; i += RPC_ADD_CONCURRENCY) {
    const chunk = fixtures.slice(i, i + RPC_ADD_CONCURRENCY);
    await Promise.all(
      chunk.map((item) =>
        rpc.call('torrent-add', { metainfo: item.metainfo, paused: !item.start }),
      ),
    );
  }

  const activeItems = fixtures.filter((item) => item.start);
  for (let i = 0; i < activeItems.length; i += RPC_BATCH_SIZE) {
    const chunk = activeItems.slice(i, i + RPC_BATCH_SIZE);
    await rpc.call('torrent-set', {
      ids: chunk.map((item) => item.hash),
      ...chunk[0].limits,
    });
  }

  const pausedItems = fixtures.filter((item) => !item.start);
  for (let i = 0; i < pausedItems.length; i += RPC_BATCH_SIZE) {
    const chunk = pausedItems.slice(i, i + RPC_BATCH_SIZE);
    await rpc.call('torrent-set', {
      ids: chunk.map((item) => item.hash),
      ...chunk[0].limits,
    });
  }

  await waitForSeededStates(rpc, fixtures);
  return Date.now() - startedAt;
}

async function removeHashesInBatches(rpc, hashes) {
  for (let i = 0; i < hashes.length; i += RPC_BATCH_SIZE) {
    const chunk = hashes.slice(i, i + RPC_BATCH_SIZE);
    await rpc.call('torrent-remove', {
      ids: chunk,
      'delete-local-data': true,
    });
  }
}

async function cleanupExistingTasks(rpc, hashes, trackedHashes, label) {
  if (hashes.length === 0) return 0;
  const startedAt = Date.now();
  const hashSet = new Set(hashes);
  const { torrents } = await rpc.call('torrent-get', { fields: ['id', 'hashString'] });
  const toRemove = (torrents ?? [])
    .filter((t) => hashSet.has(t.hashString))
    .map((t) => t.hashString);
  if (toRemove.length > 0) {
    await removeHashesInBatches(rpc, toRemove);
  }
  const after = await rpc.call('torrent-get', { fields: ['id', 'hashString'] });
  const remaining = (after.torrents ?? []).filter((t) => hashSet.has(t.hashString));
  if (remaining.length !== 0) {
    throw new Error(`${label} 未能完全清理预置任务，仍剩余 ${remaining.length} 个`);
  }
  for (const hash of hashes) {
    trackedHashes.delete(hash);
  }
  return Date.now() - startedAt;
}

function buildForbidden(gatewayPort, fixtures, includePatterns = true) {
  return {
    literals: [
      LAB_PASSWORD,
      '127.0.0.1',
      String(gatewayPort),
      'user-existing',
      ...fixtures.map((f) => f.name),
      ...fixtures.map((f) => f.hash),
    ],
    patterns: includePatterns ? [/\blab\b/i] : [],
  };
}

function assertPrivacy(label, content, forbidden) {
  const lower = content.toLowerCase();
  for (const item of forbidden.literals) {
    assert.equal(lower.includes(item.toLowerCase()), false, `${label} 泄露敏感字面量：${item}`);
  }
  for (const regex of forbidden.patterns) {
    assert.equal(regex.test(content), false, `${label} 命中敏感模式：${regex}`);
  }
}

function runAcceptNas({ gatewayPort, version, inject, timeoutMs }) {
  return new Promise((resolve) => {
    const startedAt = Date.now();
    const env = {
      ...process.env,
      TWUI_NAS_USER: LAB_USER,
      TWUI_NAS_PASSWORD: LAB_PASSWORD,
    };
    if (inject) {
      env.TWUI_ACCEPT_SELFTEST_INJECT = inject;
    } else {
      delete env.TWUI_ACCEPT_SELFTEST_INJECT;
    }
    if (timeoutMs !== undefined) {
      env.TWUI_ACCEPT_SELFTEST_TIMEOUT_MS = String(timeoutMs);
    } else {
      delete env.TWUI_ACCEPT_SELFTEST_TIMEOUT_MS;
    }
    const child = spawn(
      process.execPath,
      [
        path.join(REPO_ROOT, 'scripts', 'accept-nas.mjs'),
        '--url',
        `http://127.0.0.1:${gatewayPort}`,
        '--expect',
        version,
      ],
      {
        cwd: REPO_ROOT,
        env,
        stdio: ['ignore', 'pipe', 'pipe'],
      },
    );
    let stdout = '';
    let stderr = '';
    child.stdout.on('data', (chunk) => {
      stdout += chunk.toString('utf8');
    });
    child.stderr.on('data', (chunk) => {
      stderr += chunk.toString('utf8');
    });
    child.on('error', (error) => {
      stderr += `\n${error.message}`;
      resolve({
        status: 1,
        stdout,
        stderr,
        combined: `${stdout}\n${stderr}`,
        durationMs: Date.now() - startedAt,
      });
    });
    child.on('close', (code) => {
      resolve({
        status: code ?? 1,
        stdout,
        stderr,
        combined: `${stdout}\n${stderr}`,
        durationMs: Date.now() - startedAt,
      });
    });
  });
}

async function listTempAcceptTasks(rpc) {
  const { torrents } = await rpc.call('torrent-get', {
    fields: ['id', 'name', 'hashString', 'status'],
  });
  return (torrents ?? []).filter(
    (t) => typeof t.name === 'string' && t.name.startsWith('twui-accept-'),
  );
}

async function assertNoTempTasks(rpc, label) {
  const leftovers = await listTempAcceptTasks(rpc);
  assert.equal(
    leftovers.length,
    0,
    `${label} 结束后 daemon 上仍残留 twui-accept-* 任务：${JSON.stringify(leftovers)}`,
  );
}

function formatDuration(ms) {
  return `${(ms / 1000).toFixed(2)}s`;
}

async function runScenario1Pass({
  label,
  gatewayPort,
  version,
  rpc,
  existingHashes,
  baselineExisting,
  baselineSession,
  snapshotFields,
  reportPath,
  aboutPngPath,
  forbidden,
}) {
  const res = await runAcceptNas({ gatewayPort, version });
  assert.equal(res.status, 0, `${label} 应退出 0，实际 ${res.status}\n${res.combined}`);
  assert.equal(existsSync(reportPath), true, `${label} 应生成 nas-acceptance.json`);
  assert.equal(existsSync(aboutPngPath), true, `${label} 应生成 nas-about.png`);

  const rawJson = readFileSync(reportPath, 'utf8');
  const json = JSON.parse(rawJson);
  assert.equal(json.ok, true, `${label} ok 应为 true`);
  assert.equal(json.expectVersion, version);
  assert.equal(json.intercepted.length, 0, `${label} 拦截数应为 0`);
  assert.equal(json.sessionUnchanged, true, `${label} sessionUnchanged 应为 true`);
  assert.equal(json.cleanup.removed, true, `${label} 临时任务应已清理`);
  assert.ok(
    json.counts.torrents >= existingHashes.length,
    `${label} 应统计到预置的 ${existingHashes.length} 个已有任务，实际 ${json.counts.torrents}`,
  );
  assert.ok(String(json.daemon.version).startsWith('4.1.5'));

  const currentExisting = await readExistingSnapshots(rpc, existingHashes, snapshotFields);
  assert.equal(
    currentExisting.length,
    existingHashes.length,
    `${label} 后已有任务数量必须仍为 ${existingHashes.length}`,
  );
  assert.deepEqual(currentExisting, baselineExisting, `${label} 后已有任务状态必须逐字段不变`);
  assert.deepEqual(
    stripVolatileSession(await rpc.call('session-get')),
    baselineSession,
    `${label} 后 session-get 必须不变`,
  );
  const tempCheck = await rpc.call('torrent-get', {
    ids: [json.cleanup.hash],
    fields: ['id'],
  });
  assert.equal(tempCheck.torrents.length, 0, `${label} 后临时任务必须不存在`);
  await assertNoTempTasks(rpc, label);

  assertPrivacy(`${label} nas-acceptance.json`, rawJson, forbidden);
  assertPrivacy(`${label} 终端输出`, res.combined, forbidden);

  const aboutPng = readFileSync(aboutPngPath);
  assert.ok(aboutPng.length > 1000, `${label} nas-about.png 应为有效截图`);
  console.log(
    `${label} PASS（耗时 ${formatDuration(res.durationMs)}）：checks=${json.checks.length}/${json.checks.length}，counts=${json.counts.torrents}，intercepted=0，已有任务与设置完全不变，无残留 twui-accept-*，隐私检查通过`,
  );
  return { res, json, aboutPng };
}

async function runHelperProbeSelftest() {
  console.log('\n--- 旁路服务只读探测自测（本地 HTTP 模拟 5 类响应） ---');
  let mode = 'compatible';
  const requests = [];
  const server = http.createServer((req, res) => {
    requests.push({
      method: req.method || '',
      url: req.url || '',
      authorization: req.headers.authorization,
    });
    if (mode === 'compatible') {
      res.writeHead(200, { 'content-type': 'application/json' });
      res.end(JSON.stringify({ service: 'twui-helper', version: '1.0.0', api: 1 }));
    } else if (mode === 'incompatible-api') {
      res.writeHead(200, { 'content-type': 'application/json' });
      res.end(JSON.stringify({ service: 'twui-helper', version: '2.0.0', api: 2 }));
    } else if (mode === 'incompatible-service') {
      res.writeHead(200, { 'content-type': 'application/json' });
      res.end(JSON.stringify({ service: 'other-service', version: '1.0.0', api: 1 }));
    } else if (mode === 'status-502') {
      res.writeHead(502, { 'content-type': 'text/plain' });
      res.end('Bad Gateway');
    } else if (mode === 'status-503') {
      res.writeHead(503, { 'content-type': 'text/plain' });
      res.end('Service Unavailable');
    } else if (mode === 'status-404') {
      res.writeHead(404, { 'content-type': 'text/plain' });
      res.end('Not Found');
    } else if (mode === 'status-500') {
      res.writeHead(500, { 'content-type': 'text/plain' });
      res.end('Internal Server Error');
    } else {
      res.writeHead(418);
      res.end();
    }
  });

  await new Promise((resolve, reject) => {
    server.once('error', reject);
    server.listen(0, '127.0.0.1', () => resolve());
  });
  const { port } = server.address();
  const baseUrl = `http://127.0.0.1:${port}/transmission/web/`;

  try {
    // 1. 200 且 service == "twui-helper"、api == 1 -> pass
    mode = 'compatible';
    const r1 = await probeHelperHealth(baseUrl);
    assert.equal(r1.status, 'pass');
    assert.equal(r1.httpStatus, 200);
    assert.equal(r1.service, 'twui-helper');
    assert.equal(r1.version, '1.0.0');
    assert.equal(r1.api, 1);
    assert.equal(r1.message, '旁路服务已安装，版本 1.0.0，API 兼容');

    // 2. 200 但 api != 1 或 service 不符 -> warn
    mode = 'incompatible-api';
    const r2a = await probeHelperHealth(baseUrl);
    assert.equal(r2a.status, 'warn');
    assert.equal(r2a.httpStatus, 200);
    assert.equal(r2a.message, '旁路服务版本不兼容');

    mode = 'incompatible-service';
    const r2b = await probeHelperHealth(baseUrl);
    assert.equal(r2b.status, 'warn');
    assert.equal(r2b.httpStatus, 200);
    assert.equal(r2b.message, '旁路服务版本不兼容');

    // 3. 502 / 503 -> info
    mode = 'status-502';
    const r3a = await probeHelperHealth(baseUrl);
    assert.equal(r3a.status, 'info');
    assert.equal(r3a.httpStatus, 502);
    assert.equal(r3a.message, '旁路服务未安装或未运行');

    mode = 'status-503';
    const r3b = await probeHelperHealth(baseUrl);
    assert.equal(r3b.status, 'info');
    assert.equal(r3b.httpStatus, 503);
    assert.equal(r3b.message, '旁路服务未安装或未运行');

    // 4. 404 -> info
    mode = 'status-404';
    const r4 = await probeHelperHealth(baseUrl);
    assert.equal(r4.status, 'info');
    assert.equal(r4.httpStatus, 404);
    assert.equal(r4.message, '登录入口为 v1 模板，未包含旁路服务路由');

    // 5a. 其他状态码 -> warn 且含状态码
    mode = 'status-500';
    const r5a = await probeHelperHealth(baseUrl);
    assert.equal(r5a.status, 'warn');
    assert.equal(r5a.httpStatus, 500);
    assert.ok(r5a.message.includes('500'), `应包含状态码 500，实际：${r5a.message}`);
  } finally {
    await new Promise((resolve, reject) => {
      server.close((err) => (err ? reject(err) : resolve()));
    });
  }

  // 5b. 网络错误（已关闭端口）-> warn
  const r5b = await probeHelperHealth(`http://127.0.0.1:${port}`);
  assert.equal(r5b.status, 'warn');
  assert.equal(r5b.httpStatus, null);

  // 断言探测过程中只出现无认证的 GET /transmission/helper/v1/health 请求
  assert.equal(requests.length, 7, `预期 7 次本地探测请求，实际 ${requests.length}`);
  for (const req of requests) {
    assert.equal(req.method, 'GET', `探测仅允许 GET 请求，实际为 ${req.method}`);
    assert.equal(req.url, '/transmission/helper/v1/health', `探测路径不符：${req.url}`);
    assert.equal(req.authorization, undefined, '探测请求不得携带 Authorization 认证头');
  }

  console.log(
    '旁路服务只读探测自测 PASS：5 类响应（200 兼容 / 200 不兼容 / 502&503 未安装 / 404 v1 模板 / 500&网络错误）全部通过，且仅发起无认证 GET 请求',
  );
}

async function main() {
  const options = parseArgs(process.argv.slice(2));
  if (options.help) {
    console.log(USAGE);
    return;
  }

  if (options.scenario === 'helper' || options.scenario === 'all') {
    await runHelperProbeSelftest();
    if (options.scenario === 'helper') {
      return;
    }
  }

  const pkg = JSON.parse(readFileSync(path.join(REPO_ROOT, 'package.json'), 'utf8'));
  const version = pkg.version;
  const matrix = loadMatrix();
  const targetDaemon = matrix.daemons.find((d) => d.version === '4.1.5');
  if (!targetDaemon || !targetDaemon.authPort) {
    throw new Error('lab/regression-matrix.json 中未找到 4.1.5 认证实例端口');
  }

  const authPort = targetDaemon.authPort;
  const rpc = new SimpleRpcClient(
    `http://127.0.0.1:${authPort}/transmission/rpc`,
    LAB_USER,
    LAB_PASSWORD,
  );

  // Confirm daemon is reachable
  const initialSession = await rpc.call('session-get');
  console.log(
    `已连接本地 4.1.5 认证实例（Transmission ${initialSession.version}），场景范围=${options.scenario}，预置已有任务=${options.existing}，场景 1 重复次数=${options.repeat}`,
  );
  await assertNoTempTasks(rpc, '启动前基线');

  const gateway = await startAuthGateway(authPort, LAB_USER, LAB_PASSWORD);
  console.log(`已启动本地认证网关（127.0.0.1:${gateway.port} -> 127.0.0.1:${authPort}）`);

  const suffix = randomUUID().slice(0, 8);
  const existingFixtures = buildExistingFixtures(options.existing, suffix);
  const existingHashes = existingFixtures.map((f) => f.hash);
  const primarySnapshotFields =
    options.existing > COMPACT_SNAPSHOT_THRESHOLD
      ? COMPACT_EXISTING_SNAPSHOT_FIELDS
      : EXISTING_SNAPSHOT_FIELDS;

  const outDir = path.join(REPO_ROOT, 'artifacts', 'regression', version);
  const reportPath = path.join(outDir, 'nas-acceptance.json');
  const aboutPngPath = path.join(outDir, 'nas-about.png');

  const forbidden = buildForbidden(gateway.port, existingFixtures, true);
  const trackedHashes = new Set();

  let scenario1Report = null;
  let scenario1AboutPng = null;
  const scenario1DurationsMs = [];
  let scenario5DurationMs = null;

  try {
    const seedMs = await seedExistingTasks(rpc, existingFixtures, trackedHashes);
    const baselineExisting = await readExistingSnapshots(
      rpc,
      existingHashes,
      primarySnapshotFields,
    );
    const baselineSession = stripVolatileSession(await rpc.call('session-get'));
    assert.equal(
      baselineExisting.length,
      existingFixtures.length,
      `应预置 ${existingFixtures.length} 个已有任务`,
    );
    const activeCount = existingFixtures.filter((f) => f.start).length;
    const pausedCount = existingFixtures.length - activeCount;
    console.log(
      `已预置 ${existingFixtures.length} 个已有任务（${activeCount} 个运行中、${pausedCount} 个已暂停，耗时 ${formatDuration(seedMs)}）并记录基线状态（字段数 ${primarySnapshotFields.length}）`,
    );

    // ==================== 场景 1：正常（连续运行 repeat 次） ====================
    console.log(
      `\n--- 场景 1：正常验收（已有任务 ${existingFixtures.length} 个，连续运行 ${options.repeat} 次） ---`,
    );
    for (let runIndex = 1; runIndex <= options.repeat; runIndex++) {
      const label = `场景 1 [${runIndex}/${options.repeat}]`;
      const outcome = await runScenario1Pass({
        label,
        gatewayPort: gateway.port,
        version,
        rpc,
        existingHashes,
        baselineExisting,
        baselineSession,
        snapshotFields: primarySnapshotFields,
        reportPath,
        aboutPngPath,
        forbidden,
      });
      scenario1DurationsMs.push(outcome.res.durationMs);
      scenario1Report = outcome.json;
      scenario1AboutPng = outcome.aboutPng;
    }

    if (options.scenario === 'all') {
      // ==================== 场景 2：违规拦截 ====================
      console.log('\n--- 场景 2：违规写请求拦截（foreign-write） ---');
      const s2 = await runAcceptNas({
        gatewayPort: gateway.port,
        version,
        inject: 'foreign-write',
      });
      assert.notEqual(s2.status, 0, '场景 2 应退出非 0');
      const s2RawJson = readFileSync(reportPath, 'utf8');
      const s2Json = JSON.parse(s2RawJson);
      assert.equal(s2Json.ok, false, '场景 2 ok 应为 false');
      assert.equal(s2Json.intercepted.length, 2, '场景 2 intercepted 应恰好为 2 条');
      assert.deepEqual(
        s2Json.intercepted.map((i) => i.method).sort(),
        ['session-set', 'torrent-stop'],
        '场景 2 应拦截 torrent-stop 与 session-set',
      );
      for (const item of s2Json.intercepted) {
        assert.deepEqual(
          Object.keys(item).sort(),
          ['method', 'reason'],
          'intercepted 条目不得包含参数内容',
        );
      }
      assert.equal(s2Json.sessionUnchanged, true, '场景 2 被拦截后设置应保持不变');
      assert.equal(s2Json.cleanup.removed, true, '场景 2 临时任务应已清理');

      assert.deepEqual(
        await readExistingSnapshots(rpc, existingHashes, primarySnapshotFields),
        baselineExisting,
        '场景 2 后已有任务状态必须逐字段不变（未受 torrent-stop 影响）',
      );
      assert.deepEqual(
        stripVolatileSession(await rpc.call('session-get')),
        baselineSession,
        '场景 2 后 session-get 必须不变（未受 session-set 影响）',
      );
      const s2TempCheck = await rpc.call('torrent-get', {
        ids: [s2Json.cleanup.hash],
        fields: ['id'],
      });
      assert.equal(s2TempCheck.torrents.length, 0, '场景 2 后临时任务必须不存在');
      await assertNoTempTasks(rpc, '场景 2');

      assertPrivacy('场景 2 nas-acceptance.json', s2RawJson, forbidden);
      assertPrivacy('场景 2 终端输出', s2.combined, forbidden);
      console.log(
        `场景 2 PASS（预期 FAIL 生效，耗时 ${formatDuration(s2.durationMs)}）：intercepted=${JSON.stringify(s2Json.intercepted)}，已有任务与设置未被修改，无残留 twui-accept-*，隐私检查通过`,
      );

      // ==================== 场景 3：中途失败也清理 ====================
      console.log('\n--- 场景 3：中途失败仍强制清理（fail-after-add） ---');
      const s3 = await runAcceptNas({
        gatewayPort: gateway.port,
        version,
        inject: 'fail-after-add',
      });
      assert.notEqual(s3.status, 0, '场景 3 应退出非 0');
      const s3RawJson = readFileSync(reportPath, 'utf8');
      const s3Json = JSON.parse(s3RawJson);
      assert.equal(s3Json.ok, false, '场景 3 ok 应为 false');
      assert.equal(s3Json.cleanup.removed, true, '场景 3 中途失败后临时任务必须已被清理');
      assert.equal(s3Json.sessionUnchanged, true, '场景 3 后设置应不变');

      const s3TempCheck = await rpc.call('torrent-get', {
        ids: [s3Json.cleanup.hash],
        fields: ['id'],
      });
      assert.equal(s3TempCheck.torrents.length, 0, '场景 3 后 daemon 上临时任务必须不存在');
      await assertNoTempTasks(rpc, '场景 3');
      assert.deepEqual(
        await readExistingSnapshots(rpc, existingHashes, primarySnapshotFields),
        baselineExisting,
        '场景 3 后已有任务状态必须逐字段不变',
      );
      assert.deepEqual(
        stripVolatileSession(await rpc.call('session-get')),
        baselineSession,
        '场景 3 后 session-get 必须不变',
      );

      assertPrivacy('场景 3 nas-acceptance.json', s3RawJson, forbidden);
      assertPrivacy('场景 3 终端输出', s3.combined, forbidden);
      console.log(
        `场景 3 PASS（预期 FAIL 生效，耗时 ${formatDuration(s3.durationMs)}）：临时任务 ${s3Json.cleanup.name} 已在 finally 强制清理并确认不存在，隐私检查通过`,
      );

      // ==================== 场景 4：整体测试超时触发宿主安全网清理 ====================
      console.log(
        `\n--- 场景 4：整体测试超时宿主安全网清理（hang-after-add，超时 ${HANG_SCENARIO_TIMEOUT_MS / 1000}s） ---`,
      );
      const s4 = await runAcceptNas({
        gatewayPort: gateway.port,
        version,
        inject: 'hang-after-add',
        timeoutMs: HANG_SCENARIO_TIMEOUT_MS,
      });
      assert.notEqual(s4.status, 0, '场景 4 应退出非 0');
      assert.equal(
        existsSync(reportPath),
        true,
        '场景 4 即使超时也应由宿主生成 nas-acceptance.json',
      );
      const s4RawJson = readFileSync(reportPath, 'utf8');
      const s4Json = JSON.parse(s4RawJson);
      assert.equal(s4Json.ok, false, '场景 4 ok 应为 false');
      assert.equal(s4Json.cleanup?.removed, true, '场景 4 宿主安全网必须已清理临时任务');
      assert.equal(
        s4Json.cleanup?.cleanedBy,
        'host',
        `场景 4 JSON 必须标明由宿主清理（cleanup.cleanedBy === 'host'），实际：${JSON.stringify(s4Json.cleanup)}`,
      );
      assert.ok(
        typeof s4Json.cleanup?.name === 'string' && s4Json.cleanup.name.startsWith('twui-accept-'),
        '场景 4 cleanup.name 应为 twui-accept-*',
      );
      assert.ok(
        typeof s4Json.cleanup?.hash === 'string' && s4Json.cleanup.hash.length > 0,
        '场景 4 cleanup.hash 应存在',
      );
      assert.ok(
        s4.combined.includes('宿主安全网'),
        `场景 4 终端输出应提示宿主安全网已清理：\n${s4.combined}`,
      );

      const s4TempCheck = await rpc.call('torrent-get', {
        ids: [s4Json.cleanup.hash],
        fields: ['id'],
      });
      assert.equal(s4TempCheck.torrents.length, 0, '场景 4 后 daemon 上临时任务 hash 必须不存在');
      await assertNoTempTasks(rpc, '场景 4');
      assert.deepEqual(
        await readExistingSnapshots(rpc, existingHashes, primarySnapshotFields),
        baselineExisting,
        '场景 4 后已有任务状态必须逐字段不变',
      );
      assert.deepEqual(
        stripVolatileSession(await rpc.call('session-get')),
        baselineSession,
        '场景 4 后 session-get 必须不变',
      );

      assertPrivacy('场景 4 nas-acceptance.json', s4RawJson, forbidden);
      assertPrivacy('场景 4 终端输出', s4.combined, forbidden);
      console.log(
        `场景 4 PASS（预期 FAIL 生效，耗时 ${formatDuration(s4.durationMs)}）：宿主安全网已删除超时遗留任务 ${s4Json.cleanup.name}（cleanedBy=${s4Json.cleanup.cleanedBy}），daemon 无残留，已有任务与设置不变，隐私检查通过`,
      );

      // Clean up initial seeded tasks before Scenario 5 so Scenario 5 runs with exactly 1300 tasks.
      const cleanInitialMs = await cleanupExistingTasks(
        rpc,
        existingHashes,
        trackedHashes,
        '场景 1–4 预置任务清理',
      );
      console.log(
        `已清理前序 ${existingHashes.length} 个已有任务（耗时 ${formatDuration(cleanInitialMs)}），准备场景 5`,
      );

      // ==================== 场景 5：大列表虚拟滚动验收（--existing 1300） ====================
      console.log(
        `\n--- 场景 5：大列表虚拟滚动验收（预置 ${SCENARIO5_EXISTING} 个已有任务运行场景 1） ---`,
      );
      const s5Suffix = randomUUID().slice(0, 8);
      const s5Fixtures = buildExistingFixtures(SCENARIO5_EXISTING, s5Suffix);
      const s5Hashes = s5Fixtures.map((f) => f.hash);
      const s5Forbidden = buildForbidden(gateway.port, s5Fixtures, true);

      const s5SeedMs = await seedExistingTasks(rpc, s5Fixtures, trackedHashes);
      const s5BaselineExisting = await readExistingSnapshots(
        rpc,
        s5Hashes,
        COMPACT_EXISTING_SNAPSHOT_FIELDS,
      );
      const s5BaselineSession = stripVolatileSession(await rpc.call('session-get'));
      assert.equal(
        s5BaselineExisting.length,
        SCENARIO5_EXISTING,
        `场景 5 应预置 ${SCENARIO5_EXISTING} 个已有任务`,
      );
      console.log(
        `场景 5 已批量预置 ${SCENARIO5_EXISTING} 个已有任务（1 个运行中、${SCENARIO5_EXISTING - 1} 个已暂停，耗时 ${formatDuration(s5SeedMs)}）`,
      );

      const s5Outcome = await runScenario1Pass({
        label: `场景 5（${SCENARIO5_EXISTING} 任务）`,
        gatewayPort: gateway.port,
        version,
        rpc,
        existingHashes: s5Hashes,
        baselineExisting: s5BaselineExisting,
        baselineSession: s5BaselineSession,
        snapshotFields: COMPACT_EXISTING_SNAPSHOT_FIELDS,
        reportPath,
        aboutPngPath,
        forbidden: s5Forbidden,
      });
      scenario5DurationMs = s5Outcome.res.durationMs;

      const s5CleanMs = await cleanupExistingTasks(
        rpc,
        s5Hashes,
        trackedHashes,
        '场景 5 预置任务清理',
      );
      console.log(
        `场景 5 已批量清理 ${SCENARIO5_EXISTING} 个已有任务（耗时 ${formatDuration(s5CleanMs)}）`,
      );
    }
  } finally {
    // Always remove any leftover twui-accept-* tasks AND any seeded user-existing-* tasks.
    try {
      const leftoverTemps = await listTempAcceptTasks(rpc);
      if (leftoverTemps.length > 0) {
        console.warn(
          `\n警告：selftest 退出前检测到 ${leftoverTemps.length} 个残留 twui-accept-* 任务，正在兜底清理...`,
        );
        await removeHashesInBatches(
          rpc,
          leftoverTemps.map((t) => t.hashString),
        );
        const remainingTemps = await listTempAcceptTasks(rpc);
        if (remainingTemps.length > 0) {
          console.error(
            `错误：selftest 兜底清理 twui-accept-* 后仍有残留：${JSON.stringify(remainingTemps)}`,
          );
        } else {
          console.log('已由 selftest 兜底清理残留的 twui-accept-* 任务');
        }
      }
    } catch (error) {
      console.error(
        `清理残留 twui-accept-* 任务异常：${error instanceof Error ? error.message : String(error)}`,
      );
    }

    try {
      const remainingSeeded = [...trackedHashes];
      if (remainingSeeded.length > 0) {
        const cleanMs = await cleanupExistingTasks(
          rpc,
          remainingSeeded,
          trackedHashes,
          'selftest 退出清理',
        );
        console.log(
          `\n已清理 selftest 预置的 ${remainingSeeded.length} 个已有任务（耗时 ${formatDuration(cleanMs)}）`,
        );
      }
    } catch (error) {
      console.error(
        `清理 selftest 预置任务异常：${error instanceof Error ? error.message : String(error)}`,
      );
    }
    await gateway.close();
  }

  // Restore Scenario 1 PASS result (marked simulated:true) and regenerate REPORT.md
  assert.ok(scenario1Report && scenario1AboutPng, '缺少场景 1 产物用于恢复');
  mkdirSync(outDir, { recursive: true });
  const restoredReport = {
    ...scenario1Report,
    simulated: true,
  };
  writeFileSync(reportPath, `${JSON.stringify(restoredReport, null, 2)}\n`, 'utf8');
  writeFileSync(aboutPngPath, scenario1AboutPng);

  const regRes = spawnSync(
    process.execPath,
    [path.join(REPO_ROOT, 'scripts', 'regress-report.mjs'), '--version', version],
    {
      cwd: REPO_ROOT,
      encoding: 'utf8',
    },
  );
  if (regRes.stdout) process.stdout.write(regRes.stdout);
  if (regRes.stderr) process.stderr.write(regRes.stderr);
  assert.equal(regRes.status, 0, 'regress-report.mjs 执行失败');

  const reportMdPath = path.join(REPO_ROOT, 'docs', 'validation-evidence', version, 'REPORT.md');
  const reportMd = readFileSync(reportMdPath, 'utf8');
  assert.ok(
    reportMd.includes('本节来自本机 lab 模拟（`accept-nas-selftest`），非 NAS 实机'),
    'REPORT.md 第 7 节必须明确标注来自本机 lab 模拟，非 NAS 实机',
  );
  assert.ok(
    reportMd.includes('screenshots/nas-about.png'),
    'REPORT.md 第 7 节必须引用 screenshots/nas-about.png',
  );
  assert.equal(
    existsSync(
      path.join(REPO_ROOT, 'docs', 'validation-evidence', version, 'screenshots', 'nas-about.png'),
    ),
    true,
    'docs/validation-evidence/<v>/screenshots/nas-about.png 必须存在',
  );
  assertPrivacy('REPORT.md', reportMd, buildForbidden(gateway.port, existingFixtures, false));

  if (options.scenario === '1') {
    console.log(
      `\n场景 1 单独自测通过（预置 ${options.existing} 个已有任务，运行 ${options.repeat} 次耗时：${scenario1DurationsMs.map(formatDuration).join(', ')}），已恢复 simulated: true 并更新 REPORT.md 第 7 节。`,
    );
  } else {
    console.log(
      `\n全部 5 个自测场景通过（场景 1 连续 ${options.repeat} 次耗时：${scenario1DurationsMs.map(formatDuration).join(', ')}；场景 5 [${SCENARIO5_EXISTING} 任务] 耗时：${formatDuration(scenario5DurationMs)}），已恢复场景 1（simulated: true）并更新 REPORT.md 第 7 节。`,
    );
  }
}

main().catch((error) => {
  console.error(
    `自测失败：${error instanceof Error ? error.stack || error.message : String(error)}`,
  );
  process.exit(1);
});
