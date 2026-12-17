#!/usr/bin/env node
import {
  copyFileSync,
  existsSync,
  mkdirSync,
  readdirSync,
  readFileSync,
  rmSync,
  writeFileSync,
} from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const REPO_ROOT = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..');
const CASE_IDS = [
  'R1',
  'R2',
  'R3',
  'R4',
  'R5',
  'R6',
  'R7',
  'R8',
  'R9',
  'R10',
  'R11',
  'R12',
  'R13',
  'R14',
];
const PROTOCOL_COLUMNS = [
  { key: 'rpc', stepName: 'test:rpc', file: 'rpc-results.json' },
  { key: 'controls', stepName: 'test:controls', file: 'controls-results.json' },
  { key: 'match', stepName: 'test:match', file: 'match-results.json' },
  { key: 'settings', stepName: 'test:settings', file: 'settings-compatibility.json' },
  { key: 'download', stepName: 'test:download', file: 'download-results.json' },
];
const LOG_TAIL_LINES = 30;
const FORBIDDEN_SECRET_LITERALS = ['lab-only-password'];

const USAGE = `生成统一回归报告
用法：node scripts/regress-report.mjs [--version <x.y.z>]

从 artifacts/regression/<版本>/ 读取回归结果与证据，
生成 docs/validation-evidence/<版本>/REPORT.md 及关于页截图副本。
`;

function parseArgs(argv) {
  let version = null;
  let help = false;
  for (let i = 0; i < argv.length; i++) {
    const arg = argv[i];
    if (arg === '--help' || arg === '-h') {
      help = true;
      continue;
    }
    if (arg === '--version') {
      const value = argv[++i];
      if (!value || value.startsWith('--')) {
        throw new Error('--version 需要指定版本号');
      }
      version = value;
      continue;
    }
    if (arg.startsWith('--version=')) {
      const value = arg.slice('--version='.length);
      if (!value) throw new Error('--version 需要指定版本号');
      version = value;
      continue;
    }
    throw new Error(`未知参数：${arg}`);
  }
  return { version, help };
}

function readJsonIfExists(filePath) {
  if (!existsSync(filePath)) return null;
  return JSON.parse(readFileSync(filePath, 'utf8'));
}

function formatDuration(ms) {
  if (typeof ms !== 'number' || !Number.isFinite(ms)) return '-';
  if (ms < 1000) return `${Math.round(ms)}ms`;
  const totalSec = ms / 1000;
  if (totalSec < 60) return `${totalSec.toFixed(1)}s`;
  const mins = Math.floor(totalSec / 60);
  const secs = (totalSec % 60).toFixed(1);
  return `${mins}m${secs}s`;
}

function toRepoRelative(filePath) {
  if (!filePath) return '';
  if (!path.isAbsolute(filePath)) {
    return filePath.split(path.sep).join('/');
  }
  const rel = path.relative(REPO_ROOT, filePath);
  if (!rel.startsWith('..') && !path.isAbsolute(rel)) {
    return rel.split(path.sep).join('/');
  }
  return path.basename(filePath);
}

function escapeRegExp(value) {
  return value.replace(/[.*+?^${}()|[\]\\]/g, '\\$&');
}

function stripAnsi(text) {
  let out = '';
  for (let i = 0; i < text.length; i++) {
    if (text.charCodeAt(i) === 27 && text[i + 1] === '[') {
      let j = i + 2;
      while (
        j < text.length &&
        !((text[j] >= 'A' && text[j] <= 'Z') || (text[j] >= 'a' && text[j] <= 'z'))
      ) {
        j++;
      }
      i = j;
      continue;
    }
    out += text[i];
  }
  return out;
}

