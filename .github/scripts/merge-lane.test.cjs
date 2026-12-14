'use strict';

const assert = require('node:assert/strict');
const { spawnSync } = require('node:child_process');
const path = require('node:path');
const test = require('node:test');
const {
  decide,
  main,
  requiredContexts,
  reviewCover,
  summarizeChecks,
} = require('./merge-lane.cjs');

const SHA = {
  a: 'a'.repeat(40),
  b: 'b'.repeat(40),
  c: 'c'.repeat(40),
  d: 'd'.repeat(40),
  e: 'e'.repeat(40),
  f: 'f'.repeat(40),
};

function readOnlyGh(routes) {
  const calls = [];
  const runGh = (args) => {
    calls.push([...args]);
    assert.equal(args.includes('-X') || args.includes('--method'), false, args.join(' '));
    assert.equal(args.some((arg) => arg === 'merge'), false, args.join(' '));
    if (args[1] !== 'graphql') {
      assert.equal(args.includes('-f') || args.includes('-F'), false, args.join(' '));
    }
    const endpoint = args.find((arg) => typeof arg === 'string' && arg.startsWith('repos/'));
    const query = args.find((arg) => typeof arg === 'string' && arg.startsWith('query=')) || '';
    const graphqlKey = query.includes('statusCheckRollup') ? 'rollup' : 'graphql';
    // GitHub resolves repository paths case-insensitively.
    const key = args[1] === 'graphql' ? graphqlKey : endpoint
      ?.replace(/&per_page=100$/, '')
      .replace(/\?per_page=100$/, '')
      .replace(/\?filter=all$/, '')
      .toLowerCase();
    let value = routes[key];
    if (typeof value === 'function') value = value(args);
    // An ahead comparison's merge base is its base side, as GitHub reports it.
    const compared = key?.match(/\/compare\/([0-9a-f]{40})\.\.\./);
    if (compared && value && typeof value === 'object' && !value.merge_base_commit) {
      value = { ...value, merge_base_commit: { sha: compared[1] } };
    }
    // Like GitHub, every check-runs page reports the total across all pages.
    if (key?.endsWith('/check-runs') && Array.isArray(value)) {
      const total = value.reduce((sum, page) => sum + page.check_runs.length, 0);
      value = value.map((page) => ({ total_count: total, ...page }));
    }
    if (value === undefined) throw new Error(`unhandled gh call: ${args.join(' ')}`);
    return { status: 0, stdout: JSON.stringify(value), stderr: '' };
  };
  return { calls, runGh };
}

function baseEvidence(overrides = {}) {
  return {
    pr: 1328,
    merged: false,
    closed: false,
    draft: false,
    defaultBranch: 'main',
    baseRef: 'main',
    baseSha: SHA.a,
    head: SHA.b,
    behindBy: 0,
    strict: true,
    required: [{ context: 'build', state: 'success' }],
    unresolvedThreads: 0,
    reviewDecision: 'APPROVED',
    labels: [],
    mergeable: true,
    mergeableState: 'clean',
    crossRepoHead: false,
    reviewCoversHead: true,
    baseMoved: false,
    ...overrides,
  };
}

function ownLane(overrides = {}) {
  return {
    epoch: 2,
    lanePr: 1328,
    expectedHead: SHA.b,
    expectedBase: SHA.a,
    reviewedHead: SHA.b,
    refreshesUsed: 0,
    maxRefreshes: 2,
    ...overrides,
  };
}

test('required contexts and strict come from branch rules', () => {
  const rules = [{
    type: 'required_status_checks',
    parameters: {
      strict_required_status_checks_policy: true,
      required_status_checks: [{ context: 'build' }, { context: 'test' }],
    },
  }];
  assert.deepEqual(requiredContexts(rules), ['build', 'test']);
  assert.throws(() => requiredContexts({}), /required_status_checks/);
  assert.throws(() => requiredContexts({ required_status_checks: { strict: true, contexts: [] } }),
    /no required contexts/);
});

test('required contexts and strictness aggregate every applicable ruleset', () => {
  const rules = [
    { type: 'required_status_checks', parameters: {
      strict_required_status_checks_policy: false, required_status_checks: [{ context: 'build' }] } },
    { type: 'pull_request', parameters: {} },
    { type: 'required_status_checks', parameters: {
      strict_required_status_checks_policy: true, required_status_checks: [{ context: 'test' }] } },
  ];
  assert.deepEqual(requiredContexts(rules), ['build', 'test']);
  const routes = evaluationRoutes({ behindBy: 1, routes: { 'repos/microsoft/waza/rules/branches/main': rules } });
  routes['repos/microsoft/waza/commits/bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb/check-runs'] = [{ check_runs: [
    { id: 1, name: 'build', status: 'completed', conclusion: 'success' },
    { id: 2, name: 'test', status: 'completed', conclusion: 'success' },
  ] }];
  return main(['evaluate', '--repo', 'microsoft/waza', '--pr', '1328', '--epoch', '2', '--lane-pr', '1328',
    '--expected-head', SHA.b, '--expected-base', SHA.a, '--reviewed-head', SHA.b],
  { runGh: readOnlyGh(routes).runGh }).then(({ output }) => {
    assert.equal(output.strict, true);
    assert.equal(output.decision, 'refresh');
    assert.deepEqual(output.required.map((check) => check.context), ['build', 'test']);
  });
});

test('summarizeChecks orders by id so a timestamp-less queued rerun is pending', () => {
  const suite = { id: 500 };
  const runs = [
    { id: 10, name: 'build', status: 'completed', conclusion: 'success', completed_at: '2026-01-01T00:00:00Z',
      check_suite: suite },
    { id: 11, name: 'build', status: 'queued', conclusion: null, check_suite: suite },
  ];
  assert.deepEqual(summarizeChecks(['build'], runs, []), [{ context: 'build', state: 'pending' }]);
  assert.deepEqual(summarizeChecks(['build'], [runs[1], runs[0]], []), [{ context: 'build', state: 'pending' }]);
  const nine = { id: 9, name: 'build', status: 'completed', conclusion: 'failure', check_suite: suite };
  assert.deepEqual(summarizeChecks(['build'], [nine, runs[0]], []), [{ context: 'build', state: 'success' }]);
  assert.throws(() => summarizeChecks(['build'], [{ name: 'build', status: 'queued' }], []), /id is unreadable/);
});

test('summarizeChecks uses latest results and treats skipped as unsatisfied', () => {
  const runs = [
    { id: 1, name: 'build', status: 'completed', conclusion: 'success', completed_at: '2026-01-01T00:00:00Z' },
    { id: 2, name: 'build', status: 'completed', conclusion: 'skipped', completed_at: '2026-01-02T00:00:00Z' },
    { id: 3, name: 'check', status: 'queued', conclusion: null, started_at: '2026-01-03T00:00:00Z' },
  ];
  assert.deepEqual(summarizeChecks(['build', 'check', 'missing'], runs, []), [
    { context: 'build', state: 'failed' },
    { context: 'check', state: 'pending' },
    { context: 'missing', state: 'missing' },
  ]);
});

test('summarizeChecks does not let a status mask a failed check run', () => {
  const runs = [{
    id: 1,
    name: 'build',
    status: 'completed',
    conclusion: 'failure',
    completed_at: '2026-01-01T00:00:00Z',
  }];
  const statuses = [{
    id: 2,
    context: 'build',
    state: 'success',
    updated_at: '2026-01-02T00:00:00Z',
  }];
  assert.deepEqual(summarizeChecks(['build'], runs, statuses), [
    { context: 'build', state: 'failed' },
  ]);
});

test('decide reconciles merged parents and closed/draft PRs', () => {
  const merged = baseEvidence({ merged: true, mergeCommit: SHA.c, parent0: SHA.a });
  assert.equal(decide(merged, ownLane()).decision, 'merged');
  assert.equal(decide({ ...merged, parent0: SHA.d }, ownLane()).decision, 'merged-base-moved');
  const unverified = decide(merged, { epoch: 2, lanePr: 1328 });
  assert.equal(unverified.decision, 'merged-unverified');
  assert.equal(unverified.reason, 'expected-base-missing');
  assert.equal(decide(baseEvidence({ closed: true }), ownLane()).reason, 'closed-unmerged');
  assert.equal(decide(baseEvidence({ draft: true }), ownLane()).reason, 'draft');
});

test('decide blocks stacked and fork heads before lane contention', () => {
  assert.equal(decide(baseEvidence({ baseRef: 'feature' }), ownLane()).reason, 'stacked-not-root');
  assert.equal(decide(baseEvidence({ crossRepoHead: true }), ownLane()).reason, 'fork-head');
});

