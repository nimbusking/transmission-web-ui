import { describe, expect, it } from 'vitest';
import {
  ALL_LIMITING_LAYERS,
  buildUploadHistoryCsv,
  bytesToGb,
  defaultUploadPolicyConfig,
  deriveOffEffectiveLimit,
  filterManagedSessionPatch,
  formatPolicyBytes,
  formatPolicyDateTime,
  formatPolicySpeed,
  gbToBytes,
  isPolicyManagedState,
  limitingLayerI18nKey,
  sanitizeCsvCell,
  sortAuditChecks,
  UPLOAD_POLICY_FILTERED_SESSION_FIELDS,
  validatePolicyConfig,
  windowUsagePercent,
  type AuditCheckResult,
  type UploadPolicyResponse,
} from '../../src/domain/upload-policy';
import { en, zh } from '../../src/i18n/messages';

function makePolicy(overrides: Partial<UploadPolicyResponse> = {}): UploadPolicyResponse {
  return {
    enabled: false,
    phase: 'off',
    status: 'off',
    throttled_mode: false,
    config: defaultUploadPolicyConfig(),
    runtime: {
      target_speed_kbps: 0,
      target_peer_limit: 0,
      at_floor: false,
      effective_speed_kbps: 500,
      effective_unlimited: false,
      effective_source: 'normal',
      last_written_speed_kbps: 0,
      last_written_peer_limit: 0,
      actual_speed_kbps: 0,
      unrestricted_torrents: 0,
      multi_day_halved: false,
      day_budget_factor: 1,
      month_budget_factor: 1,
      ledger_reset: false,
    },
    windows: {},
    recovery: { active: false, week: 0, factor: 1 },
    warnings: [],
    ...overrides,
  };
}

