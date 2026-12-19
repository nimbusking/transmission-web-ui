import type {
  AuditReport,
  UploadPolicyHistoryResponse,
  UploadPolicyPatchRequest,
  UploadPolicyResponse,
} from '../domain/upload-policy';

export type HelperState =
  'absent' | 'offline' | 'unauthorized' | 'incompatible' | 'disabled' | 'ready';

export interface HelperHealth {
  service: string;
  version: string;
  api: number;
}

export type HelperRootAvailability = 'ok' | 'missing' | 'denied';

export interface HelperRootStatus {
  path: string;
  status: HelperRootAvailability;
  error?: string;
}

export interface HelperSettings {
  enabled: boolean;
  limit_mbps: number;
  delete_source_default: boolean;
}

export type HelperSettingsPatch = Partial<HelperSettings>;

export interface HelperStatus extends HelperHealth, HelperSettings {
  capabilities?: string[];
  roots: HelperRootStatus[];
  active_jobs: number;
  attention_jobs: number;
}

export function hasHelperCapability(status: HelperStatus | undefined, capability: string): boolean {
  return Array.isArray(status?.capabilities) && status.capabilities.includes(capability);
}

export type PreflightRoute = 'helper' | 'native_same_fs' | 'unsupported';

export type PreflightReason =
  | 'disabled'
  | 'incomplete'
  | 'partial_selection'
  | 'error'
  | 'checking'
  | 'source_outside_roots'
  | 'target_outside_roots'
  | 'root_unavailable'
  | 'target_exists'
  | 'no_space'
  | 'missing_files'
  | 'already_there'
  | 'busy'
  | (string & {});

export interface PreflightItem {
  hash: string;
  name: string;
  route: PreflightRoute;
  reason?: PreflightReason;
  bytes: number;
}

export interface PreflightSummary {
  total: number;
  helper: number;
  native_same_fs: number;
  unsupported: number;
  helper_bytes: number;
}

export interface PreflightResult {
  target: string;
  target_free_bytes?: number;
  total_bytes: number;
  helper_bytes: number;
  summary: PreflightSummary;
  items: PreflightItem[];
}

export type RelocationPhase =
  | 'queued'
  | 'preflight'
  | 'copying'
  | 'publishing'
  | 'switching'
  | 'verifying'
  | 'starting'
  | 'cleaning'
  | 'done'
  | 'done_with_warnings'
  | 'failed'
  | 'cancelled'
  | 'needs_review';

export interface RelocationEvent {
  at: string;
  msg: string;
}

export interface RelocationJobSummary {
  id: string;
  batch_id?: string;
  hash: string;
  name: string;
  source_dir: string;
  target_dir: string;
  verify: boolean;
  delete_source: boolean;
  phase: RelocationPhase;
  error?: string;
  warnings?: string[];
  residual_files?: string[];
  readback?: string;
  total_bytes: number;
  copied_bytes: number;
  speed_bps?: number;
  eta_seconds?: number;
  mtime_not_kept?: number;
  copy_started?: string;
  copy_finished?: string;
  created_at: string;
  updated_at: string;
  acknowledged_at?: string;
}

export interface RelocationBatchCounts {
  done: number;
  done_with_warnings: number;
  failed: number;
  cancelled: number;
  needs_review: number;
}

export interface RelocationBatchSummary {
  batch_id: string;
  target_dir: string;
  created_at: string;
  finished_at: string;
  total_bytes: number;
  counts: RelocationBatchCounts;
  jobs: RelocationJobSummary[];
}

export interface RelocationBatchListResponse {
  batches: RelocationBatchSummary[];
  next_before: string;
}

export interface ClearFinishedResponse {
  removed: number;
}

export interface RelocationJobDetail extends RelocationJobSummary {
  request_id?: string;
  tops?: string[];
  switch_seen?: boolean;
  was_running?: boolean;
  stopped_at?: string;
  downtime_ms?: number;
  events: RelocationEvent[];
}

export interface BatchSubmitRequest {
  hashes: string[];
  target: string;
  verify: boolean;
  delete_source?: boolean;
  request_id?: string;
}

