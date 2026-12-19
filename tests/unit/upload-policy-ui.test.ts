// @vitest-environment jsdom
import { mount } from '@vue/test-utils';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { defineComponent, h, nextTick, reactive } from 'vue';
import { createI18n } from 'vue-i18n';
import UploadPolicySection from '../../src/components/UploadPolicySection.vue';
import UploadPolicyReport from '../../src/components/UploadPolicyReport.vue';
import SettingsDialog from '../../src/components/SettingsDialog.vue';
import { en, zh } from '../../src/i18n/messages';
import { defaultSettings } from '../../src/domain/torrents';
import {
  defaultUploadPolicyConfig,
  type AuditReport,
  type UploadPolicyAvailability,
  type UploadPolicyResponse,
} from '../../src/domain/upload-policy';

const toastMock = {
  info: vi.fn(),
  success: vi.fn(),
  warning: vi.fn(),
  error: vi.fn(),
};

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
      limiting_layer: '',
      at_floor: false,
      effective_speed_kbps: 0,
      effective_unlimited: false,
      effective_source: '',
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

function makeReport(): AuditReport {
  return {
    v: 1,
    generated_at: '2026-12-18T16:36:08Z',
    verdict: 'warn',
    requested_hours: 48,
    requested_start: '2026-12-16T16:36:08Z',
    requested_end: '2026-12-18T16:36:08Z',
    active_seconds: 7200,
    covered_seconds: 7200,
    coverage_percent: 98.5,
    corrupt_lines: 0,
    checks: [
      {
        id: 'data_coverage',
        level: 'warn',
        measured: 90,
        limit: 95,
        unit: 'percent',
        anomalies: [
          {
            start: '2026-12-17T08:00:00Z',
            end: '2026-12-17T09:00:00Z',
            detail: 'gap 3600s',
          },
        ],
        anomaly_total: 1,
      },
    ],
    gaps: [],
    gap_total: 0,
    event_counts: {},
    summary: {
      total_raw_bytes: 1_000_000_000,
      total_estimated_bytes: 1_100_000_000,
      avg_speed_kbps: 100,
      max_speed_kbps: 200,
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
      interval_count: 10,
    },
  };
}

const mockApp = reactive({
  ready: true,
  stale: false,
  settings: defaultSettings(),
  session: undefined as Record<string, any> | undefined,
  directoryOptions: [] as string[],
  freeSpace: { path: '' },
  helperState: 'ready',
  helperHealth: undefined as any,
  helperStatus: undefined as any,
  uploadPolicyAvailability: 'ready' as UploadPolicyAvailability,
  uploadPolicy: undefined as UploadPolicyResponse | undefined,
  uploadPolicyLoading: false,
  uploadPolicySaving: false,
  uploadPolicyKnownManaged: false,
  uploadPolicyManaged: false,
  setUploadPolicyPanelVisible: vi.fn(),
  refreshUploadPolicy: vi.fn(async () => undefined),
  probeHelper: vi.fn(async () => {}),
  updateUploadPolicy: vi.fn(async () => makePolicy()),
  enableUploadPolicyWithAltOverride: vi.fn(async () => ({
    policy: makePolicy({ enabled: true, phase: 'active', status: 'ok' }),
    altDisableFailed: false,
  })),
  fetchUploadPolicyHistory: vi.fn(async () => ({ days: 90, items: [] })),
  fetchUploadPolicyAuditReport: vi.fn(async () => makeReport()),
  downloadUploadPolicyAuditLog: vi.fn(async () => ''),
  saveSession: vi.fn(async () => ({ applied: [], omitted: [] })),
  legacySettings: () => ({ raw: {}, available: false, errors: [] }),
  loadBackups: vi.fn(async () => []),
  updateUi: vi.fn(async () => {}),
  updateHelperSettings: vi.fn(async () => {}),
  setRelocationPanelOpen: vi.fn(),
});

vi.mock('../../src/stores/app', () => ({
  useAppStore: () => mockApp,
}));

