import http from 'node:http';
import type { AddressInfo } from 'node:net';
import { afterEach, describe, expect, it } from 'vitest';
import {
  AUDIT_DISCLAIMER,
  applyAuditResultToReport,
  checkUploadPolicyAudit,
  formatAuditSummaryLines,
  parseArgs,
  // @ts-expect-error scripts/accept-nas.mjs is plain ESM without declaration file
} from '../../scripts/accept-nas.mjs';

interface MockAuditAnomaly {
  start: string;
  end?: string;
  measured?: number;
  limit?: number;
  detail?: string;
}

interface MockAuditCheck {
  id: string;
  level: string;
  measured: number;
  limit: number;
  unit: string;
  anomalies: MockAuditAnomaly[];
  anomaly_total: number;
}

interface MockAuditReport {
  v: number;
  generated_at: string;
  verdict: string;
  requested_hours: number;
  requested_start: string;
  requested_end: string;
  covered_start: string;
  covered_end: string;
  active_seconds: number;
  covered_seconds: number;
  coverage_percent: number;
  corrupt_lines: number;
  checks: MockAuditCheck[];
  gaps: Array<{ start: string; end: string; duration_sec: number }>;
  gap_total: number;
  event_counts: Record<string, number>;
  summary: {
    total_raw_bytes: number;
    total_estimated_bytes: number;
    avg_speed_kbps: number;
    max_speed_kbps: number;
    layer_share: Record<string, number>;
    max_window_usage: Record<
      string,
      {
        raw_bytes: number;
        estimated_bytes: number;
        budget_bytes: number;
        upper_bound_bytes: number;
        covered: boolean;
      }
    >;
    interval_count: number;
  };
}

interface RecordedRequest {
  method: string;
  url: string;
  authorization: string | undefined;
}

type RouteHandler = (
  req: http.IncomingMessage,
  res: http.ServerResponse,
  recorded: RecordedRequest[],
) => void;

async function startMockHelperServer(handler: RouteHandler) {
  const recorded: RecordedRequest[] = [];
  const server = http.createServer((req, res) => {
    recorded.push({
      method: req.method || '',
      url: req.url || '',
      authorization: req.headers.authorization,
    });
    handler(req, res, recorded);
  });

  await new Promise<void>((resolve) => {
    server.listen(0, '127.0.0.1', () => resolve());
  });
  const addr = server.address() as AddressInfo;
  const baseUrl = `http://127.0.0.1:${addr.port}`;

  return {
    baseUrl,
    recorded,
    close: () =>
      new Promise<void>((resolve) => {
        server.close(() => resolve());
      }),
  };
}

function sendJson(res: http.ServerResponse, status: number, body: unknown) {
  const payload = JSON.stringify(body);
  res.writeHead(status, {
    'Content-Type': 'application/json; charset=utf-8',
    'Content-Length': Buffer.byteLength(payload),
  });
  res.end(payload);
}

function makePassReport(hours = 48): MockAuditReport {
  return {
    v: 1,
    generated_at: '2026-12-18T16:36:08Z',
    verdict: 'pass',
    requested_hours: hours,
    requested_start: '2026-12-16T16:36:08Z',
    requested_end: '2026-12-18T16:36:08Z',
    covered_start: '2026-12-16T16:36:08Z',
    covered_end: '2026-12-18T16:36:08Z',
    active_seconds: 48 * 3600,
    covered_seconds: 48 * 3600,
    coverage_percent: 100,
    corrupt_lines: 0,
    checks: [
      {
        id: 'data_coverage',
        level: 'pass',
        measured: 100,
        limit: 95,
        unit: 'percent',
        anomalies: [],
        anomaly_total: 0,
      },
      {
        id: 'unlimited_duration',
        level: 'pass',
        measured: 0,
        limit: 120,
        unit: 'seconds',
        anomalies: [],
        anomaly_total: 0,
      },
      {
        id: 'overspeed',
        level: 'pass',
        measured: 0,
        limit: 2,
        unit: 'consecutive_intervals',
        anomalies: [],
        anomaly_total: 0,
      },
      {
        id: 'window_1h',
        level: 'pass',
        measured: 850_000_000,
        limit: 1_118_800_000,
        unit: 'bytes',
        anomalies: [],
        anomaly_total: 0,
      },
      {
        id: 'window_24h',
        level: 'pass',
        measured: 8_200_000_000,
        limit: 12_851_200_000,
        unit: 'bytes',
        anomalies: [],
        anomaly_total: 0,
      },
      {
        id: 'window_30d',
        level: 'not_covered',
        measured: 0,
        limit: 0,
        unit: 'bytes',
        anomalies: [],
        anomaly_total: 0,
      },
      {
        id: 'write_reliability',
        level: 'pass',
        measured: 0,
        limit: 600,
        unit: 'seconds',
        anomalies: [],
        anomaly_total: 0,
      },
      {
        id: 'state_anomalies',
        level: 'pass',
        measured: 0,
        limit: 0,
        unit: 'count',
        anomalies: [],
        anomaly_total: 0,
      },
      {
        id: 'ledger_reconciliation',
        level: 'pass',
        measured: 0.4,
        limit: 2,
        unit: 'percent',
        anomalies: [],
        anomaly_total: 0,
      },
    ],
    gaps: [],
    gap_total: 0,
    event_counts: {},
    summary: {
      total_raw_bytes: 12_000_000_000,
      total_estimated_bytes: 13_200_000_000,
      avg_speed_kbps: 70,
      max_speed_kbps: 400,
      layer_share: { daily: 1 },
      max_window_usage: {
        hourly: {
          raw_bytes: 772_727_272,
          estimated_bytes: 850_000_000,
          budget_bytes: 1_000_000_000,
          upper_bound_bytes: 1_118_800_000,
          covered: true,
        },
        daily: {
          raw_bytes: 7_454_545_454,
          estimated_bytes: 8_200_000_000,
          budget_bytes: 10_000_000_000,
          upper_bound_bytes: 12_851_200_000,
          covered: true,
        },
        monthly: {
          raw_bytes: 0,
          estimated_bytes: 0,
          budget_bytes: 0,
          upper_bound_bytes: 0,
          covered: false,
        },
      },
      interval_count: 576,
    },
  };
}

