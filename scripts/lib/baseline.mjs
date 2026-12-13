import { execFileSync, spawnSync } from 'node:child_process';
import { createHash } from 'node:crypto';
import {
  chmodSync,
  copyFileSync,
  existsSync,
  mkdirSync,
  mkdtempSync,
  readFileSync,
  rmSync,
  writeFileSync,
} from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const REPO_ROOT = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '../..');
const TAG_SEMVER_RE = /^(\d+)\.(\d+)\.(\d+)$/;
const VERSION_SEMVER_RE = /^(\d+)\.(\d+)\.(\d+)(?:-[a-zA-Z0-9.-]+)?$/;
const INSTALLER_FILENAME = 'install-transmission-web-ui.sh';
const SHA256_FILENAME = `${INSTALLER_FILENAME}.sha256`;
const METADATA_FILENAME = 'baseline.json';

function parseTagSemver(value) {
  const match = TAG_SEMVER_RE.exec(String(value ?? '').trim());
  if (!match) return null;
  return [Number(match[1]), Number(match[2]), Number(match[3])];
}

function parseVersionSemver(value) {
  const match = VERSION_SEMVER_RE.exec(String(value ?? '').trim());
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

function runCommand(command, args, cwd, { allowFailure = false } = {}) {
  const result = spawnSync(command, args, {
    cwd,
    stdio: 'inherit',
  });
  if (result.error) {
    if (allowFailure) return false;
    throw result.error;
  }
  if (result.status !== 0) {
    if (allowFailure) return false;
    throw new Error(
      `命令执行失败：${command} ${args.join(' ')} (exit=${result.status ?? result.signal})`,
    );
  }
  return true;
}

function sha256File(filePath) {
  const hash = createHash('sha256');
  hash.update(readFileSync(filePath));
  return hash.digest('hex');
}

function cleanupWorktree(worktreeDir, cwd) {
  try {
    execFileSync('git', ['worktree', 'remove', '--force', worktreeDir], {
      cwd,
      stdio: 'ignore',
    });
  } catch {
    // Ignore cleanup errors when worktree is absent or already detached.
  }
  if (existsSync(worktreeDir)) {
    try {
      rmSync(worktreeDir, { recursive: true, force: true });
    } catch {
      // Ignore secondary directory removal errors.
    }
  }
  try {
    execFileSync('git', ['worktree', 'prune'], {
      cwd,
      stdio: 'ignore',
    });
  } catch {
    // Ignore prune errors during cleanup.
  }
}

export function previousReleaseTag({ version, cwd = REPO_ROOT } = {}) {
  const pkg = JSON.parse(readFileSync(path.join(cwd, 'package.json'), 'utf8'));
  const targetVersion = version ?? pkg.version;
  const targetTuple = parseVersionSemver(targetVersion);
  if (!targetTuple) {
    throw new Error(`无效的目标版本号：${targetVersion}`);
  }

  const mergedTags = runGit(['tag', '--merged', 'HEAD'], cwd)
    .split(/\r?\n/)
    .map((line) => line.trim())
    .filter(Boolean);

  const candidates = [];
  for (const tag of mergedTags) {
    const parsed = parseTagSemver(tag);
    if (!parsed) continue;
    if (compareSemver(parsed, targetTuple) < 0) {
      candidates.push({ tag, parsed });
    }
  }

  candidates.sort((a, b) => compareSemver(b.parsed, a.parsed));
  if (candidates.length === 0) {
    throw new Error(`在 git tag --merged HEAD 中未找到严格小于 ${targetVersion} 的 x.y.z 发布 tag`);
  }
  return candidates[0].tag;
}

export function buildBaseline(tag, { cwd = REPO_ROOT } = {}) {
  if (!tag || typeof tag !== 'string') {
    throw new Error('buildBaseline 需要指定有效的 tag');
  }

  let commit;
  try {
    commit = runGit(['rev-parse', '--verify', `${tag}^{commit}`], cwd).trim();
  } catch (error) {
    const detail = error instanceof Error ? error.message.split('\n')[0] : String(error);
    throw new Error(`无法解析 tag ${tag} 对应的提交：${detail}`);
  }

  const baselineDir = path.join(cwd, '.lab', 'baseline', tag);
  const installerPath = path.join(baselineDir, INSTALLER_FILENAME);
  const sha256Path = path.join(baselineDir, SHA256_FILENAME);
  const metadataPath = path.join(baselineDir, METADATA_FILENAME);
  const worktreeDir = path.join(baselineDir, 'worktree');

  if (existsSync(metadataPath) && existsSync(installerPath)) {
    try {
      const metadata = JSON.parse(readFileSync(metadataPath, 'utf8'));
      if (
        metadata &&
        metadata.commit === commit &&
        typeof metadata.sha256 === 'string' &&
        metadata.sha256.length === 64
      ) {
        const actualSha256 = sha256File(installerPath);
        if (actualSha256 === metadata.sha256) {
          if (!existsSync(sha256Path)) {
            writeFileSync(sha256Path, `${actualSha256}  ${INSTALLER_FILENAME}\n`, 'utf8');
          }
          return {
            tag,
            commit,
            installerPath,
            sha256Path,
            metadataPath,
            sha256: actualSha256,
            builtAt: metadata.builtAt ?? null,
            cached: true,
          };
        }
      }
    } catch {
      // Cache metadata unreadable or corrupted; rebuild below.
    }
  }

  cleanupWorktree(worktreeDir, cwd);
  mkdirSync(baselineDir, { recursive: true });

  const tmpBase = mkdtempSync(path.join(os.tmpdir(), `twui-baseline-${tag}-`));
  const outputDir = path.join(tmpBase, 'out');

  try {
    runGit(['worktree', 'add', '--detach', worktreeDir, tag], cwd);

    const hasLockfile = existsSync(path.join(worktreeDir, 'package-lock.json'));
    if (hasLockfile) {
      const offlineOk = runCommand('npm', ['ci', '--prefer-offline'], worktreeDir, {
        allowFailure: true,
      });
      if (!offlineOk) {
        runCommand('npm', ['ci'], worktreeDir);
      }
    } else {
      const offlineOk = runCommand('npm', ['install', '--prefer-offline'], worktreeDir, {
        allowFailure: true,
      });
      if (!offlineOk) {
        runCommand('npm', ['install'], worktreeDir);
      }
    }

    const worktreePkg = JSON.parse(readFileSync(path.join(worktreeDir, 'package.json'), 'utf8'));
    if (worktreePkg.scripts?.['package:nas']) {
      runCommand(
        'npm',
        ['run', 'package:nas', '--', '--version', tag, '--output-dir', outputDir],
        worktreeDir,
      );
    } else if (worktreePkg.scripts?.release) {
      runCommand('npm', ['run', 'build'], worktreeDir);
      runCommand(
        process.execPath,
        ['scripts/release.mjs', '--version', tag, '--output-dir', outputDir],
        worktreeDir,
      );
    } else {
      throw new Error(`tag ${tag} 的 package.json 不包含 package:nas 或 release 脚本`);
    }

    const builtInstaller = path.join(outputDir, INSTALLER_FILENAME);
    const builtSha256 = path.join(outputDir, SHA256_FILENAME);
    if (!existsSync(builtInstaller)) {
      throw new Error(`基线构建未生成安装器：${builtInstaller}`);
    }

    const sha256 = sha256File(builtInstaller);
    const expectedShaLine = `${sha256}  ${INSTALLER_FILENAME}\n`;
    if (existsSync(builtSha256)) {
      const shaContent = readFileSync(builtSha256, 'utf8');
      const recordedHash = shaContent.trim().split(/\s+/)[0];
      if (recordedHash !== sha256) {
        throw new Error(`基线安装器 SHA256 校验不一致：${recordedHash} !== ${sha256}`);
      }
      copyFileSync(builtSha256, sha256Path);
    } else {
      writeFileSync(sha256Path, expectedShaLine, 'utf8');
    }

    copyFileSync(builtInstaller, installerPath);
    chmodSync(installerPath, 0o755);

    const builtAt = new Date().toISOString();
    const metadata = {
      tag,
      commit,
      sha256,
      builtAt,
    };
    writeFileSync(metadataPath, `${JSON.stringify(metadata, null, 2)}\n`, 'utf8');

    return {
      tag,
      commit,
      installerPath,
      sha256Path,
      metadataPath,
      sha256,
      builtAt,
      cached: false,
    };
  } finally {
    rmSync(tmpBase, { recursive: true, force: true });
    cleanupWorktree(worktreeDir, cwd);
  }
}
