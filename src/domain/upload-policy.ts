export type UploadPolicyPhase = 'off' | 'enabling' | 'active' | 'restoring';

export type UploadPolicyStatus =
  | 'off'
  | 'enabling'
  | 'restoring'
  | 'ok'
  | 'ledger_reset'
  | 'ineffective'
  | 'overridden'
  | 'unreachable'
  | 'target_mismatch'
  | 'snapshot_invalid'
  | (string & {});

export type UploadPolicyWarning =
  | 'ledger_reset'
  | 'alt_speed_time_enabled'
  | 'unrestricted_torrents'
  | 'audit_write_failed'
  | (string & {});

export type UploadPolicyLimitingLayer =
  | ''
  | 'throttled_mode'
  | 'instant'
  | 'period'
  | 'hourly'
  | 'sustained_cooldown'
  | 'sustained_daily'
  | 'daily'
  | 'monthly'
  | (string & {});

export type UploadPolicyEffectiveSource = '' | 'policy' | 'normal' | 'alt_speed' | (string & {});

export type UploadPolicyAvailability =
  | 'unknown'
  | 'absent'
  | 'offline'
  | 'unauthorized'
  | 'incompatible'
  | 'unsupported'
  | 'upstream_unavailable'
  | 'ready';

export interface PeriodSlot {
  start_hour: number;
  end_hour: number;
  max_kbps: number;
  budget_percent: number;
}

export interface InstantRuleConfig {
  enabled: boolean;
  max_kbps: number;
}

export interface PeriodsRuleConfig {
  enabled: boolean;
  slots: PeriodSlot[];
}

export interface WindowBudgetRuleConfig {
  enabled: boolean;
  budget_bytes: number;
}

export interface SustainedRuleConfig {
  enabled: boolean;
  high_speed_kbps: number;
  window_minutes: number;
  trigger_minutes: number;
  cooldown_minutes: number;
  daily_high_speed_minutes: number;
}

export interface MultiDayRuleConfig {
  enabled: boolean;
  threshold_percent: number;
  consecutive_days: number;
  factor: number;
}

export interface PeerLimitRuleConfig {
  enabled: boolean;
  max_peers: number;
}

export interface UploadPolicyConfig {
  floor_kbps: number;
  instant: InstantRuleConfig;
  periods: PeriodsRuleConfig;
  hourly: WindowBudgetRuleConfig;
  sustained: SustainedRuleConfig;
  daily: WindowBudgetRuleConfig;
  multi_day: MultiDayRuleConfig;
  monthly: WindowBudgetRuleConfig;
  peer_limit: PeerLimitRuleConfig;
}

export interface UploadPolicyConfigPatch {
  floor_kbps?: number;
  instant?: Partial<InstantRuleConfig>;
  periods?: Partial<PeriodsRuleConfig>;
  hourly?: Partial<WindowBudgetRuleConfig>;
  sustained?: Partial<SustainedRuleConfig>;
  daily?: Partial<WindowBudgetRuleConfig>;
  multi_day?: Partial<MultiDayRuleConfig>;
  monthly?: Partial<WindowBudgetRuleConfig>;
  peer_limit?: Partial<PeerLimitRuleConfig>;
}

export interface UploadPolicyPatchRequest {
  enabled?: boolean;
  accept_alt_override?: boolean;
  throttled_mode?: boolean;
  skip_recovery?: boolean;
  reset_defaults?: boolean;
  target_mismatch_action?: 'confirm_same_instance' | 'discard_snapshot';
  snapshot_invalid_action?: 'accept_current';
  config?: UploadPolicyConfigPatch;
}

export interface RuleWindowEval {
  raw_bytes: number;
  estimated_bytes: number;
  budget_bytes: number;
  base_budget_bytes: number;
  allowed_kbps: number;
  start_hour?: number;
  end_hour?: number;
}

export interface UploadPolicyRuntime {
  target_speed_kbps: number;
  target_peer_limit: number;
  limiting_layer?: UploadPolicyLimitingLayer;
  at_floor: boolean;
  effective_speed_kbps: number;
  effective_unlimited: boolean;
  effective_source?: UploadPolicyEffectiveSource;
  observed_at?: string;
  last_written_speed_kbps: number;
  last_written_peer_limit: number;
  last_written_at?: string;
  actual_speed_kbps: number;
  unrestricted_torrents: number;
  cooldown_until?: string;
  multi_day_halved: boolean;
  day_budget_factor: number;
  month_budget_factor: number;
  ledger_reset: boolean;
  ledger_reset_until?: string;
  last_error?: string;
}

