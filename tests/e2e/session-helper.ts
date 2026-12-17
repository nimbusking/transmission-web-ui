import { existsSync, readFileSync } from 'node:fs';
import net from 'node:net';
import path from 'node:path';
import { test as base, expect, type BrowserContext, type Page } from '@playwright/test';

export { expect };
export type { BrowserContext, Page };

export interface SessionCredentials {
  username?: string;
  password?: string;
}

/**
 * Seeds the tab-scoped login session in sessionStorage before navigation so
 * workspace-focused E2E tests enter the workspace directly without modifying
 * application behavior.
 */
export async function seedLoginSession(
  target: Page | BrowserContext,
  { username = 'demo', password = '' }: SessionCredentials = {},
) {
  await target.addInitScript(
    ({ username, password }) => {
      try {
        if (!location.origin || location.origin === 'null') return;
        const endpoint = new URL('../rpc', document.baseURI).href;
        const sessionKey = `twui:login-session:${endpoint}`;
        const pageKey = `twui:login-page:${location.origin}${location.pathname}`;
        if (!sessionStorage.getItem(sessionKey)) {
          sessionStorage.setItem(sessionKey, JSON.stringify({ username, password }));
        }
        if (!sessionStorage.getItem(pageKey)) {
          sessionStorage.setItem(pageKey, endpoint);
        }
      } catch {
        // Ignore non-HTTP origins such as about:blank.
      }
    },
    { username, password },
  );
}

/**
 * Playwright test fixture that pre-seeds the tab-scoped login session for every
 * page created in the test context.
 */
export const test = base.extend({
  context: async ({ context }, use) => {
    await seedLoginSession(context);
    await use(context);
  },
});

export function isPortOpen(port: number, host = '127.0.0.1', timeoutMs = 800): Promise<boolean> {
  return new Promise((resolve) => {
    const socket = net.createConnection({ host, port });
    let done = false;
    const finish = (open: boolean) => {
      if (done) return;
      done = true;
      socket.destroy();
      resolve(open);
    };
    socket.setTimeout(timeoutMs);
    socket.once('connect', () => finish(true));
    socket.once('timeout', () => finish(false));
    socket.once('error', () => finish(false));
  });
}

export function hasPreviewReplayHtml(previewDir = process.env.TWUI_PREVIEW_DIR || 'dist'): boolean {
  return existsSync(path.resolve(previewDir, 'replay.html'));
}

function readDiagnosticsManifest(dir: string): { commit: string; version: string } | null {
  try {
    const parsed: unknown = JSON.parse(
      readFileSync(path.resolve(dir, 'diagnostics-manifest.json'), 'utf8'),
    );
    if (typeof parsed !== 'object' || parsed === null) return null;
    const { commit, version } = parsed as { commit?: unknown; version?: unknown };
    if (typeof commit !== 'string' || !commit || typeof version !== 'string' || !version) {
      return null;
    }
    return { commit, version };
  } catch {
    return null;
  }
}

export function hasReplayBuildArtifacts(
  requireFaultBuild = false,
  previewDir = process.env.TWUI_PREVIEW_DIR || 'dist',
): boolean {
  if (!existsSync(path.resolve('artifacts/replay-build/replay.html'))) return false;
  const previewManifest = readDiagnosticsManifest(previewDir);
  const replayManifest = readDiagnosticsManifest('artifacts/replay-build');
  if (
    !previewManifest ||
    !replayManifest ||
    replayManifest.commit !== previewManifest.commit ||
    replayManifest.version !== previewManifest.version
  ) {
    return false;
  }
  if (requireFaultBuild) {
    if (!existsSync(path.resolve('artifacts/replay-fault-build/replay.html'))) {
      return false;
    }
    const faultManifest = readDiagnosticsManifest('artifacts/replay-fault-build');
    if (
      !faultManifest ||
      faultManifest.commit !== previewManifest.commit ||
      faultManifest.version !== previewManifest.version
    ) {
      return false;
    }
  }
  return true;
}
