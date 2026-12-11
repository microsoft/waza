'use strict';

const assert = require('node:assert/strict');
const test = require('node:test');
const { decide, planRelease, triage } = require('./waza-planning.cjs');

const names = values => values.map(name => ({ name }));
const issue = (number, tags = [], extra = {}) => ({ number, title: `Issue ${number}`, state: 'open', labels: names(tags), ...extra });
const bot = { login: 'github-actions[bot]' };
const context = (eventName, payload) => ({ repo: { owner: 'microsoft', repo: 'waza' }, actor: 'spboyer', runId: 7, eventName, payload });

function fake({ issues, history = [], approvals = [], repoLabels = [], events = [] }) {
  const writes = [];
  const milestones = [];
  const get = n => issues.find(item => item.number === n);
  const log = (verb, data) => writes.push([verb, data]);
  const github = {
    paginate: (fn, input) => fn(input),
    request: async () => ({ data: approvals }),
    rest: {
      actions: { createWorkflowDispatch: async data => log('dispatch', data) },
      issues: {
        get: async ({ issue_number }) => ({ data: structuredClone(get(issue_number)) }),
        listComments: async ({ issue_number }) => history.filter(c => c.issue === issue_number),
        listEvents: async ({ issue_number }) => events.filter(event => event.issue === issue_number),
        listForRepo: async () => structuredClone(issues.filter(i => i.state === 'open')),
        listLabelsForRepo: async () => repoLabels,
        listMilestones: async () => milestones,
        createLabel: async data => { log('label', data); repoLabels.push(data); },
        createMilestone: async data => {
          log('milestone', data);
          const created = { number: milestones.length + 1, title: data.title, state: 'open' };
          milestones.push(created);
          return { data: created };
        },
        addLabels: async data => {
          log('add', data);
          get(data.issue_number).labels.push(...names(data.labels));
        },
        removeLabel: async data => {
          log('remove', data);
          const target = get(data.issue_number);
          target.labels = target.labels.filter(label => label.name !== data.name);
        },
        createComment: async data => {
          log('comment', data);
          const comment = { id: 100 + history.length, issue: data.issue_number, user: bot, body: data.body,
            html_url: `https://github.com/microsoft/waza/issues/${data.issue_number}#issuecomment-${100 + history.length}` };
          history.push(comment);
          return { data: comment };
        },
        updateComment: async data => {
          log('update-comment', data);
          history.find(c => c.id === data.comment_id).body = data.body;
        },
        create: async data => {
          log('tracker', data);
          const tracker = issue(100 + issues.length, data.labels, { ...data, labels: names(data.labels),
            milestone: milestones.find(m => m.number === data.milestone) });
          issues.push(tracker);
          return { data: tracker };
        },
        update: async data => {
          log('update', data);
          const target = get(data.issue_number);
          if ('milestone' in data) target.milestone = milestones.find(m => m.number === data.milestone) ?? null;
          if ('body' in data) target.body = data.body;
        },
      },
    },
  };
  return { github, writes, issues };
}

test('triage preserves existing owner and hands off only after successful label changes', async () => {
  const f = fake({ issues: [issue(42, ['squad:yen'])], repoLabels: names(['type:bug']) });
  const run = context('issues', { issue: { number: 42 } });
  const proposal = { issue: 42, labels: ['squad:linus', 'type:bug'] };
  await triage(f.github, run, proposal, false);
  assert.deepEqual(f.writes, []);
  await assert.rejects(triage(f.github, run, { ...proposal, labels: ['release:ready'] }, true), /ownership/);
  await assert.rejects(triage(f.github, run, { ...proposal, issue: 43 }, true), /triggering issue/);
  assert.deepEqual(f.writes, []);
  await triage(f.github, run, proposal, true);
  assert.deepEqual(f.writes.map(([verb]) => verb), ['add', 'dispatch']);
  assert.deepEqual(f.writes[0][1].labels, ['type:bug']);
  assert.deepEqual(f.writes[1][1].inputs, { issue_number: '42' });
  await triage(f.github, run, proposal, true);
  assert.equal(f.writes.length, 2);
});

test('planner creates paired release metadata and only marks a stable complete release ready', async () => {
  const tags = ['squad:linus', 'type:bug', 'area:cli'];
  const f = fake({ issues: [issue(42, tags)], repoLabels: [
    { name: 'release:v0.42.6', color: 'abcdef' },
    ...names(['agent:ready', 'agent:tracking', 'release:ready', 'type:roadmap', 'priority:p1']),
  ] });
  const run = context('schedule', {});
  const plan = { complete: true, releases: [{ version: 'v0.42.7', summary: 'Patch planning.' }], briefs: [],
    summary: 'Overall Waza plan.', issues: [{ number: 42, release: 'v0.42.7', priority: 'p1', readiness: 'ready',
      verified: true, linked_pr: false, dependencies: [], evidence: 'Confirmed regression.', acceptance: 'Restore behavior.' }] };
  await planRelease(f.github, run, plan, false);
  assert.deepEqual(f.writes, []);
  await planRelease(f.github, run, plan, true);
  assert.deepEqual(f.writes.slice(0, 3).map(([verb]) => verb), ['label', 'milestone', 'update']);
  assert(f.issues[0].labels.some(label => label.name === 'agent:ready'));
  const tracker = f.issues.find(i => i.title === 'Release v0.42.7');
  assert(!tracker.labels.some(label => label.name === 'release:ready'));
  await planRelease(f.github, run, plan, true);
  assert(tracker.labels.some(label => label.name === 'release:ready'));
  f.issues[0].labels.push({ name: 'agent:blocked' });
  await planRelease(f.github, run, plan, true);
  assert(!tracker.labels.some(label => label.name === 'release:ready'));
  assert(!f.issues[0].labels.some(label => label.name === 'agent:ready'));
  assert.equal(f.writes.filter(([verb]) => verb === 'milestone').length, 1);
});