export interface UploadPolicyWindows {
  period?: RuleWindowEval;
  hourly?: RuleWindowEval;
  daily?: RuleWindowEval;
  monthly?: RuleWindowEval;
}

export interface UploadPolicyRecovery {
  active: boolean;
  week: number;
  factor: number;
  started_at?: string;
  ends_at?: string;
}

export interface OriginalSessionSnapshot {
  rpc_url: string;
  speed_limit_up: number;
  speed_limit_up_enabled: boolean;
  peer_limit_global: number;
  captured_at: string;
}

export interface UploadPolicyResponse {
  enabled: boolean;
  phase: UploadPolicyPhase;
  status: UploadPolicyStatus;
  throttled_mode: boolean;
  config: UploadPolicyConfig;
  runtime: UploadPolicyRuntime;
  windows: UploadPolicyWindows;
  recovery: UploadPolicyRecovery;
  original_snapshot?: OriginalSessionSnapshot;
  warnings: UploadPolicyWarning[];
}

export interface UploadPolicyHistoryItem {
  date: string;
  raw_bytes: number;
  estimated_bytes: number;
  estimated_raw_bytes: number;
  has_estimated: boolean;
}

export interface UploadPolicyHistoryResponse {
  days: number;
  items: UploadPolicyHistoryItem[];
}

export type AuditVerdict = 'pass' | 'warn' | 'fail' | 'insufficient' | (string & {});
export type AuditCheckLevel = 'pass' | 'warn' | 'fail' | 'not_covered' | (string & {});

export interface AuditAnomaly {
  start: string;
  end?: string;
  measured?: number;
  limit?: number;
  detail?: string;
}

export interface AuditGap {
  start: string;
  end: string;
  duration_sec: number;
}

export interface AuditCheckResult {
  id: string;
  level: AuditCheckLevel;
  measured: number;
  limit: number;
  unit: string;
  anomalies: AuditAnomaly[];
  anomaly_total: number;
}

export interface AuditWindowPeak {
  raw_bytes: number;
  estimated_bytes: number;
  budget_bytes: number;
  upper_bound_bytes: number;
  covered: boolean;
}

export interface AuditMaxWindowUsage {
  hourly: AuditWindowPeak;
  daily: AuditWindowPeak;
  monthly: AuditWindowPeak;
}

export interface AuditReportSummary {
  total_raw_bytes: number;
  total_estimated_bytes: number;
  avg_speed_kbps: number;
  max_speed_kbps: number;
  layer_share: Record<string, number>;
  max_window_usage: AuditMaxWindowUsage;
  interval_count: number;
}

export interface AuditReport {
  v: number;
  generated_at: string;
  verdict: AuditVerdict;
  requested_hours: number;
  requested_start: string;
  requested_end: string;
  covered_start?: string;
  covered_end?: string;
  active_seconds: number;
  covered_seconds: number;
  coverage_percent: number;
  corrupt_lines: number;
  checks: AuditCheckResult[];
  gaps: AuditGap[];
  gap_total: number;
  event_counts: Record<string, number>;
  summary: AuditReportSummary;
}

export const UPLOAD_POLICY_MANAGED_FIELDS = [
  'speed-limit-up',
  'speed-limit-up-enabled',
  'peer-limit-global',
] as const;

export const UPLOAD_POLICY_ALT_SPEED_FIELDS = [
  'alt-speed-enabled',
  'alt-speed-time-enabled',
] as const;

export const UPLOAD_POLICY_FILTERED_SESSION_FIELDS = [
  ...UPLOAD_POLICY_MANAGED_FIELDS,
  ...UPLOAD_POLICY_ALT_SPEED_FIELDS,
] as const;

const FILTERED_FIELD_SET = new Set<string>(UPLOAD_POLICY_FILTERED_SESSION_FIELDS);

export const ALL_LIMITING_LAYERS = [
  'throttled_mode',
  'instant',
  'period',
  'hourly',
  'sustained_cooldown',
  'sustained_daily',
  'daily',
  'monthly',
] as const;

