#!/usr/bin/env node
import { spawn, spawnSync } from 'node:child_process';
import { randomUUID } from 'node:crypto';
import { existsSync, mkdirSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import path from 'node:path';
import readline from 'node:readline';
import { fileURLToPath } from 'node:url';
import { fixture } from '../tests/fixtures/torrent.mjs';

const REPO_ROOT = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..');
const DEFAULT_PLAYWRIGHT_IMAGE =
  'mcr.microsoft.com/playwright:v1.65.1-noble@sha256:1507cbfc550a63a6b7396791ca4f00df17beb56342d2447b3f106c306f525579';

const DEFAULT_AUDIT_HOURS = 48;
const MIN_AUDIT_HOURS = 1;
const MAX_AUDIT_HOURS = 720;
const HELPER_AUDIT_TIMEOUT_MS = 10_000;
export const AUDIT_DISCLAIMER = '报告只证明策略按设计执行，不代表运营商不会限速。';

export const USAGE = `NAS 实机验收入口
用法：npm run accept:nas -- --url <http://host:port> [--expect <UI版本>] [--audit-hours <1..720>]

参数：
  --url <http://host:port>   必填，目标地址（页面入口 <url>/transmission/web/，RPC <url>/transmission/rpc）
  --expect <UI版本>          期望的 Web UI 版本（默认取 package.json version）
  --audit-hours <1..720>     智能上传策略审计窗口小时数（默认 ${DEFAULT_AUDIT_HOURS}，范围 ${MIN_AUDIT_HOURS}–${MAX_AUDIT_HOURS}）；显式传入时表示要求审计，跳过或未能取得报告将使验收失败
  --help, -h                 显示帮助

说明：
  运行前若未设置凭据环境变量，将在终端交互提示输入用户名（回显）与密码（不回显）。
  凭据仅存于内存并通过环境变量传入容器，不写入命令行参数、文件、日志或报告。
`;

function parseAuditHoursValue(raw) {
  if (typeof raw !== 'string' || !/^\d+$/.test(raw)) {
    throw new Error(
      `--audit-hours 必须是 ${MIN_AUDIT_HOURS} 到 ${MAX_AUDIT_HOURS} 之间的整数，收到：${raw ?? ''}`,
    );
  }
  const value = Number(raw);
  if (!Number.isSafeInteger(value) || value < MIN_AUDIT_HOURS || value > MAX_AUDIT_HOURS) {
    throw new Error(
      `--audit-hours 必须在 ${MIN_AUDIT_HOURS} 到 ${MAX_AUDIT_HOURS} 之间，收到：${raw}`,
    );
  }
  return value;
}

export function parseArgs(argv) {
  let url = null;
  let expectVersion = null;
  let auditHours = DEFAULT_AUDIT_HOURS;
  let auditHoursExplicit = false;
  let help = false;

  for (let i = 0; i < argv.length; i++) {
    const arg = argv[i];
    if (arg === '--help' || arg === '-h') {
      help = true;
      continue;
    }
    if (arg === '--url') {
      const value = argv[++i];
      if (!value || value.startsWith('--')) {
        throw new Error('--url 需要指定目标地址');
      }
      url = value;
      continue;
    }
    if (arg.startsWith('--url=')) {
      const value = arg.slice('--url='.length);
      if (!value) throw new Error('--url 需要指定目标地址');
      url = value;
      continue;
    }
    if (arg === '--expect') {
      const value = argv[++i];
      if (!value || value.startsWith('--')) {
        throw new Error('--expect 需要指定版本号');
      }
      expectVersion = value;
      continue;
    }
    if (arg.startsWith('--expect=')) {
      const value = arg.slice('--expect='.length);
      if (!value) throw new Error('--expect 需要指定版本号');
      expectVersion = value;
      continue;
    }
    if (arg === '--audit-hours') {
      const value = argv[++i];
      if (!value || value.startsWith('--')) {
        throw new Error(`--audit-hours 需要指定 ${MIN_AUDIT_HOURS}–${MAX_AUDIT_HOURS} 之间的整数`);
      }
      auditHours = parseAuditHoursValue(value);
      auditHoursExplicit = true;
      continue;
    }
    if (arg.startsWith('--audit-hours=')) {
      const value = arg.slice('--audit-hours='.length);
      auditHours = parseAuditHoursValue(value);
      auditHoursExplicit = true;
      continue;
    }
    throw new Error(`未知参数：${arg}`);
  }

  return { url, expectVersion, auditHours, auditHoursExplicit, help };
}

function normalizeTargetUrl(rawUrl) {
  let parsed;
  try {
    parsed = new URL(rawUrl);
  } catch {
    throw new Error('--url 格式无效，应为 http://host:port 或 https://host:port');
  }
  if (parsed.protocol !== 'http:' && parsed.protocol !== 'https:') {
    throw new Error('--url 仅支持 http:// 或 https:// 协议');
  }
  return {
    normalized: parsed.origin,
    parsed,
  };
}

function readPlaywrightImage() {
  const runnerPath = path.join(REPO_ROOT, 'scripts', 'test-browsers-docker.sh');
  if (existsSync(runnerPath)) {
    const content = readFileSync(runnerPath, 'utf8');
    const match = /^image=(.+)$/m.exec(content);
    if (match?.[1]) {
      return match[1].trim();
    }
  }
  return DEFAULT_PLAYWRIGHT_IMAGE;
}

function promptUsername() {
  return new Promise((resolve, reject) => {
    if (!process.stdin.isTTY) {
      reject(new Error('当前非交互终端，无法交互输入用户名'));
      return;
    }
    const rl = readline.createInterface({
      input: process.stdin,
      output: process.stdout,
    });
    const onSigint = () => {
      rl.close();
      process.stdout.write('\n');
      process.exit(130);
    };
    rl.once('SIGINT', onSigint);
    rl.question('Transmission 用户名: ', (answer) => {
      rl.removeListener('SIGINT', onSigint);
      rl.close();
      resolve(answer.trim());
    });
  });
}

function promptPassword() {
  return new Promise((resolve, reject) => {
    if (!process.stdin.isTTY) {
      reject(new Error('当前非交互终端，无法交互输入密码'));
      return;
    }
    const stdin = process.stdin;
    process.stdout.write('Transmission 密码: ');

    const wasRaw = Boolean(stdin.isRaw);
    stdin.setRawMode(true);
    stdin.resume();
    stdin.setEncoding('utf8');

    const chars = [];
    const cleanup = () => {
      stdin.removeListener('data', onData);
      stdin.setRawMode(wasRaw);
      stdin.pause();
    };

    const onData = (chunk) => {
      for (const ch of String(chunk)) {
        if (ch === '\u0003') {
          // Ctrl-C
          cleanup();
          process.stdout.write('\n');
          process.exit(130);
        }
        if (ch === '\r' || ch === '\n') {
          cleanup();
          process.stdout.write('\n');
          resolve(chars.join(''));
          return;
        }
        if (ch === '\u007f' || ch === '\b') {
          // Backspace / Delete
          chars.pop();
          continue;
        }
        if (ch === '\u0004') {
          // Ctrl-D
          cleanup();
          process.stdout.write('\n');
          if (chars.length === 0) {
            process.exit(130);
          }
          resolve(chars.join(''));
          return;
        }
        if (ch.charCodeAt(0) < 32) {
          continue;
        }
        chars.push(ch);
      }
    };

    stdin.on('data', onData);
  });
}

function escapeRegExp(value) {
  return value.replace(/[.*+?^${}()|[\]\\]/g, '\\$&');
}

function sanitizeOutput(raw, sensitiveLiterals) {
  let text = String(raw ?? '');
  const sorted = [...new Set(sensitiveLiterals.filter((s) => s && s.length > 0))].sort(
    (a, b) => b.length - a.length,
  );
  for (const literal of sorted) {
    text = text.replace(new RegExp(escapeRegExp(literal), 'gi'), '[REDACTED]');
  }
  text = text
    .replace(/https?:\/\/[^\s'"]+/gi, '[URL_REDACTED]')
    .replace(/\b\d{1,3}(?:\.\d{1,3}){3}(?::\d+)?\b/g, '[HOST_REDACTED]')
    .replace(/(Authorization:\s*Basic\s+)[A-Za-z0-9+/=]+/gi, '$1[REDACTED]');
  return text;
}

const HELPER_PROBE_TIMEOUT_MS = 5_000;

export async function probeHelperHealth(
  targetUrl,
  { timeoutMs = HELPER_PROBE_TIMEOUT_MS, fetchImpl = fetch } = {},
) {
  const parsed = new URL(targetUrl);
  const healthUrl = `${parsed.origin}/transmission/helper/v1/health`;
  let res;
  try {
    res = await fetchImpl(healthUrl, {
      method: 'GET',
      redirect: 'manual',
      signal: globalThis.AbortSignal?.timeout?.(timeoutMs),
    });
  } catch (error) {
    const code =
      error && typeof error === 'object' && 'cause' in error && error.cause?.code
        ? String(error.cause.code)
        : error instanceof Error
          ? error.name
          : 'Error';
    return {
      status: 'warn',
      httpStatus: null,
      service: null,
      version: null,
      api: null,
      message: `旁路服务探测异常（网络错误：${code}）`,
    };
  }

  const httpStatus = res.status;
  if (httpStatus === 200) {
    let data = null;
    try {
      data = await res.json();
    } catch {
      data = null;
    }
    const service = typeof data?.service === 'string' ? data.service : null;
    const version = typeof data?.version === 'string' ? data.version : null;
    const api = typeof data?.api === 'number' ? data.api : null;
    if (service === 'twui-helper' && api === 1) {
      const versionLabel = version || '未知';
      return {
        status: 'pass',
        httpStatus,
        service,
        version,
        api,
        message: `旁路服务已安装，版本 ${versionLabel}，API 兼容`,
      };
    }
    return {
      status: 'warn',
      httpStatus,
      service,
      version,
      api,
      message: '旁路服务版本不兼容',
    };
  }

  if (httpStatus === 502 || httpStatus === 503) {
    return {
      status: 'info',
      httpStatus,
      service: null,
      version: null,
      api: null,
      message: '旁路服务未安装或未运行',
    };
  }

  if (httpStatus === 404) {
    return {
      status: 'info',
      httpStatus,
      service: null,
      version: null,
      api: null,
      message: '登录入口为 v1 模板，未包含旁路服务路由',
    };
  }

  return {
    status: 'warn',
    httpStatus,
    service: null,
    version: null,
    api: null,
    message: `旁路服务探测异常（HTTP ${httpStatus}）`,
  };
}

const VALID_AUDIT_VERDICTS = new Set(['pass', 'warn', 'fail', 'insufficient']);
const VALID_CHECK_LEVELS = new Set(['pass', 'warn', 'fail', 'not_covered']);

const AUDIT_CHECK_NAMES = {
  data_coverage: '数据覆盖率',
  unlimited_duration: '不限速时长',
  overspeed: '实际上传超出限速',
  window_1h: '1 小时窗口用量',
  window_24h: '24 小时窗口用量',
  window_30d: '30 天窗口用量',
  write_reliability: '写入与读回可靠性',
  state_anomalies: '状态异常',
  ledger_reconciliation: '账本对照偏差',
};

function formatDecimalBytes(bytes) {
  if (!Number.isFinite(bytes)) return '-';
  const abs = Math.abs(bytes);
  if (abs >= 1e9) return `${(bytes / 1e9).toFixed(2)} GB`;
  if (abs >= 1e6) return `${(bytes / 1e6).toFixed(2)} MB`;
  if (abs >= 1e3) return `${(bytes / 1e3).toFixed(2)} KB`;
  return `${Math.round(bytes)} B`;
}

function formatDurationSeconds(seconds) {
  if (!Number.isFinite(seconds)) return '-';
  const total = Math.max(0, Math.round(seconds));
  if (total < 60) return `${total} 秒`;
  const hours = Math.floor(total / 3600);
  const minutes = Math.floor((total % 3600) / 60);
  const secs = total % 60;
  const parts = [];
  if (hours > 0) parts.push(`${hours} 小时`);
  if (minutes > 0) parts.push(`${minutes} 分钟`);
  if (secs > 0 && hours === 0) parts.push(`${secs} 秒`);
  return parts.join(' ');
}

function formatPercent(value) {
  if (!Number.isFinite(value)) return '-';
  return Number.isInteger(value) ? `${value}%` : `${Number(value).toFixed(1)}%`;
}

function formatAuditMetric(value, unit) {
  if (typeof value !== 'number' || !Number.isFinite(value)) return '-';
  switch (unit) {
    case 'bytes':
      return formatDecimalBytes(value);
    case 'seconds':
      return formatDurationSeconds(value);
    case 'percent':
      return formatPercent(value);
    case 'consecutive_intervals':
      return `连续 ${value} 段`;
    case 'count':
      return `${value} 次`;
    default:
      return unit ? `${value} ${unit}` : String(value);
  }
}

function findEarliestAnomaly(anomalies) {
  if (!Array.isArray(anomalies) || anomalies.length === 0) {
    return null;
  }
  let best = null;
  let bestTs = Number.POSITIVE_INFINITY;
  for (const item of anomalies) {
    if (!item || typeof item !== 'object') continue;
    const start = typeof item.start === 'string' && item.start.trim() ? item.start.trim() : null;
    if (!start) continue;
    const parsedTs = Date.parse(start);
    if (Number.isFinite(parsedTs)) {
      if (parsedTs < bestTs) {
        bestTs = parsedTs;
        best = {
          start,
          detail: typeof item.detail === 'string' ? item.detail : '',
        };
      }
    } else if (!best) {
      best = {
        start,
        detail: typeof item.detail === 'string' ? item.detail : '',
      };
    }
  }
  return best;
}

function hasAuditData(auditReport) {
  if (!auditReport || typeof auditReport !== 'object') return false;
  if (Number(auditReport.active_seconds) > 0) return true;
  if (Number(auditReport.covered_seconds) > 0) return true;
  if (Number(auditReport.summary?.interval_count) > 0) return true;
  if (Number(auditReport.corrupt_lines) > 0) return true;
  if (auditReport.event_counts && typeof auditReport.event_counts === 'object') {
    for (const count of Object.values(auditReport.event_counts)) {
      if (Number(count) > 0) return true;
    }
  }
  return false;
}

function sanitizeAuditResult(result, sensitiveLiterals) {
  return {
    ...result,
    message: sanitizeOutput(result.message, sensitiveLiterals),
    policy: result.policy
      ? {
          enabled: result.policy.enabled,
          phase: sanitizeOutput(result.policy.phase, sensitiveLiterals),
          status: sanitizeOutput(result.policy.status, sensitiveLiterals),
        }
      : null,
    findings: Array.isArray(result.findings)
      ? result.findings.map((item) => ({
          ...item,
          name: AUDIT_CHECK_NAMES[item.id]
            ? item.name
            : sanitizeOutput(item.name, sensitiveLiterals),
          earliestAnomalyAt: item.earliestAnomalyAt
            ? sanitizeOutput(item.earliestAnomalyAt, sensitiveLiterals)
            : null,
          detail: item.detail ? sanitizeOutput(item.detail, sensitiveLiterals) : '',
        }))
      : [],
  };
}

function classifyFetchError(error) {
  if (error && typeof error === 'object') {
    const name = 'name' in error ? String(error.name) : '';
    const causeCode = 'cause' in error && error.cause?.code ? String(error.cause.code) : '';
    if (
      name === 'TimeoutError' ||
      name === 'AbortError' ||
      causeCode === 'UND_ERR_HEADERS_TIMEOUT' ||
      causeCode === 'ETIMEDOUT'
    ) {
      return { kind: 'timeout', detail: '请求超时' };
    }
    if (causeCode) {
      return { kind: 'network', detail: `网络错误：${causeCode}` };
    }
    if (error instanceof Error) {
      return { kind: 'network', detail: error.name || 'Error' };
    }
  }
  return { kind: 'network', detail: 'Error' };
}

async function fetchHelperJsonGet(url, { authHeader, timeoutMs, fetchImpl }) {
  let res;
  try {
    res = await fetchImpl(url, {
      method: 'GET',
      redirect: 'manual',
      headers: {
        Accept: 'application/json',
        ...(authHeader ? { Authorization: authHeader } : {}),
      },
      signal: globalThis.AbortSignal?.timeout?.(timeoutMs),
    });
  } catch (error) {
    const classified = classifyFetchError(error);
    return { ok: false, kind: classified.kind, httpStatus: null, detail: classified.detail };
  }

  const httpStatus = res.status;
  let bodyText = '';
  try {
    bodyText = await res.text();
  } catch {
    bodyText = '';
  }

  let data = null;
  let jsonValid = false;
  if (bodyText.trim().length > 0) {
    try {
      data = JSON.parse(bodyText);
      jsonValid = true;
    } catch {
      jsonValid = false;
    }
  }

  if (httpStatus !== 200) {
    const errCode =
      jsonValid && data && typeof data === 'object' && typeof data.error?.code === 'string'
        ? data.error.code
        : null;
    return {
      ok: false,
      kind: 'http',
      httpStatus,
      errCode,
      detail: errCode ? `HTTP ${httpStatus} (${errCode})` : `HTTP ${httpStatus}`,
    };
  }

  if (!jsonValid || !data || typeof data !== 'object' || Array.isArray(data)) {
    return {
      ok: false,
      kind: 'invalid_json',
      httpStatus,
      detail: '响应不是有效的 JSON 对象',
    };
  }

  return { ok: true, httpStatus, data };
}

function buildAuditResultBase({
  status,
  verdict = null,
  hours,
  required = false,
  message,
  policy = null,
  activeSeconds = null,
  coveredSeconds = null,
  coveragePercent = null,
  corruptLines = null,
  findings = [],
  summary = null,
}) {
  return {
    status,
    verdict,
    hours,
    required: Boolean(required),
    message,
    disclaimer: AUDIT_DISCLAIMER,
    policy,
    activeSeconds,
    coveredSeconds,
    coveragePercent,
    corruptLines,
    findings,
    summary,
  };
}

function validateAuditReportShape(report) {
  if (!report || typeof report !== 'object' || Array.isArray(report)) {
    return '审计报告不是 JSON 对象';
  }
  if (typeof report.verdict !== 'string' || !VALID_AUDIT_VERDICTS.has(report.verdict)) {
    return `审计报告 verdict 无效：${String(report.verdict)}`;
  }
  if (!Array.isArray(report.checks)) {
    return '审计报告缺少 checks 数组';
  }
  for (const ch of report.checks) {
    if (
      !ch ||
      typeof ch !== 'object' ||
      typeof ch.id !== 'string' ||
      typeof ch.level !== 'string' ||
      !VALID_CHECK_LEVELS.has(ch.level)
    ) {
      return '审计报告 checks 项格式无效';
    }
  }
  return null;
}

export async function checkUploadPolicyAudit(
  targetUrl,
  {
    user,
    password,
    hours = DEFAULT_AUDIT_HOURS,
    required = false,
    helperProbe = null,
    timeoutMs = HELPER_AUDIT_TIMEOUT_MS,
    fetchImpl = fetch,
    sensitiveLiterals = [],
  } = {},
) {
  const isRequired = Boolean(required);
  const auditHours =
    typeof hours === 'number' &&
    Number.isSafeInteger(hours) &&
    hours >= MIN_AUDIT_HOURS &&
    hours <= MAX_AUDIT_HOURS
      ? hours
      : parseAuditHoursValue(String(hours));

  const parsed = new URL(targetUrl);
  const allSensitive = [
    ...sensitiveLiterals,
    targetUrl,
    parsed.origin,
    parsed.host,
    parsed.hostname,
    user,
    password,
    user != null || password != null
      ? Buffer.from(`${user ?? ''}:${password ?? ''}`).toString('base64')
      : null,
  ].filter(Boolean);

  const finalize = (result) => sanitizeAuditResult(result, allSensitive);
  const buildUnavailable = ({ fallbackStatus, reason, fallbackMessage, ...rest }) =>
    finalize(
      buildAuditResultBase({
        status: isRequired ? 'fail' : fallbackStatus,
        hours: auditHours,
        required: isRequired,
        message: isRequired ? `已要求审计，但未取得报告：${reason}` : fallbackMessage,
        ...rest,
      }),
    );

  if (helperProbe) {
    if (helperProbe.status === 'info') {
      if (helperProbe.httpStatus === 502 || helperProbe.httpStatus === 503) {
        return buildUnavailable({
          fallbackStatus: 'skipped',
          reason: `${helperProbe.message || '旁路服务未安装或未运行'}（HTTP ${helperProbe.httpStatus}）`,
          fallbackMessage:
            '跳过审计检查：旁路服务未安装或未运行；如已启用智能限流，请检查服务并用 --audit-hours=48 重新验收',
        });
      }
      const reason = helperProbe.message || '旁路服务未安装或未运行';
      return buildUnavailable({
        fallbackStatus: 'skipped',
        reason,
        fallbackMessage: `跳过审计检查：${reason}`,
      });
    }
    if (helperProbe.status === 'warn' && helperProbe.httpStatus === 200) {
      const reason = helperProbe.message || '旁路服务版本不兼容';
      return buildUnavailable({
        fallbackStatus: 'skipped',
        reason,
        fallbackMessage: `跳过审计检查：${reason}`,
      });
    }
    if (helperProbe.status === 'warn') {
      const reason = helperProbe.message || '旁路服务探测异常';
      return buildUnavailable({
        fallbackStatus: 'warn',
        reason,
        fallbackMessage: `审计检查异常：${reason}`,
      });
    }
  }

  const authHeader =
    user != null || password != null
      ? `Basic ${Buffer.from(`${user ?? ''}:${password ?? ''}`).toString('base64')}`
      : null;

  const baseApi = `${parsed.origin}/transmission/helper/v1`;

  // 1. GET /transmission/helper/v1/status
  const statusRes = await fetchHelperJsonGet(`${baseApi}/status`, {
    authHeader,
    timeoutMs,
    fetchImpl,
  });
  if (!statusRes.ok) {
    const reason = `无法读取旁路服务状态（${statusRes.detail}）`;
    return buildUnavailable({
      fallbackStatus: 'warn',
      reason,
      fallbackMessage: reason,
    });
  }

  const rawCaps = statusRes.data.capabilities;
  if (rawCaps !== undefined && rawCaps !== null && !Array.isArray(rawCaps)) {
    const reason = '旁路服务状态返回格式不符（capabilities 字段非数组）';
    return buildUnavailable({
      fallbackStatus: 'warn',
      reason,
      fallbackMessage: reason,
    });
  }
  const capabilities = Array.isArray(rawCaps) ? rawCaps : [];
  if (!capabilities.includes('upload-policy')) {
    const reason = '旧版旁路服务不支持上传策略（capabilities 缺少 upload-policy）';
    return buildUnavailable({
      fallbackStatus: 'skipped',
      reason,
      fallbackMessage: `跳过审计检查：${reason}`,
    });
  }

  // 2. GET /transmission/helper/v1/upload-policy
  const policyRes = await fetchHelperJsonGet(`${baseApi}/upload-policy`, {
    authHeader,
    timeoutMs,
    fetchImpl,
  });
  if (!policyRes.ok) {
    const reason = `无法读取上传策略状态（${policyRes.detail}）`;
    return buildUnavailable({
      fallbackStatus: 'warn',
      reason,
      fallbackMessage: reason,
    });
  }
  if (typeof policyRes.data.enabled !== 'boolean') {
    const reason = '上传策略响应格式不符（缺少布尔字段 enabled）';
    return buildUnavailable({
      fallbackStatus: 'warn',
      reason,
      fallbackMessage: reason,
    });
  }

  const policySummary = {
    enabled: policyRes.data.enabled,
    phase: typeof policyRes.data.phase === 'string' ? policyRes.data.phase : '',
    status: typeof policyRes.data.status === 'string' ? policyRes.data.status : '',
  };

  // 3. GET /transmission/helper/v1/upload-policy/audit/report?hours=N
  const reportRes = await fetchHelperJsonGet(
    `${baseApi}/upload-policy/audit/report?hours=${auditHours}`,
    {
      authHeader,
      timeoutMs,
      fetchImpl,
    },
  );
  if (!reportRes.ok) {
    const reason = `无法读取审计报告（${reportRes.detail}）`;
    return buildUnavailable({
      fallbackStatus: 'warn',
      reason,
      fallbackMessage: reason,
      policy: policySummary,
    });
  }

  const shapeError = validateAuditReportShape(reportRes.data);
  if (shapeError) {
    const reason = `审计报告返回格式不符（${shapeError}）`;
    return buildUnavailable({
      fallbackStatus: 'warn',
      reason,
      fallbackMessage: reason,
      policy: policySummary,
    });
  }

  const auditReport = reportRes.data;
  if (!policySummary.enabled && !hasAuditData(auditReport)) {
    const reason = `智能上传策略未启用且最近 ${auditHours} 小时内无审计数据`;
    return buildUnavailable({
      fallbackStatus: 'skipped',
      reason,
      fallbackMessage: `跳过审计检查：${reason}`,
      policy: policySummary,
      activeSeconds: 0,
      coveredSeconds: 0,
      coveragePercent: 0,
      corruptLines: 0,
    });
  }

  const verdict = auditReport.verdict;
  const activeSeconds = Number.isFinite(Number(auditReport.active_seconds))
    ? Number(auditReport.active_seconds)
    : null;
  const coveredSeconds = Number.isFinite(Number(auditReport.covered_seconds))
    ? Number(auditReport.covered_seconds)
    : null;
  const coveragePercent = Number.isFinite(Number(auditReport.coverage_percent))
    ? Number(auditReport.coverage_percent)
    : null;
  const corruptLines = Number.isFinite(Number(auditReport.corrupt_lines))
    ? Number(auditReport.corrupt_lines)
    : 0;

  const findings = auditReport.checks
    .filter((ch) => ch.level !== 'pass')
    .map((ch) => {
      const unit = typeof ch.unit === 'string' ? ch.unit : '';
      const measured =
        typeof ch.measured === 'number' && Number.isFinite(ch.measured) ? ch.measured : null;
      const limit = typeof ch.limit === 'number' && Number.isFinite(ch.limit) ? ch.limit : null;
      const earliest = findEarliestAnomaly(ch.anomalies);
      const anomalyTotal =
        typeof ch.anomaly_total === 'number' && Number.isFinite(ch.anomaly_total)
          ? ch.anomaly_total
          : Array.isArray(ch.anomalies)
            ? ch.anomalies.length
            : 0;
      return {
        id: ch.id,
        name: AUDIT_CHECK_NAMES[ch.id] || ch.id,
        level: ch.level,
        measured,
        limit,
        unit,
        measuredDisplay: measured != null ? formatAuditMetric(measured, unit) : '-',
        limitDisplay: limit != null ? formatAuditMetric(limit, unit) : '-',
        earliestAnomalyAt: earliest?.start ?? null,
        anomalyTotal,
        detail: earliest?.detail || '',
      };
    });

  const policyClosedNote = policySummary.enabled
    ? ''
    : '（策略当前已关闭，报告基于时段内已有审计数据）';
  const verdictMessages = {
    pass: `最近 ${auditHours} 小时审计通过${policyClosedNote}`,
    warn: `最近 ${auditHours} 小时审计存在警告${policyClosedNote}`,
    insufficient: `最近 ${auditHours} 小时审计数据不足（有效运行不足 24 小时）${policyClosedNote}`,
    fail: `最近 ${auditHours} 小时审计失败${policyClosedNote}`,
  };

  const summary =
    auditReport.summary && typeof auditReport.summary === 'object'
      ? {
          totalRawBytes: Number(auditReport.summary.total_raw_bytes) || 0,
          totalEstimatedBytes: Number(auditReport.summary.total_estimated_bytes) || 0,
          avgSpeedKBps: Number(auditReport.summary.avg_speed_kbps) || 0,
          maxSpeedKBps: Number(auditReport.summary.max_speed_kbps) || 0,
          intervalCount: Number(auditReport.summary.interval_count) || 0,
        }
      : null;

  return finalize(
    buildAuditResultBase({
      status: verdict,
      verdict,
      hours: auditHours,
      required: isRequired,
      message: verdictMessages[verdict],
      policy: policySummary,
      activeSeconds,
      coveredSeconds,
      coveragePercent,
      corruptLines,
      findings,
      summary,
    }),
  );
}

export function applyAuditResultToReport(report, auditResult) {
  if (!report || typeof report !== 'object') return report;
  report.audit = auditResult;
  if (auditResult && auditResult.status === 'fail') {
    report.ok = false;
  }
  return report;
}

export function formatAuditSummaryLines(audit) {
  if (!audit || typeof audit !== 'object') return [];
  const lines = [];
  const tag = String(audit.status || 'info').toUpperCase();
  lines.push(`上传策略审计：[${tag}] ${audit.message}`);
  if (audit.verdict) {
    const metaParts = [];
    if (typeof audit.activeSeconds === 'number') {
      metaParts.push(`有效运行 ${formatDurationSeconds(audit.activeSeconds)}`);
    }
    if (typeof audit.coveragePercent === 'number') {
      metaParts.push(`覆盖率 ${formatPercent(audit.coveragePercent)}`);
    }
    if (typeof audit.corruptLines === 'number' && audit.corruptLines > 0) {
      metaParts.push(`跳过残缺行 ${audit.corruptLines} 条`);
    }
    if (metaParts.length > 0) {
      lines.push(`  审计概览：${metaParts.join('，')}`);
    }
    if (Array.isArray(audit.findings) && audit.findings.length > 0) {
      for (const item of audit.findings) {
        const levelTag = String(item.level || '').toUpperCase();
        const details = [];
        if (item.level === 'not_covered') {
          details.push(`未覆盖，实测 ${item.measuredDisplay}，界限 ${item.limitDisplay}`);
        } else {
          details.push(`实测 ${item.measuredDisplay}，界限 ${item.limitDisplay}`);
        }
        if (item.earliestAnomalyAt) {
          details.push(`最早异常 ${item.earliestAnomalyAt}`);
        }
        if (item.anomalyTotal > 0) {
          details.push(`共 ${item.anomalyTotal} 条`);
        }
        if (item.detail) {
          details.push(item.detail);
        }
        lines.push(`  - [${levelTag}] ${item.name}：${details.join('，')}`);
      }
    }
  }
  lines.push(`  说明：${audit.disclaimer || AUDIT_DISCLAIMER}`);
  return lines;
}

function buildManualRemovalHint(name, hash) {
  return `请立即在 Transmission 界面或命令行中删除临时测试任务并勾选删除本地数据：任务名 ${name}，哈希 ${hash}`;
}

function createHostSafetyRpc({ rpcUrl, user, password, allowedTempHash }) {
  const authHeader = `Basic ${Buffer.from(`${user}:${password}`).toString('base64')}`;
  let sessionId = '';

  async function call(method, args = {}) {
    for (let attempt = 0; attempt < 3; attempt++) {
      const res = await fetch(rpcUrl, {
        method: 'POST',
        headers: {
          'Content-Type': 'application/json',
          Authorization: authHeader,
          ...(sessionId ? { 'X-Transmission-Session-Id': sessionId } : {}),
        },
        body: JSON.stringify({ method, arguments: args }),
        signal: globalThis.AbortSignal?.timeout?.(10_000),
      });
      if (res.status === 409) {
        const nextSid = res.headers.get('x-transmission-session-id');
        if (!nextSid) {
          throw new Error('RPC 409 响应缺少 X-Transmission-Session-Id');
        }
        sessionId = nextSid;
        continue;
      }
      if (!res.ok) {
        throw new Error(`RPC HTTP ${res.status} (${method})`);
      }
      const data = await res.json();
      if (data.result !== 'success') {
        throw new Error(`RPC 业务错误 (${method}): ${data.result}`);
      }
      return data.arguments ?? {};
    }
    throw new Error(`RPC 会话协商失败 (${method})`);
  }

  return {
    torrentGetByHash: (hash) =>
      call('torrent-get', {
        ids: [hash],
        fields: ['id', 'hashString', 'name'],
      }),
    removeTempOnly: async (hash) => {
      if (hash.toLowerCase() !== allowedTempHash.toLowerCase()) {
        throw new Error('宿主安全网拒绝删除非临时测试任务');
      }
      await call('torrent-remove', {
        ids: [hash],
        'delete-local-data': true,
      });
    },
  };
}

function stopDockerContainer(containerName) {
  return new Promise((resolve) => {
    const stopper = spawn('docker', ['stop', '-t', '5', containerName], {
      cwd: REPO_ROOT,
      stdio: 'ignore',
    });
    stopper.on('error', () => resolve());
    stopper.on('close', () => resolve());
  });
}

function runDockerAcceptance({ image, childEnv, containerName }) {
  return new Promise((resolve) => {
    const uid = typeof process.getuid === 'function' ? process.getuid() : 1000;
    const gid = typeof process.getgid === 'function' ? process.getgid() : 1000;

    const dockerArgs = ['run', '--rm', '--name', containerName];
    if (childEnv.TWUI_TEST_CPUSET) {
      dockerArgs.push('--cpuset-cpus', childEnv.TWUI_TEST_CPUSET);
    }
    dockerArgs.push(
      '--network',
      'host',
      '--ipc',
      'host',
      '--user',
      `${uid}:${gid}`,
      '-e',
      'TWUI_ACCEPT_URL',
      '-e',
      'TWUI_ACCEPT_EXPECT',
      '-e',
      'TWUI_ACCEPT_OUT',
      '-e',
      'TWUI_ACCEPT_TEMP_NAME',
      '-e',
      'TWUI_NAS_USER',
      '-e',
      'TWUI_NAS_PASSWORD',
    );
    if (childEnv.TWUI_ACCEPT_SELFTEST_INJECT) {
      dockerArgs.push('-e', 'TWUI_ACCEPT_SELFTEST_INJECT');
    }
    if (childEnv.TWUI_ACCEPT_SELFTEST_TIMEOUT_MS) {
      dockerArgs.push('-e', 'TWUI_ACCEPT_SELFTEST_TIMEOUT_MS');
    }
    dockerArgs.push(
      '-e',
      'npm_config_cache=/tmp/twui-npm-cache',
      '-v',
      `${REPO_ROOT}:${REPO_ROOT}:z`,
      '-w',
      REPO_ROOT,
      image,
      'npx',
      'playwright',
      'test',
      '--config=playwright.accept.config.ts',
      '--project=chromium',
    );

    const child = spawn('docker', dockerArgs, {
      cwd: REPO_ROOT,
      env: childEnv,
      stdio: ['ignore', 'pipe', 'pipe'],
    });

    let stdout = '';
    let stderr = '';
    child.stdout.on('data', (chunk) => {
      stdout += chunk.toString('utf8');
    });
    child.stderr.on('data', (chunk) => {
      stderr += chunk.toString('utf8');
    });
    child.on('error', (error) => {
      resolve({ status: 1, signal: null, stdout, stderr: `${stderr}\n${error.message}`.trim() });
    });
    child.on('close', (code, signal) => {
      resolve({ status: code ?? 1, signal, stdout, stderr });
    });
  });
}

async function runHostCleanupSafetyNet({ hostRpc, tempName, tempHash, sensitiveLiterals }) {
  try {
    const before = await hostRpc.torrentGetByHash(tempHash);
    const foundLeftover = Array.isArray(before.torrents) && before.torrents.length > 0;
    if (!foundLeftover) {
      return {
        checked: true,
        foundLeftover: false,
        removed: true,
        error: null,
      };
    }

    await hostRpc.removeTempOnly(tempHash);
    const after = await hostRpc.torrentGetByHash(tempHash);
    const stillExists = Array.isArray(after.torrents) && after.torrents.length > 0;
    if (!stillExists) {
      return {
        checked: true,
        foundLeftover: true,
        removed: true,
        error: null,
      };
    }
    return {
      checked: true,
      foundLeftover: true,
      removed: false,
      error: buildManualRemovalHint(tempName, tempHash),
    };
  } catch (error) {
    return {
      checked: false,
      foundLeftover: false,
      removed: false,
      error: sanitizeOutput(
        error instanceof Error ? error.message : String(error),
        sensitiveLiterals,
      ),
    };
  }
}

function printSummary(report, reportRelPath) {
  const passedCount = Array.isArray(report.checks)
    ? report.checks.filter((c) => c.passed).length
    : 0;
  const totalCount = Array.isArray(report.checks) ? report.checks.length : 0;

  console.log(`验收结论：${report.ok ? 'PASS' : 'FAIL'}`);
  console.log(`期望 UI 版本：${report.expectVersion}`);
  if (report.daemon?.version) {
    console.log(
      `服务端版本：Transmission ${report.daemon.version} / RPC ${report.daemon.rpcVersion ?? '-'}`,
    );
  }
  console.log(`检查项通过：${passedCount}/${totalCount}`);
  if (Array.isArray(report.checks)) {
    for (const check of report.checks) {
      console.log(`  [${check.passed ? 'PASS' : 'FAIL'}] ${check.name}：${check.detail}`);
    }
  }
  console.log(`拦截违规写请求：${report.intercepted?.length ?? 0} 条`);
  if (Array.isArray(report.intercepted) && report.intercepted.length > 0) {
    for (const item of report.intercepted) {
      console.log(`  - ${item.method}：${item.reason}`);
    }
  }
  console.log(`设置前后一致：${report.sessionUnchanged ? '是' : '否'}`);
  const cleanedByNote =
    report.cleanup?.cleanedBy === 'host'
      ? '（由宿主安全网清理）'
      : report.cleanup?.cleanedBy === 'spec'
        ? '（由测试进程清理）'
        : '';
  console.log(`临时任务清理：${report.cleanup?.removed ? `已清理${cleanedByNote}` : '清理失败'}`);
  if (report.cleanup && !report.cleanup.removed) {
    console.error(`清理失败！临时任务名：${report.cleanup.name}`);
    console.error(`临时任务哈希：${report.cleanup.hash}`);
    if (report.cleanup.manualRemoval) {
      console.error(`手工删除方法：${report.cleanup.manualRemoval}`);
    }
  }
  if (report.helper) {
    const tag = String(report.helper.status || 'info').toUpperCase();
    console.log(`旁路服务探测：[${tag}] ${report.helper.message}`);
  }
  if (report.audit) {
    for (const line of formatAuditSummaryLines(report.audit)) {
      console.log(line);
    }
  }
  console.log(`结果文件：${reportRelPath}`);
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

  if (!options.url) {
    console.error(`参数错误：必须提供 --url <http://host:port>\n\n${USAGE}`);
    process.exit(1);
  }

  let target;
  try {
    target = normalizeTargetUrl(options.url);
  } catch (error) {
    console.error(`参数错误：${error.message}`);
    process.exit(1);
  }

  const pkg = JSON.parse(readFileSync(path.join(REPO_ROOT, 'package.json'), 'utf8'));
  const expectVersion = options.expectVersion ?? pkg.version;

  let user = process.env.TWUI_NAS_USER;
  let password = process.env.TWUI_NAS_PASSWORD;
  try {
    if (user === undefined) {
      user = await promptUsername();
    }
    if (password === undefined) {
      password = await promptPassword();
    }
  } catch (error) {
    console.error(`凭据输入失败：${error.message}`);
    process.exit(1);
  }

  const outDir = path.join(REPO_ROOT, 'artifacts', 'regression', expectVersion);
  mkdirSync(outDir, { recursive: true });
  const reportPath = path.join(outDir, 'nas-acceptance.json');
  const reportRelPath = path.relative(REPO_ROOT, reportPath).split(path.sep).join('/');

  // Remove stale acceptance report before running so a crash cannot masquerade as an old PASS.
  rmSync(reportPath, { force: true });

  const startedAt = new Date().toISOString();
  const tempName = `twui-accept-${randomUUID()}`;
  const tempFixture = fixture(tempName);
  const tempHash = tempFixture.hash;
  const containerName = `twui-accept-${randomUUID().slice(0, 12)}`;

  const image = readPlaywrightImage();
  const childEnv = {
    ...process.env,
    TWUI_ACCEPT_URL: target.normalized,
    TWUI_ACCEPT_EXPECT: expectVersion,
    TWUI_ACCEPT_OUT: outDir,
    TWUI_ACCEPT_TEMP_NAME: tempName,
    TWUI_NAS_USER: user,
    TWUI_NAS_PASSWORD: password,
  };

  const sensitiveLiterals = [
    options.url,
    target.normalized,
    target.parsed.host,
    target.parsed.hostname,
    target.parsed.port,
    password,
    user,
    Buffer.from(`${user}:${password}`).toString('base64'),
  ].filter(Boolean);

  const hostRpc = createHostSafetyRpc({
    rpcUrl: `${target.normalized}/transmission/rpc`,
    user,
    password,
    allowedTempHash: tempHash,
  });

  let interruptedSignal = null;
  let stopIssued = false;
  const onSignal = (signal) => {
    interruptedSignal = signal;
    if (stopIssued) return;
    stopIssued = true;
    console.error(`\n收到中断信号 ${signal}，正在停止验收容器并执行宿主侧临时任务清理...`);
    void stopDockerContainer(containerName);
  };
  process.on('SIGINT', onSignal);
  process.on('SIGTERM', onSignal);

  console.log(`开始执行 NAS 实机验收（目标 UI 版本 ${expectVersion}，浏览器 Chromium）...`);
  const runResult = await runDockerAcceptance({ image, childEnv, containerName });

  // Host safety net: always verify/clean temporary task by hash after container exits.
  const hostCleanup = await runHostCleanupSafetyNet({
    hostRpc,
    tempName,
    tempHash,
    sensitiveLiterals,
  });

  process.removeListener('SIGINT', onSignal);
  process.removeListener('SIGTERM', onSignal);

  if (hostCleanup.foundLeftover && hostCleanup.removed) {
    console.warn(
      `[宿主安全网] 检测到临时任务残留（${tempName}），已由宿主侧执行 torrent-remove 并读回确认不存在。`,
    );
  } else if (hostCleanup.foundLeftover && !hostCleanup.removed) {
    console.error(
      `[宿主安全网] 检测到临时任务残留但删除后仍存在！任务名：${tempName}，哈希：${tempHash}`,
    );
  } else if (!hostCleanup.checked) {
    console.error(`[宿主安全网] 宿主侧清理核验失败：${hostCleanup.error}`);
  }

  let report = null;
  if (existsSync(reportPath)) {
    try {
      report = JSON.parse(readFileSync(reportPath, 'utf8'));
    } catch {
      report = null;
    }
  }

  if (!report) {
    const finishedAt = new Date().toISOString();
    const reasonText = interruptedSignal
      ? `验收被信号 ${interruptedSignal} 中断，测试进程未正常结束且未生成 nas-acceptance.json`
      : `验收测试未正常结束（退出码 ${runResult.status}，可能触发整体测试超时或异常退出），未生成 nas-acceptance.json`;
    const cleanupEntry = {
      removed: hostCleanup.removed,
      hash: tempHash,
      name: tempName,
      cleanedBy: 'host',
      ...(hostCleanup.removed ? {} : { manualRemoval: buildManualRemovalHint(tempName, tempHash) }),
    };
    const cleanupDetail = hostCleanup.foundLeftover
      ? hostCleanup.removed
        ? '宿主安全网检测到临时任务残留，已执行 torrent-remove 并读回确认不存在'
        : `宿主安全网删除临时任务后仍存在：${cleanupEntry.manualRemoval}`
      : hostCleanup.checked
        ? '宿主安全网通过只读 torrent-get 确认临时任务哈希不存在于目标 daemon'
        : `宿主安全网核验失败：${hostCleanup.error}`;

    report = {
      ok: false,
      expectVersion,
      startedAt,
      finishedAt,
      aborted: true,
      abortReason: reasonText,
      checks: [
        {
          name: '验收流程执行',
          passed: false,
          detail: reasonText,
        },
        {
          name: '宿主安全网清理确认',
          passed: hostCleanup.removed,
          detail: cleanupDetail,
        },
      ],
      intercepted: [],
      sessionUnchanged: false,
      cleanup: cleanupEntry,
      counts: { torrents: null },
      daemon: { version: '', rpcVersion: null },
    };
    writeFileSync(reportPath, `${JSON.stringify(report, null, 2)}\n`, 'utf8');

    console.error(`验收执行异常：${reasonText}`);
    const detail = sanitizeOutput(
      `${runResult.stderr}\n${runResult.stdout}`.trim(),
      sensitiveLiterals,
    );
    if (detail) {
      console.error(detail.split('\n').slice(-20).join('\n'));
    }
  } else {
    let reportDirty = false;
    if (hostCleanup.foundLeftover) {
      report.ok = false;
      report.cleanup = {
        removed: hostCleanup.removed,
        hash: tempHash,
        name: tempName,
        cleanedBy: 'host',
        ...(hostCleanup.removed
          ? {}
          : { manualRemoval: buildManualRemovalHint(tempName, tempHash) }),
      };
      if (!Array.isArray(report.checks)) report.checks = [];
      report.checks.push({
        name: '宿主安全网清理确认',
        passed: hostCleanup.removed,
        detail: hostCleanup.removed
          ? '宿主安全网检测到临时任务残留，已执行 torrent-remove 并读回确认不存在'
          : `宿主安全网删除临时任务后仍存在：${report.cleanup.manualRemoval}`,
      });
      reportDirty = true;
    } else if (hostCleanup.checked) {
      if (!report.cleanup || report.cleanup.removed !== true) {
        report.cleanup = {
          removed: true,
          hash: tempHash,
          name: tempName,
          cleanedBy: 'host',
        };
        reportDirty = true;
      } else if (!report.cleanup.cleanedBy) {
        report.cleanup.cleanedBy = 'spec';
        reportDirty = true;
      }
    } else if (!report.cleanup?.removed) {
      report.ok = false;
      report.cleanup = {
        removed: false,
        hash: tempHash,
        name: tempName,
        cleanedBy: 'host',
        manualRemoval: buildManualRemovalHint(tempName, tempHash),
      };
      reportDirty = true;
    }
    if (reportDirty) {
      writeFileSync(reportPath, `${JSON.stringify(report, null, 2)}\n`, 'utf8');
    }
  }

  // Read-only helper probe after existing acceptance checks; never fails acceptance.
  const helperProbe = await probeHelperHealth(target.normalized);
  report.helper = {
    ...helperProbe,
    message: sanitizeOutput(helperProbe.message, sensitiveLiterals),
  };

  // Read-only upload policy audit check (GET only); fail verdict (or missing report when --audit-hours is explicit) fails acceptance.
  const auditResult = await checkUploadPolicyAudit(target.normalized, {
    user,
    password,
    hours: options.auditHours,
    required: options.auditHoursExplicit,
    helperProbe,
    sensitiveLiterals,
  });
  applyAuditResultToReport(report, auditResult);
  writeFileSync(reportPath, `${JSON.stringify(report, null, 2)}\n`, 'utf8');

  printSummary(report, reportRelPath);

  // Automatically update regression report if results.json exists for this version.
  const resultsPath = path.join(outDir, 'results.json');
  if (existsSync(resultsPath)) {
    const reportEnv = { ...process.env };
    delete reportEnv.TWUI_NAS_USER;
    delete reportEnv.TWUI_NAS_PASSWORD;
    delete reportEnv.TWUI_ACCEPT_URL;
    const regReport = spawnSync(
      process.execPath,
      [path.join(REPO_ROOT, 'scripts', 'regress-report.mjs'), '--version', expectVersion],
      {
        cwd: REPO_ROOT,
        env: reportEnv,
        encoding: 'utf8',
      },
    );
    if (regReport.stdout) {
      process.stdout.write(sanitizeOutput(regReport.stdout, sensitiveLiterals));
    }
    if (regReport.stderr) {
      process.stderr.write(sanitizeOutput(regReport.stderr, sensitiveLiterals));
    }
    if (regReport.status !== 0) {
      console.error('更新回归报告失败');
    }
  } else {
    console.log(
      `提示：未找到 artifacts/regression/${expectVersion}/results.json，跳过回归报告更新。`,
    );
  }

  if (interruptedSignal === 'SIGINT') {
    process.exit(130);
  }
  if (interruptedSignal === 'SIGTERM') {
    process.exit(143);
  }
  process.exit(report.ok === true && runResult.status === 0 ? 0 : 1);
}

const isDirectRun =
  process.argv[1] && path.resolve(process.argv[1]) === fileURLToPath(import.meta.url);

if (isDirectRun) {
  main().catch((error) => {
    console.error(`执行失败：${error instanceof Error ? error.message : String(error)}`);
    process.exit(1);
  });
}