test('occupied lane waits even when behind', () => {
  const output = decide(baseEvidence({ behindBy: 8 }), ownLane({ lanePr: 999 }));
  assert.equal(output.decision, 'wait-for-lane');
  assert.equal(output.reason, 'lane-occupied');
});

test('common blockers precede admission and lane ownership', () => {
  assert.equal(decide(baseEvidence({ labels: ['hold'] }), { lanePr: null, epoch: 2 }).reason, 'hold-label');
  assert.equal(decide(baseEvidence({ required: [{ context: 'build', state: 'failed' }] }),
    { lanePr: null, epoch: 2 }).reason, 'required-check-failed');
  assert.equal(decide(baseEvidence({ mergeable: false, mergeableState: 'dirty' }),
    { lanePr: null, epoch: 2 }).reason, 'merge-conflict');
  assert.equal(decide(baseEvidence({ mergeable: null, mergeableState: 'unknown' }),
    { lanePr: null, epoch: 2 }).reason, 'mergeability-unknown');
  assert.equal(decide(baseEvidence({ unresolvedThreads: 1 }), { lanePr: null, epoch: 2 })
    .reason, 'unresolved-review-threads');
  assert.equal(decide(baseEvidence(), { lanePr: null, epoch: 2 }).decision, 'admit');
});

test('own lane requires stable expected head and base', () => {
  assert.throws(() => decide(baseEvidence(), { lanePr: 1328, epoch: 2 }), /expected-head and --expected-base/);
  const output = decide(baseEvidence(), ownLane({ expectedHead: SHA.c }));
  assert.equal(output.decision, 'stale');
  assert.equal(output.reason, 'head-moved');
});

function change(filename, patch, status = 'modified') {
  return { filename, status, patch };
}

function modes(entries) {
  return new Map(Object.entries(entries));
}

function treeRoute(sha, entries, truncated = false) {
  return { [`repos/microsoft/waza/git/trees/${sha}?recursive=1`]: {
    truncated, tree: Object.entries(entries).map(([path, value]) => {
      const { mode, blob } = typeof value === 'string' ? { mode: value, blob: `b-${path}` } : value;
      return { path, mode, sha: blob };
    }) } };
}

test('review coverage accepts base-only refreshes and rejects changed PR content', () => {
  const ahead = { status: 'ahead' };
  const reviewed = { files: [change('a.go', '@@ -1,2 +1,3 @@\n x\n+y')] };
  const same = { files: [change('a.go', '@@ -1,2 +1,3 @@\n x\n+y')] };
  const shifted = { files: [change('a.go', '@@ -10,2 +10,3 @@\n x\n+y')] };
  const bases = { reviewedBaseModes: modes({ 'a.go': '100644' }), currentBaseModes: modes({ 'a.go': '100644' }) };
  const plain = { reviewedModes: modes({ 'a.go': '100644' }), currentModes: modes({ 'a.go': '100644' }), ...bases };
  assert.equal(reviewCover(SHA.d, SHA.b, { ancestry: ahead, reviewed, current: same, ...plain }), true);
  assert.equal(reviewCover(SHA.d, SHA.b, { ancestry: ahead, reviewed, current: same,
    reviewedModes: modes({ 'a.go': '100644' }), currentModes: modes({ 'a.go': '100755' }), ...bases }), false);
  assert.equal(reviewCover(SHA.d, SHA.b, { ancestry: ahead, reviewed, current: same }), false);
  assert.equal(reviewCover(SHA.d, SHA.b, { ancestry: ahead, reviewed, current: shifted }), false);
  assert.equal(reviewCover(SHA.d, SHA.b, { ancestry: ahead, reviewed,
    current: { files: [change('a.go', '@@ -1,2 +1,3 @@\n x\n+z')] } }), false);
  assert.equal(reviewCover(SHA.d, SHA.b, { ancestry: ahead, reviewed,
    current: { files: [...same.files, change('b.go', '@@ -0,0 +1 @@\n+n', 'added')] } }), false);
  assert.equal(reviewCover(SHA.d, SHA.b, { ancestry: { status: 'diverged' }, reviewed, current: same }), false);
  const binary = { files: [{ filename: 'bin', status: 'modified' }] };
  assert.equal(reviewCover(SHA.d, SHA.b, { ancestry: ahead, reviewed: binary, current: binary }), false);
  assert.equal(reviewCover(SHA.b, SHA.b, {}), true);
  assert.equal(decide(baseEvidence(), ownLane()).decision, 'merge-ready');
  const covered = { ...baseEvidence(), reviewCoversHead: true };
  assert.equal(decide(covered, ownLane({ reviewedHead: SHA.d })).decision, 'merge-ready');
  assert.equal(decide(baseEvidence({ reviewCoversHead: false }), ownLane()).reason, 'review-stale');
});

test('owned lane never merges on a moved base and refreshes only within budget', () => {
  const moved = baseEvidence({ baseSha: SHA.e, baseMoved: true });
  const stale = decide(moved, ownLane());
  assert.equal(stale.decision, 'stale');
  assert.equal(stale.reason, 'base-moved');
  const behind = baseEvidence({ baseSha: SHA.e, baseMoved: true, behindBy: 2 });
  assert.equal(decide(behind, ownLane({ refreshesUsed: 1 })).decision, 'refresh');
  assert.equal(decide(behind, ownLane({ refreshesUsed: 2 })).reason, 'refresh-budget-exhausted');
  assert.equal(decide(baseEvidence(), ownLane()).decision, 'merge-ready');
});

test('changes requested blocks admission and merge despite external review evidence', () => {
  const evidence = baseEvidence({ reviewDecision: 'CHANGES_REQUESTED' });
  assert.equal(decide(evidence, { epoch: 2, lanePr: null }).reason, 'changes-requested');
  assert.equal(decide(evidence, ownLane({ reviewEvidence: 'https://example.test/review' })).reason,
    'changes-requested');
  assert.equal(decide(baseEvidence({ reviewDecision: 'REVIEW_REQUIRED' }),
    ownLane({ reviewEvidence: 'https://example.test/review' })).decision, 'merge-ready');
});

test('review evidence is required unless reviewDecision is APPROVED', () => {
  const evidence = baseEvidence({ reviewDecision: 'COMMENTED' });
  assert.equal(decide(evidence, ownLane()).reason, 'review-evidence-missing');
  assert.equal(decide(evidence, ownLane({ reviewEvidence: 'https://example.test/review' }))
    .decision, 'merge-ready');
});

test('strict base lag refreshes through budget then becomes stale', () => {
  const evidence = baseEvidence({ behindBy: 3, baseMoved: true });
  const refresh = decide(evidence, ownLane({ refreshesUsed: 1 }));
  assert.equal(refresh.decision, 'refresh');
  assert.equal(refresh.expectedHeadSha, SHA.b);
  const stale = decide(evidence, ownLane({ refreshesUsed: 2 }));
  assert.equal(stale.decision, 'stale');
  assert.equal(stale.reason, 'refresh-budget-exhausted');
});

test('pending checks wait and satisfied checks become merge ready', () => {
  const waiting = decide(baseEvidence({ required: [{ context: 'build', state: 'pending' }] }), ownLane());
  assert.equal(waiting.decision, 'wait');
  const ready = decide(baseEvidence({ baseMoved: true }), ownLane());
  assert.equal(ready.decision, 'merge-ready');
  assert.equal(ready.matchHeadCommit, SHA.b);
  assert.equal(ready.baseMoved, true);
});

function rollup(entries, head = SHA.b) {
  return { data: { repository: { object: { oid: head, statusCheckRollup: { contexts: {
    pageInfo: { hasNextPage: false, endCursor: null },
    nodes: entries.map(({ context, state, isRequired = true }) => ({
      __typename: 'StatusContext', context, state, isRequired })),
  } } } } } };
}

