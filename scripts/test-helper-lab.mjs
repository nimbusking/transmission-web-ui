import { execFileSync } from 'node:child_process';
import { mkdir, writeFile } from 'node:fs/promises';
import path from 'node:path';
import { performance } from 'node:perf_hooks';

const PROJECT = 'twui-lab';
const COMPOSE_FILE = 'lab/compose.yaml';
const USER = 'lab';
const PASS = 'lab-only-password';
const AUTH = `Basic ${Buffer.from(`${USER}:${PASS}`).toString('base64')}`;
const ROOT_A = '/srv/twui-a';
const ROOT_B = '/srv/twui-b';
const REPORT_PATH = path.join(process.cwd(), '.lab', 'helper-lab', 'REPORT.md');
const JSON_REPORT_PATH = path.join(process.cwd(), '.lab', 'helper-lab', 'results.json');

function parseArgs(argv) {
  const opts = {
    up: false,
    down: false,
    nativeMib: 120,
    baseUrl: 'http://127.0.0.1:19085',
  };
  for (let i = 0; i < argv.length; i++) {
    const arg = argv[i];
    if (arg === '--up') {
      opts.up = true;
    } else if (arg === '--down') {
      opts.down = true;
    } else if (arg === '--native-mib') {
      const val = Number(argv[++i]);
      if (!Number.isInteger(val) || val < 1) {
        throw new Error(`Invalid --native-mib value: ${argv[i]}`);
      }
      opts.nativeMib = val;
    } else if (arg.startsWith('--native-mib=')) {
      const raw = arg.slice('--native-mib='.length);
      const val = Number(raw);
      if (!Number.isInteger(val) || val < 1) {
        throw new Error(`Invalid --native-mib value: ${raw}`);
      }
      opts.nativeMib = val;
    } else if (arg === '--base-url') {
      opts.baseUrl = argv[++i].replace(/\/+$/, '');
    } else if (arg.startsWith('--base-url=')) {
      opts.baseUrl = arg.slice('--base-url='.length).replace(/\/+$/, '');
    } else {
      throw new Error(`Unknown argument: ${arg}`);
    }
  }
  return opts;
}

function sleep(ms) {
  return new Promise((resolve) => setTimeout(resolve, ms));
}

function compose(args, { inherit = false, timeout = 300000 } = {}) {
  return execFileSync('docker', ['compose', '-p', PROJECT, '-f', COMPOSE_FILE, ...args], {
    encoding: 'utf8',
    stdio: inherit ? 'inherit' : ['ignore', 'pipe', 'pipe'],
    timeout,
  });
}

function execInService(service, cmd, { timeout = 120000 } = {}) {
  return compose(['exec', '-T', service, ...cmd], { timeout });
}

function pathExistsInHelper(targetPath) {
  try {
    execInService('helper', ['test', '-e', targetPath]);
    return true;
  } catch {
    return false;
  }
}

function listPartialEntriesInTarget(dir) {
  const out = execInService('helper', ['ls', '-A', dir]).trim();
  if (!out) return [];
  return out
    .split('\n')
    .map((s) => s.trim())
    .filter((name) => name.endsWith('.twui-partial'));
}

let cachedSessionId = '';

async function rpcCall(rpcUrl, method, argumentsObj = {}) {
  for (let attempt = 0; attempt < 3; attempt++) {
    const headers = {
      Authorization: AUTH,
      'Content-Type': 'application/json',
    };
    if (cachedSessionId) {
      headers['X-Transmission-Session-Id'] = cachedSessionId;
    }
    const res = await fetch(rpcUrl, {
      method: 'POST',
      headers,
      body: JSON.stringify({ method, arguments: argumentsObj }),
    });
    if (res.status === 409) {
      cachedSessionId = res.headers.get('x-transmission-session-id') || '';
      if (!cachedSessionId) {
        throw new Error('Transmission 409 response missing X-Transmission-Session-Id');
      }
      continue;
    }
    if (!res.ok) {
      const text = await res.text();
      throw new Error(`RPC ${method} failed with HTTP ${res.status}: ${text.slice(0, 200)}`);
    }
    const json = await res.json();
    if (json.result !== 'success') {
      throw new Error(`RPC ${method} returned result=${json.result}`);
    }
    return json.arguments || {};
  }
  throw new Error(`RPC ${method} exhausted 409 retries`);
}

