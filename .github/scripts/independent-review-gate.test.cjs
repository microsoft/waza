'use strict';

const assert = require('node:assert/strict');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const test = require('node:test');
const gate = require('./independent-review-gate.cjs');

const HEAD = 'a'.repeat(40);
const OTHER = 'b'.repeat(40);

function verdict(overrides = {}) {
  return {
    pr: 42,
    head_sha: HEAD,
    reviewer_model: gate.GPT_REVIEWER,
    author_model: 'mai-code-2',
    verdict: 'clean',
    findings: [],
    ...overrides,
  };
}

function live(overrides = {}) {
  return {
    number: 42,
    state: 'open',
    draft: false,
    headSha: HEAD,
    headRepo: 'microsoft/waza',
    baseRef: 'main',
    body: 'Author model: mai-code-2\n\nSummary\n',
    threadsResolved: true,
    protectedChanges: [],
    ...overrides,
  };
}

function decide({ v = verdict(), l = live(), reviewerModel = gate.GPT_REVIEWER, raw, runHeadSha, baseRef = 'main' } = {}) {
  return gate.decide({ raw: raw ?? JSON.stringify(v), triggerPr: 42, reviewerModel, live: l, runHeadSha, baseRef });
}

test('clean current verdict with resolved threads approves at the reviewed SHA', () => {
  const decision = decide();
  assert.equal(decision.event, 'APPROVE');
  assert.equal(decision.commitId, HEAD);
  assert.match(decision.body, /Reviewer model: `gpt-6\.1-sol`/);
  assert.match(decision.body, /Author model: `mai-code-2`/);
  assert.match(decision.body, new RegExp(`Head SHA: \`${HEAD}\``));
});

test('LOW findings stay non-blocking and MAI reviewer approves non-MAI authors', () => {
  const low = [{ severity: 'LOW', path: 'a.go', line: 3, summary: 'nit' }];
  assert.equal(decide({ v: verdict({ verdict: 'clean', findings: low }) }).event, 'APPROVE');
  const claude = decide({
    v: verdict({ reviewer_model: gate.MAI_REVIEWER, author_model: 'claude-opus-5.5' }),
    l: live({ body: 'Author model: claude-opus-5.5' }),
    reviewerModel: gate.MAI_REVIEWER,
  });
  assert.equal(claude.event, 'APPROVE');
});

const NEVER_APPROVE = {
  'stale head': { l: live({ headSha: OTHER }) },
  'verdict head differs from the review run head': { runHeadSha: OTHER },
  'PR retargeted after the review run': { l: live({ baseRef: 'feature' }) },
  'no reviewed base supplied': { baseRef: null },
  'unresolved thread': { l: live({ threadsResolved: false }) },
  'HIGH finding': { v: verdict({ verdict: 'findings', findings: [{ severity: 'HIGH', path: 'x.go', line: 1, summary: 'bug' }] }) },
  'MEDIUM finding': { v: verdict({ verdict: 'findings', findings: [{ severity: 'MEDIUM', path: 'x.go', line: null, summary: 'gap' }] }) },
  'clean verdict hiding a HIGH finding': { v: verdict({ findings: [{ severity: 'HIGH', path: 'x.go', line: 1, summary: 'bug' }] }) },
  'wrong PR': { v: verdict({ pr: 41 }) },
  'same-family models': { v: verdict({ author_model: 'gpt-6-sol' }), l: live({ body: 'Author model: gpt-6-sol' }) },
  'MAI reviewer for MAI author': {
    v: verdict({ reviewer_model: gate.MAI_REVIEWER, author_model: 'mai-code-2-flash' }),
    l: live({ body: 'Author model: mai-code-2-flash' }),
    reviewerModel: gate.MAI_REVIEWER,
  },
  'GPT reviewer for a non-MAI, non-Fusion author': { v: verdict({ author_model: 'claude-opus-5.5' }), l: live({ body: 'Author model: claude-opus-5.5' }) },
  'missing author model': { v: verdict({ author_model: null }), l: live({ body: 'No model recorded.' }) },
  'author model disagrees with PR body': { v: verdict({ author_model: 'hydrafusion' }) },
  'agent claims another reviewer model': { v: verdict({ reviewer_model: 'gpt-6-luna' }) },
  'draft PR': { l: live({ draft: true }) },
  'PR changes the review gate': { l: live({ protectedChanges: ['.github/scripts/independent-review-gate.cjs'] }) },
  'PR changes the review gate': { l: live({ protectedChanges: ['.github/scripts/independent-review-gate.cjs'] }) },
  'closed PR': { l: live({ state: 'closed' }) },
  'fork PR': { l: live({ headRepo: 'someone/waza' }) },
  'malformed JSON': { raw: '{not json' },
  'short SHA': { v: verdict({ head_sha: 'abc123' }) },
  'string PR number': { v: verdict({ pr: '42' }) },
  'unknown verdict': { v: verdict({ verdict: 'approve' }) },
  'unknown severity': { v: verdict({ verdict: 'findings', findings: [{ severity: 'CRITICAL', path: 'x', line: 1, summary: 's' }] }) },
  'extra key': { v: { ...verdict(), approve: true } },
};

