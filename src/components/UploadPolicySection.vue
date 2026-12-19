<script setup lang="ts">
import { computed, ref, watch } from 'vue';
import {
  NAlert,
  NButton,
  NCheckbox,
  NCollapse,
  NCollapseItem,
  NInputNumber,
  NModal,
  NProgress,
  NSelect,
  NSpin,
  NSwitch,
  NTag,
  useMessage,
} from 'naive-ui';
import { useI18n } from 'vue-i18n';
import UploadPolicyReport from './UploadPolicyReport.vue';
import { useAppStore } from '../stores/app';
import { errorMessage } from '../domain/torrents';
import { HelperError } from '../services/helper';
import { downloadText } from '../services/files';
import {
  buildUploadHistoryCsv,
  bytesToGb,
  clonePolicyConfig,
  defaultUploadPolicyConfig,
  deriveOffEffectiveLimit,
  formatPolicyBytes,
  formatPolicyDateTime,
  formatPolicySpeed,
  gbToBytes,
  limitingLayerI18nKey,
  validatePolicyConfig,
  windowUsagePercent,
  type UploadPolicyConfig,
  type UploadPolicyHistoryItem,
  type UploadPolicyStatus,
} from '../domain/upload-policy';

const app = useAppStore();
const { t, locale } = useI18n();
const message = useMessage();

const actionError = ref('');
const actionWarning = ref('');
const altConflictOpen = ref(false);
const resetConfirmOpen = ref(false);
const snapshotConfirmOpen = ref(false);
const skipRecoveryConfirmOpen = ref(false);

const expandedPanels = ref<string[]>([]);

// Advanced settings draft
const configDraft = ref<UploadPolicyConfig>(defaultUploadPolicyConfig());
const hourlyGb = ref(1);
const dailyGb = ref(10);
const monthlyGb = ref(250);
const configDirty = ref(false);
const configError = ref('');

// History state
const historyDays = ref<number>(90);
const historyLoading = ref(false);
const historyError = ref('');
const historyItems = ref<UploadPolicyHistoryItem[]>([]);
const historyLoaded = ref(false);

const policy = computed(() => app.uploadPolicy);
const isReady = computed(() => app.uploadPolicyAvailability === 'ready');
const hasLastKnownState = computed(() => app.uploadPolicyKnownManaged || !!policy.value);
const lastKnownEnabled = computed(() =>
  app.uploadPolicyKnownManaged ? true : Boolean(policy.value?.enabled),
);
const offEffectiveLimit = computed(() =>
  deriveOffEffectiveLimit(app.session as Record<string, unknown> | undefined),
);
const effectiveSpeedText = computed(() => {
  const current = policy.value;
  if (!current) return '—';
  if (current.phase === 'off') {
    const derived = offEffectiveLimit.value;
    if (derived.kind === 'unknown') return '—';
    if (derived.kind === 'unlimited') return t('uploadPolicyUnlimitedLabel');
    return formatPolicySpeed(derived.kbps);
  }
  return current.runtime.effective_unlimited
    ? t('uploadPolicyUnlimitedLabel')
    : formatPolicySpeed(current.runtime.effective_speed_kbps);
});
const effectiveSpeedDanger = computed(
  () => !!policy.value && policy.value.phase !== 'off' && policy.value.runtime.effective_unlimited,
);
const effectiveSource = computed(() => {
  const current = policy.value;
  if (!current) return '';
  if (current.phase === 'off') {
    const derived = offEffectiveLimit.value;
    return derived.kind === 'unknown' ? '' : derived.source;
  }
  return current.runtime.effective_source || '';
});
const limitingReasonText = computed(() => {
  const current = policy.value;
  if (!current || current.phase === 'off') return '';
  if (current.status === 'overridden') {
    return t('uploadPolicyReasonOverridden');
  }
  if (!current.runtime.limiting_layer) return '';
  return t('uploadPolicyReasonPrefix', {
    reason: t(limitingLayerI18nKey(current.runtime.limiting_layer)),
  });
});
const canMutate = computed(
  () =>
    isReady.value &&
    !app.uploadPolicySaving &&
    policy.value?.status !== 'snapshot_invalid' &&
    policy.value?.status !== 'target_mismatch' &&
    policy.value?.phase !== 'restoring',
);

function syncDraftFromPolicy(cfg: UploadPolicyConfig | undefined) {
  if (!cfg) return;
  const cloned = clonePolicyConfig(cfg);
  configDraft.value = cloned;
  hourlyGb.value = bytesToGb(cloned.hourly.budget_bytes);
  dailyGb.value = bytesToGb(cloned.daily.budget_bytes);
  monthlyGb.value = bytesToGb(cloned.monthly.budget_bytes);
  configDirty.value = false;
  configError.value = '';
}

watch(
  () => policy.value?.config,
  (cfg) => {
    if (cfg && !configDirty.value) {
      syncDraftFromPolicy(cfg);
    }
  },
  { immediate: true },
);

const effectiveDraftConfig = computed<UploadPolicyConfig>(() => ({
  ...configDraft.value,
  instant: { ...configDraft.value.instant, enabled: true },
  hourly: {
    ...configDraft.value.hourly,
    budget_bytes: gbToBytes(hourlyGb.value),
  },
  daily: {
    ...configDraft.value.daily,
    budget_bytes: gbToBytes(dailyGb.value),
  },
  monthly: {
    ...configDraft.value.monthly,
    budget_bytes: gbToBytes(monthlyGb.value),
  },
}));

const validationIssues = computed(() => validatePolicyConfig(effectiveDraftConfig.value));

function statusTagType(
  status: UploadPolicyStatus | undefined,
): 'success' | 'warning' | 'error' | 'default' {
  switch (status) {
    case 'ok':
      return 'success';
    case 'enabling':
    case 'restoring':
    case 'ledger_reset':
    case 'overridden':
    case 'ineffective':
      return 'warning';
    case 'unreachable':
    case 'target_mismatch':
    case 'snapshot_invalid':
      return 'error';
    default:
      return 'default';
  }
}

