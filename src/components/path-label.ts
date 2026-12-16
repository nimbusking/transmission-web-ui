import { h } from 'vue';
import type { SelectOption } from 'naive-ui';

// Truncate from the left to keep the last folder or filename visible.
export function renderPathLabel({ value }: SelectOption) {
  const path = String(value);
  return h('span', { class: 'path-option', title: path }, h('bdi', { dir: 'ltr' }, path));
}