function evaluationRoutes(overrides = {}) {
  const pr = {
    number: 1328,
    state: 'open',
    draft: false,
    merged: false,
    head: { ref: 'lane', sha: SHA.b, repo: { full_name: 'microsoft/waza' } },
    base: { ref: 'main', sha: SHA.a },
    labels: [],
    mergeable: true,
    mergeable_state: 'clean',
    merge_commit_sha: SHA.f,
    ...overrides.pr,
  };
  return {
    'repos/microsoft/waza': { full_name: 'microsoft/waza', default_branch: 'main' },
    'repos/microsoft/waza/pulls/1328': pr,
    'repos/microsoft/waza/rules/branches/main': [{
      type: 'required_status_checks',
      parameters: {
        strict_required_status_checks_policy: true,
        required_status_checks: [{ context: 'build' }],
      },
    }],
    'repos/microsoft/waza/git/ref/heads/main': { object: { sha: overrides.baseSha || SHA.a } },
    'repos/microsoft/waza/compare/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa...bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb': {
      behind_by: overrides.behindBy ?? 0, ahead_by: 2, status: 'ahead', commits: [],
      files: [],
    },
    'repos/microsoft/waza/commits/bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb/check-runs': [{
      check_runs: [{ id: 1, name: 'build', status: 'completed', conclusion: 'success' }],
    }],
    'repos/microsoft/waza/commits/bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb/statuses': [[]],
    rollup: rollup([{ context: 'build', state: 'SUCCESS' }]),
    [`repos/microsoft/waza/commits/${SHA.f}/check-runs`]: [{ check_runs: [] }],
    [`repos/microsoft/waza/commits/${SHA.f}/statuses`]: [[]],
    graphql: {
      data: { repository: { pullRequest: {
        reviewDecision: 'APPROVED',
        reviewThreads: { pageInfo: { hasNextPage: false, endCursor: null }, nodes: [] },
      } } },
    },
    ...overrides.routes,
  };
}

test('evaluate derives required state, reads reviews, and returns refresh', async () => {
  const fake = readOnlyGh(evaluationRoutes({ behindBy: 1 }));
  const { output, exitCode } = await main([
    'evaluate', '--repo', 'microsoft/waza', '--pr', '1328', '--epoch', '2',
    '--lane-pr', '1328', '--expected-head', SHA.b, '--expected-base', SHA.a,
    '--reviewed-head', SHA.b, '--refreshes-used', '0',
  ], { runGh: fake.runGh });
  assert.equal(output.decision, 'refresh');
  assert.equal(exitCode, 0);
  assert.deepEqual(output.required, [{ context: 'build', state: 'success' }]);
  assert.equal(fake.calls.some((args) => args[1] === 'graphql'), true);
});

test('evaluate enforces required app identity through main', async () => {
  const rules = [{
    type: 'required_status_checks',
    parameters: {
      strict_required_status_checks_policy: true,
      required_status_checks: [{ context: 'build', integration_id: 7 }],
    },
  }];
  const routes = evaluationRoutes({
    routes: {
      'repos/microsoft/waza/rules/branches/main': rules,
      'repos/microsoft/waza/commits/bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb/check-runs': [{
        check_runs: [
          {
            id: 1, name: 'build', app: { id: 7 }, status: 'completed',
            conclusion: 'failure', completed_at: '2026-01-01T00:00:00Z',
          },
          {
            id: 2, name: 'build', app: { id: 8 }, status: 'completed',
            conclusion: 'success', completed_at: '2026-01-02T00:00:00Z',
          },
        ],
      }],
      'repos/microsoft/waza/commits/bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb/statuses': [[{ id: 3, context: 'build', state: 'success', updated_at: '2026-01-03T00:00:00Z' }]],
    },
  });
  const failed = await main([
    'evaluate', '--repo', 'microsoft/waza', '--pr', '1328', '--epoch', '2', '--lane-pr', 'none',
  ], { runGh: readOnlyGh(routes).runGh });
  assert.equal(failed.output.reason, 'required-check-failed');
  assert.deepEqual(failed.output.required, [{ context: 'build', state: 'failed' }]);
  assert.equal(failed.exitCode, 2);

  routes['repos/microsoft/waza/commits/bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb/check-runs'] = [{
    check_runs: [
      {
        id: 4, name: 'build', app: { id: 7 }, status: 'completed',
        conclusion: 'success', completed_at: '2026-01-04T00:00:00Z',
      },
      {
        id: 5, name: 'build', app: { id: 8 }, status: 'completed',
        conclusion: 'failure', completed_at: '2026-01-05T00:00:00Z',
      },
    ],
  }];
  const satisfied = await main([
    'evaluate', '--repo', 'microsoft/waza', '--pr', '1328', '--epoch', '2', '--lane-pr', 'none',
  ], { runGh: readOnlyGh(routes).runGh });
  assert.equal(satisfied.output.decision, 'admit');
  assert.deepEqual(satisfied.output.required, [{ context: 'build', state: 'success' }]);

  routes['repos/microsoft/waza/rules/branches/main'] = [{
    type: 'required_status_checks',
    parameters: {
      strict_required_status_checks_policy: true,
      required_status_checks: [
        { context: 'build', integration_id: 7 },
        { context: 'build', integration_id: 8 },
      ],
    },
  }];
  const everyIdentity = await main([
    'evaluate', '--repo', 'microsoft/waza', '--pr', '1328', '--epoch', '2', '--lane-pr', 'none',
  ], { runGh: readOnlyGh(routes).runGh });
  assert.equal(everyIdentity.output.reason, 'required-check-failed');
  assert.deepEqual(everyIdentity.output.required, [{ context: 'build', state: 'failed' }]);
});

test('evaluate does not let commit-status success mask a failed check run through main', async () => {
  const routes = evaluationRoutes({
    routes: {
      'repos/microsoft/waza/commits/bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb/check-runs': [{
        check_runs: [{
          id: 1, name: 'build', status: 'completed', conclusion: 'failure',
          completed_at: '2026-01-01T00:00:00Z',
        }],
      }],
      'repos/microsoft/waza/commits/bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb/statuses': [[{
          id: 2, context: 'build', state: 'success', updated_at: '2026-01-02T00:00:00Z',
        }]],
    },
  });
  const output = await main([
    'evaluate', '--repo', 'microsoft/waza', '--pr', '1328', '--epoch', '2', '--lane-pr', 'none',
  ], { runGh: readOnlyGh(routes).runGh });
  assert.equal(output.output.reason, 'required-check-failed');
  assert.equal(output.exitCode, 2);
});

function pull(number, headRef, headSha, baseRef, repo = 'microsoft/waza') {
  return { number, state: 'open', merged: false, head: { ref: headRef, sha: headSha, repo: { full_name: repo } },
    base: { ref: baseRef } };
}

function stackRoutes(root, open = []) {
  return {
    'repos/microsoft/waza': { full_name: 'microsoft/waza', default_branch: 'main' },
    [`repos/microsoft/waza/pulls/${root.number}`]: root,
    'repos/microsoft/waza/pulls?state=open': [open],
  };
}

test('stack walks a native chain and rejects moved parent heads', async () => {
  const child = pull(2, 'child', SHA.b, 'parent');
  const parent = pull(1, 'parent', SHA.a, 'main');
  const fake = readOnlyGh(stackRoutes(child, [child, parent]));
  const good = await main(['stack', '--repo', 'microsoft/waza', '--pr', '2', '--parent-head', SHA.a],
    { runGh: fake.runGh });
  assert.equal(good.output.kind, 'native-stack');
  assert.equal(good.output.ok, true);
  const moved = await main(['stack', '--repo', 'microsoft/waza', '--pr', '2', '--parent-head', SHA.c],
    { runGh: fake.runGh });
  assert.equal(moved.output.reason, 'parent-moved');
  assert.equal(moved.exitCode, 2);
});

test('stack distinguishes orphan and ambiguous parents', async () => {
  const child = pull(2, 'child', SHA.b, 'parent');
  let fake = readOnlyGh(stackRoutes(child));
  assert.equal((await main(['stack', '--repo', 'microsoft/waza', '--pr', '2'],
    { runGh: fake.runGh })).output.reason, 'orphan');
  fake = readOnlyGh(stackRoutes(child, [pull(1, 'parent', SHA.a, 'main'), pull(3, 'parent', SHA.c, 'main')]));
  assert.equal((await main(['stack', '--repo', 'microsoft/waza', '--pr', '2'],
    { runGh: fake.runGh })).output.reason, 'ambiguous-parent');
});

test('stack reports independent and fork dependency-only PRs', async () => {
  const independent = pull(2, 'child', SHA.b, 'main');
  let fake = readOnlyGh(stackRoutes(independent));
  assert.equal((await main(['stack', '--repo', 'microsoft/waza', '--pr', '2'],
    { runGh: fake.runGh })).output.kind, 'independent');
  const fork = pull(3, 'fork', SHA.c, 'feature', 'octo/waza');
  fake = readOnlyGh(stackRoutes(fork));
  const output = (await main(['stack', '--repo', 'microsoft/waza', '--pr', '3'],
    { runGh: fake.runGh })).output;
  assert.equal(output.kind, 'dependency-only');
  assert.equal(output.ok, true);
});

