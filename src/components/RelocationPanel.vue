<script setup lang="ts">
import { computed, reactive, ref, watch } from 'vue';
import { NAlert, NButton, NModal, NProgress, NTag, useMessage } from 'naive-ui';
import { ChevronDown, ChevronRight, RefreshCw, Trash2 } from '@lucide/vue';
import { useI18n } from 'vue-i18n';
import { useAppStore } from '../stores/app';
import { errorMessage, formatBytes, formatDuration } from '../domain/torrents';
import {
  effectiveCopiedBytes,
  formatRelocationWarning,
  isCancellablePhase,
  isTerminalPhase,
  normalizeRelocationHash,
  summarizeRelocationBatches,
} from '../domain/relocation';
import type {
  RelocationBatchSummary,
  RelocationJobSummary,
  RelocationPhase,
} from '../services/helper';

const app = useAppStore(),
  { t, te } = useI18n(),
  message = useMessage();

const dialogHeading = ref<HTMLElement>();
watch(dialogHeading, (el) => el?.focus({ preventScroll: true }), { flush: 'post' });

const view = ref<'overview' | 'history'>('overview');
const clearConfirmOpen = ref(false);
const clearing = ref(false);
const cancelling = reactive<Record<string, boolean>>({});
const acking = reactive<Record<string, boolean>>({});
const expandedEvents = reactive<Record<string, boolean>>({});
const expandedBatches = reactive<Record<string, boolean>>({});
const actionError = ref('');

watch(
  () => app.relocationPanelOpen,
  (open) => {
    if (open) {
      view.value = 'overview';
      actionError.value = '';
    } else {
      clearConfirmOpen.value = false;
    }
  },
);

const activeBatches = computed(() => summarizeRelocationBatches(app.activeRelocationJobs));
const overviewEmpty = computed(
  () =>
    activeBatches.value.length === 0 &&
    app.attentionRelocationJobs.length === 0 &&
    app.recentRelocationBatches.length === 0,
);

function phaseLabel(phase: RelocationPhase): string {
  const key = `relocationPhase_${phase}`;
  return te(key) ? t(key) : phase;
}

function phaseTagType(
  phase: RelocationPhase,
): 'default' | 'info' | 'success' | 'warning' | 'error' {
  if (phase === 'done') return 'success';
  if (phase === 'done_with_warnings' || phase === 'needs_review') return 'warning';
  if (phase === 'failed') return 'error';
  if (phase === 'cancelled' || phase === 'queued') return 'default';
  return 'info';
}

function jobPercent(job: RelocationJobSummary): number {
  const total = Math.max(0, job.total_bytes || 0);
  if (total <= 0) return job.phase === 'done' || job.phase === 'done_with_warnings' ? 100 : 0;
  return Math.min(100, (effectiveCopiedBytes(job) / total) * 100);
}

function currentDir(job: RelocationJobSummary): string {
  const normalized = normalizeRelocationHash(job.hash);
  const torrent = app.torrents.find(
    (row) => normalizeRelocationHash(row.hashString) === normalized,
  );
  if (torrent?.downloadDir) return torrent.downloadDir;
  if (job.phase === 'done' || job.phase === 'done_with_warnings') return job.target_dir;
  return job.source_dir;
}

function isUnackedAbnormal(job: RelocationJobSummary): boolean {
  return (
    (job.phase === 'failed' ||
      job.phase === 'needs_review' ||
      job.phase === 'done_with_warnings') &&
    !job.acknowledged_at
  );
}

function batchCountItems(batch: RelocationBatchSummary) {
  const items: {
    key: string;
    label: string;
    type: 'default' | 'success' | 'warning' | 'error';
  }[] = [];
  if (batch.counts.done > 0) {
    items.push({
      key: 'done',
      label: t('relocationBatchCountDone', { count: batch.counts.done }),
      type: 'success',
    });
  }
  if (batch.counts.done_with_warnings > 0) {
    items.push({
      key: 'done_with_warnings',
      label: t('relocationBatchCountWarnings', { count: batch.counts.done_with_warnings }),
      type: 'warning',
    });
  }
  if (batch.counts.failed > 0) {
    items.push({
      key: 'failed',
      label: t('relocationBatchCountFailed', { count: batch.counts.failed }),
      type: 'error',
    });
  }
  if (batch.counts.needs_review > 0) {
    items.push({
      key: 'needs_review',
      label: t('relocationBatchCountReview', { count: batch.counts.needs_review }),
      type: 'warning',
    });
  }
  if (batch.counts.cancelled > 0) {
    items.push({
      key: 'cancelled',
      label: t('relocationBatchCountCancelled', { count: batch.counts.cancelled }),
      type: 'default',
    });
  }
  return items;
}