function statusLabel(status: UploadPolicyStatus | undefined): string {
  if (!status) return t('uploadPolicyStatus_off');
  const key = `uploadPolicyStatus_${status}`;
  const translated = t(key);
  return translated === key ? status : translated;
}

function formatTime(iso?: string): string {
  return formatPolicyDateTime(iso, locale.value);
}

function warningText(code: string): string {
  if (code === 'unrestricted_torrents') {
    return t('uploadPolicyWarning_unrestricted_torrents', {
      count: policy.value?.runtime.unrestricted_torrents ?? 0,
    });
  }
  const key = `uploadPolicyWarning_${code}`;
  const translated = t(key);
  return translated === key ? code : translated;
}

async function handleRefresh() {
  actionError.value = '';
  if (isReady.value) {
    await app.refreshUploadPolicy();
  } else {
    await app.probeHelper();
  }
}

async function handleToggleEnabled(next: boolean) {
  if (app.uploadPolicySaving) return;
  actionError.value = '';
  actionWarning.value = '';
  try {
    await app.updateUploadPolicy({ enabled: next });
    message.success(t('uploadPolicySaved'));
  } catch (e) {
    if (e instanceof HelperError && e.status === 409 && e.code === 'alt_speed_conflict') {
      altConflictOpen.value = true;
      return;
    }
    actionError.value = errorMessage(e);
  }
}

async function confirmAltSpeedOverride() {
  if (app.uploadPolicySaving) return;
  actionError.value = '';
  actionWarning.value = '';
  try {
    const result = await app.enableUploadPolicyWithAltOverride();
    altConflictOpen.value = false;
    if (result.altDisableFailed) {
      actionWarning.value = t('uploadPolicyAltDisableFailed', {
        error: result.altDisableError || 'RPC error',
      });
    } else {
      message.success(t('uploadPolicySaved'));
    }
  } catch (e) {
    altConflictOpen.value = false;
    actionError.value = errorMessage(e);
  }
}

async function handleToggleThrottled(next: boolean) {
  if (app.uploadPolicySaving) return;
  actionError.value = '';
  try {
    await app.updateUploadPolicy({ throttled_mode: next });
    message.success(t('uploadPolicySaved'));
  } catch (e) {
    actionError.value = errorMessage(e);
  }
}

async function confirmSkipRecovery() {
  if (app.uploadPolicySaving) return;
  actionError.value = '';
  try {
    await app.updateUploadPolicy({ skip_recovery: true });
    skipRecoveryConfirmOpen.value = false;
    message.success(t('uploadPolicySaved'));
  } catch (e) {
    skipRecoveryConfirmOpen.value = false;
    actionError.value = errorMessage(e);
  }
}

async function handleResolveSnapshotInvalid() {
  if (app.uploadPolicySaving) return;
  actionError.value = '';
  try {
    await app.updateUploadPolicy({ snapshot_invalid_action: 'accept_current' });
    snapshotConfirmOpen.value = false;
    message.success(t('uploadPolicySaved'));
  } catch (e) {
    actionError.value = errorMessage(e);
  }
}

async function handleResolveTargetMismatch(action: 'confirm_same_instance' | 'discard_snapshot') {
  if (app.uploadPolicySaving) return;
  actionError.value = '';
  try {
    await app.updateUploadPolicy({ target_mismatch_action: action });
    message.success(t('uploadPolicySaved'));
  } catch (e) {
    actionError.value = errorMessage(e);
  }
}

function markDirty() {
  configDirty.value = true;
  configError.value = '';
}

function addPeriodSlot() {
  markDirty();
  const slots = configDraft.value.periods.slots;
  const lastEnd = slots.length ? slots[slots.length - 1].end_hour : 0;
  const start = Math.min(23, Math.max(0, lastEnd < 24 ? lastEnd : 0));
  const end = Math.min(24, Math.max(start + 1, 24));
  slots.push({
    start_hour: start,
    end_hour: end,
    max_kbps: configDraft.value.floor_kbps,
    budget_percent: 0,
  });
}

function removePeriodSlot(index: number) {
  markDirty();
  configDraft.value.periods.slots.splice(index, 1);
}

async function saveAdvancedConfig() {
  if (app.uploadPolicySaving || validationIssues.value.length > 0) return;
  configError.value = '';
  actionError.value = '';
  try {
    const res = await app.updateUploadPolicy({ config: effectiveDraftConfig.value });
    syncDraftFromPolicy(res.config);
    message.success(t('uploadPolicySaved'));
  } catch (e) {
    configError.value = errorMessage(e);
  }
}

async function confirmResetDefaults() {
  if (app.uploadPolicySaving) return;
  configError.value = '';
  actionError.value = '';
  try {
    const res = await app.updateUploadPolicy({ reset_defaults: true });
    syncDraftFromPolicy(res.config);
    resetConfirmOpen.value = false;
    message.success(t('uploadPolicySaved'));
  } catch (e) {
    resetConfirmOpen.value = false;
    configError.value = errorMessage(e);
  }
}

async function loadHistory() {
  if (historyLoading.value) return;
  historyLoading.value = true;
  historyError.value = '';
  try {
    const res = await app.fetchUploadPolicyHistory(historyDays.value);
    historyItems.value = Array.isArray(res.items) ? res.items : [];
    historyLoaded.value = true;
  } catch (e) {
    historyError.value = errorMessage(e);
  } finally {
    historyLoading.value = false;
  }
}

function exportHistoryCsv() {
  const csv = buildUploadHistoryCsv(historyItems.value);
  downloadText(`upload-policy-history-${historyDays.value}d.csv`, csv, 'text/csv;charset=utf-8');
}

