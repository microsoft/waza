import { expect, test, type APIRequestContext, type Page } from '@playwright/test';
import { readdirSync, readFileSync } from 'node:fs';
import { join, relative, sep } from 'node:path';
import { fileURLToPath } from 'node:url';

const dist = fileURLToPath(new URL('../dist/', import.meta.url));
const screenshotDir = fileURLToPath(new URL('../../docs/images/', import.meta.url));
const deployedSiteOrigin = 'https://microsoft.github.io';

test('CI/CD guide renders readable symbols and preserves Next Steps navigation', async ({ page }) => {
  await page.goto('/waza/guides/ci-cd/');
  const main = page.locator('main');
  await expect(page.getByRole('heading', { level: 1 })).toHaveText('CI/CD Integration');
  await expect(page.locator('meta[name="description"]')).toHaveAttribute('content',
    'Integrate waza into your CI/CD pipeline — GitHub Actions, Azure DevOps, GitLab CI, and more.');
  await expect(main.getByRole('heading', { name: 'Quick Start — Scaffold with waza init', exact: true })).toBeVisible();
  await expect(main.getByRole('heading', { name: 'Multi-Stage Pipeline: PR → Staging → Production', exact: true })).toBeVisible();
  const resultsExample = main.locator('pre').filter({ hasText: '### Eval Results:' });
  await expect(resultsExample).toHaveCount(1);
  await expect(resultsExample).toContainText('✅ **Passed:** ${results.summary.succeeded}\\n❌ **Failed:** ${results.summary.failed}');
  expect(await main.innerText()).not.toMatch(/ΓÇö|Γ£à|Γ¥î|ΓåÆ|\uFFFD/);

  for (const [name, description, href, heading] of [
    ['Writing Eval Specs', 'Configure your evaluations', '/waza/guides/eval-yaml/', 'Writing Eval Specs'],
    ['CLI Reference', 'All flags and commands', '/waza/reference/cli/', 'CLI Commands'],
    ['Graders Guide', 'Set up scoring rules', '/waza/guides/graders/', 'Graders'],
    ['Examples', 'Real eval setups', 'https://github.com/microsoft/waza/tree/main/examples', null],
  ] as const) {
    await page.goto('/waza/guides/ci-cd/');
    const link = main.getByRole('link', { name, exact: true });
    await expect(link).toHaveJSProperty('href', new URL(href, page.url()).href);
    await expect(link.locator('xpath=ancestor::li')).toHaveText(`${name} — ${description}`);
    if (heading) {
      await link.click();
      await expect(page).toHaveURL(new RegExp(`${href}$`));
      await expect(page.getByRole('heading', { level: 1 })).toHaveText(heading);
    }
  }
});

