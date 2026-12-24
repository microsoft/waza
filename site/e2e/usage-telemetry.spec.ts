import { expect, test } from '@playwright/test';
import { readFileSync } from 'node:fs';

test('model telemetry guide preserves privacy, rollout limits and deployed schema links', async ({ page, request }) => {
  await page.goto('/waza/guides/usage-telemetry/');
  const content = page.locator('main');
  await expect(content).toContainText('presence');
  await expect(content).toContainText('Raw custom identifiers never leave the process.');
  await expect(content).toContainText('Collector rollout required');
  await expect(content).toContainText('configured models');
  for (const filename of ['usage-telemetry-1.0.schema.json', 'usage-model-telemetry-1.1.schema.json', 'usage-error-telemetry-1.2.schema.json', 'usage-error-telemetry-1.3.schema.json', 'usage-error-telemetry-1.4.schema.json', 'usage-error-telemetry-1.5.schema.json', 'usage-error-groups-1.0.schema.json', 'usage-error-triage-plan-1.0.schema.json']) {
    const link = page.getByRole('link', { name: `schemas/${filename}`, exact: true });
    const href = await link.getAttribute('href');
    expect(href).not.toBeNull();
    const url = new URL(href!, page.url());
    expect(url.pathname).toBe(`/waza/schemas/${filename}`);
    const response = await request.get(url.toString());
    expect(response.status()).toBe(200);
    expect(await response.json()).toEqual(
      JSON.parse(readFileSync(new URL(`../../schemas/${filename}`, import.meta.url), 'utf8')),
    );
  }
});