function makeInsufficientSampleReport(hours = 48): MockAuditReport {
  return {
    v: 1,
    generated_at: '2026-12-18T16:36:08Z',
    verdict: 'insufficient',
    requested_hours: hours,
    requested_start: '2026-12-16T16:36:08Z',
    requested_end: '2026-12-18T16:36:08Z',
    covered_start: '2026-12-18T16:35:45Z',
    covered_end: '2026-12-18T16:35:51Z',
    active_seconds: 0,
    covered_seconds: 0,
    coverage_percent: 0,
    corrupt_lines: 1,
    checks: [
      {
        id: 'data_coverage',
        level: 'warn',
        measured: 0,
        limit: 95,
        unit: 'percent',
        anomalies: [
          {
            start: '2026-12-16T16:36:08Z',
            end: '2026-12-18T16:35:45Z',
            measured: 172777,
            detail: 'gap 172777s',
          },
        ],
        anomaly_total: 1,
      },
      {
        id: 'unlimited_duration',
        level: 'pass',
        measured: 0,
        limit: 120,
        unit: 'seconds',
        anomalies: [],
        anomaly_total: 0,
      },
      {
        id: 'overspeed',
        level: 'pass',
        measured: 0,
        limit: 2,
        unit: 'consecutive_intervals',
        anomalies: [],
        anomaly_total: 0,
      },
      {
        id: 'window_1h',
        level: 'not_covered',
        measured: 0,
        limit: 0,
        unit: 'bytes',
        anomalies: [],
        anomaly_total: 0,
      },
      {
        id: 'window_24h',
        level: 'not_covered',
        measured: 0,
        limit: 0,
        unit: 'bytes',
        anomalies: [],
        anomaly_total: 0,
      },
      {
        id: 'window_30d',
        level: 'not_covered',
        measured: 0,
        limit: 0,
        unit: 'bytes',
        anomalies: [],
        anomaly_total: 0,
      },
      {
        id: 'write_reliability',
        level: 'pass',
        measured: 0,
        limit: 600,
        unit: 'seconds',
        anomalies: [],
        anomaly_total: 0,
      },
      {
        id: 'state_anomalies',
        level: 'warn',
        measured: 1,
        limit: 0,
        unit: 'count',
        anomalies: [{ start: '2026-12-18T16:35:34Z', detail: 'external_modification' }],
        anomaly_total: 1,
      },
      {
        id: 'ledger_reconciliation',
        level: 'not_covered',
        measured: 0,
        limit: 2,
        unit: 'percent',
        anomalies: [],
        anomaly_total: 0,
      },
    ],
    gaps: [{ start: '2026-12-16T16:36:08Z', end: '2026-12-18T16:35:45Z', duration_sec: 172777 }],
    gap_total: 1,
    event_counts: { external_modification: 1, phase_change: 6 },
    summary: {
      total_raw_bytes: 0,
      total_estimated_bytes: 0,
      avg_speed_kbps: 0,
      max_speed_kbps: 0,
      layer_share: {},
      max_window_usage: {
        hourly: {
          raw_bytes: 0,
          estimated_bytes: 0,
          budget_bytes: 0,
          upper_bound_bytes: 0,
          covered: false,
        },
        daily: {
          raw_bytes: 0,
          estimated_bytes: 0,
          budget_bytes: 0,
          upper_bound_bytes: 0,
          covered: false,
        },
        monthly: {
          raw_bytes: 0,
          estimated_bytes: 0,
          budget_bytes: 0,
          upper_bound_bytes: 0,
          covered: false,
        },
      },
      interval_count: 2,
    },
  };
}

function assertOnlyAllowedGets(recorded: RecordedRequest[], expectedHours = 48) {
  expect(recorded.length).toBeGreaterThan(0);
  const allowedUrls = new Set([
    '/transmission/helper/v1/status',
    '/transmission/helper/v1/upload-policy',
    `/transmission/helper/v1/upload-policy/audit/report?hours=${expectedHours}`,
  ]);
  for (const req of recorded) {
    expect(req.method).toBe('GET');
    expect(allowedUrls.has(req.url)).toBe(true);
  }
}

const activeClosers: Array<() => Promise<void>> = [];

afterEach(async () => {
  while (activeClosers.length > 0) {
    const close = activeClosers.pop();
    if (close) await close();
  }
});

