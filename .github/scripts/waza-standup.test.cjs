'use strict';

const { test } = require('node:test');
const assert = require('node:assert/strict');
const fixture = require('./testdata/waza-standup-api.json');
const { collect, publish } = require('./waza-standup.cjs');

process.env.GITHUB_RUN_ATTEMPT = '1';
const DAY = 86_400_000, START = Date.parse('2026-12-18T20:00:00Z');
const iso = ms => new Date(ms).toISOString().replace('.000', '');
const started = id => iso(START + (id - 42) * DAY);
const bot = { login: 'github-actions[bot]' };
function fakeApi({ comment, runsPerDay = 0 } = {}) {
  const dayRuns = end => typeof runsPerDay === 'function' ? runsPerDay(end) : runsPerDay;
  const api = { target: structuredClone(fixture.target), comment, writes: 0, failReadback: false };
  const pulls = Array.from({ length: 22 }, (_, i) => ({ number: 101 + i, draft: false, labels: [], milestone: null, base: { ref: 'main' },
    head: { sha: `sha${101 + i}` }, user: { login: 'dev' }, created_at: '2026-12-02T00:00:00Z', updated_at: '2026-12-03T00:00:00Z' }));
  const page = (items, n) => ({ data: items.slice((n - 1) * 100, n * 100) });
  api.github = {
    async request(route, { issue_number, owner, repo, state, run_id, pull_number, ref, page: n = 1, per_page: size = 100, created } = {}) {
      assert.deepEqual([owner, repo], ['microsoft', 'waza']);
      if (route.endsWith('/comments')) return { data: n === 1 && api.comment ? [api.comment] : [] };
      if (issue_number) return { data: { ...api.target } };
      if (run_id) return { data: { id: run_id, path: '.github/workflows/waza-standup.lock.yml', head_branch: 'main', run_attempt: 1,
        run_started_at: started(run_id), status: 'completed', conclusion: run_id === 42 ? 'failure' : 'success' } };
      if (route.endsWith('/actions/runs')) {
        const end = Date.parse(created.split('..')[1]), total = dayRuns(end), from = (n - 1) * size, count = Math.max(0, Math.min(size, total - from));
        return { data: { total_count: total, workflow_runs: Array.from({ length: count }, (_, i) => ({ id: end + from + i,
          created_at: iso(end - (from + i + 1) * 1000), path: '.github/workflows/go-ci.yml', status: 'completed', conclusion: 'success', run_attempt: 1 })) } };
      }
      if (route.endsWith('/pulls') && state === 'closed') return { data: fixture.closedPages[n - 1], headers: n === 1 ? { link: '<x?page=2>; rel="next"' } : {} };
      if (route.endsWith('/pulls')) return page(pulls, n);
      if (route.endsWith('/files')) return page([{ filename: '.github/workflows/ci.yml' }], n);
      if (route.endsWith('/issues')) return page([api.target, ...fixture.issues], n);
      if (route.endsWith('/milestones')) return page(fixture.milestones, n);
      if (route.includes('/rules/')) return { data: fixture.rules };
      if (route.endsWith('/check-runs')) { const runs = fixture.checks[ref.slice(3)] ?? []; return { data: { total_count: runs.length, check_runs: n === 1 ? runs : [] } }; }
      if (route.endsWith('/status')) return { data: { statuses: [] } };
      if (pull_number) return page(fixture.reviews[pull_number] ?? [], n);
      return { data: route === 'GET /repos/{owner}/{repo}' ? fixture.repo : [] };
    },
    async graphql(_, { number }) {
      const detail = fixture.details[number] ?? {};
      return { repository: { pullRequest: { headRefOid: detail.headRefOid ?? `sha${number}`, mergeable: 'MERGEABLE', reviewDecision: 'REVIEW_REQUIRED',
        reviewThreads: { pageInfo: { hasNextPage: false }, nodes: detail.threads ?? [] } } } };
    },
    rest: { issues: {
      async createComment({ issue_number, body }) {
        assert.equal(issue_number, 963);
        api.target.body += 'Human edit during publication\r\n';
        api.writes++; api.comment = { id: 7, user: bot, body }; return { data: api.comment };
      },
      async updateComment({ comment_id, body }) { assert.equal(comment_id, 7); api.writes++; api.comment = { ...api.comment, body }; return { data: api.comment }; },
      async getComment() { if (api.failReadback) throw new Error('readback unavailable'); return { data: api.comment }; },
    } },
  };
  return api;
}
const select = (evidence, numbers) => [{ type: 'publish_standup_report', selection: JSON.stringify({ evidence, numbers }) }];

