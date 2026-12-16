import { execFileSync } from 'node:child_process';
import { readFileSync } from 'node:fs';
import { mkdir, writeFile } from 'node:fs/promises';
import net from 'node:net';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { loadMatrix } from './lib/matrix.mjs';

const REPO_ROOT = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..');
const MIN_FREE_GIB = 20;
const PULL_TIMEOUT_MS = 20 * 60 * 1000;
const DEFAULT_MIN_NODE_MAJOR = 20;
const MIN_GO_VERSION = '1.22';

function parseArgs(argv) {
  const options = {
    pull: false,
    allowRunningLab: false,
    jsonPath: null,
    help: false,
  };

  for (let i = 0; i < argv.length; i++) {
    const arg = argv[i];
    if (arg === '--pull') {
      options.pull = true;
    } else if (arg === '--allow-running-lab') {
      options.allowRunningLab = true;
    } else if (arg === '--json') {
      const next = argv[i + 1];
      if (!next || next.startsWith('--')) {
        throw new Error('--json requires a file path');
      }
      options.jsonPath = next;
      i++;
    } else if (arg.startsWith('--json=')) {
      const value = arg.slice('--json='.length);
      if (!value) {
        throw new Error('--json requires a file path');
      }
      options.jsonPath = value;
    } else if (arg === '--help' || arg === '-h') {
      options.help = true;
    } else {
      throw new Error(`Unknown argument: ${arg}`);
    }
  }

  return options;
}

function runCmd(cmd, args, opts = {}) {
  try {
    const stdout = execFileSync(cmd, args, {
      encoding: 'utf8',
      stdio: ['ignore', 'pipe', 'pipe'],
      ...opts,
    });
    return { ok: true, stdout, stderr: '', status: 0, error: null };
  } catch (error) {
    return {
      ok: false,
      stdout: typeof error.stdout === 'string' ? error.stdout : '',
      stderr: typeof error.stderr === 'string' ? error.stderr : '',
      status: typeof error.status === 'number' ? error.status : null,
      error,
    };
  }
}

function checkDocker() {
  const res = runCmd('docker', ['info', '--format', '{{.DockerRootDir}}'], { timeout: 15000 });
  const dockerRootDir = res.stdout.trim();
  if (res.ok && dockerRootDir) {
    return {
      check: {
        id: 'docker',
        name: 'Docker 服务',
        status: 'pass',
        detail: `docker info 可用（DockerRootDir: ${dockerRootDir}）`,
        hint: null,
        meta: { dockerRootDir },
      },
      dockerRootDir,
    };
  }

  const systemctl = runCmd('systemctl', ['status', 'docker', 'containerd', '--no-pager'], {
    timeout: 5000,
  });
  const reason = (res.stderr || res.error?.message || 'docker info 执行失败').trim();
  const statusSnippet = (systemctl.stdout || systemctl.stderr || '')
    .split('\n')
    .slice(0, 12)
    .join('\n')
    .trim();

  return {
    check: {
      id: 'docker',
      name: 'Docker 服务',
      status: 'fail',
      detail: `docker info 不可用: ${reason}`,
      hint:
        '请检查 `systemctl status docker containerd`（含 drop-in 中的数据盘挂载 UUID 配置）以及当前用户是否有权限访问 Docker socket。' +
        (statusSnippet ? `\n${statusSnippet}` : ''),
      meta: { dockerRootDir: null },
    },
    dockerRootDir: null,
  };
}