describe('accept-nas CLI --audit-hours 解析', () => {
  it('默认 48 小时并支持合法边界 1..720，同时区分是否显式传入', () => {
    const implicit = parseArgs(['--url', 'http://127.0.0.1:9091']);
    expect(implicit.auditHours).toBe(48);
    expect(implicit.auditHoursExplicit).toBe(false);

    const explicitDefaultEq = parseArgs(['--url=http://127.0.0.1:9091', '--audit-hours=48']);
    expect(explicitDefaultEq.auditHours).toBe(48);
    expect(explicitDefaultEq.auditHoursExplicit).toBe(true);

    const explicitDefaultSpace = parseArgs([
      '--url',
      'http://127.0.0.1:9091',
      '--audit-hours',
      '48',
    ]);
    expect(explicitDefaultSpace.auditHours).toBe(48);
    expect(explicitDefaultSpace.auditHoursExplicit).toBe(true);

    const explicitMin = parseArgs(['--url=http://127.0.0.1:9091', '--audit-hours=1']);
    expect(explicitMin.auditHours).toBe(1);
    expect(explicitMin.auditHoursExplicit).toBe(true);

    const explicitMax = parseArgs(['--url=http://127.0.0.1:9091', '--audit-hours=720']);
    expect(explicitMax.auditHours).toBe(720);
    expect(explicitMax.auditHoursExplicit).toBe(true);

    const explicitSpace = parseArgs(['--url', 'http://127.0.0.1:9091', '--audit-hours', '24']);
    expect(explicitSpace.auditHours).toBe(24);
    expect(explicitSpace.auditHoursExplicit).toBe(true);
  });

  it('USAGE 说明显式传入 --audit-hours 时未取得报告将使验收失败', async () => {
    // @ts-expect-error scripts/accept-nas.mjs is plain ESM without declaration file
    const mod = (await import('../../scripts/accept-nas.mjs')) as { USAGE?: string };
    expect(typeof mod.USAGE).toBe('string');
    expect(mod.USAGE).toContain('--audit-hours');
    expect(mod.USAGE).toContain('显式');
    expect(mod.USAGE).toContain('失败');
  });

  it('非法 --audit-hours 值抛出错误', () => {
    for (const bad of [
      ['--audit-hours=0'],
      ['--audit-hours=721'],
      ['--audit-hours=-1'],
      ['--audit-hours=abc'],
      ['--audit-hours=12.5'],
      ['--audit-hours=1e2'],
      ['--audit-hours='],
      ['--audit-hours'],
    ]) {
      expect(() => parseArgs(['--url=http://127.0.0.1:9091', ...bad])).toThrow(/--audit-hours/);
    }
  });
});

