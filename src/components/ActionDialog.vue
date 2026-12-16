<script setup lang="ts">
import { compatibilityMessage } from '../i18n/compatibility';
import { reactive, ref, computed, onUnmounted, watch } from 'vue';
import {
  NModal,
  NButton,
  NInput,
  NInputNumber,
  NCheckbox,
  NSelect,
  NAlert,
  NSpin,
  useMessage,
} from 'naive-ui';
import { useI18n } from 'vue-i18n';
import PathInput from './PathInput.vue';
import { useAppStore } from '../stores/app';
import type { ItemResult, TorrentTarget } from '../domain/types';
import { LIMIT_FIELDS, type LimitIntent, type LimitBaseline } from '../domain/limits';
import { safeCount } from '../domain/status';
import { errorMessage, formatBytes, uniqueId } from '../domain/torrents';
import { groupPreflightItems, normalizeRelocationHash } from '../domain/relocation';
import { HelperError, type PreflightResult } from '../services/helper';
const props = defineProps<{ action: string; targets: TorrentTarget[] }>(),
  emit = defineEmits<{ close: [] }>();
const app = useAppStore(),
  { t, te } = useI18n(),
  message = useMessage(),
  frozen = props.targets.map((x) => ({ ...x }));
const names = frozen.map((x) => app.byId.get(x.id)?.name ?? x.hashString);
const name = ref(names[0] ?? ''),
  directory = ref(app.byId.get(frozen[0]?.id)?.downloadDir ?? ''),
  move = ref(false),
  verify = ref(false),
  deleteData = ref(false),
  deleteSource = ref(app.helperStatus?.delete_source_default ?? true),
  useNativeUnsupported = ref(false),
  labels = ref<string[]>(
    frozen.length === 1 ? [...(app.settings.torrentLabels[frozen[0].hashString] ?? [])] : [],
  ),
  busy = ref(false),
  verificationAttempted = ref(false),
  globalAttempted = ref(false),
  moveAttempted = ref(false),
  moveOutcome = ref<ItemResult[]>([]),
  error = ref('');
const fallbackNative = ref(false),
  fallbackReason = ref(''),
  preflightLoading = ref(false),
  preflightResult = ref<PreflightResult>(),
  pendingRequestId = ref(''),
  helperBatchSubmitted = ref(false),
  helperRetryable = ref(false);
let preflightTimer: ReturnType<typeof setTimeout> | undefined;
let preflightController: AbortController | undefined;
let preflightSeq = 0;

