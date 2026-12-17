// @vitest-environment jsdom
import { mount } from '@vue/test-utils';
import { describe, expect, it, vi } from 'vitest';
import { defineComponent, h, nextTick, reactive } from 'vue';
import { createI18n } from 'vue-i18n';
import RelocationPanel from '../../src/components/RelocationPanel.vue';
import { en, zh } from '../../src/i18n/messages';
import type { RelocationJobDetail, RelocationJobSummary } from '../../src/services/helper';

const mtimeRawWarning =
  'warning: cannot preserve mtime on target (chtimes /volumeUSB1/usbshare1-2/movie.mkv: operation not permitted); continuing';
const unknownWarning =
  'warning: failed to remove source file /volume1/movie.mkv: permission denied';

const mockApp = reactive({
  relocationPanelOpen: true,
  helperState: 'ready' as const,
  helperLoading: false,
  torrents: [] as { hashString: string; downloadDir: string }[],
  relocationJobs: [] as RelocationJobSummary[],
  relocationJobDetails: new Map<string, RelocationJobDetail>(),
  setRelocationPanelOpen: vi.fn(),
  refreshRelocationJobs: vi.fn(),
  loadRelocationJobDetail: vi.fn(async () => {}),
  cancelRelocationJob: vi.fn(async () => {}),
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
    useMessage: () => ({ info: vi.fn(), error: vi.fn() }),
  };
});

function setupJobFixture() {
  const job: RelocationJobSummary = {
    id: 'job-mtime',
    hash: 'a'.repeat(40),
    name: 'Movie.mkv',
    source_dir: '/volume1/video',
    target_dir: '/volumeUSB1/usbshare1-2',
    verify: false,
    delete_source: true,
    phase: 'done_with_warnings',
    total_bytes: 1024,
    copied_bytes: 1024,
    warnings: [mtimeRawWarning, unknownWarning],
    created_at: '2026-01-01T00:00:00Z',
    updated_at: '2026-01-01T00:01:00Z',
  };
  const detail: RelocationJobDetail = {
    ...job,
    events: [
      { at: '2026-01-01T00:00:10Z', msg: mtimeRawWarning },
      { at: '2026-01-01T00:00:20Z', msg: unknownWarning },
      { at: '2026-01-01T00:00:30Z', msg: 'copying -> publishing' },
    ],
  };
  mockApp.relocationJobs = [job];
  mockApp.relocationJobDetails = new Map([[job.id, detail]]);
}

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
      setupJobFixture();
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