vi.mock('naive-ui', async () => {
  const PassThrough = defineComponent({
    inheritAttrs: false,
    setup(_, { attrs, slots }) {
      return () => h('div', attrs, [slots.header?.(), slots.default?.(), slots.footer?.()]);
    },
  });
  const StubModal = defineComponent({
    inheritAttrs: false,
    props: { show: { type: Boolean, default: true } },
    emits: ['update:show', 'close'],
    setup(props, { attrs, slots }) {
      return () =>
        props.show
          ? h('div', attrs, [slots.header?.(), slots.default?.(), slots.footer?.()])
          : null;
    },
  });
  const StubButton = defineComponent({
    inheritAttrs: false,
    props: { disabled: Boolean, loading: Boolean },
    emits: ['click'],
    setup(props, { attrs, slots, emit }) {
      return () =>
        h(
          'button',
          {
            ...attrs,
            type: 'button',
            disabled: props.disabled || props.loading,
            onClick: (e: MouseEvent) => emit('click', e),
          },
          slots.default?.(),
        );
    },
  });
  const StubSwitch = defineComponent({
    inheritAttrs: false,
    props: { value: Boolean, disabled: Boolean },
    emits: ['update:value'],
    setup(props, { attrs, emit }) {
      return () =>
        h('button', {
          ...attrs,
          type: 'button',
          role: 'switch',
          'aria-checked': String(props.value),
          disabled: props.disabled,
          onClick: () => {
            if (!props.disabled) emit('update:value', !props.value);
          },
        });
    },
  });
  const StubCheckbox = defineComponent({
    inheritAttrs: false,
    props: { checked: Boolean, disabled: Boolean },
    emits: ['update:checked'],
    setup(props, { attrs, slots, emit }) {
      return () =>
        h('label', [
          h('input', {
            ...attrs,
            type: 'checkbox',
            checked: props.checked,
            disabled: props.disabled,
            onChange: (e: Event) => emit('update:checked', (e.target as HTMLInputElement).checked),
          }),
          slots.default?.(),
        ]);
    },
  });
  const StubInputNumber = defineComponent({
    inheritAttrs: false,
    props: { value: Number, disabled: Boolean, inputProps: Object },
    emits: ['update:value'],
    setup(props, { attrs, emit }) {
      return () =>
        h('div', attrs, [
          h('input', {
            ...(props.inputProps ?? {}),
            type: 'number',
            value: props.value ?? '',
            disabled: props.disabled,
            onInput: (e: Event) => {
              const raw = (e.target as HTMLInputElement).value;
              emit('update:value', raw === '' ? null : Number(raw));
            },
          }),
        ]);
    },
  });
  const StubInput = defineComponent({
    inheritAttrs: false,
    props: { value: String, disabled: Boolean, inputProps: Object },
    emits: ['update:value'],
    setup(props, { attrs, emit }) {
      return () =>
        h('div', attrs, [
          h('input', {
            ...(props.inputProps ?? {}),
            value: props.value ?? '',
            disabled: props.disabled,
            onInput: (e: Event) => emit('update:value', (e.target as HTMLInputElement).value),
          }),
        ]);
    },
  });
  return {
    NAlert: PassThrough,
    NAutoComplete: PassThrough,
    NButton: StubButton,
    NCheckbox: StubCheckbox,
    NCollapse: PassThrough,
    NCollapseItem: PassThrough,
    NColorPicker: PassThrough,
    NConfigProvider: PassThrough,
    NInput: StubInput,
    NInputNumber: StubInputNumber,
    NModal: StubModal,
    NProgress: PassThrough,
    NSelect: PassThrough,
    NSpin: PassThrough,
    NSwitch: StubSwitch,
    NTabPane: PassThrough,
    NTabs: PassThrough,
    NTag: PassThrough,
    NTimePicker: PassThrough,
    useMessage: () => toastMock,
  };
});

function makeI18n(locale: 'zh-CN' | 'en' = 'zh-CN') {
  return createI18n({
    legacy: false,
    locale,
    fallbackLocale: 'en',
    messages: { en, 'zh-CN': zh },
  });
}

beforeEach(() => {
  vi.clearAllMocks();
  mockApp.ready = true;
  mockApp.stale = false;
  mockApp.session = {
    version: '4.1.5',
    'rpc-version': 19,
    'download-dir': '/downloads',
    'speed-limit-down-enabled': true,
    'speed-limit-down': 5000,
    'speed-limit-up-enabled': true,
    'speed-limit-up': 500,
    'peer-limit-global': 300,
    'alt-speed-enabled': false,
    'alt-speed-time-enabled': false,
    'alt-speed-up': 50,
  };
  mockApp.uploadPolicyAvailability = 'ready';
  mockApp.uploadPolicy = makePolicy();
  mockApp.uploadPolicyLoading = false;
  mockApp.uploadPolicySaving = false;
  mockApp.uploadPolicyKnownManaged = false;
  mockApp.uploadPolicyManaged = false;
});

