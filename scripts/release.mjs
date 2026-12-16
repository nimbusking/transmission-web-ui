import { readFile, writeFile, mkdir, rm, cp, readdir } from 'node:fs/promises';
import { createHash } from 'node:crypto';
import { execFileSync } from 'node:child_process';
import path from 'node:path';
const root = process.cwd();
const { version: uiVersion } = JSON.parse(await readFile('package.json', 'utf8'));
const args = process.argv.slice(2);
let version = uiVersion,
  outputDirectory = 'artifacts',
  webDirectory = 'dist';
for (let i = 0; i < args.length; i += 2) {
  if (!args[i + 1]) throw new Error('Missing release argument');
  if (args[i] === '--version') version = args[i + 1];
  else if (args[i] === '--output-dir') outputDirectory = args[i + 1];
  else if (args[i] === '--web-dir') webDirectory = args[i + 1];
  else throw new Error(`Unknown release argument: ${args[i]}`);
}
const output = path.resolve(root, outputDirectory);
await mkdir(output, { recursive: true });
const helperConfigSource = await readFile('helper/config.go', 'utf8');
const helperVersionMatch = /^\s*version\s*=\s*"([^"]+)"/m.exec(helperConfigSource);
const helperApiMatch = /^\s*apiVersion\s*=\s*(\d+)/m.exec(helperConfigSource);
if (!helperVersionMatch?.[1]) {
  throw new Error('无法从 helper/config.go 解析 version 常量');
}
if (!helperApiMatch?.[1]) {
  throw new Error('无法从 helper/config.go 解析 apiVersion 常量');
}
const helperVersion = helperVersionMatch[1];
const helperApi = Number.parseInt(helperApiMatch[1], 10);
if (!Number.isInteger(helperApi) || helperApi < 1) {
  throw new Error(`helper/config.go 中的 apiVersion 无效：${helperApiMatch[1]}`);
}
const spkDistDir = path.join(root, 'packaging', 'spk', 'dist');
let spkDistEntries;
try {
  spkDistEntries = await readdir(spkDistDir);
} catch (error) {
  if (error.code === 'ENOENT') {
    throw new Error(
      '未找到旁路服务 SPK 构建产物（packaging/spk/dist 不存在）。请先运行：sh packaging/spk/build.sh',
    );
  }
  throw error;
}
const spkCandidates = spkDistEntries
  .filter((name) => /^twui-helper-.+-x86_64\.spk$/.test(name))
  .sort();
if (spkCandidates.length === 0) {
  throw new Error(
    '未找到旁路服务 SPK 文件（packaging/spk/dist/twui-helper-*-x86_64.spk）。请先运行：sh packaging/spk/build.sh',
  );
}
const escapedVersion = helperVersion.replace(/[.*+?^${}()|[\]\\]/g, '\\$&');
const versionPattern = new RegExp(`^twui-helper-${escapedVersion}(?:-[0-9]+)?-x86_64\\.spk$`);
const matching = spkCandidates.filter((name) => versionPattern.test(name));
if (matching.length === 0) {
  throw new Error(
    `packaging/spk/dist 中的 SPK 均不匹配 helper/config.go 版本 ${helperVersion}：${spkCandidates.join(', ')}。请先运行：sh packaging/spk/build.sh`,
  );
}
if (matching.length > 1) {
  throw new Error(
    `packaging/spk/dist 中存在多个匹配版本 ${helperVersion} 的 SPK：${matching.join(', ')}。请清理旧产物后重试。`,
  );
}
const spkFileName = matching[0];
const spkSourcePath = path.join(spkDistDir, spkFileName);
const spkShaSourcePath = `${spkSourcePath}.sha256`;
let spkShaText;
try {
  spkShaText = await readFile(spkShaSourcePath, 'utf8');
} catch (error) {
  if (error.code === 'ENOENT') {
    throw new Error(
      `缺少 SPK 校验文件：${path.relative(root, spkShaSourcePath)}。请先运行：sh packaging/spk/build.sh`,
    );
  }
  throw error;
}
const spkRecordedHash = spkShaText.trim().split(/\s+/)[0] || '';
if (!/^[0-9a-f]{64}$/.test(spkRecordedHash)) {
  throw new Error(`SPK 校验文件格式无效：${path.relative(root, spkShaSourcePath)}`);
}
const spkSha256 = createHash('sha256')
  .update(await readFile(spkSourcePath))
  .digest('hex');
if (spkSha256 !== spkRecordedHash) {
  throw new Error(
    `SPK SHA256 校验不一致（${spkFileName}）：记录值 ${spkRecordedHash}，实际值 ${spkSha256}`,
  );
}
execFileSync(process.execPath, ['scripts/build-installer.mjs'], { stdio: 'inherit' });
if (!/^\d+\.\d+\.\d+(?:-[a-zA-Z0-9.-]+)?$/.test(version))
  throw new Error('Invalid release version');