test('evaluate blocks stacked PRs before reading unprotected-base rules', async () => {
  const child = pull(2, 'child', SHA.b, 'parent');
  child.state = 'open';
  child.base.sha = SHA.c;
  child.draft = false;
  child.labels = [];
  child.mergeable = true;
  child.mergeable_state = 'clean';
  const routes = {
    'repos/microsoft/waza': { full_name: 'microsoft/waza', default_branch: 'main' },
    'repos/microsoft/waza/pulls/2': child,
  };
  const fake = readOnlyGh(routes);
  const output = await main([
    'evaluate', '--repo', 'microsoft/waza', '--pr', '2', '--epoch', '2',
  ], { runGh: fake.runGh });
  assert.equal(output.output.reason, 'stacked-not-root');
  assert.equal(output.exitCode, 2);
  assert.equal(fake.calls.some((args) => args.join(' ').includes('rules/branches')), false);
  assert.equal(fake.calls.some((args) => args.join(' ').includes('pulls?state=open')), false);
});

test('stack cycle guard terminates native walks', async () => {
  const a = pull(1, 'a', SHA.a, 'b');
  const b = pull(2, 'b', SHA.b, 'a');
  const fake = readOnlyGh(stackRoutes(a, [a, b]));
  const output = (await main(['stack', '--repo', 'microsoft/waza', '--pr', '1'],
    { runGh: fake.runGh })).output;
  assert.equal(output.reason, 'cycle');
  assert.equal(output.ok, false);
});

function landedParentRoutes(routes) {
  routes['repos/microsoft/waza/pulls/1'] = { number: 1, merged: true, merge_commit_sha: SHA.e };
  routes[`repos/microsoft/waza/compare/${SHA.e}...${SHA.a}`] = { status: 'ahead' };
  return routes;
}

test('retarget validation compares content and reports parent changes', async () => {
  const root = pull(2, 'child', SHA.b, 'main');
  const routes = landedParentRoutes(stackRoutes(root));
  routes['repos/microsoft/waza/git/ref/heads/main'] = { object: { sha: SHA.a } };
  const childOnly = change('shared.txt', '@@ -3,2 +3,3 @@\n a\n+child');
  routes[`repos/microsoft/waza/compare/${SHA.c}...${SHA.b}`] = { files: [childOnly] };
  routes[`repos/microsoft/waza/compare/${SHA.a}...${SHA.b}`] =
    { files: [change('shared.txt', '@@ -3,2 +3,3 @@\n a\n+child')] };
  const args = ['stack', '--repo', 'microsoft/waza', '--pr', '2', '--parent-pr', '1', '--retarget-from', SHA.c,
    '--retarget-head', SHA.b];
  Object.assign(routes, treeRoute(SHA.b, { 'shared.txt': '100644' }), treeRoute(SHA.a, { 'shared.txt': '100644' }),
    treeRoute(SHA.c, { 'shared.txt': '100644' }));
  let output = (await main(args, { runGh: readOnlyGh(routes).runGh })).output;
  assert.equal(output.ok, true);
  assert.equal(output.reason, 'parent-landed');
  routes[`repos/microsoft/waza/compare/${SHA.a}...${SHA.b}`] =
    { files: [change('shared.txt', '@@ -3,2 +3,4 @@\n a\n+parent\n+child')] };
  output = (await main(args, { runGh: readOnlyGh(routes).runGh })).output;
  assert.equal(output.reason, 'retarget-diff-mismatch');
  assert.deepEqual(output.extras, ['shared.txt']);
  routes[`repos/microsoft/waza/compare/${SHA.a}...${SHA.b}`] =
    { files: [childOnly, change('parent.txt', '@@ -0,0 +1 @@\n+p', 'added')] };
  output = (await main(args, { runGh: readOnlyGh(routes).runGh })).output;
  assert.deepEqual(output.extras, ['parent.txt']);
  routes[`repos/microsoft/waza/compare/${SHA.c}...${SHA.b}`] =
    { files: [childOnly, change('child2.txt', '@@ -0,0 +1 @@\n+c', 'added')] };
  routes[`repos/microsoft/waza/compare/${SHA.a}...${SHA.b}`] = { files: [childOnly] };
  output = (await main(args, { runGh: readOnlyGh(routes).runGh })).output;
  assert.equal(output.reason, 'retarget-diff-mismatch');
  assert.deepEqual(output.extras, []);
  assert.deepEqual(output.missing, ['child2.txt']);
  await assert.rejects(main(['stack', '--repo', 'microsoft/waza', '--pr', '2', '--retarget-from', SHA.c],
    { runGh: readOnlyGh(routes).runGh }), /--retarget-from requires --parent-pr/);
});

test('retarget pins the pre-retarget child head so dropped child changes are detected', async () => {
  const root = pull(2, 'child', SHA.b, 'main');
  const routes = landedParentRoutes(stackRoutes(root));
  routes['repos/microsoft/waza/git/ref/heads/main'] = { object: { sha: SHA.a } };
  const kept = change('kept.txt', '@@ -1,2 +1,3 @@\n a\n+kept');
  routes[`repos/microsoft/waza/compare/${SHA.c}...${SHA.d}`] =
    { files: [kept, change('dropped.txt', '@@ -0,0 +1 @@\n+d', 'added')] };
  routes[`repos/microsoft/waza/compare/${SHA.c}...${SHA.b}`] = { files: [kept] };
  routes[`repos/microsoft/waza/compare/${SHA.a}...${SHA.b}`] = { files: [kept] };
  const { output, exitCode } = await main(['stack', '--repo', 'microsoft/waza', '--pr', '2', '--parent-pr', '1',
    '--retarget-from', SHA.c, '--retarget-head', SHA.d], { runGh: readOnlyGh(routes).runGh });
  assert.equal(output.reason, 'retarget-diff-mismatch');
  assert.deepEqual(output.missing, ['dropped.txt']);
  assert.equal(exitCode, 2);
  await assert.rejects(main(['stack', '--repo', 'microsoft/waza', '--pr', '2', '--parent-pr', '1',
    '--retarget-from', SHA.c], { runGh: readOnlyGh(routes).runGh }), /must be given together/);
});

test('evaluate aggregates required-status rules from every page of branch rules', async () => {
  const pageOne = [{ type: 'pull_request', parameters: {} }, { type: 'required_status_checks', parameters: {
    strict_required_status_checks_policy: false, required_status_checks: [{ context: 'build' }] } }];
  const pageTwo = [{ type: 'required_status_checks', parameters: {
    strict_required_status_checks_policy: true, required_status_checks: [{ context: 'late' }] } }];
  const routes = evaluationRoutes({ routes: { 'repos/microsoft/waza/rules/branches/main': [pageOne, pageTwo] } });
  const fake = readOnlyGh(routes);
  const { output } = await main(['evaluate', '--repo', 'microsoft/waza', '--pr', '1328', '--epoch', '2',
    '--lane-pr', '1328', '--expected-head', SHA.b, '--expected-base', SHA.a, '--reviewed-head', SHA.b],
  { runGh: fake.runGh });
  assert.deepEqual(output.required, [{ context: 'build', state: 'success' }, { context: 'late', state: 'missing' }]);
  assert.equal(output.strict, true);
  assert.equal(output.decision, 'wait');
  const rulesCall = fake.calls.find((args) => args.join(' ').includes('rules/branches'));
  assert.ok(rulesCall.includes('--paginate') && rulesCall.includes('--slurp'), rulesCall.join(' '));
});

test('retarget blocks when the comparison file list reaches the API cap', async () => {
  const root = pull(2, 'child', SHA.b, 'main');
  const routes = stackRoutes(root);
  routes['repos/microsoft/waza/git/ref/heads/main'] = { object: { sha: SHA.a } };
  routes[`repos/microsoft/waza/compare/${SHA.a}...${SHA.b}`] = {
    files: Array.from({ length: 300 }, (_, index) => ({ filename: `file-${index}.txt` })),
  };
  routes[`repos/microsoft/waza/compare/${SHA.c}...${SHA.b}`] = { files: [] };
  const output = await main(['stack', '--repo', 'microsoft/waza', '--pr', '2', '--parent-pr', '1',
    '--retarget-from', SHA.c, '--retarget-head', SHA.b], { runGh: readOnlyGh(routes).runGh });
  assert.equal(output.output.reason, 'retarget-compare-incomplete');
  assert.equal(output.exitCode, 2);
});

