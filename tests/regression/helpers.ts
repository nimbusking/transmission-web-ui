import { randomUUID } from 'node:crypto';
import { readFileSync } from 'node:fs';
import http from 'node:http';
import type { AddressInfo } from 'node:net';
import { expect, type Locator, type Page } from '@playwright/test';
import {
  STATUS_NAMES,
  SUMMARY_FIELDS,
  normalizeTorrent,
  statusMatches,
} from '../../src/domain/torrents';
import { RpcClient } from '../../src/services/rpc';
import { fixture } from '../fixtures/torrent.mjs';

const pkg = JSON.parse(readFileSync(new URL('../../package.json', import.meta.url), 'utf8')) as {
  version: string;
};

export const REGRESSION_OUT_DIR = process.env.TWUI_REGRESSION_OUT || 'artifacts/regression/local';
export const EXPECT_UI_VERSION = process.env.TWUI_EXPECT_UI_VERSION || pkg.version;
export const LAB_USER = process.env.TWUI_LAB_USER || 'lab';
export const LAB_PASSWORD = process.env.TWUI_LAB_PASSWORD || 'lab-only-password';

export interface TrackedTorrent {
  port: number;
  hash: string;
  name: string;
  auth?: { user: string; password: string };
}

export interface PageMonitor {
  pageErrors: string[];
  resizeNotifications: string[];
  externalRequests: string[];
}

const BENIGN_RESIZE_OBSERVER_NOTICE =
  'ResizeObserver loop completed with undelivered notifications.';

export function attachPageMonitor(page: Page): PageMonitor {
  const monitor: PageMonitor = {
    pageErrors: [],
    resizeNotifications: [],
    externalRequests: [],
  };
  page.on('pageerror', (error) => {
    if (error.message === BENIGN_RESIZE_OBSERVER_NOTICE) {
      monitor.resizeNotifications.push(error.message);
    } else {
      monitor.pageErrors.push(error.stack || error.message || String(error));
    }
  });
  page.on('request', (request) => {
    const url = request.url();
    try {
      const parsed = new URL(url);
      if (
        ['http:', 'https:', 'ws:', 'wss:'].includes(parsed.protocol) &&
        parsed.hostname !== '127.0.0.1'
      ) {
        monitor.externalRequests.push(url);
      }
    } catch {
      monitor.externalRequests.push(url);
    }
  });
  return monitor;
}

export function createRpc(port: number, auth?: { user: string; password: string }): RpcClient {
  const client = new RpcClient(`http://127.0.0.1:${port}/transmission/rpc`);
  if (auth) client.authenticate(auth.user, auth.password);
  return client;
}

export function makeFixture(suffix?: string) {
  const name = `twui-regress-${randomUUID()}${suffix ? `-${suffix}` : ''}`;
  return { name, ...fixture(name) };
}

export function webUrl(port: number, suffix = '?lang=en'): string {
  return `http://127.0.0.1:${port}/transmission/web/${suffix}`;
}

export async function loginWorkspace(
  page: Page,
  options: { user?: string; password?: string } = {},
): Promise<void> {
  await expect(page.locator('.login-page')).toBeVisible();
  await page.getByLabel('Username', { exact: true }).fill(options.user ?? 'demo');
  if (options.password !== undefined) {
    await page.getByLabel('Password', { exact: true }).fill(options.password);
  }
  await page.getByRole('button', { name: 'Enter workspace', exact: true }).click();
  await expect(page.locator('.workspace')).toBeVisible();
  await expect(page.locator('.login-page')).toHaveCount(0);
  await expect(page.locator('.connection')).toContainText('Connected');
}

export async function openWorkspace(
  page: Page,
  port: number,
  options: { suffix?: string; user?: string; password?: string } = {},
): Promise<void> {
  const response = await page.goto(webUrl(port, options.suffix ?? '?lang=en'));
  expect(response?.status()).toBe(200);
  await loginWorkspace(page, { user: options.user, password: options.password });
}