describe('accept-nas 只读审计检查', () => {
  it('verdict=pass：通过，保持原验收通过状态，仅发出 GET 并附带免责声明', async () => {
    const srv = await startMockHelperServer((req, res) => {
      if (req.url === '/transmission/helper/v1/status') {
        sendJson(res, 200, {
          service: 'twui-helper',
          version: '1.1.0',
          api: 1,
          capabilities: ['relocation', 'upload-policy'],
        });
        return;
      }
      if (req.url === '/transmission/helper/v1/upload-policy') {
        sendJson(res, 200, { enabled: true, phase: 'active', status: 'ok' });
        return;
      }
      if (req.url === '/transmission/helper/v1/upload-policy/audit/report?hours=72') {
        sendJson(res, 200, makePassReport(72));
        return;
      }
      sendJson(res, 404, { error: { code: 'not_found' } });
    });
    activeClosers.push(srv.close);

    const audit = await checkUploadPolicyAudit(srv.baseUrl, {
      user: 'nas-user',
      password: 'nas-password',
      hours: 72,
    });

    assertOnlyAllowedGets(srv.recorded, 72);
    expect(srv.recorded.map((r) => r.url)).toEqual([
      '/transmission/helper/v1/status',
      '/transmission/helper/v1/upload-policy',
      '/transmission/helper/v1/upload-policy/audit/report?hours=72',
    ]);
    const expectedAuth = `Basic ${Buffer.from('nas-user:nas-password').toString('base64')}`;
    for (const req of srv.recorded) {
      expect(req.authorization).toBe(expectedAuth);
    }

    expect(audit.status).toBe('pass');
    expect(audit.verdict).toBe('pass');
    expect(audit.disclaimer).toBe(AUDIT_DISCLAIMER);
    expect(audit.findings.map((f: { id: string; level: string }) => [f.id, f.level])).toEqual([
      ['window_30d', 'not_covered'],
    ]);

    const report = applyAuditResultToReport({ ok: true }, audit);
    expect(report.ok).toBe(true);

    const lines = formatAuditSummaryLines(audit).join('\n');
    expect(lines).toContain('[PASS]');
    expect(lines).toContain('[NOT_COVERED] 30 天窗口用量');
    expect(lines).toContain(AUDIT_DISCLAIMER);
  });

  it('verdict=warn：不导致验收失败，但在控制台与报告明确标出警告且不显示为通过', async () => {
    const warnReport = makePassReport(48);
    warnReport.verdict = 'warn';
    warnReport.coverage_percent = 91.5;
    warnReport.checks[0] = {
      id: 'data_coverage',
      level: 'warn',
      measured: 91.5,
      limit: 95,
      unit: 'percent',
      anomalies: [
        { start: '2026-12-17T08:00:00Z', end: '2026-12-17T09:00:00Z', detail: 'gap 3600s' },
        { start: '2026-12-16T20:00:00Z', end: '2026-12-16T21:00:00Z', detail: 'gap 3600s' },
      ],
      anomaly_total: 2,
    };

    const srv = await startMockHelperServer((req, res) => {
      if (req.url === '/transmission/helper/v1/status') {
        sendJson(res, 200, { capabilities: ['relocation', 'upload-policy'] });
        return;
      }
      if (req.url === '/transmission/helper/v1/upload-policy') {
        sendJson(res, 200, { enabled: true, phase: 'active', status: 'ok' });
        return;
      }
      if (req.url === '/transmission/helper/v1/upload-policy/audit/report?hours=48') {
        sendJson(res, 200, warnReport);
        return;
      }
      sendJson(res, 404, {});
    });
    activeClosers.push(srv.close);

    const audit = await checkUploadPolicyAudit(srv.baseUrl, {
      user: 'nas-user',
      password: 'nas-password',
    });

    assertOnlyAllowedGets(srv.recorded, 48);
    expect(audit.status).toBe('warn');
    expect(audit.verdict).toBe('warn');
    expect(audit.message).not.toContain('通过');

    const covFinding = audit.findings.find((f: { id: string }) => f.id === 'data_coverage');
    expect(covFinding.level).toBe('warn');
    expect(covFinding.measuredDisplay).toBe('91.5%');
    expect(covFinding.limitDisplay).toBe('95%');
    expect(covFinding.earliestAnomalyAt).toBe('2026-12-16T20:00:00Z');
    expect(covFinding.anomalyTotal).toBe(2);

    const report = applyAuditResultToReport({ ok: true }, audit);
    expect(report.ok).toBe(true);

    const text = formatAuditSummaryLines(audit).join('\n');
    expect(text).toContain('[WARN]');
    expect(text).not.toContain('[PASS]');
    expect(text).not.toContain('通过');
    expect(text).toContain('2026-12-16T20:00:00Z');
    expect(text).toContain(AUDIT_DISCLAIMER);
  });

  it('verdict=insufficient：不导致验收失败，但明确标出数据不足且不显示为通过', async () => {
    const srv = await startMockHelperServer((req, res) => {
      if (req.url === '/transmission/helper/v1/status') {
        sendJson(res, 200, { capabilities: ['relocation', 'upload-policy'] });
        return;
      }
      if (req.url === '/transmission/helper/v1/upload-policy') {
        sendJson(res, 200, { enabled: true, phase: 'active', status: 'ok' });
        return;
      }
      if (req.url === '/transmission/helper/v1/upload-policy/audit/report?hours=48') {
        sendJson(res, 200, makeInsufficientSampleReport(48));
        return;
      }
      sendJson(res, 404, {});
    });
    activeClosers.push(srv.close);

    const audit = await checkUploadPolicyAudit(srv.baseUrl, {
      user: 'nas-user',
      password: 'nas-password',
    });

    assertOnlyAllowedGets(srv.recorded, 48);
    expect(audit.status).toBe('insufficient');
    expect(audit.verdict).toBe('insufficient');
    expect(audit.corruptLines).toBe(1);
    expect(audit.message).not.toContain('通过');

    const report = applyAuditResultToReport({ ok: true }, audit);
    expect(report.ok).toBe(true);

    const text = formatAuditSummaryLines(audit).join('\n');
    expect(text).toContain('[INSUFFICIENT]');
    expect(text).not.toContain('[PASS]');
    expect(text).not.toContain('通过');
    expect(text).toContain('数据覆盖率');
    expect(text).toContain('2026-12-16T16:36:08Z');
    expect(text).toContain('状态异常');
    expect(text).toContain('2026-12-18T16:35:34Z');
    expect(text).toContain('跳过残缺行 1 条');
    expect(text).toContain(AUDIT_DISCLAIMER);
  });

  it('verdict=fail：使验收失败（report.ok=false），逐项列出未通过项与易读单位换算', async () => {
    const failReport = makePassReport(48);
    failReport.verdict = 'fail';
    failReport.checks[1] = {
      id: 'unlimited_duration',
      level: 'fail',
      measured: 185,
      limit: 120,
      unit: 'seconds',
      anomalies: [
        { start: '2026-12-17T12:10:00Z', detail: 'unlimited 125s' },
        { start: '2026-12-17T06:05:00Z', detail: 'unlimited 60s' },
      ],
      anomaly_total: 2,
    };
    failReport.checks[4] = {
      id: 'window_24h',
      level: 'fail',
      measured: 14_500_000_000,
      limit: 12_850_000_000,
      unit: 'bytes',
      anomalies: [{ start: '2026-12-18T02:00:00Z', detail: 'exceeded upper bound' }],
      anomaly_total: 1,
    };

    const srv = await startMockHelperServer((req, res) => {
      if (req.url === '/transmission/helper/v1/status') {
        sendJson(res, 200, { capabilities: ['relocation', 'upload-policy'] });
        return;
      }
      if (req.url === '/transmission/helper/v1/upload-policy') {
        sendJson(res, 200, { enabled: true, phase: 'active', status: 'ok' });
        return;
      }
      if (req.url === '/transmission/helper/v1/upload-policy/audit/report?hours=48') {
        sendJson(res, 200, failReport);
        return;
      }
      sendJson(res, 404, {});
    });
    activeClosers.push(srv.close);

    const audit = await checkUploadPolicyAudit(srv.baseUrl, {
      user: 'nas-user',
      password: 'nas-password',
    });

    assertOnlyAllowedGets(srv.recorded, 48);
    expect(audit.status).toBe('fail');
    expect(audit.verdict).toBe('fail');

    const unlimited = audit.findings.find((f: { id: string }) => f.id === 'unlimited_duration');
    expect(unlimited.measuredDisplay).toBe('3 分钟 5 秒');
    expect(unlimited.limitDisplay).toBe('2 分钟');
    expect(unlimited.earliestAnomalyAt).toBe('2026-12-17T06:05:00Z');

    const win24h = audit.findings.find((f: { id: string }) => f.id === 'window_24h');
    expect(win24h.measuredDisplay).toBe('14.50 GB');
    expect(win24h.limitDisplay).toBe('12.85 GB');
    expect(win24h.earliestAnomalyAt).toBe('2026-12-18T02:00:00Z');

    const report = applyAuditResultToReport({ ok: true }, audit);
    expect(report.ok).toBe(false);

    const text = formatAuditSummaryLines(audit).join('\n');
    expect(text).toContain('[FAIL]');
    expect(text).toContain('3 分钟 5 秒');
    expect(text).toContain('14.50 GB');
    expect(text).toContain('12.85 GB');
    expect(text).toContain('2026-12-17T06:05:00Z');
    expect(text).toContain(AUDIT_DISCLAIMER);
  });

  it('旧版服务（capabilities 缺少 upload-policy）：标为跳过，不请求策略和审计接口', async () => {
    const srv = await startMockHelperServer((req, res) => {
      if (req.url === '/transmission/helper/v1/status') {
        sendJson(res, 200, { service: 'twui-helper', version: '1.0.0', api: 1 });
        return;
      }
      sendJson(res, 500, { error: { code: 'should_not_be_called' } });
    });
    activeClosers.push(srv.close);

    const audit = await checkUploadPolicyAudit(srv.baseUrl, {
      user: 'nas-user',
      password: 'nas-password',
    });

    assertOnlyAllowedGets(srv.recorded, 48);
    expect(srv.recorded.map((r) => r.url)).toEqual(['/transmission/helper/v1/status']);
    expect(audit.status).toBe('skipped');
    expect(audit.message).toContain('旧版');
    expect(applyAuditResultToReport({ ok: true }, audit).ok).toBe(true);
  });

  it('服务未安装（helperProbe=info 502/503/404）：未显式传入时直接跳过，502/503 提示含重新验收指引', async () => {
    const srv = await startMockHelperServer((_req, res) => {
      sendJson(res, 500, {});
    });
    activeClosers.push(srv.close);

    const expected502Hint =
      '旁路服务未安装或未运行；如已启用智能限流，请检查服务并用 --audit-hours=48 重新验收';

    for (const httpStatus of [502, 503]) {
      const audit = await checkUploadPolicyAudit(srv.baseUrl, {
        user: 'nas-user',
        password: 'nas-password',
        helperProbe: {
          status: 'info',
          httpStatus,
          message: '旁路服务未安装或未运行',
        },
      });

      expect(srv.recorded).toHaveLength(0);
      expect(audit.status).toBe('skipped');
      expect(audit.message).toContain(expected502Hint);
      expect(applyAuditResultToReport({ ok: true }, audit).ok).toBe(true);
    }

    const audit404 = await checkUploadPolicyAudit(srv.baseUrl, {
      user: 'nas-user',
      password: 'nas-password',
      helperProbe: {
        status: 'info',
        httpStatus: 404,
        message: '登录入口为 v1 模板，未包含旁路服务路由',
      },
    });
    expect(srv.recorded).toHaveLength(0);
    expect(audit404.status).toBe('skipped');
    expect(audit404.message).toContain('登录入口为 v1 模板，未包含旁路服务路由');
    expect(applyAuditResultToReport({ ok: true }, audit404).ok).toBe(true);
  });

  it('策略未启用且无审计数据：标为跳过，不影响原结论', async () => {
    const emptyReport = makeInsufficientSampleReport(48);
    emptyReport.corrupt_lines = 0;
    emptyReport.event_counts = {};
    emptyReport.summary.interval_count = 0;

    const srv = await startMockHelperServer((req, res) => {
      if (req.url === '/transmission/helper/v1/status') {
        sendJson(res, 200, { capabilities: ['relocation', 'upload-policy'] });
        return;
      }
      if (req.url === '/transmission/helper/v1/upload-policy') {
        sendJson(res, 200, { enabled: false, phase: 'off', status: 'off' });
        return;
      }
      if (req.url === '/transmission/helper/v1/upload-policy/audit/report?hours=48') {
        sendJson(res, 200, emptyReport);
        return;
      }
      sendJson(res, 404, {});
    });
    activeClosers.push(srv.close);

    const audit = await checkUploadPolicyAudit(srv.baseUrl, {
      user: 'nas-user',
      password: 'nas-password',
    });

    assertOnlyAllowedGets(srv.recorded, 48);
    expect(audit.status).toBe('skipped');
    expect(audit.message).toContain('未启用');
    expect(applyAuditResultToReport({ ok: true }, audit).ok).toBe(true);
  });

  it('策略已关闭但时段内有审计数据：仍给出审计报告并按 verdict 生效', async () => {
    const failReport = makePassReport(48);
    failReport.verdict = 'fail';
    failReport.checks[1] = {
      id: 'unlimited_duration',
      level: 'fail',
      measured: 300,
      limit: 120,
      unit: 'seconds',
      anomalies: [{ start: '2026-12-17T10:00:00Z', detail: 'unlimited 300s' }],
      anomaly_total: 1,
    };

    const srv = await startMockHelperServer((req, res) => {
      if (req.url === '/transmission/helper/v1/status') {
        sendJson(res, 200, { capabilities: ['relocation', 'upload-policy'] });
        return;
      }
      if (req.url === '/transmission/helper/v1/upload-policy') {
        sendJson(res, 200, { enabled: false, phase: 'off', status: 'off' });
        return;
      }
      if (req.url === '/transmission/helper/v1/upload-policy/audit/report?hours=48') {
        sendJson(res, 200, failReport);
        return;
      }
      sendJson(res, 404, {});
    });
    activeClosers.push(srv.close);

    const audit = await checkUploadPolicyAudit(srv.baseUrl, {
      user: 'nas-user',
      password: 'nas-password',
    });

    assertOnlyAllowedGets(srv.recorded, 48);
    expect(audit.status).toBe('fail');
    expect(audit.verdict).toBe('fail');
    expect(audit.message).toContain('策略当前已关闭');
    expect(applyAuditResultToReport({ ok: true }, audit).ok).toBe(false);
  });

  it('HTTP 401：标为警告，不得当作通过', async () => {
    const srv = await startMockHelperServer((_req, res) => {
      sendJson(res, 401, { error: { code: 'unauthorized', message: 'bad credentials' } });
    });
    activeClosers.push(srv.close);

    const audit = await checkUploadPolicyAudit(srv.baseUrl, {
      user: 'nas-user',
      password: 'wrong-password',
    });

    assertOnlyAllowedGets(srv.recorded, 48);
    expect(audit.status).toBe('warn');
    expect(audit.verdict).toBeNull();
    expect(audit.message).toContain('401');
    expect(applyAuditResultToReport({ ok: true }, audit).ok).toBe(true);
  });

  it('HTTP 502：标为警告，不得跳过或当作通过', async () => {
    const srv = await startMockHelperServer((req, res) => {
      if (req.url === '/transmission/helper/v1/status') {
        sendJson(res, 200, { capabilities: ['relocation', 'upload-policy'] });
        return;
      }
      sendJson(res, 502, {
        error: { code: 'upstream_unavailable', message: 'transmission unreachable' },
      });
    });
    activeClosers.push(srv.close);

    const audit = await checkUploadPolicyAudit(srv.baseUrl, {
      user: 'nas-user',
      password: 'nas-password',
    });

    assertOnlyAllowedGets(srv.recorded, 48);
    expect(audit.status).toBe('warn');
    expect(audit.verdict).toBeNull();
    expect(audit.message).toContain('502');
    expect(audit.message).toContain('upstream_unavailable');
    expect(applyAuditResultToReport({ ok: true }, audit).ok).toBe(true);
  });

  it('请求超时：标为警告并说明超时', async () => {
    const pendingResponses: http.ServerResponse[] = [];
    const srv = await startMockHelperServer((req, res) => {
      if (req.url === '/transmission/helper/v1/status') {
        sendJson(res, 200, { capabilities: ['relocation', 'upload-policy'] });
        return;
      }
      if (req.url === '/transmission/helper/v1/upload-policy') {
        sendJson(res, 200, { enabled: true, phase: 'active', status: 'ok' });
        return;
      }
      // Deliberately hold the audit report response past timeoutMs.
      pendingResponses.push(res);
    });
    activeClosers.push(async () => {
      for (const r of pendingResponses) {
        if (!r.writableEnded) r.destroy();
      }
      await srv.close();
    });

    const audit = await checkUploadPolicyAudit(srv.baseUrl, {
      user: 'nas-user',
      password: 'nas-password',
      timeoutMs: 80,
    });

    assertOnlyAllowedGets(srv.recorded, 48);
    expect(audit.status).toBe('warn');
    expect(audit.verdict).toBeNull();
    expect(audit.message).toContain('超时');
    expect(applyAuditResultToReport({ ok: true }, audit).ok).toBe(true);
  });

  it('畸形 JSON 与结构不符的报告：均标为警告，不得当作通过', async () => {
    const srv1 = await startMockHelperServer((req, res) => {
      if (req.url === '/transmission/helper/v1/status') {
        sendJson(res, 200, { capabilities: ['relocation', 'upload-policy'] });
        return;
      }
      if (req.url === '/transmission/helper/v1/upload-policy') {
        sendJson(res, 200, { enabled: true, phase: 'active', status: 'ok' });
        return;
      }
      res.writeHead(200, { 'Content-Type': 'application/json' });
      res.end('{not valid json');
    });
    activeClosers.push(srv1.close);

    const audit1 = await checkUploadPolicyAudit(srv1.baseUrl, {
      user: 'nas-user',
      password: 'nas-password',
    });
    assertOnlyAllowedGets(srv1.recorded, 48);
    expect(audit1.status).toBe('warn');
    expect(audit1.message).toContain('JSON');

    const srv2 = await startMockHelperServer((req, res) => {
      if (req.url === '/transmission/helper/v1/status') {
        sendJson(res, 200, { capabilities: ['relocation', 'upload-policy'] });
        return;
      }
      if (req.url === '/transmission/helper/v1/upload-policy') {
        sendJson(res, 200, { enabled: true, phase: 'active', status: 'ok' });
        return;
      }
      sendJson(res, 200, { verdict: 'unknown_verdict', checks: 'not-an-array' });
    });
    activeClosers.push(srv2.close);

    const audit2 = await checkUploadPolicyAudit(srv2.baseUrl, {
      user: 'nas-user',
      password: 'nas-password',
    });
    assertOnlyAllowedGets(srv2.recorded, 48);
    expect(audit2.status).toBe('warn');
    expect(audit2.message).toContain('格式不符');
  });

  it('脱敏：报告 JSON 与控制台摘要不得包含用户名、密码、base64 凭据、URL 或 IP', async () => {
    const secretUser = 'secret-nas-admin';
    const secretPass = 'Sup3r$ecretPass!99';
    const secretB64 = Buffer.from(`${secretUser}:${secretPass}`).toString('base64');

    const leakyReport = makeInsufficientSampleReport(48);
    leakyReport.checks[7].anomalies = [
      {
        start: '2026-12-18T16:35:34Z',
        detail: `leaked ${secretUser} ${secretPass} Authorization: Basic ${secretB64} http://192.168.1.99:9091/rpc 10.0.0.5`,
      },
    ];

    const srv = await startMockHelperServer((req, res) => {
      if (req.url === '/transmission/helper/v1/status') {
        sendJson(res, 200, { capabilities: ['relocation', 'upload-policy'] });
        return;
      }
      if (req.url === '/transmission/helper/v1/upload-policy') {
        sendJson(res, 200, { enabled: true, phase: 'active', status: 'ok' });
        return;
      }
      if (req.url === '/transmission/helper/v1/upload-policy/audit/report?hours=48') {
        sendJson(res, 200, leakyReport);
        return;
      }
      sendJson(res, 404, {});
    });
    activeClosers.push(srv.close);

    const audit = await checkUploadPolicyAudit(srv.baseUrl, {
      user: secretUser,
      password: secretPass,
    });

    assertOnlyAllowedGets(srv.recorded, 48);
    const serialized = JSON.stringify(audit);
    const consoleText = formatAuditSummaryLines(audit).join('\n');

    for (const haystack of [serialized, consoleText]) {
      expect(haystack).not.toContain(secretUser);
      expect(haystack).not.toContain(secretPass);
      expect(haystack).not.toContain(secretB64);
      expect(haystack).not.toContain('192.168.1.99');
      expect(haystack).not.toContain('10.0.0.5');
      expect(haystack).not.toContain('127.0.0.1');
      expect(haystack).not.toContain('http://');
    }
  });
});

