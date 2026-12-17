#!/usr/bin/env node
import { execFileSync, spawn } from 'node:child_process';
import { createHash } from 'node:crypto';
import {
  copyFileSync,
  createWriteStream,
  existsSync,
  mkdirSync,
  readFileSync,
  rmSync,
  writeFileSync,
} from 'node:fs';
import http from 'node:http';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { previousReleaseTag } from './lib/baseline.mjs';
import { selectBrowsers } from './lib/browser-selection.mjs';
import { loadMatrix, selectDaemons } from './lib/matrix.mjs';

const REPO_ROOT = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..');
const LAB_READY_TIMEOUT_MS = 5 * 60 * 1000;
const LAB_POLL_INTERVAL_MS = 1000;

const USAGE = `统一回归验证入口
用法：npm run regress -- [选项]

选项：
  --version <x.y.z>            目标版本（默认取 package.json version；若不一致直接报错）
  --release                    发行包模式（要求 git 工作区干净，包标为发行包）
  --browsers auto|chromium|all 浏览器范围（默认 auto）
  --with-3.00                  将 Transmission 3.00 加入回归矩阵
  --keep-lab                   结束后保留 lab 容器（默认执行 npm run lab:down）
  --help, -h                   显示帮助
`;

const INFRA_ERROR_PATTERNS = [
  { label: 'ETIMEDOUT', pattern: /\bETIMEDOUT\b/i },
  { label: 'TLS handshake timeout', pattern: /TLS handshake timeout/i },
  { label: 'toomanyrequests', pattern: /toomanyrequests/i },
  { label: 'failed to create network', pattern: /failed to create network/i },
  { label: 'context deadline exceeded', pattern: /context deadline exceeded/i },
  { label: 'Cannot connect to the Docker daemon', pattern: /Cannot connect to the Docker daemon/i },
  { label: 'error pulling image', pattern: /error pulling image/i },
  {
    label: 'dial tcp timeout/refused',
    pattern: /dial tcp [^:\n]+:\d+: (?:i\/o timeout|connect: connection refused)/i,
  },
  { label: 'lab daemon RPC wait timeout', pattern: /lab daemon RPC wait timeout/i },
];

const PROTOCOL_STEPS = [
  { name: 'test:rpc', script: 'test:rpc', artifact: 'rpc-results.json' },
  { name: 'test:controls', script: 'test:controls', artifact: 'controls-results.json' },
  { name: 'test:match', script: 'test:match', artifact: 'match-results.json' },
  { name: 'test:settings', script: 'test:settings', artifact: 'settings-compatibility.json' },
  { name: 'test:download', script: 'test:download', artifact: 'download-results.json' },
];

const S0_STEPS = [
  { name: 'format:check', command: 'npm', args: ['run', 'format:check'] },
  { name: 'lint', command: 'npm', args: ['run', 'lint'] },
  { name: 'typecheck', command: 'npm', args: ['run', 'typecheck'] },
  { name: 'test', command: 'npm', args: ['test'] },
  { name: 'build', command: 'npm', args: ['run', 'build'] },
  { name: 'check:size', command: 'npm', args: ['run', 'check:size'] },
  { name: 'spec:validate', command: 'npm', args: ['run', 'spec:validate'] },
  { name: 'test:installer', command: 'npm', args: ['run', 'test:installer'] },
  { name: 'helper:go', kind: 'helper-go' },
  { name: 'spk:test', command: 'bash', args: ['packaging/spk/test.sh'] },
];

const ALL_PLANNED_STEPS = [
  { stage: 'P', name: 'preflight' },
  ...S0_STEPS.map((s) => ({ stage: 'S0', name: s.name })),
  { stage: 'S4', name: 'package:nas' },
  { stage: 'S4', name: 'verify-package' },
  { stage: 'LAB', name: 'lab:rebuild' },
  { stage: 'HELPER', name: 'helper:lab' },
  ...PROTOCOL_STEPS.map((s) => ({ stage: 'S1', name: s.name })),
  { stage: 'S2', name: 'browser:functional' },
  { stage: 'S2', name: 'browser:mock-e2e' },
  { stage: 'S3', name: 'baseline:build' },
  { stage: 'S3', name: 'test:installer:cwd' },
  { stage: 'S3', name: 'test:synocommunity' },
  { stage: 'S3', name: 'test:installer:login' },
  { stage: 'S3', name: 'test:login-entry' },
  { stage: 'S3', name: 'test:nas-simulation' },
];

function parseArgs(argv) {
  const options = {
    version: null,
    release: false,
    browsers: 'auto',
    with300: false,
    keepLab: false,
    help: false,
  };

  for (let i = 0; i < argv.length; i++) {
    const arg = argv[i];
    if (arg === '--help' || arg === '-h') {
      options.help = true;
      continue;
    }
    if (arg === '--release') {
      options.release = true;
      continue;
    }
    if (arg === '--with-3.00') {
      options.with300 = true;
      continue;
    }
    if (arg === '--keep-lab') {
      options.keepLab = true;
      continue;
    }
    if (arg === '--version') {
      const value = argv[++i];
      if (!value || value.startsWith('--')) {
        throw new Error('--version 需要指定版本号');
      }
      options.version = value;
      continue;
    }
    if (arg.startsWith('--version=')) {
      const value = arg.slice('--version='.length);
      if (!value) throw new Error('--version 需要指定版本号');
      options.version = value;
      continue;
    }
    if (arg === '--browsers') {
      const value = argv[++i];
      if (!value || value.startsWith('--')) {
        throw new Error('--browsers 需要指定 auto、chromium 或 all');
      }
      options.browsers = value;
      continue;
    }
    if (arg.startsWith('--browsers=')) {
      const value = arg.slice('--browsers='.length);
      if (!value) throw new Error('--browsers 需要指定 auto、chromium 或 all');
      options.browsers = value;
      continue;
    }
    throw new Error(`未知参数：${arg}`);
  }

  if (!['auto', 'chromium', 'all'].includes(options.browsers)) {
    throw new Error(`无效的 --browsers 值：${options.browsers}（允许 auto、chromium、all）`);
  }

  return options;
}

