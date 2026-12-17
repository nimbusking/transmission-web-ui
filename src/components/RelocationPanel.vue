<script setup lang="ts">
import { computed, reactive, ref, watch } from 'vue';
import { NAlert, NButton, NModal, NProgress, NTag, useMessage } from 'naive-ui';
import { RefreshCw } from '@lucide/vue';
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
import type { RelocationJobSummary, RelocationPhase } from '../services/helper';

const app = useAppStore(),
  { t, te } = useI18n(),
  message = useMessage();

const dialogHeading = ref<HTMLElement>();
watch(dialogHeading, (el) => el?.focus({ preventScroll: true }), { flush: 'post' });

const cancelling = reactive<Record<string, boolean>>({});
const expanded = reactive<Record<string, boolean>>({});
const actionError = ref('');

const batches = computed(() => summarizeRelocationBatches(app.relocationJobs));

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

function needsAttention(phase: RelocationPhase): boolean {
  return phase === 'failed' || phase === 'needs_review' || phase === 'done_with_warnings';
}

async function toggleEvents(job: RelocationJobSummary) {
  const next = !expanded[job.id];
  expanded[job.id] = next;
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

function formatEventTime(iso: string): string {
  const time = Date.parse(iso);
  return Number.isFinite(time) ? new Date(time).toLocaleTimeString() : iso;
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
          @click="app.refreshRelocationJobs()"
        >
          <template #icon><RefreshCw :size="15" aria-hidden="true" /></template>
          {{ t('refresh') }}
        </NButton>
      </div>
    </template>

    <div class="form-stack relocation-panel-body">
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

      <p v-if="!batches.length" class="muted" data-testid="relocation-empty">
        {{ t('relocationEmpty') }}
      </p>

      <section
        v-for="batch in batches"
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
              :status="
                job.phase === 'failed'
                  ? 'error'
                  : job.phase === 'done_with_warnings' || job.phase === 'needs_review'
                    ? 'warning'
                    : job.phase === 'done'
                      ? 'success'
                      : 'default'
              "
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
              >{{ t('relocationSourceDir') }}: <code class="mono">{{ job.source_dir }}</code></small
            >
            <small class="muted"
              >{{ t('relocationTargetDir') }}: <code class="mono">{{ job.target_dir }}</code></small
            >
            <small v-if="needsAttention(job.phase)" class="relocation-current-dir">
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
              {{ expanded[job.id] ? t('relocationHideEvents') : t('relocationShowEvents') }}
            </NButton>
            <ul
              v-if="expanded[job.id] && app.relocationJobDetails.get(job.id)?.events?.length"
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
              v-else-if="!expanded[job.id] && app.relocationJobDetails.get(job.id)?.events?.length"
              class="relocation-last-event muted"
              :title="lastEventMessage(job.id).title"
            >
              {{ t('relocationRecentEvents') }}:
              {{ lastEventMessage(job.id).text }}
            </div>
          </div>
        </article>
      </section>
    </div>

    <template #footer>
      <div class="dialog-actions">
        <NButton @click="app.setRelocationPanelOpen(false)">{{ t('close') }}</NButton>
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
  gap: 12px;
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
.relocation-job-card {
  border: 1px solid var(--border);
  border-radius: 6px;
  padding: 12px;
  background: var(--surface);
  display: flex;
  flex-direction: column;
  gap: 8px;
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
</style>
