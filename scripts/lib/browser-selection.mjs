import { execFileSync } from 'node:child_process';
import { readFileSync } from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const REPO_ROOT = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '../..');
const ALL_BROWSERS = ['chromium', 'firefox', 'webkit'];
const SEMVER_RE = /^(\d+)\.(\d+)\.(\d+)$/;

function parseSemver(value) {
  const match = SEMVER_RE.exec(String(value ?? '').trim());
  if (!match) return null;
  return [Number(match[1]), Number(match[2]), Number(match[3])];
}

function compareSemver(a, b) {
  for (let i = 0; i < 3; i++) {
    if (a[i] !== b[i]) return a[i] - b[i];
  }
  return 0;
}

function runGit(args, cwd) {
  return execFileSync('git', ['-c', 'core.quotepath=false', ...args], {
    cwd,
    encoding: 'utf8',
    stdio: ['ignore', 'pipe', 'pipe'],
  });
}

function normalizeDepObject(value) {
  if (!value || typeof value !== 'object' || Array.isArray(value)) return {};
  return Object.fromEntries(
    Object.keys(value)
      .sort()
      .map((key) => [key, value[key]]),
  );
}

function isFrontendPath(filePath) {
  const normalized = filePath.replace(/\\/g, '/').replace(/^\.\//, '');
  return (
    normalized.startsWith('src/') ||
    normalized === 'index.html' ||
    normalized.startsWith('public/') ||
    /^vite\.config\./.test(normalized)
  );
}

function parsePorcelainPaths(output) {
  const paths = [];
  for (const rawLine of output.split(/\r?\n/)) {
    if (!rawLine || rawLine.length < 4) continue;
    const entry = rawLine.slice(3).trim();
    if (!entry) continue;
    if (entry.includes(' -> ')) {
      for (const part of entry.split(' -> ')) {
        const cleaned = part.trim().replace(/^"(.*)"$/, '$1');
        if (cleaned) paths.push(cleaned);
      }
    } else {
      paths.push(entry.replace(/^"(.*)"$/, '$1'));
    }
  }
  return paths;
}

function resolveDefaultBaseRef(cwd, currentVersion) {
  const currentTuple = parseSemver(currentVersion);
  if (!currentTuple) {
    throw new Error(`package.json 版本号格式无效：${currentVersion}`);
  }
  const headCommit = runGit(['rev-parse', 'HEAD'], cwd).trim();
  const mergedTags = runGit(['tag', '--merged', 'HEAD'], cwd)
    .split(/\r?\n/)
    .map((line) => line.trim())
    .filter(Boolean);

  const candidates = [];
  for (const tag of mergedTags) {
    const parsed = parseSemver(tag);
    if (!parsed) continue;
    if (compareSemver(parsed, currentTuple) >= 0) continue;
    const tagCommit = runGit(['rev-parse', `${tag}^{commit}`], cwd).trim();
    if (tagCommit === headCommit) continue;
    candidates.push({ tag, parsed });
  }

  candidates.sort((a, b) => compareSemver(b.parsed, a.parsed));
  return candidates[0]?.tag ?? null;
}

function formatHitList(hits) {
  const shown = hits.slice(0, 10).join('、');
  return hits.length > 10 ? `${shown} 等共 ${hits.length} 项` : shown;
}

export function selectBrowsers({ mode = 'auto', baseRef, cwd = REPO_ROOT } = {}) {
  if (mode === 'all') {
    return {
      browsers: [...ALL_BROWSERS],
      mockE2e: true,
      reason: '已强制指定 mode=all，运行 Chromium/Firefox/WebKit 及全量 mock e2e',
    };
  }
  if (mode === 'chromium') {
    return {
      browsers: ['chromium'],
      mockE2e: false,
      reason: '已强制指定 mode=chromium，仅运行 Chromium（跳过 mock e2e）',
    };
  }
  if (mode !== 'auto') {
    throw new Error(
      `Unsupported browser selection mode: ${mode} (expected auto, all, or chromium)`,
    );
  }

  try {
    const currentPkg = JSON.parse(readFileSync(path.join(cwd, 'package.json'), 'utf8'));
    const resolvedBaseRef = baseRef || resolveDefaultBaseRef(cwd, currentPkg.version);
    if (!resolvedBaseRef) {
      return {
        browsers: [...ALL_BROWSERS],
        mockE2e: true,
        reason: `未找到早于 HEAD 且小于 ${currentPkg.version} 的发布 tag，保守运行三浏览器及全量 mock e2e`,
      };
    }

    const diffFiles = runGit(['diff', '--name-only', `${resolvedBaseRef}..HEAD`], cwd)
      .split(/\r?\n/)
      .map((line) => line.trim())
      .filter(Boolean);
    const worktreeFiles = parsePorcelainPaths(runGit(['status', '--porcelain', '-uall'], cwd));
    const allChanged = [...new Set([...diffFiles, ...worktreeFiles])].sort();

    const hits = allChanged.filter(isFrontendPath);

    const basePkg = JSON.parse(runGit(['show', `${resolvedBaseRef}:package.json`], cwd));
    const depsChanged =
      JSON.stringify(normalizeDepObject(currentPkg.dependencies)) !==
      JSON.stringify(normalizeDepObject(basePkg.dependencies));
    const devDepsChanged =
      JSON.stringify(normalizeDepObject(currentPkg.devDependencies)) !==
      JSON.stringify(normalizeDepObject(basePkg.devDependencies));
    if (depsChanged) hits.push('package.json (dependencies)');
    if (devDepsChanged) hits.push('package.json (devDependencies)');

    if (hits.length > 0) {
      return {
        browsers: [...ALL_BROWSERS],
        mockE2e: true,
        reason: `相对 ${resolvedBaseRef} 命中界面或依赖改动（${formatHitList(hits)}），运行三浏览器及全量 mock e2e`,
      };
    }

    return {
      browsers: ['chromium'],
      mockE2e: false,
      reason: `相对 ${resolvedBaseRef} 未命中界面代码或依赖改动（共检查 ${allChanged.length} 个变更文件），仅运行 Chromium`,
    };
  } catch (error) {
    const message = error instanceof Error ? error.message.split('\n')[0] : String(error);
    return {
      browsers: [...ALL_BROWSERS],
      mockE2e: true,
      reason: `无法确认改动范围（${message}），保守运行三浏览器及全量 mock e2e`,
    };
  }
}
