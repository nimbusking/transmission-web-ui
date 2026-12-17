// @vitest-environment jsdom
import { mount } from '@vue/test-utils';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { defineComponent, h, nextTick, reactive } from 'vue';
import { createI18n } from 'vue-i18n';
import RelocationPanel from '../../src/components/RelocationPanel.vue';
import { en, zh } from '../../src/i18n/messages';
import type {
  RelocationBatchSummary,
  RelocationJobDetail,
  RelocationJobSummary,
} from '../../src/services/helper';

const mtimeRawWarning =
  'warning: cannot preserve mtime on target (chtimes /volumeUSB1/usbshare1-2/movie.mkv: operation not permitted); continuing';
const unknownWarning =
  'warning: failed to remove source file /volume1/movie.mkv: permission denied';

const toastMock = {
  info: vi.fn(),
  success: vi.fn(),
  error: vi.fn(),
};

const mockApp = reactive({
  relocationPanelOpen: true,
  helperState: 'ready' as 'ready' | 'offline' | 'disabled' | 'absent',
  helperLoading: false,
  torrents: [] as { hashString: string; downloadDir: string }[],
  activeRelocationJobs: [] as RelocationJobSummary[],
  attentionRelocationJobs: [] as RelocationJobSummary[],
  recentRelocationBatches: [] as RelocationBatchSummary[],
  historyRelocationBatches: [] as RelocationBatchSummary[],
  historyRelocationNextBefore: '',
  historyRelocationLoading: false,
  historyRelocationLoaded: false,
  relocationJobDetails: new Map<string, RelocationJobDetail>(),
  setRelocationPanelOpen: vi.fn(),
  refreshRelocationJobs: vi.fn(async () => {}),
  loadRelocationJobDetail: vi.fn(async () => {}),
  cancelRelocationJob: vi.fn(async () => {}),
  ackRelocationJob: vi.fn(async () => {}),
  clearFinishedRelocations: vi.fn(async () => ({ removed: 2 })),
  loadRelocationHistory: vi.fn(async () => {}),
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
  const StubButton = defineComponent({
    inheritAttrs: false,
    emits: ['click'],
    setup(_, { attrs, slots, emit }) {
      return () =>
        h(
          'button',
          { ...attrs, type: 'button', onClick: (e: MouseEvent) => emit('click', e) },
          slots.default?.(),
        );
    },
  });
  return {
    NAlert: PassThrough,
    NButton: StubButton,
    NModal: PassThrough,
    NProgress: PassThrough,
    NTag: PassThrough,
    useMessage: () => toastMock,
  };
});

function makeJob(overrides: Partial<RelocationJobSummary>): RelocationJobSummary {
  return {
    id: 'job-1',
    batch_id: 'batch-1',
    hash: 'a'.repeat(40),
    name: 'Movie.mkv',
    source_dir: '/volume1/video',
    target_dir: '/volumeUSB1/usbshare1-2',
    verify: false,
    delete_source: true,
    phase: 'done',
    total_bytes: 1024,
    copied_bytes: 1024,
    created_at: '2026-12-16T00:00:00Z',
    updated_at: '2026-12-16T00:01:00Z',
    ...overrides,
  };
}

function makeBatch(overrides: Partial<RelocationBatchSummary> = {}): RelocationBatchSummary {
  const jobs = overrides.jobs ?? [makeJob({ id: 'job-done', phase: 'done' })];
  return {
    batch_id: 'batch-done',
    target_dir: '/volumeUSB1/usbshare1-2',
    created_at: '2026-12-16T00:00:00Z',
    finished_at: '2026-12-16T00:05:00Z',
    total_bytes: 1024,
    counts: {
      done: 1,
      done_with_warnings: 0,
      failed: 0,
      cancelled: 0,
      needs_review: 0,
    },
    jobs,
    ...overrides,
  };
}

beforeEach(() => {
  vi.clearAllMocks();
  mockApp.relocationPanelOpen = true;
  mockApp.helperState = 'ready';
  mockApp.helperLoading = false;
  mockApp.torrents = [];
  mockApp.activeRelocationJobs = [];
  mockApp.attentionRelocationJobs = [];
  mockApp.recentRelocationBatches = [];
  mockApp.historyRelocationBatches = [];
  mockApp.historyRelocationNextBefore = '';
  mockApp.historyRelocationLoading = false;
  mockApp.historyRelocationLoaded = false;
  mockApp.relocationJobDetails = new Map();
});

