import { expect, test, type Page } from '@playwright/test';

const DECK = '/waza/talk/';
const SLIDE_IDS = [
  'title',
  'one-chat',
  'targets',
  'scaffold',
  'eval-yaml',
  'pipeline',
  'executors',
  'grader-kinds',
  'grader',
  'evidence',
  'baseline',
  'dashboard',
  'check',
  'preflight',
  'spec-verify',
  'ci-gate',
  'release-0-42-5',
  'get-started',
];
const BAND_HEADERS = ['why-evals', 'author', 'run', 'grade', 'compare-and-evidence', 'ci-and-readiness', 'release'];

type DeckWindow = Window & {
  CracktroDeck: {
    release: { repo: string; tag: string } | null;
    reducedMotion(): boolean;
    deck(): {
      list(): { id: string; header: boolean }[];
      state(): { id: string; index: number; steps: [number, number] };
      whenSettled(options?: { timeout?: number }): Promise<unknown>;
      go(index: number, options?: { restart?: boolean }): void;
      motion(on?: boolean): boolean;
    };
  };
  __audioContexts: number;
};

async function openDeck(page: Page, hash = '') {
  await page.addInitScript(() => {
    const w = window as unknown as DeckWindow & { AudioContext: typeof AudioContext };
    w.__audioContexts = 0;
    const Native = w.AudioContext;
    w.AudioContext = class extends Native {
      constructor(...args: ConstructorParameters<typeof AudioContext>) {
        super(...args);
        w.__audioContexts += 1;
      }
    };
  });
  await page.goto(`${DECK}${hash}`);
  await page.waitForFunction(() => Boolean((window as unknown as DeckWindow).CracktroDeck?.deck()));
  await settle(page);
}

const settle = (page: Page) =>
  page.evaluate(() => (window as unknown as DeckWindow).CracktroDeck.deck().whenSettled({ timeout: 10000 }));

const instant = async (page: Page, selector: string) => {
  const seconds = await page.locator(selector).first().evaluate((el) =>
    Math.max(...getComputedStyle(el).transitionDuration.split(',').map((d) => parseFloat(d))));
  expect(seconds).toBeLessThan(0.01);
};

const state = (page: Page) => page.evaluate(() => (window as unknown as DeckWindow).CracktroDeck.deck().state());

test('the talk loads from the /waza base with the pinned engine and no external requests', async ({ page }) => {
  const problems: string[] = [];
  page.on('console', (message) => message.type() === 'error' && problems.push(message.text()));
  page.on('pageerror', (error) => problems.push(error.message));
  page.on('request', (request) => {
    const url = new URL(request.url());
    if (url.host !== 'localhost:4321' || !url.pathname.startsWith(DECK)) problems.push(`unexpected request ${request.url()}`);
  });
  page.on('response', (response) => response.status() >= 400 && problems.push(`${response.status()} ${response.url()}`));

  await openDeck(page);
  const deck = await page.evaluate(() => {
    const api = (window as unknown as DeckWindow).CracktroDeck;
    return {
      release: api.release,
      ids: api.deck().list().filter((slide) => !slide.header).map((slide) => slide.id),
      headers: api.deck().list().filter((slide) => slide.header).map((slide) => slide.id),
    };
  });
  expect(deck.release).toEqual({ repo: 'githubnext/cracktro', tag: 'v0.2.0' });
  expect(deck.ids).toEqual(SLIDE_IDS);
  expect(deck.headers).toEqual(BAND_HEADERS);
  expect(problems).toEqual([]);
});

test('the dashboard screenshot loads from the deck folder', async ({ page }) => {
  await openDeck(page, '#dashboard');
  const shot = page.locator('section.slide img[src="assets/dashboard-compare.png"]');
  await expect(shot).toHaveAttribute('alt', /documentation fixture data/);
  expect(await shot.evaluate((img: HTMLImageElement) => img.complete && img.naturalWidth)).toBe(1280);
});