export async function addTorrentsViaUi(
  page: Page,
  items: { name: string; metainfo: string; hash: string }[],
  tracked: TrackedTorrent[],
  port: number,
): Promise<void> {
  for (const item of items) {
    tracked.push({ port, hash: item.hash, name: item.name });
  }
  await page.locator('.toolbar').getByRole('button', { name: 'Add transfer', exact: true }).click();
  const dialog = page.getByRole('dialog');
  await expect(dialog).toBeVisible();
  await dialog.locator('input[type=file]').setInputFiles(
    items.map((item) => ({
      name: `${item.name}.torrent`,
      mimeType: 'application/x-bittorrent',
      buffer: Buffer.from(item.metainfo, 'base64'),
    })),
  );
  const startCheckbox = dialog.getByRole('checkbox', {
    name: 'Start after adding',
    exact: true,
  });
  await expect(startCheckbox).not.toBeChecked();
  await dialog.getByRole('button', { name: 'Add transfer', exact: true }).click();
  await expect(dialog).toHaveCount(0);
}

export function desktopRow(page: Page, name: string): Locator {
  return page.locator('.desktop-table [data-torrent-id]').filter({ hasText: name });
}

function escapeRegExp(value: string): string {
  return value.replace(/[.*+?^${}()|[\]\\]/g, '\\$&');
}

export function sidebarRow(page: Page, label: string): Locator {
  return page.locator('.navigation-tree .tree-row').filter({
    has: page.locator('.tree-name', { hasText: new RegExp(`^${escapeRegExp(label)}$`) }),
  });
}

export async function readRpcCategoryCounts(rpc: RpcClient) {
  const { torrents: raw } = await rpc.torrents(SUMMARY_FIELDS);
  const torrents = raw.map(normalizeTorrent);
  let downloadingRunning = 0;
  let downloadingQueued = 0;
  for (const torrent of torrents) {
    if (!statusMatches(torrent, 'downloading')) continue;
    if (torrent.status === 3) downloadingQueued++;
    else downloadingRunning++;
  }
  return {
    torrents,
    counts: {
      'All transfers': torrents.length,
      Paused: torrents.filter((t) => statusMatches(t, 'paused')).length,
      Seeding: torrents.filter((t) => statusMatches(t, 'seeding')).length,
      Verifying: torrents.filter((t) => statusMatches(t, 'checking')).length,
      Active: torrents.filter((t) => statusMatches(t, 'active')).length,
      Errors: torrents.filter((t) => statusMatches(t, 'error')).length,
      Warnings: torrents.filter((t) => statusMatches(t, 'warning')).length,
    },
    downloading: {
      total: downloadingRunning + downloadingQueued,
      running: downloadingRunning,
      queued: downloadingQueued,
    },
  };
}

export async function readUiSidebarCounts(page: Page) {
  const labels = [
    'All transfers',
    'Paused',
    'Seeding',
    'Verifying',
    'Active',
    'Errors',
    'Warnings',
  ] as const;
  const counts: Record<string, number> = {};
  for (const label of labels) {
    const text = await sidebarRow(page, label).locator('.tree-number').innerText();
    const match = /^\[(\d+)\]$/.exec(text.trim());
    counts[label] = match ? Number(match[1]) : NaN;
  }
  const downloadLabels = await sidebarRow(page, 'Downloading')
    .locator('.tree-download-counts [role="img"]')
    .evaluateAll((nodes) => nodes.map((node) => node.getAttribute('aria-label') || ''));
  return { counts, downloadLabels };
}

export function statusLabel(status: number | undefined): string {
  const map: Record<string, string> = {
    paused: 'Paused',
    checkWait: 'Queued for verification',
    checking: 'Verifying',
    downloadWait: 'Queued for download',
    downloading: 'Downloading',
    seedWait: 'Queued for seeding',
    seeding: 'Seeding',
  };
  return map[STATUS_NAMES[status ?? -1] || ''] ?? 'Unknown';
}