describe('RelocationPanel warning localization', () => {
  it.each([
    {
      locale: 'zh-CN',
      expectedMtime: '目标盘不支持保留文件修改时间（常见于 NTFS/USB），不影响数据完整性',
    },
    {
      locale: 'en',
      expectedMtime: en.relocationWarningMtimeNotPreserved,
    },
  ])(
    'maps mtime warning in warnings and Details & events ($locale) while leaving other warnings unchanged',
    async ({ locale, expectedMtime }) => {
      const job = makeJob({
        id: 'job-mtime',
        phase: 'done_with_warnings',
        warnings: [mtimeRawWarning, unknownWarning],
      });
      const detail: RelocationJobDetail = {
        ...job,
        events: [
          { at: '2026-01-01T00:00:10Z', msg: mtimeRawWarning },
          { at: '2026-01-01T00:00:20Z', msg: unknownWarning },
          { at: '2026-01-01T00:00:30Z', msg: 'copying -> publishing' },
        ],
      };
      mockApp.attentionRelocationJobs = [job];
      mockApp.relocationJobDetails = new Map([[job.id, detail]]);

      const i18n = createI18n({ legacy: false, locale, messages: { 'zh-CN': zh, en } });
      const wrapper = mount(RelocationPanel, { global: { plugins: [i18n] } });
      try {
        const warningRows = wrapper.findAll('[data-testid="relocation-job-warnings"] > div');
        expect(warningRows).toHaveLength(2);
        expect(warningRows[0].text()).toBe(expectedMtime);
        expect(warningRows[0].attributes('title')).toBe(mtimeRawWarning);
        expect(warningRows[1].text()).toBe(unknownWarning);
        expect(warningRows[1].attributes('title')).toBeUndefined();

        const toggleBtn = wrapper.get('.relocation-events-section button');
        await toggleBtn.trigger('click');
        await nextTick();

        const eventMsgs = wrapper.findAll('.relocation-events-list li > span:last-child');
        expect(eventMsgs).toHaveLength(3);
        expect(eventMsgs[0].text()).toBe(expectedMtime);
        expect(eventMsgs[0].attributes('title')).toBe(mtimeRawWarning);
        expect(eventMsgs[1].text()).toBe(unknownWarning);
        expect(eventMsgs[1].attributes('title')).toBeUndefined();
        expect(eventMsgs[2].text()).toBe('copying -> publishing');
        expect(eventMsgs[2].attributes('title')).toBeUndefined();
      } finally {
        wrapper.unmount();
      }
    },
  );
});

