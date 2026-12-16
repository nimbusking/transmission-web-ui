<script setup lang="ts">
import { computed } from 'vue';
import { NInput, NSelect } from 'naive-ui';
import { useI18n } from 'vue-i18n';
import { normalizeFolders } from '../services/settings';
import { useAppStore } from '../stores/app';
import { renderPathLabel } from './path-label';

defineProps<{
  label: string;
  placeholder?: string;
  autosize: { minRows: number; maxRows: number };
  disabled?: boolean;
}>();
const value = defineModel<string>('value', { required: true });
const app = useAppStore();
const { t } = useI18n();
const options = computed(() => {
  const existing = new Set(normalizeFolders(value.value));
  return app.directoryOptions.map((path) => ({
    label: path,
    value: path,
    disabled: existing.has(path),
  }));
});
function append(path: string) {
  const text = value.value;
  value.value = text + (text && !text.endsWith('\n') ? '\n' : '') + path;
}
</script>
<template>
  <div class="directory-list">
    <NSelect
      v-if="options.length"
      :value="null"
      :options="options"
      :render-label="renderPathLabel"
      :input-props="{ 'aria-label': t('appendDirectory') }"
      :placeholder="t('appendDirectory')"
      :disabled="disabled"
      filterable
      @update:value="append"
    />
    <NInput
      v-model:value="value"
      :input-props="{ 'aria-label': label, spellcheck: false, autocapitalize: 'none' }"
      :placeholder="placeholder"
      :disabled="disabled"
      type="textarea"
      :autosize="autosize"
    />
  </div>
</template>
<style scoped>
.directory-list {
  display: grid;
  grid-template-columns: minmax(0, 1fr);
  gap: 8px;
}
</style>
