#!/usr/bin/env node
import { buildBaseline, previousReleaseTag } from './lib/baseline.mjs';

const usage = `构建或复用基线版本安装器
用法：node scripts/build-baseline.mjs [--tag <x.y.z>]

  --tag <x.y.z>  指定基线发布 tag（默认自动取小于当前 package.json 版本的最大已合并 tag）
  --help         显示帮助
`;

function parseArgs(argv) {
  let tag;
  for (let i = 0; i < argv.length; i++) {
    const arg = argv[i];
    if (arg === '--help' || arg === '-h') {
      console.log(usage);
      process.exit(0);
    }
    if (arg === '--tag') {
      const value = argv[++i];
      if (!value || value.startsWith('-')) {
        throw new Error(`--tag 需要指定值\n${usage}`);
      }
      tag = value;
      continue;
    }
    if (arg.startsWith('--tag=')) {
      const value = arg.slice('--tag='.length);
      if (!value) {
        throw new Error(`--tag 需要指定值\n${usage}`);
      }
      tag = value;
      continue;
    }
    throw new Error(`未知参数：${arg}\n${usage}`);
  }
  return { tag };
}

try {
  const { tag: requestedTag } = parseArgs(process.argv.slice(2));
  const tag = requestedTag ?? previousReleaseTag();
  const result = buildBaseline(tag);
  console.log(`基线版本：${result.tag} (${result.commit})`);
  console.log(`缓存命中：${result.cached ? 'yes' : 'no'}`);
  console.log(`安装器路径：${result.installerPath}`);
  console.log(`SHA256：${result.sha256}`);
} catch (error) {
  const message = error instanceof Error ? error.message : String(error);
  console.error(`基线构建失败：${message}`);
  process.exitCode = 1;
}