// Decimal units per D2: 1 KB = 1000 B, 1 GB = 10^9 B.
export const POLICY_BYTES_PER_KB = 1_000;
export const POLICY_BYTES_PER_MB = 1_000_000;
export const POLICY_BYTES_PER_GB = 1_000_000_000;
export const POLICY_BYTES_PER_TB = 1_000_000_000_000;

export const MIN_FLOOR_KBPS = 10;
export const MAX_FLOOR_KBPS = 1000;
export const MIN_POLICY_SPEED_KBPS = 10;
export const MAX_POLICY_SPEED_KBPS = 1_000_000;
export const MAX_POLICY_PEER_LIMIT = 65535;
export const MAX_BUDGET_BYTES = 1_000_000_000_000_000; // 1 PB
export const RECOVERY_WEEK1_FACTOR = 0.4;

export function defaultUploadPolicyConfig(): UploadPolicyConfig {
  return {
    floor_kbps: 30,
    instant: { enabled: true, max_kbps: 500 },
    periods: {
      enabled: true,
      slots: [
        { start_hour: 0, end_hour: 7, max_kbps: 500, budget_percent: 40 },
        { start_hour: 7, end_hour: 18, max_kbps: 400, budget_percent: 40 },
        { start_hour: 18, end_hour: 24, max_kbps: 150, budget_percent: 20 },
      ],
    },
    hourly: { enabled: true, budget_bytes: 1_000_000_000 },
    sustained: {
      enabled: true,
      high_speed_kbps: 200,
      window_minutes: 75,
      trigger_minutes: 60,
      cooldown_minutes: 30,
      daily_high_speed_minutes: 240,
    },
    daily: { enabled: true, budget_bytes: 10_000_000_000 },
    multi_day: {
      enabled: true,
      threshold_percent: 75,
      consecutive_days: 2,
      factor: 0.5,
    },
    monthly: { enabled: true, budget_bytes: 250_000_000_000 },
    peer_limit: { enabled: true, max_peers: 200 },
  };
}

export function clonePolicyConfig(cfg: UploadPolicyConfig): UploadPolicyConfig {
  return {
    floor_kbps: cfg.floor_kbps,
    instant: { ...cfg.instant },
    periods: {
      enabled: cfg.periods.enabled,
      slots: cfg.periods.slots.map((slot) => ({ ...slot })),
    },
    hourly: { ...cfg.hourly },
    sustained: { ...cfg.sustained },
    daily: { ...cfg.daily },
    multi_day: { ...cfg.multi_day },
    monthly: { ...cfg.monthly },
    peer_limit: { ...cfg.peer_limit },
  };
}

export function isPolicyManagedPhase(phase: UploadPolicyPhase | undefined): boolean {
  return phase === 'enabling' || phase === 'active' || phase === 'restoring';
}

/**
 * Fail-closed managed determination:
 * - If latest policy response is in enabling/active/restoring -> managed.
 * - If policy was previously known to be managed and current availability cannot confirm 'off' -> managed.
 */
export function isPolicyManagedState(input: {
  policy?: UploadPolicyResponse;
  knownManaged: boolean;
  availability: UploadPolicyAvailability;
  saving?: boolean;
}): boolean {
  if (input.saving) {
    return true;
  }
  if (input.policy && isPolicyManagedPhase(input.policy.phase)) {
    return true;
  }
  if (input.knownManaged) {
    if (input.availability === 'ready' && input.policy?.phase === 'off') {
      return false;
    }
    return true;
  }
  return false;
}

export type OffEffectiveLimit =
  | { kind: 'unknown' }
  | { kind: 'speed'; kbps: number; source: 'alt_speed' | 'normal' }
  | { kind: 'unlimited'; source: 'alt_speed' | 'normal' };