test('post-retarget validation rejects a child that still targets its open parent', async () => {
  const child = pull(2, 'child', SHA.b, 'parent');
  const parent = pull(1, 'parent', SHA.a, 'main');
  const routes = stackRoutes(child, [child, parent]);
  routes['repos/microsoft/waza/pulls/1'] = parent;
  const fake = readOnlyGh(routes);
  const { output, exitCode } = await main(['stack', '--repo', 'microsoft/waza', '--pr', '2', '--parent-pr', '1',
    '--retarget-from', SHA.a, '--retarget-head', SHA.b], { runGh: fake.runGh });
  assert.equal(output.ok, false);
  assert.equal(output.reason, 'not-retargeted');
  assert.equal(exitCode, 2);
  assert.equal(fake.calls.some((args) => args.join(' ').includes('/compare/')), false);
});

test('post-retarget validation never succeeds for a fork-head dependency', async () => {
  const fork = pull(3, 'fork', SHA.c, 'parent', 'octo/waza');
  const fake = readOnlyGh(stackRoutes(fork));
  const { output, exitCode } = await main(['stack', '--repo', 'microsoft/waza', '--pr', '3', '--parent-pr', '1',
    '--retarget-from', SHA.a, '--retarget-head', SHA.b], { runGh: fake.runGh });
  assert.equal(output.kind, 'dependency-only');
  assert.equal(output.ok, false);
  assert.equal(output.reason, 'retarget-not-native');
  assert.equal(exitCode, 2);
  const plain = await main(['stack', '--repo', 'microsoft/waza', '--pr', '3'], { runGh: readOnlyGh(stackRoutes(fork)).runGh });
  assert.equal(plain.output.ok, true);
  assert.equal(plain.output.kind, 'dependency-only');
});

test('stack requires an explicit parent to have landed after default retarget', async () => {
  const child = pull(2, 'child', SHA.b, 'main');
  const routes = stackRoutes(child);
  routes['repos/microsoft/waza/pulls/1'] = { number: 1, merged: false };
  const fake = readOnlyGh(routes);
  const output = (await main(['stack', '--repo', 'microsoft/waza', '--pr', '2', '--parent-pr', '1'],
    { runGh: fake.runGh })).output;
  assert.equal(output.reason, 'parent-not-landed');
  assert.equal(output.ok, false);
});

test('evaluate rejects unreadable protection and accepts review across a base-only refresh', async () => {
  const reviewedSet = { files: [change('a.go', '@@ -1,2 +1,3 @@\n x\n+y')] };
  const routes = (current) => evaluationRoutes({ routes: {
    [`repos/microsoft/waza/compare/${SHA.d}...${SHA.b}`]: { status: 'ahead' },
    [`repos/microsoft/waza/compare/${SHA.a}...${SHA.d}`]: reviewedSet,
    [`repos/microsoft/waza/compare/${SHA.a}...${SHA.b}`]: { behind_by: 0, status: 'ahead', files: [current] },
    ...treeRoute(SHA.d, { 'a.go': '100644' }),
    ...treeRoute(SHA.b, { 'a.go': '100644' }),
    ...treeRoute(SHA.a, { 'a.go': '100644' }),
  } });
  const args = [
    'evaluate', '--repo', 'microsoft/waza', '--pr', '1328', '--epoch', '2',
    '--lane-pr', '1328', '--expected-head', SHA.b, '--expected-base', SHA.a,
    '--reviewed-head', SHA.d,
  ];
  const covered = await main(args, { runGh: readOnlyGh(routes(change('a.go', '@@ -1,2 +1,3 @@\n x\n+y'))).runGh });
  assert.equal(covered.output.decision, 'merge-ready');
  const changed = await main(args, { runGh: readOnlyGh(routes(change('a.go', '@@ -7,2 +7,3 @@\n x\n+y'))).runGh });
  assert.equal(changed.output.reason, 'review-stale');
  assert.equal(changed.exitCode, 2);
  await assert.rejects(main([
    'evaluate', '--repo', 'microsoft/waza', '--pr', '1328', '--epoch', '2',
    '--lane-pr', 'none',
  ], { runGh: readOnlyGh({
    ...evaluationRoutes(),
    'repos/microsoft/waza/rules/branches/main': [{ type: 'required_pull_request_reviews' }],
  }).runGh }), /required_status_checks/);
});

test('mode-only changes invalidate review coverage and retarget validation', async () => {
  const set = { files: [change('run.sh', '@@ -0,0 +1 @@\n+echo', 'added')] };
  const evaluateRoutes = (currentMode, truncated = false) => evaluationRoutes({ routes: {
    [`repos/microsoft/waza/compare/${SHA.d}...${SHA.b}`]: { status: 'ahead' },
    [`repos/microsoft/waza/compare/${SHA.a}...${SHA.d}`]: set,
    [`repos/microsoft/waza/compare/${SHA.a}...${SHA.b}`]: { behind_by: 0, status: 'ahead', files: set.files },
    ...treeRoute(SHA.d, { 'run.sh': '100644' }),
    ...treeRoute(SHA.b, { 'run.sh': currentMode }, truncated),
    ...treeRoute(SHA.a, {}),
  } });
  const args = ['evaluate', '--repo', 'microsoft/waza', '--pr', '1328', '--epoch', '2', '--lane-pr', '1328',
    '--expected-head', SHA.b, '--expected-base', SHA.a, '--reviewed-head', SHA.d];
  assert.equal((await main(args, { runGh: readOnlyGh(evaluateRoutes('100644')).runGh })).output.decision, 'merge-ready');
  const executable = await main(args, { runGh: readOnlyGh(evaluateRoutes('100755')).runGh });
  assert.equal(executable.output.reason, 'review-stale');
  assert.equal(executable.exitCode, 2);
  const truncated = await main(args, { runGh: readOnlyGh(evaluateRoutes('100644', true)).runGh });
  assert.equal(truncated.output.reason, 'review-compare-incomplete');

  const root = pull(2, 'child', SHA.b, 'main');
  const routes = landedParentRoutes(stackRoutes(root));
  routes['repos/microsoft/waza/git/ref/heads/main'] = { object: { sha: SHA.a } };
  routes[`repos/microsoft/waza/compare/${SHA.c}...${SHA.d}`] = set;
  routes[`repos/microsoft/waza/compare/${SHA.a}...${SHA.b}`] = set;
  Object.assign(routes, treeRoute(SHA.d, { 'run.sh': '100644' }), treeRoute(SHA.b, { 'run.sh': '120000' }),
    treeRoute(SHA.a, {}), treeRoute(SHA.c, {}));
  const retarget = await main(['stack', '--repo', 'microsoft/waza', '--pr', '2', '--parent-pr', '1',
    '--retarget-from', SHA.c, '--retarget-head', SHA.d], { runGh: readOnlyGh(routes).runGh });
  assert.equal(retarget.output.reason, 'retarget-diff-mismatch');
  assert.deepEqual(retarget.output.entryChanged, ['run.sh']);
  assert.equal(retarget.exitCode, 2);
});

test('mode checks fail closed on tree gaps and skip trees for conclusive patch changes', async () => {
  const ahead = { status: 'ahead' };
  const added = { files: [change('run.sh', '@@ -0,0 +1 @@\n+echo', 'added')] };
  const noBase = { reviewedBaseModes: modes({}), currentBaseModes: modes({}) };
  const oldBase = { reviewedBaseModes: modes({ 'old.sh': '100644' }), currentBaseModes: modes({ 'old.sh': '100644' }) };
  assert.equal(reviewCover(SHA.d, SHA.b, { ancestry: ahead, reviewed: added, current: added,
    reviewedModes: modes({}), currentModes: modes({}), ...noBase }), false);
  const removed = { files: [change('old.sh', '@@ -1 +0,0 @@\n-echo', 'removed')] };
  assert.equal(reviewCover(SHA.d, SHA.b, { ancestry: ahead, reviewed: removed, current: removed,
    reviewedModes: modes({}), currentModes: modes({}), ...oldBase }), true);
  assert.equal(reviewCover(SHA.d, SHA.b, { ancestry: ahead, reviewed: removed, current: removed,
    reviewedModes: modes({}), currentModes: modes({ 'old.sh': '100644' }), ...oldBase }), false);
  assert.equal(reviewCover(SHA.d, SHA.b, { ancestry: ahead, reviewed: removed, current: removed,
    reviewedModes: modes({}), currentModes: modes({}), ...noBase }), false);
  const routes = evaluationRoutes({ routes: {
    [`repos/microsoft/waza/compare/${SHA.d}...${SHA.b}`]: { status: 'ahead' },
    [`repos/microsoft/waza/compare/${SHA.a}...${SHA.d}`]: added,
    [`repos/microsoft/waza/compare/${SHA.a}...${SHA.b}`]: { behind_by: 0, status: 'ahead',
      files: [change('run.sh', '@@ -0,0 +1 @@\n+other', 'added')] },
  } });
  const fake = readOnlyGh(routes);
  const output = await main(['evaluate', '--repo', 'microsoft/waza', '--pr', '1328', '--epoch', '2', '--lane-pr', '1328',
    '--expected-head', SHA.b, '--expected-base', SHA.a, '--reviewed-head', SHA.d], { runGh: fake.runGh });
  assert.equal(output.output.reason, 'review-stale');
  assert.equal(fake.calls.some((args) => args.join(' ').includes('/git/trees/')), false);
});

