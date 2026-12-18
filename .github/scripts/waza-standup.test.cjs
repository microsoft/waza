'use strict';

const { test } = require('node:test');
const assert = require('node:assert/strict');
const { collect, publish } = require('./waza-standup.cjs');

test('standup previews, preserves human edits, and replays the prior window after failed readback', async t => {
  const attempt = process.env.GITHUB_RUN_ATTEMPT;
  process.env.GITHUB_RUN_ATTEMPT = '1';
  t.after(() => { if (attempt === undefined) delete process.env.GITHUB_RUN_ATTEMPT; else process.env.GITHUB_RUN_ATTEMPT = attempt; });
  const target = { number: 963, title: 'Waza daily standup (living report)', state: 'open', body: 'Human report\r\n' };
  const today = '2026-12-18T20:00:00Z', tomorrow = '2026-12-19T20:00:00Z', context = { runId: 42 };
  const bot = { login: 'github-actions[bot]' };
  let comment, readCount = 0, writes = 0, failReadback = false;
  const github = {
    async request(route, { issue_number, owner, repo, state, run_id } = {}) {
      assert.deepEqual([owner, repo], ['microsoft', 'waza']);
      if (route.endsWith('/comments')) return { data: comment ? [comment] : [] };
      if (issue_number) { if (++readCount === 4) target.body += 'Human edit during publication\r\n'; return { data: { ...target } }; }
      if (run_id) return { data: { id: run_id, path: '.github/workflows/waza-standup.lock.yml', head_branch: 'main', run_attempt: 1,
        run_started_at: run_id === 42 ? today : tomorrow, status: 'completed', conclusion: 'failure' } };
      if (route.endsWith('/actions/runs')) return { data: { total_count: 0, workflow_runs: [] } };
      if (route.endsWith('/pulls') && state === 'closed') return { data: [{ number: 91, merged_at: today, updated_at: today, user: { login: 'person' } }] };
      if (route.endsWith('/files')) return { data: [{ filename: 'internal/engine.go' }, { filename: '.github/workflows/ci.yml' }] };
      if (route.endsWith('/issues')) return { data: [target, { number: 30, labels: [{ name: 'agent:ready' }], updated_at: today }] };
      return { data: route === 'GET /repos/{owner}/{repo}' ? { id: 1168847385, full_name: 'microsoft/waza', default_branch: 'main' } : [] };
    },
    rest: { issues: {
      async createComment({ issue_number, body }) { assert.equal(issue_number, 963); assert.equal(comment, undefined); writes++; comment = { id: 7, user: bot, body }; return { data: comment }; },
      async updateComment({ comment_id, body }) { assert.equal(comment_id, 7); writes++; comment = { ...comment, body }; return { data: comment }; },
      async getComment() { if (failReadback) throw new Error('readback unavailable'); return { data: comment }; },
    } },
  };
  const { evidence } = await collect(github, context);
  const items = [{ type: 'publish_standup_report', selection: JSON.stringify({ evidence, numbers: [30, 100] }) }];
  const preview = await publish(github, context, items, false);
  assert.match(preview, /writes disabled[\s\S]*\|---\|---:\|---:\|---:\|---:\|\n\| Product \| 1 \| 0 \| 0 \| 0 \|[\s\S]*#91 \(person\)[\s\S]*- #30: existing owner[\s\S]*were omitted/);
  assert.doesNotMatch(preview, /- #100:/);
  assert.equal(writes, 0);
  failReadback = true;
  await assert.rejects(publish(github, context, items, true), /readback unavailable/);
  assert.equal(target.body, 'Human report\r\nHuman edit during publication\r\n');
  assert.match(comment.body, /standup:v1 run=42 attempt=1 cutoff=2026-12-18T20:00:00Z/);
  failReadback = false;
  context.runId++;
  const retry = await collect(github, context);
  assert.equal(retry.since, '2026-12-17T20:00:00Z');
  items[0].selection = JSON.stringify({ evidence: retry.evidence, numbers: [] });
  assert.match(await publish(github, context, items, true), /Published and verified/);
  assert.equal(writes, 2);
});