afterEach(() => {
  vi.restoreAllMocks();
});

describe('UploadPolicySection & UploadPolicyReport & SettingsDialog review fixes', () => {
  it('derives effective speed from app.session when phase is off, shows dash without session, and hides unlimited error', async () => {
    // 1. alt-speed enabled -> alt-speed-up (50 KB/s)
    mockApp.session = {
      ...mockApp.session,
      'alt-speed-enabled': true,
      'alt-speed-up': 50,
      'speed-limit-up-enabled': true,
      'speed-limit-up': 350,
    };
    const wrapper = mount(UploadPolicySection, {
      global: { plugins: [makeI18n('zh-CN')] },
    });
    expect(wrapper.get('[data-testid="upload-policy-effective-speed"]').text()).toBe('50 KB/s');
    expect(wrapper.find('[data-testid="upload-policy-unlimited-warning"]').exists()).toBe(false);

    // 2. alt-speed disabled, normal upload limit enabled -> 350 KB/s
    mockApp.session = {
      ...mockApp.session,
      'alt-speed-enabled': false,
      'speed-limit-up-enabled': true,
      'speed-limit-up': 350,
    };
    await nextTick();
    expect(wrapper.get('[data-testid="upload-policy-effective-speed"]').text()).toBe('350 KB/s');

    // 3. neither enabled -> 不限速, NO error warning, NO danger class
    mockApp.session = {
      ...mockApp.session,
      'alt-speed-enabled': false,
      'speed-limit-up-enabled': false,
    };
    await nextTick();
    const speedEl = wrapper.get('[data-testid="upload-policy-effective-speed"]');
    expect(speedEl.text()).toBe('不限速');
    expect(speedEl.classes()).not.toContain('upload-policy-live-speed--danger');
    expect(wrapper.find('[data-testid="upload-policy-unlimited-warning"]').exists()).toBe(false);

    // 4. no session -> —
    mockApp.session = undefined;
    await nextTick();
    expect(wrapper.get('[data-testid="upload-policy-effective-speed"]').text()).toBe('—');
  });

  it('keeps managed fields synced with app.session in SettingsDialog without retaining old drafts or creating unsaved changes', async () => {
    const wrapper = mount(SettingsDialog, {
      global: { plugins: [makeI18n('zh-CN')] },
    });

    // User edits speed-limit-up and peer-limit-global while policy is off
    const upInput = wrapper.get('#setting-speed-limit-up');
    const peerInput = wrapper.get('#setting-peer-limit-global');
    await upInput.setValue('777');
    await peerInput.setValue('321');
    expect((upInput.element as HTMLInputElement).value).toBe('777');
    expect((peerInput.element as HTMLInputElement).value).toBe('321');

    // Policy becomes active first (before session finishes refreshing), then session updates to 400 / 200
    mockApp.uploadPolicy = makePolicy({ enabled: true, phase: 'active', status: 'ok' });
    mockApp.uploadPolicyManaged = true;
    await nextTick();
    mockApp.session = {
      ...mockApp.session,
      'speed-limit-up': 400,
      'speed-limit-up-enabled': true,
      'peer-limit-global': 200,
    };
    await nextTick();

    expect((upInput.element as HTMLInputElement).value).toBe('400');
    expect((peerInput.element as HTMLInputElement).value).toBe('200');
    const saveBtn = wrapper.findAll('button').find((b) => b.text().includes('保存服务端参数'));
    expect(saveBtn).toBeDefined();
    expect(saveBtn!.attributes('disabled')).toBeDefined();

    // Policy later changes limit to 185 / 150 and session refreshes -> inputs update immediately, still no unsaved changes
    mockApp.session = {
      ...mockApp.session,
      'speed-limit-up': 185,
      'peer-limit-global': 150,
    };
    await nextTick();
    expect((upInput.element as HTMLInputElement).value).toBe('185');
    expect((peerInput.element as HTMLInputElement).value).toBe('150');
    expect(saveBtn!.attributes('disabled')).toBeDefined();
  });

  it('displays alternative speed control reason instead of period rule when status is overridden', () => {
    mockApp.uploadPolicy = makePolicy({
      enabled: true,
      phase: 'active',
      status: 'overridden',
      runtime: {
        ...makePolicy().runtime,
        target_speed_kbps: 400,
        effective_speed_kbps: 50,
        effective_source: 'alt_speed',
        limiting_layer: 'period',
      },
    });
    const wrapper = mount(UploadPolicySection, {
      global: { plugins: [makeI18n('zh-CN')] },
    });
    const reason = wrapper.get('[data-testid="upload-policy-limiting-reason"]').text();
    expect(reason).not.toContain('时段');
    expect(reason).toContain('备用限速');
  });

  it('formats timestamps using active UI locale in UploadPolicySection and UploadPolicyReport', async () => {
    const spy = vi.spyOn(Date.prototype, 'toLocaleString');

    mockApp.uploadPolicy = makePolicy({
      enabled: true,
      phase: 'active',
      status: 'ok',
      runtime: {
        ...makePolicy().runtime,
        cooldown_until: '2026-12-18T18:00:00Z',
      },
      recovery: {
        active: true,
        week: 1,
        factor: 0.4,
        started_at: '2026-12-18T00:00:00Z',
        ends_at: '2027-01-01T00:00:00Z',
      },
    });

    const sectionZh = mount(UploadPolicySection, {
      global: { plugins: [makeI18n('zh-CN')] },
    });
    expect(spy).toHaveBeenCalledWith('zh-CN');
    sectionZh.unmount();

    spy.mockClear();
    const reportEn = mount(UploadPolicyReport, {
      global: { plugins: [makeI18n('en')] },
    });
    await vi.waitFor(() => {
      expect(reportEn.find('[data-testid="upload-policy-report-verdict"]').exists()).toBe(true);
    });
    expect(spy).toHaveBeenCalledWith('en');
    reportEn.unmount();
  });

  it('shows last known state when unavailable after managed, and unknown text instead of off when never fetched', async () => {
    // 1. Never fetched -> no switch, shows "状态未知"
    mockApp.uploadPolicyAvailability = 'offline';
    mockApp.uploadPolicy = undefined;
    mockApp.uploadPolicyKnownManaged = false;
    const wrapper = mount(UploadPolicySection, {
      global: { plugins: [makeI18n('zh-CN')] },
    });
    expect(wrapper.find('[data-testid="upload-policy-enable-switch"]').exists()).toBe(false);
    expect(wrapper.get('[data-testid="upload-policy-state-unknown"]').text()).toContain('状态未知');

    // 2. Previously managed -> disabled switch with value=true and "上次已知状态"
    mockApp.uploadPolicyKnownManaged = true;
    mockApp.uploadPolicy = makePolicy({ enabled: true, phase: 'active', status: 'ok' });
    await nextTick();
    const sw = wrapper.get('[data-testid="upload-policy-enable-switch"]');
    expect(sw.attributes('aria-checked')).toBe('true');
    expect(sw.attributes('disabled')).toBeDefined();
    expect(wrapper.get('[data-testid="upload-policy-last-known-state"]').text()).toContain(
      '上次已知状态',
    );
  });

  it('requires confirmation dialog before skipping recovery period', async () => {
    mockApp.uploadPolicy = makePolicy({
      enabled: true,
      phase: 'active',
      status: 'ok',
      recovery: {
        active: true,
        week: 1,
        factor: 0.4,
        started_at: '2026-12-18T00:00:00Z',
        ends_at: '2027-01-01T00:00:00Z',
      },
    });
    const wrapper = mount(UploadPolicySection, {
      global: { plugins: [makeI18n('zh-CN')] },
    });

    // Clicking skip recovery opens modal instead of immediately calling PUT
    await wrapper.get('[data-testid="upload-policy-skip-recovery"]').trigger('click');
    expect(mockApp.updateUploadPolicy).not.toHaveBeenCalled();
    expect(wrapper.find('[data-testid="upload-policy-skip-recovery-modal"]').exists()).toBe(true);

    // Cancelling closes modal without calling PUT
    await wrapper.get('[data-testid="upload-policy-skip-recovery-cancel"]').trigger('click');
    expect(mockApp.updateUploadPolicy).not.toHaveBeenCalled();
    expect(wrapper.find('[data-testid="upload-policy-skip-recovery-modal"]').exists()).toBe(false);

    // Confirming calls updateUploadPolicy({ skip_recovery: true })
    await wrapper.get('[data-testid="upload-policy-skip-recovery"]').trigger('click');
    await wrapper.get('[data-testid="upload-policy-skip-recovery-confirm"]').trigger('click');
    expect(mockApp.updateUploadPolicy).toHaveBeenCalledTimes(1);
    expect(mockApp.updateUploadPolicy).toHaveBeenCalledWith({ skip_recovery: true });
  });
});