function toggleBatch(batchId: string) {
  expandedBatches[batchId] = !expandedBatches[batchId];
}

async function switchView(next: 'overview' | 'history') {
  view.value = next;
  actionError.value = '';
  if (next === 'history') {
    try {
      await app.loadRelocationHistory(true);
    } catch (e) {
      actionError.value = errorMessage(e);
    }
  }
}

async function refreshPanel() {
  actionError.value = '';
  await app.refreshRelocationJobs();
  if (view.value === 'history') {
    try {
      await app.loadRelocationHistory(true);
    } catch (e) {
      actionError.value = errorMessage(e);
    }
  }
}

async function loadMoreHistory() {
  actionError.value = '';
  try {
    await app.loadRelocationHistory(false);
  } catch (e) {
    actionError.value = errorMessage(e);
  }
}

async function toggleEvents(job: RelocationJobSummary) {
  const next = !expandedEvents[job.id];
  expandedEvents[job.id] = next;
  if (next && !app.relocationJobDetails.has(job.id)) {
    await app.loadRelocationJobDetail(job.id);
  }
}

async function cancelJob(job: RelocationJobSummary) {
  if (cancelling[job.id] || app.helperState === 'offline') return;
  cancelling[job.id] = true;
  actionError.value = '';
  try {
    await app.cancelRelocationJob(job.id);
    message.info(t('cancelled'));
  } catch (e) {
    actionError.value = errorMessage(e);
  } finally {
    cancelling[job.id] = false;
  }
}

async function ackJob(job: RelocationJobSummary) {
  if (acking[job.id] || app.helperState === 'offline') return;
  acking[job.id] = true;
  actionError.value = '';
  try {
    await app.ackRelocationJob(job.id);
  } catch (e) {
    actionError.value = errorMessage(e);
  } finally {
    acking[job.id] = false;
  }
}

async function confirmClearFinished() {
  if (clearing.value || app.helperState === 'offline') return;
  clearing.value = true;
  actionError.value = '';
  try {
    const res = await app.clearFinishedRelocations();
    clearConfirmOpen.value = false;
    message.success(t('relocationClearedCount', { count: res.removed }));
  } catch (e) {
    clearConfirmOpen.value = false;
    actionError.value = errorMessage(e);
  } finally {
    clearing.value = false;
  }
}

function formatEventTime(iso: string): string {
  const time = Date.parse(iso);
  return Number.isFinite(time) ? new Date(time).toLocaleTimeString() : iso;
}

function formatBatchTime(iso: string): string {
  const time = Date.parse(iso);
  if (!Number.isFinite(time)) return iso;
  return new Date(time).toLocaleString(undefined, {
    month: '2-digit',
    day: '2-digit',
    hour: '2-digit',
    minute: '2-digit',
  });
}

function formatWarningMessage(msg: string) {
  return formatRelocationWarning(msg, (key) => t(key));
}

function lastEventMessage(jobId: string) {
  return formatWarningMessage(app.relocationJobDetails.get(jobId)?.events?.at(-1)?.msg ?? '');
}
</script>

