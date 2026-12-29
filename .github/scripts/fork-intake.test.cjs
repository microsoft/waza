'use strict';

const assert = require('node:assert/strict');
const test = require('node:test');
const {
  ACCEPTED_LABEL, MISSING_ISSUE_LABEL, OPEN_PR_CAP, SIZE_APPROVED_LABEL,
  check, evaluateCap, evaluateForkSize, evaluateIssue, isOutsideFork, issueReferences, syncLabel,
} = require('./fork-intake.cjs');

const REPO = 'microsoft/waza';
const fork = (number, extra = {}) => ({
  number, user: { id: 7 }, author_association: 'CONTRIBUTOR', created_at: `2026-12-0${number}T00:00:00Z`,
  head: { sha: 'a', repo: { full_name: 'someone/waza' } }, base: { sha: 'base' },
  labels: [], changed_files: 1, body: '', ...extra,
});
const repository = { url: 'https://api.github.com/repos/microsoft/waza' };
const issue = (number, extra = {}) => ({
  number, repository_url: repository.url, state: 'open', labels: [{ name: ACCEPTED_LABEL }], ...extra,
});

test('only outside-contributor fork PRs are subject to intake', () => {
  assert.equal(isOutsideFork(fork(1), REPO), true);
  assert.equal(isOutsideFork(fork(1, { head: { repo: null } }), REPO), true, 'deleted fork');
  assert.equal(isOutsideFork(fork(1, { head: { repo: { full_name: 'Microsoft/Waza' } } }), REPO), false);
  for (const association of ['OWNER', 'MEMBER', 'COLLABORATOR']) {
    assert.equal(isOutsideFork(fork(1, { author_association: association }), REPO), false, association);
  }
});

test('parses standalone Fixes and Refs lines and ignores near misses', () => {
  const body = [
    'Fixes #12', 'refs: microsoft/waza#13.', 'Closes https://github.com/microsoft/waza/issues/14', 'Resolved #12',
    'This fixes #20 inline', 'Fixes other/repo#21', 'Fixes #22 and #23', '    Fixes #24', '<!-- Fixes #25 -->',
    '```', 'Fixes #26', '```', 'Fixes https://github.com/microsoft/waza/pull/27',
  ].join('\r\n');
  assert.deepEqual(issueReferences(body, REPO), [
    { number: 12, kind: 'fixes' }, { number: 13, kind: 'refs' }, { number: 14, kind: 'fixes' },
  ]);
  assert.deepEqual(issueReferences(null, REPO), []);
});