function runGit(args) {
  return execFileSync('git', ['-c', 'core.quotepath=false', ...args], {
    cwd: REPO_ROOT,
    encoding: 'utf8',
    stdio: ['ignore', 'pipe', 'pipe'],
  });
}

function formatDuration(ms) {
  if (ms < 1000) return `${ms}ms`;
  const totalSec = ms / 1000;
  if (totalSec < 60) return `${totalSec.toFixed(1)}s`;
  const mins = Math.floor(totalSec / 60);
  const secs = (totalSec % 60).toFixed(1);
  return `${mins}m${secs}s`;
}

function toRepoRelative(absPath) {
  return path.relative(REPO_ROOT, absPath).split(path.sep).join('/');
}

function sanitizeLogFileName(stage, name) {
  const safeStage = stage.replace(/[^a-zA-Z0-9._-]+/g, '-');
  const safeName = name.replace(/[^a-zA-Z0-9._-]+/g, '-');
  return `${safeStage}-${safeName}.log`;
}

function detectInfraError(logText) {
  if (!logText) return null;
  for (const { label, pattern } of INFRA_ERROR_PATTERNS) {
    if (pattern.test(logText)) {
      return label;
    }
  }
  return null;
}

function sha256File(filePath) {
  return createHash('sha256').update(readFileSync(filePath)).digest('hex');
}

function runCommandToLog(
  command,
  args,
  { logPath, env = {}, append = false, cwd = REPO_ROOT } = {},
) {
  return new Promise((resolve) => {
    mkdirSync(path.dirname(logPath), { recursive: true });
    const stream = createWriteStream(logPath, { flags: append ? 'a' : 'w' });
    const startedAt = Date.now();
    const cwdNote = cwd !== REPO_ROOT ? ` (cwd=${toRepoRelative(cwd)})` : '';
    const header = `$ ${command} ${args.join(' ')}${cwdNote}\n`;
    stream.write(header);

    const chunks = [];
    const stdoutChunks = [];
    const child = spawn(command, args, {
      cwd,
      env: { ...process.env, ...env },
      stdio: ['ignore', 'pipe', 'pipe'],
    });

    child.stdout.on('data', (chunk) => {
      stream.write(chunk);
      chunks.push(chunk);
      stdoutChunks.push(chunk);
    });
    child.stderr.on('data', (chunk) => {
      stream.write(chunk);
      chunks.push(chunk);
    });

    let settled = false;
    const finish = (code, signal, error) => {
      if (settled) return;
      settled = true;
      const durationMs = Date.now() - startedAt;
      if (error) {
        const msg = `\n[spawn error] ${error.message}\n`;
        stream.write(msg);
        chunks.push(Buffer.from(msg));
      }
      stream.write(
        `\n[exit] code=${code ?? 'null'} signal=${signal ?? 'null'} durationMs=${durationMs}\n`,
      );
      stream.end(() => {
        const output = Buffer.concat(chunks).toString('utf8');
        const stdout = Buffer.concat(stdoutChunks).toString('utf8');
        resolve({
          ok: !error && code === 0,
          code,
          signal,
          durationMs,
          output,
          stdout,
        });
      });
    };

    child.on('error', (error) => finish(null, null, error));
    child.on('close', (code, signal) => finish(code, signal, null));
  });
}

function probeRpcPort(port) {
  return new Promise((resolve) => {
    const body = JSON.stringify({ method: 'session-get' });
    const req = http.request(
      {
        hostname: '127.0.0.1',
        port,
        path: '/transmission/rpc',
        method: 'POST',
        headers: {
          'content-type': 'application/json',
          'content-length': Buffer.byteLength(body),
        },
        timeout: 4000,
      },
      (res) => {
        res.resume();
        const status = res.statusCode ?? 0;
        resolve({ ok: status === 409 || status === 401 || status === 200, status });
      },
    );
    req.on('timeout', () => {
      req.destroy();
      resolve({ ok: false, status: 0, error: 'timeout' });
    });
    req.on('error', (error) => {
      resolve({ ok: false, status: 0, error: error.message });
    });
    req.end(body);
  });
}

async function waitForDaemonsRpc(daemons, logStream) {
  const targets = [];
  for (const daemon of daemons) {
    targets.push({ label: `${daemon.version} (${daemon.service})`, port: daemon.port });
    if (daemon.authPort !== null) {
      targets.push({
        label: `${daemon.version}-auth (${daemon.authService ?? 'auth'})`,
        port: daemon.authPort,
      });
    }
  }

  const pending = new Map(targets.map((t) => [t.port, t]));
  const deadline = Date.now() + LAB_READY_TIMEOUT_MS;
  logStream.write(
    `\n等待 ${targets.length} 个 daemon RPC 端口可达（超时 ${LAB_READY_TIMEOUT_MS / 1000}s）：${targets.map((t) => `${t.label}:${t.port}`).join(', ')}\n`,
  );

  while (pending.size > 0) {
    for (const [port, target] of [...pending.entries()]) {
      const probe = await probeRpcPort(port);
      if (probe.ok) {
        logStream.write(`[ready] ${target.label} 127.0.0.1:${port} -> HTTP ${probe.status}\n`);
        pending.delete(port);
      }
    }
    if (pending.size === 0) {
      return { ok: true, output: '' };
    }
    if (Date.now() >= deadline) {
      const remaining = [...pending.values()].map((t) => `${t.label}:${t.port}`).join(', ');
      const message = `lab daemon RPC wait timeout (${LAB_READY_TIMEOUT_MS / 1000}s): 未就绪端口 ${remaining}\n`;
      logStream.write(`[timeout] ${message}`);
      return { ok: false, output: message };
    }
    await new Promise((r) => setTimeout(r, LAB_POLL_INTERVAL_MS));
  }

  return { ok: true, output: '' };
}

