import { expect, test, type Page } from '@playwright/test';

const longPath = '/volume1/Projects/Downloads/Media/Documentaries/2026/自然与科学';

async function openMove(page: Page, ids: number[]) {
  const rows = ['/current', '/current', '/volume1/电影', '/default', longPath].map(
    (downloadDir, index) => ({
      id: index + 1,
      hashString: String(index + 1).repeat(40),
      name: `Transfer ${index + 1}`,
      downloadDir,
      status: 0,
    }),
  );
  const writes: unknown[] = [];
  await page.route('**/rpc', async (route) => {
    const { method, arguments: args, tag } = route.request().postDataJSON();
    if (['torrent-set-location', 'torrent-verify', 'session-set'].includes(method))
      writes.push({ method, args });
    await route.fulfill({
      json: {
        result: 'success',
        tag,
        arguments:
          method === 'session-get'
            ? { version: '4.1.4', 'rpc-version': 19, 'download-dir': '/default' }
            : method === 'torrent-get'
              ? { torrents: rows }
              : {},
      },
    });
  });
  await page.goto('/?lang=zh-CN');
  await page.getByLabel('用户名', { exact: true }).fill('demo');
  await page.getByRole('button', { name: '进入工作台', exact: true }).click();
  for (const id of ids)
    await page.locator(`[data-torrent-id="${id}"]`).getByRole('checkbox').check();
  await page.locator('.toolbar').getByRole('button', { name: '更改目录', exact: true }).click();
  const dialog = page.getByRole('dialog');
  const directory = dialog.getByRole('textbox', { name: '保存目录', exact: true });
  await expect(directory).toHaveValue('/current');
  await expect(dialog.getByRole('button', { name: '取消', exact: true })).toBeFocused();
  await expect(page.locator('.n-auto-complete-menu')).toHaveCount(0);
  return {
    writes,
    dialog,
    directory,
    confirm: dialog.getByRole('button', { name: '确认', exact: true }),
  };
}

test('batch move offers distinct server directories without a dictionary and verifies only after confirmation', async ({
  page,
}) => {
  const { writes, dialog, directory, confirm } = await openMove(page, [1, 2]);
  const menu = page.locator('.n-auto-complete-menu');
  await directory.click();
  for (const path of ['/default', '/current', '/volume1/电影'])
    await expect(menu.getByText(path, { exact: true })).toHaveCount(1);
  await directory.fill('');
  await expect(confirm).toBeDisabled();
  await menu.getByText('/volume1/电影', { exact: true }).click();
  await expect(directory).toHaveValue('/volume1/电影');
  await dialog.getByRole('checkbox', { name: '将文件移动到新目录' }).check();
  await dialog.getByRole('checkbox', { name: '完成后校验数据' }).check();
  expect(writes).toEqual([]);
  await confirm.click();
  await expect(dialog).toHaveCount(0);
  const hashes = ['1'.repeat(40), '2'.repeat(40)];
  expect(writes).toEqual([
    ...hashes.map((hash) => ({
      method: 'torrent-set-location',
      args: { ids: [hash], location: '/volume1/电影', move: true },
    })),
    ...hashes.map((hash) => ({ method: 'torrent-verify', args: { ids: [hash] } })),
  ]);
});

test('the arrow reopens a filtered list on a narrow screen and preserves long paths', async ({
  page,
}) => {
  const { writes, dialog, directory } = await openMove(page, [1]);
  await page.setViewportSize({ width: 320, height: 720 });
  const arrow = dialog.getByRole('button', { name: '路径建议' });
  const menu = page.locator('.n-auto-complete-menu');
  await arrow.click();
  await expect(menu.getByText(longPath)).toBeVisible();
  await arrow.click();
  await expect(menu).toHaveCount(0);
  await directory.fill('media');
  await expect(menu.getByText('/default')).toHaveCount(0);
  await expect(menu.getByText(longPath)).toBeVisible();
  await directory.press('Enter');
  await expect(directory).toHaveValue(longPath);
  await expect(menu).toHaveCount(0);
  await directory.click();
  await expect(menu.getByText('/default')).toBeVisible();
  await expect(menu).toBeInViewport({ ratio: 1 });
  await directory.press('Escape');
  await expect(menu).toHaveCount(0);
  await expect(directory).toHaveValue(longPath);
  await arrow.click();
  await menu.getByText('/default').click();
  await expect(directory).toHaveValue('/default');
  await dialog.getByRole('button', { name: '取消' }).click();
  await expect(dialog).toHaveCount(0);
  expect(writes).toEqual([]);
});

test('a single transfer accepts an unlisted path without moving or verifying files by default', async ({
  page,
}) => {
  const { writes, dialog, directory, confirm } = await openMove(page, [2]);
  await directory.fill('  /custom/new folder  ');
  await directory.press('Tab');
  expect(writes).toEqual([]);
  await confirm.click();
  await expect(dialog).toHaveCount(0);
  expect(writes).toEqual([
    {
      method: 'torrent-set-location',
      args: { ids: ['2'.repeat(40)], location: '/custom/new folder', move: false },
    },
  ]);
});