export function deriveOffEffectiveLimit(session?: Record<string, unknown>): OffEffectiveLimit {
  if (!session) return { kind: 'unknown' };
  if (session['alt-speed-enabled'] === true) {
    const altUp = session['alt-speed-up'];
    if (typeof altUp === 'number' && Number.isFinite(altUp) && altUp > 0) {
      return { kind: 'speed', kbps: altUp, source: 'alt_speed' };
    }
    return { kind: 'unlimited', source: 'alt_speed' };
  }
  if (session['speed-limit-up-enabled'] === true) {
    const normalUp = session['speed-limit-up'];
    if (typeof normalUp === 'number' && Number.isFinite(normalUp) && normalUp > 0) {
      return { kind: 'speed', kbps: normalUp, source: 'normal' };
    }
    return { kind: 'unlimited', source: 'normal' };
  }
  return { kind: 'unlimited', source: 'normal' };
}

export function isFilteredSessionField(key: string): boolean {
  return FILTERED_FIELD_SET.has(key);
}

export function hasFilteredSessionFields(patch: Record<string, unknown>): boolean {
  return Object.keys(patch).some((key) => FILTERED_FIELD_SET.has(key));
}

export function filterManagedSessionPatch(
  patch: Record<string, unknown>,
  managed: boolean,
): { filtered: Record<string, unknown>; omitted: string[] } {
  if (!managed) {
    return { filtered: { ...patch }, omitted: [] };
  }
  const filtered: Record<string, unknown> = {};
  const omitted: string[] = [];
  for (const [key, value] of Object.entries(patch)) {
    if (FILTERED_FIELD_SET.has(key)) {
      omitted.push(key);
    } else {
      filtered[key] = value;
    }
  }
  return { filtered, omitted };
}

export function formatPolicyBytes(bytes: number): string {
  if (!Number.isFinite(bytes) || bytes < 0) return '0 B';
  if (bytes >= POLICY_BYTES_PER_TB) {
    return `${(bytes / POLICY_BYTES_PER_TB).toFixed(2)} TB`;
  }
  if (bytes >= POLICY_BYTES_PER_GB) {
    return `${(bytes / POLICY_BYTES_PER_GB).toFixed(2)} GB`;
  }
  if (bytes >= POLICY_BYTES_PER_MB) {
    return `${(bytes / POLICY_BYTES_PER_MB).toFixed(1)} MB`;
  }
  if (bytes >= POLICY_BYTES_PER_KB) {
    return `${(bytes / POLICY_BYTES_PER_KB).toFixed(1)} KB`;
  }
  return `${Math.round(bytes)} B`;
}

export function formatPolicySpeed(kbps: number, decimals = 0): string {
  if (!Number.isFinite(kbps) || kbps < 0) return '0 KB/s';
  return `${decimals > 0 ? kbps.toFixed(decimals) : Math.round(kbps)} KB/s`;
}

export function formatPolicyDateTime(iso: string | undefined, locale?: string): string {
  if (!iso) return '—';
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return iso;
  try {
    return d.toLocaleString(locale || undefined);
  } catch {
    return d.toLocaleString();
  }
}

export function bytesToGb(bytes: number): number {
  if (!Number.isFinite(bytes)) return 0;
  return Number((bytes / POLICY_BYTES_PER_GB).toFixed(3));
}

export function gbToBytes(gb: number): number {
  if (!Number.isFinite(gb)) return 0;
  return Math.round(gb * POLICY_BYTES_PER_GB);
}

export function windowUsagePercent(win: RuleWindowEval | undefined): number {
  if (!win || !Number.isFinite(win.budget_bytes) || win.budget_bytes <= 0) return 0;
  const pct = (win.estimated_bytes / win.budget_bytes) * 100;
  return Math.max(0, Math.min(100, Math.round(pct * 10) / 10));
}

export function limitingLayerI18nKey(layer: string | undefined): string {
  if (!layer) return 'uploadPolicyLayer_none';
  if ((ALL_LIMITING_LAYERS as readonly string[]).includes(layer)) {
    return `uploadPolicyLayer_${layer}`;
  }
  return 'uploadPolicyLayer_unknown';
}

export interface PolicyValidationIssue {
  key: string;
  params?: Record<string, string | number>;
}

function isInt(value: number): boolean {
  return Number.isFinite(value) && Math.floor(value) === value;
}

/**
 * Mirrors helper/policy_rules.go ValidatePolicyConfig.
 * Disabled layers do not participate in validation; instant cannot be disabled.
 */