const helperFlowActive = computed(
  () =>
    props.action === 'move' && move.value && app.helperState === 'ready' && !fallbackNative.value,
);
const groupedPreflight = computed(() =>
  preflightResult.value ? groupPreflightItems(preflightResult.value) : null,
);
const movePlanEmpty = computed(() => {
  if (!helperFlowActive.value || !groupedPreflight.value) return false;
  const g = groupedPreflight.value;
  return (
    g.helper.length === 0 &&
    g.nativeSameFs.length === 0 &&
    (!useNativeUnsupported.value || g.unsupported.length === 0)
  );
});
const moveOutcomeGroups = computed(() => {
  const confirmed = moveOutcome.value.filter((x) => x.status === 'success');
  const unknown = moveOutcome.value.filter((x) => x.status === 'unknown');
  const unsent = moveOutcome.value.filter((x) => x.status === 'unsent');
  const other = moveOutcome.value.filter(
    (x) => !['success', 'unknown', 'unsent'].includes(x.status),
  );
  return { confirmed, unknown, unsent, other };
});
function reasonLabel(reason: string): string {
  const key = `helperReason_${reason}`;
  return te(key) ? t(key) : reason;
}
function clearPreflightTimer() {
  if (preflightTimer) clearTimeout(preflightTimer);
  preflightTimer = undefined;
}
function cancelPreflight() {
  clearPreflightTimer();
  preflightSeq++;
  preflightController?.abort();
  preflightController = undefined;
  preflightLoading.value = false;
}
async function runPreflight() {
  clearPreflightTimer();
  const target = directory.value.trim();
  if (!helperFlowActive.value || !target) {
    preflightResult.value = undefined;
    preflightLoading.value = false;
    return;
  }
  const seq = ++preflightSeq;
  preflightController?.abort();
  preflightController = new AbortController();
  preflightLoading.value = true;
  error.value = '';
  try {
    const res = await app.preflightRelocation(
      frozen.map((x) => x.hashString),
      target,
      preflightController.signal,
    );
    if (seq !== preflightSeq) return;
    if (
      res.items.length > 0 &&
      res.items.every((item) => item.route === 'unsupported' && item.reason === 'disabled')
    ) {
      preflightResult.value = undefined;
      fallbackNative.value = true;
      fallbackReason.value = t('helperReason_disabled');
      return;
    }
    preflightResult.value = res;
  } catch (e) {
    if (seq !== preflightSeq) return;
    if (e instanceof HelperError && e.kind === 'cancelled') return;
    preflightResult.value = undefined;
    fallbackNative.value = true;
    fallbackReason.value = errorMessage(e);
  } finally {
    if (seq === preflightSeq) preflightLoading.value = false;
  }
}
function schedulePreflight() {
  cancelPreflight();
  preflightResult.value = undefined;
  pendingRequestId.value = '';
  helperBatchSubmitted.value = false;
  helperRetryable.value = false;
  useNativeUnsupported.value = false;
  if (!helperFlowActive.value || !directory.value.trim()) return;
  preflightLoading.value = true;
  preflightTimer = setTimeout(() => {
    void runPreflight();
  }, 200);
}
if (props.action === 'move') {
  watch(
    [move, directory],
    () => {
      if (move.value && app.helperState === 'ready' && !fallbackNative.value) {
        deleteSource.value = app.helperStatus?.delete_source_default ?? deleteSource.value;
        schedulePreflight();
      } else {
        cancelPreflight();
        preflightResult.value = undefined;
        pendingRequestId.value = '';
        helperBatchSubmitted.value = false;
        helperRetryable.value = false;
      }
    },
    { flush: 'post' },
  );
  watch(
    () => app.helperState,
    (next, prev) => {
      if (move.value && prev === 'ready' && next !== 'ready' && !fallbackNative.value) {
        cancelPreflight();
        preflightResult.value = undefined;
        fallbackNative.value = true;
        fallbackReason.value = t(`helperState_${next}`);
      }
    },
  );
  watch([verify, deleteSource, useNativeUnsupported], () => {
    if (!helperBatchSubmitted.value) {
      pendingRequestId.value = '';
      helperRetryable.value = false;
    }
  });
}

const limits = reactive<LimitIntent>({
  download: { mode: 'keep', value: null },
  upload: { mode: 'keep', value: null },
});
const baselines = ref<LimitBaseline[]>([]),
  loading = ref(false),
  attempted = ref(false);
