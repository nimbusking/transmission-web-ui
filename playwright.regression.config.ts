import path from 'node:path';
import { defineConfig, devices } from '@playwright/test';

const outDir = process.env.TWUI_REGRESSION_OUT || 'artifacts/regression/local';

export default defineConfig({
  testDir: './tests/regression',
  fullyParallel: false,
  workers: 1,
  retries: 0,
  timeout: 120_000,
  outputDir: path.join(outDir, 'test-results'),
  reporter: [['list'], ['json', { outputFile: path.join(outDir, 'browser-results.json') }]],
  use: {
    trace: 'retain-on-failure',
  },
  projects: [
    { name: 'chromium', use: { ...devices['Desktop Chrome'] } },
    { name: 'firefox', use: { ...devices['Desktop Firefox'] } },
    { name: 'webkit', use: { ...devices['Desktop Safari'] } },
  ],
});