export function validatePolicyConfig(cfg: UploadPolicyConfig): PolicyValidationIssue[] {
  const issues: PolicyValidationIssue[] = [];

  if (
    !isInt(cfg.floor_kbps) ||
    cfg.floor_kbps < MIN_FLOOR_KBPS ||
    cfg.floor_kbps > MAX_FLOOR_KBPS
  ) {
    issues.push({
      key: 'uploadPolicyErrFloorRange',
      params: { min: MIN_FLOOR_KBPS, max: MAX_FLOOR_KBPS },
    });
  }

  if (!cfg.instant.enabled) {
    issues.push({ key: 'uploadPolicyErrInstantRequired' });
  }
  if (
    !isInt(cfg.instant.max_kbps) ||
    cfg.instant.max_kbps < MIN_POLICY_SPEED_KBPS ||
    cfg.instant.max_kbps > MAX_POLICY_SPEED_KBPS
  ) {
    issues.push({
      key: 'uploadPolicyErrSpeedRange',
      params: { field: 'instant', min: MIN_POLICY_SPEED_KBPS, max: MAX_POLICY_SPEED_KBPS },
    });
  } else if (cfg.floor_kbps > cfg.instant.max_kbps) {
    issues.push({
      key: 'uploadPolicyErrFloorExceedsInstant',
      params: { floor: cfg.floor_kbps, max: cfg.instant.max_kbps },
    });
  }

  if (cfg.periods.enabled) {
    if (!cfg.periods.slots.length) {
      issues.push({ key: 'uploadPolicyErrPeriodsEmpty' });
    } else {
      let slotBoundsValid = true;
      for (let i = 0; i < cfg.periods.slots.length; i++) {
        const sl = cfg.periods.slots[i];
        if (
          !isInt(sl.start_hour) ||
          !isInt(sl.end_hour) ||
          sl.start_hour < 0 ||
          sl.start_hour > 23 ||
          sl.end_hour < 1 ||
          sl.end_hour > 24 ||
          sl.start_hour >= sl.end_hour
        ) {
          slotBoundsValid = false;
          issues.push({ key: 'uploadPolicyErrPeriodBounds', params: { index: i + 1 } });
        }
        if (
          !isInt(sl.max_kbps) ||
          sl.max_kbps < MIN_POLICY_SPEED_KBPS ||
          sl.max_kbps > MAX_POLICY_SPEED_KBPS
        ) {
          issues.push({
            key: 'uploadPolicyErrPeriodSpeedRange',
            params: { index: i + 1, min: MIN_POLICY_SPEED_KBPS, max: MAX_POLICY_SPEED_KBPS },
          });
        } else if (cfg.floor_kbps > sl.max_kbps) {
          issues.push({
            key: 'uploadPolicyErrFloorExceedsPeriod',
            params: { index: i + 1, floor: cfg.floor_kbps, max: sl.max_kbps },
          });
        }
        if (!isInt(sl.budget_percent) || sl.budget_percent < 0 || sl.budget_percent > 100) {
          issues.push({ key: 'uploadPolicyErrPeriodPercentRange', params: { index: i + 1 } });
        }
      }

      if (slotBoundsValid) {
        const sorted = [...cfg.periods.slots].sort((a, b) =>
          a.start_hour !== b.start_hour ? a.start_hour - b.start_hour : a.end_hour - b.end_hour,
        );
        if (sorted[0].start_hour !== 0) {
          issues.push({
            key: 'uploadPolicyErrPeriodsStart',
            params: { hour: sorted[0].start_hour },
          });
        }
        let sumPct = 0;
        for (let i = 0; i < sorted.length; i++) {
          const sl = sorted[i];
          if (i > 0) {
            const prev = sorted[i - 1];
            if (sl.start_hour < prev.end_hour) {
              issues.push({
                key: 'uploadPolicyErrPeriodsOverlap',
                params: {
                  a: `${prev.start_hour}-${prev.end_hour}`,
                  b: `${sl.start_hour}-${sl.end_hour}`,
                },
              });
            } else if (sl.start_hour > prev.end_hour) {
              issues.push({
                key: 'uploadPolicyErrPeriodsGap',
                params: { from: prev.end_hour, to: sl.start_hour },
              });
            }
          }
          sumPct += sl.budget_percent;
        }
        if (sorted[sorted.length - 1].end_hour !== 24) {
          issues.push({
            key: 'uploadPolicyErrPeriodsEnd',
            params: { hour: sorted[sorted.length - 1].end_hour },
          });
        }
        if (sumPct !== 100) {
          issues.push({ key: 'uploadPolicyErrPeriodsPercentSum', params: { sum: sumPct } });
        }
      }
    }
  }

  if (cfg.hourly.enabled) {
    if (
      !Number.isFinite(cfg.hourly.budget_bytes) ||
      cfg.hourly.budget_bytes <= 0 ||
      cfg.hourly.budget_bytes > MAX_BUDGET_BYTES
    ) {
      issues.push({ key: 'uploadPolicyErrHourlyBudgetRange' });
    } else {
      const minHourly = cfg.floor_kbps * 1000 * 4860;
      if (cfg.hourly.budget_bytes < minHourly) {
        issues.push({
          key: 'uploadPolicyErrHourlyBudgetTooLow',
          params: { min: formatPolicyBytes(minHourly), floor: cfg.floor_kbps },
        });
      }
    }
  }

  if (cfg.sustained.enabled) {
    if (
      !isInt(cfg.sustained.high_speed_kbps) ||
      cfg.sustained.high_speed_kbps < MIN_POLICY_SPEED_KBPS ||
      cfg.sustained.high_speed_kbps > MAX_POLICY_SPEED_KBPS
    ) {
      issues.push({
        key: 'uploadPolicyErrSpeedRange',
        params: { field: 'sustained', min: MIN_POLICY_SPEED_KBPS, max: MAX_POLICY_SPEED_KBPS },
      });
    } else if (cfg.floor_kbps > cfg.sustained.high_speed_kbps) {
      issues.push({
        key: 'uploadPolicyErrFloorExceedsSustained',
        params: { floor: cfg.floor_kbps, max: cfg.sustained.high_speed_kbps },
      });
    }
    if (
      !isInt(cfg.sustained.window_minutes) ||
      cfg.sustained.window_minutes < 5 ||
      cfg.sustained.window_minutes > 1440 ||
      cfg.sustained.window_minutes % 5 !== 0
    ) {
      issues.push({ key: 'uploadPolicyErrSustainedWindow' });
    }
    if (
      !isInt(cfg.sustained.trigger_minutes) ||
      cfg.sustained.trigger_minutes < 5 ||
      cfg.sustained.trigger_minutes > cfg.sustained.window_minutes ||
      cfg.sustained.trigger_minutes % 5 !== 0
    ) {
      issues.push({
        key: 'uploadPolicyErrSustainedTrigger',
        params: { window: cfg.sustained.window_minutes },
      });
    }
    if (
      !isInt(cfg.sustained.cooldown_minutes) ||
      cfg.sustained.cooldown_minutes < 5 ||
      cfg.sustained.cooldown_minutes > 1440
    ) {
      issues.push({ key: 'uploadPolicyErrSustainedCooldown' });
    }
    if (
      !isInt(cfg.sustained.daily_high_speed_minutes) ||
      cfg.sustained.daily_high_speed_minutes < 0 ||
      cfg.sustained.daily_high_speed_minutes > 1440 ||
      cfg.sustained.daily_high_speed_minutes % 5 !== 0
    ) {
      issues.push({ key: 'uploadPolicyErrSustainedDaily' });
    }
  }

  if (cfg.daily.enabled) {
    if (
      !Number.isFinite(cfg.daily.budget_bytes) ||
      cfg.daily.budget_bytes <= 0 ||
      cfg.daily.budget_bytes > MAX_BUDGET_BYTES
    ) {
      issues.push({ key: 'uploadPolicyErrDailyBudgetRange' });
    } else {
      const minDaily = (cfg.floor_kbps * 1000 * 116640 * 10) / 4;
      if (cfg.daily.budget_bytes < minDaily) {
        issues.push({
          key: 'uploadPolicyErrDailyBudgetTooLow',
          params: { min: formatPolicyBytes(minDaily), floor: cfg.floor_kbps },
        });
      }
    }
  }

  if (cfg.multi_day.enabled) {
    if (
      !isInt(cfg.multi_day.threshold_percent) ||
      cfg.multi_day.threshold_percent < 1 ||
      cfg.multi_day.threshold_percent > 100
    ) {
      issues.push({ key: 'uploadPolicyErrMultiDayThreshold' });
    }
    if (
      !isInt(cfg.multi_day.consecutive_days) ||
      cfg.multi_day.consecutive_days < 1 ||
      cfg.multi_day.consecutive_days > 7
    ) {
      issues.push({ key: 'uploadPolicyErrMultiDayDays' });
    }
    if (
      !Number.isFinite(cfg.multi_day.factor) ||
      cfg.multi_day.factor < RECOVERY_WEEK1_FACTOR ||
      cfg.multi_day.factor >= 1.0
    ) {
      issues.push({ key: 'uploadPolicyErrMultiDayFactor' });
    }
  }

  if (cfg.monthly.enabled) {
    if (
      !Number.isFinite(cfg.monthly.budget_bytes) ||
      cfg.monthly.budget_bytes <= 0 ||
      cfg.monthly.budget_bytes > MAX_BUDGET_BYTES
    ) {
      issues.push({ key: 'uploadPolicyErrMonthlyBudgetRange' });
    } else {
      const minMonthly = (cfg.floor_kbps * 1000 * 3110400 * 10) / 4;
      if (cfg.monthly.budget_bytes < minMonthly) {
        issues.push({
          key: 'uploadPolicyErrMonthlyBudgetTooLow',
          params: { min: formatPolicyBytes(minMonthly), floor: cfg.floor_kbps },
        });
      }
    }
  }

  if (cfg.peer_limit.enabled) {
    if (
      !isInt(cfg.peer_limit.max_peers) ||
      cfg.peer_limit.max_peers < 1 ||
      cfg.peer_limit.max_peers > MAX_POLICY_PEER_LIMIT
    ) {
      issues.push({
        key: 'uploadPolicyErrPeerLimitRange',
        params: { min: 1, max: MAX_POLICY_PEER_LIMIT },
      });
    }
  }

  return issues;
}