export interface BatchRejected {
  hash: string;
  route: string;
  reason?: string;
}

export interface BatchSubmitResponse {
  batch_id: string;
  request_id?: string;
  jobs: RelocationJobSummary[];
  rejected?: BatchRejected[];
}

export interface HelperProbeResult {
  state: HelperState;
  health?: HelperHealth;
  status?: HelperStatus;
  error?: string;
  errorCode?: string;
}

export type HelperErrorKind =
  'network' | 'timeout' | 'cancelled' | 'auth' | 'http' | 'protocol' | 'api';

export class HelperError extends Error {
  constructor(
    public kind: HelperErrorKind,
    message: string,
    public status?: number,
    public code?: string,
  ) {
    super(message);
    this.name = 'HelperError';
  }
}

export interface HelperRequestOptions {
  signal?: AbortSignal;
  timeoutMs?: number;
}

export const HELPER_SERVICE_NAME = 'twui-helper';
export const HELPER_API_VERSION = 1;
export const HELPER_DEFAULT_TIMEOUT_MS = 5000;
// Preflight and submit read every torrent's file list and stat each file (slow on USB/NTFS);
// they share nginx's 30 s proxy_read_timeout instead of the 5 s status-read timeout.
export const HELPER_HEAVY_TIMEOUT_MS = 30000;

export function parseHelperApiError(raw: string): { code: string; message: string } | null {
  if (!raw) return null;
  try {
    const parsed = JSON.parse(raw) as unknown;
    if (
      parsed &&
      typeof parsed === 'object' &&
      'error' in parsed &&
      parsed.error &&
      typeof parsed.error === 'object'
    ) {
      const err = parsed.error as Record<string, unknown>;
      if (typeof err.code === 'string' && typeof err.message === 'string') {
        return { code: err.code, message: err.message };
      }
    }
  } catch {
    // Not a structured helper JSON error.
  }
  return null;
}

function isHealthObject(value: unknown): value is Record<string, unknown> {
  return !!value && typeof value === 'object' && !Array.isArray(value);
}

export class HelperClient {
  private readonly baseUrl: string;
  constructor(
    baseUrl: string,
    private readonly getAuthorization: () => string = () => '',
    private readonly transport: typeof fetch = (...args) => fetch(...args),
    private readonly defaultTimeoutMs = HELPER_DEFAULT_TIMEOUT_MS,
  ) {
    this.baseUrl = baseUrl.replace(/\/+$/, '');
  }

  private async requestRaw(
    method: 'GET' | 'POST' | 'PUT',
    path: string,
    options: HelperRequestOptions & { body?: unknown; auth?: boolean } = {},
  ): Promise<{ raw: string; status: number }> {
    const controller = new AbortController();
    let timedOut = false;
    const abort = () => controller.abort(options.signal?.reason);
    if (options.signal?.aborted) abort();
    options.signal?.addEventListener('abort', abort, { once: true });
    const timeout = setTimeout(() => {
      timedOut = true;
      controller.abort();
    }, options.timeoutMs ?? this.defaultTimeoutMs);

    const headers: Record<string, string> = {};
    if (options.auth !== false) {
      const auth = this.getAuthorization();
      if (auth) headers.Authorization = auth;
    }
    let payload: string | undefined;
    if (method === 'POST' || method === 'PUT') {
      headers['Content-Type'] = 'application/json';
      payload = JSON.stringify(options.body ?? {});
    }

    try {
      const response = await this.transport(`${this.baseUrl}${path}`, {
        method,
        credentials: 'omit',
        cache: 'no-store',
        headers,
        body: payload,
        signal: controller.signal,
      });
      const raw = await response.text();
      if (!response.ok) {
        const apiErr = parseHelperApiError(raw);
        if (response.status === 401 || response.status === 403) {
          throw new HelperError(
            'auth',
            apiErr?.message || `Authentication required (${response.status})`,
            response.status,
            apiErr?.code || 'unauthorized',
          );
        }
        if (apiErr) {
          throw new HelperError('api', apiErr.message, response.status, apiErr.code);
        }
        throw new HelperError(
          'http',
          `HTTP ${response.status}${response.statusText ? `: ${response.statusText}` : ''}`,
          response.status,
        );
      }
      return { raw, status: response.status };
    } catch (error) {
      if (error instanceof HelperError) throw error;
      if (controller.signal.aborted) {
        throw new HelperError(
          timedOut ? 'timeout' : 'cancelled',
          timedOut ? 'Helper request timed out' : 'Helper request cancelled',
        );
      }
      throw new HelperError('network', error instanceof Error ? error.message : String(error));
    } finally {
      clearTimeout(timeout);
      options.signal?.removeEventListener('abort', abort);
    }
  }