<template>
  <NModal
    :show="app.relocationPanelOpen"
    :auto-focus="false"
    preset="card"
    class="dialog large-dialog relocation-panel"
    data-testid="relocation-panel"
    @after-enter="dialogHeading?.focus({ preventScroll: true })"
    @update:show="(show) => app.setRelocationPanelOpen(show)"
    @close="app.setRelocationPanelOpen(false)"
  >
    <template #header>
      <div class="relocation-panel-header">
        <span ref="dialogHeading" class="settings-dialog-heading" tabindex="-1">{{
          t('relocationPanelTitle')
        }}</span>
        <NButton
          size="small"
          quaternary
          :loading="app.helperLoading"
          :disabled="app.helperState === 'absent'"
          :aria-label="t('refresh')"
          @click="refreshPanel"
        >
          <template #icon><RefreshCw :size="15" aria-hidden="true" /></template>
          {{ t('refresh') }}
        </NButton>
      </div>
    </template>

    <div class="form-stack relocation-panel-body">
      <div class="relocation-panel-toolbar">
        <div class="relocation-view-tabs" role="tablist" :aria-label="t('relocationPanelTitle')">
          <NButton
            size="small"
            role="tab"
            :aria-selected="view === 'overview'"
            :type="view === 'overview' ? 'primary' : 'default'"
            :secondary="view === 'overview'"
            :quaternary="view !== 'overview'"
            data-testid="relocation-view-overview"
            @click="switchView('overview')"
          >
            {{ t('relocationViewCurrent') }}
          </NButton>
          <NButton
            size="small"
            role="tab"
            :aria-selected="view === 'history'"
            :type="view === 'history' ? 'primary' : 'default'"
            :secondary="view === 'history'"
            :quaternary="view !== 'history'"
            data-testid="relocation-view-history"
            @click="switchView('history')"
          >
            {{ t('relocationViewHistory') }}
          </NButton>
        </div>
        <NButton
          size="small"
          secondary
          :disabled="app.helperState === 'offline' || app.helperState === 'absent' || clearing"
          data-testid="relocation-clear-btn"
          @click="clearConfirmOpen = true"
        >
          <template #icon><Trash2 :size="14" aria-hidden="true" /></template>
          {{ t('relocationClearFinished') }}
        </NButton>
      </div>

      <NAlert
        v-if="app.helperState === 'offline'"
        type="warning"
        :bordered="false"
        data-testid="relocation-offline-alert"
        role="status"
      >
        {{ t('relocationOfflineNotice') }}
      </NAlert>
      <NAlert
        v-if="actionError"
        type="error"
        closable
        data-testid="relocation-action-error"
        @close="actionError = ''"
      >
        {{ actionError }}
      </NAlert>

      <template v-if="view === 'overview'">
        <p v-if="overviewEmpty" class="muted" data-testid="relocation-empty">
          {{ t('relocationEmpty') }}
        </p>

        <!-- Section 1: Active jobs (grouped by batch, pinned at top) -->
        <section
          v-if="activeBatches.length"
          class="relocation-section"
          data-testid="relocation-section-active"
        >
          <div class="relocation-section-head">
            <h3>{{ t('relocationSectionActive') }}</h3>
            <NTag size="small" :bordered="false" type="info">{{
              app.activeRelocationJobs.length
            }}</NTag>
          </div>
          <div
            v-for="batch in activeBatches"
            :key="batch.key"
            class="relocation-batch"
            :data-batch-id="batch.batchId || batch.key"
          >
            <div v-if="batch.totalCount > 1" class="relocation-batch-summary">
              <div class="relocation-batch-meta">
                <strong>{{
                  t('relocationBatchProgress', {
                    done: batch.doneCount,
                    total: batch.totalCount,
                    copied: formatBytes(batch.copiedBytes),
                    totalSize: formatBytes(batch.totalBytes),
                  })
                }}</strong>
                <span class="mono">{{ batch.percent.toFixed(1) }}%</span>
              </div>
              <NProgress
                type="line"
                :percentage="Number(batch.percent.toFixed(1))"
                :show-indicator="false"
                :height="6"
              />
            </div>

            <article
              v-for="job in batch.jobs"
              :key="job.id"
              class="relocation-job-card"
              :data-relocation-job="job.id"
              :data-relocation-phase="job.phase"
            >
              <div class="relocation-job-head">
                <strong class="relocation-job-name" :title="job.name">{{ job.name }}</strong>
                <div class="relocation-job-actions">
                  <NTag
                    size="small"
                    :bordered="false"
                    :type="phaseTagType(job.phase)"
                    data-testid="relocation-job-phase"
                    >{{ phaseLabel(job.phase) }}</NTag
                  >
                  <NButton
                    v-if="isCancellablePhase(job.phase)"
                    size="tiny"
                    type="error"
                    secondary
                    :loading="!!cancelling[job.id]"
                    :disabled="app.helperState === 'offline'"
                    data-testid="relocation-cancel-btn"
                    @click="cancelJob(job)"
                    >{{ t('relocationCancelJob') }}</NButton
                  >
                </div>
              </div>

              <div class="relocation-job-progress">
                <NProgress
                  type="line"
                  :percentage="Number(jobPercent(job).toFixed(1))"
                  status="default"
                  :show-indicator="false"
                  :height="6"
                />
                <div class="relocation-job-metrics">
                  <span class="mono"
                    >{{ formatBytes(effectiveCopiedBytes(job)) }} /
                    {{ formatBytes(job.total_bytes) }}</span
                  >
                  <span v-if="job.phase === 'copying' && (job.speed_bps ?? 0) > 0" class="muted">
                    {{
                      t('relocationSpeedEta', {
                        speed: formatBytes(job.speed_bps ?? 0, true),
                        eta: formatDuration(job.eta_seconds ?? -1),
                      })
                    }}
                  </span>
                  <span v-else-if="!isTerminalPhase(job.phase)" class="muted">
                    {{ phaseLabel(job.phase) }}
                  </span>
                </div>
              </div>

              <div class="relocation-job-paths">
                <small class="muted"
                  >{{ t('relocationSourceDir') }}:
                  <code class="mono">{{ job.source_dir }}</code></small
                >
                <small class="muted"
                  >{{ t('relocationTargetDir') }}:
                  <code class="mono">{{ job.target_dir }}</code></small
                >
              </div>

              <NAlert
                v-if="job.warnings?.length"
                type="warning"
                :bordered="false"
                data-testid="relocation-job-warnings"
              >
                <div
                  v-for="(warn, idx) in job.warnings"
                  :key="idx"
                  :title="formatWarningMessage(warn).title"
                >
                  {{ formatWarningMessage(warn).text }}
                </div>
              </NAlert>

              <div class="relocation-events-section">
                <NButton text size="tiny" @click="toggleEvents(job)">
                  {{
                    expandedEvents[job.id] ? t('relocationHideEvents') : t('relocationShowEvents')
                  }}
                </NButton>
                <ul
                  v-if="
                    expandedEvents[job.id] && app.relocationJobDetails.get(job.id)?.events?.length
                  "
                  class="relocation-events-list"
                >
                  <li
                    v-for="(ev, idx) in app.relocationJobDetails.get(job.id)!.events.slice(-8)"
                    :key="idx"
                  >
                    <span class="mono muted">{{ formatEventTime(ev.at) }}</span>
                    <span :title="formatWarningMessage(ev.msg).title">{{
                      formatWarningMessage(ev.msg).text
                    }}</span>
                  </li>
                </ul>
                <div
                  v-else-if="
                    !expandedEvents[job.id] && app.relocationJobDetails.get(job.id)?.events?.length
                  "
                  class="relocation-last-event muted"
                  :title="lastEventMessage(job.id).title"
                >
                  {{ t('relocationRecentEvents') }}:
                  {{ lastEventMessage(job.id).text }}
                </div>
              </div>
            </article>
          </div>
        </section>

        <!-- Section 2: Attention jobs (unacknowledged failed / needs_review / done_with_warnings) -->
        <section
          v-if="app.attentionRelocationJobs.length"
          class="relocation-section"
          data-testid="relocation-section-attention"
        >
          <div class="relocation-section-head">
            <h3>{{ t('relocationSectionAttention') }}</h3>
            <NTag size="small" :bordered="false" type="warning">{{
              app.attentionRelocationJobs.length
            }}</NTag>
          </div>

          <article
            v-for="job in app.attentionRelocationJobs"
            :key="job.id"
            class="relocation-job-card relocation-attention-card"
            :data-relocation-job="job.id"
            :data-relocation-phase="job.phase"
          >
            <div class="relocation-job-head">
              <strong class="relocation-job-name" :title="job.name">{{ job.name }}</strong>
              <div class="relocation-job-actions">
                <NTag
                  size="small"
                  :bordered="false"
                  :type="phaseTagType(job.phase)"
                  data-testid="relocation-job-phase"
                  >{{ phaseLabel(job.phase) }}</NTag
                >
                <NButton
                  size="tiny"
                  type="warning"
                  secondary
                  :loading="!!acking[job.id]"
                  :disabled="app.helperState === 'offline'"
                  data-testid="relocation-ack-btn"
                  @click="ackJob(job)"
                  >{{ t('relocationAck') }}</NButton
                >
              </div>
            </div>

            <div class="relocation-job-paths">
              <small class="muted"
                >{{ t('relocationSourceDir') }}:
                <code class="mono">{{ job.source_dir }}</code></small
              >
              <small class="muted"
                >{{ t('relocationTargetDir') }}:
                <code class="mono">{{ job.target_dir }}</code></small
              >
              <small class="relocation-current-dir" data-testid="relocation-current-dir">
                {{ t('relocationCurrentDir') }}: <code class="mono">{{ currentDir(job) }}</code>
              </small>
            </div>

            <NAlert
              v-if="job.error"
              :type="job.phase === 'needs_review' ? 'warning' : 'error'"
              :bordered="false"
              data-testid="relocation-job-error"
            >
              {{ job.error }}
            </NAlert>

            <NAlert
              v-if="job.warnings?.length"
              type="warning"
              :bordered="false"
              data-testid="relocation-job-warnings"
            >
              <div
                v-for="(warn, idx) in job.warnings"
                :key="idx"
                :title="formatWarningMessage(warn).title"
              >
                {{ formatWarningMessage(warn).text }}
              </div>
            </NAlert>

            <div
              v-if="job.residual_files?.length"
              class="relocation-residuals"
              data-testid="relocation-residuals"
            >
              <strong>{{ t('relocationResidualFiles') }}</strong>
              <ul>
                <li v-for="(file, idx) in job.residual_files" :key="idx" class="mono">
                  {{ file }}
                </li>
              </ul>
            </div>

            <div class="relocation-events-section">
              <NButton text size="tiny" @click="toggleEvents(job)">
                {{ expandedEvents[job.id] ? t('relocationHideEvents') : t('relocationShowEvents') }}
              </NButton>
              <ul
                v-if="
                  expandedEvents[job.id] && app.relocationJobDetails.get(job.id)?.events?.length
                "
                class="relocation-events-list"
              >
                <li
                  v-for="(ev, idx) in app.relocationJobDetails.get(job.id)!.events.slice(-8)"
                  :key="idx"
                >
                  <span class="mono muted">{{ formatEventTime(ev.at) }}</span>
                  <span :title="formatWarningMessage(ev.msg).title">{{
                    formatWarningMessage(ev.msg).text
                  }}</span>
                </li>
              </ul>
              <div
                v-else-if="
                  !expandedEvents[job.id] && app.relocationJobDetails.get(job.id)?.events?.length
                "
                class="relocation-last-event muted"
                :title="lastEventMessage(job.id).title"
              >
                {{ t('relocationRecentEvents') }}:
                {{ lastEventMessage(job.id).text }}
              </div>
            </div>
          </article>
        </section>

        <!-- Section 3: Recently finished batches (within 24 hours, collapsed per batch) -->
        <section
          v-if="app.recentRelocationBatches.length"
          class="relocation-section"
          data-testid="relocation-section-recent"
        >
          <div class="relocation-section-head">
            <h3>{{ t('relocationSectionRecent') }}</h3>
            <small class="muted">{{ t('relocationSectionRecentHint') }}</small>
          </div>

          <div
            v-for="batch in app.recentRelocationBatches"
            :key="batch.batch_id"
            class="relocation-batch-row"
            data-testid="relocation-batch-row"
            :data-batch-id="batch.batch_id"
          >
            <button
              type="button"
              class="relocation-batch-toggle"
              :aria-expanded="!!expandedBatches[batch.batch_id]"
              :aria-label="
                expandedBatches[batch.batch_id]
                  ? t('relocationBatchCollapse')
                  : t('relocationBatchExpand')
              "
              data-testid="relocation-batch-toggle"
              @click="toggleBatch(batch.batch_id)"
            >
              <ChevronDown v-if="expandedBatches[batch.batch_id]" :size="15" aria-hidden="true" />
              <ChevronRight v-else :size="15" aria-hidden="true" />
              <span class="relocation-batch-time mono muted">{{
                formatBatchTime(batch.finished_at)
              }}</span>
              <code class="relocation-batch-target mono" :title="batch.target_dir">{{
                batch.target_dir
              }}</code>
              <span class="relocation-batch-size mono muted">{{
                formatBytes(batch.total_bytes)
              }}</span>
              <span class="relocation-batch-counts">
                <NTag
                  v-for="item in batchCountItems(batch)"
                  :key="item.key"
                  size="small"
                  :bordered="false"
                  :type="item.type"
                  >{{ item.label }}</NTag
                >
              </span>
            </button>

            <div
              v-if="expandedBatches[batch.batch_id]"
              class="relocation-batch-jobs"
              data-testid="relocation-batch-jobs"
            >
              <article
                v-for="job in batch.jobs"
                :key="job.id"
                class="relocation-job-card"
                :data-relocation-job="job.id"
                :data-relocation-phase="job.phase"
              >
                <div class="relocation-job-head">
                  <strong class="relocation-job-name" :title="job.name">{{ job.name }}</strong>
                  <div class="relocation-job-actions">
                    <NTag
                      size="small"
                      :bordered="false"
                      :type="phaseTagType(job.phase)"
                      data-testid="relocation-job-phase"
                      >{{ phaseLabel(job.phase) }}</NTag
                    >
                    <NTag v-if="job.acknowledged_at" size="small" :bordered="false" type="default">
                      {{ t('relocationAcked') }}
                    </NTag>
                    <NButton
                      v-else-if="isUnackedAbnormal(job)"
                      size="tiny"
                      type="warning"
                      secondary
                      :loading="!!acking[job.id]"
                      :disabled="app.helperState === 'offline'"
                      data-testid="relocation-ack-btn"
                      @click="ackJob(job)"
                      >{{ t('relocationAck') }}</NButton
                    >
                  </div>
                </div>

                <div class="relocation-job-metrics">
                  <span class="mono">{{ formatBytes(job.total_bytes) }}</span>
                  <span class="mono muted">{{ formatBatchTime(job.updated_at) }}</span>
                </div>

                <div class="relocation-job-paths">
                  <small class="muted"
                    >{{ t('relocationSourceDir') }}:
                    <code class="mono">{{ job.source_dir }}</code></small
                  >
                  <small class="muted"
                    >{{ t('relocationTargetDir') }}:
                    <code class="mono">{{ job.target_dir }}</code></small
                  >
                </div>

                <NAlert
                  v-if="job.error"
                  :type="job.phase === 'needs_review' ? 'warning' : 'error'"
                  :bordered="false"
                  data-testid="relocation-job-error"
                >
                  {{ job.error }}
                </NAlert>

                <NAlert
                  v-if="job.warnings?.length"
                  type="warning"
                  :bordered="false"
                  data-testid="relocation-job-warnings"
                >
                  <div
                    v-for="(warn, idx) in job.warnings"
                    :key="idx"
                    :title="formatWarningMessage(warn).title"
                  >
                    {{ formatWarningMessage(warn).text }}
                  </div>
                </NAlert>

                <div
                  v-if="job.residual_files?.length"
                  class="relocation-residuals"
                  data-testid="relocation-residuals"
                >
                  <strong>{{ t('relocationResidualFiles') }}</strong>
                  <ul>
                    <li v-for="(file, idx) in job.residual_files" :key="idx" class="mono">
                      {{ file }}
                    </li>
                  </ul>
                </div>

                <div class="relocation-events-section">
                  <NButton text size="tiny" @click="toggleEvents(job)">
                    {{
                      expandedEvents[job.id] ? t('relocationHideEvents') : t('relocationShowEvents')
                    }}
                  </NButton>
                  <ul
                    v-if="
                      expandedEvents[job.id] && app.relocationJobDetails.get(job.id)?.events?.length
                    "
                    class="relocation-events-list"
                  >
                    <li
                      v-for="(ev, idx) in app.relocationJobDetails.get(job.id)!.events.slice(-8)"
                      :key="idx"
                    >
                      <span class="mono muted">{{ formatEventTime(ev.at) }}</span>
                      <span :title="formatWarningMessage(ev.msg).title">{{
                        formatWarningMessage(ev.msg).text
                      }}</span>
                    </li>
                  </ul>
                  <div
                    v-else-if="
                      !expandedEvents[job.id] &&
                      app.relocationJobDetails.get(job.id)?.events?.length
                    "
                    class="relocation-last-event muted"
                    :title="lastEventMessage(job.id).title"
                  >
                    {{ t('relocationRecentEvents') }}:
                    {{ lastEventMessage(job.id).text }}
                  </div>
                </div>
              </article>
            </div>
          </div>
        </section>
      </template>

      <!-- History view (paginated finished batches, 20 per page) -->
      <section v-else class="relocation-section" data-testid="relocation-section-history">
        <p
          v-if="!app.historyRelocationLoading && !app.historyRelocationBatches.length"
          class="muted"
          data-testid="relocation-history-empty"
        >
          {{ t('relocationHistoryEmpty') }}
        </p>

        <div
          v-for="batch in app.historyRelocationBatches"
          :key="batch.batch_id"
          class="relocation-batch-row"
          data-testid="relocation-history-batch-row"
          :data-batch-id="batch.batch_id"
        >
          <button
            type="button"
            class="relocation-batch-toggle"
            :aria-expanded="!!expandedBatches[batch.batch_id]"
            :aria-label="
              expandedBatches[batch.batch_id]
                ? t('relocationBatchCollapse')
                : t('relocationBatchExpand')
            "
            data-testid="relocation-batch-toggle"
            @click="toggleBatch(batch.batch_id)"
          >
            <ChevronDown v-if="expandedBatches[batch.batch_id]" :size="15" aria-hidden="true" />
            <ChevronRight v-else :size="15" aria-hidden="true" />
            <span class="relocation-batch-time mono muted">{{
              formatBatchTime(batch.finished_at)
            }}</span>
            <code class="relocation-batch-target mono" :title="batch.target_dir">{{
              batch.target_dir
            }}</code>
            <span class="relocation-batch-size mono muted">{{
              formatBytes(batch.total_bytes)
            }}</span>
            <span class="relocation-batch-counts">
              <NTag
                v-for="item in batchCountItems(batch)"
                :key="item.key"
                size="small"
                :bordered="false"
                :type="item.type"
                >{{ item.label }}</NTag
              >
            </span>
          </button>

          <div
            v-if="expandedBatches[batch.batch_id]"
            class="relocation-batch-jobs"
            data-testid="relocation-batch-jobs"
          >
            <article
              v-for="job in batch.jobs"
              :key="job.id"
              class="relocation-job-card"
              :data-relocation-job="job.id"
              :data-relocation-phase="job.phase"
            >
              <div class="relocation-job-head">
                <strong class="relocation-job-name" :title="job.name">{{ job.name }}</strong>
                <div class="relocation-job-actions">
                  <NTag
                    size="small"
                    :bordered="false"
                    :type="phaseTagType(job.phase)"
                    data-testid="relocation-job-phase"
                    >{{ phaseLabel(job.phase) }}</NTag
                  >
                  <NTag v-if="job.acknowledged_at" size="small" :bordered="false" type="default">
                    {{ t('relocationAcked') }}
                  </NTag>
                  <NButton
                    v-else-if="isUnackedAbnormal(job)"
                    size="tiny"
                    type="warning"
                    secondary
                    :loading="!!acking[job.id]"
                    :disabled="app.helperState === 'offline'"
                    data-testid="relocation-ack-btn"
                    @click="ackJob(job)"
                    >{{ t('relocationAck') }}</NButton
                  >
                </div>
              </div>

              <div class="relocation-job-metrics">
                <span class="mono">{{ formatBytes(job.total_bytes) }}</span>
                <span class="mono muted">{{ formatBatchTime(job.updated_at) }}</span>
              </div>

              <div class="relocation-job-paths">
                <small class="muted"
                  >{{ t('relocationSourceDir') }}:
                  <code class="mono">{{ job.source_dir }}</code></small
                >
                <small class="muted"
                  >{{ t('relocationTargetDir') }}:
                  <code class="mono">{{ job.target_dir }}</code></small
                >
              </div>

              <NAlert
                v-if="job.error"
                :type="job.phase === 'needs_review' ? 'warning' : 'error'"
                :bordered="false"
                data-testid="relocation-job-error"
              >
                {{ job.error }}
              </NAlert>

              <NAlert
                v-if="job.warnings?.length"
                type="warning"
                :bordered="false"
                data-testid="relocation-job-warnings"
              >
                <div
                  v-for="(warn, idx) in job.warnings"
                  :key="idx"
                  :title="formatWarningMessage(warn).title"
                >
                  {{ formatWarningMessage(warn).text }}
                </div>
              </NAlert>

              <div
                v-if="job.residual_files?.length"
                class="relocation-residuals"
                data-testid="relocation-residuals"
              >
                <strong>{{ t('relocationResidualFiles') }}</strong>
                <ul>
                  <li v-for="(file, idx) in job.residual_files" :key="idx" class="mono">
                    {{ file }}
                  </li>
                </ul>
              </div>

              <div class="relocation-events-section">
                <NButton text size="tiny" @click="toggleEvents(job)">
                  {{
                    expandedEvents[job.id] ? t('relocationHideEvents') : t('relocationShowEvents')
                  }}
                </NButton>
                <ul
                  v-if="
                    expandedEvents[job.id] && app.relocationJobDetails.get(job.id)?.events?.length
                  "
                  class="relocation-events-list"
                >
                  <li
                    v-for="(ev, idx) in app.relocationJobDetails.get(job.id)!.events.slice(-8)"
                    :key="idx"
                  >
                    <span class="mono muted">{{ formatEventTime(ev.at) }}</span>
                    <span :title="formatWarningMessage(ev.msg).title">{{
                      formatWarningMessage(ev.msg).text
                    }}</span>
                  </li>
                </ul>
                <div
                  v-else-if="
                    !expandedEvents[job.id] && app.relocationJobDetails.get(job.id)?.events?.length
                  "
                  class="relocation-last-event muted"
                  :title="lastEventMessage(job.id).title"
                >
                  {{ t('relocationRecentEvents') }}:
                  {{ lastEventMessage(job.id).text }}
                </div>
              </div>
            </article>
          </div>
        </div>

        <div v-if="app.historyRelocationNextBefore" class="relocation-history-footer">
          <NButton
            size="small"
            secondary
            :loading="app.historyRelocationLoading"
            :disabled="app.helperState === 'offline'"
            data-testid="relocation-load-more"
            @click="loadMoreHistory"
          >
            {{ t('relocationLoadMore') }}
          </NButton>
        </div>
        <p
          v-else-if="app.historyRelocationLoaded && app.historyRelocationBatches.length"
          class="muted relocation-history-end"
        >
          {{ t('relocationNoMoreHistory') }}
        </p>
      </section>
    </div>

    <template #footer>
      <div class="dialog-actions">
        <NButton @click="app.setRelocationPanelOpen(false)">{{ t('close') }}</NButton>
      </div>
    </template>
  </NModal>

  <NModal
    v-if="clearConfirmOpen"
    :show="clearConfirmOpen"
    preset="card"
    class="dialog"
    :title="t('relocationClearConfirmTitle')"
    data-testid="relocation-clear-confirm"
    @update:show="(show) => (clearConfirmOpen = show)"
    @close="clearConfirmOpen = false"
  >
    <p>{{ t('relocationClearConfirmMessage') }}</p>
    <template #footer>
      <div class="dialog-actions">
        <NButton
          :disabled="clearing"
          data-testid="relocation-clear-cancel-btn"
          @click="clearConfirmOpen = false"
          >{{ t('cancel') }}</NButton
        >
        <NButton
          type="error"
          :loading="clearing"
          data-testid="relocation-clear-confirm-btn"
          @click="confirmClearFinished"
          >{{ t('confirm') }}</NButton
        >
      </div>
    </template>
  </NModal>