test('scaffolding and finale recipes use the generated project paths in both views', async ({ page }) => {
  await openDeck(page, '#scaffold');
  await expect(page.locator('section.slide.active .wz-cmd').nth(1)).toContainText(
    'waza new skill my-skill --output-dir my-project',
  );
  await openDeck(page, '#get-started');
  const commands = page.locator('section.slide.active .wz-cmd');
  await expect(commands.nth(0)).toContainText('waza init my-project --no-skill && cd my-project');
  await expect(commands.nth(1)).toContainText('config.executor: mock in evals/my-skill/eval.yaml');
  await expect(commands.nth(2)).toContainText('waza run evals/my-skill/eval.yaml --engine mock');
  await expect(commands.nth(3)).toContainText('waza preflight evals/my-skill/eval.yaml --strict');
  await openDeck(page, '#spec-verify');
  await expect(page.locator('section.slide.active .wz-cmd')).toHaveText(
    'waza spec verify skills/my-skill evals/my-skill/eval.yaml --fail --format github-actions',
  );
  const footerFits = () => page.locator('section.slide.active .wz-foot').evaluate((el) => {
    const slide = el.closest('section')!.getBoundingClientRect();
    return el.scrollWidth <= el.clientWidth && Array.from(el.children).every((child) => {
      const bounds = child.getBoundingClientRect();
      return bounds.left >= slide.left && bounds.right <= slide.right;
    });
  });
  expect(await footerFits()).toBe(true);
  const noWrap = await page.addStyleTag({ content: '.wz-map .wz-cmd { white-space: nowrap !important; }' });
  expect(await footerFits()).toBe(false);
  await noWrap.evaluate((el) => el.remove());
  expect(await footerFits()).toBe(true);

  const reading = page.getByRole('main', { name: 'Low vision reading view' });
  await page.goto(`${DECK}?view=reading&slide=scaffold`);
  await expect(reading).toContainText('waza new skill my-skill --output-dir my-project');
  await page.goto(`${DECK}?view=reading&slide=get-started`);
  await expect(reading).toContainText('waza init my-project --no-skill && cd my-project');
  await expect(reading).toContainText('set config.executor: mock in evals/my-skill/eval.yaml');
  await expect(reading).toContainText('waza run evals/my-skill/eval.yaml --engine mock');
  await expect(reading).toContainText('waza preflight evals/my-skill/eval.yaml --strict');
  await page.goto(`${DECK}?view=reading&slide=spec-verify`);
  await expect(reading).toContainText(
    'waza spec verify skills/my-skill evals/my-skill/eval.yaml --fail --format github-actions',
  );
});

test('keyboard steps run each scene before Alt+Right skips to the next slide', async ({ page }) => {
  await openDeck(page, '#pipeline');
  expect(await state(page)).toMatchObject({ id: 'pipeline', steps: [0, 4] });
  const packet = page.locator('section.wz-pipe .packet');
  const before = await packet.boundingBox();

  await page.keyboard.press('ArrowRight');
  await settle(page);
  expect(await state(page)).toMatchObject({ id: 'pipeline', steps: [1, 4] });
  const after = await packet.boundingBox();
  expect(after!.x).toBeGreaterThan(before!.x + 50);
  await expect(page.locator('section.wz-pipe .wz-why')).toContainText('fresh copied workspace');

  await page.keyboard.press('Alt+ArrowRight');
  await settle(page);
  expect(await state(page)).toMatchObject({ id: 'executors', steps: [0, 3] });

  await openDeck(page, '#grader');
  expect(await state(page)).toMatchObject({ id: 'grader', steps: [0, 5] });

  const gate = page.locator('section.wz-g .wz-gate');
  await expect(gate).toHaveCSS('opacity', '0');
  for (let step = 1; step <= 5; step += 1) {
    await page.keyboard.press('ArrowRight');
    await settle(page);
  }
  expect(await state(page)).toMatchObject({ id: 'grader', steps: [5, 5] });
  await expect(gate).toHaveCSS('opacity', '1');
  await expect(gate).toContainText('Task failed');
});