describe('accept-nas 显式 --audit-hours 强制审计检查', () => {
  it('显式传入时服务未安装（helperProbe 404）：验收失败并说明原因', async () => {
    const srv = await startMockHelperServer((_req, res) => {
      sendJson(res, 500, {});
    });
    activeClosers.push(srv.close);

    const audit = await checkUploadPolicyAudit(srv.baseUrl, {
      user: 'nas-user',
      password: 'nas-password',
      hours: 48,
      required: true,
      helperProbe: {
        status: 'info',
        httpStatus: 404,
        message: '登录入口为 v1 模板，未包含旁路服务路由',
      },
    });

    expect(srv.recorded).toHaveLength(0);
    expect(audit.status).toBe('fail');
    expect(audit.verdict).toBeNull();
    expect(audit.message).toContain('已要求审计，但未取得报告：');
    expect(audit.message).toContain('v1 模板');
    expect(applyAuditResultToReport({ ok: true }, audit).ok).toBe(false);
    expect(formatAuditSummaryLines(audit).join('\n')).toContain('[FAIL]');
  });

  it('显式传入时 /health 返回 502/503 或接口返回 502：验收失败并说明原因', async () => {
    const srv = await startMockHelperServer((req, res) => {
      if (req.url === '/transmission/helper/v1/status') {
        sendJson(res, 200, { capabilities: ['relocation', 'upload-policy'] });
        return;
      }
      sendJson(res, 502, {
        error: { code: 'upstream_unavailable', message: 'transmission unreachable' },
      });
    });
    activeClosers.push(srv.close);

    for (const httpStatus of [502, 503]) {
      const probeAudit = await checkUploadPolicyAudit(srv.baseUrl, {
        user: 'nas-user',
        password: 'nas-password',
        hours: 48,
        required: true,
        helperProbe: {
          status: 'info',
          httpStatus,
          message: '旁路服务未安装或未运行',
        },
      });
      expect(srv.recorded).toHaveLength(0);
      expect(probeAudit.status).toBe('fail');
      expect(probeAudit.verdict).toBeNull();
      expect(probeAudit.message).toContain('已要求审计，但未取得报告：');
      expect(probeAudit.message).toContain(String(httpStatus));
      expect(applyAuditResultToReport({ ok: true }, probeAudit).ok).toBe(false);
    }

    const apiAudit = await checkUploadPolicyAudit(srv.baseUrl, {
      user: 'nas-user',
      password: 'nas-password',
      hours: 48,
      required: true,
    });
    assertOnlyAllowedGets(srv.recorded, 48);
    expect(apiAudit.status).toBe('fail');
    expect(apiAudit.verdict).toBeNull();
    expect(apiAudit.message).toContain('已要求审计，但未取得报告：');
    expect(apiAudit.message).toContain('502');
    expect(applyAuditResultToReport({ ok: true }, apiAudit).ok).toBe(false);
  });

  it('显式传入时旧版服务（capabilities 缺少 upload-policy）：验收失败', async () => {
    const srv = await startMockHelperServer((req, res) => {
      if (req.url === '/transmission/helper/v1/status') {
        sendJson(res, 200, { service: 'twui-helper', version: '1.0.0', api: 1 });
        return;
      }
      sendJson(res, 500, {});
    });
    activeClosers.push(srv.close);

    const audit = await checkUploadPolicyAudit(srv.baseUrl, {
      user: 'nas-user',
      password: 'nas-password',
      hours: 48,
      required: true,
    });

    assertOnlyAllowedGets(srv.recorded, 48);
    expect(audit.status).toBe('fail');
    expect(audit.verdict).toBeNull();
    expect(audit.message).toContain('已要求审计，但未取得报告：');
    expect(audit.message).toContain('旧版');
    expect(applyAuditResultToReport({ ok: true }, audit).ok).toBe(false);
  });

  it('显式传入时策略未启用且无审计数据：验收失败', async () => {
    const emptyReport = makeInsufficientSampleReport(48);
    emptyReport.corrupt_lines = 0;
    emptyReport.event_counts = {};
    emptyReport.summary.interval_count = 0;

    const srv = await startMockHelperServer((req, res) => {
      if (req.url === '/transmission/helper/v1/status') {
        sendJson(res, 200, { capabilities: ['relocation', 'upload-policy'] });
        return;
      }
      if (req.url === '/transmission/helper/v1/upload-policy') {
        sendJson(res, 200, { enabled: false, phase: 'off', status: 'off' });
        return;
      }
      if (req.url === '/transmission/helper/v1/upload-policy/audit/report?hours=48') {
        sendJson(res, 200, emptyReport);
        return;
      }
      sendJson(res, 404, {});
    });
    activeClosers.push(srv.close);

    const audit = await checkUploadPolicyAudit(srv.baseUrl, {
      user: 'nas-user',
      password: 'nas-password',
      hours: 48,
      required: true,
    });

    assertOnlyAllowedGets(srv.recorded, 48);
    expect(audit.status).toBe('fail');
    expect(audit.verdict).toBeNull();
    expect(audit.message).toContain('已要求审计，但未取得报告：');
    expect(audit.message).toContain('未启用');
    expect(applyAuditResultToReport({ ok: true }, audit).ok).toBe(false);
  });

  it('显式传入时 HTTP 401：验收失败', async () => {
    const srv = await startMockHelperServer((_req, res) => {
      sendJson(res, 401, { error: { code: 'unauthorized', message: 'bad credentials' } });
    });
    activeClosers.push(srv.close);

    const audit = await checkUploadPolicyAudit(srv.baseUrl, {
      user: 'nas-user',
      password: 'wrong-password',
      hours: 48,
      required: true,
    });

    assertOnlyAllowedGets(srv.recorded, 48);
    expect(audit.status).toBe('fail');
    expect(audit.verdict).toBeNull();
    expect(audit.message).toContain('已要求审计，但未取得报告：');
    expect(audit.message).toContain('401');
    expect(applyAuditResultToReport({ ok: true }, audit).ok).toBe(false);
  });

  it('显式传入时请求超时：验收失败', async () => {
    const pendingResponses: http.ServerResponse[] = [];
    const srv = await startMockHelperServer((req, res) => {
      if (req.url === '/transmission/helper/v1/status') {
        sendJson(res, 200, { capabilities: ['relocation', 'upload-policy'] });
        return;
      }
      if (req.url === '/transmission/helper/v1/upload-policy') {
        sendJson(res, 200, { enabled: true, phase: 'active', status: 'ok' });
        return;
      }
      pendingResponses.push(res);
    });
    activeClosers.push(async () => {
      for (const r of pendingResponses) {
        if (!r.writableEnded) r.destroy();
      }
      await srv.close();
    });

    const audit = await checkUploadPolicyAudit(srv.baseUrl, {
      user: 'nas-user',
      password: 'nas-password',
      hours: 48,
      required: true,
      timeoutMs: 80,
    });

    assertOnlyAllowedGets(srv.recorded, 48);
    expect(audit.status).toBe('fail');
    expect(audit.verdict).toBeNull();
    expect(audit.message).toContain('已要求审计，但未取得报告：');
    expect(audit.message).toContain('超时');
    expect(applyAuditResultToReport({ ok: true }, audit).ok).toBe(false);
  });

  it('显式传入时畸形 JSON 与结构不符的报告：均导致验收失败', async () => {
    const srv1 = await startMockHelperServer((req, res) => {
      if (req.url === '/transmission/helper/v1/status') {
        sendJson(res, 200, { capabilities: ['relocation', 'upload-policy'] });
        return;
      }
      if (req.url === '/transmission/helper/v1/upload-policy') {
        sendJson(res, 200, { enabled: true, phase: 'active', status: 'ok' });
        return;
      }
      res.writeHead(200, { 'Content-Type': 'application/json' });
      res.end('{not valid json');
    });
    activeClosers.push(srv1.close);

    const audit1 = await checkUploadPolicyAudit(srv1.baseUrl, {
      user: 'nas-user',
      password: 'nas-password',
      hours: 48,
      required: true,
    });
    assertOnlyAllowedGets(srv1.recorded, 48);
    expect(audit1.status).toBe('fail');
    expect(audit1.verdict).toBeNull();
    expect(audit1.message).toContain('已要求审计，但未取得报告：');
    expect(audit1.message).toContain('JSON');
    expect(applyAuditResultToReport({ ok: true }, audit1).ok).toBe(false);

    const srv2 = await startMockHelperServer((req, res) => {
      if (req.url === '/transmission/helper/v1/status') {
        sendJson(res, 200, { capabilities: ['relocation', 'upload-policy'] });
        return;
      }
      if (req.url === '/transmission/helper/v1/upload-policy') {
        sendJson(res, 200, { enabled: true, phase: 'active', status: 'ok' });
        return;
      }
      sendJson(res, 200, { verdict: 'unknown_verdict', checks: 'not-an-array' });
    });
    activeClosers.push(srv2.close);

    const audit2 = await checkUploadPolicyAudit(srv2.baseUrl, {
      user: 'nas-user',
      password: 'nas-password',
      hours: 48,
      required: true,
    });
    assertOnlyAllowedGets(srv2.recorded, 48);
    expect(audit2.status).toBe('fail');
    expect(audit2.verdict).toBeNull();
    expect(audit2.message).toContain('已要求审计，但未取得报告：');
    expect(audit2.message).toContain('格式不符');
    expect(applyAuditResultToReport({ ok: true }, audit2).ok).toBe(false);
  });

  it('显式传入且取得报告：pass/warn/insufficient 不失败并明确标出，fail 使验收失败', async () => {
    const warnReport = makePassReport(48);
    warnReport.verdict = 'warn';
    warnReport.checks[0] = {
      id: 'data_coverage',
      level: 'warn',
      measured: 90,
      limit: 95,
      unit: 'percent',
      anomalies: [{ start: '2026-12-17T08:00:00Z', detail: 'gap 3600s' }],
      anomaly_total: 1,
    };

    const failReport = makePassReport(48);
    failReport.verdict = 'fail';
    failReport.checks[1] = {
      id: 'unlimited_duration',
      level: 'fail',
      measured: 200,
      limit: 120,
      unit: 'seconds',
      anomalies: [{ start: '2026-12-17T10:00:00Z', detail: 'unlimited 200s' }],
      anomaly_total: 1,
    };

    const cases: Array<{
      verdict: 'pass' | 'warn' | 'insufficient' | 'fail';
      reportData: MockAuditReport;
      expectedOk: boolean;
      expectedTag: string;
    }> = [
      { verdict: 'pass', reportData: makePassReport(48), expectedOk: true, expectedTag: '[PASS]' },
      { verdict: 'warn', reportData: warnReport, expectedOk: true, expectedTag: '[WARN]' },
      {
        verdict: 'insufficient',
        reportData: makeInsufficientSampleReport(48),
        expectedOk: true,
        expectedTag: '[INSUFFICIENT]',
      },
      { verdict: 'fail', reportData: failReport, expectedOk: false, expectedTag: '[FAIL]' },
    ];

    for (const c of cases) {
      const srv = await startMockHelperServer((req, res) => {
        if (req.url === '/transmission/helper/v1/status') {
          sendJson(res, 200, { capabilities: ['relocation', 'upload-policy'] });
          return;
        }
        if (req.url === '/transmission/helper/v1/upload-policy') {
          sendJson(res, 200, { enabled: true, phase: 'active', status: 'ok' });
          return;
        }
        if (req.url === '/transmission/helper/v1/upload-policy/audit/report?hours=48') {
          sendJson(res, 200, c.reportData);
          return;
        }
        sendJson(res, 404, {});
      });
      activeClosers.push(srv.close);

      const audit = await checkUploadPolicyAudit(srv.baseUrl, {
        user: 'nas-user',
        password: 'nas-password',
        hours: 48,
        required: true,
      });

      assertOnlyAllowedGets(srv.recorded, 48);
      expect(audit.status).toBe(c.verdict);
      expect(audit.verdict).toBe(c.verdict);
      expect(applyAuditResultToReport({ ok: true }, audit).ok).toBe(c.expectedOk);
      const summaryText = formatAuditSummaryLines(audit).join('\n');
      expect(summaryText).toContain(c.expectedTag);
    }
  });
});