export async function startAuthGateway(
  authPort: number,
  staticUser: string,
  staticPassword: string,
): Promise<{ port: number; close: () => Promise<void> }> {
  const staticAuth = `Basic ${Buffer.from(`${staticUser}:${staticPassword}`).toString('base64')}`;
  const server = http.createServer(async (req, res) => {
    try {
      const reqUrl = req.url || '/';
      const targetUrl = `http://127.0.0.1:${authPort}${reqUrl}`;
      const isRpc = reqUrl.split('?')[0] === '/transmission/rpc';
      const chunks: Buffer[] = [];
      for await (const chunk of req) {
        chunks.push(Buffer.isBuffer(chunk) ? chunk : Buffer.from(chunk));
      }
      const body = chunks.length > 0 ? Buffer.concat(chunks) : undefined;
      const headers: Record<string, string> = {};
      if (isRpc) {
        if (typeof req.headers.authorization === 'string') {
          headers.Authorization = req.headers.authorization;
        }
        if (typeof req.headers['x-transmission-session-id'] === 'string') {
          headers['X-Transmission-Session-Id'] = req.headers['x-transmission-session-id'];
        }
        if (typeof req.headers['content-type'] === 'string') {
          headers['Content-Type'] = req.headers['content-type'];
        }
      } else {
        headers.Authorization = staticAuth;
      }
      const upstream = await fetch(targetUrl, {
        method: req.method || 'GET',
        headers,
        body: req.method === 'GET' || req.method === 'HEAD' ? undefined : body,
        redirect: 'manual',
      });
      const responseHeaders: Record<string, string> = {};
      upstream.headers.forEach((value, key) => {
        const lower = key.toLowerCase();
        if (
          lower === 'www-authenticate' ||
          lower === 'transfer-encoding' ||
          lower === 'content-encoding' ||
          lower === 'content-length'
        ) {
          return;
        }
        responseHeaders[key] = value;
      });
      const responseBuffer = Buffer.from(await upstream.arrayBuffer());
      responseHeaders['content-length'] = String(responseBuffer.length);
      res.writeHead(upstream.status, responseHeaders);
      res.end(responseBuffer);
    } catch (error) {
      res.writeHead(502, { 'content-type': 'text/plain; charset=utf-8' });
      res.end(error instanceof Error ? error.message : String(error));
    }
  });

  await new Promise<void>((resolve, reject) => {
    server.once('error', reject);
    server.listen(0, '127.0.0.1', () => resolve());
  });
  const address = server.address() as AddressInfo;
  return {
    port: address.port,
    close: () =>
      new Promise<void>((resolve, reject) => {
        server.close((err) => (err ? reject(err) : resolve()));
      }),
  };
}

export async function cleanupTrackedTorrents(tracked: TrackedTorrent[]): Promise<string[]> {
  const errors: string[] = [];
  const seen = new Set<string>();
  for (const item of tracked) {
    const key = `${item.port}:${item.hash}`;
    if (seen.has(key)) continue;
    seen.add(key);
    const rpc = createRpc(item.port, item.auth);
    try {
      const before = await rpc.torrents(['id', 'hashString'], [item.hash]);
      if (before.torrents.length > 0) {
        await rpc.call('torrent-remove', {
          ids: [item.hash],
          'delete-local-data': true,
        });
      }
      const after = await rpc.torrents(['id', 'hashString'], [item.hash]);
      if (after.torrents.length > 0) {
        errors.push(`清理失败：${item.name} (${item.hash}) 在端口 ${item.port} 仍然存在`);
      }
    } catch (error) {
      errors.push(
        `清理异常：${item.name} (${item.hash}) 在端口 ${item.port}：${
          error instanceof Error ? error.message : String(error)
        }`,
      );
    }
  }
  return errors;
}
