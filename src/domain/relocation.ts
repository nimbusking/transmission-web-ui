import type {
  PreflightItem,
  PreflightResult,
  RelocationJobSummary,
  RelocationPhase,
} from '../services/helper';

export const TERMINAL_RELOCATION_PHASES = new Set<RelocationPhase>([
  'done',
  'done_with_warnings',
  'failed',
  'cancelled',
  'needs_review',
]);

export const CANCELLABLE_RELOCATION_PHASES = new Set<RelocationPhase>([
  'queued',
  'preflight',
  'copying',
]);

export const RELOCATION_LOCKED_ACTIONS = new Set([
  'remove',
  'move',
  'rename',
  'verify',
  'matchFolders',
]);

export const RELOCATION_LOCKED_METHODS = new Set([
  'torrent-remove',
  'torrent-set-location',
  'torrent-rename-path',
  'torrent-verify',
]);

export function normalizeRelocationHash(hash?: string): string {
  return (hash ?? '').trim().toLowerCase();
}

export function isTerminalPhase(phase: RelocationPhase): boolean {
  return TERMINAL_RELOCATION_PHASES.has(phase);
}

export function isActivePhase(phase: RelocationPhase): boolean {
  return !TERMINAL_RELOCATION_PHASES.has(phase);
}

export function isCancellablePhase(phase: RelocationPhase): boolean {
  return CANCELLABLE_RELOCATION_PHASES.has(phase);
}

export function isPostCopyPhase(phase: RelocationPhase): boolean {
  return (
    phase === 'publishing' ||
    phase === 'switching' ||
    phase === 'verifying' ||
    phase === 'starting' ||
    phase === 'cleaning' ||
    phase === 'done' ||
    phase === 'done_with_warnings'
  );
}

export interface UnsupportedReasonGroup {
  reason: string;
  count: number;
  bytes: number;
  items: PreflightItem[];
}

export interface GroupedPreflight {
  helper: PreflightItem[];
  nativeSameFs: PreflightItem[];
  unsupported: PreflightItem[];
  helperBytes: number;
  nativeSameFsBytes: number;
  unsupportedBytes: number;
  unsupportedByReason: UnsupportedReasonGroup[];
}

export function groupPreflightItems(result: PreflightResult): GroupedPreflight {
  const helper: PreflightItem[] = [];
  const nativeSameFs: PreflightItem[] = [];
  const unsupported: PreflightItem[] = [];
  let helperBytes = 0;
  let nativeSameFsBytes = 0;
  let unsupportedBytes = 0;
  const reasonMap = new Map<string, UnsupportedReasonGroup>();

  for (const item of result.items) {
    const bytes = Number.isFinite(item.bytes) && item.bytes > 0 ? item.bytes : 0;
    if (item.route === 'helper') {
      helper.push(item);
      helperBytes += bytes;
    } else if (item.route === 'native_same_fs') {
      nativeSameFs.push(item);
      nativeSameFsBytes += bytes;
    } else {
      unsupported.push(item);
      unsupportedBytes += bytes;
      const reason = item.reason || 'error';
      let bucket = reasonMap.get(reason);
      if (!bucket) {
        bucket = { reason, count: 0, bytes: 0, items: [] };
        reasonMap.set(reason, bucket);
      }
      bucket.count++;
      bucket.bytes += bytes;
      bucket.items.push(item);
    }
  }

  return {
    helper,
    nativeSameFs,
    unsupported,
    helperBytes,
    nativeSameFsBytes,
    unsupportedBytes,
    unsupportedByReason: Array.from(reasonMap.values()),
  };
}

export interface RelocationBatchGroup {
  key: string;
  batchId?: string;
  jobs: RelocationJobSummary[];
  totalCount: number;
  activeCount: number;
  doneCount: number;
  totalBytes: number;
  copiedBytes: number;
  percent: number;
}

const RELOCATION_WARNING_MTIME_PREFIX = 'warning: cannot preserve mtime on target (';

export type RelocationWarningKey = 'relocationWarningMtimeNotPreserved';

export interface FormattedRelocationWarning {
  text: string;
  title?: string;
}

export function formatRelocationWarning(
  message: string,
  translate: (key: RelocationWarningKey) => string,
): FormattedRelocationWarning {
  if (message.startsWith(RELOCATION_WARNING_MTIME_PREFIX)) {
    return { text: translate('relocationWarningMtimeNotPreserved'), title: message };
  }
  return { text: message };
}

export function effectiveCopiedBytes(job: RelocationJobSummary): number {
  const total = Math.max(0, job.total_bytes || 0);
  if (isPostCopyPhase(job.phase)) return total;
  return Math.max(0, Math.min(total || job.copied_bytes || 0, job.copied_bytes || 0));
}

export function summarizeRelocationBatches(jobs: RelocationJobSummary[]): RelocationBatchGroup[] {
  const groups = new Map<string, RelocationJobSummary[]>();
  for (const job of jobs) {
    const key = job.batch_id || `single:${job.id}`;
    let list = groups.get(key);
    if (!list) {
      list = [];
      groups.set(key, list);
    }
    list.push(job);
  }
  const result: RelocationBatchGroup[] = [];
  for (const [key, list] of groups) {
    let activeCount = 0;
    let doneCount = 0;
    let totalBytes = 0;
    let copiedBytes = 0;
    for (const job of list) {
      if (isActivePhase(job.phase)) activeCount++;
      if (job.phase === 'done' || job.phase === 'done_with_warnings') doneCount++;
      const total = Math.max(0, job.total_bytes || 0);
      totalBytes += total;
      copiedBytes += effectiveCopiedBytes(job);
    }
    const percent =
      totalBytes > 0
        ? Math.min(100, (copiedBytes / totalBytes) * 100)
        : list.length > 0 && activeCount === 0
          ? 100
          : 0;
    result.push({
      key,
      batchId: list[0]?.batch_id,
      jobs: list,
      totalCount: list.length,
      activeCount,
      doneCount,
      totalBytes,
      copiedBytes,
      percent,
    });
  }
  return result;
}