function checkDiskSpace(dockerRootDir) {
  if (!dockerRootDir) {
    return {
      id: 'disk',
      name: 'Docker 数据盘剩余空间',
      status: 'fail',
      detail: '无法检查：Docker 服务不可用，未获取到 DockerRootDir',
      hint: '请先确保 Docker 服务正常运行并挂载数据目录。',
      meta: { dockerRootDir: null, minGiB: MIN_FREE_GIB },
    };
  }

  const res = runCmd('df', ['-Pk', dockerRootDir], { timeout: 10000 });
  if (!res.ok) {
    const reason = (res.stderr || res.error?.message || 'df 执行失败').trim();
    return {
      id: 'disk',
      name: 'Docker 数据盘剩余空间',
      status: 'fail',
      detail: `无法读取 ${dockerRootDir} 所在文件系统空间: ${reason}`,
      hint: `请确认 ${dockerRootDir} 所在磁盘已挂载且当前用户可访问该路径。`,
      meta: { dockerRootDir, minGiB: MIN_FREE_GIB },
    };
  }

  const lines = res.stdout.trim().split('\n');
  const dataLine = lines[lines.length - 1] ?? '';
  const cols = dataLine.trim().split(/\s+/);
  const availKiB = Number(cols[3]);
  const filesystem = cols[0] ?? '';
  const mountPoint = cols.slice(5).join(' ');

  if (!Number.isFinite(availKiB)) {
    return {
      id: 'disk',
      name: 'Docker 数据盘剩余空间',
      status: 'fail',
      detail: `无法解析 df 输出: ${dataLine}`,
      hint: `请手动运行 \`df -h ${dockerRootDir}\` 确认剩余空间 ≥ ${MIN_FREE_GIB} GiB。`,
      meta: { dockerRootDir, minGiB: MIN_FREE_GIB },
    };
  }

  const availGiB = availKiB / (1024 * 1024);
  const roundedGiB = Number(availGiB.toFixed(1));
  const ok = availKiB >= MIN_FREE_GIB * 1024 * 1024;

  return {
    id: 'disk',
    name: 'Docker 数据盘剩余空间',
    status: ok ? 'pass' : 'fail',
    detail: `${dockerRootDir}（${filesystem} -> ${mountPoint}）剩余 ${roundedGiB} GiB（要求 ≥ ${MIN_FREE_GIB} GiB）`,
    hint: ok
      ? null
      : `当前挂载点 ${mountPoint} 仅剩 ${roundedGiB} GiB，请清理无用镜像/卷（如 \`docker system prune\`）或检查数据盘挂载。`,
    meta: {
      dockerRootDir,
      filesystem,
      mountPoint,
      availableGiB: roundedGiB,
      minGiB: MIN_FREE_GIB,
    },
  };
}

function checkSelinux(dockerRootDir) {
  const enforceRes = runCmd('getenforce', [], { timeout: 5000 });
  if (!enforceRes.ok) {
    return {
      id: 'selinux',
      name: 'SELinux 标签',
      status: 'pass',
      detail: '未检测到 getenforce（系统未启用 SELinux），跳过标签检查',
      hint: null,
      meta: { mode: 'unavailable', dockerRootDir },
    };
  }

  const mode = enforceRes.stdout.trim();
  if (mode !== 'Enforcing') {
    return {
      id: 'selinux',
      name: 'SELinux 标签',
      status: 'pass',
      detail: `SELinux 当前为 ${mode}（非 Enforcing），跳过标签检查`,
      hint: null,
      meta: { mode, dockerRootDir },
    };
  }

  if (!dockerRootDir) {
    return {
      id: 'selinux',
      name: 'SELinux 标签',
      status: 'fail',
      detail: 'SELinux 为 Enforcing，但未获取到 DockerRootDir，无法检查标签',
      hint: '请先确保 Docker 服务可用后重新运行预检。',
      meta: { mode, dockerRootDir: null },
    };
  }

  const lsRes = runCmd('ls', ['-Zd', dockerRootDir], { timeout: 5000 });
  if (!lsRes.ok) {
    const reason = (lsRes.stderr || lsRes.error?.message || 'ls -Zd 执行失败').trim();
    return {
      id: 'selinux',
      name: 'SELinux 标签',
      status: 'fail',
      detail: `无法读取 ${dockerRootDir} 的 SELinux 标签: ${reason}`,
      hint: `请手动检查 \`ls -Zd ${dockerRootDir}\` 并在必要时执行 \`sudo restorecon -Rv ${dockerRootDir}\`。`,
      meta: { mode, dockerRootDir, label: null },
    };
  }

  const output = lsRes.stdout.trim();
  const label = output.split(/\s+/)[0] ?? '';
  const ok = label.includes('container_var_lib_t');

  return {
    id: 'selinux',
    name: 'SELinux 标签',
    status: ok ? 'pass' : 'fail',
    detail: ok
      ? `SELinux Enforcing，${dockerRootDir} 标签为 ${label}（含 container_var_lib_t）`
      : `SELinux Enforcing，${dockerRootDir} 标签为 ${label}（缺少 container_var_lib_t）`,
    hint: ok
      ? null
      : `请执行: sudo semanage fcontext -a -e /var/lib/docker ${dockerRootDir} && sudo restorecon -Rv ${dockerRootDir}`,
    meta: { mode, dockerRootDir, label },
  };
}

