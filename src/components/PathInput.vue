<script setup lang="ts">
import { computed, ref } from 'vue';
import { NAutoComplete, type AutoCompleteInst } from 'naive-ui';
import { ChevronDown } from '@lucide/vue';
import { useI18n } from 'vue-i18n';
import { renderPathLabel } from './path-label';

const props = defineProps<{
  inputId: string;
  options: string[];
  disabled?: boolean;
  placeholder?: string;
}>();
const value = defineModel<string>('value', { required: true });
const { t } = useI18n();
const input = ref<AutoCompleteInst>();
const focused = ref(false);
// Show every alternative on focus, even when the field already contains a path.
const query = ref('');
const suggestions = computed(() =>
  query.value
    ? props.options.filter((path) => path.toLowerCase().includes(query.value))
    : props.options,
);
const expanded = computed(() => focused.value && suggestions.value.length > 0);
function focus() {
  focused.value = true;
  query.value = '';
}
function toggle() {
  if (expanded.value) input.value?.blur();
  else {
    query.value = '';
    input.value?.focus();
  }
}
function dismiss(event: KeyboardEvent) {
  if (!expanded.value || event.isComposing) return;
  event.stopPropagation();
  input.value?.blur();
}
function update(path: string | null) {
  value.value = path ?? '';
  query.value = (path ?? '').trim().toLowerCase();
}
</script>
<template>
  <NAutoComplete
    ref="input"
    class="path-input"
    :value="value"
    :options="suggestions"
    :render-label="renderPathLabel"
    :menu-props="{ id: inputId + '-options' }"
    :get-show="() => true"
    :disabled="disabled"
    :placeholder="placeholder"
    :input-props="{
      id: inputId,
      'aria-labelledby': inputId + '-label',
      'aria-autocomplete': 'list',
      'aria-controls': expanded ? inputId + '-options' : undefined,
      autocomplete: 'off',
      spellcheck: false,
      autocapitalize: 'none',
    }"
    blur-after-select
    @focus="focus"
    @blur="focused = false"
    @keydown.esc="dismiss"
    @update:value="update"
  >
    <template #suffix>
      <button
        v-if="options.length && !disabled"
        type="button"
        tabindex="-1"
        :aria-label="t('pathSuggestions')"
        :aria-expanded="expanded"
        @mousedown.prevent.stop
        @click.stop="toggle"
      >
        <ChevronDown :size="17" aria-hidden="true" />
      </button>
    </template>
  </NAutoComplete>
</template>
<style scoped>
.path-input {
  min-width: 0;
}
.path-input button {
  display: grid;
  place-items: center;
  width: 32px;
  margin-right: -8px;
  height: 100%;
  background: none;
  border: 0;
  color: var(--muted);
}
.path-input button:hover,
.path-input button[aria-expanded='true'] {
  color: var(--accent);
}
.path-input button[aria-expanded='true'] svg {
  transform: rotate(180deg);
}
</style>