test('merged reconciliation requires the admitted head', async () => {
  const merged = baseEvidence({ merged: true, mergeCommit: SHA.c, parent0: SHA.a });
  const other = decide(merged, ownLane({ expectedHead: SHA.e }));
  assert.equal(other.decision, 'merged-head-mismatch');
  assert.equal(decide(merged, { epoch: 2, lanePr: 1328, expectedBase: SHA.a }).reason, 'expected-head-missing');
  const routes = evaluationRoutes({ pr: { state: 'closed', merged: true, merge_commit_sha: SHA.c } });
  routes[`repos/microsoft/waza/git/commits/${SHA.c}`] = { parents: [{ sha: SHA.a }] };
  const result = await main(['evaluate', '--repo', 'microsoft/waza', '--pr', '1328', '--epoch', '2',
    '--lane-pr', '1328', '--expected-head', SHA.e, '--expected-base', SHA.a], { runGh: readOnlyGh(routes).runGh });
  assert.equal(result.output.decision, 'merged-head-mismatch');
  assert.equal(result.exitCode, 2);
});

test('evaluate blocks review coverage it cannot verify through main', async () => {
  const binary = { filename: 'bin', status: 'modified' };
  const routes = evaluationRoutes({ routes: {
    [`repos/microsoft/waza/compare/${SHA.d}...${SHA.b}`]: { status: 'ahead' },
    [`repos/microsoft/waza/compare/${SHA.a}...${SHA.d}`]: { files: [binary] },
    [`repos/microsoft/waza/compare/${SHA.a}...${SHA.b}`]: { behind_by: 0, status: 'ahead', files: [binary] },
  } });
  const output = await main([
    'evaluate', '--repo', 'microsoft/waza', '--pr', '1328', '--epoch', '2',
    '--lane-pr', '1328', '--expected-head', SHA.b, '--expected-base', SHA.a,
    '--reviewed-head', SHA.d,
  ], { runGh: readOnlyGh(routes).runGh });
  assert.equal(output.output.reason, 'review-compare-incomplete');
  assert.equal(output.output.reviewComparisonIssue, 'patch unavailable for bin');
  assert.equal(output.exitCode, 2);
});

test('evaluate waits on unknown mergeability through main', async () => {
  const routes = evaluationRoutes({ pr: { mergeable: null, mergeable_state: 'unknown' } });
  const output = await main([
    'evaluate', '--repo', 'microsoft/waza', '--pr', '1328', '--epoch', '2', '--lane-pr', 'none',
  ], { runGh: readOnlyGh(routes).runGh });
  assert.equal(output.output.decision, 'wait');
  assert.equal(output.output.reason, 'mergeability-unknown');
  assert.equal(output.exitCode, 2);
});

test('CLI emits one JSON error object and exits 1 for unreadable input', () => {
  const result = spawnSync(process.execPath, [path.join(__dirname, 'merge-lane.cjs'), 'unknown'], {
    encoding: 'utf8',
  });
  assert.equal(result.status, 1);
  assert.equal(result.stderr, '');
  assert.equal(result.stdout.trim().split('\n').length, 1);
  assert.deepEqual(JSON.parse(result.stdout).decision, 'error');
});

test('summarizeChecks resolves each producer independently and fails closed on indistinguishable ones', () => {
  const failedA = { id: 1, name: 'build', app: { id: 7 }, status: 'completed', conclusion: 'failure',
    check_suite: { id: 100 } };
  const passedB = { id: 2, name: 'build', app: { id: 7 }, status: 'completed', conclusion: 'success',
    check_suite: { id: 200 } };
  const rerunA = { ...failedA, id: 3, conclusion: 'success' };
  // A newer success from another workflow (check suite) does not hide this workflow's failure.
  assert.deepEqual(summarizeChecks(['build'], [failedA, passedB], []), [{ context: 'build', state: 'failed' }]);
  assert.deepEqual(summarizeChecks([{ context: 'build', integration_id: 7 }], [failedA, passedB], []),
    [{ context: 'build', state: 'failed' }]);
  // A rerun within the same suite does replace the failure.
  assert.deepEqual(summarizeChecks(['build'], [failedA, passedB, rerunA], []), [{ context: 'build', state: 'success' }]);
  // Without a readable suite the producers cannot be told apart, so the earlier failure still counts.
  const noSuite = [{ ...failedA, check_suite: undefined }, { ...rerunA, check_suite: undefined }];
  assert.deepEqual(summarizeChecks(['build'], noSuite, []), [{ context: 'build', state: 'failed' }]);
});

test('summarizeChecks treats check context case variants as blockers, never as satisfaction', () => {
  const run = (id, name, conclusion) => ({ id, name, status: 'completed', conclusion, check_suite: { id } });
  assert.deepEqual(summarizeChecks(['Lint'], [run(1, 'lint', 'success')], []), [{ context: 'Lint', state: 'missing' }]);
  assert.deepEqual(summarizeChecks(['Lint'], [run(1, 'LINT', 'failure'), run(2, 'Lint', 'success')], []),
    [{ context: 'Lint', state: 'failed' }]);
  assert.deepEqual(summarizeChecks(['Lint'], [], [{ id: 1, context: 'lint', state: 'failure' },
    { id: 2, context: 'Lint', state: 'success' }]), [{ context: 'Lint', state: 'failed' }]);
});

test('merge-ready requires GitHub mergeable_state to agree or be explained by the approval rule', () => {
  const blocked = { mergeableState: 'blocked', approvalRequired: true, reviewDecision: null, unverifiedRules: [] };
  const lane = ownLane({ reviewEvidence: 'https://example.test/review' });
  const ready = decide(baseEvidence(blocked), lane);
  assert.equal(ready.decision, 'merge-ready');
  assert.equal(ready.githubBlockedBy, 'review-approval');
  assert.equal(decide(baseEvidence({ mergeableState: 'unstable' }), ownLane()).githubBlockedBy, 'none');
  for (const overrides of [
    { approvalRequired: false },
    { reviewDecision: 'APPROVED' },
    { unverifiedRules: ['required_deployments'] },
    { mergeableState: 'behind' },
    { mergeableState: 'draft' },
  ]) {
    const output = decide(baseEvidence({ ...blocked, ...overrides }), lane);
    assert.equal(output.decision, 'blocked', JSON.stringify(overrides));
    assert.equal(output.reason, 'github-merge-state-disagrees', JSON.stringify(overrides));
  }
});

test('GitHub required-check rollup must agree with the evaluator', () => {
  const lane = ownLane();
  assert.equal(decide(baseEvidence({ githubRequired: [{ context: 'Build', state: 'failed' }] }), lane).reason,
    'github-required-check-failed');
  assert.equal(decide(baseEvidence({ githubRequired: [{ context: 'Build', state: 'failed' }] }),
    { epoch: 2, lanePr: null }).reason, 'github-required-check-failed');
  const pending = decide(baseEvidence({ githubRequired: [{ context: 'other', state: 'pending' }] }), lane);
  assert.equal(pending.decision, 'wait');
  assert.deepEqual(pending.pending, ['other']);
});

const evaluateArgs = (extra = []) => ['evaluate', '--repo', 'microsoft/waza', '--pr', '1328', '--epoch', '2',
  '--lane-pr', '1328', '--expected-head', SHA.b, '--expected-base', SHA.a, '--reviewed-head', SHA.b, ...extra];