function collectTargetPorts() {
  const ports = new Set([4199]);
  for (let p = 19085; p <= 19098; p++) {
    ports.add(p);
  }
  const matrix = loadMatrix();
  for (const daemon of matrix.daemons) {
    if (typeof daemon.port === 'number') ports.add(daemon.port);
    if (typeof daemon.authPort === 'number') ports.add(daemon.authPort);
  }
  return [...ports].sort((a, b) => a - b);
}

function getTwuiLabPortOwners(dockerAvailable) {
  const owners = new Map();
  if (!dockerAvailable) return owners;

  const res = runCmd(
    'docker',
    [
      'ps',
      '--filter',
      'label=com.docker.compose.project=twui-lab',
      '--format',
      '{{.Names}}\t{{.Ports}}',
    ],
    { timeout: 10000 },
  );
  if (!res.ok) return owners;

  for (const line of res.stdout.split('\n')) {
    if (!line.trim()) continue;
    const [name, portsText = ''] = line.split('\t');
    for (const match of portsText.matchAll(/:(\d+)->/g)) {
      const port = Number(match[1]);
      if (!owners.has(port)) owners.set(port, new Set());
      owners.get(port).add(name);
    }
  }
  return owners;
}

async function probePortByBind(port) {
  return new Promise((resolve) => {
    const server = net.createServer();
    server.unref();
    server.once('error', (error) => {
      resolve(error.code === 'EADDRINUSE');
    });
    server.listen({ port, host: '127.0.0.1', exclusive: true }, () => {
      server.close(() => resolve(false));
    });
  });
}

async function detectListeningPorts(targetPorts) {
  const targetSet = new Set(targetPorts);
  const found = new Map();

  const ssRes = runCmd('ss', ['-ltnpH'], { timeout: 10000 });
  if (ssRes.ok) {
    for (const rawLine of ssRes.stdout.split('\n')) {
      const line = rawLine.trim();
      if (!line) continue;
      const cols = line.split(/\s+/);
      const localAddr = cols[3] ?? '';
      const lastColon = localAddr.lastIndexOf(':');
      if (lastColon === -1) continue;
      const port = Number(localAddr.slice(lastColon + 1));
      if (!targetSet.has(port)) continue;
      const processMatch = line.match(/users:\((.+)\)/);
      const entry = {
        port,
        address: localAddr,
        process: processMatch ? processMatch[1] : null,
      };
      if (!found.has(port)) found.set(port, []);
      found.get(port).push(entry);
    }
    return found;
  }

  for (const port of targetPorts) {
    if (await probePortByBind(port)) {
      found.set(port, [{ port, address: `127.0.0.1:${port}`, process: null }]);
    }
  }
  return found;
}

async function checkPorts(dockerAvailable, allowRunningLab) {
  const targetPorts = collectTargetPorts();
  const listening = await detectListeningPorts(targetPorts);
  const labOwners = getTwuiLabPortOwners(dockerAvailable);

  const labOccupied = [];
  const otherOccupied = [];

  for (const port of targetPorts) {
    const listeners = listening.get(port);
    if (!listeners || listeners.length === 0) continue;
    const containers = labOwners.get(port);
    if (containers && containers.size > 0) {
      labOccupied.push({ port, containers: [...containers] });
    } else {
      otherOccupied.push({
        port,
        listeners: listeners.map((item) =>
          item.process ? `${item.address} (${item.process})` : item.address,
        ),
      });
    }
  }

  if (otherOccupied.length > 0) {
    const summary = otherOccupied
      .map((item) => `${item.port}: ${item.listeners.join(', ')}`)
      .join('; ');
    return {
      id: 'ports',
      name: '端口占用',
      status: 'fail',
      detail: `存在非 twui-lab 进程占用目标端口: ${summary}`,
      hint: '请停止占用上述端口的进程后重试（可用 `ss -ltnp` 查看详情）。',
      meta: {
        checkedPorts: targetPorts,
        labRunning: labOccupied.length > 0,
        labOccupied,
        otherOccupied,
      },
    };
  }

  if (labOccupied.length > 0) {
    const summary = labOccupied
      .map((item) => `${item.port}(${item.containers.join(',')})`)
      .join(', ');
    return {
      id: 'ports',
      name: '端口占用',
      status: 'pass',
      detail: allowRunningLab
        ? `lab 已运行（twui-lab 占用端口: ${summary}），已由 --allow-running-lab 放行`
        : `lab 已运行（twui-lab 占用端口: ${summary}），提示而非失败`,
      hint: allowRunningLab
        ? null
        : '如需全新环境请先执行 `npm run lab:down`，或传 `--allow-running-lab` 显式放行。',
      meta: {
        checkedPorts: targetPorts,
        labRunning: true,
        allowRunningLab,
        labOccupied,
        otherOccupied: [],
      },
    };
  }

  return {
    id: 'ports',
    name: '端口占用',
    status: 'pass',
    detail: `全部 ${targetPorts.length} 个目标端口（含矩阵端口、19085–19098、4199）均未被占用`,
    hint: null,
    meta: {
      checkedPorts: targetPorts,
      labRunning: false,
      labOccupied: [],
      otherOccupied: [],
    },
  };
}