async function helperRequest(
  helperBaseUrl,
  method,
  apiPath,
  body = undefined,
  { auth = true, contentType = 'application/json' } = {},
) {
  const headers = {};
  if (auth) {
    headers.Authorization = AUTH;
  }
  let payload;
  if (body !== undefined) {
    headers['Content-Type'] = contentType;
    payload = typeof body === 'string' ? body : JSON.stringify(body);
  } else if (method === 'POST' || method === 'PUT') {
    headers['Content-Type'] = contentType;
    payload = '';
  }
  const res = await fetch(`${helperBaseUrl}${apiPath}`, {
    method,
    headers,
    body: payload,
  });
  const raw = await res.text();
  let data = null;
  try {
    data = raw ? JSON.parse(raw) : null;
  } catch {
    data = raw;
  }
  return { status: res.status, headers: res.headers, data, raw };
}

async function waitFor(fn, timeoutMs, intervalMs, label) {
  const deadline = performance.now() + timeoutMs;
  while (performance.now() < deadline) {
    const val = await fn();
    if (val) return val;
    await sleep(intervalMs);
  }
  throw new Error(`Timed out waiting for: ${label}`);
}

function summarizeLatencies(samples, errors) {
  if (samples.length === 0) {
    return {
      samples: 0,
      errors,
      minMs: 0,
      medianMs: 0,
      p95Ms: 0,
      maxMs: 0,
      avgMs: 0,
    };
  }
  const sorted = [...samples].sort((a, b) => a - b);
  const sum = sorted.reduce((acc, v) => acc + v, 0);
  const p95Idx = Math.min(sorted.length - 1, Math.floor(sorted.length * 0.95));
  const medIdx = Math.floor(sorted.length / 2);
  return {
    samples: sorted.length,
    errors,
    minMs: Number(sorted[0].toFixed(1)),
    medianMs: Number(sorted[medIdx].toFixed(1)),
    p95Ms: Number(sorted[p95Idx].toFixed(1)),
    maxMs: Number(sorted[sorted.length - 1].toFixed(1)),
    avgMs: Number((sum / sorted.length).toFixed(1)),
  };
}

function startLatencyProber(rpcUrl, intervalMs, initialDelayMs = 0) {
  let stopped = false;
  const samples = [];
  let errors = 0;
  const errorMessages = [];

  const loop = (async () => {
    if (initialDelayMs > 0) {
      await sleep(initialDelayMs);
    }
    while (!stopped) {
      const t0 = performance.now();
      try {
        await rpcCall(rpcUrl, 'session-get', { fields: ['version'] });
      } catch (err) {
        errors++;
        errorMessages.push(err instanceof Error ? err.message : String(err));
      }
      samples.push(performance.now() - t0);
      if (stopped) break;
      await sleep(intervalMs);
    }
  })();

  return {
    async stop() {
      stopped = true;
      await loop;
      return {
        ...summarizeLatencies(samples, errors),
        errorMessages,
      };
    },
  };
}

function createFixtureTorrent(spec) {
  // Runs inside tr415-helper: creates random files in /srv/twui-a, chowns to 1500:1500,
  // generates a .torrent via transmission-create, and returns base64 metainfo.
  const py = `
import base64, json, os, shutil, subprocess, sys

spec = json.loads(sys.argv[1])
root_a = spec["root"]
top_path = os.path.join(root_a, spec["top"])
if os.path.isdir(top_path):
    shutil.rmtree(top_path)
elif os.path.exists(top_path):
    os.remove(top_path)

chunk_size = 4 << 20
for f in spec["files"]:
    full = os.path.join(root_a, f["rel"])
    os.makedirs(os.path.dirname(full), exist_ok=True)
    left = int(f["mib"]) * (1 << 20)
    with open(full, "wb") as out:
        while left > 0:
            n = min(left, chunk_size)
            out.write(os.urandom(n))
            left -= n

def chown_recursive(path, uid, gid):
    os.chown(path, uid, gid)
    if os.path.isdir(path):
        os.chmod(path, 0o755)
        for cur, dirs, files in os.walk(path):
            for d in dirs:
                dp = os.path.join(cur, d)
                os.chown(dp, uid, gid)
                os.chmod(dp, 0o755)
            for fn in files:
                fp = os.path.join(cur, fn)
                os.chown(fp, uid, gid)
                os.chmod(fp, 0o644)
    else:
        os.chmod(path, 0o644)

chown_recursive(top_path, 1500, 1500)

tpath = f"/tmp/{spec['top']}.torrent"
if os.path.exists(tpath):
    os.remove(tpath)
subprocess.run(["transmission-create", "-o", tpath, top_path], check=True, stdout=subprocess.DEVNULL, stderr=subprocess.PIPE)
with open(tpath, "rb") as tf:
    b64 = base64.b64encode(tf.read()).decode("ascii")
os.remove(tpath)
sys.stdout.write(b64)
`;
  return execInService('tr415-helper', ['python3', '-c', py, JSON.stringify(spec)], {
    timeout: 180000,
  }).trim();
}

