'use strict';

const assert = require('node:assert/strict');
const { test } = require('node:test');
const { publish } = require('./typist-publisher.cjs');

const finding = {
  type: 'publish_typist_finding',
  output_id: 'generated-id',
  surface: 'adapter-translation',
  fingerprint: 'typist/adapter-translation/adapter-1.0/AdapterReply/missing-field',
  body: 'Potential mismatch at `web/src/api/adapter.ts:76`.',
};
const envelope = (item = finding) => JSON.stringify({ items: [item], errors: [] });
const response = (data = {}, overrides = {}) => ({
  status: 200,
  headers: {},
  data: { total_count: 0, incomplete_results: false, items: [], ...data },
  ...overrides,
});

function harness(searches = []) {
  const calls = [], warnings = [], writes = [];
  const dependencies = {
    github: { rest: { search: { async issuesAndPullRequests(query) {
      calls.push(query);
      const result = searches[calls.length - 1] ?? response();
      if (result instanceof Error) throw result;
      return result;
    } } } },
    core: { info() {}, warning: warning => warnings.push(warning) },
    sanitizeContent: body => body,
    async createIssue(issue) {
      assert.equal(calls.length, 4, 'all four searches must finish before publication');
      writes.push(issue);
      return { issue: { html_url: 'https://github.com/microsoft/waza/issues/5' } };
    },
  };
  return { dependencies, calls, warnings, writes };
}

test('publishes exactly one bounded report after complete issue and PR history searches', async () => {
  const { dependencies, calls, warnings, writes } = harness();
  await publish(dependencies, envelope());
  assert.deepEqual(calls, [
    'repo:microsoft/waza is:issue "adapter translation" in:title',
    `repo:microsoft/waza is:issue "${finding.fingerprint}" in:body`,
    'repo:microsoft/waza is:pr "adapter translation" in:title',
    `repo:microsoft/waza is:pr "${finding.fingerprint}" in:body`,
  ].map(q => ({ q, per_page: 1 })));
  assert.deepEqual(writes, [{
    owner: 'microsoft',
    repo: 'waza',
    title: '[typist] Type contract review: adapter translation',
    body: `${finding.body}\n\n### Fingerprint\n\n\`${finding.fingerprint}\``,
    labels: ['type:bug', 'type:infrastructure', 'web'],
  }]);
  assert.deepEqual(warnings, []);
});

test('blocks when either issue or PR history contains a possible duplicate', async () => {
  const hit = response({ total_count: 1, items: [{ number: 1790 }] });
  for (const searches of [[hit], [response(), response(), response(), hit]]) {
    const { dependencies, calls, warnings, writes } = harness(searches);
    await publish(dependencies, envelope());
    assert.equal(calls.length, searches.length);
    assert.deepEqual(writes, []);
    assert.match(warnings[0], /possible duplicate/);
  }
});

test('blocks on failed, incomplete, truncated, filtered, or unreadable history', async () => {
  for (const partial of [
    Object.assign(new Error('access denied'), { status: 403 }),
    new Error('network timeout'),
    response({}, { status: 204 }),
    response({ incomplete_results: true }),
    response({ items: null }),
    response({ total_count: 1 }),
    response({ total_count: 0, items: [null] }),
    response({}, { headers: { link: '<page>; rel="next"' } }),
  ]) {
    const { dependencies, calls, warnings, writes } = harness([response(), response(), response(), partial]);
    await publish(dependencies, envelope());
    assert.equal(calls.length, 4);
    assert.deepEqual(writes, []);
    assert.match(warnings[0], /no issue.*pr body search/);
  }
});

test('rejects malformed or ambiguous proposals before searching', async () => {
  for (const invalid of [
    'not json',
    JSON.stringify({ items: [finding, finding], errors: [] }),
    JSON.stringify({ items: [finding], errors: ['incomplete output'] }),
    envelope({ ...finding, surface: 'adapter" repo:other/repo' }),
    envelope({ ...finding, fingerprint: finding.fingerprint + '\n' }),
    envelope({ ...finding, surface: 'another-surface' }),
    envelope({ ...finding, title: 'unexpected override' }),
    envelope({ ...finding, body: '\u{1F4DD}'.repeat(10_001) }),
    envelope({ ...finding, body: `Contradictory \`${finding.fingerprint}\`` }),
  ]) {
    const { dependencies, calls, warnings, writes } = harness();
    await publish(dependencies, invalid);
    assert.deepEqual(calls, []);
    assert.deepEqual(writes, []);
    assert.match(warnings[0], /no issue.*one valid finding/);
  }
});

test('accepts a body at the schema limit even with multibyte characters', async () => {
  const { dependencies, writes } = harness();
  const body = '\u{1F4DD}'.repeat(10_000);
  await publish(dependencies, envelope({ ...finding, body }));
  assert.equal(writes.length, 1);
  assert.ok(writes[0].body.startsWith(`${body}\n\n`));
});

test('does not retry an uncertain issue write', async () => {
  const { dependencies } = harness();
  let attempts = 0;
  dependencies.createIssue = async () => {
    attempts++;
    throw new Error('connection lost during publication');
  };
  await assert.rejects(publish(dependencies, envelope()), /connection lost during publication/);
  assert.equal(attempts, 1);
});
