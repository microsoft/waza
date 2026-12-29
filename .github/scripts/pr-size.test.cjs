'use strict';

const assert = require('node:assert/strict');
const test = require('node:test');
const { LIMIT, bodyMarker, check, countChangedLines, evaluate, excludedPath } = require('./pr-size.cjs');

const file = (filename, additions, deletions = 0, extra = {}) => ({ filename, additions, deletions, ...extra });

test('excludes generated, lockfile and fixture data but not ordinary sources', () => {
  for (const path of ['.github/workflows/waza-planner.lock.yml', 'web/package-lock.json', 'go.sum', 'site/pnpm-lock.yaml',
    'web/dist/index.html', 'internal/harbor/testdata/out.json', 'web/e2e/fixtures/run.json', 'cmd/waza/report.golden',
    'internal/x/golden/a.txt']) {
    assert.equal(excludedPath(path), true, path);
  }
  for (const path of ['.github/workflows/waza-planner.md', 'cmd/waza/main.go', 'web/src/dist.ts', 'internal/testdata.go',
    'docs/fixtures.md', 'go.mod', 'web/package.json', 'web/e2e/fixtures/mock-data.ts', '.github/scripts/testdata/probe/main.go',
    'web/e2e/fixtures/aggregate-harness.html', 'examples/code-explainer/fixtures/user_orders.sql', 'x/testdata/style.css']) {
    assert.equal(excludedPath(path), false, path);
  }
});

test('counts additions plus deletions and keeps code renamed into fixtures', () => {
  const files = [file('a.go', 100, 50), file('go.sum', 900, 900), file('internal/x/testdata/new.json', 30, 0, { previous_filename: 'internal/x/real.go' })];
  assert.deepEqual(countChangedLines(files), { counted: 180, skipped: 1800 });
});

