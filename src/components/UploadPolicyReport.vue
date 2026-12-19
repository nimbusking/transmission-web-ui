<script setup lang="ts">
import { computed, onMounted, ref, watch } from 'vue';
import { NAlert, NButton, NSelect, NSpin, NTag } from 'naive-ui';
import { useI18n } from 'vue-i18n';
import { useAppStore } from '../stores/app';
import { errorMessage } from '../domain/torrents';
import {
  formatPolicyBytes,
  formatPolicyDateTime,
  formatPolicySpeed,
  sortAuditChecks,
  type AuditCheckLevel,
  type AuditReport,
  type AuditVerdict,
} from '../domain/upload-policy';
import { downloadJson, downloadText } from '../services/files';

const app = useAppStore();
const { t, locale } = useI18n();

const hours = ref<number>(48);
const loading = ref(false);
const downloadingJsonl = ref(false);
const error = ref('');
const report = ref<AuditReport>();

const rangeOptions = computed(() => [
  { label: t('uploadPolicyReportRange_24'), value: 24 },
  { label: t('uploadPolicyReportRange_48'), value: 48 },
  { label: t('uploadPolicyReportRange_168'), value: 168 },
  { label: t('uploadPolicyReportRange_720'), value: 720 },
]);

const sortedChecks = computed(() => (report.value ? sortAuditChecks(report.value.checks) : []));

function verdictTagType(verdict: AuditVerdict): 'success' | 'warning' | 'error' | 'default' {
  if (verdict === 'pass') return 'success';
  if (verdict === 'warn') return 'warning';
  if (verdict === 'fail') return 'error';
  return 'default';
}

function checkLevelTagType(level: AuditCheckLevel): 'success' | 'warning' | 'error' | 'default' {
  if (level === 'pass') return 'success';
  if (level === 'warn') return 'warning';
  if (level === 'fail') return 'error';
  return 'default';
}

function formatDuration(seconds: number): string {
  if (!Number.isFinite(seconds) || seconds <= 0) return '0s';
  const h = Math.floor(seconds / 3600);
  const m = Math.floor((seconds % 3600) / 60);
  const s = Math.round(seconds % 60);
  if (h > 0) return `${h}h ${m}m`;
  if (m > 0) return `${m}m ${s}s`;
  return `${s}s`;
}

function formatCheckValue(value: number, unit: string): string {
  if (unit === 'percent') return `${Number(value).toFixed(1)}%`;
  if (unit === 'seconds') return formatDuration(value);
  if (unit === 'bytes') return formatPolicyBytes(value);
  return String(Math.round(value));
}

function formatTime(iso?: string): string {
  return formatPolicyDateTime(iso, locale.value);
}

function checkTitle(id: string): string {
  const key = `uploadPolicyCheck_${id}`;
  const translated = t(key);
  return translated === key ? id : translated;
}

async function loadReport() {
  if (loading.value) return;
  loading.value = true;
  error.value = '';
  try {
    report.value = await app.fetchUploadPolicyAuditReport(hours.value);
  } catch (e) {
    error.value = errorMessage(e);
  } finally {
    loading.value = false;
  }
}

function downloadReportJson() {
  if (!report.value) return;
  downloadJson(`upload-policy-report-${hours.value}h.json`, report.value);
}

async function downloadRawJsonl() {
  if (downloadingJsonl.value) return;
  downloadingJsonl.value = true;
  error.value = '';
  try {
    const raw = await app.downloadUploadPolicyAuditLog(hours.value);
    downloadText(`upload-audit-${hours.value}h.jsonl`, raw, 'application/x-ndjson;charset=utf-8');
  } catch (e) {
    error.value = errorMessage(e);
  } finally {
    downloadingJsonl.value = false;
  }
}

watch(hours, () => {
  void loadReport();
});

onMounted(() => {
  void loadReport();
});
</script>