function sanitizeText(raw) {
  if (raw === null || raw === undefined) return '';
  let text = stripAnsi(String(raw));

  const secrets = [...FORBIDDEN_SECRET_LITERALS];
  if (process.env.TWUI_LAB_PASSWORD) {
    secrets.push(process.env.TWUI_LAB_PASSWORD);
  }
  if (process.env.TWUI_NAS_PASSWORD) {
    secrets.push(process.env.TWUI_NAS_PASSWORD);
  }
  for (const secret of secrets) {
    if (secret) {
      text = text.replace(new RegExp(escapeRegExp(secret), 'gi'), '[REDACTED]');
    }
  }

  text = text
    .replace(/(Authorization:\s*Basic\s+)[A-Za-z0-9+/=]+/gi, '$1[REDACTED]')
    .replace(/((?:TR_PASS|TWUI_LAB_PASSWORD|PASSWORD)\s*[=:]\s*)[^\s'",;]+/gi, '$1[REDACTED]')
    .replace(/([a-zA-Z0-9._-]+:)[^@\s/]+(@)/g, '$1[REDACTED]$2');

  const repoPrefix = `${REPO_ROOT}/`;
  text = text.split(repoPrefix).join('');
  text = text.split(REPO_ROOT).join('.');
  return text;
}

function mdCell(value) {
  return sanitizeText(value).replace(/\|/g, '\\|').replace(/\r?\n/g, ' ').trim();
}

function readLogTail(logRelPath, maxLines = LOG_TAIL_LINES) {
  if (!logRelPath) return null;
  const absPath = path.isAbsolute(logRelPath) ? logRelPath : path.join(REPO_ROOT, logRelPath);
  if (!existsSync(absPath)) return null;
  const content = readFileSync(absPath, 'utf8');
  const lines = content.replace(/\r\n/g, '\n').split('\n');
  while (lines.length > 0 && lines[lines.length - 1] === '') {
    lines.pop();
  }
  return sanitizeText(lines.slice(-maxLines).join('\n'));
}

function parseResizeAttachmentCount(attachment) {
  let rawJson = null;
  if (typeof attachment.body === 'string' && attachment.body.length > 0) {
    try {
      rawJson = Buffer.from(attachment.body, 'base64').toString('utf8');
      JSON.parse(rawJson);
    } catch {
      rawJson = attachment.body;
    }
  } else if (typeof attachment.path === 'string' && existsSync(attachment.path)) {
    rawJson = readFileSync(attachment.path, 'utf8');
  }
  if (!rawJson) return 0;
  try {
    const parsed = JSON.parse(rawJson);
    return Array.isArray(parsed) ? parsed.length : 1;
  } catch {
    return 1;
  }
}

function parseBrowserResults(browserJson, daemons) {
  const daemonByVersion = new Map(daemons.map((d) => [d.version, d]));
  const matrix = new Map();
  const failures = [];
  const unexpectedSkips = [];
  const resizeRecords = [];
  let totalResizeCount = 0;

  if (!browserJson || !Array.isArray(browserJson.suites)) {
    return {
      present: false,
      matrix,
      failures,
      unexpectedSkips,
      resizeRecords,
      totalResizeCount,
    };
  }

  function ensureEntry(version, browser) {
    const key = `${version}::${browser}`;
    if (!matrix.has(key)) {
      matrix.set(key, {
        version,
        browser,
        cases: {},
        r14Failed: false,
        executedCount: 0,
      });
    }
    return matrix.get(key);
  }

  function walkSuite(suite, currentVersion) {
    let version = currentVersion;
    const match = /^Transmission\s+(.+)$/.exec(String(suite.title ?? '').trim());
    if (match) {
      version = match[1].trim();
    }

    if (Array.isArray(suite.specs) && version) {
      for (const spec of suite.specs) {
        const caseMatch = /^(R\d+)\b/.exec(String(spec.title ?? '').trim());
        const caseId = caseMatch ? caseMatch[1] : null;
        if (!caseId || !Array.isArray(spec.tests)) continue;

        for (const testItem of spec.tests) {
          const browser = testItem.projectName || 'chromium';
          const entry = ensureEntry(version, browser);
          const daemon = daemonByVersion.get(version);
          const results = Array.isArray(testItem.results) ? testItem.results : [];
          const lastResult = results[results.length - 1] ?? null;

          // Collect resize-observer-notifications attachments across all attempts
          for (const res of results) {
            if (!Array.isArray(res.attachments)) continue;
            for (const att of res.attachments) {
              if (att.name && att.name.includes('resize-observer-notifications')) {
                const count = parseResizeAttachmentCount(att);
                if (count > 0) {
                  totalResizeCount += count;
                  resizeRecords.push({
                    version,
                    browser,
                    caseId,
                    title: spec.title,
                    count,
                  });
                }
              }
            }
          }

          const skipAnnotation = (testItem.annotations ?? []).find((a) => a.type === 'skip');
          const status = testItem.status;

          if (status === 'skipped' || lastResult?.status === 'skipped') {
            const skipReason = skipAnnotation?.description || '已跳过';
            if (caseId === 'R1' && daemon && daemon.authPort === null) {
              entry.cases[caseId] = { symbol: '不适用', detail: '无认证实例' };
            } else {
              entry.cases[caseId] = {
                symbol: `跳过（${sanitizeText(skipReason)}）`,
                detail: skipReason,
              };
              unexpectedSkips.push({
                stage: 'S2',
                name: `${version} / ${browser} / ${spec.title}`,
                reason: sanitizeText(skipReason),
              });
            }
            continue;
          }

          entry.executedCount++;
          const passed = status === 'expected' || status === 'flaky';
          if (passed) {
            entry.cases[caseId] = { symbol: '✓', detail: '' };
            continue;
          }

          // Failed test
          entry.cases[caseId] = { symbol: '✗', detail: lastResult?.status || status || 'failed' };
          const errorMessages = [];
          if (Array.isArray(lastResult?.errors)) {
            for (const err of lastResult.errors) {
              if (err?.message) errorMessages.push(err.message);
              else if (err?.stack) errorMessages.push(err.stack);
            }
          } else if (lastResult?.error?.message) {
            errorMessages.push(lastResult.error.message);
          }
          const combinedErr = sanitizeText(errorMessages.join('\n'));
          if (/R14:|pageerror|非 127\.0\.0\.1/.test(combinedErr)) {
            entry.r14Failed = true;
          }

          const traces = [];
          for (const res of results) {
            for (const att of res.attachments ?? []) {
              if (att.name === 'trace' && att.path) {
                traces.push(toRepoRelative(att.path));
              }
            }
          }

          failures.push({
            version,
            browser,
            caseId,
            title: spec.title,
            error: combinedErr || `测试失败（status=${lastResult?.status ?? status}）`,
            traces,
          });
        }
      }
    }

    if (Array.isArray(suite.suites)) {
      for (const child of suite.suites) {
        walkSuite(child, version);
      }
    }
  }

  for (const suite of browserJson.suites) {
    walkSuite(suite, null);
  }

  for (const entry of matrix.values()) {
    if (entry.executedCount === 0) {
      entry.cases.R14 = { symbol: '未执行', detail: '' };
    } else if (entry.r14Failed) {
      entry.cases.R14 = { symbol: '✗', detail: '存在页面错误或外部请求' };
    } else {
      entry.cases.R14 = { symbol: '✓', detail: '' };
    }
  }

  return {
    present: true,
    matrix,
    failures,
    unexpectedSkips,
    resizeRecords,
    totalResizeCount,
  };
}

function evaluateProtocolCell(col, daemon, protocolDir, stepMap) {
  const step = stepMap.get(`S1:${col.stepName}`);
  if (!step) return '未执行';
  if (step.status === 'skipped') {
    return step.reason ? `跳过（${sanitizeText(step.reason)}）` : '跳过';
  }

  const data = readJsonIfExists(path.join(protocolDir, col.file));
  if (!data || !Array.isArray(data.results)) {
    return step.status === 'pass' ? '✓' : '✗';
  }

  const matches = data.results.filter((item) => {
    const ver = String(item?.version ?? '');
    return ver === daemon.version || ver.startsWith(`${daemon.version} `);
  });

  if (matches.length === 0) {
    return step.status === 'pass' ? '未记录' : '✗';
  }

  if (col.key === 'settings') {
    const allOk = matches.every((item) => item.readbackMatched === true);
    return allOk && step.status === 'pass' ? '✓' : '✗';
  }

  if (col.key === 'rpc' && daemon.authPort !== null) {
    const hasMain = matches.some((item) => !item.authentication && item.result === 'passed');
    const hasAuth = matches.some(
      (item) => Boolean(item.authentication) && item.result === 'passed',
    );
    return hasMain && hasAuth && step.status === 'pass' ? '✓' : '✗';
  }

  const allPassed = matches.every((item) => item.result === 'passed');
  return allPassed && step.status === 'pass' ? '✓' : '✗';
}

function copyAboutScreenshots(browserDir, screenshotsDir, daemons) {
  rmSync(screenshotsDir, { recursive: true, force: true });
  mkdirSync(screenshotsDir, { recursive: true });

  const copied = [];
  if (!existsSync(browserDir)) return copied;

  const expectedOrder = daemons.map((d) => ({
    version: d.version,
    fileName: `about-${d.version}-chromium.png`,
  }));

  for (const item of expectedOrder) {
    const src = path.join(browserDir, item.fileName);
    if (existsSync(src)) {
      const dst = path.join(screenshotsDir, item.fileName);
      copyFileSync(src, dst);
      copied.push({
        version: item.version,
        relPath: `screenshots/${item.fileName}`,
      });
    }
  }

  // Also check if any other chromium about screenshot exists beyond matrix order
  const seen = new Set(copied.map((c) => path.basename(c.relPath)));
  for (const name of readdirSync(browserDir).sort()) {
    const match = /^about-(.+)-chromium\.png$/.exec(name);
    if (match && !seen.has(name)) {
      copyFileSync(path.join(browserDir, name), path.join(screenshotsDir, name));
      copied.push({
        version: match[1],
        relPath: `screenshots/${name}`,
      });
    }
  }

  return copied;
}

function copyNasAboutScreenshot(runDir, screenshotsDir, nasAcceptance) {
  if (!nasAcceptance) return null;
  const src = path.join(runDir, 'nas-about.png');
  if (!existsSync(src)) return null;
  mkdirSync(screenshotsDir, { recursive: true });
  copyFileSync(src, path.join(screenshotsDir, 'nas-about.png'));
  return 'screenshots/nas-about.png';
}

function renderNasAcceptanceSection(nasAcceptance, nasAboutScreenshot) {
  if (!nasAcceptance) {
    return ['待执行（npm run accept:nas）'];
  }

  const lines = [];
  if (nasAcceptance.simulated === true) {
    lines.push('> **说明**：本节来自本机 lab 模拟（`accept-nas-selftest`），非 NAS 实机。');
    lines.push('');
  }

  const overall =
    nasAcceptance.overall ??
    (nasAcceptance.ok === true ? 'PASS' : nasAcceptance.ok === false ? 'FAIL' : 'UNKNOWN');
  const checks = Array.isArray(nasAcceptance.checks) ? nasAcceptance.checks : [];
  const passedCount = checks.filter((c) => c.passed === true || c.status === 'PASS').length;
  const intercepted = Array.isArray(nasAcceptance.intercepted) ? nasAcceptance.intercepted : [];
  const daemonVersion = nasAcceptance.daemon?.version ?? nasAcceptance.transmissionVersion;
  const rpcVersion = nasAcceptance.daemon?.rpcVersion ?? nasAcceptance.rpcVersion;
  const sessionUnchanged =
    nasAcceptance.sessionUnchanged !== undefined
      ? nasAcceptance.sessionUnchanged
      : nasAcceptance.settingsUnchanged;
  const cleanupRemoved =
    nasAcceptance.cleanup?.removed !== undefined
      ? nasAcceptance.cleanup.removed
      : nasAcceptance.cleanupVerified;

  lines.push(`- 验收结论：**${sanitizeText(overall)}**`);
  if (nasAcceptance.startedAt || nasAcceptance.finishedAt || nasAcceptance.at) {
    const timeText =
      nasAcceptance.startedAt && nasAcceptance.finishedAt
        ? `${sanitizeText(nasAcceptance.startedAt)} ～ ${sanitizeText(nasAcceptance.finishedAt)}`
        : sanitizeText(nasAcceptance.finishedAt ?? nasAcceptance.startedAt ?? nasAcceptance.at);
    lines.push(`- 验收时间：${timeText}`);
  }
  if (nasAcceptance.uiVersion || nasAcceptance.expectVersion) {
    lines.push(
      `- 界面版本：\`${sanitizeText(nasAcceptance.uiVersion ?? nasAcceptance.expectVersion)}\``,
    );
  }
  if (daemonVersion || rpcVersion !== undefined) {
    lines.push(
      `- Transmission / RPC：${sanitizeText(daemonVersion || '-')} / RPC ${sanitizeText(rpcVersion ?? '-')}`,
    );
  }
  if (checks.length > 0) {
    lines.push(`- 检查项通过情况：${passedCount} / ${checks.length} 通过`);
  }
  lines.push(`- 拦截记录数：${intercepted.length} 条`);
  if (sessionUnchanged !== undefined) {
    lines.push(`- 设置前后不变：${sessionUnchanged ? '是' : '否'}`);
  }
  if (cleanupRemoved !== undefined) {
    lines.push(`- 临时任务清理结果：${cleanupRemoved ? '已清理（确认不存在）' : '清理失败'}`);
  }
  if (typeof nasAcceptance.counts?.torrents === 'number') {
    lines.push(`- 目标已有任务数：${nasAcceptance.counts.torrents}`);
  }
  if (nasAcceptance.helper?.message) {
    const tag = String(nasAcceptance.helper.status || 'info').toUpperCase();
    lines.push(
      `- 旁路服务探测：[${sanitizeText(tag)}] ${sanitizeText(nasAcceptance.helper.message)}`,
    );
  }

  if (nasAcceptance.cleanup && cleanupRemoved === false) {
    lines.push('');
    lines.push(
      `> **清理失败提醒**：请手工删除临时测试任务并勾选删除本地数据。任务名：\`${mdCell(nasAcceptance.cleanup.name || '-')}\`，哈希：\`${mdCell(nasAcceptance.cleanup.hash || '-')}\`${nasAcceptance.cleanup.manualRemoval ? `。${mdCell(nasAcceptance.cleanup.manualRemoval)}` : ''}。`,
    );
  }

  if (intercepted.length > 0) {
    lines.push('');
    lines.push('### 拦截到的违规 RPC 请求');
    lines.push('');
    lines.push('| 方法 | 拦截原因 |');
    lines.push('| --- | --- |');
    for (const item of intercepted) {
      lines.push(`| \`${mdCell(item.method ?? 'unknown')}\` | ${mdCell(item.reason ?? '-')} |`);
    }
  }

  if (checks.length > 0) {
    lines.push('');
    lines.push('| 检查项 | 结果 | 说明 |');
    lines.push('| --- | --- | --- |');
    for (const check of checks) {
      const name = mdCell(check.name ?? check.id ?? '-');
      const status =
        check.status ?? (check.passed === true ? 'PASS' : check.passed === false ? 'FAIL' : '-');
      const detail = mdCell(check.detail ?? check.reason ?? '');
      lines.push(`| ${name} | ${mdCell(status)} | ${detail} |`);
    }
  }

  if (nasAboutScreenshot) {
    lines.push('');
    lines.push(`- 关于页截图：![NAS 关于页](${nasAboutScreenshot})`);
  }

  return lines;
}

function parseHelperE2eResults(e2eJson) {
  if (!e2eJson || !Array.isArray(e2eJson.suites)) {
    return { present: false, tests: [], passed: 0, failed: 0, skipped: 0 };
  }
  const tests = [];
  function walk(suite, prefix) {
    const title = String(suite.title ?? '').trim();
    const nextPrefix = title && !title.endsWith('.spec.ts') ? [...prefix, title] : prefix;
    if (Array.isArray(suite.specs)) {
      for (const spec of suite.specs) {
        const specTitle = [...nextPrefix, String(spec.title ?? '').trim()]
          .filter(Boolean)
          .join(' › ');
        for (const t of spec.tests ?? []) {
          const results = Array.isArray(t.results) ? t.results : [];
          const last = results[results.length - 1] ?? null;
          const durationMs = results.reduce((sum, r) => sum + (Number(r?.duration) || 0), 0);
          let status = 'FAIL';
          if (t.status === 'skipped' || last?.status === 'skipped') {
            status = 'SKIP';
          } else if (t.status === 'expected' || t.status === 'flaky') {
            status = 'PASS';
          }
          tests.push({
            title: specTitle,
            status,
            durationMs,
          });
        }
      }
    }
    if (Array.isArray(suite.suites)) {
      for (const child of suite.suites) {
        walk(child, nextPrefix);
      }
    }
  }
  for (const suite of e2eJson.suites) {
    walk(suite, []);
  }
  return {
    present: true,
    tests,
    passed: tests.filter((t) => t.status === 'PASS').length,
    failed: tests.filter((t) => t.status === 'FAIL').length,
    skipped: tests.filter((t) => t.status === 'SKIP').length,
  };
}

function formatStepSummaryStatus(step) {
  if (!step) return '未运行';
  if (step.status === 'pass') return 'PASS';
  if (step.status === 'fail') return 'FAIL';
  if (step.status === 'skipped') {
    return step.reason ? `SKIP（${mdCell(step.reason)}）` : 'SKIP';
  }
  return mdCell(String(step.status));
}

function renderHelperSection({ results, stepMap, helperLabResults, helperE2eParsed }) {
  const lines = [];
  const goStep = stepMap.get('S0:helper:go');
  const spkStep = stepMap.get('S0:spk:test');
  const labStep = stepMap.get('HELPER:helper:lab');
  const helperMeta = results.helper ?? null;
  const helperPkg = results.package?.helper ?? null;

  if (
    !goStep &&
    !spkStep &&
    !labStep &&
    !helperMeta &&
    !helperLabResults &&
    !helperE2eParsed.present
  ) {
    lines.push('未运行');
    return lines;
  }

  lines.push('### 6.1 旁路服务测试概览');
  lines.push('');
  lines.push('| 项目 | 结果 | 耗时 | 日志 |');
  lines.push('| --- | --- | --- | --- |');
  for (const [label, step] of [
    ['Go 单元测试与静态检查（`S0/helper:go`）', goStep],
    ['SPK 打包与生命周期脚本测试（`S0/spk:test`）', spkStep],
    ['Helper Lab 集成与浏览器 E2E（`HELPER/helper:lab`）', labStep],
  ]) {
    const statusText = formatStepSummaryStatus(step);
    const dur = step ? formatDuration(step.durationMs) : '-';
    const logCell = step?.log ? `\`${mdCell(step.log)}\`` : '-';
    lines.push(`| ${label} | ${statusText} | ${dur} | ${logCell} |`);
  }
  lines.push('');

  if (helperMeta?.substeps) {
    const s = helperMeta.substeps;
    const fmt = (v) => (v ? String(v).toUpperCase() : '未运行');
    lines.push(
      `- \`helper:lab\` 子步骤：\`lab:helper:up\`=${fmt(s.up)}，\`test:helper:lab\`=${fmt(s.lab)}，\`test:e2e:helper\`=${fmt(s.e2e)}，\`lab:helper:down\`=${fmt(s.down)}`,
    );
  }
  if (helperPkg) {
    lines.push(
      `- 套件元数据：\`${mdCell(helperPkg.package)}\` v${mdCell(helperPkg.version)}（API v${mdCell(helperPkg.api)}，${mdCell(helperPkg.arch)}，${mdCell(helperPkg.os_min)}），产物 \`${mdCell(helperPkg.file)}\``,
    );
  }
  if (helperMeta?.substeps || helperPkg) {
    lines.push('');
  }

  lines.push('### 6.2 Helper Lab 检查项（11 项）');
  lines.push('');
  if (
    !helperLabResults ||
    !Array.isArray(helperLabResults.checks) ||
    helperLabResults.checks.length === 0
  ) {
    lines.push('未运行');
    lines.push('');
  } else {
    const hInfo = helperLabResults.helper
      ? `${helperLabResults.helper.service} ${helperLabResults.helper.version} (API v${helperLabResults.helper.api})`
      : 'unknown';
    const uidText = helperLabResults.uid
      ? `daemon=${helperLabResults.uid.daemon}, helper=${helperLabResults.uid.helper}`
      : 'unknown';
    const rootsText =
      Array.isArray(helperLabResults.roots) && helperLabResults.roots.length > 0
        ? helperLabResults.roots
            .map(
              (r) =>
                `\`${mdCell(r.path)}\` (${mdCell(r.fs_type || 'unknown')}, ok=${Boolean(r.ok)})`,
            )
            .join('；')
        : 'unknown';
    const sum = helperLabResults.summary ?? {
      total: helperLabResults.checks.length,
      pass: helperLabResults.checks.filter((c) => c.status === 'PASS').length,
      fail: helperLabResults.checks.filter((c) => c.status === 'FAIL').length,
      info: helperLabResults.checks.filter((c) => c.status === 'INFO').length,
    };
    lines.push(`- Helper 版本：${mdCell(hInfo)} · 进程 UID/GID：${mdCell(uidText)}`);
    lines.push(`- 根目录文件系统：${rootsText}`);
    lines.push(
      `- 汇总：${sum.pass} PASS / ${sum.fail} FAIL / ${sum.info} INFO（共 ${sum.total} 项）`,
    );
    lines.push('');
    lines.push('| # | 检查项 | 结果 | 详情 |');
    lines.push('| --- | --- | --- | --- |');
    helperLabResults.checks.forEach((c, idx) => {
      lines.push(
        `| ${idx + 1} | ${mdCell(c.name)} | **${mdCell(c.status)}** | ${mdCell(c.detail || '')} |`,
      );
    });
    lines.push('');
  }

  lines.push('### 6.3 RPC 延迟与原生对照数据');
  lines.push('');
  const hLat = helperLabResults?.latency?.helper ?? null;
  const nLat = helperLabResults?.latency?.native ?? null;
  if (!hLat && !nLat) {
    lines.push('未运行');
    lines.push('');
  } else {
    lines.push(
      '| 组别 | 数据量与设置 | 采样数 | 错误数 | Median (ms) | P95 (ms) | Max (ms) | 总耗时 (ms) | 判定 |',
    );
    lines.push('| --- | --- | ---: | ---: | ---: | ---: | ---: | ---: | --- |');
    if (hLat) {
      const verdict = hLat.maxMs < 2000 && hLat.errors === 0 ? 'PASS (< 2000 ms)' : 'FAIL';
      lines.push(
        `| 后台迁移（helper, V07） | ${hLat.sizeMib ?? 151} MiB（多文件 91 MiB + 单文件 60 MiB），\`limit_mbps=30\`，\`verify=true\` | ${hLat.samples} | ${hLat.errors} | ${hLat.medianMs} | ${hLat.p95Ms} | ${hLat.maxMs} | ${hLat.totalMs ?? '-'} | ${verdict} |`,
      );
    }
    if (nLat) {
      lines.push(
        `| 原生移动（\`move:true\`） | ${nLat.sizeMib ?? helperLabResults?.nativeMib ?? 120} MiB 单文件至 tmpfs（\`/srv/twui-b\`） | ${nLat.samples} | ${nLat.errors} | ${nLat.medianMs} | ${nLat.p95Ms} | ${nLat.maxMs} | ${nLat.totalMs ?? '-'} | 仅记录数据（不判 FAIL） |`,
      );
    }
    lines.push('');
  }

  lines.push('### 6.4 Helper 浏览器 E2E（`test:e2e:helper`）');
  lines.push('');
  if (!helperE2eParsed.present) {
    if (helperMeta?.substeps?.e2e && helperMeta.substeps.e2e !== 'skipped') {
      lines.push(
        `结果：**${String(helperMeta.substeps.e2e).toUpperCase()}**（未找到 JSON 明细文件）`,
      );
    } else {
      lines.push('未运行');
    }
    lines.push('');
  } else {
    lines.push(
      `- 汇总：${helperE2eParsed.passed} PASS / ${helperE2eParsed.failed} FAIL / ${helperE2eParsed.skipped} SKIP（共 ${helperE2eParsed.tests.length} 项）`,
    );
    lines.push('');
    lines.push('| 用例 | 结果 | 耗时 |');
    lines.push('| --- | --- | --- |');
    for (const t of helperE2eParsed.tests) {
      const sym = t.status === 'PASS' ? '✓' : t.status === 'FAIL' ? '✗' : '跳过';
      lines.push(`| ${mdCell(t.title)} | ${sym} | ${formatDuration(t.durationMs)} |`);
    }
    lines.push('');
  }

  return lines;
}

function buildReport({
  results,
  browserParsed,
  protocolDir,
  helperLabResults,
  helperE2eParsed,
  nasSimulation,
  nasAcceptance,
  nasAboutScreenshot,
  screenshots,
}) {
  const version = results.version;
  const daemons = results.matrix?.daemons ?? [];
  const browsers = results.browserSelection?.browsers ?? ['chromium'];
  const steps = results.steps ?? [];
  const stepMap = new Map(steps.map((s) => [`${s.stage}:${s.name}`, s]));
  const failedSteps = steps.filter((s) => s.status === 'fail');
  const overall = results.overall === 'PASS' && failedSteps.length === 0 ? 'PASS' : 'FAIL';

  const lines = [];

  // 1. 抬头
  lines.push(`# 统一回归验证报告 v${sanitizeText(version)}`);
  lines.push('');
  lines.push('## 1. 抬头');
  lines.push('');
  lines.push('| 项目 | 内容 |');
  lines.push('| --- | --- |');
  lines.push(`| 版本 | \`${mdCell(version)}\` |`);
  lines.push(`| Commit | \`${mdCell(results.commit || 'unknown')}\` |`);
  lines.push(`| 构建 ID | \`${mdCell(results.buildId || '未生成')}\` |`);
  lines.push(`| 日期 | ${mdCell(results.finishedAt || results.startedAt || '-')} |`);
  lines.push(
    `| 回归矩阵 | ${mdCell(results.matrix?.mode || 'default')}（${daemons.map((d) => d.version).join(', ') || '-'}） |`,
  );
  lines.push(
    `| 浏览器选择 | ${mdCell(browsers.join(', '))}（mock e2e：${results.browserSelection?.mockE2e ? '运行' : '不运行'}） |`,
  );
  lines.push(`| 浏览器选择原因 | ${mdCell(results.browserSelection?.reason || '-')} |`);
  lines.push(`| 包类型 | ${mdCell(results.packageType || '候选包')} |`);
  lines.push(`| 总耗时 | ${formatDuration(results.durationMs)} |`);
  lines.push(`| **总结论** | **${overall}** |`);
  lines.push('');

  if (overall !== 'PASS') {
    const failedNames = failedSteps.map((s) => `${s.stage}/${s.name}`).join('、');
    lines.push(
      `> **总结论为 FAIL：本次的包不得发布。** 失败步骤：${mdCell(failedNames || '未知')}。`,
    );
    lines.push('');
  } else if (results.packageType !== '发行包') {
    lines.push(
      `> 当前为**候选包**自查结果（工作区可能含未提交改动），不得直接发布；正式发布请在提交后执行 \`npm run regress -- --version ${sanitizeText(version)} --release\`。`,
    );
    lines.push('');
  }

  // 2. 阶段总表
  lines.push('## 2. 阶段总表');
  lines.push('');
  lines.push('| 阶段 | 项目 | 结果 | 重试 | 耗时 | 日志 |');
  lines.push('| --- | --- | --- | --- | --- | --- |');
  for (const step of steps) {
    const statusLabel =
      step.status === 'pass'
        ? 'PASS'
        : step.status === 'fail'
          ? 'FAIL'
          : step.reason
            ? `SKIP（${mdCell(step.reason)}）`
            : 'SKIP';
    const retryCell =
      step.retries > 0 ? `${step.retries} 次（${mdCell(step.retryReason || '')}）` : '0';
    const logCell = step.log ? `\`${mdCell(step.log)}\`` : '-';
    lines.push(
      `| ${mdCell(step.stage)} | ${mdCell(step.name)} | ${statusLabel} | ${retryCell} | ${formatDuration(step.durationMs)} | ${logCell} |`,
    );
  }
  lines.push('');

  if (nasSimulation && Array.isArray(nasSimulation.steps) && nasSimulation.steps.length > 0) {
    const passedCount = nasSimulation.steps.filter((s) => s.passed).length;
    lines.push(
      `NAS 复刻模拟（\`nas-simulation.json\`）：${nasSimulation.ok ? 'PASS' : 'FAIL'}（${passedCount}/${nasSimulation.steps.length} 子步骤通过；套件升级路径 \`${mdCell(results.matrix?.synocommunity?.previous || '-')}\` → \`${mdCell(results.matrix?.synocommunity?.current || '-')}\`）。`,
    );
    lines.push('');
  }

  // 3. 版本 × 用例矩阵
  lines.push('## 3. 版本 × 用例矩阵');
  lines.push('');
  lines.push('### 3.1 协议回归（S1）');
  lines.push('');
  lines.push('| Transmission 版本 | rpc | controls | match | settings | download |');
  lines.push('| --- | --- | --- | --- | --- | --- |');
  for (const daemon of daemons) {
    const cells = PROTOCOL_COLUMNS.map((col) =>
      mdCell(evaluateProtocolCell(col, daemon, protocolDir, stepMap)),
    );
    lines.push(`| ${mdCell(daemon.version)} | ${cells.join(' | ')} |`);
  }
  lines.push('');

  lines.push('### 3.2 浏览器功能回归（S2，R1–R14）');
  lines.push('');
  const s2FuncStep = stepMap.get('S2:browser:functional');
  lines.push(`| Transmission 版本 | 浏览器 | ${CASE_IDS.join(' | ')} |`);
  lines.push(`| --- | --- | ${CASE_IDS.map(() => '---').join(' | ')} |`);
  for (const daemon of daemons) {
    for (const browser of browsers) {
      const entry = browserParsed.matrix.get(`${daemon.version}::${browser}`);
      const cells = CASE_IDS.map((caseId) => {
        if (entry?.cases[caseId]) {
          return mdCell(entry.cases[caseId].symbol);
        }
        if (s2FuncStep?.status === 'skipped') {
          return s2FuncStep.reason ? `跳过（${mdCell(s2FuncStep.reason)}）` : '跳过';
        }
        if (!browserParsed.present) {
          return '未执行';
        }
        if (caseId === 'R1' && daemon.authPort === null) {
          return '不适用';
        }
        return '未执行';
      });
      lines.push(`| ${mdCell(daemon.version)} | ${mdCell(browser)} | ${cells.join(' | ')} |`);
    }
  }
  lines.push('');

  if (screenshots.length > 0) {
    lines.push('### 3.3 关于页截图（Chromium）');
    lines.push('');
    for (const shot of screenshots) {
      lines.push(
        `- Transmission ${mdCell(shot.version)}：![Transmission ${mdCell(shot.version)} 关于页](${shot.relPath})`,
      );
    }
    lines.push('');
  }

  // 4. 失败详情
  lines.push('## 4. 失败详情');
  lines.push('');
  const nasFailedSteps =
    nasSimulation && Array.isArray(nasSimulation.steps)
      ? nasSimulation.steps.filter((s) => !s.passed)
      : [];

  if (
    failedSteps.length === 0 &&
    browserParsed.failures.length === 0 &&
    nasFailedSteps.length === 0
  ) {
    lines.push('无失败项。');
    lines.push('');
  } else {
    for (const step of failedSteps) {
      lines.push(`### ${mdCell(step.stage)} / ${mdCell(step.name)}`);
      lines.push('');
      if (step.reason) {
        lines.push(`- 失败原因：${mdCell(step.reason)}`);
      }
      lines.push(`- 日志路径：${step.log ? `\`${mdCell(step.log)}\`` : '无'}`);
      const tail = readLogTail(step.log, LOG_TAIL_LINES);
      if (tail) {
        lines.push(`- 日志末尾（最多 ${LOG_TAIL_LINES} 行）：`);
        lines.push('');
        lines.push('```text');
        lines.push(tail);
        lines.push('```');
      }
      lines.push('');
    }

    if (browserParsed.failures.length > 0) {
      lines.push('### 浏览器失败用例明细');
      lines.push('');
      for (const fail of browserParsed.failures) {
        lines.push(
          `- **Transmission ${mdCell(fail.version)} / ${mdCell(fail.browser)} / ${mdCell(fail.title)}**`,
        );
        if (fail.traces.length > 0) {
          lines.push(`  - Trace：${fail.traces.map((t) => `\`${mdCell(t)}\``).join(', ')}`);
        }
        const errExcerpt = fail.error.split('\n').slice(0, LOG_TAIL_LINES).join('\n');
        lines.push('');
        lines.push('```text');
        lines.push(errExcerpt);
        lines.push('```');
        lines.push('');
      }
    }

    if (nasFailedSteps.length > 0) {
      lines.push('### NAS 复刻模拟失败子步骤');
      lines.push('');
      for (const sub of nasFailedSteps) {
        lines.push(`- \`${mdCell(sub.id)}\` ${mdCell(sub.name)}：FAIL`);
      }
      lines.push('');
    }
  }

  // 5. 未执行项、基础设施重试与运行观察
  lines.push('## 5. 未执行项、基础设施重试与运行观察');
  lines.push('');

  lines.push('### 5.1 未执行项及原因');
  lines.push('');
  const allUnexecuted = [...(results.unexecuted ?? []), ...browserParsed.unexpectedSkips];
  if (allUnexecuted.length === 0) {
    lines.push('无未执行项。');
  } else {
    lines.push('| 阶段 | 项目 | 原因 |');
    lines.push('| --- | --- | --- |');
    for (const item of allUnexecuted) {
      lines.push(`| ${mdCell(item.stage)} | ${mdCell(item.name)} | ${mdCell(item.reason)} |`);
    }
  }
  lines.push('');

  lines.push('### 5.2 基础设施重试记录');
  lines.push('');
  const infraRetries = results.infraRetries ?? [];
  if (infraRetries.length === 0) {
    lines.push('无基础设施重试。');
  } else {
    lines.push('| 阶段 | 项目 | 重试次数 | 匹配原因 | 最终结果 |');
    lines.push('| --- | --- | --- | --- | --- |');
    for (const item of infraRetries) {
      lines.push(
        `| ${mdCell(item.stage)} | ${mdCell(item.name)} | ${item.retries} | ${mdCell(item.reason || '-')} | ${mdCell((item.finalStatus || '-').toUpperCase())} |`,
      );
    }
  }
  lines.push('');

  lines.push('### 5.3 浏览器 ResizeObserver 通知统计');
  lines.push('');
  if (!browserParsed.present) {
    lines.push('浏览器功能回归未产出结果文件，无统计数据。');
  } else if (browserParsed.totalResizeCount === 0) {
    lines.push('`resize-observer-notifications` 附加记录：共 **0** 次。');
  } else {
    lines.push(
      `\`resize-observer-notifications\` 附加记录：共 **${browserParsed.totalResizeCount}** 次（涉及 ${browserParsed.resizeRecords.length} 个用例）：`,
    );
    lines.push('');
    lines.push('| Transmission 版本 | 浏览器 | 用例 | 次数 |');
    lines.push('| --- | --- | --- | --- |');
    for (const rec of browserParsed.resizeRecords) {
      lines.push(
        `| ${mdCell(rec.version)} | ${mdCell(rec.browser)} | ${mdCell(rec.title)} | ${rec.count} |`,
      );
    }
  }
  lines.push('');

  // 6. 旁路服务
  lines.push('## 6. 旁路服务');
  lines.push('');
  lines.push(
    ...renderHelperSection({
      results,
      stepMap,
      helperLabResults,
      helperE2eParsed,
    }),
  );

  // 7. 包
  lines.push('## 7. 包');
  lines.push('');
  const pkgMeta = results.package;
  if (!pkgMeta) {
    lines.push(`- 包类型：${mdCell(results.packageType || '候选包')}`);
    lines.push('- 状态：未生成包（前序阶段失败）');
  } else {
    lines.push(`- 包类型：**${mdCell(pkgMeta.type || results.packageType || '候选包')}**`);
    lines.push(
      `- 安装器：\`${mdCell(pkgMeta.installer?.file || 'install-transmission-web-ui.sh')}\` — SHA256 \`${mdCell(pkgMeta.installer?.sha256 || '-')}\``,
    );
    lines.push(
      `- 归档包：\`${mdCell(pkgMeta.archive?.file || `transmission-web-ui-${version}.tar.gz`)}\` — SHA256 \`${mdCell(pkgMeta.archive?.sha256 || '-')}\``,
    );
    if (pkgMeta.helper) {
      lines.push(
        `- 旁路服务 SPK：\`${mdCell(pkgMeta.helper.file)}\`（${mdCell(pkgMeta.helper.package || 'twui-helper')} v${mdCell(pkgMeta.helper.version || '-')} / API v${mdCell(pkgMeta.helper.api ?? '-')} / ${mdCell(pkgMeta.helper.arch || '-')}） — SHA256 \`${mdCell(pkgMeta.helper.sha256 || '-')}\``,
      );
    }
    lines.push(
      `- 校验结果：\`manifest.json\` 版本 \`${mdCell(pkgMeta.manifestVersion || '-')}\`，\`diagnostics-manifest.json\` commit \`${mdCell(pkgMeta.diagnosticsCommit || '-')}\``,
    );
    if (overall !== 'PASS') {
      lines.push('- 发布限制：**本次的包不得发布**（回归结论为 FAIL）。');
    } else if ((pkgMeta.type || results.packageType) !== '发行包') {
      lines.push('- 发布限制：当前为候选包，仅供自查，不得发布。');
    }
  }
  lines.push('');

  // 8. NAS 实机验收
  lines.push('## 8. NAS 实机验收');
  lines.push('');
  lines.push(...renderNasAcceptanceSection(nasAcceptance, nasAboutScreenshot));
  lines.push('');

  return lines.join('\n');
}

function assertNoSecrets(reportText) {
  const forbidden = [...FORBIDDEN_SECRET_LITERALS];
  if (process.env.TWUI_LAB_PASSWORD) {
    forbidden.push(process.env.TWUI_LAB_PASSWORD);
  }
  if (process.env.TWUI_NAS_PASSWORD) {
    forbidden.push(process.env.TWUI_NAS_PASSWORD);
  }
  for (const secret of forbidden) {
    if (secret && reportText.toLowerCase().includes(secret.toLowerCase())) {
      throw new Error(`安全校验失败：生成的报告包含敏感凭据（已拒绝写入）`);
    }
  }
}

function main() {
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

  const runDir = path.join(REPO_ROOT, 'artifacts', 'regression', version);
  const resultsPath = path.join(runDir, 'results.json');
  const results = readJsonIfExists(resultsPath);
  if (!results) {
    console.error(`找不到回归汇总文件：${toRepoRelative(resultsPath)}`);
    process.exit(1);
  }

  const browserDir = path.join(runDir, 'browser');
  const protocolDir = path.join(runDir, 'protocol');
  const helperDir = path.join(runDir, 'helper');
  const browserJson = readJsonIfExists(path.join(browserDir, 'browser-results.json'));
  const helperLabResults =
    readJsonIfExists(path.join(helperDir, 'helper-lab-results.json')) ??
    (results.helper
      ? readJsonIfExists(path.join(REPO_ROOT, '.lab', 'helper-lab', 'results.json'))
      : null);
  const helperE2eJson = readJsonIfExists(path.join(helperDir, 'helper-e2e-results.json'));
  const helperE2eParsed = parseHelperE2eResults(helperE2eJson);
  const nasSimulation = readJsonIfExists(
    path.join(runDir, 'nas-simulation', 'nas-simulation.json'),
  );
  const nasAcceptance = readJsonIfExists(path.join(runDir, 'nas-acceptance.json'));

  const evidenceDir = path.join(REPO_ROOT, 'docs', 'validation-evidence', version);
  const screenshotsDir = path.join(evidenceDir, 'screenshots');
  mkdirSync(evidenceDir, { recursive: true });

  const daemons = results.matrix?.daemons ?? [];
  const screenshots = copyAboutScreenshots(browserDir, screenshotsDir, daemons);
  const nasAboutScreenshot = copyNasAboutScreenshot(runDir, screenshotsDir, nasAcceptance);
  const browserParsed = parseBrowserResults(browserJson, daemons);

  const reportText = buildReport({
    results,
    browserParsed,
    protocolDir,
    helperLabResults,
    helperE2eParsed,
    nasSimulation,
    nasAcceptance,
    nasAboutScreenshot,
    screenshots,
  });

  assertNoSecrets(reportText);

  const reportPath = path.join(evidenceDir, 'REPORT.md');
  writeFileSync(reportPath, reportText, 'utf8');
  console.log(`已生成回归报告：${toRepoRelative(reportPath)}`);
  if (screenshots.length > 0) {
    console.log(`已复制关于页截图（${screenshots.length} 张）：${toRepoRelative(screenshotsDir)}/`);
  }
  if (nasAboutScreenshot) {
    console.log(
      `已复制 NAS 关于页截图：${toRepoRelative(path.join(evidenceDir, nasAboutScreenshot))}`,
    );
  }
}

main();