test('decision requires protected approval, appends once, and preserves unattributed blockers', async () => {
  const approval = { state: 'approved', user: { login: 'spboyer' }, environments: [{ name: 'waza-decision-attestation' }] };
  const body = '**Decision needed:** Which path?\n\n**Options:**\nA. First\nB. Second\n\n<!-- decision-brief:v1 id=42-planning rev=1 blocks=#43 -->';
  const history = [
    { id: 10, issue: 42, user: bot, body, created_at: '2026-01-01T10:00:00Z' },
    { id: 11, issue: 42, user: { login: 'spboyer' }, body: '/decide A\nNotes',
      created_at: '2026-01-01T11:00:00Z', updated_at: '2026-01-01T11:00:00Z',
      html_url: 'https://github.com/microsoft/waza/issues/42#issuecomment-11' },
    { id: 12, issue: 43, user: bot, body: '<!-- waza-decision-label:v1 id=42-planning rev=1 label=agent:blocked event=8 -->' },
  ];
  const approvals = [];
  const f = fake({ issues: [issue(42, ['agent:needs-decision']), issue(43, ['agent:blocked'])],
    history, approvals, events: [{ id: 8, issue: 43, event: 'labeled', label: { name: 'agent:blocked' } }] });
  const run = context('workflow_dispatch', { inputs: { issue_number: 42, comment_id: 11 } });
  await assert.rejects(decide(f.github, run, true), /independent human approval/);
  assert.deepEqual(f.writes, []);
  approvals.push(approval);
  await decide(f.github, run, true);
  assert.deepEqual(f.writes.map(([verb]) => verb), ['update-comment', 'remove', 'dispatch']);
  assert(history[0].body.startsWith(body));
  assert(history[0].body.includes('**Decision record:** A'));
  assert(f.issues[0].labels.some(label => label.name === 'agent:needs-decision'));
  assert(!f.issues[1].labels.some(label => label.name === 'agent:blocked'));
  await decide(f.github, run, true);
  assert.equal(f.writes.length, 3);
});

test('decision fails closed on unverifiable, stale, edited, unoffered, out-of-order or legacy input', async () => {
  const approval = { state: 'approved', user: { login: 'spboyer' }, environments: [{ name: 'waza-decision-attestation' }] };
  const brief = { id: 10, issue: 42, user: bot, created_at: '2026-01-01T10:00:00Z',
    body: '**Decision needed:** Which path?\n\n**Options:**\nA. First\nB. Second\n\n<!-- decision-brief:v1 id=42-planning rev=1 blocks= -->' };
  const command = (id, body, created, extra = {}) => ({ id, issue: 42, user: { login: 'spboyer' }, body,
    created_at: created, updated_at: created, html_url: `https://github.com/microsoft/waza/issues/42#issuecomment-${id}`, ...extra });
  const valid = command(11, '/decide A', '2026-01-01T11:00:00Z');
  const cases = [
    ['other approver', [brief, valid], { ...approval, user: { login: 'someone' } }, 11, /independent human approval/],
    ['other environment', [brief, valid], { ...approval, environments: [{ name: 'other' }] }, 11, /independent human approval/],
    ['stale', [brief, command(11, '/decide A', '2026-01-01T09:00:00Z')], approval, 11, /stale/],
    ['edited', [brief, command(11, '/decide A', '2026-01-01T11:00:00Z', { updated_at: '2026-01-01T12:00:00Z' })], approval, 11, /edited/],
    ['other author', [brief, command(11, '/decide A', '2026-01-01T11:00:00Z', { user: { login: 'someone' } })], approval, 11, /stale/],
    ['unoffered', [brief, command(11, '/decide C', '2026-01-01T11:00:00Z')], approval, 11, /not valid/],
    ['out of order', [brief, command(11, '/decide B', '2026-01-01T11:00:00Z'), command(12, '/decide A', '2026-01-01T12:00:00Z')],
      approval, 12, /earlier eligible/],
    ['legacy brief', [{ ...brief, user: { login: 'spboyer' } }, valid], approval, 11, /legacy|No current/],
  ];
  for (const [name, history, review, comment_id, pattern] of cases) {
    const f = fake({ issues: [issue(42, ['agent:needs-decision'])], history: structuredClone(history), approvals: [review] });
    const run = context('workflow_dispatch', { inputs: { issue_number: 42, comment_id } });
    await assert.rejects(decide(f.github, run, true), pattern, name);
    assert.deepEqual(f.writes, [], name);
  }
  const disabled = fake({ issues: [issue(42, ['agent:needs-decision'])], history: [brief, valid], approvals: [approval] });
  const summary = await decide(disabled.github, context('workflow_dispatch', { inputs: { issue_number: 42, comment_id: 11 } }), false);
  assert.match(summary, /Cutover disabled/);
  assert.deepEqual(disabled.writes, []);
});
