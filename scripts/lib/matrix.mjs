import { readFileSync } from 'node:fs';

const MATRIX_URL = new URL('../../lab/regression-matrix.json', import.meta.url);

export function loadMatrix() {
  return JSON.parse(readFileSync(MATRIX_URL, 'utf8'));
}

export function selectDaemons(mode = process.env.TWUI_MATRIX) {
  const { daemons } = loadMatrix();
  if (!mode) {
    return [...daemons];
  }
  if (mode === 'default') {
    return daemons.filter((daemon) => daemon.default);
  }
  if (mode === 'default+3.00') {
    return daemons.filter((daemon) => daemon.default || daemon.version === '3.00');
  }
  throw new Error(
    `Unsupported TWUI_MATRIX value: ${mode} (expected unset, "default", or "default+3.00")`,
  );
}