test('pointer controls reveal and rewind builds on every stepped slide', async ({ page }) => {
  await page.emulateMedia({ reducedMotion: 'reduce' });
  await openDeck(page);
  const next = page.getByRole('button', { name: 'Next step', exact: true });
  const previous = page.getByRole('button', { name: 'Previous step', exact: true });
  await expect(next).toBeHidden();
  for (const id of SLIDE_IDS.filter((id) => id !== 'title')) {
    await page.evaluate((id) => {
      const deck = (window as unknown as DeckWindow).CracktroDeck.deck();
      deck.go(deck.list().findIndex((slide) => slide.id === id), { restart: true });
    }, id);
    await settle(page);
    const { steps: [, total] } = await state(page);
    expect(total).toBeGreaterThan(0);
    await expect(previous).toBeDisabled();
    await expect(next).toBeVisible();
    await next.click();
    await settle(page);
    expect(await state(page)).toMatchObject({ id, steps: [1, total] });
    await previous.click();
    await settle(page);
    expect(await state(page)).toMatchObject({ id, steps: [0, total] });
  }
});

test('sound stays off until the viewer turns it on', async ({ page }) => {
  await openDeck(page, '#grader');
  for (let step = 1; step <= 5; step += 1) {
    await page.keyboard.press('ArrowRight');
    await settle(page);
  }
  expect(await page.evaluate(() => (window as unknown as DeckWindow).__audioContexts)).toBe(0);

  await page.keyboard.press('m');
  await page.keyboard.press('Alt+ArrowRight');
  await settle(page);
  await page.keyboard.press('ArrowRight');
  await settle(page);
  expect(await page.evaluate(() => (window as unknown as DeckWindow).__audioContexts)).toBeGreaterThan(0);
});

test('reduced motion stills scene transitions, from the OS setting or the Q key', async ({ page }) => {
  await page.emulateMedia({ reducedMotion: 'reduce' });
  await openDeck(page, '#pipeline');
  expect(await page.evaluate(() => (window as unknown as DeckWindow).CracktroDeck.reducedMotion())).toBe(true);
  await instant(page, 'section.wz-pipe .packet');

  await page.emulateMedia({ reducedMotion: 'no-preference' });
  await openDeck(page, '#evidence');
  expect(await page.evaluate(() => (window as unknown as DeckWindow).CracktroDeck.reducedMotion())).toBe(false);
  const bar = page.locator('.wz-cmp .bar').first();
  expect(parseFloat(await bar.evaluate((el) => getComputedStyle(el).transitionDuration))).toBeGreaterThan(0.5);
  await page.keyboard.press('q');
  expect(await page.evaluate(() => (window as unknown as DeckWindow).CracktroDeck.reducedMotion())).toBe(true);
  await instant(page, '.wz-cmp .bar');
});

test('illustrative values are labelled on stage and in the reading view', async ({ page }) => {
  const tag = (heading: string) =>
    page.locator('section.slide', { has: page.getByRole('heading', { name: heading, exact: true }) }).locator('.wz-tag');

  await openDeck(page, '#pipeline');
  await expect(page.getByRole('heading', { name: 'One run, five hand-offs', exact: true })).toBeVisible();
  await expect(tag('One run, five hand-offs')).toHaveCount(0);
  for (const [hash, heading] of [
    ['#one-chat', 'One good chat is one sample'],
    ['#grader', 'A 0.90 score can still fail'],
    ['#evidence', 'Compare runs, not impressions'],
    ['#dashboard', 'The dashboard reads saved results'],
    ['#spec-verify', 'Every promise in SKILL.md needs a task'],
  ]) {
    await openDeck(page, hash);
    await expect(tag(heading)).toHaveText('Illustrative values · not measured');
  }

  const reading = page.getByRole('main', { name: 'Low vision reading view' });
  await page.goto(`${DECK}?view=reading&slide=grader`);
  await expect(reading.getByText('Illustrative grader results for one trial')).toBeVisible();
  await expect(reading.getByText(/^Composite \(illustrative\): .* = 0\.90\. Task verdict: failed/)).toBeVisible();
  await page.goto(`${DECK}?view=reading&slide=evidence`);
  await expect(reading.getByText('Illustrative per-task scores (not measured)')).toBeVisible();
});