describe('RelocationPanel sections, ack, clear, and history pagination', () => {
  it('renders empty state when active, attention, and recent are all empty', () => {
    const i18n = createI18n({ legacy: false, locale: 'zh-CN', messages: { 'zh-CN': zh, en } });
    const wrapper = mount(RelocationPanel, { global: { plugins: [i18n] } });
    try {
      expect(wrapper.get('[data-testid="relocation-empty"]').text()).toBe(zh.relocationEmpty);
      expect(wrapper.find('[data-testid="relocation-section-active"]').exists()).toBe(false);
      expect(wrapper.find('[data-testid="relocation-section-attention"]').exists()).toBe(false);
      expect(wrapper.find('[data-testid="relocation-section-recent"]').exists()).toBe(false);
    } finally {
      wrapper.unmount();
    }
  });

  it('renders active, attention, and collapsible recent batches and invokes cancel/ack actions', async () => {
    mockApp.torrents = [{ hashString: 'b'.repeat(40), downloadDir: '/volume1/current' }];
    mockApp.activeRelocationJobs = [
      makeJob({ id: 'job-copy', batch_id: 'b-act', name: 'Active 1', phase: 'copying' }),
      makeJob({ id: 'job-switch', batch_id: 'b-act', name: 'Active 2', phase: 'switching' }),
    ];
    mockApp.attentionRelocationJobs = [
      makeJob({
        id: 'job-fail',
        hash: 'b'.repeat(40),
        name: 'Failed 1',
        phase: 'failed',
        error: 'disk full',
        residual_files: ['/volume1/video/leftover.tmp'],
      }),
    ];
    mockApp.recentRelocationBatches = [
      makeBatch({
        batch_id: 'b-recent',
        target_dir: '/volumeUSB1/archive',
        jobs: [makeJob({ id: 'job-rec', name: 'Recent Item', phase: 'done' })],
      }),
    ];

    const i18n = createI18n({ legacy: false, locale: 'zh-CN', messages: { 'zh-CN': zh, en } });
    const wrapper = mount(RelocationPanel, { global: { plugins: [i18n] } });
    try {
      // Active section: copying has cancel button, switching does not.
      const activeSection = wrapper.get('[data-testid="relocation-section-active"]');
      const copyCard = activeSection.get('[data-relocation-job="job-copy"]');
      const switchCard = activeSection.get('[data-relocation-job="job-switch"]');
      await copyCard.get('[data-testid="relocation-cancel-btn"]').trigger('click');
      expect(mockApp.cancelRelocationJob).toHaveBeenCalledWith('job-copy');
      expect(switchCard.find('[data-testid="relocation-cancel-btn"]').exists()).toBe(false);

      // Attention section: reason, current dir, residual path, ack button.
      const attSection = wrapper.get('[data-testid="relocation-section-attention"]');
      expect(attSection.get('[data-testid="relocation-job-error"]').text()).toContain('disk full');
      expect(attSection.get('[data-testid="relocation-current-dir"]').text()).toContain(
        '/volume1/current',
      );
      expect(attSection.get('[data-testid="relocation-residuals"]').text()).toContain(
        '/volume1/video/leftover.tmp',
      );
      await attSection.get('[data-testid="relocation-ack-btn"]').trigger('click');
      expect(mockApp.ackRelocationJob).toHaveBeenCalledWith('job-fail');

      // Recent section: collapsed by default, expands on click to show job.
      const recentSection = wrapper.get('[data-testid="relocation-section-recent"]');
      const batchRow = recentSection.get('[data-batch-id="b-recent"]');
      expect(batchRow.text()).toContain('/volumeUSB1/archive');
      expect(batchRow.find('[data-testid="relocation-batch-jobs"]').exists()).toBe(false);
      await batchRow.get('[data-testid="relocation-batch-toggle"]').trigger('click');
      await nextTick();
      expect(batchRow.get('[data-testid="relocation-batch-jobs"]').text()).toContain('Recent Item');
    } finally {
      wrapper.unmount();
    }
  });

  it('switches to history view, loads more pages, and clears finished with confirmation', async () => {
    mockApp.historyRelocationBatches = [
      makeBatch({ batch_id: 'b-h1', target_dir: '/volumeUSB1/h1' }),
    ];
    mockApp.historyRelocationNextBefore = 'cursor-page-2';
    mockApp.historyRelocationLoaded = true;

    const i18n = createI18n({ legacy: false, locale: 'zh-CN', messages: { 'zh-CN': zh, en } });
    const wrapper = mount(RelocationPanel, { global: { plugins: [i18n] } });
    try {
      await wrapper.get('[data-testid="relocation-view-history"]').trigger('click');
      await nextTick();
      expect(mockApp.loadRelocationHistory).toHaveBeenCalledWith(true);
      expect(wrapper.findAll('[data-testid="relocation-history-batch-row"]')).toHaveLength(1);

      await wrapper.get('[data-testid="relocation-load-more"]').trigger('click');
      expect(mockApp.loadRelocationHistory).toHaveBeenCalledWith(false);

      // Clear finished opens confirmation dialog and reports count on confirm.
      expect(wrapper.find('[data-testid="relocation-clear-confirm"]').exists()).toBe(false);
      await wrapper.get('[data-testid="relocation-clear-btn"]').trigger('click');
      await nextTick();
      expect(wrapper.find('[data-testid="relocation-clear-confirm"]').exists()).toBe(true);

      await wrapper.get('[data-testid="relocation-clear-confirm-btn"]').trigger('click');
      await nextTick();
      expect(mockApp.clearFinishedRelocations).toHaveBeenCalledTimes(1);
      expect(toastMock.success).toHaveBeenCalledWith('已清除 2 条迁移记录');
    } finally {
      wrapper.unmount();
    }
  });
});