test('published v0.42.2 is reachable from telemetry and the release sidebar', async ({ page }) => {
  await page.goto('/waza/guides/otel/');
  const releaseLink = page.locator('main').getByRole('link', { name: 'v0.42.2', exact: true });
  await expect(releaseLink).toHaveJSProperty('href', new URL('/waza/releases/v0-42-2/', page.url()).href);
  await releaseLink.click();

  await expect(page).toHaveURL(/\/waza\/releases\/v0-42-2\/$/);
  await expect(page.getByRole('heading', { level: 1 })).toHaveText('Waza v0.42.2: responder, trace and partial-grade fixes');
  const main = page.locator('main');
  await expect(main).toContainText(/Published [A-Z][a-z]+ \d{1,2}, 2026/);
  await expect(main).not.toContainText(/Candidate draft|\{\{/);
  await expect(main).toContainText('It is not a full fixture pass or a proven root cause');
  await expect(main.getByRole('link', { name: 'PR #1155', exact: true }).first())
    .toHaveAttribute('href', 'https://github.com/microsoft/waza/pull/1155');
  await expect(page.locator('#starlight__sidebar').getByRole('link', { name: 'Waza v0.42.2', exact: true })).toBeVisible();
  await expect(page.locator('#starlight__sidebar').getByRole('link', { name: 'Waza v0.42.3', exact: true })).toBeVisible();
  await expect(page.locator('#starlight__sidebar').getByRole('link', { name: 'Waza v0.42.4', exact: true })).toBeVisible();

  await main.getByRole('link', { name: 'release and download reference', exact: true }).click();
  await expect(page).toHaveURL(/\/waza\/reference\/releases\/$/);
});

test('published v0.42.4 explains the hotfix and evidence boundary', async ({ page }) => {
  await page.goto('/waza/releases/v0-42-4/');
  await expect(page.getByRole('heading', { level: 1 })).toHaveText('Waza v0.42.4: restore provider-aware model defaults');
  const main = page.locator('main');
  await expect(main).toContainText('Hotfix release, December 8, 2026');
  await expect(main).toContainText('current standalone release');
  await expect(main).toContainText('Qualification and publication evidence will be recorded after release');
  // Rendered Markdown converts the apostrophe to a typographic quote.
  await expect(main).toContainText(/The cache already fingerprints the eval['’]s effective model/);
  const referenceLinks = main.getByRole('link', { name: 'release and download reference', exact: true });
  await expect(referenceLinks).toHaveCount(2);
  await referenceLinks.first().click();
  await expect(page).toHaveURL(/\/waza\/reference\/releases\/$/);
  await expect(page.locator('main')).toContainText('Current published standalone release: v0.43.0');
});

function htmlFiles(directory: string): string[] {
  return readdirSync(directory, { withFileTypes: true }).flatMap((entry) => {
    const path = join(directory, entry.name);
    return entry.isDirectory() ? htmlFiles(path) : entry.name === 'index.html' ? [path] : [];
  });
}

function hasSiteBase(pathname: string): boolean {
  return pathname === '/waza' || pathname.startsWith('/waza/');
}

function previewTarget(href: string, previewOrigin: string): URL | undefined {
  const url = new URL(href);
  if (!['http:', 'https:'].includes(url.protocol)) return;
  if (url.origin === previewOrigin) return url;
  if (url.origin !== deployedSiteOrigin || !hasSiteBase(url.pathname)) return;
  return new URL(url.pathname + url.search + url.hash, previewOrigin);
}

async function documentIds(page: Page, html: string): Promise<Set<string>> {
  return new Set(await page.evaluate((source) =>
    [...new DOMParser().parseFromString(source, 'text/html').querySelectorAll('[id]')].map((element) => element.id), html));
}

type CrawlTargets = { links: Map<string, { url: URL; source: string }>; images: Map<string, URL>; failures: string[] };

function collectPageTargets(
  crawl: CrawlTargets, route: string, previewOrigin: string, targets: { links: string[]; images: string[] },
): void {
  for (const [kind, hrefs] of [['link', targets.links], ['image', targets.images]] as const) {
    for (const href of hrefs) {
      const url = previewTarget(href, previewOrigin);
      if (!url) continue;
      if (!hasSiteBase(url.pathname)) {
        crawl.failures.push(`${route}: missing base in ${href}`);
      } else if (kind === 'link') {
        if (!crawl.links.has(url.href)) crawl.links.set(url.href, { url, source: route });
      } else {
        url.hash = '';
        crawl.images.set(url.href, url);
      }
    }
  }
}

async function checkCollectedLinks(request: APIRequestContext, page: Page, crawl: CrawlTargets): Promise<void> {
  const documents = new Map<string, { status: number; html: string; ids?: Set<string> }>();
  for (const { url, source } of crawl.links.values()) {
    const documentUrl = new URL(url.href);
    documentUrl.hash = '';
    let document = documents.get(documentUrl.href);
    if (!document) {
      const response = await request.get(documentUrl.href, { maxRedirects: 0 });
      document = { status: response.status(), html: response.status() === 200 ? await response.text() : '' };
      documents.set(documentUrl.href, document);
    }
    let failure: string | undefined;
    if (document.status !== 200) {
      failure = `HTTP ${document.status}`;
    } else if (url.hash) {
      document.ids ??= await documentIds(page, document.html);
      if (!document.ids.has(decodeURIComponent(url.hash.slice(1)))) failure = 'missing fragment';
    }
    if (failure) crawl.failures.push(`${source} -> ${url.pathname}${url.search}${url.hash}: ${failure}`);
  }
}

test('fragment targets require a parsed element id, not attribute, text or comment content', async ({ page }) => {
  const has = async (html: string) => (await documentIds(page, html)).has('missing');
  expect(await has('<h2 id="missing">Heading</h2>')).toBe(true);
  expect(await has('<div title="a > b" id=missing>Text</div>')).toBe(true);
  expect(await has('<span data-id="missing">Text</span>')).toBe(false);
  expect(await has(`<div title='Example: id="missing"'>Text</div>`)).toBe(false);
  expect(await has('<!-- <h2 id="missing">Removed heading</h2> -->')).toBe(false);
  expect(await has('<h2 id="missing-heading">Heading</h2>')).toBe(false);
  expect(await has('<p>id="missing"</p>')).toBe(false);
});

test('canonical Waza URLs are crawled against the built preview, without following unrelated URLs', async ({ page, request, baseURL }) => {
  const previewOrigin = new URL('/waza/', baseURL).origin;
  const crawl: CrawlTargets = { links: new Map(), images: new Map(), failures: [] };
  collectPageTargets(crawl, '/waza/control/', previewOrigin, {
    links: [
      'https://microsoft.github.io/waza/overview/?source=docs#what-can-waza-do',
      'https://microsoft.github.io/waza/overview/#unpublished-heading',
      'https://microsoft.github.io/waza-preview/',
      'https://microsoft.github.io.example/waza/',
      `${previewOrigin}/reference/cli/`,
    ],
    images: [],
  });
  expect([...crawl.links.keys()]).toEqual([
    `${previewOrigin}/waza/overview/?source=docs#what-can-waza-do`,
    `${previewOrigin}/waza/overview/#unpublished-heading`,
  ]);
  await checkCollectedLinks(request, page, crawl);
  expect(crawl.failures).toEqual([
    `/waza/control/: missing base in ${previewOrigin}/reference/cli/`,
    '/waza/control/ -> /waza/overview/#unpublished-heading: missing fragment',
  ]);
});

test('all built internal page routes, fragments and image assets resolve under the deployed base', async ({ page, request, baseURL }) => {
  test.setTimeout(120_000);
  const previewOrigin = new URL('/waza/', baseURL).origin;
  await page.route(/^https?:/, (route) =>
    new URL(route.request().url()).origin === previewOrigin ? route.continue() : route.abort());
  const crawl: CrawlTargets = { links: new Map(), images: new Map(), failures: [] };
  const files = htmlFiles(dist);
  expect(files.length).toBeGreaterThan(0);
  for (const file of files) {
    const route = `/waza/${relative(dist, file).split(sep).join('/').replace(/index\.html$/, '')}`;
    const response = await page.goto(route);
    expect(response?.status(), route).toBe(200);
    expect(new URL(page.url()).origin, route).toBe(previewOrigin);
    const targets = await page.locator('html').evaluate((document) => ({
      links: [...document.querySelectorAll<HTMLAnchorElement>('a[href]')].map((a) => a.href),
      images: [...document.querySelectorAll<HTMLImageElement>('img[src]')].map((img) => img.src),
    }));
    collectPageTargets(crawl, route, previewOrigin, targets);
  }
  await checkCollectedLinks(request, page, crawl);
  for (const image of crawl.images.values()) {
    expect((await request.get(image.href, { maxRedirects: 0 })).status(), image.pathname).toBe(200);
  }
  console.log(`Checked ${files.length} built pages, ${crawl.links.size} distinct internal route/fragments and ${crawl.images.size} local images.`);
  expect(crawl.failures).toEqual([]);
});

test('published release article distinguishes package publication from unverified SDK evidence', async ({ page }) => {
  const response = await page.goto('/waza/releases/v0-42-1/');
  expect(response?.status()).toBe(200);
  const article = page.locator('main');
  await expect(article).toContainText(/Published [A-Z][a-z]+ \d{1,2}, 2026\./);
  await expect(article).not.toContainText(/Publication and package verification are pending|Release candidate/);
  await expect(article.getByRole('heading', { name: 'Copilot SDK v2 migration', exact: true })).toBeVisible();
  await expect(article).toContainText('is included in published v0.42.1.');
  await expect(article).toContainText('the qualified and published source frontier is tag commit 9375fbd6e56d723da9a23adc1a67a20a99ba06b0');
  await expect(article).not.toContainText('{{');
  await expect(article.getByRole('link', { name: 'source comparison', exact: true }))
    .toHaveAttribute('href', /^https:\/\/github\.com\/microsoft\/waza\/compare\/v0\.42\.0\.\.[0-9a-f]{40}$/);
  await expect(article).toContainText('A custom Copilot CLI supplied through COPILOT_CLI_PATH must speak protocol 4.');
  await expect(article).toContainText('Protocol-3 runtimes, including CLI 1.0.85, fail at startup before a session is created.');
  for (const field of [
    'billing.tokenPrices.cachePrice',
    'billing.tokenPrices.contextMax',
    'billing.tokenPrices.longContext.cachePrice',
    'billing.tokenPrices.longContext.contextMax',
  ]) {
    await expect(article).toContainText(field);
  }
  await expect(article).toContainText('cacheReadPrice and maxPromptTokens, respectively, when available. Those fields are optional too.');
  await expect(article).toContainText('For prompt graders with evidence_context, an override must identify the pinned embedded executable.');
  await expect(article).toContainText('Owned native execution rejects any nonempty COPILOT_CLI_PATH override');
  await expect(article).toContainText('same tree as its final pull request head, 675c916b1a7a6258fafed2f616f4fc5ca385c969');
  await expect(article).toContainText('Those are not the distributed release bytes.');
  await expect(article).toContainText('At publication, authenticated session create/resume and live evaluation on the final source were explicitly deferred and unverified.');
  await expect(article).toContainText('Together, these are representative authenticated scenarios on Windows amd64, macOS arm64 and containerized Linux amd64.');
  await expect(article).toContainText('They do not cover every SDK feature, provider, tool policy or integration, and authenticated behavior on the other published architectures has not been verified.');
  await expect(article).toContainText('That Linux evidence comes from a container, not a bare-metal Linux host.');
  await expect(article).toContainText('the first installed-extension run using Auto failed because the model routing service was busy');
  await expect(article.getByRole('link', { name: 'recorded for macOS arm64', exact: true }))
    .toHaveAttribute('href', 'https://github.com/microsoft/waza/issues/1117#issuecomment-7293753050');
  await expect(article.getByRole('link', { name: 'recorded for Linux amd64', exact: true }))
    .toHaveAttribute('href', 'https://github.com/microsoft/waza/issues/1117#issuecomment-7294448575');
  await expect(article.getByRole('link', { name: '#1152', exact: true }))
    .toHaveAttribute('href', 'https://github.com/microsoft/waza/issues/1152');
  await expect(article.getByRole('link', { name: 'recorded on #1117', exact: true }))
    .toHaveAttribute('href', 'https://github.com/microsoft/waza/issues/1117#issuecomment-7289971883');
  await expect(article.getByRole('link', { name: 'Additional Windows amd64 checks', exact: true }))
    .toHaveAttribute('href', 'https://github.com/microsoft/waza/issues/1117#issuecomment-7290505233');
  await expect(article.getByRole('link', { name: 'installed from the Waza registry', exact: true }))
    .toHaveAttribute('href', 'https://github.com/microsoft/waza/issues/1117#issuecomment-7290645502');
  await expect(article).toContainText('create/resume scenario through azd waza run with the bundled runtime.');
  await expect(article.getByRole('link', { name: 'published-release native smoke run 46496310126', exact: true }))
    .toHaveAttribute('href', 'https://github.com/microsoft/waza/actions/runs/46496310126');
  await expect(article).toContainText('It did not use signed-in sessions');
  const articleText = (await article.innerText()).replace(/\s+/g, ' ').toLowerCase();
  for (const claim of [
    'synthetic evaluation on windows also passed',
    'synthetic evaluation on windows. that evaluation passed',
    'synthetic windows evaluation passed',
    'remain separate and unavailable',
    'were explicitly deferred and remain unverified',
    'rather than through azd',
    'is open and may change before merge',
    'proposed copilot sdk',
    'amd64 only',
    'other platforms remain unverified',
    'stays open',
    '#1114',
    '#1120',
  ]) {
    expect(articleText).not.toContain(claim);
  }
  await expect(article.getByRole('link', { name: 'Go CI run 46322595834', exact: true }))
    .toHaveAttribute('href', 'https://github.com/microsoft/waza/actions/runs/46322595834');
  await expect(article.getByRole('link', { name: 'native-platform run 46322595806', exact: true }))
    .toHaveAttribute('href', 'https://github.com/microsoft/waza/actions/runs/46322595806');
  await expect(article).toContainText('The release run skipped native package smoke.');
  await expect(article).toContainText('succeeded as a same-source rebuild of the tagged source only; it did not test');
  await expect(article).toContainText('the published bytes.');
  await expect(article).toContainText('Release-sync PR #1137');
  await expect(article).toContainText('merged to main as c362460f6ccab008909235546a83d05454cf1ab7');
  await expect(article.getByRole('link', { name: 'run 46419725766', exact: true })).toHaveAttribute('href', 'https://github.com/microsoft/waza/actions/runs/46419725766');
  await expect(article).not.toContainText('dispatch is not a claim');
  const runLinks = article.locator('a[href*="/actions/runs/"]');
  expect(await runLinks.count()).toBeGreaterThan(0);
  for (let index = 0; index < await runLinks.count(); index++) {
    await expect(runLinks.nth(index)).toHaveAttribute('href', /^https:\/\/github\.com\/microsoft\/waza\/actions\/runs\/\d+$/);
  }
});

test('releases index and sidebar link to v0.43.0 notes and its Trends capture', async ({ page }) => {
  await page.goto('/waza/reference/releases/');
  await page.locator('main').getByRole('link', { name: 'Waza v0.43.0: repeated-trial comparisons and clearer CLI errors', exact: true }).click();
  await expect(page).toHaveURL(/\/waza\/releases\/v0-43-0\/$/);
  const sidebar = page.locator('#starlight__sidebar').getByRole('link', { name: 'Waza v0.43.0', exact: true });
  await expect(sidebar).toHaveAttribute('href', '/waza/releases/v0-43-0/');
  const migration = page.getByRole('link', { name: 'Migrate existing trace queries', exact: true });
  await expect(migration).toHaveAttribute('href', /\/guides\/otel\/#migrate-existing-trace-queries$/);
  await expect(page.getByRole('row').filter({ hasText: 'gen_ai.usage.cache_read_tokens' }))
    .toContainText('gen_ai.usage.cache_read.input_tokens');
  const trends = page.getByRole('img', { name: /^Trends dashboard/ });
  await expect(trends).toHaveAttribute('src', '/waza/images/explore/trends.png');
  await expect.poll(() => trends.evaluate((img: HTMLImageElement) => img.naturalWidth)).toBeGreaterThan(0);
  await migration.click();
  await expect(page).toHaveURL(/\/waza\/guides\/otel\/#migrate-existing-trace-queries$/);
  await expect(page.locator('#migrate-existing-trace-queries')).toBeVisible();
});

test('published v0.43.0 is current and verified historical downloads remain available', async ({ page }) => {
  await page.goto('/waza/reference/releases/');
  const main = page.locator('main');
  await expect(main.getByRole('heading', { name: 'Current published standalone release: v0.43.0', exact: true })).toBeVisible();
  await expect(main).not.toContainText('{{');
  await expect(main).toContainText('v0.42.9 Download Binaries (Historical)');
  await expect(main).toContainText('v0.42.5 Download Binaries (Historical)');
  await expect(main).toContainText('v0.42.4 Download Binaries (Historical)');
  await expect(main).toContainText('v0.42.3 Download Binaries (Historical)');
  await expect(main).toContainText('v0.42.2 Download Binaries (Historical)');
  await expect(main).toContainText('v0.42.1 Download Binaries (Historical)');
  await expect(main).toContainText('v0.42.0 Download Binaries (Historical)');
  await expect(main.getByRole('link', { name: 'standalone release', exact: true }).first())
    .toHaveAttribute('href', 'https://github.com/microsoft/waza/releases/tag/v0.43.0');
  await expect(main.getByRole('link', { name: 'checksums.txt', exact: true }).first())
    .toHaveAttribute('href', 'https://github.com/microsoft/waza/releases/download/v0.43.0/checksums.txt');
  await expect(main.locator('a[href*="/releases/download/v0.43.0/waza-"]')).toHaveCount(6);
  await expect(main.locator('a[href*="/releases/download/v0.42.9/waza-"]')).toHaveCount(6);
  await expect(main.locator('a[href*="/releases/download/v0.42.5/waza-"]')).toHaveCount(6);
  await expect(main.locator('a[href*="/releases/download/v0.42.4/waza-"]')).toHaveCount(6);
  await expect(main.locator('a[href*="/releases/download/v0.42.3/waza-"]')).toHaveCount(6);
  await expect(main.locator('a[href*="/releases/download/v0.42.2/waza-"]')).toHaveCount(6);
  await expect(main.locator('a[href*="/releases/download/v0.42.1/waza-"]')).toHaveCount(6);
  await expect(main.locator('a[href*="/releases/download/v0.42.0/waza-"]')).toHaveCount(6);
  await main.getByRole('link', { name: 'Waza v0.42.1: close the dogfood loop', exact: true }).click();
  await expect(page).toHaveURL(/\/waza\/releases\/v0-42-1\/$/);
  await expect(page.getByRole('heading', { level: 1 })).toHaveText('Waza v0.42.1: close the dogfood loop');
  await expect(page.locator('main')).toContainText(/Published [A-Z][a-z]+ \d{1,2}, 2026/);
  await expect(page.locator('#starlight__sidebar').getByRole('link', { name: 'Waza v0.42.1', exact: true })).toBeVisible();
  await page.locator('#starlight__sidebar').getByRole('link', { name: 'Waza v0.42.1', exact: true }).click();
  await expect(page).toHaveURL(/\/waza\/releases\/v0-42-1\/$/);
  await page.locator('main').getByRole('link', { name: 'release and download reference', exact: true }).click();
  await expect(page).toHaveURL(/\/waza\/reference\/releases\/$/);
  await expect(page.locator('main')).toContainText('Current published standalone release: v0.43.0');
});

test('historical v0.42.0 downloads retain their published release article', async ({ page }) => {
  await page.goto('/waza/reference/releases/');
  const main = page.locator('main');
  await expect(main).toContainText('Current published standalone release: v0.43.0');
  await main.getByRole('link', { name: 'Waza v0.42.0: verifiable production integration', exact: true }).click();
  await expect(page).toHaveURL(/\/waza\/releases\/v0-42-0\/$/);
  await expect(page.getByRole('heading', { level: 1 })).toHaveText('Waza v0.42.0: verifiable production integration');
  await expect(page.locator('main')).toContainText('Released November 21, 2026.');
  await expect(page.locator('main')).toContainText('Native sandbox provider work');
  await expect(page.locator('main')).toContainText('Managed-KMS signing is unavailable (exit 5)');
  await page.locator('main').getByRole('link', { name: 'current published standalone and azd releases', exact: true }).click();
  await expect(page).toHaveURL(/\/waza\/reference\/releases\/$/);
});

test('current downloads retain the historical v0.41.0 publication record', async ({ page }) => {
  await page.goto('/waza/reference/releases/');
  const main = page.locator('main');
  await expect(main).toContainText('Current published standalone release: v0.43.0');
  const downloads = main.locator('a[href*="/releases/download/v0.42.0/waza-"]');
  await expect(downloads).toHaveCount(6);
  await main.getByRole('link', { name: 'Waza v0.41.0: recover durable work, keep the evidence', exact: true }).click();
  await expect(page).toHaveURL(/\/waza\/releases\/v0-41-0\/$/);
  await expect(page.getByRole('heading', { level: 1 })).toHaveText('Waza v0.41.0: recover durable work, keep the evidence');
  const article = page.locator('main .sl-markdown-content');
  await expect(article).toContainText('Released November 13, 2026');
  await expect(article).not.toContainText(/pending|Draft/i);
  await expect(article).toContainText('d537bf00d4d442a1935ceba2fbc664b9ccb497b2');
  await expect(article).toContainText('0.39.1 in version.txt and extension.yaml');
  await expect(article.getByRole('link', { name: '#902 released-consumer validation', exact: true }))
    .toHaveAttribute('href', 'https://github.com/microsoft/waza/issues/902');
  await page.locator('#starlight__sidebar').getByRole('link', { name: 'Waza v0.41.0', exact: true }).click();
  await expect(page).toHaveURL(/\/waza\/releases\/v0-41-0\/$/);
  await article.getByRole('link', { name: 'release and download reference', exact: true }).click();
  await expect(page).toHaveURL(/\/waza\/reference\/releases\/$/);
});

test('beginner learning order and published release availability are visible', async ({ page }) => {
  await page.goto('/waza/');
  await expect(page.locator('main')).toContainText('New in v0.43.0');
  await expect(page.locator('main')).not.toContainText('New in v0.42.9');
  await expect(page.locator('main')).not.toContainText('building upcoming main');
  await page.goto('/waza/overview/');
  await expect(page.locator('main')).toContainText('New in v0.43.0');
  await expect(page.locator('main')).toContainText('After installing v0.43.0');
  await page.goto('/waza/quick-start/');
  const navigation = page.getByRole('navigation', { name: 'Main' });
  for (const name of ['Concepts and Learning Path', 'Project Configuration', 'Statistical Fields']) {
    await expect(navigation.getByRole('link', { name, exact: true })).toBeVisible();
  }
  await expect(page.locator('main')).toContainText('Published standalone v0.43.0');
  await expect(page.locator('main')).toContainText('Go 1.27.5+');
  await expect(page.locator('main')).toContainText('no source build is required');
  await expect(page.locator('main')).toContainText('If you prefer to build from source');
  await expect(page.locator('main')).toContainText('expect exit 1');
  await page.goto('/waza/getting-started/');
  const text = await page.locator('main').innerText();
  expect(text).toContain('standalone stable is v0.43.0');
  const realRun = text.indexOf('waza run evals/inventory/eval.yaml');
  for (const prerequisite of ['Authenticate before real execution', 'Before running', 'restore']) {
    expect(text.indexOf(prerequisite)).toBeGreaterThanOrEqual(0);
    expect(text.indexOf(prerequisite)).toBeLessThan(realRun);
  }
  await expect(page.locator('main')).toContainText('if [ ! -f evals/inventory/eval.yaml ]; then');
  await expect(page.locator('main')).toContainText('not a provider spending cap');
  expect(readFileSync(join(dist, 'concepts/index.html'), 'utf8')).toContain('A graded result is not release authority');
});

for (const viewport of [{ width: 1280, height: 900 }, { width: 390, height: 844 }]) {
  test(`compact homepage links to the release story at ${viewport.width}px`, async ({ page }) => {
    await page.setViewportSize(viewport);
    await page.goto('/waza/');
    const main = page.locator('main');
    await expect(main.locator('.starlight-aside')).toHaveCount(0);
    const announcement = main.getByRole('link', { name: 'Release article', exact: true });
    await expect(announcement).toHaveAttribute('href', '/waza/releases/v0-43-0/');
    await expect(announcement).toBeInViewport();
    await expect(main.getByRole('link', { name: 'Explore what you can do', exact: true })).toBeInViewport();
    const paragraph = announcement.locator('..');
    expect(await paragraph.evaluate((element) => element.getBoundingClientRect().height)).toBeLessThan(150);
    await expect(main).toContainText('A mock pass proves harness wiring, not agent quality');
    await expect(main).toContainText('authentication, permissions and possible-cost prerequisites');
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true);
    if (process.env.WAZA_REFRESH_DOCS_MEDIA === '1') {
      await page.screenshot({ path: join(screenshotDir, `site-v040-home-${viewport.width}.png`), fullPage: true });
    }

    await announcement.click();
    await expect(page).toHaveURL(/\/waza\/releases\/v0-43-0\/$/);
    await expect(page.getByRole('heading', { level: 1 })).toHaveText('Waza v0.43.0: repeated-trial comparisons and clearer CLI errors');
    await expect(page.locator('main')).toContainText('Compare the same tasks across repeated trials');

    await page.goto('/waza/releases/v0-42-5/');
    await expect(page.getByRole('heading', { level: 1 })).toHaveText('Waza v0.42.5: validate spec compatibility strings');
    await expect(page.locator('main')).toContainText('Fixed in this release');
    await expect(page.locator('main')).toContainText('Waza v0.42.5 is a historical standalone release');

    await page.goto('/waza/releases/v0-42-2/');
    await expect(page.getByRole('heading', { level: 1 })).toHaveText('Waza v0.42.2: responder, trace and partial-grade fixes');
    await expect(page.locator('main')).toContainText('restricts adaptive responder sessions');
    await expect(page.locator('main')).toContainText('It does not establish the root cause');

    await page.goto('/waza/releases/v0-42-1/');
    await expect(page.getByRole('heading', { level: 1 })).toHaveText('Waza v0.42.1: close the dogfood loop');
    await expect(page.locator('main')).toContainText('must speak protocol 4');
    await expect(page.locator('main')).toContainText('were explicitly deferred and unverified');
    await expect(page.locator('main')).toContainText('representative authenticated scenarios on Windows amd64, macOS arm64 and containerized Linux amd64');

    await page.goto('/waza/releases/v0-41-0/');
    await expect(page).toHaveURL(/\/waza\/releases\/v0-41-0\/$/);
    await expect(page.getByRole('heading', { level: 1 })).toHaveText('Waza v0.41.0: recover durable work, keep the evidence');
    for (const text of [
      'Released November 13, 2026',
      'waza runner submit',
      'waza runner checkpoint availability',
      'observation: "unobserved"',
      'byte-identical, order-independent',
      'waza optimize run',
      'user_input_requests',
    ]) await expect(page.locator('main')).toContainText(text);

    await page.goto('/waza/releases/v0-40-0/');
    await expect(page.getByRole('heading', { level: 1 })).toHaveText('Waza v0.40.0: run exactly the work you declared');
    for (const text of [
      'Released November 4, 2026',
      'selectors, not loop counts',
      'input-derived identities, not execution attestations',
      'tools and skills disabled',
      '200 even when execution fails',
      'Linux AMD64',
      'not live-provider reliability',
      'WAZA_GRADING_CONTEXT',
      'from the first repetition in saved order',
      'whole-task/suite interoperability and full evidence/provenance round trips remain unsupported',
      'not included in the published v0.40.0 artifacts',
      'main-only and unreleased',
      'Those main changes have not been republished as v0.40.0',
    ]) await expect(page.locator('main')).toContainText(text);
    const outcomes = page.getByRole('list', { name: 'Runner terminal outcomes', exact: true }).getByRole('listitem');
    await expect(outcomes).toHaveCount(7);
    for (const [index, [outcome, meaning]] of [
      ['success', 'All admitted checks passed in a complete observed attempt.'],
      ['evaluation_failure', 'At least one observed check failed.'],
      ['infrastructure_failure', 'Startup, execution, cleanup or output failed.'],
      ['cancelled', 'Cancellation was observed.'],
      ['timeout', 'An applicable deadline expired.'],
      ['unsupported_capability', 'Required runner version or capability is unavailable.'],
      ['invalid_input', 'The request or selected input is invalid.'],
    ].entries()) {
      const item = outcomes.nth(index);
      await expect(item).toHaveText(`${outcome} (exit ${index}): ${meaning}`);
      await item.scrollIntoViewIfNeeded();
      await expect(item.locator('strong')).toBeInViewport();
    }
    const clippedOutcomes = () => outcomes.evaluateAll((items) => items.flatMap((item, index) => {
      const walker = document.createTreeWalker(item, NodeFilter.SHOW_TEXT);
      for (let node = walker.nextNode(); node; node = walker.nextNode()) {
        if (!node.textContent?.trim()) continue;
        const range = document.createRange();
        range.selectNodeContents(node);
        for (const rect of range.getClientRects()) {
          if (rect.left < -1 || rect.right > window.innerWidth + 1) return [index];
          for (let parent = node.parentElement; parent; parent = parent.parentElement) {
            if (!/^(auto|scroll|hidden|clip)$/.test(getComputedStyle(parent).overflowX)) continue;
            const bounds = parent.getBoundingClientRect();
            const left = bounds.left + parent.clientLeft;
            if (rect.left < left - 1 || rect.right > left + parent.clientWidth + 1) return [index];
          }
        }
      }
      return [];
    }));
    expect(await clippedOutcomes(), 'every outcome label and description fits without horizontal scrolling').toEqual([]);
    if (viewport.width === 390) {
      const original = await outcomes.first().evaluate((item) => {
        const saved = { html: item.innerHTML, style: item.getAttribute('style') };
        item.setAttribute('style', 'width: 120px; overflow-x: auto');
        const wide = document.createElement('div');
        wide.style.cssText = 'width: 220px; white-space: normal';
        while (item.firstChild) wide.appendChild(item.firstChild);
        item.appendChild(wide);
        return saved;
      });
      try {
        expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true);
        const injected = await outcomes.first().evaluate((item) => {
          const walker = document.createTreeWalker(item, NodeFilter.SHOW_TEXT);
          const rects: { left: number; right: number }[] = [];
          for (let node = walker.nextNode(); node; node = walker.nextNode()) {
            if (!node.textContent?.trim()) continue;
            const range = document.createRange();
            range.selectNodeContents(node);
            rects.push(...Array.from(range.getClientRects(), (rect) => ({ left: rect.left, right: rect.right })));
          }
          const bounds = item.getBoundingClientRect();
          return {
            rects,
            viewportWidth: window.innerWidth,
            clipLeft: bounds.left + item.clientLeft,
            clipRight: bounds.left + item.clientLeft + item.clientWidth,
          };
        });
        expect(injected.rects.length).toBeGreaterThan(0);
        expect(injected.rects.every((rect) => rect.left >= 0 && rect.right <= injected.viewportWidth),
          'negative-control text fits the viewport without using the viewport-overflow branch').toBe(true);
        expect(injected.rects.some((rect) => rect.left < injected.clipLeft - 1 || rect.right > injected.clipRight + 1),
          'negative-control text is clipped only by its narrower overflow ancestor').toBe(true);
        expect(await clippedOutcomes(), 'detect text hidden inside a horizontal scroll container').toContain(0);
      } finally {
        await outcomes.first().evaluate((item, saved) => {
          item.innerHTML = saved.html;
          if (saved.style === null) item.removeAttribute('style');
          else item.setAttribute('style', saved.style);
        }, original);
      }
      expect(await clippedOutcomes(), 'restored production outcomes fit after the negative control').toEqual([]);
    }
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true);
    if (process.env.WAZA_REFRESH_DOCS_MEDIA === '1') {
      await page.screenshot({ path: join(screenshotDir, `site-v040-article-${viewport.width}.png`), fullPage: true });
    }
    await page.locator('main').getByRole('link', { name: 'runner contract', exact: true }).click();
    await expect(page).toHaveURL(/\/waza\/guides\/runner-contract\/$/);
    await expect(page.getByRole('heading', { level: 1 })).toHaveText('Runner contract and capability negotiation');

    await page.goto('/waza/reference/releases/');
    await page.locator('main').getByRole('link', { name: 'Waza v0.40.1: make release workflows match their contracts', exact: true }).click();
    await expect(page).toHaveURL(/\/waza\/releases\/v0-40-1\/$/);
    if (viewport.width < 600) await page.locator('.sl-menu-button').click();
    const navigation = page.getByRole('navigation', { name: 'Main', exact: true });
    for (const name of ['Waza v0.40.1', 'Waza v0.40.0', 'Waza v0.39.0', 'Introducing Dashboard Lab']) {
      await expect(navigation.getByRole('link', { name, exact: true })).toBeVisible();
    }
    await navigation.getByRole('link', { name: 'Overview & downloads', exact: true }).click();
    await expect(page).toHaveURL(/\/waza\/reference\/releases\/$/);
    if (viewport.width < 600) await page.locator('.sl-menu-button').click();
    await page.getByRole('navigation', { name: 'Main', exact: true }).getByRole('link', { name: 'Waza v0.40.1', exact: true }).click();
    await expect(page).toHaveURL(/\/waza\/releases\/v0-40-1\/$/);
  });
}