test('evaluate reads every producer and GitHub blocked state through main', async () => {
  const rules = [
    { type: 'required_status_checks', parameters: { strict_required_status_checks_policy: true,
      required_status_checks: [{ context: 'build', integration_id: 7 }] } },
    { type: 'pull_request', parameters: { required_approving_review_count: 1 } },
  ];
  const routes = evaluationRoutes({ pr: { mergeable_state: 'blocked' }, routes: {
    'repos/microsoft/waza/rules/branches/main': rules,
    [`repos/microsoft/waza/commits/${SHA.b}/check-runs`]: [{ check_runs: [
      { id: 1, name: 'build', app: { id: 7 }, status: 'completed', conclusion: 'failure', check_suite: { id: 10 } },
      { id: 2, name: 'build', app: { id: 7 }, status: 'completed', conclusion: 'success', check_suite: { id: 20 } },
    ] }],
  } });
  routes.graphql.data.repository.pullRequest.reviewDecision = 'REVIEW_REQUIRED';
  const fake = readOnlyGh(routes);
  let output = (await main(evaluateArgs(), { runGh: fake.runGh })).output;
  assert.equal(output.reason, 'required-check-failed');
  assert.equal(fake.calls.some((args) => args.some((arg) => String(arg).endsWith('check-runs?filter=all&per_page=100'))), true);
  routes[`repos/microsoft/waza/commits/${SHA.b}/check-runs`][0].check_runs[0].id = 3;
  routes[`repos/microsoft/waza/commits/${SHA.b}/check-runs`][0].check_runs[0].check_suite.id = 20;
  routes[`repos/microsoft/waza/commits/${SHA.b}/check-runs`][0].check_runs[0].conclusion = 'success';
  output = (await main(evaluateArgs(['--review-evidence', 'https://example.test/r']),
    { runGh: readOnlyGh(routes).runGh })).output;
  assert.equal(output.decision, 'merge-ready');
  assert.equal(output.githubBlockedBy, 'review-approval');
  routes.rollup = rollup([{ context: 'build', state: 'FAILURE' }]);
  output = (await main(evaluateArgs(['--review-evidence', 'https://example.test/r']),
    { runGh: readOnlyGh(routes).runGh })).output;
  assert.equal(output.reason, 'github-required-check-failed');
  routes.rollup = rollup([{ context: 'build', state: 'SUCCESS' }]);
  routes['repos/microsoft/waza/rules/branches/main'] = [rules[0]];
  output = (await main(evaluateArgs(['--review-evidence', 'https://example.test/r']),
    { runGh: readOnlyGh(routes).runGh })).output;
  assert.equal(output.reason, 'github-merge-state-disagrees');
});

test('evaluate fails closed on partial check-run reads and an unpinned rollup head', async () => {
  let routes = evaluationRoutes();
  routes[`repos/microsoft/waza/commits/${SHA.b}/check-runs`] = [{ total_count: 2,
    check_runs: [{ id: 1, name: 'build', status: 'completed', conclusion: 'success', check_suite: { id: 1 } }] }];
  let result = await main(evaluateArgs(), { runGh: readOnlyGh(routes).runGh }).catch((error) => error);
  assert.match(result.message, /check-runs read is partial/);
  routes = evaluationRoutes();
  routes.rollup = rollup([{ context: 'build', state: 'SUCCESS' }], SHA.c);
  result = await main(evaluateArgs(), { runGh: readOnlyGh(routes).runGh }).catch((error) => error);
  assert.match(result.message, /rollup head is unreadable/);
});

test('evaluate canonicalizes SHA, repository and label case', async () => {
  const routes = evaluationRoutes({ pr: { head: { ref: 'lane', sha: SHA.b, repo: { full_name: 'microsoft/waza' } },
    labels: [{ name: 'HOLD' }] } });
  let output = (await main(['evaluate', '--repo', 'Microsoft/Waza', '--pr', '1328', '--epoch', '2',
    '--lane-pr', '1328', '--expected-head', SHA.b.toUpperCase(), '--expected-base', SHA.a.toUpperCase(),
    '--reviewed-head', SHA.b.toUpperCase()], { runGh: readOnlyGh(routes).runGh })).output;
  assert.equal(output.reason, 'hold-label');
  routes['repos/microsoft/waza/pulls/1328'].labels = [];
  output = (await main(['evaluate', '--repo', 'Microsoft/Waza', '--pr', '1328', '--epoch', '2',
    '--lane-pr', '1328', '--expected-head', SHA.b.toUpperCase(), '--expected-base', SHA.a.toUpperCase(),
    '--reviewed-head', SHA.b.toUpperCase()], { runGh: readOnlyGh(routes).runGh })).output;
  assert.equal(output.decision, 'merge-ready');
  assert.equal(output.crossRepoHead, undefined);
  const merged = decide(baseEvidence({ merged: true, mergeCommit: SHA.c, parent0: SHA.a }),
    ownLane({ expectedHead: SHA.b, expectedBase: SHA.a }));
  assert.equal(merged.decision, 'merged');
  routes['repos/microsoft/waza'] = { full_name: 'other/waza', default_branch: 'main' };
  const error = await main(evaluateArgs(), { runGh: readOnlyGh(routes).runGh }).catch((caught) => caught);
  assert.match(error.message, /does not match --repo/);
});

test('stack compares repository and parent head identity case-insensitively', async () => {
  const child = pull(2, 'child', SHA.b, 'parent');
  const parent = pull(1, 'parent', SHA.a, 'main');
  const fake = readOnlyGh(stackRoutes(child, [child, parent]));
  const good = await main(['stack', '--repo', 'Microsoft/Waza', '--pr', '2', '--parent-head', SHA.a.toUpperCase()],
    { runGh: fake.runGh });
  assert.equal(good.output.kind, 'native-stack');
  assert.equal(good.output.ok, true);
  const moved = await main(['stack', '--repo', 'MICROSOFT/waza', '--pr', '2', '--parent-head', SHA.c],
    { runGh: fake.runGh });
  assert.equal(moved.output.reason, 'parent-moved');
});

test('evaluate fails closed on partial GraphQL pages and partial pull request objects', async () => {
  let routes = evaluationRoutes();
  delete routes.graphql.data.repository.pullRequest.reviewThreads.pageInfo;
  let error = await main(evaluateArgs(), { runGh: readOnlyGh(routes).runGh }).catch((caught) => caught);
  assert.match(error.message, /reviewThreads pageInfo is unreadable/);
  routes = evaluationRoutes();
  delete routes.rollup.data.repository.object.statusCheckRollup.contexts.pageInfo;
  error = await main(evaluateArgs(), { runGh: readOnlyGh(routes).runGh }).catch((caught) => caught);
  assert.match(error.message, /required check rollup pageInfo is unreadable/);
  routes = evaluationRoutes();
  let page = 0;
  routes.graphql = () => {
    page += 1;
    return { data: { repository: { pullRequest: {
      reviewDecision: page === 1 ? 'CHANGES_REQUESTED' : null,
      reviewThreads: { pageInfo: { hasNextPage: page === 1, endCursor: page === 1 ? 'c1' : null }, nodes: [] },
    } } } };
  };
  error = await main(evaluateArgs(), { runGh: readOnlyGh(routes).runGh }).catch((caught) => caught);
  assert.match(error.message, /reviewDecision is unreadable or changed between pages/);
  for (const field of ['labels', 'draft', 'merged', 'state']) {
    routes = evaluationRoutes();
    delete routes['repos/microsoft/waza/pulls/1328'][field];
    error = await main(evaluateArgs(), { runGh: readOnlyGh(routes).runGh }).catch((caught) => caught);
    assert.match(error.message, /pull request (labels|draft\/merged|state) (are|is) unreadable/, field);
  }
});

test('evaluate canonicalizes API SHA case and a trailing repository slash', async () => {
  const routes = evaluationRoutes({ baseSha: SHA.a.toUpperCase(),
    pr: { head: { ref: 'lane', sha: SHA.b.toUpperCase(), repo: { full_name: 'microsoft/waza' } } } });
  const output = (await main(['evaluate', '--repo', 'microsoft/waza/', '--pr', '1328', '--epoch', '2',
    '--lane-pr', '1328', '--expected-head', SHA.b, '--expected-base', SHA.a, '--reviewed-head', SHA.b],
  { runGh: readOnlyGh(routes).runGh })).output;
  assert.equal(output.decision, 'merge-ready');
  assert.equal(output.matchHeadCommit, SHA.b);
});