const FORMULA_TRIGGER = /^[\s]*[=+\-@\t\r]/;

/**
 * Escapes a single CSV cell and guards against spreadsheet formula injection
 * (=, +, -, @, tab, carriage return — including after leading whitespace).
 */
export function sanitizeCsvCell(value: string | number | boolean): string {
  let str = String(value);
  if (typeof value === 'string' && FORMULA_TRIGGER.test(str)) {
    str = `'${str}`;
  }
  if (/[",\r\n]/.test(str)) {
    return `"${str.replace(/"/g, '""')}"`;
  }
  return str;
}

/**
 * Generates local CSV for daily upload history. Contains only aggregate daily
 * counters (never torrent names, trackers, or credentials).
 */
export function buildUploadHistoryCsv(items: readonly UploadPolicyHistoryItem[]): string {
  const header = [
    'date',
    'raw_bytes',
    'estimated_bytes',
    'raw_gb',
    'estimated_gb',
    'estimated_raw_bytes',
    'has_estimated',
  ].join(',');
  const lines = items.map((item) =>
    [
      sanitizeCsvCell(item.date),
      sanitizeCsvCell(item.raw_bytes),
      sanitizeCsvCell(item.estimated_bytes),
      sanitizeCsvCell((item.raw_bytes / POLICY_BYTES_PER_GB).toFixed(3)),
      sanitizeCsvCell((item.estimated_bytes / POLICY_BYTES_PER_GB).toFixed(3)),
      sanitizeCsvCell(item.estimated_raw_bytes),
      sanitizeCsvCell(item.has_estimated ? 'true' : 'false'),
    ].join(','),
  );
  return `${header}\n${lines.join('\n')}${lines.length ? '\n' : ''}`;
}

const CHECK_LEVEL_PRIORITY: Record<string, number> = {
  fail: 0,
  warn: 1,
  not_covered: 2,
  pass: 3,
};

/**
 * Orders acceptance checks with anomalies (fail, warn) first.
 */
export function sortAuditChecks(checks: readonly AuditCheckResult[]): AuditCheckResult[] {
  return [...checks].sort((a, b) => {
    const pa = CHECK_LEVEL_PRIORITY[a.level] ?? 2;
    const pb = CHECK_LEVEL_PRIORITY[b.level] ?? 2;
    return pa - pb;
  });
}