let loadSequence = 0;
onUnmounted(() => {
  loadSequence++;
  cancelPreflight();
});
watch(
  () => app.generation,
  () => {
    loadSequence++;
    baselines.value = [];
    cancelPreflight();
  },
);
const limitDisabled = computed(
  () =>
    loading.value ||
    attempted.value ||
    baselines.value.length !== frozen.length ||
    (['download', 'upload'] as const).every((d) => limits[d].mode === 'keep') ||
    (['download', 'upload'] as const).some(
      (d) =>
        limits[d].mode === 'limit' &&
        (safeCount(limits[d].value) === undefined ||
          (/^3\.00(?:\D|$)/.test(app.session?.version ?? '') && limits[d].value! > 4294967)),
    ),
);
function currentLimit(direction: 'download' | 'upload') {
  if (!baselines.value.length) return t('unknown');
  const values = baselines.value.map(({ row }) =>
    typeof row[`${direction}Limited`] !== 'boolean' ||
    safeCount(row[`${direction}Limit`]) === undefined
      ? t('unknown')
      : `${row[`${direction}Limited`] ? t('limitTo') : t('disableTaskLimit')}: ${row[`${direction}Limit`]} KB/s`,
  );
  return new Set(values).size === 1 ? values[0] : t('mixedValues');
}
async function loadLimits() {
  const sequence = ++loadSequence;
  loading.value = true;
  baselines.value = [];
  error.value = '';
  try {
    const values: LimitBaseline[] = [];
    for (const target of frozen)
      values.push({ target, row: await app.readTarget(target, LIMIT_FIELDS) });
    if (sequence !== loadSequence) return;
    baselines.value = values;
    attempted.value = false;
    for (const d of ['download', 'upload'] as const) {
      const valuesForDirection = values.map(({ row }) => safeCount(row[`${d}Limit`]));
      if (limits[d].mode === 'keep')
        limits[d].value =
          new Set(valuesForDirection).size === 1 ? (valuesForDirection[0] ?? null) : null;
    }
  } catch (e) {
    if (sequence === loadSequence) error.value = compatibilityMessage(errorMessage(e), t);
  } finally {
    if (sequence === loadSequence) loading.value = false;
  }
}
if (props.action === 'limits') void loadLimits();
const cancelButton = ref<{ $el: HTMLButtonElement } | null>(null);
watch(cancelButton, focusCancel, { flush: 'post' });
function focusCancel() {
  if (['move', 'verify', 'startAll', 'stopAll'].includes(props.action))
    cancelButton.value?.$el.focus();
}
async function submitHelperMove(epoch: number) {
  const target = directory.value.trim();
  if (!target) throw new Error(t('directory'));
  if (app.helperState !== 'ready' || !groupedPreflight.value) {
    preflightResult.value = undefined;
    fallbackNative.value = true;
    fallbackReason.value = t(`helperState_${app.helperState}`);
    return;
  }
  const grouped = groupedPreflight.value;
  const byHash = new Map(frozen.map((item) => [normalizeRelocationHash(item.hashString), item]));
  const helperHashes = grouped.helper.map((item) => item.hash);
  const nativeHashes = [
    ...grouped.nativeSameFs.map((item) => item.hash),
    ...(useNativeUnsupported.value ? grouped.unsupported.map((item) => item.hash) : []),
  ];
  const nativeTargets = nativeHashes
    .map((hash) => byHash.get(normalizeRelocationHash(hash)))
    .filter((item): item is TorrentTarget => Boolean(item));

  if (helperHashes.length > 0 && !helperBatchSubmitted.value) {
    if (!pendingRequestId.value) pendingRequestId.value = uniqueId();
    try {
      await app.submitRelocationBatch({
        hashes: helperHashes,
        target,
        verify: verify.value,
        delete_source: deleteSource.value,
        request_id: pendingRequestId.value,
      });
      if (epoch !== app.generation) return;
      helperBatchSubmitted.value = true;
      helperRetryable.value = false;
    } catch (e) {
      if (epoch !== app.generation) return;
      const retryable =
        e instanceof HelperError &&
        (e.kind === 'network' ||
          e.kind === 'timeout' ||
          e.status === 502 ||
          e.status === 503 ||
          e.status === 504);
      helperRetryable.value = retryable;
      if (!retryable) pendingRequestId.value = '';
      error.value = compatibilityMessage(errorMessage(e), t);
      return;
    }
  }

  if (nativeTargets.length > 0) {
    const result = await app.execute('torrent-set-location', nativeTargets, {
      location: target,
      move: true,
    });
    if (epoch !== app.generation) return;
    if (result.items.some((x) => x.status !== 'success')) {
      moveOutcome.value = result.items;
      moveAttempted.value = true;
      return;
    }
    if (verify.value) {
      const verification = await app.execute('torrent-verify', nativeTargets);
      if (epoch !== app.generation) return;
      if (verification.items.some((x) => x.status !== 'success')) {
        error.value = verification.items
          .map((x) => `${x.name}: ${t(x.status)} ${compatibilityMessage(x.message ?? '', t)}`)
          .join('\n');
        return;
      }
    }
  }

  if (helperBatchSubmitted.value) {
    message.success(t('relocationSubmitted', { count: helperHashes.length }));
    emit('close');
    app.setRelocationPanelOpen(true);
    return;
  }
  emit('close');
}
async function submit() {
  if (busy.value) return;
  const epoch = app.generation;
  busy.value = true;
  error.value = '';
  try {
    if (props.action === 'move' && helperFlowActive.value) {
      await submitHelperMove(epoch);
      return;
    }
    if (props.action === 'limits') {
      if (limitDisabled.value) return;
      attempted.value = true;
      const result = await app.saveLimits(
        baselines.value,
        structuredClone({ download: { ...limits.download }, upload: { ...limits.upload } }),
      );
      if (epoch !== app.generation) return;
      error.value = result.items
        .map((x) => `${x.name}: ${t(x.status)} ${compatibilityMessage(x.message ?? '', t)}`)
        .join('\n');
      return;
    }
    if (props.action === 'labels') {
      app.validateTargets(frozen);
      await app.assignLabels(
        frozen.map((x) => x.hashString),
        labels.value,
      );
    } else {
      let method = '',
        args: Record<string, unknown> = {};
      if (props.action === 'remove') {
        method = 'torrent-remove';
        args = { 'delete-local-data': deleteData.value };
      }
      if (props.action === 'rename') {
        if (!name.value.trim() || /[/\\]/.test(name.value)) throw new Error(t('newName'));
        method = 'torrent-rename-path';
        args = { path: names[0], name: name.value.trim() };
      }
      if (props.action === 'move') {
        if (!directory.value.trim()) throw new Error(t('directory'));
        method = 'torrent-set-location';
        args = { location: directory.value.trim(), move: move.value };
      }
      if (props.action === 'verify') method = 'torrent-verify';
      if (props.action === 'startAll') method = 'torrent-start';
      if (props.action === 'stopAll') method = 'torrent-stop';
      if (props.action === 'verify') verificationAttempted.value = true;
      if (['startAll', 'stopAll'].includes(props.action)) globalAttempted.value = true;
      const result = await app.execute(method, frozen, args);
      if (result.items.some((x) => x.status !== 'success')) {
        if (props.action === 'move') {
          moveOutcome.value = result.items;
          moveAttempted.value = true;
        } else {
          error.value = result.items
            .filter((x) => x.status !== 'success')
            .map((x) => `${x.name}: ${t(x.status)} ${compatibilityMessage(x.message ?? '', t)}`)
            .join('\n');
        }
        return;
      }
      if (props.action === 'move' && verify.value) {
        const verification = await app.execute('torrent-verify', frozen);
        if (verification.items.some((x) => x.status !== 'success')) {
          error.value = verification.items
            .map((x) => `${x.name}: ${t(x.status)} ${compatibilityMessage(x.message ?? '', t)}`)
            .join('\n');
          return;
        }
      }
    }
    if (props.action === 'verify') {
      message.info(t('verifySubmitted'));
    }
    emit('close');
  } catch (e) {
    if (epoch === app.generation) error.value = compatibilityMessage(errorMessage(e), t);
  } finally {
    busy.value = false;
  }
}
</script>
<template>
  <NModal
    :show="true"
    :auto-focus="action !== 'move'"
    @update:show="
      (show) => {
        if (!show && !busy) emit('close');
      }
    "
    preset="card"
    :title="t(action)"
    class="dialog medium-dialog"
    :close-on-esc="!busy"
    :closable="!busy"
    :mask-closable="!busy"
    @close="emit('close')"
    @after-enter="focusCancel"
    ><p>{{ t('targetCount', { count: frozen.length }) }}</p>
    <div class="target-list">
      <div v-for="(item, index) in names" :key="index">{{ item }}</div>
    </div>
    <div class="form-stack">
      <NAlert v-if="action === 'verify'" type="warning" :bordered="false">{{
        t('verifyHint')
      }}</NAlert>
      <NAlert
        v-if="action === 'startAll' || action === 'stopAll'"
        type="warning"
        :bordered="false"
        >{{ t('globalActionHint') }}</NAlert
      >
      <template v-if="action === 'remove'"
        ><p>{{ t('removeHint') }}</p>
        <NCheckbox v-model:checked="deleteData">{{ t('deleteData') }}</NCheckbox></template
      ><label v-if="action === 'rename'">{{ t('newName') }}<NInput v-model:value="name" /></label
      ><template v-if="action === 'move'"
        ><div class="move-directory">
          <label id="move-directory-label">{{ t('directory') }}</label>
          <PathInput
            input-id="move-directory"
            v-model:value="directory"
            :options="app.directoryOptions"
            :disabled="busy || moveAttempted"
            :placeholder="t('directory')"
          />
        </div>
        <NCheckbox v-model:checked="move" :disabled="busy || moveAttempted">{{
          t('moveData')
        }}</NCheckbox><NCheckbox v-model:checked="verify" :disabled="busy || moveAttempted">{{
          helperFlowActive ? t('preflightVerifyAfter') : t('verifyAfter')
        }}</NCheckbox>
        <template v-if="helperFlowActive">
          <div
            v-if="groupedPreflight && groupedPreflight.helper.length > 0"
            class="helper-delete-source"
          >
            <NCheckbox v-model:checked="deleteSource" :disabled="busy || moveAttempted">{{
              t('preflightDeleteSource')
            }}</NCheckbox>
            <small class="muted">{{ t('preflightDeleteSourceHint') }}</small>
          </div>
          <section class="preflight-box" data-testid="move-preflight" role="region">
            <div class="preflight-header">
              <strong>{{ t('preflightHeading') }}</strong>
              <small
                v-if="preflightResult && preflightResult.target_free_bytes !== undefined"
                class="muted"
              >
                {{
                  t('preflightFreeSpace', { size: formatBytes(preflightResult.target_free_bytes) })
                }}
              </small>
            </div>
            <div v-if="preflightLoading" class="preflight-loading" data-testid="preflight-loading">
              <NSpin size="small" /><span>{{ t('preflightLoading') }}</span>
            </div>
            <div v-else-if="groupedPreflight" class="preflight-groups">
              <div
                v-if="groupedPreflight.helper.length > 0"
                class="preflight-row"
                data-testid="preflight-group-helper"
              >
                <div class="preflight-row-main">
                  <strong>{{ t('preflightHelperGroup') }}</strong>
                  <span>{{ t('preflightCount', { count: groupedPreflight.helper.length }) }}</span>
                  <span class="mono">{{ formatBytes(groupedPreflight.helperBytes) }}</span>
                </div>
                <small class="muted">{{ t('preflightHelperNote') }}</small>
              </div>
              <div
                v-if="groupedPreflight.nativeSameFs.length > 0"
                class="preflight-row"
                data-testid="preflight-group-same-fs"
              >
                <div class="preflight-row-main">
                  <strong>{{ t('preflightSameFsGroup') }}</strong>
                  <span>{{
                    t('preflightCount', { count: groupedPreflight.nativeSameFs.length })
                  }}</span>
                </div>
                <small class="muted">{{ t('preflightSameFsNote') }}</small>
              </div>
              <div
                v-if="groupedPreflight.unsupported.length > 0"
                class="preflight-row preflight-row--unsupported"
                data-testid="preflight-group-unsupported"
              >
                <div class="preflight-row-main">
                  <strong>{{ t('preflightUnsupportedGroup') }}</strong>
                  <span>{{
                    t('preflightCount', { count: groupedPreflight.unsupported.length })
                  }}</span>
                </div>
                <ul class="preflight-reasons">
                  <li v-for="group in groupedPreflight.unsupportedByReason" :key="group.reason">
                    {{ reasonLabel(group.reason) }} ({{ group.reason }}) × {{ group.count }}
                  </li>
                </ul>
                <NCheckbox
                  v-model:checked="useNativeUnsupported"
                  :disabled="busy || moveAttempted"
                  data-testid="preflight-native-unsupported"
                  >{{ t('preflightUseNativeUnsupported') }}</NCheckbox
                >
                <NAlert
                  v-if="useNativeUnsupported"
                  type="warning"
                  :bordered="false"
                  data-testid="preflight-native-warning"
                  >{{ t('preflightNativeWarning') }}</NAlert
                >
              </div>
              <NAlert
                v-if="movePlanEmpty"
                type="info"
                :bordered="false"
                data-testid="preflight-nothing"
                >{{ t('preflightNothingToSubmit') }}</NAlert
              >
            </div>
          </section>
        </template>
        <NAlert
          v-if="fallbackNative && move"
          type="warning"
          :bordered="false"
          data-testid="preflight-fallback"
          >{{ t('preflightFallbackNative', { reason: fallbackReason }) }}</NAlert
        >
        <small v-if="verify && !helperFlowActive">{{ t('verifyHint') }}</small><small>{{
          t('locateHint')
        }}</small></template
      ><template v-if="action === 'limits'">
        <div v-for="direction in ['download', 'upload'] as const" :key="direction">
          <label
            >{{ t(direction === 'download' ? 'downloadLimit' : 'uploadLimit') }}
            <small>{{ currentLimit(direction) }}</small>
            <NSelect
              v-model:value="limits[direction].mode"
              :disabled="loading || busy || attempted"
              :aria-label="t(direction === 'download' ? 'downloadLimited' : 'uploadLimited')"
              :options="[
                { label: t('keepUnchanged'), value: 'keep' },
                { label: t('disableTaskLimit'), value: 'disable' },
                { label: t('limitTo'), value: 'limit' },
              ]"
            />
          </label>
          <NInputNumber
            v-if="limits[direction].mode === 'limit'"
            v-model:value="limits[direction].value"
            :disabled="busy || attempted"
            :aria-label="t(direction === 'download' ? 'downloadLimit' : 'uploadLimit')"
          />
        </div>
        <small>{{ t('limitZeroHint') }}</small><small
          v-if="/^3\.00(?:\D|$)/.test(app.session?.version ?? '')"
          >{{ t('limit3Boundary') }}</small
        >
        <NButton :loading="loading" :disabled="busy" @click="loadLimits">{{
          t('reloadBaseline')
        }}</NButton> </template
      ><NSelect
        v-if="action === 'labels'"
        v-model:value="labels"
        multiple
        :options="app.settings.labels.map((x) => ({ label: x.name, value: x.id }))"
        :placeholder="t('labels')"
      /><NAlert v-if="moveOutcome.length" type="error" data-testid="move-outcome">
        <div v-if="moveOutcomeGroups.confirmed.length" class="move-outcome-group">
          <strong>{{ t('moveConfirmed') }} ({{ moveOutcomeGroups.confirmed.length }})</strong>
          <div v-for="item in moveOutcomeGroups.confirmed" :key="`c-${item.id}`">
            {{ item.name }}: {{ t('moveConfirmed') }}
          </div>
        </div>
        <div v-if="moveOutcomeGroups.unknown.length" class="move-outcome-group">
          <strong>{{ t('unknown') }} ({{ moveOutcomeGroups.unknown.length }})</strong>
          <div v-for="item in moveOutcomeGroups.unknown" :key="`u-${item.id}`">
            {{ item.name }}: {{ t('moveUnknownHint') }}
          </div>
        </div>
        <div v-if="moveOutcomeGroups.unsent.length" class="move-outcome-group">
          <strong>{{ t('unsent') }} ({{ moveOutcomeGroups.unsent.length }})</strong>
          <div v-for="item in moveOutcomeGroups.unsent" :key="`n-${item.id}`">
            {{ item.name }}: {{ t('moveUnsentHint') }}
          </div>
        </div>
        <div v-if="moveOutcomeGroups.other.length" class="move-outcome-group">
          <div v-for="item in moveOutcomeGroups.other" :key="`o-${item.id}`">
            {{ item.name }}: {{ t(item.status) }} {{ compatibilityMessage(item.message ?? '', t) }}
          </div>
        </div>
        <p>{{ t('moveReconcile') }}</p> </NAlert
      ><NAlert v-if="error" type="error"
        >{{ error }}
        <p v-if="action === 'verify' && verificationAttempted">
          {{ t('verifyReconcile') }}
        </p>
        <p v-if="globalAttempted">{{ t('globalReconcile') }}</p></NAlert
      >
    </div>
    <template #footer
      ><div class="dialog-actions">
        <NButton
          v-if="['verify', 'startAll', 'stopAll', 'limits'].includes(action) && busy"
          @click="app.cancelOperations"
          >{{ t('cancelPending') }}</NButton
        >
        <NButton ref="cancelButton" :disabled="busy" @click="emit('close')">{{
          t('cancel')
        }}</NButton><NButton
          :type="action === 'remove' ? 'error' : 'primary'"
          :loading="busy"
          :disabled="
            (action === 'move' &&
              (!directory.trim() ||
                moveAttempted ||
                (helperFlowActive && (preflightLoading || !groupedPreflight || movePlanEmpty)))) ||
            (action === 'verify' && verificationAttempted) ||
            globalAttempted ||
            (action === 'limits' && limitDisabled)
          "
          @click="submit"
          >{{
            action === 'verify'
              ? t('confirmVerify')
              : helperRetryable
                ? t('preflightRetrySubmit')
                : t('confirm')
          }}</NButton
        >
      </div></template
    ></NModal
  >