<template>
  <div class="upload-policy-report" data-testid="upload-policy-report">
    <p class="muted upload-policy-note" data-testid="upload-policy-report-disclaimer">
      {{ t('uploadPolicyReportDisclaimer') }}
    </p>
    <div class="upload-policy-toolbar">
      <NSelect
        v-model:value="hours"
        size="small"
        class="upload-policy-range-select"
        data-testid="upload-policy-report-range"
        :aria-label="t('uploadPolicyReportTitle')"
        :options="rangeOptions"
        :disabled="loading"
      />
      <NButton
        size="small"
        :loading="loading"
        data-testid="upload-policy-report-refresh"
        @click="loadReport"
      >
        {{ t('uploadPolicyRefresh') }}
      </NButton>
      <NButton
        size="small"
        :disabled="!report"
        data-testid="upload-policy-report-download-json"
        @click="downloadReportJson"
      >
        {{ t('uploadPolicyReportDownloadJson') }}
      </NButton>
      <NButton
        size="small"
        :loading="downloadingJsonl"
        data-testid="upload-policy-report-download-jsonl"
        @click="downloadRawJsonl"
      >
        {{ t('uploadPolicyReportDownloadJsonl') }}
      </NButton>
    </div>

    <NAlert v-if="error" type="error" closable @close="error = ''">{{ error }}</NAlert>

    <div v-if="loading && !report" class="upload-policy-loading">
      <NSpin size="small" />
    </div>

    <template v-else-if="report">
      <div class="upload-policy-report-summary">
        <div class="upload-policy-verdict-row">
          <NTag
            :type="verdictTagType(report.verdict)"
            :bordered="false"
            size="medium"
            data-testid="upload-policy-report-verdict"
            :data-verdict="report.verdict"
          >
            {{ t(`uploadPolicyVerdict_${report.verdict}`) }}
          </NTag>
          <span class="muted">
            {{ formatTime(report.requested_start) }} – {{ formatTime(report.requested_end) }}
          </span>
          <NTag v-if="report.corrupt_lines > 0" type="warning" size="small" :bordered="false">
            {{ t('uploadPolicyReportCorruptLines', { count: report.corrupt_lines }) }}
          </NTag>
        </div>

        <dl class="upload-policy-metrics-grid">
          <div>
            <dt>{{ t('uploadPolicyReportCoverage') }}</dt>
            <dd>{{ report.coverage_percent.toFixed(1) }}%</dd>
          </div>
          <div>
            <dt>{{ t('uploadPolicyReportActiveTime') }}</dt>
            <dd>{{ formatDuration(report.active_seconds) }}</dd>
          </div>
          <div>
            <dt>{{ t('uploadPolicyReportTotalUpload') }}</dt>
            <dd>
              {{ formatPolicyBytes(report.summary.total_raw_bytes) }} /
              {{ formatPolicyBytes(report.summary.total_estimated_bytes) }}
            </dd>
          </div>
          <div>
            <dt>{{ t('uploadPolicyReportSpeedStats') }}</dt>
            <dd>
              {{ formatPolicySpeed(report.summary.avg_speed_kbps, 1) }} /
              {{ formatPolicySpeed(report.summary.max_speed_kbps, 1) }}
            </dd>
          </div>
        </dl>
      </div>

      <ul class="upload-policy-checks" data-testid="upload-policy-report-checks">
        <li
          v-for="check in sortedChecks"
          :key="check.id"
          class="upload-policy-check-item"
          :data-check-id="check.id"
          :data-check-level="check.level"
        >
          <div class="upload-policy-check-head">
            <span class="upload-policy-check-name">{{ checkTitle(check.id) }}</span>
            <NTag
              size="small"
              :bordered="false"
              :type="checkLevelTagType(check.level)"
              :data-testid="`upload-policy-check-level-${check.id}`"
            >
              {{ t(`uploadPolicyCheckLevel_${check.level}`) }}
            </NTag>
          </div>
          <div class="upload-policy-check-meta muted">
            {{
              t('uploadPolicyReportMeasuredLimit', {
                measured: formatCheckValue(check.measured, check.unit),
                limit: formatCheckValue(check.limit, check.unit),
              })
            }}
          </div>
          <ul v-if="check.anomalies?.length" class="upload-policy-anomalies">
            <li v-for="(anom, idx) in check.anomalies" :key="idx">
              <span>{{ formatTime(anom.start) }}</span>
              <span v-if="anom.end"> – {{ formatTime(anom.end) }}</span>
              <span v-if="anom.detail"> · {{ anom.detail }}</span>
              <span v-if="anom.measured !== undefined">
                ({{ formatCheckValue(anom.measured, check.unit)
                }}<template v-if="anom.limit !== undefined">
                  / {{ formatCheckValue(anom.limit, check.unit) }}</template
                >)
              </span>
            </li>
          </ul>
          <small v-if="check.anomaly_total > (check.anomalies?.length ?? 0)" class="muted">
            {{
              t('uploadPolicyReportAnomalyMore', {
                shown: check.anomalies.length,
                total: check.anomaly_total,
              })
            }}
          </small>
        </li>
      </ul>
    </template>
  </div>
</template>