for (const [name, input] of Object.entries(NEVER_APPROVE)) {
  test(`never approves: ${name}`, () => {
    assert.notEqual(decide(input).event, 'APPROVE');
  });
}

test('blocking findings on the current head request changes bound to that SHA', () => {
  const decision = decide(NEVER_APPROVE['HIGH finding']);
  assert.equal(decision.event, 'REQUEST_CHANGES');
  assert.equal(decision.commitId, HEAD);
  assert.match(decision.body, /\*\*HIGH\*\* `x\.go:1` bug/);
});

test('stale findings only comment', () => {
  const v = NEVER_APPROVE['HIGH finding'].v;
  assert.equal(decide({ v, l: live({ headSha: OTHER }) }).event, 'COMMENT');
});

test('protected paths include renames of the review machinery', () => {
  assert.deepEqual(gate.protectedChanges([
    { filename: 'internal/x.go' },
    { filename: 'x.cjs', previous_filename: '.github/scripts/independent-review-gate.cjs' },
    { filename: '.github/workflows/independent-review-mai.lock.yml' },
    { filename: '.github/workflows/shared/independent-review.md' },
    { filename: '.github/scripts/independent_review_workflow_test.go' },
    { filename: '.github/workflows/waza-triage.md' },
  ]), [
    '.github/scripts/independent-review-gate.cjs',
    '.github/workflows/independent-review-mai.lock.yml',
    '.github/workflows/shared/independent-review.md',
    '.github/scripts/independent_review_workflow_test.go',
  ]);
});

test('protected paths include renames of the review machinery', () => {
  assert.deepEqual(gate.protectedChanges([
    { filename: 'internal/x.go' },
    { filename: 'x.cjs', previous_filename: '.github/scripts/independent-review-gate.cjs' },
    { filename: '.github/workflows/independent-review-mai.lock.yml' },
    { filename: '.github/workflows/shared/independent-review.md' },
    { filename: '.github/scripts/independent_review_workflow_test.go' },
    { filename: '.github/workflows/waza-triage.md' },
  ]), [
    '.github/scripts/independent-review-gate.cjs',
    '.github/workflows/independent-review-mai.lock.yml',
    '.github/workflows/shared/independent-review.md',
    '.github/scripts/independent_review_workflow_test.go',
  ]);
});

