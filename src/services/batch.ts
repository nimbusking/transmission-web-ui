import type { BatchResult, ItemResult } from '../domain/types';
import { errorMessage } from '../domain/torrents';
import { isUnknownOutcome } from './rpc';
export async function runBatch<T>(
  items: readonly T[],
  execute: (
    item: T,
    index: number,
  ) => Promise<void | { status: 'success' | 'duplicate' | 'skipped'; message?: string }>,
  identify: (item: T) => { id: number | string; name: string },
  options: {
    concurrency?: number;
    signal?: AbortSignal;
    stopOnUnknown?: boolean;
    onProgress?: (results: ItemResult[]) => void;
  } = {},
): Promise<BatchResult> {
  const plan = [...items],
    results: ItemResult[] = new Array(plan.length);
  let cursor = 0;
  let stoppedOnUnknown = false;
  const worker = async () => {
    while (cursor < plan.length) {
      const index = cursor++,
        item = plan[index],
        identity = identify(item);
      if (stoppedOnUnknown) {
        results[index] = { ...identity, status: 'unsent' };
      } else if (options.signal?.aborted) {
        results[index] = { ...identity, status: 'cancelled' };
      } else {
        try {
          const outcome = await execute(item, index);
          results[index] = { ...identity, status: 'success', ...outcome };
        } catch (error) {
          const unknown = isUnknownOutcome(error);
          results[index] = {
            ...identity,
            status: unknown ? 'unknown' : 'failed',
            message: errorMessage(error),
          };
          if (unknown && options.stopOnUnknown) stoppedOnUnknown = true;
        }
      }
      options.onProgress?.(results.filter(Boolean));
    }
  };
  const concurrency = options.stopOnUnknown ? 1 : (options.concurrency ?? 3);
  await Promise.all(Array.from({ length: Math.min(plan.length, concurrency) }, worker));
  return { items: results, completedAt: Date.now() };
}
