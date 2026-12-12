import { expect, test } from '@playwright/test';

test('published docs expose llms endpoints without a chat widget', async ({ page, request }) => {
  const index = await request.get('/waza/llms.txt');
  expect(index.status()).toBe(200);
  expect(await index.text()).toContain('https://microsoft.github.io/waza/llms-full.txt');

  const full = await request.get('/waza/llms-full.txt');
  expect(full.status()).toBe(200);
  const content = await full.text();
  expect(content).toContain('# Waza Overview');
  expect(content).toContain('AI agents and documentation');
  expect(content).toContain('/waza/quick-start/');

  await page.goto('/waza/quick-start/');
  await expect(page.getByRole('button', { name: 'Ask Waza', exact: true })).toHaveCount(0);
  await expect(page.locator('[data-chat-root]')).toHaveCount(0);
  await expect(page.locator('script[src*="chat"]')).toHaveCount(0);
});