</template>

<style scoped>
.relocation-panel-header {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  width: 100%;
  padding-right: 12px;
}
.relocation-panel-body {
  gap: 14px;
}
.relocation-panel-toolbar {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  flex-wrap: wrap;
}
.relocation-view-tabs {
  display: flex;
  align-items: center;
  gap: 6px;
}
.relocation-section {
  display: flex;
  flex-direction: column;
  gap: 8px;
}
.relocation-section-head {
  display: flex;
  align-items: center;
  gap: 8px;
}
.relocation-section-head h3 {
  margin: 0;
  font-size: 13px;
  font-weight: 600;
}
.relocation-batch {
  display: flex;
  flex-direction: column;
  gap: 8px;
}
.relocation-batch-summary {
  padding: 10px 12px;
  border-radius: 6px;
  background: var(--subtle);
  border: 1px solid var(--border);
  display: flex;
  flex-direction: column;
  gap: 6px;
}
.relocation-batch-meta {
  display: flex;
  justify-content: space-between;
  align-items: baseline;
  gap: 8px;
  flex-wrap: wrap;
}
.relocation-batch-row {
  border: 1px solid var(--border);
  border-radius: 6px;
  background: var(--surface);
  overflow: hidden;
}
.relocation-batch-toggle {
  width: 100%;
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
  padding: 9px 12px;
  background: none;
  border: 0;
  color: var(--text);
  text-align: left;
}
.relocation-batch-toggle:hover {
  background: var(--subtle);
}
.relocation-batch-toggle:focus-visible {
  outline: 2px solid var(--accent);
  outline-offset: -2px;
}
.relocation-batch-time {
  font-size: 12px;
  flex-shrink: 0;
}
.relocation-batch-target {
  min-width: 0;
  flex: 1 1 140px;
  font-size: 12px;
  overflow-wrap: anywhere;
}
.relocation-batch-size {
  font-size: 12px;
  flex-shrink: 0;
}
.relocation-batch-counts {
  display: flex;
  align-items: center;
  gap: 4px;
  flex-wrap: wrap;
}
.relocation-batch-jobs {
  border-top: 1px solid var(--border);
  padding: 10px;
  background: var(--subtle);
  display: flex;
  flex-direction: column;
  gap: 8px;
}
.relocation-job-card {
  border: 1px solid var(--border);
  border-radius: 6px;
  padding: 12px;
  background: var(--surface);
  display: flex;
  flex-direction: column;
  gap: 8px;
}
.relocation-attention-card {
  border-color: rgba(240, 160, 32, 0.5);
}
.relocation-job-head {
  display: flex;
  justify-content: space-between;
  align-items: center;
  gap: 10px;
  flex-wrap: wrap;
}
.relocation-job-name {
  min-width: 0;
  flex: 1;
  overflow-wrap: anywhere;
  font-size: 13px;
}
.relocation-job-actions {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-shrink: 0;
}
.relocation-job-progress {
  display: flex;
  flex-direction: column;
  gap: 4px;
}
.relocation-job-metrics {
  display: flex;
  justify-content: space-between;
  align-items: baseline;
  gap: 8px;
  flex-wrap: wrap;
  font-size: 12px;
}
.relocation-job-paths {
  display: flex;
  flex-direction: column;
  gap: 2px;
  overflow-wrap: anywhere;
}
.relocation-current-dir {
  color: var(--text);
  font-weight: 500;
}
.relocation-residuals {
  font-size: 12px;
  background: var(--subtle);
  padding: 8px 10px;
  border-radius: 6px;
}
.relocation-residuals ul,
.relocation-events-list {
  margin: 4px 0 0;
  padding-left: 18px;
  font-size: 11px;
  overflow-wrap: anywhere;
}
.relocation-events-list li {
  display: flex;
  gap: 8px;
  flex-wrap: wrap;
}
.relocation-last-event {
  font-size: 11px;
  overflow-wrap: anywhere;
}
.relocation-history-footer {
  display: flex;
  justify-content: center;
  padding-top: 4px;
}
.relocation-history-end {
  text-align: center;
  font-size: 12px;
  margin: 4px 0 0;
}
</style>