test('author model line parsing and routing', () => {
  assert.equal(gate.parseAuthorModel('Author model: `MAI-Code-2`\r\ny'), 'mai-code-2');
  assert.equal(gate.parseAuthorModel('x\r\nAuthor model: `mai-code-2`'), null, 'declaration must be the first line');
  assert.equal(gate.parseAuthorModel(' Author model: mai-code-2'), null, 'leading space breaks startsWith routing');
  assert.equal(gate.parseAuthorModel('Author model:'), null);
  assert.equal(gate.parseAuthorModel('Not the Author model: mai-code-2'), null);
  assert.equal(gate.parseAuthorModel('Author model: `claude-opus-5.5`\nAuthor model: `mai-code-2`'), 'claude-opus-5.5', 'later lines are prose');
  for (const model of ['mai-code-2', 'mai-code-2-flash', 'hydrafusion', 'hydrafusion-max', 'auto', 'fusion']) {
    assert.equal(gate.reviewerFor(model), gate.GPT_REVIEWER, model);
  }
  for (const model of ['claude-opus-5.5', 'gpt-6-sol', 'gemini-4-neon']) {
    assert.equal(gate.reviewerFor(model), gate.MAI_REVIEWER, model);
  }
  assert.equal(gate.reviewerFor(null), null);
});

const PRIOR_REVIEWS = [
  { id: 1, state: 'APPROVED', user: { login: 'github-actions[bot]' } },
  { id: 2, state: 'COMMENTED', user: { login: 'github-actions[bot]' } },
  { id: 3, state: 'APPROVED', user: { login: 'human' } },
];

function fakeGithub(pr, threadPages, files = [{ filename: 'internal/x.go' }], reviews = PRIOR_REVIEWS) {
  const calls = [];
  let page = 0;
  return {
    calls,
    paginate: async (method, args) => (await method(args)).data,
    graphql: async () => ({ repository: { pullRequest: { reviewThreads: threadPages[page++] } } }),
    rest: {
      pulls: {
        get: async () => ({ data: pr }),
        listFiles: async () => ({ data: files }),
        listReviews: async () => ({ data: reviews }),
        dismissReview: async args => { calls.push({ event: 'DISMISS', review_id: args.review_id }); },
        createReview: async args => { calls.push(args); },
      },
    },
  };
}

function runWith(output, { pr, threadPages, env = {} }) {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'independent-review-'));
  const file = path.join(dir, 'agent_output.json');
  fs.writeFileSync(file, JSON.stringify(output));
  const github = fakeGithub(pr, threadPages);
  const context = { repo: { owner: 'microsoft', repo: 'waza' }, payload: { pull_request: { number: 42 } } };
  return gate.run(github, context, { GH_AW_AGENT_OUTPUT: file, WAZA_REVIEWER_MODEL: gate.GPT_REVIEWER, WAZA_BASE_REF: 'main', ...env })
    .then(result => ({ result, calls: github.calls }))
    .finally(() => fs.rmSync(dir, { recursive: true, force: true }));
}

const LIVE_PR = { number: 42, state: 'open', draft: false, head: { sha: HEAD, repo: { full_name: 'microsoft/waza' } }, base: { ref: 'main' }, body: 'Author model: mai-code-2' };
const item = { type: gate.SAFE_OUTPUT_TYPE, verdict: JSON.stringify(verdict()) };

test('run paginates threads and approves only when every page is resolved', async () => {
  const resolvedPages = [
    { nodes: [{ isResolved: true }], pageInfo: { hasNextPage: true, endCursor: 'c1' } },
    { nodes: [{ isResolved: true }], pageInfo: { hasNextPage: false, endCursor: null } },
  ];
  const approved = await runWith({ items: [item] }, { pr: LIVE_PR, threadPages: resolvedPages });
  assert.deepEqual(approved.calls.map(c => [c.event, c.commit_id]), [['APPROVE', HEAD]], 'approval must not dismiss anything');

  const unresolvedPages = [
    { nodes: [{ isResolved: true }], pageInfo: { hasNextPage: true, endCursor: 'c1' } },
    { nodes: [{ isResolved: false }], pageInfo: { hasNextPage: false, endCursor: null } },
  ];
  const withheld = await runWith({ items: [item] }, { pr: LIVE_PR, threadPages: unresolvedPages });
  assert.deepEqual(withheld.calls.map(c => [c.event, c.review_id]), [['DISMISS', 1], ['COMMENT', undefined]], 'refusal dismisses only this approver\'s approvals');
});

