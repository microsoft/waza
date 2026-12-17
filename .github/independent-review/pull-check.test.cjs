'use strict';

const assert = require('node:assert/strict');
const test = require('node:test');
const { preparePullCheck, postPullCheck } = require('./pull-check.cjs');

function fixture() {
  const review = {
    pr: 19, run_id: 429, run_attempt: 2, base_ref: 'main',
    base_sha: 'a'.repeat(40), head_sha: 'b'.repeat(40), merge_sha: 'c'.repeat(40),
    author_model: 'gpt-6.2-sol', reviewer_model: 'mai-code-2',
  };
  const verdict = { ...review, verdict: 'clean', findings: [{ severity: 'LOW' }] };
  const pull = {
    number: review.pr, state: 'open', draft: false, merge_commit_sha: review.merge_sha,
    base: { ref: 'main', sha: review.base_sha, repo: { full_name: 'microsoft/waza' } },
    head: { sha: review.head_sha },
  };
  const commit = { sha: review.merge_sha, parents: [{ sha: review.base_sha }, { sha: review.head_sha }] };
  const calls = [];
  const github = { rest: {
    pulls: { get: async args => { calls.push(['pull', args]); return { data: pull }; } },
    git: { getCommit: async args => { calls.push(['commit', args]); return { data: commit }; } },
  } };
  return { review, verdict, pull, commit, calls, github };
}

test('binds the App request to the current test merge and reviewed source', async () => {
  const f = fixture();
  const check = await preparePullCheck(f.github, f.review, f.verdict);
  assert.deepEqual(f.calls, [
    ['pull', { owner: 'microsoft', repo: 'waza', pull_number: 19 }],
    ['commit', { owner: 'microsoft', repo: 'waza', commit_sha: f.review.merge_sha }],
  ]);
  assert.equal(check.name, 'independent-review');
  assert.equal(check.head_sha, f.review.merge_sha);
  assert.equal(check.conclusion, 'success');
  assert.deepEqual(JSON.parse(check.external_id), {
    v: 1, pr: 19, ref: 'main', base: f.review.base_sha, head: f.review.head_sha, run: 429, attempt: 2,
  });
  assert.equal(check.details_url, 'https://github.com/microsoft/waza/actions/runs/429/attempts/2');
});

test('accepts a pinned GPT review for a MAI author', async () => {
  const f = fixture();
  const models = { author_model: 'mai-code-2-flash', reviewer_model: 'gpt-6.1-sol' };
  const check = await preparePullCheck(f.github, { ...f.review, ...models }, { ...f.verdict, ...models });
  assert.equal(check.conclusion, 'success');
});

test('obtains the App client only after validation and writes the verified check', async () => {
  const f = fixture();
  const getApp = async () => {
    assert.deepEqual(f.calls.map(([name]) => name), ['pull', 'commit']);
    return { id: 6234645, client: { rest: { checks: { create: async check => {
      assert.equal(check.head_sha, f.review.merge_sha);
      assert.equal(check.conclusion, 'success');
      return { data: { ...check, app: { id: 6234645 }, id: 42 } };
    } } } } };
  };
  assert.equal(await postPullCheck(f.github, f.review, f.verdict, getApp), 42);
});

test('does not request credentials for a stale review', async () => {
  const f = fixture();
  f.pull.head.sha = 'd'.repeat(40);
  await assert.rejects(postPullCheck(f.github, f.review, f.verdict, () => {
    assert.fail('requested App credentials');
  }), /live PR/);
});

test('refuses another App before writing', async () => {
  const f = fixture();
  const getApp = async () => ({ id: 15368, client: { rest: { checks: { create: () => {
    assert.fail('posted from the wrong App');
  } } } } });
  await assert.rejects(postPullCheck(f.github, f.review, f.verdict, getApp), /waza-review-pilot/);
});

test('requires a confirmed check receipt from GitHub', async () => {
  const f = fixture();
  const getApp = async () => ({ id: 6234645, client: { rest: { checks: { create: async check => ({
    data: { ...check, app: { id: 15368 }, id: 42 },
  }) } } } });
  await assert.rejects(postPullCheck(f.github, f.review, f.verdict, getApp), /did not confirm/);
});

for (const [name, change, reason] of [
  ['unknown author', f => { f.review.author_model = 'auto'; }, /model route/],
  ['same-family reviewer', f => { f.review.reviewer_model = 'gpt-6.1-sol'; }, /model route/],
  ['non-MAI reviewer fallback', f => { f.review.reviewer_model = 'claude-sonnet-5'; }, /model route/],
  ['invalid SHA', f => { f.review.merge_sha += '0'; }, /immutable PR identity/],
  ['verdict from a previous attempt', f => { f.verdict.run_attempt = 1; }, /reviewed PR/],
  ['verdict for another base', f => { f.verdict.base_ref = 'develop'; }, /reviewed PR/],
  ['blocking finding with clean label', f => { f.verdict.findings.push({ severity: 'MEDIUM' }); }, /not clean/],
  ['missing findings', f => { delete f.verdict.findings; }, /not clean/],
  ['draft', f => { f.pull.draft = true; }, /live PR/],
  ['retarget', f => { f.pull.base.ref = 'develop'; }, /live PR/],
  ['advanced base', f => { f.pull.base.sha = 'd'.repeat(40); }, /live PR/],
  ['new head', f => { f.pull.head.sha = 'd'.repeat(40); }, /live PR/],
  ['stale merge object', f => { f.pull.merge_commit_sha = 'd'.repeat(40); }, /live PR/],
  ['reversed merge parents', f => { f.commit.parents.reverse(); }, /does not bind/],
]) {
  test(`rejects ${name}`, async () => {
    const f = fixture();
    change(f);
    await assert.rejects(preparePullCheck(f.github, f.review, f.verdict), reason);
  });
}