test('standup ranks fixture evidence, withholds stale ranking, keeps human edits and writes every run', async () => {
  const api = fakeApi(), context = { runId: 42 };
  const { data, evidence } = await collect(api.github, context);
  assert.deepEqual(data.merged, [[91, 'person'], [92, 'other']]);
  assert.deepEqual(data.candidates.find(row => row.number === 30),
    { type: 'issue', number: 30, milestone: 'v0.43.0', release: true, priority: 'priority:p1', created: '2026-12-01' });
  const preview = await publish(api.github, context, select(evidence, [30, 101, 100]), false);
  for (const row of ['#101 .*Checks-ready \\| REVIEW_REQUIRED / 1 \\|', '#102 .*Not ready \\(1 required', '#103 .*Unknown \\(head changed\\)',
    '#104 .*Blocked \\(conflict or review\\)', '#113 .*Unknown \\(deferred\\)', '\\| #30 \\| unassigned \\| v0\\.43\\.0 \\|', '\\| #31 \\| unassigned \\| v0\\.42\\.0 \\(closed\\) \\|',
    '- #30: existing owner', '- #101: current author', 'were omitted']) assert.match(preview, new RegExp(row));
  assert.doesNotMatch(preview, /- #100:/);
  const stale = await publish(api.github, context, select('0'.repeat(64), [30]), false);
  assert.match(stale, /Ranking withheld/);
  assert.doesNotMatch(stale, /- #30:/);
  for (const bad of [undefined, 7, 'abc']) await assert.rejects(publish(api.github, context, select(bad, [30]), false), /selection is invalid/);
  assert.equal(api.writes, 0);
  api.failReadback = true;
  await assert.rejects(publish(api.github, context, select(evidence, []), true), /readback unavailable/);
  assert.match(api.comment.body, /standup:v1 run=42 attempt=1 cutoff=2026-12-18T20:00:00Z/);
  api.failReadback = false;
  for (const runId of [43, 44, 45]) {
    context.runId = runId;
    const next = await collect(api.github, context);
    assert.equal(next.since, runId === 43 ? '2026-12-17T20:00:00Z' : started(runId - 1));
    assert.match(await publish(api.github, context, select(next.evidence, []), true), /Published and verified/);
  }
  assert.equal(api.writes, 4);
  assert.equal(api.target.body, 'Human report\r\nHuman edit during publication\r\n');
});

test('standup samples CI from bounded daily ranges after a long outage', async () => {
  const prior = started(32);
  const comment = { id: 7, user: bot, updated_at: prior, body: `x\n<!-- waza-standup:v1 run=32 attempt=1 cutoff=${prior} report=${'a'.repeat(64)} since=${started(31)} previous=0/0 -->` };
  const api = fakeApi({ comment, runsPerDay: 600 });
  const { since, data } = await collect(api.github, { runId: 42 });
  assert.equal(since, prior);
  assert.equal(data.ciSince, started(35));
  assert.deepEqual(data.ci, { 'go-ci.yml': [4200, 4200, 0] });
});

test('standup reports an over-limit CI day as unavailable and still advances the checkpoint', async () => {
  const prior = started(41);
  const comment = { id: 7, user: bot, updated_at: prior, body: `x\n<!-- waza-standup:v1 run=41 attempt=1 cutoff=${prior} report=${'a'.repeat(64)} since=${started(40)} previous=0/0 -->` };
  const busy = Date.parse(started(42));
  const api = fakeApi({ comment, runsPerDay: end => (end === busy ? 1200 : 300) });
  const context = { runId: 42 };
  const { data, evidence } = await collect(api.github, context);
  assert.deepEqual(data.ci, {});
  assert.deepEqual(data.ciIncomplete, [[`${prior}..${started(42)}`, 1200]]);
  const result = await publish(api.github, context, select(evidence, []), true);
  assert.match(result, /Published and verified/);
  assert.match(api.comment.body, /Unavailable for .*: 1200 runs exceed the 1000-run API listing limit/);
  assert.match(api.comment.body, new RegExp(`standup:v1 run=42 attempt=1 cutoff=${started(42)}`));
});