async function addAndVerifyTorrent(rpcUrl, metainfoB64, label) {
  const added = await rpcCall(rpcUrl, 'torrent-add', {
    metainfo: metainfoB64,
    'download-dir': ROOT_A,
    paused: true,
  });
  const torrent = added['torrent-added'] || added['torrent-duplicate'];
  if (!torrent?.hashString) {
    throw new Error(`torrent-add failed for ${label}: ${JSON.stringify(added)}`);
  }
  const hash = torrent.hashString;
  await rpcCall(rpcUrl, 'torrent-verify', { ids: [hash] });
  await waitFor(
    async () => {
      const res = await rpcCall(rpcUrl, 'torrent-get', {
        ids: [hash],
        fields: ['status', 'percentDone', 'leftUntilDone', 'error', 'errorString'],
      });
      const t = res.torrents?.[0];
      return t && t.status !== 1 && t.status !== 2 && t.percentDone >= 1 && t.leftUntilDone === 0;
    },
    120000,
    250,
    `verify ${label}`,
  );
  await rpcCall(rpcUrl, 'torrent-start', { ids: [hash] });
  return hash;
}

async function getTorrent(rpcUrl, hash) {
  const res = await rpcCall(rpcUrl, 'torrent-get', {
    ids: [hash],
    fields: [
      'hashString',
      'name',
      'downloadDir',
      'status',
      'error',
      'errorString',
      'percentDone',
      'leftUntilDone',
    ],
  });
  const t = res.torrents?.[0];
  if (!t) throw new Error(`Torrent not found: ${hash}`);
  return t;
}

const TERMINAL_PHASES = new Set([
  'done',
  'done_with_warnings',
  'failed',
  'cancelled',
  'needs_review',
]);

async function waitJobTerminal(helperBaseUrl, jobId, timeoutMs = 300000) {
  return waitFor(
    async () => {
      const res = await helperRequest(helperBaseUrl, 'GET', `/relocations/${jobId}`);
      if (res.status === 200 && res.data && TERMINAL_PHASES.has(res.data.phase)) {
        return res.data;
      }
      return null;
    },
    timeoutMs,
    250,
    `job ${jobId} terminal`,
  );
}

function buildReport({
  startedAt,
  baseUrl,
  nativeMib,
  helperInfo,
  uidInfo,
  rootDiags,
  checks,
  helperLatency,
  helperTotalMs,
  nativeLatency,
  nativeTotalMs,
}) {
  const passCount = checks.filter((c) => c.status === 'PASS').length;
  const failCount = checks.filter((c) => c.status === 'FAIL').length;
  const infoCount = checks.filter((c) => c.status === 'INFO').length;

  const lines = [
    '# Helper Lab Verification Report',
    '',
    `- **执行时间**：${startedAt}`,
    `- **同源入口**：\`${baseUrl}\``,
    `- **Helper 版本**：${helperInfo ? `${helperInfo.service} ${helperInfo.version} (api v${helperInfo.api})` : 'unknown'}`,
    `- **进程 UID/GID**：daemon=${uidInfo.daemon}, helper=${uidInfo.helper}`,
    `- **根目录文件系统**：${
      rootDiags.length > 0
        ? rootDiags.map((r) => `\`${r.path}\` (${r.fs_type || 'unknown'}, ok=${r.ok})`).join('；')
        : 'unknown'
    }`,
    `- **原生对照组数据量**：${nativeMib} MiB（可通过 \`--native-mib\` 调整）`,
    `- **总计**：${passCount} PASS / ${failCount} FAIL / ${infoCount} INFO`,
    '',
    '## 检查项结果',
    '',
    '| # | 检查项 | 结果 | 详情 |',
    '| --- | --- | --- | --- |',
  ];

  checks.forEach((c, idx) => {
    const detail = (c.detail || '').replace(/\|/g, '\\|').replace(/\n/g, ' ');
    lines.push(`| ${idx + 1} | ${c.name} | **${c.status}** | ${detail} |`);
  });

  lines.push(
    '',
    '## RPC 延迟对照（经 nginx `/transmission/rpc` 采样 `session-get`）',
    '',
    '| 组别 | 数据量与设置 | 采样数 | 错误数 | Median (ms) | P95 (ms) | Max (ms) | 总耗时 (ms) | 判定 |',
    '| --- | --- | ---: | ---: | ---: | ---: | ---: | ---: | --- |',
  );

  if (helperLatency) {
    lines.push(
      `| 后台迁移（helper, V07） | 151 MiB（多文件 91 MiB + 单文件 60 MiB），\`limit_mbps=30\`，\`verify=true\`，采样间隔 200 ms | ${helperLatency.samples} | ${helperLatency.errors} | ${helperLatency.medianMs} | ${helperLatency.p95Ms} | ${helperLatency.maxMs} | ${Math.round(helperTotalMs)} | ${helperLatency.maxMs < 2000 && helperLatency.errors === 0 ? 'PASS (< 2000 ms)' : 'FAIL'} |`,
    );
  }
  if (nativeLatency) {
    lines.push(
      `| 原生移动（\`move:true\`） | ${nativeMib} MiB 单文件至 tmpfs（\`/srv/twui-b\`），并发采样间隔 50 ms | ${nativeLatency.samples} | ${nativeLatency.errors} | ${nativeLatency.medianMs} | ${nativeLatency.p95Ms} | ${nativeLatency.maxMs} | ${Math.round(nativeTotalMs)} | 仅记录数据（不判 FAIL） |`,
    );
  }

  lines.push(
    '',
    '> 说明：lab 中目标卷 `/srv/twui-b` 为 `tmpfs`（内存文件系统），原生 `move:true` 写入速度较快，阻塞窗口可能比实际 USB/机械硬盘短；上表如实记录实测数据。如需放大原生对照数据量，可运行 `node scripts/test-helper-lab.mjs --native-mib 400`。',
    '',
  );

  return lines.join('\n');
}

