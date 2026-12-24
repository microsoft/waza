import { expect, test } from '@playwright/test';
import { readFileSync } from 'node:fs';

test('troubleshooting errors page links the deployed error schemas', async ({ page, request }) => {
  await page.goto('/waza/reference/errors/');
  const content = page.locator('main');
  await expect(content).toContainText('WAZA_ERROR_FORMAT=json');
  await expect(content).toContainText('run_spec_not_found');
  for (const filename of ['cli-error-1.0.schema.json', 'usage-error-taxonomy-1.2.json']) {
    const link = page.getByRole('link', { name: `schemas/${filename}`, exact: true });
    const url = new URL((await link.getAttribute('href'))!, page.url());
    expect(url.pathname).toBe(`/waza/schemas/${filename}`);
    const response = await request.get(url.toString());
    expect(response.status()).toBe(200);
    expect(await response.json()).toEqual(
      JSON.parse(readFileSync(new URL(`../../schemas/${filename}`, import.meta.url), 'utf8')),
    );
  }
});
