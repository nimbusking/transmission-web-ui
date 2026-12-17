import { existsSync } from 'node:fs';
import { defineConfig, devices } from '@playwright/test';

const baseURL = (process.env.TWUI_HELPER_BASE_URL || 'http://127.0.0.1:19085').replace(/\/+$/, '');
const useSystemChrome =
  !process.env.PLAYWRIGHT_BROWSERS_PATH &&
  (existsSync('/usr/bin/google-chrome') || existsSync('/usr/bin/google-chrome-stable'));

export default defineConfig({
  testDir: './tests/e2e',
  testMatch: /helper-lab\.spec\.ts/,
  fullyParallel: false,
  workers: 1,
  timeout: 180000,
  expect: { timeout: 15000 },
  reporter: [
    ['list'],
    [
      'html',
      {
        open: 'never',
        outputFolder: process.env.TWUI_REPORT_DIR || 'playwright-report',
      },
    ],
  ],
  use: {
    baseURL,
    trace: 'retain-on-failure',
  },
  projects: [
    {
      name: 'helper-lab',
      use: {
        ...devices['Desktop Chrome'],
        ...(useSystemChrome ? { channel: 'chrome' as const } : {}),
      },
    },
  ],
});