test('base-side mode changes invalidate review coverage and retarget validation', async () => {
  const edit = { files: [change('run.sh', '@@ -1,2 +1,3 @@\n x\n+y')] };
  const renamed = { files: [{ ...change('new.sh', '@@ -1,2 +1,3 @@\n x\n+y', 'renamed'), previous_filename: 'old.sh' }] };
  const ahead = { status: 'ahead' };
  const heads = { reviewedModes: modes({ 'new.sh': '100644' }), currentModes: modes({ 'new.sh': '100644' }) };
  assert.equal(reviewCover(SHA.d, SHA.b, { ancestry: ahead, reviewed: renamed, current: renamed, ...heads,
    reviewedBaseModes: modes({ 'old.sh': '100644' }), currentBaseModes: modes({ 'old.sh': '100644' }) }), true);
  assert.equal(reviewCover(SHA.d, SHA.b, { ancestry: ahead, reviewed: renamed, current: renamed, ...heads,
    reviewedBaseModes: modes({ 'old.sh': '100644' }), currentBaseModes: modes({ 'old.sh': '100755' }) }), false);
  // The refreshed base made run.sh executable while both heads keep 100644: the PR now removes the bit.
  const routes = evaluationRoutes({ routes: {
    [`repos/microsoft/waza/compare/${SHA.d}...${SHA.b}`]: { status: 'ahead' },
    [`repos/microsoft/waza/compare/${SHA.a}...${SHA.d}`]: { ...edit, merge_base_commit: { sha: SHA.c } },
    [`repos/microsoft/waza/compare/${SHA.a}...${SHA.b}`]: { behind_by: 0, status: 'ahead', files: edit.files },
    ...treeRoute(SHA.d, { 'run.sh': '100644' }),
    ...treeRoute(SHA.b, { 'run.sh': '100644' }),
    ...treeRoute(SHA.c, { 'run.sh': '100644' }),
    ...treeRoute(SHA.a, { 'run.sh': '100755' }),
  } });
  const args = evaluateArgs();
  args[args.indexOf('--reviewed-head') + 1] = SHA.d;
  let output = (await main(args, { runGh: readOnlyGh(routes).runGh })).output;
  assert.equal(output.reason, 'review-stale');
  Object.assign(routes, treeRoute(SHA.a, { 'run.sh': '100644' }));
  output = (await main(args, { runGh: readOnlyGh(routes).runGh })).output;
  assert.equal(output.decision, 'merge-ready');

  const root = pull(2, 'child', SHA.b, 'main');
  const stack = landedParentRoutes(stackRoutes(root));
  stack['repos/microsoft/waza/git/ref/heads/main'] = { object: { sha: SHA.a } };
  stack[`repos/microsoft/waza/compare/${SHA.c}...${SHA.d}`] = edit;
  stack[`repos/microsoft/waza/compare/${SHA.a}...${SHA.b}`] = edit;
  Object.assign(stack, treeRoute(SHA.d, { 'run.sh': '100644' }), treeRoute(SHA.b, { 'run.sh': '100644' }),
    treeRoute(SHA.c, { 'run.sh': '100644' }), treeRoute(SHA.a, { 'run.sh': '100755' }));
  const retarget = await main(['stack', '--repo', 'microsoft/waza', '--pr', '2', '--parent-pr', '1',
    '--retarget-from', SHA.c, '--retarget-head', SHA.d], { runGh: readOnlyGh(stack).runGh });
  assert.equal(retarget.output.reason, 'retarget-diff-mismatch');
  assert.deepEqual(retarget.output.entryChanged, ['run.sh']);
});

test('a newer run of the same workflow that renames a job does not erase the required result', () => {
  // Live shape on microsoft/waza: an "edited" run of the same workflow renames and skips Lint so it
  // does not supersede the required result; GitHub resolves required checks by latest run of the name.
  const runs = [
    { id: 1, name: 'Lint', app: { id: 15368 }, status: 'completed', conclusion: 'success', check_suite: { id: 10 } },
    { id: 2, name: 'PR metadata (Lint not selected)', app: { id: 15368 }, status: 'completed',
      conclusion: 'skipped', check_suite: { id: 20 } },
  ];
  assert.deepEqual(summarizeChecks([{ context: 'Lint', integration_id: 15368 }], runs, []),
    [{ context: 'Lint', state: 'success' }]);
  const pendingRerun = { id: 3, name: 'Lint', app: { id: 15368 }, status: 'queued', conclusion: null,
    check_suite: { id: 20 } };
  assert.deepEqual(summarizeChecks([{ context: 'Lint', integration_id: 15368 }], [...runs, pendingRerun], []),
    [{ context: 'Lint', state: 'pending' }]);
});

test('upstream edits outside the PR hunks invalidate review coverage and retarget validation', async () => {
  const edit = { files: [change('shared.go', '@@ -1,2 +1,3 @@\n x\n+y')] };
  const routes = evaluationRoutes({ routes: {
    [`repos/microsoft/waza/compare/${SHA.d}...${SHA.b}`]: { status: 'ahead' },
    [`repos/microsoft/waza/compare/${SHA.a}...${SHA.d}`]: { ...edit, merge_base_commit: { sha: SHA.c } },
    [`repos/microsoft/waza/compare/${SHA.a}...${SHA.b}`]: { behind_by: 0, status: 'ahead', files: edit.files },
    ...treeRoute(SHA.d, { 'shared.go': { mode: '100644', blob: 'reviewed' } }),
    ...treeRoute(SHA.b, { 'shared.go': { mode: '100644', blob: 'upstream-edit' } }),
    ...treeRoute(SHA.c, { 'shared.go': { mode: '100644', blob: 'base-1' } }),
    ...treeRoute(SHA.a, { 'shared.go': { mode: '100644', blob: 'base-2' } }),
  } });
  const args = evaluateArgs();
  args[args.indexOf('--reviewed-head') + 1] = SHA.d;
  assert.equal((await main(args, { runGh: readOnlyGh(routes).runGh })).output.reason, 'review-stale');
  Object.assign(routes, treeRoute(SHA.b, { 'shared.go': { mode: '100644', blob: 'reviewed' } }),
    treeRoute(SHA.a, { 'shared.go': { mode: '100644', blob: 'base-1' } }));
  assert.equal((await main(args, { runGh: readOnlyGh(routes).runGh })).output.decision, 'merge-ready');

  const root = pull(2, 'child', SHA.b, 'main');
  const stack = landedParentRoutes(stackRoutes(root));
  stack['repos/microsoft/waza/git/ref/heads/main'] = { object: { sha: SHA.a } };
  stack[`repos/microsoft/waza/compare/${SHA.c}...${SHA.d}`] = edit;
  stack[`repos/microsoft/waza/compare/${SHA.a}...${SHA.b}`] = edit;
  Object.assign(stack, treeRoute(SHA.d, { 'shared.go': { mode: '100644', blob: 'child' } }),
    treeRoute(SHA.b, { 'shared.go': { mode: '100644', blob: 'child+upstream' } }),
    treeRoute(SHA.c, { 'shared.go': '100644' }), treeRoute(SHA.a, { 'shared.go': '100644' }));
  const retarget = await main(['stack', '--repo', 'microsoft/waza', '--pr', '2', '--parent-pr', '1',
    '--retarget-from', SHA.c, '--retarget-head', SHA.d], { runGh: readOnlyGh(stack).runGh });
  assert.equal(retarget.output.reason, 'retarget-diff-mismatch');
  assert.deepEqual(retarget.output.entryChanged, ['shared.go']);
});

test('required contexts reported on the test merge commit must pass', async () => {
  const merge = `repos/microsoft/waza/commits/${SHA.f}`;
  let routes = evaluationRoutes({ routes: { [`${merge}/statuses`]: [[{ id: 9, context: 'build', state: 'failure' }]] } });
  let output = (await main(evaluateArgs(), { runGh: readOnlyGh(routes).runGh })).output;
  assert.equal(output.reason, 'test-merge-check-failed');
  assert.deepEqual(output.testMergeFailed, ['build']);
  assert.equal((await main(['evaluate', '--repo', 'microsoft/waza', '--pr', '1328', '--epoch', '2', '--lane-pr', 'none'],
    { runGh: readOnlyGh(routes).runGh })).output.reason, 'test-merge-check-failed');
  routes = evaluationRoutes({ routes: { [`${merge}/check-runs`]: [{ check_runs: [
    { id: 9, name: 'build', status: 'in_progress', conclusion: null, check_suite: { id: 1 } }] }] } });
  output = (await main(evaluateArgs(), { runGh: readOnlyGh(routes).runGh })).output;
  assert.equal(output.decision, 'wait');
  assert.deepEqual(output.pending, ['build']);
  routes = evaluationRoutes({ pr: { merge_commit_sha: null } });
  const error = await main(evaluateArgs(), { runGh: readOnlyGh(routes).runGh }).catch((caught) => caught);
  assert.match(error.message, /test merge commit SHA must be a 40-character SHA/);
  routes = evaluationRoutes();
  assert.equal((await main(evaluateArgs(), { runGh: readOnlyGh(routes).runGh })).output.decision, 'merge-ready');
});