function extractRequiredImages() {
  const composePath = path.join(REPO_ROOT, 'lab/compose.yaml');
  const composeText = readFileSync(composePath, 'utf8');

  const imageMap = new Map();
  let inServices = false;
  let currentService = null;
  let currentImage = null;
  let currentHasBuild = false;

  const flushService = () => {
    if (!currentService || !currentImage) return;
    const prev = imageMap.get(currentImage);
    const localBuild = Boolean(
      prev?.localBuild || currentHasBuild || currentImage.startsWith('twui-lab/'),
    );
    const sources = prev ? prev.sources : [];
    sources.push(`lab/compose.yaml:${currentService}`);
    imageMap.set(currentImage, { image: currentImage, localBuild, sources });
  };

  for (const line of composeText.split('\n')) {
    if (/^services:\s*$/.test(line)) {
      inServices = true;
      continue;
    }
    if (inServices && /^\S/.test(line)) {
      flushService();
      currentService = null;
      currentImage = null;
      currentHasBuild = false;
      inServices = false;
      continue;
    }
    if (!inServices) continue;

    const serviceMatch = line.match(/^ {2}([A-Za-z0-9_.-]+):\s*$/);
    if (serviceMatch) {
      flushService();
      currentService = serviceMatch[1];
      currentImage = null;
      currentHasBuild = false;
      continue;
    }

    const imageMatch = line.match(/^ {4}image:\s*([^\s#]+)/);
    if (imageMatch) {
      currentImage = imageMatch[1].replace(/^['"]|['"]$/g, '');
      continue;
    }

    if (/^ {4}build:\s*/.test(line)) {
      currentHasBuild = true;
    }
  }
  flushService();

  const browserScriptPath = path.join(REPO_ROOT, 'scripts/test-browsers-docker.sh');
  const browserScriptText = readFileSync(browserScriptPath, 'utf8');
  const playwrightMatch = browserScriptText.match(/^\s*image=(.+)$/m);
  if (playwrightMatch) {
    const playwrightImage = playwrightMatch[1].trim().replace(/^['"]|['"]$/g, '');
    const prev = imageMap.get(playwrightImage);
    const sources = prev ? prev.sources : [];
    sources.push('scripts/test-browsers-docker.sh');
    imageMap.set(playwrightImage, {
      image: playwrightImage,
      localBuild: false,
      sources,
    });
  }

  return [...imageMap.values()];
}

function imageExists(image) {
  return runCmd('docker', ['image', 'inspect', image, '--format', '{{.Id}}'], { timeout: 10000 })
    .ok;
}

function checkImages(dockerAvailable, pullMissing) {
  const required = extractRequiredImages();

  if (!dockerAvailable) {
    return {
      id: 'images',
      name: '所需镜像',
      status: 'fail',
      detail: '无法检查镜像：Docker 服务不可用',
      hint: '请先恢复 Docker 服务后再检查镜像。',
      meta: {
        required: required.map((item) => item.image),
        missing: required.map((item) => item.image),
      },
    };
  }

  const missingRemote = [];
  const missingLocal = [];
  const pulled = [];
  const pullErrors = [];

  for (const item of required) {
    if (imageExists(item.image)) continue;

    if (!item.localBuild && pullMissing) {
      console.log(`正在拉取缺失镜像（超时 20 分钟）: ${item.image}`);
      const pullRes = runCmd('docker', ['pull', item.image], { timeout: PULL_TIMEOUT_MS });
      if (pullRes.ok && imageExists(item.image)) {
        pulled.push(item.image);
        continue;
      }
      const errMsg = (pullRes.stderr || pullRes.error?.message || 'docker pull 失败').trim();
      pullErrors.push({ image: item.image, error: errMsg });
      missingRemote.push(item.image);
      continue;
    }

    if (item.localBuild) {
      missingLocal.push(item.image);
    } else {
      missingRemote.push(item.image);
    }
  }

  const allMissing = [...missingLocal, ...missingRemote];
  if (allMissing.length === 0) {
    const pulledNote = pulled.length > 0 ? `（本次已拉取 ${pulled.length} 个镜像）` : '';
    return {
      id: 'images',
      name: '所需镜像',
      status: 'pass',
      detail: `全部 ${required.length} 个所需镜像已存在${pulledNote}`,
      hint: null,
      meta: {
        required: required.map((item) => item.image),
        missing: [],
        pulled,
      },
    };
  }

  const hints = [];
  if (missingLocal.length > 0) {
    hints.push(
      `本地构建镜像缺失（${missingLocal.join(', ')}），请执行: docker compose -p twui-lab -f lab/compose.yaml build`,
    );
  }
  if (missingRemote.length > 0) {
    if (pullMissing && pullErrors.length > 0) {
      hints.push(
        `远程镜像拉取失败: ${pullErrors.map((e) => `${e.image} (${e.error})`).join('; ')}`,
      );
    } else {
      hints.push(
        `远程镜像缺失（${missingRemote.join(', ')}），请执行 \`node scripts/regress-preflight.mjs --pull\` 或 \`docker pull <镜像>\``,
      );
    }
  }

  return {
    id: 'images',
    name: '所需镜像',
    status: 'fail',
    detail: `缺失 ${allMissing.length}/${required.length} 个镜像: ${allMissing.join(', ')}`,
    hint: hints.join('；'),
    meta: {
      required: required.map((item) => item.image),
      missing: allMissing,
      missingLocal,
      missingRemote,
      pulled,
      pullErrors,
    },
  };
}

function parseVersionTuple(versionStr) {
  const parts = versionStr
    .replace(/^v/, '')
    .split('.')
    .map((part) => Number.parseInt(part, 10));
  return [parts[0] || 0, parts[1] || 0, parts[2] || 0];
}

function compareTuples(a, b) {
  for (let i = 0; i < 3; i++) {
    if (a[i] !== b[i]) return a[i] - b[i];
  }
  return 0;
}

function satisfiesEngineRange(nodeVersion, range) {
  const current = parseVersionTuple(nodeVersion);
  const tokens = range.trim().split(/\s+/).filter(Boolean);
  for (const token of tokens) {
    const match = token.match(/^(>=|<=|>|<|=|\^)?(\d+(?:\.\d+){0,2})$/);
    if (!match) continue;
    const op = match[1] || '>=';
    const target = parseVersionTuple(match[2]);
    const cmp = compareTuples(current, target);
    if (op === '>=' && cmp < 0) return false;
    if (op === '>' && cmp <= 0) return false;
    if (op === '<=' && cmp > 0) return false;
    if (op === '<' && cmp >= 0) return false;
    if (op === '=' && cmp !== 0) return false;
    if (op === '^' && (current[0] !== target[0] || cmp < 0)) return false;
  }
  return true;
}

function checkNodeVersion() {
  const pkg = JSON.parse(readFileSync(path.join(REPO_ROOT, 'package.json'), 'utf8'));
  const requirement = pkg.engines?.node?.trim() || `>=${DEFAULT_MIN_NODE_MAJOR}`;
  const current = process.versions.node;
  const ok = satisfiesEngineRange(current, requirement);

  return {
    id: 'node',
    name: 'Node.js 版本',
    status: ok ? 'pass' : 'fail',
    detail: `当前 Node.js v${current}（要求 ${requirement}）`,
    hint: ok ? null : `请切换或升级 Node.js 至满足 ${requirement} 的版本。`,
    meta: { current, requirement },
  };
}

function checkGoVersion() {
  const res = runCmd('go', ['version'], { timeout: 10000 });
  if (!res.ok) {
    const reason = (res.stderr || res.error?.message || 'go 不可执行').trim();
    return {
      id: 'go',
      name: 'Go 工具链',
      status: 'fail',
      detail: `go 不可用: ${reason}`,
      hint: `请安装 Go >= ${MIN_GO_VERSION} 并确认 go 在 PATH 中可执行（旁路服务构建与测试需要 Go >= ${MIN_GO_VERSION}）。`,
      meta: { current: null, requirement: `>=${MIN_GO_VERSION}` },
    };
  }

  const raw = res.stdout.trim();
  const match = /\bgo(\d+\.\d+(?:\.\d+)?)\b/.exec(raw);
  if (!match) {
    return {
      id: 'go',
      name: 'Go 工具链',
      status: 'fail',
      detail: `无法解析 go version 输出: ${raw}`,
      hint: `请确认安装的 Go 版本 >= ${MIN_GO_VERSION}。`,
      meta: { current: raw, requirement: `>=${MIN_GO_VERSION}` },
    };
  }

  const current = match[1];
  const requirement = `>=${MIN_GO_VERSION}`;
  const ok = satisfiesEngineRange(current, requirement);
  return {
    id: 'go',
    name: 'Go 工具链',
    status: ok ? 'pass' : 'fail',
    detail: `当前 Go ${current}（要求 ${requirement}）`,
    hint: ok
      ? null
      : `当前 Go 版本 ${current} 低于要求，请升级 Go 至 ${requirement}（旁路服务构建与测试需要 Go >= ${MIN_GO_VERSION}）。`,
    meta: { current, requirement, raw },
  };
}

function checkOpenspec() {
  const res = runCmd('openspec', ['--version'], {
    timeout: 10000,
    env: { ...process.env, OPENSPEC_TELEMETRY: '0' },
  });
  if (res.ok) {
    const version = res.stdout.trim() || 'unknown';
    return {
      id: 'openspec',
      name: 'openspec 工具',
      status: 'pass',
      detail: `openspec 可执行（${version}）`,
      hint: null,
      meta: { version },
    };
  }

  const reason = (res.stderr || res.error?.message || 'openspec 不可执行').trim();
  return {
    id: 'openspec',
    name: 'openspec 工具',
    status: 'fail',
    detail: `openspec 不可用: ${reason}`,
    hint: '请安装 openspec 并确认其在 PATH 中可执行。',
    meta: { version: null },
  };
}

async function main() {
  let options;
  try {
    options = parseArgs(process.argv.slice(2));
  } catch (error) {
    console.error(`参数错误: ${error.message}`);
    process.exit(1);
  }

  if (options.help) {
    console.log(
      '用法: node scripts/regress-preflight.mjs [--pull] [--allow-running-lab] [--json <路径>]',
    );
    return;
  }

  const { check: dockerCheck, dockerRootDir } = checkDocker();
  const dockerAvailable = dockerCheck.status === 'pass';

  const checks = [
    dockerCheck,
    checkDiskSpace(dockerRootDir),
    checkSelinux(dockerRootDir),
    await checkPorts(dockerAvailable, options.allowRunningLab),
    checkImages(dockerAvailable, options.pull),
    checkNodeVersion(),
    checkGoVersion(),
    checkOpenspec(),
  ];

  const failed = checks.filter((item) => item.status === 'fail');
  const ok = failed.length === 0;

  for (const item of checks) {
    const tag = item.status === 'pass' ? 'PASS' : 'FAIL';
    console.log(`[${tag}] ${item.name}: ${item.detail}`);
    if (item.hint) {
      console.log(`       提示: ${item.hint}`);
    }
  }
  console.log(
    `预检结果: ${ok ? 'PASS' : 'FAIL'} (${checks.length - failed.length}/${checks.length} 通过)`,
  );

  if (options.jsonPath) {
    const outPath = path.resolve(options.jsonPath);
    await mkdir(path.dirname(outPath), { recursive: true });
    await writeFile(
      outPath,
      JSON.stringify(
        {
          at: new Date().toISOString(),
          ok,
          options: {
            pull: options.pull,
            allowRunningLab: options.allowRunningLab,
          },
          checks,
        },
        null,
        2,
      ) + '\n',
    );
  }

  if (!ok) {
    process.exit(1);
  }
}

await main();