  private async request<T>(
    method: 'GET' | 'POST' | 'PUT',
    path: string,
    options: HelperRequestOptions & { body?: unknown; auth?: boolean } = {},
  ): Promise<T> {
    const { raw, status } = await this.requestRaw(method, path, options);
    try {
      return JSON.parse(raw) as T;
    } catch {
      throw new HelperError('protocol', 'Invalid JSON response from helper', status);
    }
  }

  health(options?: HelperRequestOptions): Promise<HelperHealth> {
    return this.request<HelperHealth>('GET', '/health', { ...options, auth: false });
  }

  status(options?: HelperRequestOptions): Promise<HelperStatus> {
    return this.request<HelperStatus>('GET', '/status', options);
  }

  updateSettings(
    patch: HelperSettingsPatch,
    options?: HelperRequestOptions,
  ): Promise<HelperSettings> {
    return this.request<HelperSettings>('PUT', '/settings', { ...options, body: patch });
  }

  preflight(
    hashes: string[],
    target: string,
    options?: HelperRequestOptions,
  ): Promise<PreflightResult> {
    return this.request<PreflightResult>('POST', '/relocations/preflight', {
      timeoutMs: HELPER_HEAVY_TIMEOUT_MS,
      ...options,
      body: { hashes, target },
    });
  }

  submit(req: BatchSubmitRequest, options?: HelperRequestOptions): Promise<BatchSubmitResponse> {
    return this.request<BatchSubmitResponse>('POST', '/relocations', {
      timeoutMs: HELPER_HEAVY_TIMEOUT_MS,
      ...options,
      body: req,
    });
  }

  async list(
    state: 'active' | 'attention',
    options?: HelperRequestOptions,
  ): Promise<RelocationJobSummary[]> {
    const res = await this.request<{ jobs?: RelocationJobSummary[] }>(
      'GET',
      `/relocations?state=${encodeURIComponent(state)}`,
      options,
    );
    return Array.isArray(res.jobs) ? res.jobs : [];
  }

  listActive(options?: HelperRequestOptions): Promise<RelocationJobSummary[]> {
    return this.list('active', options);
  }

  listAttention(options?: HelperRequestOptions): Promise<RelocationJobSummary[]> {
    return this.list('attention', options);
  }

  async listBatches(
    limit = 20,
    before?: string,
    options?: HelperRequestOptions,
  ): Promise<RelocationBatchListResponse> {
    const params = new URLSearchParams();
    params.set('limit', String(limit));
    if (before) params.set('before', before);
    const res = await this.request<{
      batches?: RelocationBatchSummary[];
      next_before?: string;
    }>('GET', `/relocations/batches?${params.toString()}`, options);
    return {
      batches: Array.isArray(res.batches) ? res.batches : [],
      next_before: typeof res.next_before === 'string' ? res.next_before : '',
    };
  }

  ackJob(id: string, options?: HelperRequestOptions): Promise<RelocationJobSummary> {
    return this.request<RelocationJobSummary>(
      'POST',
      `/relocations/${encodeURIComponent(id)}/ack`,
      { ...options, body: {} },
    );
  }

  clearFinished(options?: HelperRequestOptions): Promise<ClearFinishedResponse> {
    return this.request<ClearFinishedResponse>('POST', '/relocations/clear', {
      ...options,
      body: {},
    });
  }

  get(id: string, options?: HelperRequestOptions): Promise<RelocationJobDetail> {
    return this.request<RelocationJobDetail>(
      'GET',
      `/relocations/${encodeURIComponent(id)}`,
      options,
    );
  }