const stage = path.join(output, `stage-${version}`);
await rm(stage, { recursive: true, force: true });
await mkdir(stage, { recursive: true });
await cp(webDirectory, path.join(stage, 'web'), {
  recursive: true,
  filter: (source) => !source.endsWith('.map'),
});
await cp('LICENSE', path.join(stage, 'LICENSE'));
await cp('release/install.sh', path.join(stage, 'install.sh'));
await cp(
  'release/install-transmission-web-ui.sh',
  path.join(stage, 'install-transmission-web-ui.sh'),
);
await cp('release/synology-check.sh', path.join(stage, 'synology-check.sh'));
await cp('release/synocommunity.sh', path.join(stage, 'synocommunity.sh'));
await mkdir(path.join(stage, 'docs'));
for (const name of ['deployment.md', 'migration.md', 'synology.md', 'integrated-installer.md'])
  await cp(path.join('docs', name), path.join(stage, 'docs', name));
await writeFile(path.join(stage, 'VERSION'), `${version}\n`);
await writeFile(
  path.join(stage, 'manifest.json'),
  JSON.stringify(
    {
      name: 'transmission-web-ui',
      version,
      uiVersion,
      installer: {
        entry: 'install-transmission-web-ui.sh',
        format: 1,
        dsmLoginEntry: { frontendPort: 9091, rpcPort: 9093, managedUpgradeAndRestore: true },
      },
      format: 1,
      webRoot: 'web',
      transmission: ['3.00', '4.0.x', '4.1.4', '4.1.5'],
      runtime: 'static',
      requires: ['POSIX sh', 'tar', 'sha256sum', 'standard file utilities'],
      developmentRuntimesRequired: false,
      synocommunity: {
        versions: ['4.1.4-32', '4.1.5-33'],
        adapter: 'synocommunity.sh',
        deviceValidation: 'pending',
      },
      helper: {
        package: 'twui-helper',
        version: helperVersion,
        api: helperApi,
        file: spkFileName,
        sha256: spkSha256,
        arch: 'x86_64',
        os_min: 'DSM 7.0-40000',
      },
    },
    null,
    2,
  ) + '\n',
);
async function files(directory, base = '') {
  const out = [];
  for (const item of await readdir(directory, { withFileTypes: true })) {
    const relative = base ? `${base}/${item.name}` : item.name;
    if (!/^[a-zA-Z0-9_./-]+$/.test(relative))
      throw new Error(`Unsupported archive filename: ${relative}`);
    if (item.isDirectory()) out.push(...(await files(path.join(directory, item.name), relative)));
    else if (item.isFile()) out.push(relative);
    else throw new Error('Release cannot contain symlinks');
  }
  return out.sort();
}
const names = await files(stage);
const sums = await Promise.all(
  names.map(
    async (name) =>
      `${createHash('sha256')
        .update(await readFile(path.join(stage, name)))
        .digest('hex')}  ${name}`,
  ),
);
await writeFile(path.join(stage, 'SHA256SUMS'), sums.join('\n') + '\n');
const archive = path.join(output, `transmission-web-ui-${version}.tar.gz`);
execFileSync('tar', [
  '--sort=name',
  '--mtime=@0',
  '--owner=0',
  '--group=0',
  '--numeric-owner',
  '-czf',
  archive,
  '-C',
  stage,
  ...(await readdir(stage)),
]);
await writeFile(
  `${archive}.sha256`,
  `${createHash('sha256')
    .update(await readFile(archive))
    .digest('hex')}  ${path.basename(archive)}\n`,
);
await cp('release/install.sh', path.join(output, 'install.sh'));
await cp('release/synology-check.sh', path.join(output, 'synology-check.sh'));
await cp('release/synocommunity.sh', path.join(output, 'synocommunity.sh'));
await cp(
  'release/install-transmission-web-ui.sh',
  path.join(output, 'install-transmission-web-ui.sh'),
);
const digest = createHash('sha256')
  .update(await readFile(archive))
  .digest('hex');
await cp(archive, path.join(output, 'transmission-web-ui.tar.gz'));
await writeFile(
  path.join(output, 'transmission-web-ui.tar.gz.sha256'),
  `${digest}  transmission-web-ui.tar.gz\n`,
);
// The downloadable single script carries this exact verified archive. The archive
// itself includes the small source installer, so there is no recursive packaging.
const payload = (await readFile(archive))
  .toString('base64')
  .match(/.{1,76}/g)
  .join('\n');
const embedded = `extract_bundled_release() {\ncat <<'TWUI_RELEASE_BASE64_END' | base64 -d > "$work/release.tar.gz"\n${payload}\nTWUI_RELEASE_BASE64_END\narchive=$work/release.tar.gz\n[ -n "$expected" ] || expected=${digest}\n}\n`;
const launcher = await readFile('release/install-transmission-web-ui.sh', 'utf8');
const bundled = launcher.replace('#!/bin/sh\n', `#!/bin/sh\n${embedded}`);
await writeFile(path.join(output, 'install-transmission-web-ui.sh'), bundled, { mode: 0o755 });
await writeFile(
  path.join(output, 'install-transmission-web-ui.sh.sha256'),
  `${createHash('sha256').update(bundled).digest('hex')}  install-transmission-web-ui.sh\n`,
);
await cp(spkSourcePath, path.join(output, spkFileName));
await cp(spkShaSourcePath, path.join(output, `${spkFileName}.sha256`));
console.log(`Release ready: ${archive}`);