test('the limit is inclusive and a larger PR without a marker fails with guidance', () => {
  assert.equal(evaluate({ files: [file('a.go', LIMIT)], body: '' }).ok, true);
  const over = evaluate({ files: [file('a.go', LIMIT, 1), file('package-lock.json', 5000)], body: 'Summary' });
  assert.equal(over.ok, false);
  assert.equal(over.counted, LIMIT + 1);
  assert.match(over.message, /401 changed lines counted \(5000 excluded/);
  assert.match(over.message, /stack: N\/M/);
});

test('stack and size:large markers admit larger PRs; near misses and hidden markers do not', () => {
  const files = [file('a.go', 1000)];
  assert.deepEqual(bodyMarker('Summary\r\nstack: 2/3\r\n'), { kind: 'stack', layer: 2, total: 3 });
  assert.equal(evaluate({ files, body: 'stack: 1/2' }).ok, true);
  assert.equal(evaluate({ files, body: 'size:large: generated migration of every fixture reader' }).ok, true);
  for (const body of ['stack: 3/2', 'stack: 0/2', 'stack: 1/1', 'stack: 1/2 later', 'see stack: 1/2', 'size:large',
    'size:large: too short', 'size:larger: this is not the marker at all', '<!-- stack: 1/2 -->',
    '```\nstack: 1/2\n```', '~~~md\nsize:large: example justification text\n~~~']) {
    assert.equal(evaluate({ files, body }).ok, false, body);
  }
  assert.equal(evaluate({ files, body: '```\nexample\n```\nstack: 1/2' }).ok, true);
  assert.equal(evaluate({ files, body: '```html\n<!--\n```\nstack: 1/2' }).ok, true);
  assert.equal(evaluate({ files, body: '<!--\n```\n-->\nstack: 1/2' }).ok, true);
  assert.equal(evaluate({ files, body: '<!--\n```\nstack: 1/2\n-->' }).ok, false);
  assert.equal(evaluate({ files, body: 'a <!-- x --> b\nstack: 1/2' }).ok, true);
  assert.equal(evaluate({ files, body: 'stack: 1/2 <!-- trailing text is not a whole-line marker -->' }).ok, false);
  assert.equal(evaluate({ files, body: '`example`stack: 1/2' }).ok, false);
  assert.equal(bodyMarker('size:large: regenerates `schema.graphql` consumers')?.reason, 'regenerates `schema.graphql` consumers');
  assert.deepEqual(bodyMarker('stack: 3/2\nstack: 1/2'), { kind: 'stack', layer: 1, total: 2 });
  assert.equal(bodyMarker('size:large too short\nsize:large: long enough reason here')?.reason, 'long enough reason here');
  assert.equal(bodyMarker('    stack: 1/2'), null);
  assert.deepEqual(bodyMarker('   stack: 1/2'), { kind: 'stack', layer: 1, total: 2 });
  assert.match(evaluate({ files: [file('a.go', 1)], body: 'stack: 1/2' }).message, /Marker: stack 1\/2\./);
  for (const body of ['Markers inside `<!--` comments are ignored.\nstack: 1/2', 'Use ``a `<!--` b`` here.\nstack: 1/2',
    '    <!-- indented code\nstack: 1/2', '```go``` inline\nstack: 1/2', '<!-- ` --> `\nstack: 1/2',
    '<!-- a\nb --> see `<!--` here\nstack: 1/2', '  <!-- one line -->\nstack: 1/2']) {
    assert.deepEqual(bodyMarker(body), { kind: 'stack', layer: 1, total: 2 }, body);
  }
  assert.equal(bodyMarker('`stack: 1/2`'), null);
  const template = require('node:fs').readFileSync(require('node:path').join(__dirname, '..', 'PULL_REQUEST_TEMPLATE.md'), 'utf8');
  assert.match(template, /stack: N\/M/);
  assert.equal(bodyMarker(template.replace('stack: N/M', 'stack: 1/2')), null);
  assert.deepEqual(bodyMarker(`${template}\nstack: 1/2`), { kind: 'stack', layer: 1, total: 2 });
});

test('an incomplete file list fails closed', () => {
  const result = evaluate({ files: [file('a.go', 1)], body: '', expectedFiles: 2 });
  assert.equal(result.ok, false);
  assert.match(result.message, /listed 1 of 2/);
});

test('check pages every file and reports failure through the job status', async () => {
  const calls = [];
  const summary = { addHeading() { return this; }, addRaw() { return this; }, async write() {} };
  const statuses = [];
  const core = { summary, notice: m => statuses.push(['notice', m]), setFailed: m => statuses.push(['failed', m]) };
  const github = {
    rest: { pulls: { listFiles: 'listFiles' } },
    paginate: async (route, params) => {
      calls.push([route, params]);
      return [file('a.go', 300), file('b.go', 200)];
    },
  };
  const context = { repo: { owner: 'microsoft', repo: 'waza' }, payload: { pull_request: { number: 9, body: 'x', changed_files: 2 } } };
  const result = await check({ github, context, core });
  assert.deepEqual(calls, [['listFiles', { owner: 'microsoft', repo: 'waza', pull_number: 9, per_page: 100 }]]);
  assert.equal(result.ok, false);
  assert.equal(statuses[0][0], 'failed');
  await assert.rejects(check({ github, context: { ...context, payload: {} }, core }), /pull_request event/);
});

test('check reads the live PR body when the payload body is stale and falls back on read error', async () => {
  const makeCore = () => {
    const statuses = [];
    const warnings = [];
    const rawSummaries = [];
    const summary = {
      addHeading() { return this; },
      addRaw(text) { rawSummaries.push(text); return this; },
      async write() {},
    };
    return {
      statuses,
      warnings,
      rawSummaries,
      core: {
        summary,
        notice: m => statuses.push(['notice', m]),
        warning: m => warnings.push(m),
        setFailed: m => statuses.push(['failed', m]),
      },
    };
  };
  const context = {
    repo: { owner: 'microsoft', repo: 'waza' },
    payload: { pull_request: { number: 1714, body: 'stale body without marker', changed_files: 2 } },
  };
  const getCalls = [];
  const liveGithub = {
    rest: {
      pulls: {
        get: async params => {
          getCalls.push(params);
          return { data: { body: 'Updated body\n\nsize:large: generated fixture update across packages', changed_files: 2 } };
        },
        listFiles: 'listFiles',
      },
    },
    paginate: async () => [file('a.go', 300), file('b.go', 200)],
  };
  const liveRun = makeCore();
  const liveResult = await check({ github: liveGithub, context, core: liveRun.core });
  assert.deepEqual(getCalls, [{ owner: 'microsoft', repo: 'waza', pull_number: 1714 }]);
  assert.equal(liveResult.ok, true);
  assert.equal(liveResult.marker?.kind, 'size:large');
  assert.equal(liveRun.statuses[0][0], 'notice');
  assert.deepEqual(liveRun.warnings, []);

  const liveCountGithub = {
    rest: {
      pulls: {
        get: async () => ({ data: { body: 'Updated body without marker', changed_files: 1 } }),
        listFiles: 'listFiles',
      },
    },
    paginate: async () => [file('a.go', 400)],
  };
  const liveCountRun = makeCore();
  const liveCountResult = await check({ github: liveCountGithub, context, core: liveCountRun.core });
  assert.equal(liveCountResult.ok, true, liveCountResult.message);

  const fallbackGithub = {
    rest: {
      pulls: {
        get: async () => { throw new Error('transient API failure'); },
        listFiles: 'listFiles',
      },
    },
    paginate: async () => [file('a.go', 300), file('b.go', 200)],
  };
  const fallbackContext = {
    repo: { owner: 'microsoft', repo: 'waza' },
    payload: { pull_request: { number: 1714, body: 'size:large: fallback payload justification', changed_files: 2 } },
  };
  const fallbackRun = makeCore();
  const fallbackResult = await check({ github: fallbackGithub, context: fallbackContext, core: fallbackRun.core });
  assert.equal(fallbackResult.ok, true);
  assert.equal(fallbackRun.statuses[0][0], 'notice');
  assert.equal(fallbackRun.warnings.length, 1);
  assert.match(fallbackRun.warnings[0], /transient API failure/);
  assert.match(fallbackRun.rawSummaries[0], /Warning: Failed to fetch live PR #1714 metadata/);

  const clearedGithub = {
    rest: {
      pulls: {
        get: async () => ({ data: { body: null, changed_files: 2 } }),
        listFiles: 'listFiles',
      },
    },
    paginate: async () => [file('a.go', 300), file('b.go', 200)],
  };
  const clearedRun = makeCore();
  const clearedResult = await check({ github: clearedGithub, context: fallbackContext, core: clearedRun.core });
  assert.equal(clearedResult.ok, false);
  assert.equal(clearedRun.statuses[0][0], 'failed');
  assert.deepEqual(clearedRun.warnings, []);
});
