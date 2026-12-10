import assert from 'node:assert/strict';
import { readFileSync, readdirSync } from 'node:fs';
import { resolve } from 'node:path';
import { fileURLToPath } from 'node:url';
import test from 'node:test';
import {
  documentationBaseUrl,
  normalizeCorpusMarkdown,
  resolveDocumentationHref,
  resolveSiteSettings,
} from '../scripts/llms-links.mjs';

const dist = fileURLToPath(new URL('../dist/', import.meta.url));
const readOutput = (name) => readFileSync(resolve(dist, name), 'utf8');
const settings = resolveSiteSettings();
const docsBase = documentationBaseUrl(settings);

test('llms entry points contain current Waza docs and base-aware links', () => {
  const index = readOutput('llms.txt');
  const full = readOutput('llms-full.txt');

  assert.match(index, /^# Waza\s/m);
  assert.ok(index.includes(`[Complete documentation](${new URL('llms-full.txt', docsBase).href})`));
  assert.deepEqual(
    readdirSync(dist).filter((name) => name.startsWith('llms')).sort(),
    ['llms-full.txt', 'llms.txt'],
  );
  assert.match(full, /# Waza Overview/);
  assert.match(full, /AI agents and documentation/);
  assert.match(full, /```bash\nwaza init my-eval-suite --no-skill\n/);
  assert.match(full, /^\| Phase\s+\| Capability\s+\|/m);

  for (const [, target] of full.matchAll(/\]\(([^)\s]+)\)/g)) {
    assert.doesNotMatch(
      target,
      /^(?:\.\.?\/|#|\/)/,
      `link lost its originating page context: ${target}`,
    );
  }
});

test('llms full output preserves representative originating page URLs', () => {
  const full = readOutput('llms-full.txt');
  const expected = (path) => new URL(path, docsBase).href;

  assert.ok(full.includes(`](${expected('getting-started/#step-4-write-evaluation-tasks')})`));
  assert.ok(full.includes(`](${expected('quick-start/')})`));
  assert.ok(full.includes(`](${expected('reference/cli/')})`));
  assert.ok(full.includes(`](${expected('overview/#what-can-waza-do')})`));
  assert.ok(full.includes('](https://github.com/microsoft/waza)'));
});

test('documentation link transform uses the effective site and base', () => {
  const sourcePage = new URL('overview/', docsBase);
  const cases = [
    ['../getting-started/#step-4-write-evaluation-tasks', new URL('getting-started/#step-4-write-evaluation-tasks', docsBase).href],
    ['/waza/quick-start/', new URL('quick-start/', docsBase).href],
    ['/reference/cli/', new URL('reference/cli/', docsBase).href],
    ['#what-can-waza-do', new URL('#what-can-waza-do', sourcePage).href],
  ];

  for (const [href, expected] of cases) {
    assert.equal(resolveDocumentationHref(href, sourcePage, settings), expected);
  }
  assert.equal(
    resolveDocumentationHref('https://github.com/microsoft/waza', sourcePage, settings),
    'https://github.com/microsoft/waza',
  );
  assert.equal(
    resolveDocumentationHref('mailto:docs@example.com', sourcePage, settings),
    'mailto:docs@example.com',
  );
});

test('corpus markdown normalization retains the originating page for every entry', async () => {
  const sourcePage = new URL('overview/', docsBase);
  const markdown = [
    '[Relative](../getting-started/#step-4-write-evaluation-tasks)',
    '[Root](/waza/reference/cli/)',
    '[Fragment](#what-can-waza-do)',
    '![Diagram](../images/diagram.png)',
    '[External](https://github.com/microsoft/waza)',
    '[Mail](mailto:docs@example.com)',
  ].join('\n\n');

  const normalized = await normalizeCorpusMarkdown(markdown, sourcePage, settings);
  const expected = (path) => new URL(path, docsBase).href;
  assert.ok(normalized.includes(`[Relative](${expected('getting-started/#step-4-write-evaluation-tasks')})`));
  assert.ok(normalized.includes(`[Root](${expected('reference/cli/')})`));
  assert.ok(normalized.includes(`[Fragment](${new URL('#what-can-waza-do', sourcePage).href})`));
  assert.ok(normalized.includes(`![Diagram](${expected('images/diagram.png')})`));
  assert.ok(normalized.includes('[External](https://github.com/microsoft/waza)'));
  assert.ok(normalized.includes('[Mail](mailto:docs@example.com)'));
});

test('corpus markdown normalization preserves checklist syntax', async () => {
  const sourcePage = new URL('guides/execution-provenance/', docsBase);
  const markdown = ['- [ ] Keyless prerequisites', '- [x] Existing Azure credentials'].join('\n');

  const normalized = await normalizeCorpusMarkdown(markdown, sourcePage, settings);
  assert.match(normalized, /^[*-] \[ \] Keyless prerequisites$/m);
  assert.match(normalized, /^[*-] \[x\] Existing Azure credentials$/m);
});

test('llms generation leaves published HTML destinations unchanged', () => {
  const overview = readOutput('overview/index.html');
  assert.match(overview, /href="\/waza\/quick-start\/"/);
  assert.match(overview, /href="\.\.\/getting-started\/#step-4-write-evaluation-tasks"/);
  assert.match(overview, /class="sl-anchor-link" href="#what-can-waza-do"/);
});

test('link normalization covers default and preview bases', () => {
  for (const [rawBase, expectedBasePath] of [
    ['/waza', '/waza/'],
    ['/preview-waza', '/preview-waza/'],
  ]) {
    const testSettings = resolveSiteSettings({ ASTRO_BASE: rawBase });
    const page = new URL(`overview/`, documentationBaseUrl(testSettings));
    assert.equal(
      resolveDocumentationHref('/waza/reference/cli/', page, testSettings),
      `https://microsoft.github.io${expectedBasePath}reference/cli/`,
    );
  }
});