async function main() {
  const opts = parseArgs(process.argv.slice(2));
  const rpcUrl = `${opts.baseUrl}/transmission/rpc`;
  const helperBaseUrl = `${opts.baseUrl}/transmission/helper/v1`;
  const webUrl = `${opts.baseUrl}/transmission/web/`;
  const startedAt = new Date().toISOString();

  const checks = [];
  function record(name, status, detail = '') {
    checks.push({ name, status, detail });
    const suffix = detail ? ` -- ${detail}` : '';
    console.log(`[${status}] ${name}${suffix}`);
  }
  function check(name, ok, detail = '') {
    record(name, ok ? 'PASS' : 'FAIL', detail);
    return ok;
  }

  let helperInfo = null;
  let rootDiags = [];
  const uidInfo = { daemon: 'unknown', helper: 'unknown' };
  let helperLatency = null;
  let helperTotalMs = 0;
  let nativeLatency = null;
  let nativeTotalMs = 0;

  try {
    if (opts.up) {
      console.log('启动 helper lab 环境...');
      compose(
        [
          '--profile',
          'helper',
          'up',
          '-d',
          '--build',
          '--wait',
          'helper-init',
          'tr415-helper',
          'helper',
          'helper-nginx',
        ],
        { inherit: true },
      );
    }

    // Confirm nginx entry is reachable before proceeding.
    try {
      const probe = await fetch(webUrl);
      if (probe.status !== 200) {
        throw new Error(`HTTP ${probe.status}`);
      }
    } catch (err) {
      throw new Error(
        `无法访问 ${webUrl}（${err instanceof Error ? err.message : String(err)}）。请先运行 npm run lab:helper:up，或加上 --up 参数。`,
      );
    }

    // Record daemon vs helper uid/gid.
    uidInfo.daemon =
      execInService('tr415-helper', ['id', '-u']).trim() +
      ':' +
      execInService('tr415-helper', ['id', '-g']).trim();
    uidInfo.helper =
      execInService('helper', ['id', '-u']).trim() +
      ':' +
      execInService('helper', ['id', '-g']).trim();

    // Reset state for idempotent runs on an already-running lab stack.
    const existing = await rpcCall(rpcUrl, 'torrent-get', { fields: ['id'] });
    if (existing.torrents?.length > 0) {
      await rpcCall(rpcUrl, 'torrent-remove', {
        ids: existing.torrents.map((t) => t.id),
        'delete-local-data': true,
      });
    }
    execInService('tr415-helper', [
      'sh',
      '-c',
      'rm -rf /srv/twui-a/* /srv/twui-a/.[!.]* /srv/twui-b/* /srv/twui-b/.[!.]*',
    ]);
    await helperRequest(helperBaseUrl, 'PUT', '/settings', {
      enabled: true,
      limit_mbps: 0,
      delete_source_default: true,
    });

    // --- 1. 模板路由 ---
    const webRes = await fetch(webUrl);
    check(
      '1. 模板路由：网页 /transmission/web/ 返回 200',
      webRes.status === 200,
      `status=${webRes.status}`,
    );

    const rpcUnauth = await fetch(rpcUrl, { method: 'POST' });
    const rpcWwwAuth = rpcUnauth.headers.get('www-authenticate');
    check(
      '1. 模板路由：未认证 RPC 返回 401 且无 WWW-Authenticate',
      rpcUnauth.status === 401 && rpcWwwAuth === null,
      `status=${rpcUnauth.status}, www-authenticate=${String(rpcWwwAuth)}`,
    );

    const healthRes = await helperRequest(helperBaseUrl, 'GET', '/health', undefined, {
      auth: false,
    });
    const healthKeys =
      healthRes.data && typeof healthRes.data === 'object'
        ? Object.keys(healthRes.data).sort()
        : [];
    const healthKeysExact =
      healthKeys.length === 3 &&
      healthKeys[0] === 'api' &&
      healthKeys[1] === 'service' &&
      healthKeys[2] === 'version';
    if (healthRes.status === 200 && healthKeysExact) {
      helperInfo = healthRes.data;
    }
    check(
      '1. 模板路由：helper /health 返回 200 且仅有 service/version/api',
      healthRes.status === 200 &&
        healthKeysExact &&
        healthRes.data.service === 'twui-helper' &&
        healthRes.data.api === 1,
      `status=${healthRes.status}, body=${JSON.stringify(healthRes.data)}`,
    );

    const statusUnauth = await helperRequest(helperBaseUrl, 'GET', '/status', undefined, {
      auth: false,
    });
    const statusWwwAuth = statusUnauth.headers.get('www-authenticate');
    check(
      '1. 模板路由：未认证 helper /status 返回 401 且无 WWW-Authenticate',
      statusUnauth.status === 401 && statusWwwAuth === null,
      `status=${statusUnauth.status}, www-authenticate=${String(statusWwwAuth)}`,
    );

    const statusAuth = await helperRequest(helperBaseUrl, 'GET', '/status');
    const rootsAllOk =
      statusAuth.status === 200 &&
      Array.isArray(statusAuth.data?.roots) &&
      statusAuth.data.roots.length === 2 &&
      statusAuth.data.roots.every((r) => r.status === 'ok');
    check(
      '1. 环境就绪：非 root helper (uid 1500) 读写双卷就绪',
      rootsAllOk && uidInfo.helper === '1500:1500' && uidInfo.helper !== uidInfo.daemon,
      `daemon=${uidInfo.daemon}, helper=${uidInfo.helper}, roots=${JSON.stringify(statusAuth.data?.roots)}`,
    );

    const diagRes = await helperRequest(helperBaseUrl, 'POST', '/diagnostics/roots');
    if (diagRes.status === 200 && Array.isArray(diagRes.data?.roots)) {
      rootDiags = diagRes.data.roots;
    }

    // --- 生成测试数据与种子 ---
    console.log('生成测试数据并校验种子...');
    const fixtures = [
      {
        key: 'multi',
        top: 'HelperMulti',
        files: [
          { rel: 'HelperMulti/part1.bin', mib: 30 },
          { rel: 'HelperMulti/part2.bin', mib: 30 },
          { rel: 'HelperMulti/part3.bin', mib: 30 },
          { rel: 'HelperMulti/sub/meta.bin', mib: 1 },
        ],
      },
      {
        key: 'single',
        top: 'HelperSingle.bin',
        files: [{ rel: 'HelperSingle.bin', mib: 60 }],
      },
      {
        key: 'native',
        top: 'NativeControl.bin',
        files: [{ rel: 'NativeControl.bin', mib: opts.nativeMib }],
      },
      {
        key: 'cancel',
        top: 'CancelTarget.bin',
        files: [{ rel: 'CancelTarget.bin', mib: 60 }],
      },
      {
        key: 'offline',
        top: 'OfflineRecover.bin',
        files: [{ rel: 'OfflineRecover.bin', mib: 60 }],
      },
    ];

    const hashes = {};
    for (const fx of fixtures) {
      const b64 = createFixtureTorrent({ root: ROOT_A, top: fx.top, files: fx.files });
      hashes[fx.key] = await addAndVerifyTorrent(rpcUrl, b64, fx.top);
    }

    // --- 2. 后台迁移 (V07) ---
    const setLimitRes = await helperRequest(helperBaseUrl, 'PUT', '/settings', { limit_mbps: 30 });
    if (setLimitRes.status !== 200 || setLimitRes.data?.limit_mbps !== 30) {
      throw new Error(`Failed to set limit_mbps=30: ${setLimitRes.status} ${setLimitRes.raw}`);
    }

    const helperProber = startLatencyProber(rpcUrl, 200);
    const helperT0 = performance.now();
    const submitV07 = await helperRequest(helperBaseUrl, 'POST', '/relocations', {
      hashes: [hashes.multi, hashes.single],
      target: ROOT_B,
      verify: true,
      delete_source: true,
      request_id: `lab-v07-${Date.now()}`,
    });
    if (submitV07.status !== 202 || submitV07.data?.jobs?.length !== 2) {
      await helperProber.stop();
      throw new Error(`Submit V07 failed: ${submitV07.status} ${submitV07.raw}`);
    }
    const v07Jobs = [];
    for (const j of submitV07.data.jobs) {
      v07Jobs.push(await waitJobTerminal(helperBaseUrl, j.id));
    }
    helperTotalMs = performance.now() - helperT0;
    helperLatency = await helperProber.stop();

    const tMulti = await getTorrent(rpcUrl, hashes.multi);
    const tSingle = await getTorrent(rpcUrl, hashes.single);
    const jobsDone = v07Jobs.every((j) => j.phase === 'done');
    const torrentsMoved =
      tMulti.downloadDir.replace(/\/+$/, '') === ROOT_B &&
      tMulti.percentDone >= 1 &&
      tMulti.leftUntilDone === 0 &&
      tMulti.error !== 3 &&
      tSingle.downloadDir.replace(/\/+$/, '') === ROOT_B &&
      tSingle.percentDone >= 1 &&
      tSingle.leftUntilDone === 0 &&
      tSingle.error !== 3;
    const sourcesDeleted =
      !pathExistsInHelper(`${ROOT_A}/HelperMulti`) &&
      !pathExistsInHelper(`${ROOT_A}/HelperSingle.bin`);
    const targetsPresent =
      pathExistsInHelper(`${ROOT_B}/HelperMulti/sub/meta.bin`) &&
      pathExistsInHelper(`${ROOT_B}/HelperSingle.bin`) &&
      listPartialEntriesInTarget(ROOT_B).length === 0;

    check(
      '2. 后台迁移（V07）：双种子完成、校验通过且源文件已清理',
      jobsDone && torrentsMoved && sourcesDeleted && targetsPresent,
      `phases=${v07Jobs.map((j) => `${j.name}:${j.phase}`).join(',')}, sourcesDeleted=${sourcesDeleted}, targetsPresent=${targetsPresent}`,
    );
    check(
      '2. 后台迁移（V07）：迁移期间 RPC 最大延迟 < 2 s',
      helperLatency.errors === 0 && helperLatency.samples > 0 && helperLatency.maxMs < 2000,
      `samples=${helperLatency.samples}, errors=${helperLatency.errors}, median=${helperLatency.medianMs}ms, p95=${helperLatency.p95Ms}ms, max=${helperLatency.maxMs}ms, total=${Math.round(helperTotalMs)}ms`,
    );

    await helperRequest(helperBaseUrl, 'PUT', '/settings', { limit_mbps: 0 });

    // --- 3. 原生对照 ---
    const nativeProber = startLatencyProber(rpcUrl, 50, 15);
    const nativeT0 = performance.now();
    await rpcCall(rpcUrl, 'torrent-set-location', {
      ids: [hashes.native],
      location: ROOT_B,
      move: true,
    });
    nativeTotalMs = performance.now() - nativeT0;
    nativeLatency = await nativeProber.stop();

    const tNative = await getTorrent(rpcUrl, hashes.native);
    const nativeMoved =
      tNative.downloadDir.replace(/\/+$/, '') === ROOT_B && tNative.percentDone >= 1;
    record(
      '3. 原生对照：直接 move:true 延迟记录（仅记录数据，不判 FAIL）',
      nativeMoved ? 'INFO' : 'FAIL',
      `size=${opts.nativeMib}MiB, moved=${nativeMoved}, samples=${nativeLatency.samples}, errors=${nativeLatency.errors}, median=${nativeLatency.medianMs}ms, p95=${nativeLatency.p95Ms}ms, max=${nativeLatency.maxMs}ms, total=${Math.round(nativeTotalMs)}ms`,
    );

    // If user passed a large --native-mib, free space on 1g tmpfs before checks 5 & 6.
    if (opts.nativeMib > 300) {
      await rpcCall(rpcUrl, 'torrent-remove', {
        ids: [hashes.native],
        'delete-local-data': true,
      });
    }

    // --- 4. 同盘路由 ---
    const sameFsTarget = `${ROOT_A}/sub`;
    const pfSameFs = await helperRequest(helperBaseUrl, 'POST', '/relocations/preflight', {
      hashes: [hashes.cancel],
      target: sameFsTarget,
    });
    const pfItem = pfSameFs.data?.items?.[0];
    const sameFsReadOnly = !pathExistsInHelper(sameFsTarget);
    check(
      '4. 同盘路由：目标 /srv/twui-a/sub 预检返回 native_same_fs',
      pfSameFs.status === 200 && pfItem?.route === 'native_same_fs' && sameFsReadOnly,
      `status=${pfSameFs.status}, route=${pfItem?.route}, reason=${pfItem?.reason || 'none'}, readOnly=${sameFsReadOnly}`,
    );

    // --- 5. 取消 ---
    await helperRequest(helperBaseUrl, 'PUT', '/settings', { limit_mbps: 10 });
    const submitCancel = await helperRequest(helperBaseUrl, 'POST', '/relocations', {
      hashes: [hashes.cancel],
      target: ROOT_B,
      verify: false,
      delete_source: true,
      request_id: `lab-cancel-${Date.now()}`,
    });
    if (submitCancel.status !== 202 || !submitCancel.data?.jobs?.[0]?.id) {
      throw new Error(`Submit cancel test failed: ${submitCancel.status} ${submitCancel.raw}`);
    }
    const cancelJobId = submitCancel.data.jobs[0].id;
    await waitFor(
      async () => {
        const res = await helperRequest(helperBaseUrl, 'GET', `/relocations/${cancelJobId}`);
        return (
          res.status === 200 && res.data?.phase === 'copying' && res.data?.copied_bytes >= 4 << 20
        );
      },
      60000,
      150,
      'cancel job enters copying',
    );
    const cancelRes = await helperRequest(
      helperBaseUrl,
      'POST',
      `/relocations/${cancelJobId}/cancel`,
    );
    const cancelFinal =
      cancelRes.data?.phase === 'cancelled'
        ? cancelRes.data
        : await waitJobTerminal(helperBaseUrl, cancelJobId, 30000);
    const cancelPartials = listPartialEntriesInTarget(ROOT_B);
    const tCancel = await getTorrent(rpcUrl, hashes.cancel);
    const cancelUntouched =
      tCancel.downloadDir.replace(/\/+$/, '') === ROOT_A &&
      tCancel.percentDone >= 1 &&
      tCancel.status !== 0 &&
      pathExistsInHelper(`${ROOT_A}/CancelTarget.bin`) &&
      !pathExistsInHelper(`${ROOT_B}/CancelTarget.bin`);
    check(
      '5. 取消：作业变为 cancelled、无残留 .twui-partial 且种子保持原状',
      cancelRes.status === 200 &&
        cancelFinal?.phase === 'cancelled' &&
        cancelPartials.length === 0 &&
        cancelUntouched,
      `cancelStatus=${cancelRes.status}, phase=${cancelFinal?.phase}, partials=${JSON.stringify(cancelPartials)}, dir=${tCancel.downloadDir}, status=${tCancel.status}`,
    );

    // --- 6. 服务离线与恢复 ---
    await helperRequest(helperBaseUrl, 'PUT', '/settings', { limit_mbps: 10 });
    const submitOffline = await helperRequest(helperBaseUrl, 'POST', '/relocations', {
      hashes: [hashes.offline],
      target: ROOT_B,
      verify: true,
      delete_source: true,
      request_id: `lab-offline-${Date.now()}`,
    });
    if (submitOffline.status !== 202 || !submitOffline.data?.jobs?.[0]?.id) {
      throw new Error(`Submit offline test failed: ${submitOffline.status} ${submitOffline.raw}`);
    }
    const offlineJobId = submitOffline.data.jobs[0].id;
    await waitFor(
      async () => {
        const res = await helperRequest(helperBaseUrl, 'GET', `/relocations/${offlineJobId}`);
        return (
          res.status === 200 && res.data?.phase === 'copying' && res.data?.copied_bytes >= 4 << 20
        );
      },
      60000,
      150,
      'offline job enters copying',
    );

    compose(['stop', 'helper']);
    let offlineChecksOk = false;
    let offlineDetail = '';
    try {
      const healthDown = await helperRequest(helperBaseUrl, 'GET', '/health', undefined, {
        auth: false,
      });
      const webDuringDown = await fetch(webUrl);
      const rpcDuringDown = await rpcCall(rpcUrl, 'session-get', { fields: ['version'] });
      offlineChecksOk =
        healthDown.status === 502 &&
        webDuringDown.status === 200 &&
        typeof rpcDuringDown.version === 'string';
      offlineDetail = `helperHealth=${healthDown.status}, web=${webDuringDown.status}, rpcVersion=${rpcDuringDown.version}`;
    } finally {
      compose(['start', 'helper']);
    }
    check(
      '6. 服务离线：停服期间 helper health 返回 502，网页 200 且 RPC 正常',
      offlineChecksOk,
      offlineDetail,
    );

    await waitFor(
      async () => {
        try {
          const r = await helperRequest(helperBaseUrl, 'GET', '/health', undefined, {
            auth: false,
          });
          return r.status === 200;
        } catch {
          return false;
        }
      },
      30000,
      250,
      'helper restarts and becomes healthy',
    );
    await helperRequest(helperBaseUrl, 'PUT', '/settings', { limit_mbps: 0 });
    const offlineFinal = await waitJobTerminal(helperBaseUrl, offlineJobId, 180000);
    const hasRestartEvent =
      Array.isArray(offlineFinal?.events) &&
      offlineFinal.events.some((e) =>
        String(e.msg || '')
          .toLowerCase()
          .includes('restart'),
      );
    const tOffline = await getTorrent(rpcUrl, hashes.offline);
    const offlineComplete =
      offlineFinal?.phase === 'done' &&
      hasRestartEvent &&
      tOffline.downloadDir.replace(/\/+$/, '') === ROOT_B &&
      tOffline.percentDone >= 1 &&
      tOffline.error !== 3 &&
      pathExistsInHelper(`${ROOT_B}/OfflineRecover.bin`) &&
      !pathExistsInHelper(`${ROOT_A}/OfflineRecover.bin`) &&
      listPartialEntriesInTarget(ROOT_B).length === 0;
    check(
      '6. 服务离线：重启 helper 后作业经对账完成',
      offlineComplete,
      `phase=${offlineFinal?.phase}, restartEvent=${hasRestartEvent}, dir=${tOffline.downloadDir}, percentDone=${tOffline.percentDone}`,
    );
  } finally {
    const finishedAt = new Date().toISOString();
    const report = buildReport({
      startedAt,
      baseUrl: opts.baseUrl,
      nativeMib: opts.nativeMib,
      helperInfo,
      uidInfo,
      rootDiags,
      checks,
      helperLatency,
      helperTotalMs,
      nativeLatency,
      nativeTotalMs,
    });
    const passCount = checks.filter((c) => c.status === 'PASS').length;
    const failCount = checks.filter((c) => c.status === 'FAIL').length;
    const infoCount = checks.filter((c) => c.status === 'INFO').length;
    const jsonReport = {
      startedAt,
      finishedAt,
      baseUrl: opts.baseUrl,
      nativeMib: opts.nativeMib,
      helper: helperInfo,
      uid: uidInfo,
      roots: rootDiags,
      summary: {
        total: checks.length,
        pass: passCount,
        fail: failCount,
        info: infoCount,
      },
      checks,
      latency: {
        helper: helperLatency
          ? { ...helperLatency, totalMs: Math.round(helperTotalMs), sizeMib: 151 }
          : null,
        native: nativeLatency
          ? { ...nativeLatency, totalMs: Math.round(nativeTotalMs), sizeMib: opts.nativeMib }
          : null,
      },
    };
    await mkdir(path.dirname(REPORT_PATH), { recursive: true });
    await writeFile(REPORT_PATH, report, 'utf8');
    await writeFile(JSON_REPORT_PATH, `${JSON.stringify(jsonReport, null, 2)}\n`, 'utf8');
    console.log(`\n报告已写入：${REPORT_PATH}`);
    console.log(`结构化结果已写入：${JSON_REPORT_PATH}`);

    if (opts.down) {
      console.log('正在清理 helper lab 环境...');
      // Only remove helper-profile containers and volumes; `down -v` would wipe every lab volume.
      execFileSync('npm', ['run', '-s', 'lab:helper:down'], { stdio: 'inherit' });
    } else {
      console.log('提示：lab helper 环境保持运行，清理请执行 npm run lab:helper:down');
    }
  }

  const fails = checks.filter((c) => c.status === 'FAIL');
  const passes = checks.filter((c) => c.status === 'PASS');
  const infos = checks.filter((c) => c.status === 'INFO');
  console.log(`\n汇总：${passes.length} PASS, ${fails.length} FAIL, ${infos.length} INFO`);
  if (fails.length > 0) {
    process.exitCode = 1;
  }
}

main().catch((err) => {
  console.error('FATAL:', err);
  process.exitCode = 1;
});