describe('upload-policy domain', () => {
  it('filters all five managed and alt-speed session fields when managed', () => {
    const patch = {
      'speed-limit-down': 5000,
      'speed-limit-down-enabled': true,
      'speed-limit-up': 300,
      'speed-limit-up-enabled': true,
      'peer-limit-global': 400,
      'alt-speed-enabled': true,
      'alt-speed-time-enabled': true,
    };

    const whenManaged = filterManagedSessionPatch(patch, true);
    expect(whenManaged.filtered).toEqual({
      'speed-limit-down': 5000,
      'speed-limit-down-enabled': true,
    });
    expect(whenManaged.omitted.sort()).toEqual([...UPLOAD_POLICY_FILTERED_SESSION_FIELDS].sort());

    const whenUnmanaged = filterManagedSessionPatch(patch, false);
    expect(whenUnmanaged.filtered).toEqual(patch);
    expect(whenUnmanaged.omitted).toEqual([]);
  });

  it('applies fail-closed managed determination', () => {
    expect(
      isPolicyManagedState({
        policy: makePolicy({ phase: 'active', enabled: true }),
        knownManaged: true,
        availability: 'ready',
      }),
    ).toBe(true);

    expect(
      isPolicyManagedState({
        policy: makePolicy({ phase: 'enabling', enabled: true }),
        knownManaged: false,
        availability: 'ready',
      }),
    ).toBe(true);

    expect(
      isPolicyManagedState({
        policy: makePolicy({ phase: 'restoring', enabled: false }),
        knownManaged: false,
        availability: 'ready',
      }),
    ).toBe(true);

    // Fail-closed: previously known managed, now helper offline or upstream_unavailable
    for (const availability of [
      'offline',
      'upstream_unavailable',
      'unauthorized',
      'unknown',
    ] as const) {
      expect(
        isPolicyManagedState({
          policy: makePolicy({ phase: 'off' }),
          knownManaged: true,
          availability,
        }),
      ).toBe(true);
    }

    // Only transitions back to unmanaged when confirmed ready & phase === 'off'
    expect(
      isPolicyManagedState({
        policy: makePolicy({ phase: 'off' }),
        knownManaged: true,
        availability: 'ready',
      }),
    ).toBe(false);

    // Always managed while saving is in progress
    expect(
      isPolicyManagedState({
        policy: makePolicy({ phase: 'off' }),
        knownManaged: false,
        availability: 'ready',
        saving: true,
      }),
    ).toBe(true);
  });

  it('derives effective limit from session when phase is off and formats timestamps by locale', () => {
    expect(deriveOffEffectiveLimit(undefined)).toEqual({ kind: 'unknown' });
    expect(
      deriveOffEffectiveLimit({
        'alt-speed-enabled': true,
        'alt-speed-up': 50,
        'speed-limit-up-enabled': true,
        'speed-limit-up': 400,
      }),
    ).toEqual({ kind: 'speed', kbps: 50, source: 'alt_speed' });
    expect(
      deriveOffEffectiveLimit({
        'alt-speed-enabled': true,
        'alt-speed-up': 0,
      }),
    ).toEqual({ kind: 'unlimited', source: 'alt_speed' });
    expect(
      deriveOffEffectiveLimit({
        'alt-speed-enabled': false,
        'speed-limit-up-enabled': true,
        'speed-limit-up': 400,
      }),
    ).toEqual({ kind: 'speed', kbps: 400, source: 'normal' });
    expect(
      deriveOffEffectiveLimit({
        'alt-speed-enabled': false,
        'speed-limit-up-enabled': false,
      }),
    ).toEqual({ kind: 'unlimited', source: 'normal' });

    expect(formatPolicyDateTime(undefined, 'zh-CN')).toBe('—');
    expect(formatPolicyDateTime('not-a-date', 'en')).toBe('not-a-date');
    const iso = '2026-12-18T16:36:08Z';
    expect(formatPolicyDateTime(iso, 'zh-CN')).toBe(new Date(iso).toLocaleString('zh-CN'));
    expect(formatPolicyDateTime(iso, 'en')).toBe(new Date(iso).toLocaleString('en'));
  });

  it('formats decimal units (1 KB = 1000 B, 1 GB = 10^9 B)', () => {
    expect(formatPolicyBytes(0)).toBe('0 B');
    expect(formatPolicyBytes(1000)).toBe('1.0 KB');
    expect(formatPolicyBytes(1_000_000)).toBe('1.0 MB');
    expect(formatPolicyBytes(1_000_000_000)).toBe('1.00 GB');
    expect(formatPolicyBytes(10_000_000_000)).toBe('10.00 GB');
    expect(formatPolicyBytes(250_000_000_000)).toBe('250.00 GB');
    expect(formatPolicyBytes(1_500_000_000_000)).toBe('1.50 TB');
    expect(formatPolicySpeed(185)).toBe('185 KB/s');
    expect(formatPolicySpeed(185.67, 1)).toBe('185.7 KB/s');
    expect(bytesToGb(10_000_000_000)).toBe(10);
    expect(gbToBytes(10)).toBe(10_000_000_000);
    expect(
      windowUsagePercent({
        raw_bytes: 5_000_000_000,
        estimated_bytes: 5_500_000_000,
        budget_bytes: 10_000_000_000,
        base_budget_bytes: 10_000_000_000,
        allowed_kbps: 200,
      }),
    ).toBe(55);
  });

  it('validates policy config matching Go ValidatePolicyConfig rules', () => {
    expect(validatePolicyConfig(defaultUploadPolicyConfig())).toEqual([]);

    // Floor range
    const lowFloor = defaultUploadPolicyConfig();
    lowFloor.floor_kbps = 9;
    expect(validatePolicyConfig(lowFloor).some((i) => i.key === 'uploadPolicyErrFloorRange')).toBe(
      true,
    );

    // Instant cannot be disabled
    const noInstant = defaultUploadPolicyConfig();
    noInstant.instant.enabled = false;
    expect(
      validatePolicyConfig(noInstant).some((i) => i.key === 'uploadPolicyErrInstantRequired'),
    ).toBe(true);

    // Floor exceeds instant
    const floorOverInstant = defaultUploadPolicyConfig();
    floorOverInstant.floor_kbps = 600;
    floorOverInstant.instant.max_kbps = 500;
    expect(
      validatePolicyConfig(floorOverInstant).some(
        (i) => i.key === 'uploadPolicyErrFloorExceedsInstant',
      ),
    ).toBe(true);

    // Periods: gap, overlap, percent sum != 100
    const badPeriods = defaultUploadPolicyConfig();
    badPeriods.periods.slots = [
      { start_hour: 0, end_hour: 10, max_kbps: 400, budget_percent: 50 },
      { start_hour: 12, end_hour: 24, max_kbps: 200, budget_percent: 40 },
    ];
    const periodIssues = validatePolicyConfig(badPeriods).map((i) => i.key);
    expect(periodIssues).toContain('uploadPolicyErrPeriodsGap');
    expect(periodIssues).toContain('uploadPolicyErrPeriodsPercentSum');

    // Disabled periods are not validated
    badPeriods.periods.enabled = false;
    expect(validatePolicyConfig(badPeriods)).toEqual([]);

    // Daily budget too low for 30 KB/s floor (min is 8,748,000,000)
    const lowDaily = defaultUploadPolicyConfig();
    lowDaily.daily.budget_bytes = 5_000_000_000;
    expect(
      validatePolicyConfig(lowDaily).some((i) => i.key === 'uploadPolicyErrDailyBudgetTooLow'),
    ).toBe(true);
    lowDaily.daily.budget_bytes = 8_748_000_000;
    expect(validatePolicyConfig(lowDaily)).toEqual([]);

    // Monthly budget too low for 30 KB/s floor (min is 233,280,000,000)
    const lowMonthly = defaultUploadPolicyConfig();
    lowMonthly.monthly.budget_bytes = 200_000_000_000;
    expect(
      validatePolicyConfig(lowMonthly).some((i) => i.key === 'uploadPolicyErrMonthlyBudgetTooLow'),
    ).toBe(true);

    // Hourly budget too low for 30 KB/s floor (min is 145,800,000)
    const lowHourly = defaultUploadPolicyConfig();
    lowHourly.hourly.budget_bytes = 100_000_000;
    expect(
      validatePolicyConfig(lowHourly).some((i) => i.key === 'uploadPolicyErrHourlyBudgetTooLow'),
    ).toBe(true);

    // Sustained validation
    const badSustained = defaultUploadPolicyConfig();
    badSustained.sustained.window_minutes = 73;
    badSustained.sustained.trigger_minutes = 80;
    const sustIssues = validatePolicyConfig(badSustained).map((i) => i.key);
    expect(sustIssues).toContain('uploadPolicyErrSustainedWindow');
    expect(sustIssues).toContain('uploadPolicyErrSustainedTrigger');

    // Multi-day factor bounds [0.4, 1.0)
    const badMulti = defaultUploadPolicyConfig();
    badMulti.multi_day.factor = 0.3;
    expect(
      validatePolicyConfig(badMulti).some((i) => i.key === 'uploadPolicyErrMultiDayFactor'),
    ).toBe(true);
    badMulti.multi_day.factor = 1.0;
    expect(
      validatePolicyConfig(badMulti).some((i) => i.key === 'uploadPolicyErrMultiDayFactor'),
    ).toBe(true);

    // Peer limit bounds
    const badPeers = defaultUploadPolicyConfig();
    badPeers.peer_limit.max_peers = 0;
    expect(
      validatePolicyConfig(badPeers).some((i) => i.key === 'uploadPolicyErrPeerLimitRange'),
    ).toBe(true);
  });

  it('builds CSV safely with formula-injection protection and no sensitive columns', () => {
    expect(sanitizeCsvCell('=SUM(A1:A2)')).toBe("'=SUM(A1:A2)");
    expect(sanitizeCsvCell('+1+1')).toBe("'+1+1");
    expect(sanitizeCsvCell('-cmd')).toBe("'-cmd");
    expect(sanitizeCsvCell('@evil')).toBe("'@evil");
    expect(sanitizeCsvCell('  =1')).toBe("'  =1");
    expect(sanitizeCsvCell('a,b"c')).toBe('"a,b""c"');

    const csv = buildUploadHistoryCsv([
      {
        date: '2026-12-18',
        raw_bytes: 5_000_000_000,
        estimated_bytes: 5_500_000_000,
        estimated_raw_bytes: 0,
        has_estimated: false,
      },
      {
        date: '=2026-12-17',
        raw_bytes: 1_000_000_000,
        estimated_bytes: 1_100_000_000,
        estimated_raw_bytes: 200_000_000,
        has_estimated: true,
      },
    ]);
    const lines = csv.trim().split('\n');
    expect(lines[0]).toBe(
      'date,raw_bytes,estimated_bytes,raw_gb,estimated_gb,estimated_raw_bytes,has_estimated',
    );
    expect(lines[1]).toBe('2026-12-18,5000000000,5500000000,5.000,5.500,0,false');
    expect(lines[2]).toBe("'=2026-12-17,1000000000,1100000000,1.000,1.100,200000000,true");
    expect(csv.toLowerCase()).not.toContain('tracker');
    expect(csv.toLowerCase()).not.toContain('torrent');
  });

  it('sorts audit checks with fail and warn ahead of not_covered and pass', () => {
    const checks: AuditCheckResult[] = [
      {
        id: 'c1',
        level: 'pass',
        measured: 0,
        limit: 1,
        unit: 'count',
        anomalies: [],
        anomaly_total: 0,
      },
      {
        id: 'c2',
        level: 'not_covered',
        measured: 0,
        limit: 0,
        unit: 'bytes',
        anomalies: [],
        anomaly_total: 0,
      },
      {
        id: 'c3',
        level: 'warn',
        measured: 1,
        limit: 0,
        unit: 'count',
        anomalies: [],
        anomaly_total: 1,
      },
      {
        id: 'c4',
        level: 'fail',
        measured: 200,
        limit: 120,
        unit: 'seconds',
        anomalies: [],
        anomaly_total: 1,
      },
    ];
    expect(sortAuditChecks(checks).map((c) => c.id)).toEqual(['c4', 'c3', 'c2', 'c1']);
  });

  it('has complete en/zh i18n copy for all limiting layers without forbidden wording', () => {
    for (const layer of ALL_LIMITING_LAYERS) {
      const key = limitingLayerI18nKey(layer) as keyof typeof en;
      expect(en[key]).toBeTruthy();
      expect(zh[key]).toBeTruthy();
    }

    const policyZhText = Object.entries(zh)
      .filter(([k]) => k.startsWith('uploadPolicy'))
      .map(([, v]) => v)
      .join('\n');
    expect(policyZhText).not.toContain('绕过');
    expect(policyZhText).not.toContain('规避检测');
    expect(policyZhText).not.toContain('防封');
    expect(zh.uploadPolicyScopeNote).toContain('不是运营商标准');
    expect(zh.uploadPolicyReportDisclaimer).toContain('不代表运营商不会限速');
  });
});