function appendLogText(logPath, text) {
  mkdirSync(path.dirname(logPath), { recursive: true });
  writeFileSync(logPath, text, { flag: 'a' });
}

function readTarMember(archivePath, memberPath) {
  return execFileSync('tar', ['-xOf', archivePath, memberPath], {
    cwd: REPO_ROOT,
    encoding: 'utf8',
    stdio: ['ignore', 'pipe', 'pipe'],
  });
}

async function main() {
  let options;
  try {
    options = parseArgs(process.argv.slice(2));
  } catch (error) {
    console.error(`参数错误：${error.message}\n\n${USAGE}`);
    process.exit(1);
  }

  if (options.help) {
    console.log(USAGE);
    return;
  }

  const pkg = JSON.parse(readFileSync(path.join(REPO_ROOT, 'package.json'), 'utf8'));
  const version = options.version ?? pkg.version;
  if (version !== pkg.version) {
    console.error(
      `版本不一致：--version 为 ${version}，但 package.json 中 version 为 ${pkg.version}。请先同步版本号后再运行。`,
    );
    process.exit(1);
  }

  // --release 工作区干净检查必须在 P/S0 之前、且在删除任何文件之前执行
  if (options.release) {
    const porcelain = runGit(['status', '--porcelain']).trim();
    if (porcelain) {
      const preview = porcelain
        .split(/\r?\n/)
        .slice(0, 10)
        .map((line) => `  ${line}`)
        .join('\n');
      console.error(
        `--release 模式拒绝运行：当前工作区存在未提交改动，请先提交后再运行。\n${preview}`,
      );
      process.exit(1);
    }
  }

  const headCommit = runGit(['rev-parse', 'HEAD']).trim();
  const matrixData = loadMatrix();
  const matrixMode = options.with300 ? 'default+3.00' : 'default';
  const selectedDaemons = selectDaemons(matrixMode);
  const browserSelection = selectBrowsers({ mode: options.browsers, cwd: REPO_ROOT });
  const packageType = options.release ? '发行包' : '候选包';
  const faultTarget = (process.env.TWUI_REGRESS_FAULT || '').trim();

  const runDir = path.join(REPO_ROOT, 'artifacts', 'regression', version);
  const logsDir = path.join(runDir, 'logs');
  const protocolDir = path.join(runDir, 'protocol');
  const browserDir = path.join(runDir, 'browser');
  const helperDir = path.join(runDir, 'helper');
  const packageDir = path.join(runDir, 'package');
  const webDir = path.join(runDir, 'web');
  const nasSimDir = path.join(runDir, 'nas-simulation');
  const preflightJsonPath = path.join(runDir, 'preflight.json');
  const resultsJsonPath = path.join(runDir, 'results.json');

  // 清空运行目录
  rmSync(runDir, { recursive: true, force: true });
  mkdirSync(logsDir, { recursive: true });
  mkdirSync(protocolDir, { recursive: true });
  mkdirSync(browserDir, { recursive: true });
  mkdirSync(helperDir, { recursive: true });
  mkdirSync(nasSimDir, { recursive: true });

  const startedAt = new Date().toISOString();
  const runStartMs = Date.now();

  console.log(`=== 统一回归验证 v${version} (${packageType}) ===`);
  console.log(`Commit: ${headCommit}`);
  console.log(
    `矩阵: ${matrixMode} (${selectedDaemons.map((d) => d.version).join(', ')}) | 浏览器: ${browserSelection.browsers.join(', ')} (mockE2e=${browserSelection.mockE2e})`,
  );
  console.log(`浏览器选择原因: ${browserSelection.reason}`);
  if (faultTarget) {
    console.log(`[自测] 已启用失败注入 TWUI_REGRESS_FAULT=${faultTarget}`);
  }

  const stepResults = [];
  const recordedKeys = new Set();
  let buildId = null;
  let packageMeta = null;
  let baselineMeta = null;
  let helperMeta = null;
  let labStarted = false;
  let stoppedBy = null;

  function recordStep(entry) {
    stepResults.push(entry);
    recordedKeys.add(`${entry.stage}:${entry.name}`);
  }

  function isFaultHit(stage, name) {
    return Boolean(faultTarget && (faultTarget === name || faultTarget === `${stage}:${name}`));
  }

  async function executeStep(stage, name, runner) {
    const logPath = path.join(logsDir, sanitizeLogFileName(stage, name));
    const logRel = toRepoRelative(logPath);
    console.log(`[${stage}] 开始 ${name} ...`);
    const stepStart = Date.now();

    if (isFaultHit(stage, name)) {
      writeFileSync(
        logPath,
        `注入的失败（TWUI_REGRESS_FAULT=${faultTarget}，命中步骤 ${stage}/${name}）\n`,
        'utf8',
      );
      const durationMs = Date.now() - stepStart;
      console.log(`[${stage}] FAIL ${name} (${formatDuration(durationMs)}) [注入的失败]`);
      const entry = {
        stage,
        name,
        status: 'fail',
        durationMs,
        log: logRel,
        retries: 0,
        retryReason: null,
        reason: '注入的失败',
      };
      recordStep(entry);
      return entry;
    }

    let attempt = 0;
    let retries = 0;
    let retryReason = null;
    let lastResult = { ok: false, output: '' };

    while (attempt <= 1) {
      const isRetry = attempt > 0;
      if (isRetry) {
        appendLogText(
          logPath,
          `\n=== 基础设施错误触发自动重试（第 ${attempt} 次，匹配特征：${retryReason}） ===\n`,
        );
      }
      lastResult = await runner({ logPath, append: isRetry, attempt });
      if (lastResult.ok) {
        break;
      }
      const infraReason = detectInfraError(lastResult.output);
      if (attempt === 0 && infraReason) {
        retries = 1;
        retryReason = infraReason;
        console.log(`[${stage}] RETRY ${name}（基础设施错误：${infraReason}）`);
        attempt++;
        continue;
      }
      break;
    }

    const durationMs = Date.now() - stepStart;
    const status = lastResult.ok ? 'pass' : 'fail';
    const retryNote = retries > 0 ? ` [已重试 ${retries} 次: ${retryReason}]` : '';
    console.log(
      `[${stage}] ${status.toUpperCase()} ${name} (${formatDuration(durationMs)})${retryNote}`,
    );

    const entry = {
      stage,
      name,
      status,
      durationMs,
      log: logRel,
      retries,
      retryReason,
      reason: status === 'fail' ? (lastResult.reason ?? null) : null,
    };
    recordStep(entry);
    return entry;
  }

  function recordSkipped(stage, name, reason) {
    console.log(`[${stage}] SKIP ${name}（${reason}）`);
    recordStep({
      stage,
      name,
      status: 'skipped',
      durationMs: 0,
      log: null,
      retries: 0,
      retryReason: null,
      reason,
    });
  }

  function markRemainingSkipped(stopStage, stopName) {
    const reason = `因前序阶段 ${stopStage}（${stopName}）失败而停止`;
    for (const planned of ALL_PLANNED_STEPS) {
      const key = `${planned.stage}:${planned.name}`;
      if (!recordedKeys.has(key)) {
        recordStep({
          stage: planned.stage,
          name: planned.name,
          status: 'skipped',
          durationMs: 0,
          log: null,
          retries: 0,
          retryReason: null,
          reason,
        });
      }
    }
  }

  try {
    // 1. P: 预检（失败立即停止）
    const pRes = await executeStep('P', 'preflight', ({ logPath, append }) =>
      runCommandToLog(
        process.execPath,
        [
          'scripts/regress-preflight.mjs',
          '--allow-running-lab',
          '--pull',
          '--json',
          preflightJsonPath,
        ],
        { logPath, append },
      ),
    );
    if (pRes.status !== 'pass') {
      stoppedBy = { stage: 'P', name: 'preflight' };
    }

    // 2. S0: 静态检查（任一失败立即停止）
    if (!stoppedBy) {
      for (const s0 of S0_STEPS) {
        const res = await executeStep('S0', s0.name, async ({ logPath, append }) => {
          if (s0.kind === 'helper-go') {
            const helperCwd = path.join(REPO_ROOT, 'helper');
            const fmtRes = await runCommandToLog('gofmt', ['-l', '.'], {
              logPath,
              append,
              cwd: helperCwd,
            });
            if (!fmtRes.ok) {
              return { ok: false, output: fmtRes.output, reason: 'gofmt 执行失败' };
            }
            const unformatted = fmtRes.stdout.trim();
            if (unformatted) {
              const msg = `[error] gofmt -l . 发现未格式化文件：\n${unformatted}\n`;
              appendLogText(logPath, msg);
              return {
                ok: false,
                output: `${fmtRes.output}\n${msg}`,
                reason: 'helper/ 存在未按 gofmt 格式化的 Go 文件',
              };
            }
            const vetRes = await runCommandToLog('go', ['vet', './...'], {
              logPath,
              append: true,
              cwd: helperCwd,
            });
            if (!vetRes.ok) {
              return {
                ok: false,
                output: `${fmtRes.output}\n${vetRes.output}`,
                reason: 'go vet ./... 失败',
              };
            }
            const testRes = await runCommandToLog('go', ['test', '-race', '-count=3', './...'], {
              logPath,
              append: true,
              cwd: helperCwd,
            });
            return {
              ok: testRes.ok,
              output: `${fmtRes.output}\n${vetRes.output}\n${testRes.output}`,
              reason: testRes.ok ? null : 'go test -race -count=3 ./... 失败',
            };
          }
          return runCommandToLog(s0.command, s0.args, { logPath, append });
        });
        if (res.status !== 'pass') {
          stoppedBy = { stage: 'S0', name: s0.name };
          break;
        }
      }
    }

    // 3. S4: 打包与校验（失败立即停止）
    if (!stoppedBy) {
      const pkgRes = await executeStep('S4', 'package:nas', async ({ logPath, append }) => {
        if (options.release) {
          const dirty = runGit(['status', '--porcelain']).trim();
          if (dirty) {
            const msg = `--release 模式校验失败：S0 执行后工作区出现未提交改动：\n${dirty}\n`;
            writeFileSync(logPath, msg, { flag: append ? 'a' : 'w' });
            return { ok: false, output: msg, reason: '工作区不干净' };
          }
        }
        rmSync(packageDir, { recursive: true, force: true });
        return runCommandToLog(
          'npm',
          ['run', 'package:nas', '--', '--version', version, '--output-dir', packageDir],
          { logPath, append },
        );
      });
      if (pkgRes.status !== 'pass') {
        stoppedBy = { stage: 'S4', name: 'package:nas' };
      }
    }

    if (!stoppedBy) {
      const verifyRes = await executeStep('S4', 'verify-package', async ({ logPath, append }) => {
        const lines = [];
        const log = (line) => lines.push(line);
        try {
          const archiveName = `transmission-web-ui-${version}.tar.gz`;
          const installerName = 'install-transmission-web-ui.sh';
          const archivePath = path.join(packageDir, archiveName);

          const shaTargets = [installerName, archiveName];
          if (existsSync(path.join(packageDir, 'transmission-web-ui.tar.gz.sha256'))) {
            shaTargets.push('transmission-web-ui.tar.gz');
          }

          const digests = {};
          for (const fileName of shaTargets) {
            const filePath = path.join(packageDir, fileName);
            const shaPath = path.join(packageDir, `${fileName}.sha256`);
            if (!existsSync(filePath)) throw new Error(`缺少打包产物：${fileName}`);
            if (!existsSync(shaPath)) throw new Error(`缺少校验文件：${fileName}.sha256`);
            const actual = sha256File(filePath);
            const recordedText = readFileSync(shaPath, 'utf8').trim();
            const recordedHash = recordedText.split(/\s+/)[0];
            if (recordedHash !== actual) {
              throw new Error(`SHA256 校验不匹配（${fileName}）：${recordedHash} !== ${actual}`);
            }
            digests[fileName] = actual;
            log(`[ok] SHA256 ${fileName}: ${actual}`);
          }

          const manifest = JSON.parse(readTarMember(archivePath, 'manifest.json'));
          if (manifest.version !== version) {
            throw new Error(
              `manifest.json version 不匹配：期望 ${version}，实际 ${manifest.version}`,
            );
          }
          if (manifest.uiVersion !== version) {
            throw new Error(
              `manifest.json uiVersion 不匹配：期望 ${version}，实际 ${manifest.uiVersion}`,
            );
          }
          log(`[ok] manifest.json version=${manifest.version}, uiVersion=${manifest.uiVersion}`);

          const helperManifest = manifest.helper;
          if (!helperManifest || typeof helperManifest !== 'object') {
            throw new Error('manifest.json 缺少 helper 字段');
          }
          const requiredStrFields = ['package', 'version', 'file', 'sha256', 'arch', 'os_min'];
          for (const field of requiredStrFields) {
            if (typeof helperManifest[field] !== 'string' || !helperManifest[field].trim()) {
              throw new Error(`manifest.json helper.${field} 缺失或为空`);
            }
          }
          if (!Number.isInteger(helperManifest.api) || helperManifest.api < 1) {
            throw new Error(`manifest.json helper.api 无效：${helperManifest.api}`);
          }
          if (!/^[0-9a-f]{64}$/.test(helperManifest.sha256)) {
            throw new Error(`manifest.json helper.sha256 格式无效：${helperManifest.sha256}`);
          }
          log(
            `[ok] manifest.json helper package=${helperManifest.package}, version=${helperManifest.version}, api=${helperManifest.api}, arch=${helperManifest.arch}, os_min=${helperManifest.os_min}`,
          );

          const spkName = helperManifest.file;
          const spkPath = path.join(packageDir, spkName);
          const spkShaPath = path.join(packageDir, `${spkName}.sha256`);
          if (!existsSync(spkPath)) {
            throw new Error(`发布目录缺少 SPK 文件：${spkName}`);
          }
          if (!existsSync(spkShaPath)) {
            throw new Error(`发布目录缺少 SPK 校验文件：${spkName}.sha256`);
          }
          const spkActual = sha256File(spkPath);
          const spkRecorded = readFileSync(spkShaPath, 'utf8').trim().split(/\s+/)[0] || '';
          if (spkRecorded !== spkActual) {
            throw new Error(
              `SPK SHA256 与 .sha256 文件不一致（${spkName}）：${spkRecorded} !== ${spkActual}`,
            );
          }
          if (spkActual !== helperManifest.sha256) {
            throw new Error(
              `SPK SHA256 与 manifest.helper.sha256 不一致（${spkName}）：${spkActual} !== ${helperManifest.sha256}`,
            );
          }
          log(`[ok] SHA256 ${spkName}: ${spkActual}（与 .sha256 及 manifest.helper 一致）`);

          const diagManifest = JSON.parse(
            readTarMember(archivePath, 'web/diagnostics-manifest.json'),
          );
          if (diagManifest.version !== version) {
            throw new Error(
              `diagnostics-manifest.json version 不匹配：期望 ${version}，实际 ${diagManifest.version}`,
            );
          }
          if (diagManifest.commit !== headCommit) {
            throw new Error(
              `diagnostics-manifest.json commit 不匹配：期望 ${headCommit}，实际 ${diagManifest.commit}`,
            );
          }
          buildId = diagManifest.buildId ?? null;
          log(
            `[ok] web/diagnostics-manifest.json version=${diagManifest.version}, commit=${diagManifest.commit}, buildId=${buildId}`,
          );

          rmSync(webDir, { recursive: true, force: true });
          execFileSync('tar', ['-xzf', archivePath, '-C', runDir, 'web'], {
            cwd: REPO_ROOT,
            stdio: 'pipe',
          });
          if (!existsSync(path.join(webDir, 'index.html'))) {
            throw new Error(`解包后缺少 web/index.html：${webDir}`);
          }
          log(`[ok] 已从归档解出 web/ 至 ${toRepoRelative(webDir)}`);

          packageMeta = {
            type: packageType,
            installer: { file: installerName, sha256: digests[installerName] },
            archive: { file: archiveName, sha256: digests[archiveName] },
            helper: {
              package: helperManifest.package,
              version: helperManifest.version,
              api: helperManifest.api,
              file: spkName,
              sha256: spkActual,
              arch: helperManifest.arch,
              os_min: helperManifest.os_min,
            },
            manifestVersion: manifest.version,
            diagnosticsCommit: diagManifest.commit,
          };

          const output = `${lines.join('\n')}\n`;
          writeFileSync(logPath, output, { flag: append ? 'a' : 'w' });
          return { ok: true, output };
        } catch (error) {
          const message = error instanceof Error ? error.message : String(error);
          lines.push(`[error] ${message}`);
          const output = `${lines.join('\n')}\n`;
          writeFileSync(logPath, output, { flag: append ? 'a' : 'w' });
          return { ok: false, output, reason: message };
        }
      });
      if (verifyRes.status !== 'pass') {
        stoppedBy = { stage: 'S4', name: 'verify-package' };
      }
    }

    // 4. LAB 重建（down -v → TWUI_WEB_DIR=<abs>/web npm run lab:up → 等所有矩阵 daemon RPC 可达）
    if (!stoppedBy) {
      const labRes = await executeStep('LAB', 'lab:rebuild', async ({ logPath, append }) => {
        const downRes = await runCommandToLog(
          'docker',
          [
            'compose',
            '-p',
            'twui-lab',
            '-f',
            'lab/compose.yaml',
            '--profile',
            'auth',
            '--profile',
            'fixtures',
            '--profile',
            'proxy',
            'down',
            '-v',
          ],
          { logPath, append },
        );
        if (!downRes.ok) {
          return { ok: false, output: downRes.output, reason: 'lab down -v 失败' };
        }

        labStarted = true;
        const upRes = await runCommandToLog('npm', ['run', 'lab:up'], {
          logPath,
          append: true,
          env: { TWUI_WEB_DIR: webDir },
        });
        if (!upRes.ok) {
          return { ok: false, output: `${downRes.output}\n${upRes.output}`, reason: 'lab:up 失败' };
        }

        const waitStream = createWriteStream(logPath, { flags: 'a' });
        const waitRes = await waitForDaemonsRpc(selectedDaemons, waitStream);
        await new Promise((r) => waitStream.end(r));
        const combinedOutput = `${downRes.output}\n${upRes.output}\n${waitRes.output}`;
        if (!waitRes.ok) {
          return { ok: false, output: combinedOutput, reason: 'daemon RPC 就绪等待超时' };
        }
        return { ok: true, output: combinedOutput };
      });
      if (labRes.status !== 'pass') {
        stoppedBy = { stage: 'LAB', name: 'lab:rebuild' };
      }
    }

    // 4.5. HELPER: 旁路服务 lab 集成与浏览器 e2e（放在 LAB 之后，单步失败继续）
    if (!stoppedBy) {
      await executeStep('HELPER', 'helper:lab', async ({ logPath, append }) => {
        const labResultsSrc = path.join(REPO_ROOT, '.lab', 'helper-lab', 'results.json');
        const labReportSrc = path.join(REPO_ROOT, '.lab', 'helper-lab', 'REPORT.md');
        const labResultsDst = path.join(helperDir, 'helper-lab-results.json');
        const labReportDst = path.join(helperDir, 'helper-lab-report.md');
        const e2eResultsDst = path.join(helperDir, 'helper-e2e-results.json');
        const e2eReportRel = path.posix.join(
          'artifacts',
          'regression',
          version,
          'helper',
          'e2e-report',
        );

        rmSync(labResultsSrc, { force: true });
        rmSync(labResultsDst, { force: true });
        rmSync(labReportDst, { force: true });
        rmSync(e2eResultsDst, { force: true });

        const substeps = {
          up: 'skipped',
          lab: 'skipped',
          e2e: 'skipped',
          down: options.keepLab ? 'skipped' : 'skipped',
        };
        const outputs = [];
        const failureReasons = [];
        let upOk = false;

        try {
          const upRes = await runCommandToLog('npm', ['run', 'lab:helper:up'], {
            logPath,
            append,
            env: { TWUI_WEB_DIR: webDir },
          });
          outputs.push(upRes.output);
          substeps.up = upRes.ok ? 'pass' : 'fail';
          if (!upRes.ok) {
            failureReasons.push('lab:helper:up 失败');
          } else {
            upOk = true;
            const labTestRes = await runCommandToLog('npm', ['run', 'test:helper:lab'], {
              logPath,
              append: true,
            });
            outputs.push(labTestRes.output);
            substeps.lab = labTestRes.ok ? 'pass' : 'fail';
            if (!labTestRes.ok) {
              failureReasons.push('test:helper:lab 失败');
            }
            if (existsSync(labResultsSrc)) {
              copyFileSync(labResultsSrc, labResultsDst);
              appendLogText(logPath, `[copied] ${toRepoRelative(labResultsDst)}\n`);
            }
            if (existsSync(labReportSrc)) {
              copyFileSync(labReportSrc, labReportDst);
              appendLogText(logPath, `[copied] ${toRepoRelative(labReportDst)}\n`);
            }

            const e2eRes = await runCommandToLog(
              'npm',
              ['run', 'test:e2e:helper', '--', '--add-reporter=json'],
              {
                logPath,
                append: true,
                env: {
                  TWUI_HELPER_LAB: '1',
                  TWUI_REPORT_DIR: e2eReportRel,
                  PLAYWRIGHT_JSON_OUTPUT_NAME: e2eResultsDst,
                },
              },
            );
            outputs.push(e2eRes.output);
            substeps.e2e = e2eRes.ok ? 'pass' : 'fail';
            if (!e2eRes.ok) {
              failureReasons.push('test:e2e:helper 失败');
            }
          }
        } finally {
          if (options.keepLab) {
            substeps.down = 'skipped';
            appendLogText(logPath, '\n[HELPER] 已按 --keep-lab 保留 helper lab 容器\n');
          } else {
            const downRes = await runCommandToLog('npm', ['run', 'lab:helper:down'], {
              logPath,
              append: true,
            });
            outputs.push(downRes.output);
            substeps.down = downRes.ok ? 'pass' : 'fail';
            if (!downRes.ok && upOk) {
              failureReasons.push('lab:helper:down 失败');
            }
          }
        }

        helperMeta = {
          substeps,
          labResults: existsSync(labResultsDst) ? toRepoRelative(labResultsDst) : null,
          labReport: existsSync(labReportDst) ? toRepoRelative(labReportDst) : null,
          e2eResults: existsSync(e2eResultsDst) ? toRepoRelative(e2eResultsDst) : null,
        };

        const ok = failureReasons.length === 0;
        return {
          ok,
          output: outputs.join('\n'),
          reason: ok ? null : failureReasons.join('；'),
        };
      });
    }

    // 5. S1: 协议回归（单步失败继续）
    if (!stoppedBy) {
      for (const proto of PROTOCOL_STEPS) {
        const srcArtifact = path.join(REPO_ROOT, 'artifacts', proto.artifact);
        const dstArtifact = path.join(protocolDir, proto.artifact);
        await executeStep('S1', proto.name, async ({ logPath, append }) => {
          rmSync(srcArtifact, { force: true });
          rmSync(dstArtifact, { force: true });
          const res = await runCommandToLog('npm', ['run', proto.script], {
            logPath,
            append,
            env: {
              TWUI_MATRIX: matrixMode,
              TWUI_WEB_DIR: webDir,
            },
          });
          if (existsSync(srcArtifact)) {
            copyFileSync(srcArtifact, dstArtifact);
            appendLogText(logPath, `[copied] ${toRepoRelative(dstArtifact)}\n`);
          }
          return res;
        });
      }
    }

    // 6. S2: 浏览器功能回归（单步失败继续）
    if (!stoppedBy) {
      const browserOutRel = path.posix.join('artifacts', 'regression', version, 'browser');
      const projectArgs = browserSelection.browsers.map((b) => `--project=${b}`);

      await executeStep('S2', 'browser:functional', async ({ logPath, append }) => {
        rmSync(browserDir, { recursive: true, force: true });
        mkdirSync(browserDir, { recursive: true });
        return runCommandToLog(
          'sh',
          [
            'scripts/test-browsers-docker.sh',
            '--config=playwright.regression.config.ts',
            ...projectArgs,
          ],
          {
            logPath,
            append,
            env: {
              TWUI_MATRIX: matrixMode,
              TWUI_REGRESSION_OUT: browserOutRel,
              TWUI_EXPECT_UI_VERSION: version,
            },
          },
        );
      });

      if (browserSelection.mockE2e) {
        await executeStep('S2', 'browser:mock-e2e', async ({ logPath, append }) =>
          runCommandToLog('sh', ['scripts/test-browsers-docker.sh', ...projectArgs], {
            logPath,
            append,
            env: {
              TWUI_PREVIEW_DIR: path.posix.join('artifacts', 'regression', version, 'web'),
              TWUI_REPORT_DIR: path.posix.join(
                'artifacts',
                'regression',
                version,
                'browser',
                'mock-e2e-report',
              ),
            },
          }),
        );
      } else {
        recordSkipped('S2', 'browser:mock-e2e', browserSelection.reason);
      }
    }

    // S3 不依赖 twui-lab；若未指定 --keep-lab，在 S2 结束后先释放 lab 容器资源再运行 S3
    if (labStarted && !options.keepLab) {
      console.log('[LAB] 开始 lab:down（S3 前释放 lab 容器） ...');
      const downLog = path.join(logsDir, 'LAB-lab-down.log');
      const downRes = await runCommandToLog('npm', ['run', 'lab:down'], { logPath: downLog });
      console.log(
        `[LAB] ${downRes.ok ? 'PASS' : 'WARN'} lab:down (${formatDuration(downRes.durationMs)})`,
      );
      labStarted = false;
    }

    // 7. S3: 安装部署回归（单步失败继续）
    if (!stoppedBy) {
      let baselineTag = null;
      let baselineReady = false;
      let baselineInstallerContainer = null;
      const scPrevious = matrixData.synocommunity.previous;
      const scCurrent = matrixData.synocommunity.current;
      const candidateInstallerContainer = `/repo/artifacts/regression/${version}/package/install-transmission-web-ui.sh`;

      const baselineRes = await executeStep('S3', 'baseline:build', async ({ logPath, append }) => {
        let gitTag = null;
        try {
          gitTag = previousReleaseTag({ version, cwd: REPO_ROOT });
        } catch (error) {
          const msg = error instanceof Error ? error.message : String(error);
          writeFileSync(logPath, `[error] ${msg}\n`, { flag: append ? 'a' : 'w' });
          return { ok: false, output: msg, reason: msg };
        }
        baselineTag = gitTag;
        baselineInstallerContainer = `/repo/.lab/baseline/${baselineTag}/install-transmission-web-ui.sh`;
        return runCommandToLog(
          process.execPath,
          ['scripts/build-baseline.mjs', '--tag', baselineTag],
          {
            logPath,
            append,
          },
        );
      });

      if (baselineRes.status === 'pass' && baselineTag && baselineInstallerContainer) {
        baselineReady = true;
        if (!baselineMeta) {
          baselineMeta = {
            tag: baselineTag,
            source: 'git-tag',
            installer: `.lab/baseline/${baselineTag}/install-transmission-web-ui.sh`,
          };
        }
      }

      await executeStep('S3', 'test:installer:cwd', ({ logPath, append }) =>
        runCommandToLog('npm', ['run', 'test:installer:cwd'], { logPath, append }),
      );

      await executeStep('S3', 'test:synocommunity', ({ logPath, append }) =>
        runCommandToLog('npm', ['run', 'test:synocommunity'], { logPath, append }),
      );

      if (baselineReady && baselineInstallerContainer) {
        await executeStep('S3', 'test:installer:login', ({ logPath, append }) =>
          runCommandToLog('npm', ['run', 'test:installer:login'], {
            logPath,
            append,
            env: {
              TWUI_TEST_INSTALLER: candidateInstallerContainer,
              TWUI_TEST_BASELINE_INSTALLER: baselineInstallerContainer,
              TWUI_TEST_INITIAL_PACKAGE_VERSION: scPrevious,
              TWUI_SC_CURRENT: scCurrent,
            },
          }),
        );
      } else {
        recordSkipped('S3', 'test:installer:login', '因 S3/baseline:build 失败，缺少基线安装器');
      }

      await executeStep('S3', 'test:login-entry', ({ logPath, append }) =>
        runCommandToLog('npm', ['run', 'test:login-entry'], { logPath, append }),
      );

      if (baselineReady && baselineInstallerContainer) {
        await executeStep('S3', 'test:nas-simulation', ({ logPath, append }) => {
          rmSync(path.join(nasSimDir, 'nas-simulation.json'), { force: true });
          return runCommandToLog('npm', ['run', 'test:nas-simulation'], {
            logPath,
            append,
            env: {
              TWUI_TEST_INSTALLER: candidateInstallerContainer,
              TWUI_BASELINE_INSTALLER: baselineInstallerContainer,
              TWUI_SC_PREVIOUS: scPrevious,
              TWUI_SC_CURRENT: scCurrent,
              TWUI_BASELINE_VERSION: baselineTag,
              TWUI_CANDIDATE_VERSION: version,
              TWUI_SIMULATION_EVIDENCE_DIR: nasSimDir,
            },
          });
        });
      } else {
        recordSkipped('S3', 'test:nas-simulation', '因 S3/baseline:build 失败，缺少基线安装器');
      }
    }

    if (stoppedBy) {
      markRemainingSkipped(stoppedBy.stage, stoppedBy.name);
    }
  } finally {
    if (labStarted && !options.keepLab) {
      console.log('[LAB] 开始 lab:down ...');
      const downLog = path.join(logsDir, 'LAB-lab-down.log');
      const downRes = await runCommandToLog('npm', ['run', 'lab:down'], { logPath: downLog });
      console.log(
        `[LAB] ${downRes.ok ? 'PASS' : 'WARN'} lab:down (${formatDuration(downRes.durationMs)})`,
      );
    } else if (labStarted && options.keepLab) {
      console.log('[LAB] 已按 --keep-lab 保留 lab 容器');
    }
  }

  const finishedAt = new Date().toISOString();
  const durationMs = Date.now() - runStartMs;
  const failedSteps = stepResults.filter((s) => s.status === 'fail');
  const overall = failedSteps.length === 0 ? 'PASS' : 'FAIL';

  const unexecuted = stepResults
    .filter((s) => s.status === 'skipped')
    .map((s) => ({
      stage: s.stage,
      name: s.name,
      reason: s.reason || '未提供原因',
    }));

  const infraRetries = stepResults
    .filter((s) => s.retries > 0)
    .map((s) => ({
      stage: s.stage,
      name: s.name,
      retries: s.retries,
      reason: s.retryReason,
      finalStatus: s.status,
    }));

  const summary = {
    version,
    commit: headCommit,
    buildId,
    releaseMode: options.release,
    packageType,
    startedAt,
    finishedAt,
    durationMs,
    overall,
    options: {
      version,
      release: options.release,
      browsers: options.browsers,
      with300: options.with300,
      keepLab: options.keepLab,
    },
    matrix: {
      mode: matrixMode,
      daemons: selectedDaemons,
      synocommunity: matrixData.synocommunity,
    },
    browserSelection: {
      mode: options.browsers,
      browsers: browserSelection.browsers,
      mockE2e: browserSelection.mockE2e,
      reason: browserSelection.reason,
    },
    package: packageMeta,
    baseline: baselineMeta,
    helper: helperMeta,
    steps: stepResults,
    unexecuted,
    infraRetries,
  };

  writeFileSync(resultsJsonPath, `${JSON.stringify(summary, null, 2)}\n`, 'utf8');

  // 生成报告（4.3）
  console.log('[REPORT] 正在生成回归报告 ...');
  const reportLogPath = path.join(logsDir, 'REPORT-generate.log');
  const reportRes = await runCommandToLog(
    process.execPath,
    ['scripts/regress-report.mjs', '--version', version],
    { logPath: reportLogPath },
  );
  if (!reportRes.ok) {
    console.error(`[REPORT] FAIL 报告生成失败，详情见 ${toRepoRelative(reportLogPath)}`);
    console.error(reportRes.output.trim());
    process.exitCode = 1;
    return;
  }

  const reportRelPath = `docs/validation-evidence/${version}/REPORT.md`;
  console.log(
    `\n=== 回归完成：${overall}（总耗时 ${formatDuration(durationMs)}，失败 ${failedSteps.length} 项）===`,
  );
  console.log(`结果汇总：${toRepoRelative(resultsJsonPath)}`);
  console.log(`回归报告：${reportRelPath}`);

  if (overall !== 'PASS') {
    console.error('总结论为 FAIL：本次的包不得发布。');
    process.exitCode = 1;
  }
}

await main();
