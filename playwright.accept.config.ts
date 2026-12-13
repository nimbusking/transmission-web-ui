import path from 'node:path';
import { defineConfig, devices } from '@playwright/test';

const outDir = process.env.TWUI_ACCEPT_OUT || 'artifacts/regression/local';
const selftestTimeoutMs = Number(process.env.TWUI_ACCEPT_SELFTEST_TIMEOUT_MS || '');
// Global test timeout is far larger than the sum of per-step timeouts so step failures enter finally cleanly.
// Selftest may override via TWUI_ACCEPT_SELFTEST_TIMEOUT_MS (e.g. 60000) for hang-after-add testing.
const testTimeout =
  Number.isFinite(selftestTimeoutMs) && selftestTimeoutMs >= 10_000 ? selftestTimeoutMs : 300_000;

export default defineConfig({
  testDir: './tests/acceptance',
  fullyParallel: false,
  workers: 1,
  retries: 0,
  timeout: testTimeout,
  outputDir: path.join(outDir, 'accept-test-results'),
  reporter: [['line']],
  use: {
    // Retain trace only on failure under artifacts/ to aid diagnosing hangs or step failures.
    trace: 'retain-on-failure',
    screenshot: 'off',
    video: 'off',
  },
  projects: [
    {
      name: 'chromium',
      use: {
        ...devices['Desktop Chrome'],
        locale: 'en-US',
      },
    },
  ],
});