function onExpandedChange(names: string[] | string | null) {
  const list = Array.isArray(names) ? names : names ? [names] : [];
  expandedPanels.value = list;
  if (list.includes('history') && !historyLoaded.value && isReady.value) {
    void loadHistory();
  }
}

watch(historyDays, () => {
  if (expandedPanels.value.includes('history') && isReady.value) {
    void loadHistory();
  }
});

const historyDaysOptions = computed(() => [
  { label: t('uploadPolicyHistoryDays30'), value: 30 },
  { label: t('uploadPolicyHistoryDays90'), value: 90 },
]);
</script>

<template>
  <section class="upload-policy-section" data-testid="upload-policy-section">
    <div class="upload-policy-header">
      <div class="upload-policy-title-group">
        <h3>{{ t('uploadPolicyTitle') }}</h3>
        <NTag
          v-if="isReady && policy"
          size="small"
          :bordered="false"
          :type="statusTagType(policy.status)"
          data-testid="upload-policy-status-tag"
          :data-policy-status="policy.status"
        >
          {{ statusLabel(policy.status) }}
        </NTag>
      </div>
      <NButton
        size="tiny"
        secondary
        :loading="app.uploadPolicyLoading"
        :disabled="app.uploadPolicySaving"
        data-testid="upload-policy-refresh"
        @click="handleRefresh"
      >
        {{ t('uploadPolicyRefresh') }}
      </NButton>
    </div>

    <p class="muted upload-policy-note" data-testid="upload-policy-scope-note">
      {{ t('uploadPolicyScopeNote') }}
    </p>

    <!-- Unavailable states -->
    <template v-if="!isReady">
      <NAlert
        :type="
          app.uploadPolicyAvailability === 'unauthorized' ||
          app.uploadPolicyAvailability === 'upstream_unavailable'
            ? 'error'
            : app.uploadPolicyAvailability === 'absent' ||
                app.uploadPolicyAvailability === 'unknown'
              ? 'info'
              : 'warning'
        "
        :bordered="false"
        data-testid="upload-policy-unavailable"
        :data-availability="app.uploadPolicyAvailability"
      >
        {{ t(`uploadPolicyUnavailable_${app.uploadPolicyAvailability}`) }}
      </NAlert>
      <div class="upload-policy-switches">
        <div class="upload-policy-switch-row">
          <div>
            <label :for="hasLastKnownState ? 'upload-policy-enable-switch-disabled' : undefined">
              {{ t('uploadPolicyEnable') }}
            </label>
            <small
              v-if="hasLastKnownState"
              class="muted upload-policy-subhint"
              data-testid="upload-policy-last-known-state"
            >
              {{ t('uploadPolicyLastKnownState') }}
            </small>
          </div>
          <NSwitch
            v-if="hasLastKnownState"
            id="upload-policy-enable-switch-disabled"
            :value="lastKnownEnabled"
            disabled
            data-testid="upload-policy-enable-switch"
          />
          <span v-else class="muted" data-testid="upload-policy-state-unknown">
            {{ t('uploadPolicyStateUnknown') }}
          </span>
        </div>
      </div>
    </template>

    <!-- Ready state -->
    <template v-else>
      <NAlert
        v-if="app.uploadPolicySaving"
        type="info"
        :bordered="false"
        data-testid="upload-policy-saving-notice"
      >
        {{ t('uploadPolicySaving') }}
      </NAlert>

      <NAlert
        v-if="actionError"
        type="error"
        closable
        data-testid="upload-policy-error"
        @close="actionError = ''"
      >
        {{ actionError }}
      </NAlert>

      <NAlert
        v-if="actionWarning"
        type="warning"
        closable
        data-testid="upload-policy-action-warning"
        @close="actionWarning = ''"
      >
        {{ actionWarning }}
      </NAlert>

      <div v-if="!policy && app.uploadPolicyLoading" class="upload-policy-loading">
        <NSpin size="small" />
      </div>

      <template v-else-if="policy">
        <!-- Critical unlimited warning: NEVER display 0 KB/s -->
        <NAlert
          v-if="policy.runtime.effective_unlimited && policy.phase !== 'off'"
          type="error"
          data-testid="upload-policy-unlimited-warning"
        >
          {{ t('uploadPolicyUnlimitedWarning') }}
        </NAlert>

        <!-- snapshot_invalid resolution -->
        <NAlert
          v-if="policy.status === 'snapshot_invalid'"
          type="error"
          :title="t('uploadPolicySnapshotInvalidTitle')"
          data-testid="upload-policy-snapshot-invalid"
        >
          <p>{{ t('uploadPolicySnapshotInvalidDesc') }}</p>
          <div class="button-row">
            <NButton
              size="small"
              type="error"
              :disabled="app.uploadPolicySaving"
              data-testid="upload-policy-accept-current"
              @click="snapshotConfirmOpen = true"
            >
              {{ t('uploadPolicySnapshotInvalidAction') }}
            </NButton>
          </div>
        </NAlert>

        <!-- target_mismatch resolution -->
        <NAlert
          v-else-if="policy.status === 'target_mismatch'"
          type="error"
          :title="t('uploadPolicyTargetMismatchTitle')"
          data-testid="upload-policy-target-mismatch"
        >
          <p>
            {{
              t('uploadPolicyTargetMismatchDesc', {
                url: policy.original_snapshot?.rpc_url || '—',
              })
            }}
          </p>
          <div class="button-row">
            <NButton
              size="small"
              type="warning"
              :loading="app.uploadPolicySaving"
              data-testid="upload-policy-confirm-same-instance"
              @click="handleResolveTargetMismatch('confirm_same_instance')"
            >
              {{ t('uploadPolicyTargetConfirmSame') }}
            </NButton>
            <NButton
              size="small"
              :loading="app.uploadPolicySaving"
              data-testid="upload-policy-discard-snapshot"
              @click="handleResolveTargetMismatch('discard_snapshot')"
            >
              {{ t('uploadPolicyTargetDiscard') }}
            </NButton>
          </div>
        </NAlert>

        <!-- Other runtime status alerts -->
        <NAlert
          v-else-if="policy.status === 'overridden'"
          type="warning"
          data-testid="upload-policy-overridden-alert"
        >
          {{ t('uploadPolicyOverriddenAlert') }}
        </NAlert>
        <NAlert
          v-else-if="policy.status === 'ineffective'"
          type="warning"
          data-testid="upload-policy-ineffective-alert"
        >
          {{ t('uploadPolicyIneffectiveAlert') }}
        </NAlert>
        <NAlert
          v-else-if="policy.status === 'unreachable'"
          type="error"
          data-testid="upload-policy-unreachable-alert"
        >
          {{ t('uploadPolicyUnreachableAlert') }}
        </NAlert>
        <NAlert
          v-else-if="policy.status === 'ledger_reset'"
          type="warning"
          data-testid="upload-policy-ledger-reset-alert"
        >
          {{ t('uploadPolicyLedgerResetAlert') }}
        </NAlert>

        <!-- Primary switches -->
        <div class="upload-policy-switches">
          <div class="upload-policy-switch-row">
            <label for="upload-policy-enable-switch">{{ t('uploadPolicyEnable') }}</label>
            <NSwitch
              id="upload-policy-enable-switch"
              :value="policy.enabled"
              :loading="app.uploadPolicySaving"
              :disabled="!canMutate"
              data-testid="upload-policy-enable-switch"
              @update:value="handleToggleEnabled"
            />
          </div>
          <div class="upload-policy-switch-row">
            <div>
              <label for="upload-policy-throttled-switch">{{
                t('uploadPolicyThrottledMode')
              }}</label>
              <small class="muted upload-policy-subhint">{{
                t('uploadPolicyThrottledModeHint')
              }}</small>
            </div>
            <NSwitch
              id="upload-policy-throttled-switch"
              :value="policy.throttled_mode"
              :loading="app.uploadPolicySaving"
              :disabled="!canMutate"
              data-testid="upload-policy-throttled-switch"
              @update:value="handleToggleThrottled"
            />
          </div>
        </div>

        <!-- Live speed & reason -->
        <div class="upload-policy-live-card" data-testid="upload-policy-live-summary">
          <div class="upload-policy-live-main">
            <span class="upload-policy-live-label">{{ t('uploadPolicyCurrentLimit') }}</span>
            <strong
              class="upload-policy-live-speed"
              :class="{ 'upload-policy-live-speed--danger': effectiveSpeedDanger }"
              data-testid="upload-policy-effective-speed"
            >
              {{ effectiveSpeedText }}
            </strong>
            <span
              v-if="limitingReasonText"
              class="upload-policy-live-reason"
              data-testid="upload-policy-limiting-reason"
            >
              {{ limitingReasonText }}
            </span>
            <NTag
              v-if="policy.runtime.at_floor && policy.phase !== 'off'"
              size="tiny"
              type="warning"
              :bordered="false"
            >
              {{ t('uploadPolicyAtFloorBadge') }}
            </NTag>
          </div>
          <div class="upload-policy-live-meta muted">
            <span v-if="policy.phase !== 'off'">
              {{ t('uploadPolicyTargetSpeed') }}:
              {{ formatPolicySpeed(policy.runtime.target_speed_kbps) }}
            </span>
            <span>
              {{ t('uploadPolicyActualSpeed') }}:
              {{ formatPolicySpeed(policy.runtime.actual_speed_kbps) }}
            </span>
            <span v-if="policy.runtime.target_peer_limit > 0 && policy.phase !== 'off'">
              {{ t('uploadPolicyPeerTarget') }}: {{ policy.runtime.target_peer_limit }}
            </span>
            <span v-if="effectiveSource">
              {{ t(`uploadPolicySource_${effectiveSource}`) }}
            </span>
          </div>
        </div>

        <!-- Recovery / multi-day / cooldown banners -->
        <NAlert
          v-if="policy.recovery.active"
          type="info"
          :bordered="false"
          data-testid="upload-policy-recovery-banner"
        >
          <div class="upload-policy-inline-banner">
            <span>
              {{
                t('uploadPolicyRecoveryBanner', {
                  week: policy.recovery.week,
                  percent: Math.round(policy.recovery.factor * 100),
                  endsAt: formatTime(policy.recovery.ends_at),
                })
              }}
            </span>
            <NButton
              size="tiny"
              secondary
              :loading="app.uploadPolicySaving"
              :disabled="!canMutate"
              data-testid="upload-policy-skip-recovery"
              @click="skipRecoveryConfirmOpen = true"
            >
              {{ t('uploadPolicySkipRecovery') }}
            </NButton>
          </div>
        </NAlert>

        <NAlert
          v-if="policy.runtime.multi_day_halved"
          type="warning"
          :bordered="false"
          data-testid="upload-policy-multiday-banner"
        >
          {{
            t('uploadPolicyMultiDayHalved', {
              percent: Math.round(policy.runtime.day_budget_factor * 100),
            })
          }}
        </NAlert>

        <NAlert
          v-if="policy.runtime.cooldown_until"
          type="warning"
          :bordered="false"
          data-testid="upload-policy-cooldown-banner"
        >
          {{
            t('uploadPolicyCooldownBanner', { until: formatTime(policy.runtime.cooldown_until) })
          }}
        </NAlert>

        <!-- Warnings -->
        <NAlert
          v-for="warn in policy.warnings"
          :key="warn"
          type="warning"
          :bordered="false"
          :data-testid="`upload-policy-warning-${warn}`"
        >
          {{ warningText(warn) }}
        </NAlert>

        <!-- Window usage progress -->
        <div
          v-if="
            policy.windows.period ||
            policy.windows.hourly ||
            policy.windows.daily ||
            policy.windows.monthly
          "
          class="upload-policy-windows"
          data-testid="upload-policy-windows"
        >
          <div class="upload-policy-windows-title muted">{{ t('uploadPolicyWindowsTitle') }}</div>
          <div class="upload-policy-windows-grid">
            <div v-if="policy.windows.period" class="upload-policy-window-item">
              <div class="upload-policy-window-head">
                <span>
                  {{
                    t('uploadPolicyWindow_period', {
                      start: policy.windows.period.start_hour ?? 0,
                      end: policy.windows.period.end_hour ?? 24,
                    })
                  }}
                </span>
                <span class="muted">
                  {{ formatPolicyBytes(policy.windows.period.estimated_bytes) }} /
                  {{ formatPolicyBytes(policy.windows.period.budget_bytes) }}
                </span>
              </div>
              <NProgress
                type="line"
                :percentage="windowUsagePercent(policy.windows.period)"
                :show-indicator="false"
                :status="windowUsagePercent(policy.windows.period) >= 90 ? 'warning' : 'default'"
              />
              <small class="muted">
                {{
                  t('uploadPolicyWindowAllowed', {
                    speed: formatPolicySpeed(policy.windows.period.allowed_kbps),
                  })
                }}
              </small>
            </div>

            <div v-if="policy.windows.hourly" class="upload-policy-window-item">
              <div class="upload-policy-window-head">
                <span>{{ t('uploadPolicyWindow_hourly') }}</span>
                <span class="muted">
                  {{ formatPolicyBytes(policy.windows.hourly.estimated_bytes) }} /
                  {{ formatPolicyBytes(policy.windows.hourly.budget_bytes) }}
                </span>
              </div>
              <NProgress
                type="line"
                :percentage="windowUsagePercent(policy.windows.hourly)"
                :show-indicator="false"
                :status="windowUsagePercent(policy.windows.hourly) >= 90 ? 'warning' : 'default'"
              />
              <small class="muted">
                {{
                  t('uploadPolicyWindowAllowed', {
                    speed: formatPolicySpeed(policy.windows.hourly.allowed_kbps),
                  })
                }}
              </small>
            </div>

            <div v-if="policy.windows.daily" class="upload-policy-window-item">
              <div class="upload-policy-window-head">
                <span>{{ t('uploadPolicyWindow_daily') }}</span>
                <span class="muted">
                  {{ formatPolicyBytes(policy.windows.daily.estimated_bytes) }} /
                  {{ formatPolicyBytes(policy.windows.daily.budget_bytes) }}
                </span>
              </div>
              <NProgress
                type="line"
                :percentage="windowUsagePercent(policy.windows.daily)"
                :show-indicator="false"
                :status="windowUsagePercent(policy.windows.daily) >= 90 ? 'warning' : 'default'"
              />
              <small class="muted">
                {{
                  t('uploadPolicyWindowAllowed', {
                    speed: formatPolicySpeed(policy.windows.daily.allowed_kbps),
                  })
                }}
              </small>
            </div>

            <div v-if="policy.windows.monthly" class="upload-policy-window-item">
              <div class="upload-policy-window-head">
                <span>{{ t('uploadPolicyWindow_monthly') }}</span>
                <span class="muted">
                  {{ formatPolicyBytes(policy.windows.monthly.estimated_bytes) }} /
                  {{ formatPolicyBytes(policy.windows.monthly.budget_bytes) }}
                </span>
              </div>
              <NProgress
                type="line"
                :percentage="windowUsagePercent(policy.windows.monthly)"
                :show-indicator="false"
                :status="windowUsagePercent(policy.windows.monthly) >= 90 ? 'warning' : 'default'"
              />
              <small class="muted">
                {{
                  t('uploadPolicyWindowAllowed', {
                    speed: formatPolicySpeed(policy.windows.monthly.allowed_kbps),
                  })
                }}
              </small>
            </div>
          </div>
        </div>

        <!-- Default-collapsed subsections -->
        <NCollapse
          :expanded-names="expandedPanels"
          class="upload-policy-collapse"
          @update:expanded-names="onExpandedChange"
        >
          <!-- Advanced settings -->
          <NCollapseItem
            name="advanced"
            :title="t('uploadPolicyAdvancedTitle')"
            data-testid="upload-policy-advanced-panel"
          >
            <div class="form-stack upload-policy-advanced">
              <p class="muted upload-policy-note">{{ t('uploadPolicyAdvancedDefaultNote') }}</p>

              <div class="upload-policy-field-grid">
                <label class="upload-policy-field">
                  <span>{{ t('uploadPolicyFloorKbps') }}</span>
                  <NInputNumber
                    v-model:value="configDraft.floor_kbps"
                    size="small"
                    :min="10"
                    :max="1000"
                    :precision="0"
                    :disabled="app.uploadPolicySaving"
                    data-testid="upload-policy-input-floor"
                    @update:value="markDirty"
                  />
                </label>
                <label class="upload-policy-field">
                  <span>{{ t('uploadPolicyInstantMax') }}</span>
                  <NInputNumber
                    v-model:value="configDraft.instant.max_kbps"
                    size="small"
                    :min="10"
                    :max="1000000"
                    :precision="0"
                    :disabled="app.uploadPolicySaving"
                    data-testid="upload-policy-input-instant"
                    @update:value="markDirty"
                  />
                </label>
              </div>

              <!-- Periods -->
              <div class="upload-policy-rule-block">
                <NCheckbox
                  v-model:checked="configDraft.periods.enabled"
                  :disabled="app.uploadPolicySaving"
                  @update:checked="markDirty"
                >
                  {{ t('uploadPolicyPeriodsEnable') }}
                </NCheckbox>
                <div v-if="configDraft.periods.enabled" class="upload-policy-slots">
                  <div
                    v-for="(slot, idx) in configDraft.periods.slots"
                    :key="idx"
                    class="upload-policy-slot-row"
                  >
                    <label class="upload-policy-slot-cell">
                      <span>{{ t('uploadPolicyPeriodStart') }}</span>
                      <NInputNumber
                        v-model:value="slot.start_hour"
                        size="small"
                        :min="0"
                        :max="23"
                        :precision="0"
                        :disabled="app.uploadPolicySaving"
                        @update:value="markDirty"
                      />
                    </label>
                    <label class="upload-policy-slot-cell">
                      <span>{{ t('uploadPolicyPeriodEnd') }}</span>
                      <NInputNumber
                        v-model:value="slot.end_hour"
                        size="small"
                        :min="1"
                        :max="24"
                        :precision="0"
                        :disabled="app.uploadPolicySaving"
                        @update:value="markDirty"
                      />
                    </label>
                    <label class="upload-policy-slot-cell">
                      <span>{{ t('uploadPolicyPeriodMax') }}</span>
                      <NInputNumber
                        v-model:value="slot.max_kbps"
                        size="small"
                        :min="10"
                        :max="1000000"
                        :precision="0"
                        :disabled="app.uploadPolicySaving"
                        @update:value="markDirty"
                      />
                    </label>
                    <label class="upload-policy-slot-cell">
                      <span>{{ t('uploadPolicyPeriodPercent') }}</span>
                      <NInputNumber
                        v-model:value="slot.budget_percent"
                        size="small"
                        :min="0"
                        :max="100"
                        :precision="0"
                        :disabled="app.uploadPolicySaving"
                        @update:value="markDirty"
                      />
                    </label>
                    <NButton
                      size="tiny"
                      secondary
                      :disabled="app.uploadPolicySaving || configDraft.periods.slots.length <= 1"
                      @click="removePeriodSlot(idx)"
                    >
                      {{ t('uploadPolicyRemoveSlot') }}
                    </NButton>
                  </div>
                  <NButton
                    size="tiny"
                    secondary
                    :disabled="app.uploadPolicySaving"
                    @click="addPeriodSlot"
                  >
                    {{ t('uploadPolicyAddSlot') }}
                  </NButton>
                </div>
              </div>

              <!-- Hourly / Daily / Monthly budgets -->
              <div class="upload-policy-field-grid">
                <div class="upload-policy-rule-block">
                  <NCheckbox
                    v-model:checked="configDraft.hourly.enabled"
                    :disabled="app.uploadPolicySaving"
                    @update:checked="markDirty"
                  >
                    {{ t('uploadPolicyHourlyEnable') }}
                  </NCheckbox>
                  <NInputNumber
                    v-model:value="hourlyGb"
                    size="small"
                    :min="0.1"
                    :step="0.5"
                    :disabled="app.uploadPolicySaving || !configDraft.hourly.enabled"
                    :input-props="{ 'aria-label': t('uploadPolicyHourlyEnable') }"
                    data-testid="upload-policy-input-hourly-gb"
                    @update:value="markDirty"
                  />
                </div>

                <div class="upload-policy-rule-block">
                  <NCheckbox
                    v-model:checked="configDraft.daily.enabled"
                    :disabled="app.uploadPolicySaving"
                    @update:checked="markDirty"
                  >
                    {{ t('uploadPolicyDailyEnable') }}
                  </NCheckbox>
                  <NInputNumber
                    v-model:value="dailyGb"
                    size="small"
                    :min="0.1"
                    :step="1"
                    :disabled="app.uploadPolicySaving || !configDraft.daily.enabled"
                    :input-props="{ 'aria-label': t('uploadPolicyDailyEnable') }"
                    data-testid="upload-policy-input-daily-gb"
                    @update:value="markDirty"
                  />
                </div>

                <div class="upload-policy-rule-block">
                  <NCheckbox
                    v-model:checked="configDraft.monthly.enabled"
                    :disabled="app.uploadPolicySaving"
                    @update:checked="markDirty"
                  >
                    {{ t('uploadPolicyMonthlyEnable') }}
                  </NCheckbox>
                  <NInputNumber
                    v-model:value="monthlyGb"
                    size="small"
                    :min="1"
                    :step="10"
                    :disabled="app.uploadPolicySaving || !configDraft.monthly.enabled"
                    :input-props="{ 'aria-label': t('uploadPolicyMonthlyEnable') }"
                    data-testid="upload-policy-input-monthly-gb"
                    @update:value="markDirty"
                  />
                </div>
              </div>

              <!-- Sustained -->
              <div class="upload-policy-rule-block">
                <NCheckbox
                  v-model:checked="configDraft.sustained.enabled"
                  :disabled="app.uploadPolicySaving"
                  @update:checked="markDirty"
                >
                  {{ t('uploadPolicySustainedEnable') }}
                </NCheckbox>
                <div v-if="configDraft.sustained.enabled" class="upload-policy-field-grid">
                  <label class="upload-policy-field">
                    <span>{{ t('uploadPolicySustainedHighKbps') }}</span>
                    <NInputNumber
                      v-model:value="configDraft.sustained.high_speed_kbps"
                      size="small"
                      :min="10"
                      :max="1000000"
                      :precision="0"
                      :disabled="app.uploadPolicySaving"
                      @update:value="markDirty"
                    />
                  </label>
                  <label class="upload-policy-field">
                    <span>{{ t('uploadPolicySustainedWindowMin') }}</span>
                    <NInputNumber
                      v-model:value="configDraft.sustained.window_minutes"
                      size="small"
                      :min="5"
                      :max="1440"
                      :step="5"
                      :precision="0"
                      :disabled="app.uploadPolicySaving"
                      @update:value="markDirty"
                    />
                  </label>
                  <label class="upload-policy-field">
                    <span>{{ t('uploadPolicySustainedTriggerMin') }}</span>
                    <NInputNumber
                      v-model:value="configDraft.sustained.trigger_minutes"
                      size="small"
                      :min="5"
                      :max="1440"
                      :step="5"
                      :precision="0"
                      :disabled="app.uploadPolicySaving"
                      @update:value="markDirty"
                    />
                  </label>
                  <label class="upload-policy-field">
                    <span>{{ t('uploadPolicySustainedCooldownMin') }}</span>
                    <NInputNumber
                      v-model:value="configDraft.sustained.cooldown_minutes"
                      size="small"
                      :min="5"
                      :max="1440"
                      :precision="0"
                      :disabled="app.uploadPolicySaving"
                      @update:value="markDirty"
                    />
                  </label>
                  <label class="upload-policy-field">
                    <span>{{ t('uploadPolicySustainedDailyMin') }}</span>
                    <NInputNumber
                      v-model:value="configDraft.sustained.daily_high_speed_minutes"
                      size="small"
                      :min="0"
                      :max="1440"
                      :step="5"
                      :precision="0"
                      :disabled="app.uploadPolicySaving"
                      @update:value="markDirty"
                    />
                  </label>
                </div>
              </div>

              <!-- Multi-day & Peer limit -->
              <div class="upload-policy-field-grid">
                <div class="upload-policy-rule-block">
                  <NCheckbox
                    v-model:checked="configDraft.multi_day.enabled"
                    :disabled="app.uploadPolicySaving || !configDraft.daily.enabled"
                    @update:checked="markDirty"
                  >
                    {{ t('uploadPolicyMultiDayEnable') }}
                  </NCheckbox>
                  <div v-if="configDraft.multi_day.enabled" class="upload-policy-field-grid">
                    <label class="upload-policy-field">
                      <span>{{ t('uploadPolicyMultiDayThreshold') }}</span>
                      <NInputNumber
                        v-model:value="configDraft.multi_day.threshold_percent"
                        size="small"
                        :min="1"
                        :max="100"
                        :precision="0"
                        :disabled="app.uploadPolicySaving"
                        @update:value="markDirty"
                      />
                    </label>
                    <label class="upload-policy-field">
                      <span>{{ t('uploadPolicyMultiDayDays') }}</span>
                      <NInputNumber
                        v-model:value="configDraft.multi_day.consecutive_days"
                        size="small"
                        :min="1"
                        :max="7"
                        :precision="0"
                        :disabled="app.uploadPolicySaving"
                        @update:value="markDirty"
                      />
                    </label>
                    <label class="upload-policy-field">
                      <span>{{ t('uploadPolicyMultiDayFactor') }}</span>
                      <NInputNumber
                        v-model:value="configDraft.multi_day.factor"
                        size="small"
                        :min="0.4"
                        :max="0.99"
                        :step="0.05"
                        :disabled="app.uploadPolicySaving"
                        @update:value="markDirty"
                      />
                    </label>
                  </div>
                </div>

                <div class="upload-policy-rule-block">
                  <NCheckbox
                    v-model:checked="configDraft.peer_limit.enabled"
                    :disabled="app.uploadPolicySaving"
                    @update:checked="markDirty"
                  >
                    {{ t('uploadPolicyPeerLimitEnable') }}
                  </NCheckbox>
                  <label v-if="configDraft.peer_limit.enabled" class="upload-policy-field">
                    <span>{{ t('uploadPolicyPeerLimitMax') }}</span>
                    <NInputNumber
                      v-model:value="configDraft.peer_limit.max_peers"
                      size="small"
                      :min="1"
                      :max="65535"
                      :precision="0"
                      :disabled="app.uploadPolicySaving"
                      @update:value="markDirty"
                    />
                  </label>
                </div>
              </div>

              <!-- Validation errors -->
              <NAlert
                v-if="validationIssues.length"
                type="error"
                data-testid="upload-policy-validation-errors"
              >
                <ul class="upload-policy-error-list">
                  <li v-for="(issue, idx) in validationIssues" :key="idx">
                    {{ t(issue.key, issue.params ?? {}) }}
                  </li>
                </ul>
              </NAlert>

              <!-- Server 400 error -->
              <NAlert
                v-if="configError"
                type="error"
                closable
                data-testid="upload-policy-config-error"
                @close="configError = ''"
              >
                {{ configError }}
              </NAlert>

              <div class="button-row">
                <NButton
                  type="primary"
                  size="small"
                  :loading="app.uploadPolicySaving"
                  :disabled="!canMutate || validationIssues.length > 0"
                  data-testid="upload-policy-save-advanced"
                  @click="saveAdvancedConfig"
                >
                  {{ t('uploadPolicySaveAdvanced') }}
                </NButton>
                <NButton
                  size="small"
                  :disabled="!canMutate"
                  data-testid="upload-policy-reset-defaults"
                  @click="resetConfirmOpen = true"
                >
                  {{ t('uploadPolicyResetDefaults') }}
                </NButton>
              </div>
            </div>
          </NCollapseItem>

          <!-- Daily history -->
          <NCollapseItem
            name="history"
            :title="t('uploadPolicyHistoryTitle')"
            data-testid="upload-policy-history-panel"
          >
            <div class="form-stack">
              <div class="upload-policy-toolbar">
                <NSelect
                  v-model:value="historyDays"
                  size="small"
                  class="upload-policy-range-select"
                  :aria-label="t('uploadPolicyHistoryTitle')"
                  :options="historyDaysOptions"
                  :disabled="historyLoading"
                />
                <NButton size="small" :loading="historyLoading" @click="loadHistory">
                  {{ t('uploadPolicyRefresh') }}
                </NButton>
                <NButton
                  size="small"
                  :disabled="!historyItems.length"
                  data-testid="upload-policy-export-csv"
                  @click="exportHistoryCsv"
                >
                  {{ t('uploadPolicyExportCsv') }}
                </NButton>
              </div>
              <small class="muted">{{ t('uploadPolicyHistoryCsvNote') }}</small>
              <NAlert v-if="historyError" type="error" closable @close="historyError = ''">
                {{ historyError }}
              </NAlert>
              <div v-if="historyLoading && !historyLoaded" class="upload-policy-loading">
                <NSpin size="small" />
              </div>
              <p v-else-if="!historyItems.length" class="muted">
                {{ t('uploadPolicyHistoryEmpty') }}
              </p>
              <div v-else class="upload-policy-table-wrap">
                <table class="upload-policy-table" data-testid="upload-policy-history-table">
                  <thead>
                    <tr>
                      <th>{{ t('uploadPolicyHistoryColDate') }}</th>
                      <th>{{ t('uploadPolicyHistoryColRaw') }}</th>
                      <th>{{ t('uploadPolicyHistoryColEstimated') }}</th>
                      <th>{{ t('uploadPolicyHistoryColNote') }}</th>
                    </tr>
                  </thead>
                  <tbody>
                    <tr v-for="item in historyItems" :key="item.date">
                      <td>{{ item.date }}</td>
                      <td>{{ formatPolicyBytes(item.raw_bytes) }}</td>
                      <td>{{ formatPolicyBytes(item.estimated_bytes) }}</td>
                      <td>
                        <NTag
                          v-if="item.has_estimated"
                          size="tiny"
                          type="warning"
                          :bordered="false"
                        >
                          {{ t('uploadPolicyHistoryEstimatedTag') }}
                        </NTag>
                        <span v-else class="muted">—</span>
                      </td>
                    </tr>
                  </tbody>
                </table>
              </div>
            </div>
          </NCollapseItem>

          <!-- Acceptance report -->
          <NCollapseItem
            name="report"
            :title="t('uploadPolicyReportTitle')"
            data-testid="upload-policy-report-panel"
          >
            <UploadPolicyReport v-if="expandedPanels.includes('report')" />
          </NCollapseItem>
        </NCollapse>
      </template>
    </template>

    <!-- Alt-speed conflict confirmation modal (D6) -->
    <NModal
      v-model:show="altConflictOpen"
      preset="card"
      :title="t('uploadPolicyAltConflictTitle')"
      class="dialog small-dialog"
      data-testid="upload-policy-alt-conflict-modal"
    >
      <p>{{ t('uploadPolicyAltConflictBody') }}</p>
      <template #footer>
        <div class="button-row">
          <NButton :disabled="app.uploadPolicySaving" @click="altConflictOpen = false">
            {{ t('cancel') }}
          </NButton>
          <NButton
            type="warning"
            :loading="app.uploadPolicySaving"
            data-testid="upload-policy-alt-conflict-confirm"
            @click="confirmAltSpeedOverride"
          >
            {{ t('uploadPolicyAltConflictConfirm') }}
          </NButton>
        </div>
      </template>
    </NModal>

    <!-- Restore defaults confirmation modal -->
    <NModal
      v-model:show="resetConfirmOpen"
      preset="card"
      :title="t('uploadPolicyResetDefaults')"
      class="dialog small-dialog"
      data-testid="upload-policy-reset-confirm-modal"
    >
      <p>{{ t('uploadPolicyResetDefaultsConfirm') }}</p>
      <template #footer>
        <div class="button-row">
          <NButton :disabled="app.uploadPolicySaving" @click="resetConfirmOpen = false">
            {{ t('cancel') }}
          </NButton>
          <NButton
            type="warning"
            :loading="app.uploadPolicySaving"
            data-testid="upload-policy-reset-confirm-btn"
            @click="confirmResetDefaults"
          >
            {{ t('confirm') }}
          </NButton>
        </div>
      </template>
    </NModal>

    <!-- Skip recovery confirmation modal -->
    <NModal
      v-model:show="skipRecoveryConfirmOpen"
      preset="card"
      :title="t('uploadPolicySkipRecovery')"
      class="dialog small-dialog"
      data-testid="upload-policy-skip-recovery-modal"
    >
      <p>{{ t('uploadPolicySkipRecoveryConfirm') }}</p>
      <template #footer>
        <div class="button-row">
          <NButton
            :disabled="app.uploadPolicySaving"
            data-testid="upload-policy-skip-recovery-cancel"
            @click="skipRecoveryConfirmOpen = false"
          >
            {{ t('cancel') }}
          </NButton>
          <NButton
            type="warning"
            :loading="app.uploadPolicySaving"
            data-testid="upload-policy-skip-recovery-confirm"
            @click="confirmSkipRecovery"
          >
            {{ t('confirm') }}
          </NButton>
        </div>
      </template>
    </NModal>

    <!-- snapshot_invalid confirmation modal -->
    <NModal
      v-model:show="snapshotConfirmOpen"
      preset="card"
      :title="t('uploadPolicySnapshotInvalidTitle')"
      class="dialog small-dialog"
      data-testid="upload-policy-snapshot-confirm-modal"
    >
      <p>{{ t('uploadPolicySnapshotInvalidConfirm') }}</p>
      <template #footer>
        <div class="button-row">
          <NButton :disabled="app.uploadPolicySaving" @click="snapshotConfirmOpen = false">
            {{ t('cancel') }}
          </NButton>
          <NButton
            type="error"
            :loading="app.uploadPolicySaving"
            data-testid="upload-policy-snapshot-confirm-btn"
            @click="handleResolveSnapshotInvalid"
          >
            {{ t('confirm') }}
          </NButton>
        </div>
      </template>
    </NModal>
  </section>
</template>