</template>
<style scoped>
.move-directory {
  display: flex;
  flex-direction: column;
  gap: 6px;
  margin-top: 14px;
}
.helper-delete-source {
  display: flex;
  flex-direction: column;
  gap: 2px;
}
.preflight-box {
  border: 1px solid var(--border);
  border-radius: 6px;
  padding: 10px 12px;
  background: var(--subtle);
  display: flex;
  flex-direction: column;
  gap: 8px;
}
.preflight-header {
  display: flex;
  justify-content: space-between;
  align-items: baseline;
  gap: 8px;
  flex-wrap: wrap;
}
.preflight-loading {
  display: flex;
  align-items: center;
  gap: 8px;
  font-size: 12px;
}
.preflight-groups {
  display: flex;
  flex-direction: column;
  gap: 8px;
}
.preflight-row {
  display: flex;
  flex-direction: column;
  gap: 4px;
  padding-top: 6px;
  border-top: 1px solid var(--border);
}
.preflight-row:first-child {
  padding-top: 0;
  border-top: 0;
}
.preflight-row-main {
  display: flex;
  align-items: baseline;
  gap: 10px;
  flex-wrap: wrap;
}
.preflight-reasons {
  margin: 0;
  padding-left: 18px;
  font-size: 12px;
}
.move-outcome-group {
  margin-bottom: 6px;
}
</style>