  cancel(id: string, options?: HelperRequestOptions): Promise<RelocationJobDetail> {
    return this.request<RelocationJobDetail>(
      'POST',
      `/relocations/${encodeURIComponent(id)}/cancel`,
      { ...options, body: {} },
    );
  }

  getUploadPolicy(options?: HelperRequestOptions): Promise<UploadPolicyResponse> {
    return this.request<UploadPolicyResponse>('GET', '/upload-policy', options);
  }

  updateUploadPolicy(
    patch: UploadPolicyPatchRequest,
    options?: HelperRequestOptions,
  ): Promise<UploadPolicyResponse> {
    return this.request<UploadPolicyResponse>('PUT', '/upload-policy', {
      timeoutMs: HELPER_HEAVY_TIMEOUT_MS,
      ...options,
      body: patch,
    });
  }

  getUploadPolicyHistory(
    days = 90,
    options?: HelperRequestOptions,
  ): Promise<UploadPolicyHistoryResponse> {
    const params = new URLSearchParams({ days: String(days) });
    return this.request<UploadPolicyHistoryResponse>(
      'GET',
      `/upload-policy/history?${params.toString()}`,
      options,
    );
  }

  getUploadPolicyAuditReport(hours = 48, options?: HelperRequestOptions): Promise<AuditReport> {
    const params = new URLSearchParams({ hours: String(hours) });
    return this.request<AuditReport>('GET', `/upload-policy/audit/report?${params.toString()}`, {
      timeoutMs: HELPER_HEAVY_TIMEOUT_MS,
      ...options,
    });
  }

  async downloadUploadPolicyAudit(hours = 48, options?: HelperRequestOptions): Promise<string> {
    const params = new URLSearchParams({ hours: String(hours) });
    const { raw } = await this.requestRaw('GET', `/upload-policy/audit?${params.toString()}`, {
      timeoutMs: HELPER_HEAVY_TIMEOUT_MS,
      ...options,
    });
    return raw;
  }

  async probe(options?: HelperRequestOptions): Promise<HelperProbeResult> {
    let rawHealth: unknown;
    try {
      rawHealth = await this.health(options);
    } catch (error) {
      if (error instanceof HelperError) {
        if (error.kind === 'cancelled') throw error;
        if (error.status === 404 || error.status === 502 || error.kind === 'protocol') {
          return { state: 'absent', error: error.message };
        }
        if (error.status === 401 || error.status === 403 || error.kind === 'auth') {
          return { state: 'unauthorized', error: error.message };
        }
        return { state: 'offline', error: error.message };
      }
      return { state: 'offline', error: error instanceof Error ? error.message : String(error) };
    }

    if (!isHealthObject(rawHealth)) {
      return { state: 'incompatible', error: 'Unexpected health payload' };
    }
    const health: HelperHealth = {
      service: typeof rawHealth.service === 'string' ? rawHealth.service : '',
      version: typeof rawHealth.version === 'string' ? rawHealth.version : '',
      api: typeof rawHealth.api === 'number' ? rawHealth.api : Number.NaN,
    };
    if (health.service !== HELPER_SERVICE_NAME || health.api !== HELPER_API_VERSION) {
      return { state: 'incompatible', health };
    }

    try {
      const status = await this.status(options);
      if (status.api !== HELPER_API_VERSION || status.service !== HELPER_SERVICE_NAME) {
        return { state: 'incompatible', health };
      }
      if (!status.enabled) {
        return { state: 'disabled', health, status };
      }
      return { state: 'ready', health, status };
    } catch (error) {
      if (error instanceof HelperError) {
        if (error.kind === 'cancelled') throw error;
        if (error.status === 401 || error.status === 403 || error.kind === 'auth') {
          return { state: 'unauthorized', health, error: error.message, errorCode: error.code };
        }
        if (
          (error.status === 404 || error.status === 502) &&
          error.code !== 'upstream_unavailable'
        ) {
          return { state: 'absent', health, error: error.message, errorCode: error.code };
        }
        return { state: 'offline', health, error: error.message, errorCode: error.code };
      }
      return {
        state: 'offline',
        health,
        error: error instanceof Error ? error.message : String(error),
      };
    }
  }
}