test('requires an open, accepted issue rather than a PR or an unlabeled issue', () => {
  const refs = [{ number: 5, kind: 'fixes' }];
  assert.equal(evaluateIssue(refs, [issue(5)]).ok, true);
  assert.match(evaluateIssue([], []).message, /Fixes #N.*Refs #N/);
  for (const bad of [issue(5, { state: 'closed' }), issue(5, { labels: [{ name: 'agent:ready' }] }),
    issue(5, { pull_request: {} })]) {
    const result = evaluateIssue(refs, [bad]);
    assert.equal(result.ok, false);
    assert.match(result.message, /#5/);
  }
  assert.equal(evaluateIssue(refs, []).ok, false, 'missing issue');
  const many = Array.from({ length: 11 }, (_, i) => ({ number: i + 1, kind: 'refs' }));
  assert.match(evaluateIssue(many, many.map(ref => issue(ref.number))).message, /at most 10/);
});

test('caps open PRs per author, keeping the oldest and ignoring other authors and maintainers', () => {
  const open = [fork(4), fork(2), fork(1), fork(3), fork(5, { user: { id: 8 } }), fork(6, { author_association: 'MEMBER' })];
  assert.equal(OPEN_PR_CAP, 3);
  for (const number of [1, 2, 3]) assert.equal(evaluateCap(open, fork(number), REPO).ok, true, `#${number}`);
  const over = evaluateCap(open, fork(4), REPO);
  assert.equal(over.ok, false);
  assert.match(over.message, /4 open PRs/);
  assert.equal(evaluateCap([], fork(9), REPO).ok, true, 'PR missing from the list still counts once');
  const tie = [fork(9, { created_at: '2026-12-03T00:00:00Z' }), ...[1, 2, 3].map(n => fork(n))];
  assert.equal(evaluateCap(tie, tie[0], REPO).ok, false, 'ties break by PR number');
  assert.equal(evaluateCap(tie, fork(3), REPO).ok, true);
});

test('fork size ignores body markers; only the maintainer label exempts', () => {
  const big = [{ filename: 'a.go', additions: 401, deletions: 0 }, { filename: 'go.sum', additions: 5000, deletions: 0 }];
  const over = evaluateForkSize(big, 2, []);
  assert.equal(over.ok, false);
  assert.match(over.message, /401 changed lines counted \(5000 excluded/);
  assert.doesNotMatch(over.message, /stack:|size:large/);
  assert.equal(evaluateForkSize(big, 2, [{ name: SIZE_APPROVED_LABEL }]).ok, true);
  assert.equal(evaluateForkSize(big.slice(0, 1).map(f => ({ ...f, additions: 400 })), 1, []).ok, true);
  assert.equal(evaluateForkSize(big, 3, [{ name: SIZE_APPROVED_LABEL }]).ok, false, 'incomplete file list never passes');
  for (const [files, total] of [[big, undefined], [[{ filename: 'a.go', additions: 1 }], 1], [[{ filename: 'a.go', additions: '1', deletions: 0 }], 1]]) {
    assert.match(evaluateForkSize(files, total, [{ name: SIZE_APPROVED_LABEL }]).message, /incomplete file counts/);
  }
});

function harness({ pr, event = pr, issues = {}, openPulls = [], files = [] }) {
  const output = { notices: [], errors: [], failed: null, summary: '' };
  const github = {
    rest: {
      pulls: { get: async () => ({ data: pr }), list: 'list', listFiles: 'listFiles' },
      issues: {
        get: async ({ issue_number }) => {
          const found = issues[issue_number];
          if (found instanceof Error) throw found;
          if (!found) throw Object.assign(new Error('Not Found'), { status: 404 });
          return { data: found };
        },
      },
    },
    paginate: async method => (method === 'list' ? openPulls : files),
  };
  const summary = { addHeading: () => summary, addRaw: text => { output.summary += text; return summary; }, write: async () => {} };
  const core = {
    summary, notice: m => output.notices.push(m), warning: m => output.notices.push(m), error: m => output.errors.push(m), setFailed: m => { output.failed = m; },
  };
  const context = { payload: { repository, pull_request: event }, repo: { owner: 'microsoft', repo: 'waza' } };
  return { run: () => check({ github, context, core, knownHosts: new Set(['github.com']) }), output, github };
}

test('check passes an accepted fork PR and fails with every actionable reason otherwise', async () => {
  const good = harness({ pr: fork(1, { body: 'Fixes #5' }), issues: { 5: issue(5) }, openPulls: [fork(1)],
    files: [{ filename: 'a.go', additions: 1, deletions: 0, patch: '@@ -0,0 +1 @@\n+safe' }] });
  assert.equal((await good.run()).ok, true);
  assert.equal(good.output.failed, null);

  const bad = harness({ pr: fork(4, { body: 'Fixes #6' }), openPulls: [1, 2, 3, 4].map(n => fork(n)),
    files: [{ filename: 'a.go', additions: 500, deletions: 0 }] });
  const result = await bad.run();
  assert.deepEqual(result.results.map(item => item.ok), [false, false, false, false]);
  assert.match(bad.output.failed, /intake rules not met/);
  assert.equal(bad.output.errors.length, 4);
  assert.match(bad.output.summary, /Scan incomplete/);
  assert.match(bad.output.summary, /FAIL \*\*Accepted issue\*\*/);
});

test('check skips maintainers and fails closed on unexpected API errors', async () => {
  const member = harness({ pr: fork(1, { author_association: 'MEMBER' }) });
  assert.equal((await member.run()).skipped, true);
  const broken = harness({ pr: fork(1, { body: 'Fixes #5' }), issues: { 5: Object.assign(new Error('boom'), { status: 502 }) } });
  await assert.rejects(broken.run(), /boom/);
});

test('check fails on a seeded secret, warns for review items, and defers to a newer head', async () => {
  const leaky = harness({ pr: fork(1, { body: 'Fixes #5', head: { sha: 'a', repo: { full_name: 'someone/waza' } } }),
    issues: { 5: issue(5) }, openPulls: [fork(1)],
    files: [{ filename: 'go.mod', additions: 1, deletions: 0, patch: '@@ -0,0 +1 @@\n+// mail jane.doe@contoso.com' }] });
  const result = await leaky.run();
  assert.equal(result.results.at(-1).ok, false);
  assert.match(leaky.output.failed, /intake rules not met/);
  assert.doesNotMatch(leaky.output.summary, /contoso/, 'matched values are never echoed');
  assert.match(leaky.output.summary, /revoke or rotate.*commit history/);
  assert.match(leaky.output.summary, /Maintainer review \(advisory\):\n- go\.mod changes a dependency manifest path/);

  const moving = harness({ pr: fork(1, { body: 'Fixes #5', head: { sha: 'a', repo: { full_name: 'someone/waza' } } }),
    issues: { 5: issue(5) } });
  let calls = 0;
  const get = moving.github.rest.pulls.get;
  moving.github.rest.pulls.get = async args => {
    const response = await get(args);
    return calls++ ? { data: { ...response.data, head: { sha: 'b' } } } : response;
  };
  assert.equal((await moving.run()).stale, true);
  assert.match(moving.output.failed, /head or base changed/);
});

test('check bounds reports even when the patch contains many findings', async () => {
  const patch = '@@ -0,0 +1,30 @@\n' + Array(30).fill('+contact reviewer@contoso.com').join('\n');
  const many = harness({ pr: fork(1, { body: 'Fixes #5' }), issues: { 5: issue(5) },
    files: [{ filename: 'a.md', additions: 30, deletions: 0, patch }] });
  const result = await many.run();
  assert.equal(result.ok, false);
  assert.equal(many.output.summary.match(/adds what looks like/g).length, 20);
  assert.match(many.output.summary, /10 more findings omitted/);
});

test('check rejects a stale event and a base change during collection', async () => {
  const pr = fork(1, { body: 'Fixes #5' });
  const stale = harness({ pr, event: { ...pr, head: { sha: 'older' } } });
  assert.equal((await stale.run()).stale, true);
  const moving = harness({ pr, issues: { 5: issue(5) } });
  let reads = 0;
  moving.github.rest.pulls.get = async () => ({ data: reads++ ? { ...pr, base: { sha: 'new-base' } } : pr });
  assert.equal((await moving.run()).stale, true);
});

test('a redirected issue must still match the original repository and number', async () => {
  for (const result of [issue(5, { repository_url: 'https://api.github.com/repos/other/repo' }), issue(6)]) {
    const redirected = harness({ pr: fork(1, { body: 'Refs #5' }), issues: { 5: result },
      files: [{ filename: 'a.go', additions: 1, deletions: 0 }] });
    assert.equal((await redirected.run()).results[0].ok, false);
  }
});

test('syncLabel adds and removes only the missing-issue label for live, open fork PRs', async () => {
  const run = async ({ pr, issues = {}, eventSha = pr.head.sha, editDuringLookup }) => {
    const calls = [];
    const github = { rest: {
      pulls: { get: async () => ({ data: pr }) },
      issues: {
        get: async ({ issue_number }) => {
          if (editDuringLookup) {
            pr = { ...pr, ...editDuringLookup };
            editDuringLookup = undefined;
          }
          if (!issues[issue_number]) throw Object.assign(new Error('Not Found'), { status: 404 });
          return { data: issues[issue_number] };
        },
        addLabels: async args => calls.push(['add', args.labels]),
        removeLabel: async args => calls.push(['remove', args.name]),
      },
    } };
    const context = { payload: { repository, pull_request: { number: pr.number, head: { sha: eventSha } } },
      repo: { owner: 'microsoft', repo: 'waza' } };
    const result = await syncLabel({ github, context, core: { notice() {} } });
    return { result, calls };
  };
  const head = { sha: 'a', repo: { full_name: 'someone/waza' } };
  const missing = { name: MISSING_ISSUE_LABEL };
  assert.deepEqual((await run({ pr: fork(1, { state: 'open', head, body: 'Fixes #9' }) })).calls, [['add', [MISSING_ISSUE_LABEL]]]);
  assert.deepEqual((await run({ pr: fork(1, { state: 'open', head, body: 'Fixes #5', labels: [missing] }), issues: { 5: issue(5) } })).calls,
    [['remove', MISSING_ISSUE_LABEL]]);
  assert.deepEqual((await run({ pr: fork(1, { state: 'open', head, body: '', labels: [missing] }) })).calls, [], 'already labeled');
  assert.deepEqual((await run({ pr: fork(1, { state: 'open', head, body: 'Refs #5' }), issues: { 5: issue(5) } })).calls, []);
  for (const pr of [fork(1, { state: 'open', head, author_association: 'MEMBER' }), fork(1, { state: 'closed', head })]) {
    assert.deepEqual((await run({ pr })).calls, []);
  }
  assert.deepEqual((await run({ pr: fork(1, { state: 'open', head }), eventSha: 'old' })).calls,
    [['add', [MISSING_ISSUE_LABEL]]], 'out-of-order event still reconciles live state');
  const afterEdit = await run({ pr: fork(1, { state: 'open', head, body: 'Fixes #9', labels: [missing] }),
    issues: { 5: issue(5) }, editDuringLookup: { body: 'Refs #5' } });
  assert.deepEqual(afterEdit.calls, [['remove', MISSING_ISSUE_LABEL]], 'lookup of old issue never drives a mutation');
});