test('run never approves with zero or duplicate verdicts, or when staged', async () => {
  const pages = [{ nodes: [], pageInfo: { hasNextPage: false } }];
  for (const items of [[], [item, item]]) {
    const { calls } = await runWith({ items }, { pr: LIVE_PR, threadPages: pages });
    assert.deepEqual(calls.map(c => c.event), ['DISMISS', 'COMMENT']);
  }
  const staged = await runWith({ items: [item] }, { pr: LIVE_PR, threadPages: pages, env: { GH_AW_SAFE_OUTPUTS_STAGED: 'true' } });
  assert.deepEqual(staged.calls, []);
});

const MAIN_SHA = 'c'.repeat(40);

function reviewRun(overrides = {}) {
  return {
    path: '.github/workflows/independent-review-gpt.lock.yml',
    event: 'pull_request',
    conclusion: 'success',
    head_sha: HEAD,
    head_repository: { full_name: 'microsoft/waza' },
    pull_requests: [{ number: 42, base: { ref: 'main' }, head: { sha: HEAD } }],
    ...overrides,
  };
}

function contentGithub(blobs = {}) {
  return { rest: { repos: { getContent: async ({ path: file, ref }) => ({ data: { sha: blobs[`${file}@${ref}`] ?? `blob-${file}` } }) } } };
}

function verify(run, blobs) {
  return gate.verifyReviewRun(contentGithub(blobs), { owner: 'microsoft', repo: 'waza', run, defaultBranch: 'main', defaultSha: MAIN_SHA });
}

test('verifyReviewRun accepts a genuine review run and maps the reviewer model', async () => {
  assert.deepEqual(await verify(reviewRun()), { pr: 42, reviewerModel: gate.GPT_REVIEWER, headSha: HEAD });
  const mai = await verify(reviewRun({ path: '.github/workflows/independent-review-mai.lock.yml' }));
  assert.equal(mai.reviewerModel, gate.MAI_REVIEWER);
});

const FORGED_RUNS = {
  'look-alike workflow path': reviewRun({ path: '.github/workflows/evil.lock.yml' }),
  'failed run': reviewRun({ conclusion: 'failure' }),
  'non-PR event': reviewRun({ event: 'push' }),
  'fork head': reviewRun({ head_repository: { full_name: 'someone/waza' } }),
  'no PR': reviewRun({ pull_requests: [] }),
  'two PRs': reviewRun({ pull_requests: [reviewRun().pull_requests[0], { number: 43, base: { ref: 'main' }, head: { sha: HEAD } }] }),
  'PR into another branch': reviewRun({ pull_requests: [{ number: 42, base: { ref: 'feature' }, head: { sha: HEAD } }] }),
  'PR moved past the run head': reviewRun({ pull_requests: [{ number: 42, base: { ref: 'main' }, head: { sha: OTHER } }] }),
};

for (const [name, run] of Object.entries(FORGED_RUNS)) {
  test(`verifyReviewRun rejects: ${name}`, async () => {
    await assert.rejects(verify(run));
  });
}

test('verifyReviewRun rejects any review-machinery file that differs from the default branch', async () => {
  assert.equal(gate.REVIEW_MACHINERY.length, 5);
  for (const file of gate.REVIEW_MACHINERY) {
    await assert.rejects(verify(reviewRun(), { [`${file}@${HEAD}`]: 'modified' }), new RegExp(file.replace(/[.]/g, '\\.')));
  }
});

test('run refuses without a reviewed base and after retargeting', async () => {
  const pages = [{ nodes: [], pageInfo: { hasNextPage: false } }];
  await assert.rejects(runWith({ items: [item] }, { pr: LIVE_PR, threadPages: pages, env: { WAZA_BASE_REF: '' } }), /WAZA_BASE_REF/);
  const retargeted = await runWith({ items: [item] }, { pr: { ...LIVE_PR, base: { ref: 'feature' } }, threadPages: pages });
  assert.deepEqual(retargeted.calls.map(c => c.event), ['DISMISS', 'COMMENT']);
});
