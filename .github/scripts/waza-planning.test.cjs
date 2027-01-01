'use strict';

const assert = require('node:assert/strict');
const test = require('node:test');
const { apply, decide, decisionPreflight, gatingWorkflowIds, planRelease, sweepSelection, triage, TRIAGE_LABELS } = require('./waza-planning.cjs');

// The hash a read-only preflight binds; a state the preflight rejects gets a hash that can never match.
const snapshotOf = async (github, run) => (await decisionPreflight(github, run).catch(() => ({ hash: '0'.repeat(64) }))).hash;

const inheritedAttempt = process.env.GITHUB_RUN_ATTEMPT;
test.before(() => { process.env.GITHUB_RUN_ATTEMPT = '1'; });
test.after(() => {
  if (inheritedAttempt === undefined) delete process.env.GITHUB_RUN_ATTEMPT;
  else process.env.GITHUB_RUN_ATTEMPT = inheritedAttempt;
});

const names = values => values.map(name => ({ name }));
// GitHub always returns author_association; an issue without a trusted one counts as withheld.
const issue = (number, tags = [], extra = {}) => ({ number, title: `Issue ${number}`, state: 'open', labels: names(tags),
  author_association: 'MEMBER', ...extra });
const outsider = { author_association: 'NONE', user: { login: 'drive-by', type: 'User' } };
const bot = { login: 'github-actions[bot]' };
const context = (eventName, payload) => ({ repo: { owner: 'microsoft', repo: 'waza' }, actor: 'spboyer', runId: 7, eventName, payload });

function fake({ issues, history = [], approvals = [], repoLabels = [], events = [], milestones = [], published = [], closingPulls = {},
  collaboratorPermissions = {}, lastEditedAt = {} }) {
  const writes = [];
  const get = n => issues.find(item => item.number === n);
  const log = (verb, data) => writes.push([verb, data]);
  const github = {
    paginate: (fn, input) => fn(input),
    request: async () => ({ data: approvals }),
    graphql: async (query, repo) => {
      if (query.includes('lastEditedAt')) {
        assert.deepEqual(repo, { owner: 'microsoft', repo: 'waza', number: get(repo.number).number });
        const edited = Object.hasOwn(lastEditedAt, repo.number) ? lastEditedAt[repo.number] : null;
        return { repository: { issue: { lastEditedAt: edited } } };
      }
      assert.deepEqual(repo, { owner: 'microsoft', repo: 'waza' });
      assert.match(query, /nodes \{ number state baseRefName baseRepository \{ nameWithOwner \}/);
      return { repository: Object.fromEntries([...query.matchAll(/i(\d+): issue\(number: \1\)/g)].map(([, n]) => {
        const nodes = closingPulls[n] ?? [];
        return [`i${n}`, { number: Number(n), closedByPullRequestsReferences: { totalCount: nodes.length, nodes } }];
      })) };
    },
    rest: {
      repos: {
        listReleases: async () => published,
        getCollaboratorPermissionLevel: async ({ username }) => {
          const result = collaboratorPermissions[username];
          if (result instanceof Error) throw result;
          return { status: 200, data: result };
        },
      },
      actions: {
        createWorkflowDispatch: async data => log('dispatch', data),
        getWorkflowRun: async () => ({ data: { run_started_at: '2026-12-10T23:00:00Z' } }),
      },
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
          const comment = history.find(c => c.id === data.comment_id);
          comment.body = data.body;
          return { data: { ...comment } };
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

test('safe output rejects unsupported requests rather than routing them to planning', async () => {
  await assert.rejects(apply('unsupported', null, null), { message: 'Unsupported structured planning request type.' });
});

test('triage adds only missing type and area labels, never Squad owners, and hands off after label changes', async () => {
  const f = fake({ issues: [issue(42, ['area:cli'])], repoLabels: names(['type:bug']) });
  const run = context('issues', { issue: { number: 42 } });
  const proposal = { issue: 42, labels: ['type:bug', 'area:cli'] };
  await triage(f.github, run, proposal, false);
  assert.deepEqual(f.writes, []);
  await assert.rejects(triage(f.github, run, { ...proposal, labels: ['release:ready'] }, true), /ownership/);
  await assert.rejects(triage(f.github, run, { ...proposal, labels: ['squad:linus', 'type:bug'] }, true), /ownership/);
  await assert.rejects(triage(f.github, run, { ...proposal, issue: 43 }, true), /triggering issue/);
  assert.deepEqual(f.writes, []);
  await triage(f.github, run, proposal, true);
  assert.deepEqual(f.writes.map(([verb]) => verb), ['add', 'dispatch']);
  assert.deepEqual(f.writes[0][1].labels, ['type:bug']);
  assert.deepEqual(f.writes[1][1].inputs, { issue_number: '42' });
  await triage(f.github, run, proposal, true);
  assert.equal(f.writes.length, 2);
});

test('triage prompt lists exactly the labels the validator accepts', async () => {
  const prompt = require('node:fs').readFileSync(require('node:path').join(__dirname, '..', 'workflows', 'waza-triage.md'), 'utf8').replace(/\r\n/g, '\n');
  const listed = heading => {
    const line = prompt.split('\n').find(entry => entry.startsWith(`- ${heading}: `));
    assert(line, `missing ${heading} allowlist line`);
    return [...line.matchAll(/`([^`]+)`/g)].map(match => match[1]);
  };
  assert.deepEqual(listed('Type, at most one'), TRIAGE_LABELS.types);
  assert.deepEqual(listed('Area'), TRIAGE_LABELS.areas);
  assert.deepEqual(listed('Flags'), TRIAGE_LABELS.flags);
  assert(!/one `type:\*` label and applicable\s+existing area labels/.test(prompt), 'open-ended area wording returned');
  assert.match(prompt, /more\s+than one type label, or if it has more than five labels/);
  assert(prompt.replace(/\s+/g, ' ').includes('Copy label names exactly as listed. Only `area:cli` has the `area:` prefix; the other area labels are bare names, so propose `graders`, not `area:graders`.'), 'missing exact area-prefix guidance');
  assert.deepEqual(TRIAGE_LABELS.areas.filter(label => label.startsWith('area:')), ['area:cli'], 'prefix guidance must match the area allowlist');

  // Issue #1363's rejected proposals (runs 49566020576 and 49611016199): epic labels and invented area: prefixes stay outside triage's allowlist.
  const f = fake({ issues: [issue(1363, [])], repoLabels: names(['type:spike', 'type:bug', 'epic:evaluation', 'area:cli', 'web', 'dashboard', 'graders', 'mcp']) });
  const run = context('issues', { issue: { number: 1363 } });
  await assert.rejects(triage(f.github, run, { issue: 1363, labels: ['type:spike', 'epic:evaluation'] }, true), /ownership/);
  assert.deepEqual(f.writes, []);
  await assert.rejects(triage(f.github, run, { issue: 1363, labels: ['type:spike', 'type:bug'] }, true), /ownership/);
  await assert.rejects(triage(f.github, run, { issue: 1363, labels: ['type:spike', 'area:graders'] }, true), /ownership/);
  await assert.rejects(triage(f.github, run, { issue: 1363, labels: ['type:spike', 'area:cli', 'web', 'dashboard', 'graders', 'mcp'] }, true), /ownership/);
  assert.deepEqual(f.writes, []);
  await triage(f.github, run, { issue: 1363, labels: ['type:spike', 'area:cli', 'web', 'dashboard', 'graders'] }, true);
  assert.deepEqual(f.writes[0][1].labels, ['type:spike', 'area:cli', 'web', 'dashboard', 'graders']);
});

test('planner creates paired release metadata and only marks a stable complete release ready', async () => {
  const tags = ['type:bug', 'area:cli'];
  const f = fake({ issues: [issue(42, tags)], repoLabels: [
    { name: 'release:v0.42.6', color: 'abcdef' },
    ...names(['agent:ready', 'agent:tracking', 'release:ready', 'type:roadmap', 'priority:p1']),
  ] });
  const run = context('schedule', {});
  const plan = { complete: true, snapshot: '2026-12-11T00:00:00Z', closures: [], releases: [{ version: 'v0.42.7', summary: 'Patch planning.' }], briefs: [],
    summary: 'Overall Waza plan.', issues: [{ number: 42, release: 'v0.42.7', priority: 'p1', readiness: 'ready',
      verified: true, linked_pr: false, dependencies: [], evidence: 'Confirmed regression.', acceptance: 'Restore behavior.', size: { lines: 120 } }] };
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
  const hash = await snapshotOf(f.github, run);
  assert.deepEqual(f.writes, []);
  await assert.rejects(decide(f.github, run, true, hash), /independent human approval/);
  assert.deepEqual(f.writes, []);
  approvals.push(approval);
  await assert.rejects(decide(f.github, run, true), /changed after preflight/);
  await decide(f.github, run, true, hash);
  assert.deepEqual(f.writes.map(([verb]) => verb), ['update-comment', 'remove', 'dispatch']);
  assert(history[0].body.startsWith(body));
  assert(history[0].body.includes('**Decision record:** A'));
  assert(f.issues[0].labels.some(label => label.name === 'agent:needs-decision'));
  assert(!f.issues[1].labels.some(label => label.name === 'agent:blocked'));
  await assert.rejects(decide(f.github, run, true, hash), /changed after preflight/);
  await decide(f.github, run, true, await snapshotOf(f.github, run));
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
    await assert.rejects(decide(f.github, run, true, await snapshotOf(f.github, run)), pattern, name);
    assert.deepEqual(f.writes, [], name);
  }
  const disabled = fake({ issues: [issue(42, ['agent:needs-decision'])], history: [brief, valid], approvals: [approval] });
  const disabledRun = context('workflow_dispatch', { inputs: { issue_number: 42, comment_id: 11 } });
  const summary = await decide(disabled.github, disabledRun, false, await snapshotOf(disabled.github, disabledRun));
  assert.match(summary, /Cutover disabled/);
  assert.deepEqual(disabled.writes, []);
});

test('comment intake binds the exact command, keeps needs-info labels and rejects drift or non-command events', async () => {
  const approval = { state: 'approved', user: { login: 'spboyer' }, environments: [{ name: 'waza-decision-attestation' }] };
  const brief = { id: 10, issue: 42, user: bot, created_at: '2026-01-01T10:00:00Z', html_url: 'https://github.com/microsoft/waza/issues/42#issuecomment-10',
    body: '**Decision needed:** Which path?\n\n**Options:**\nA. First\nB. Second\n\n<!-- decision-brief:v1 id=42-planning rev=1 blocks= -->' };
  const reason = 'private detail about the rollout';
  const command = { id: 11, issue: 42, user: { login: 'spboyer' }, body: `/decide needs-info: ${reason}`,
    created_at: '2026-01-01T11:00:00Z', updated_at: '2026-01-01T11:00:00Z', html_url: 'https://github.com/microsoft/waza/issues/42#issuecomment-11' };
  const payload = extra => ({ action: 'created', issue: { number: 42 }, comment: { id: 11, user: { login: 'spboyer' } }, ...extra });
  for (const [name, event] of [
    ['pull request comment', payload({ issue: { number: 42, pull_request: {} } })],
    ['other commenter', payload({ comment: { id: 11, user: { login: 'someone' } } })],
    ['edited event', payload({ action: 'edited' })],
  ]) {
    const f = fake({ issues: [issue(42, ['agent:needs-decision'])], history: structuredClone([brief, command]), approvals: [approval] });
    await assert.rejects(decisionPreflight(f.github, context('issue_comment', event)), /Invalid decision attestation event/, name);
    assert.deepEqual(f.writes, [], name);
  }

  const history = structuredClone([brief, command]);
  const f = fake({ issues: [issue(42, ['agent:needs-decision'])], history, approvals: [approval] });
  const run = context('issue_comment', payload({}));
  const { hash, summary } = await decisionPreflight(f.github, run);
  assert.match(summary, /^Decision preflight for #42: comment 11, brief 42-planning revision 1, command needs-info, snapshot sha256 [0-9a-f]{64}, pending approval\.$/);
  assert(!summary.includes(reason));
  assert.deepEqual(f.writes, []);
  // A brief revised between preflight and approval is a different decision.
  history[0].body = history[0].body.replace('B. Second', 'B. Second, revised');
  await assert.rejects(decide(f.github, run, true, hash), /changed after preflight/);
  assert.deepEqual(f.writes, []);
  history[0].body = brief.body;
  await decide(f.github, run, true, hash);
  assert.deepEqual(f.writes.map(([verb]) => verb), ['update-comment', 'dispatch']);
  assert.match(history[0].body, new RegExp(`\\*\\*Decision record:\\*\\* needs-info: ${reason}`));
  assert(f.issues[0].labels.some(label => label.name === 'agent:needs-decision'));
});

test('relayed Squad and ask_user receipts are never direct commands and hold later commands', async () => {
  const approval = { state: 'approved', user: { login: 'spboyer' }, environments: [{ name: 'waza-decision-attestation' }] };
  const brief = { id: 10, issue: 42, user: bot, created_at: '2026-01-01T10:00:00Z',
    body: '**Options:**\nA. First\nB. Second\n\n<!-- decision-brief:v1 id=42-planning rev=1 blocks= -->' };
  const command = (id, body, created) => ({ id, issue: 42, user: { login: 'spboyer' }, body, created_at: created, updated_at: created,
    html_url: `https://github.com/microsoft/waza/issues/42#issuecomment-${id}` });
  for (const marker of ['<!-- squad-decision:v1 brief=42-planning rev=1 -->', '<!-- human-decision:v1 brief=42-planning rev=1 via=ask_user -->',
    '<!--  human-decision:v1 via=ask_user brief=42-planning rev=1 source=12 -->', '<!--\nSQUAD-DECISION:v1 rev=1 brief=42-planning -->']) {
    const relayed = command(11, `/decide A\n\n${marker}`, '2026-01-01T11:00:00Z');
    const direct = fake({ issues: [issue(42, ['agent:needs-decision'])], history: [brief, relayed], approvals: [approval] });
    const run = context('workflow_dispatch', { inputs: { issue_number: 42, comment_id: 11 } });
    await assert.rejects(decisionPreflight(direct.github, run), /Relayed decision receipts/, marker);
    await assert.rejects(decide(direct.github, run, true, '0'.repeat(64)), /Relayed decision receipts/, marker);
    const later = fake({ issues: [issue(42, ['agent:needs-decision'])], approvals: [approval],
      history: [brief, relayed, command(12, '/decide B', '2026-01-01T12:00:00Z')] });
    await assert.rejects(decisionPreflight(later.github, context('workflow_dispatch', { inputs: { issue_number: 42, comment_id: 12 } })),
      /earlier eligible/, marker);
    assert.deepEqual([...direct.writes, ...later.writes], [], marker);
  }
});

test('a command edited while the record is written stops before labels or planner dispatch', async () => {
  const approval = { state: 'approved', user: { login: 'spboyer' }, environments: [{ name: 'waza-decision-attestation' }] };
  const history = [
    { id: 10, issue: 42, user: bot, created_at: '2026-01-01T10:00:00Z',
      body: '**Options:**\nA. First\nB. Second\n\n<!-- decision-brief:v1 id=42-planning rev=1 blocks= -->' },
    { id: 11, issue: 42, user: { login: 'spboyer' }, body: '/decide A', created_at: '2026-01-01T11:00:00Z',
      updated_at: '2026-01-01T11:00:00Z', html_url: 'https://github.com/microsoft/waza/issues/42#issuecomment-11' },
  ];
  const f = fake({ issues: [issue(42, ['agent:needs-decision'])], history, approvals: [approval] });
  const run = context('workflow_dispatch', { inputs: { issue_number: 42, comment_id: 11 } });
  const hash = await snapshotOf(f.github, run);
  const original = history[0].body;
  const update = f.github.rest.issues.updateComment;
  f.github.rest.issues.updateComment = async data => {
    await update(data);
    f.github.rest.issues.updateComment = update;
    Object.assign(history[1], { body: '/decide B', updated_at: '2026-01-01T12:00:00Z' });
  };
  await assert.rejects(decide(f.github, run, true, hash), /changed during recording; the record was withdrawn/);
  // The run's own record is withdrawn, so no later reader can treat A as decided.
  assert.equal(history[0].body, original);
  assert.deepEqual(f.writes.map(([verb]) => verb), ['update-comment', 'update-comment']);

  // An in-place brief edit during the write is never overwritten, and nothing is cleared or dispatched.
  Object.assign(history[1], { body: '/decide A', updated_at: '2026-01-01T11:00:00Z' });
  const edited = fake({ issues: [issue(42, ['agent:needs-decision'])], history: structuredClone(history), approvals: [approval] });
  const editedHash = await snapshotOf(edited.github, run);
  const write = edited.github.rest.issues.updateComment;
  edited.github.rest.issues.updateComment = async data => {
    await write(data);
    edited.github.rest.issues.updateComment = write;
    const target = (await edited.github.rest.issues.listComments({ issue_number: 42 })).find(c => c.id === 10);
    target.body = target.body.replace('B. Second', 'B. Second, revised');
  };
  await assert.rejects(decide(edited.github, run, true, editedHash), /needs manual review/);
  assert.deepEqual(edited.writes.map(([verb]) => verb), ['update-comment']);
});

const readyTags = ['type:bug', 'area:cli', 'priority:p1'];
const plannerLabels = () => [{ name: 'release:v0.42.6', color: 'abcdef' }, { name: 'release:v0.42.7', color: 'abcdef' },
  ...names(['agent:ready', 'agent:tracking', 'release:ready', 'type:roadmap', 'priority:p0', 'priority:p1', 'release:backlog'])];
const keep = number => ({ number, release: null, priority: null, readiness: 'keep', verified: true, linked_pr: false });
const reprioritize = number => ({ ...keep(number), priority: 'p0', evidence: 'Confirmed impact.' });
const briefBody = (question, blocks = '') => `**Decision needed:** ${question}\n\n**Options:**\nA. First\nB. Second\n**Decision record:** A\n\n` +
  `**Recommendation:** A\n\n<!-- decision-brief:v1 id=42-planning rev=1 blocks=${blocks} -->`;
const record = choice => `\n\n**Decision record:** ${choice}\n\nSource: Human-attested [command](https://github.com/microsoft/waza/issues/42#issuecomment-11) ` +
  'at 2026-01-01T11:00:00Z (UTC).\n\n<!-- waza-decision-record:v1 id=42-planning rev=1 -->';
const fullPlan = (issues, extra = {}) => ({ complete: true, snapshot: '2026-12-11T00:00:00Z', closures: [], releases: [], briefs: [],
  summary: 'Overall Waza plan.', issues, ...extra });

test('planner requires the canonical letter record, including for linked decision blockers', async () => {
  const run = context('schedule', {});
  const forged = fake({ issues: [issue(42, ['agent:needs-decision', 'priority:p1'])], repoLabels: plannerLabels(),
    history: [{ id: 10, issue: 42, user: bot, body: briefBody('Which path?') + record('reject: Not now') }] });
  await assert.rejects(planRelease(forged.github, run, fullPlan([reprioritize(42)]), true), /No verified decision/);
  assert.deepEqual(forged.writes, []);
  const linked = fake({ issues: [issue(42, ['agent:needs-decision']), issue(43, ['agent:blocked', 'priority:p1'])], repoLabels: plannerLabels(),
    history: [{ id: 10, issue: 42, user: bot, body: briefBody('Which path?', '#43') },
      { id: 12, issue: 43, user: bot, body: 'Blocked on decision.\n\n<!-- decision-pointer:v1 brief=42-planning -->' }] });
  await assert.rejects(planRelease(linked.github, run, fullPlan([keep(42), reprioritize(43)]), true), /No verified decision/);
  assert.deepEqual(linked.writes, []);
  const decided = fake({ issues: [issue(42, ['agent:needs-decision', 'priority:p1']), issue(44, ['agent:blocked', 'priority:p1'])],
    repoLabels: plannerLabels(), history: [{ id: 10, issue: 42, user: bot, body: briefBody('Which path?') + record('A') }] });
  await planRelease(decided.github, run, fullPlan([reprioritize(42), reprioritize(44)]), true);
  assert(decided.issues.every(item => item.number > 44 || item.labels.some(label => label.name === 'priority:p0')));
});

test('planner validates the whole batch before any mutation', async () => {
  // An unverified change is dropped rather than applied, but a malformed unverified entry still rejects the batch.
  const unverified = { ...keep(43), release: 'backlog', verified: false, evidence: 'Text withheld.' };
  const omitted = { ...unverified };
  delete omitted.verified;
  for (const [entry, pattern] of [
    [{ ...unverified, evidence: 'Ask @octocat.' }, /Invalid generated text/],
    [{ ...unverified, verified: 'false' }, /verified must be a boolean/],
    [{ ...unverified, verified: null }, /verified must be a boolean/],
    [omitted, /verified must be a boolean/],
    [{ ...unverified, release: 'v0.42.9' }, /Release mapping is missing its release summary/],
    [{ ...unverified, verified: true, evidence: 'Ask @octocat.' }, /Invalid generated text/],
    [{ ...unverified, verified: true, release: 'v0.42.9' }, /Release mapping is missing its release summary/],
  ]) {
    const f = fake({ issues: [issue(42, readyTags), issue(43, [], outsider)], repoLabels: plannerLabels() });
    await assert.rejects(planRelease(f.github, context('schedule', {}), fullPlan([reprioritize(42), entry]), true), pattern);
    assert.deepEqual(f.writes, []);
  }
});

test('planner skips unverified scope changes and applies the verified rest of the batch', async () => {
  // Replays run 52767372653: an unverified backlog move for an issue with withheld text discarded a verified placement.
  const milestone = { number: 1, title: 'v0.42.6', state: 'open' };
  const make = () => fake({ milestones: [structuredClone(milestone)], repoLabels: plannerLabels(), issues: [issue(42, readyTags),
    issue(43, [...readyTags, 'release:v0.42.6'], { milestone: structuredClone(milestone) }), issue(44, ['type:bug'])] });
  const plan = fullPlan([
    { ...keep(42), release: 'v0.42.7', evidence: 'Verified release scope.' },
    { ...keep(43), release: 'backlog', priority: 'p2', verified: false, evidence: 'Text withheld.' },
    { ...keep(44), release: 'v0.42.9', verified: false, evidence: 'Text withheld.' },
  ], { releases: [{ version: 'v0.42.7', summary: 'Patch.' }, { version: 'v0.42.9', summary: 'Unverified.' }] });
  const skipped = [
    /^- Scope or priority change #43: release backlog and priority p2 not applied without verified evidence\.$/m,
    /^- Scope or priority change #44: release v0\.42\.9 not applied without verified evidence\.$/m,
  ];
  const dry = make();
  const preview = await planRelease(dry.github, context('schedule', {}), plan, false);
  skipped.forEach(line => assert.match(preview, line));
  assert.deepEqual(dry.writes, []);
  const live = make();
  const untouched = structuredClone(live.issues.slice(1));
  const summary = await planRelease(live.github, context('schedule', {}), plan, true);
  assert.equal(live.issues[0].milestone?.title, 'v0.42.7');
  assert(live.issues[0].labels.some(label => label.name === 'release:v0.42.7'));
  assert.deepEqual(live.issues.slice(1, 3), untouched);
  assert(!live.writes.some(([, data]) => [43, 44].includes(data.issue_number)));
  assert(!live.writes.some(([, data]) => /v0\.42\.9/.test(`${data.title} ${data.name}`)));
  assert.deepEqual(live.issues.filter(item => /^Release v/.test(item.title)).map(item => item.title), ['Release v0.42.7']);
  const tracker = live.issues.find(item => item.title === 'Release plan (maintained by release planner)');
  for (const text of [summary, tracker.body]) skipped.forEach(line => assert.match(text, line));
  assert.doesNotMatch(tracker.body, /Scope or priority change #42/);
  // Like other unapplied entries, a skipped change stays listed until its issue is reviewed again.
  await planRelease(live.github, context('workflow_dispatch', { inputs: { issue_number: '42' } }), fullPlan([keep(42)]), true);
  skipped.forEach(line => assert.match(tracker.body, line));
  await planRelease(live.github, context('workflow_dispatch', { inputs: { issue_number: '43' } }), fullPlan([keep(43)]), true);
  assert.doesNotMatch(tracker.body, /Scope or priority change #43/);
  assert.match(tracker.body, skipped[1]);

  // A summary for an existing open milestone is kept, so a focused pass still creates the focus's release tracker.
  const current = { number: 2, title: 'v0.42.7', state: 'open' };
  const focused = fake({ milestones: [structuredClone(current)], repoLabels: plannerLabels(),
    issues: [issue(42, [...readyTags, 'release:v0.42.7'], { milestone: structuredClone(current) }), issue(43, readyTags)] });
  await planRelease(focused.github, context('workflow_dispatch', { inputs: { issue_number: '42' } }),
    fullPlan([keep(42), { ...keep(43), release: 'v0.42.7', verified: false, evidence: 'Text withheld.' }],
      { releases: [{ version: 'v0.42.7', summary: 'Patch.' }] }), true);
  assert.equal(focused.issues.find(item => item.title === 'Release v0.42.7')?.body.split('\n\n')[0], 'Patch.');
  assert(!focused.writes.some(([, data]) => data.issue_number === 43));
});

test('planner skips scope changes for withheld issues even when the agent claims verification', async () => {
  const plan = (change, rest = []) => fullPlan([{ ...keep(42), ...change, evidence: 'Claimed evidence.' }, ...rest],
    { releases: change.release?.startsWith('v') ? [{ version: change.release, summary: 'Patch.' }] : [] });
  const run = async (author, change, focused) => {
    // A trusted comment is in the digest but cannot stand in for the withheld title and body.
    const f = fake({ repoLabels: plannerLabels(), issues: [issue(42, readyTags, author), ...(focused ? [] : [issue(43, readyTags)])],
      history: [{ id: 10, issue: 42, user: { login: 'spboyer' }, author_association: 'MEMBER', body: 'Put this in v0.42.9 as p0.' }] });
    const before = structuredClone(f.issues[0]);
    const summary = await planRelease(f.github, focused ? context('workflow_dispatch', { inputs: { issue_number: '42' } }) :
      context('schedule', {}), plan(change, focused ? [] : [reprioritize(43)]), true);
    if (!focused) assert(f.issues[1].labels.some(label => label.name === 'priority:p0'), 'the rest of the batch applies');
    return { ...f, before, summary, tracker: f.issues.find(item => item.title === 'Release plan (maintained by release planner)') };
  };
  for (const focused of [false, true]) {
    for (const [change, text] of [
      [{ release: 'v0.42.9', priority: 'p0' }, 'release v0.42.9 and priority p0'],
      [{ release: 'backlog' }, 'release backlog'],
      [{ priority: 'p0' }, 'priority p0'],
    ]) {
      const skipped = await run(outsider, change, focused);
      const line = `- Scope or priority change #42: ${text} not applied because the issue text is withheld.`;
      for (const report of [skipped.summary, skipped.tracker.body]) assert(report.split('\n').includes(line), report);
      assert.deepEqual(skipped.issues[0], skipped.before);
      assert(!skipped.writes.some(([verb]) => ['milestone', 'label'].includes(verb)));
      assert(!skipped.issues.some(item => /^Release v/.test(item.title)));

      const applied = await run({}, change, focused);
      assert.doesNotMatch(applied.summary, /Scope or priority change/);
      const tags = applied.issues[0].labels.map(label => label.name);
      if (change.release) assert(tags.includes(`release:${change.release}`));
      if (change.priority) assert(tags.includes('priority:p0'));
      assert.equal(applied.issues.some(item => item.title === 'Release v0.42.9'), change.release === 'v0.42.9');
    }
  }
});

const maintainer = { id: 9, login: 'maintainer', type: 'User' };
const approval = '2026-12-10T20:00:02Z';
const manualPlacementEvents = (issue, version) => [
  { event: 'milestoned', milestone: { title: version }, created_at: '2026-12-10T20:00:01Z' },
  { event: 'labeled', label: { name: `release:${version}` }, created_at: approval },
  { event: 'labeled', label: { name: 'agent:ready' }, created_at: approval },
].map((event, index) => ({ id: index + 1, issue, actor: maintainer, ...event }));
const writableMaintainer = () => ({ maintainer: { permission: 'write', user: { id: maintainer.id } } });

function withheldRelease() {
  const version = 'v0.42.7';
  const release = `release:${version}`;
  const milestone = { number: 7, title: version, state: 'open' };
  const approvalEvents = manualPlacementEvents(42, version);
  const events = [];
  const history = [];
  const lastEditedAt = {};
  const collaboratorPermissions = writableMaintainer();
  const member = issue(42, [...readyTags, release, 'agent:ready'], { ...outsider, body: 'Withheld contents.', milestone, updated_at: approval });
  const f = fake({ issues: [member], repoLabels: plannerLabels(), milestones: [milestone],
    events, history, lastEditedAt, collaboratorPermissions });
  const run = context('schedule', {});
  const sweep = (proposal = { issues: [{ ...keep(42), verified: false, evidence: 'Text withheld.' }] }, ctx = run) =>
    planRelease(f.github, ctx, fullPlan(proposal.issues, {
      releases: [{ version, summary: 'Patch.' }], ...proposal,
    }), true);
  const tracker = () => f.issues.find(item => item.title === `Release ${version}`);
  const ready = () => tracker().labels.some(label => label.name === 'release:ready');
  const marker = () => tracker().body.match(/<!-- waza-release-verified:(\S*) -->/)[1];
  return { f, member, approvalEvents, events, history, lastEditedAt, collaboratorPermissions, sweep, ready, marker, tracker };
}

test('maintainer placement verifies a withheld member and grants release readiness on the second sweep', async () => {
  const { member, approvalEvents, events, history, sweep, ready, marker } = withheldRelease();
  // GitHub timestamps and event order are independent of the issue's timestamp.
  member.updated_at = '2026-12-10T20:00:03Z';
  events.push(...approvalEvents.toReversed());
  await sweep();
  assert.equal(marker(), `42@${member.updated_at}`);
  assert.equal(ready(), false);
  await sweep();
  assert.equal(ready(), true);

  history.push({ issue: 42, id: 100, user: outsider.user, body: 'An ordinary comment.' });
  member.updated_at = '2026-12-10T20:00:04Z';
  await sweep();
  assert.equal(marker(), `42@${member.updated_at}`);
  assert.equal(ready(), true);

  member.labels.push({ name: 'documentation' });
  member.updated_at = '2026-12-10T20:00:05Z';
  events.push({ id: 4, issue: 42, actor: { ...bot, type: 'Bot' }, event: 'labeled',
    label: { name: 'documentation' }, created_at: member.updated_at });
  await sweep();
  assert.equal(marker(), `42@${member.updated_at}`);
  assert.equal(ready(), true);
});

test('withheld release verification requires current human placement and permission evidence', async t => {
  const warnings = t.mock.method(console, 'warn', () => {});
  for (const [name, change, reason] of [
    ['missing events', ({ events }) => events.splice(0), /readiness must follow/],
    ['superseded milestone', ({ events }) => events.push({
      ...events[0], id: 4, event: 'demilestoned', created_at: approval,
    }), /readiness must follow/],
    ['readiness removed', ({ events }) => events.push({
      ...events[2], id: 4, event: 'unlabeled', created_at: approval,
    }), /readiness must follow/],
    ['sticky approval predates replacement label', ({ events }) => events[1].id = 4, /readiness must follow/],
    ['placement by bot', ({ events }) => events[1].actor = { ...bot, type: 'Bot' }, /human actors/],
    ['approval by app', ({ events }) => events[2].performed_via_github_app = { slug: 'app' }, /human actors/],
    ['read access', ({ collaboratorPermissions }) => collaboratorPermissions.maintainer.permission = 'read', /lacks repository write access/],
    ['missing permission', ({ collaboratorPermissions }) => delete collaboratorPermissions.maintainer.permission, /response did not verify/],
    ['lookup denied', ({ collaboratorPermissions }) => {
      collaboratorPermissions.maintainer = Object.assign(new Error('Resource not accessible by integration'), { status: 403 });
    }, /permission lookup failed \(HTTP 403\)/],
  ]) {
    const fixture = withheldRelease();
    const { approvalEvents, events, member, f, sweep, ready, marker, tracker } = fixture;
    events.push(...approvalEvents);
    // An unrelated trusted member must still be verified and keep progressing.
    f.issues.push(issue(43, member.labels.map(label => label.name),
      { milestone: member.milestone, updated_at: member.updated_at }));
    const proposal = { issues: [keep(43)], keep: [42] };
    await sweep(proposal);
    assert.equal(marker(), `42@${member.updated_at},43@${member.updated_at}`, name);
    await sweep(proposal);
    assert.equal(ready(), true, name);

    change(fixture);
    const summary = await sweep(proposal);
    assert.equal(ready(), false, name);
    assert.equal(marker(), `43@${member.updated_at}`, name);
    assert.match(warnings.mock.calls.at(-1).arguments[0], reason, name);
    assert.match(tracker().body, reason, name);
    assert.match(summary, reason, name);
  }
});

test('title and body edits withdraw withheld verification, even in the approval second', async () => {
  for (const [field, seconds] of [['title', 0], ['body', 0], ['title', 1], ['body', 1]]) {
    const { f, member, approvalEvents, events, lastEditedAt, sweep, ready, marker } = withheldRelease();
    events.push(...approvalEvents);
    // The withheld member is not the selected issue when the edit is detected.
    const trusted = issue(43, member.labels.map(label => label.name), { milestone: member.milestone, updated_at: member.updated_at });
    f.issues.push(trusted);
    const plan = { issues: [{ ...keep(42), verified: false }, keep(43)] };
    await sweep(plan);
    await sweep(plan);
    assert.equal(ready(), true);
    const edit = `2026-12-10T20:00:0${2 + seconds}Z`;
    member[field] += ' Edited by the author.';
    member.updated_at = edit;
    if (field === 'title') events.push({ id: 4, event: 'renamed', issue: 42, created_at: edit, actor: outsider.user });
    else lastEditedAt[42] = edit;
    await sweep({ issues: [keep(43)] }, context('workflow_dispatch', { inputs: { issue_number: '43' } }));
    assert.equal(marker(), `43@${trusted.updated_at}`, `${field} +${seconds}s`);
    assert.equal(ready(), false, `${field} +${seconds}s`);

    member.updated_at = '2026-12-10T20:00:04Z';
    events.push({ ...approvalEvents[2], id: 5, event: 'unlabeled', created_at: member.updated_at },
      { ...approvalEvents[2], id: 6, created_at: member.updated_at });
    await sweep(plan);
    assert.equal(marker(), `42@${member.updated_at},43@${trusted.updated_at}`);
    assert.equal(ready(), true, 'a new maintainer approval covers the revised content');
  }
});

test('agent proposals cannot grant or revoke readiness on withheld members', async () => {
  const { f, member, approvalEvents, events, history, sweep, ready, marker } = withheldRelease();
  member.labels = member.labels.filter(l => l.name !== 'agent:ready');
  const grant = await sweep({ issues: [{ ...keep(42), readiness: 'ready', dependencies: [],
    evidence: 'Claimed evidence.', acceptance: 'Claimed criteria.', size: { lines: 42 } }] });
  assert.match(grant, /Ready proposal #42: ready not applied because the issue text is withheld/);
  assert(!member.labels.some(l => l.name === 'agent:ready'));
  assert.equal(marker(), '');
  member.labels.push({ name: 'agent:ready' });
  events.push(...approvalEvents);
  const rejection = { issues: [{ ...keep(42), readiness: 'not-ready', evidence: 'Claimed rejection.' }] };
  const summary = await sweep(rejection);
  assert.match(summary, /Ready proposal #42: not-ready not applied because the issue text is withheld/);
  assert.equal(marker(), `42@${member.updated_at}`);
  assert.equal(ready(), true);
  assert(!f.writes.some(([verb, data]) => ['add', 'remove', 'comment'].includes(verb) && data.issue_number === 42));

  member.labels.push({ name: 'needs-author-feedback' });
  history.push({ issue: 42, id: 1, user: bot, body: '<!-- waza-author-feedback:v1 -->' },
    { issue: 42, id: 2, user: outsider.user, body: 'Not a verified response.' });
  await sweep({ issues: [{ ...keep(42), author_response: 2 }] });
  assert(member.labels.some(l => l.name === 'needs-author-feedback'));
  assert(!member.labels.some(l => l.name === 'agent:ready'), 'failed live prerequisites still clear readiness');
  assert.equal(ready(), false);
});

test('withheld verification rejects issue changes during evidence collection', async () => {
  const { f, approvalEvents, events, sweep, ready, marker } = withheldRelease();
  events.push(...approvalEvents);
  await sweep();
  const listEvents = f.github.rest.issues.listEvents;
  f.github.rest.issues.listEvents = async args => {
    const evidence = await listEvents(args);
    if (events.length === 3) events.push({ ...approvalEvents[2], id: 4, actor: { ...bot, type: 'Bot' } });
    return evidence;
  };
  const result = await sweep();
  assert.match(result, /issue history changed while collecting evidence/);
  assert.equal(marker(), '');
  assert.equal(ready(), false);
});

test('a failed permission read does not block another member approved by the same maintainer', async () => {
  const { f, member, approvalEvents, events, sweep, ready, marker } = withheldRelease();
  f.issues.push({ ...structuredClone(member), number: 43 });
  events.push(...approvalEvents, ...manualPlacementEvents(43, member.milestone.title));
  const lookup = f.github.rest.repos.getCollaboratorPermissionLevel;
  let calls = 0;
  f.github.rest.repos.getCollaboratorPermissionLevel = async args =>
    ++calls === 1 ? { status: 503 } : lookup(args);
  await sweep({ issues: [42, 43].map(number => ({ ...keep(number), verified: false })) });
  assert.equal(marker(), `43@${member.updated_at}`);
  assert.equal(ready(), false);
});

test('a focused pass withdraws stale withheld readiness on an unrelated tracker without rewriting it', async () => {
  const { f, member, approvalEvents, events, lastEditedAt, sweep, tracker, ready } = withheldRelease();
  f.issues.push(issue(43, readyTags));
  events.push(...approvalEvents);
  const proposal = { issues: [42, 43].map(keep) };
  await sweep(proposal);
  await sweep(proposal);
  assert.equal(ready(), true);
  const { body } = tracker();
  lastEditedAt[42] = member.updated_at;
  await sweep({ issues: [keep(43)], releases: [] }, context('workflow_dispatch', { inputs: { issue_number: '43' } }));
  assert.equal(ready(), false);
  assert.equal(tracker().body, body);
});

test('a skipped change seeds no tracker in an open milestone unless the release is otherwise in use', async () => {
  const milestone = { number: 1, title: 'v0.42.9', state: 'open' };
  const run = async (author, extra = []) => {
    const f = fake({ repoLabels: plannerLabels(), milestones: [structuredClone(milestone)], issues: [issue(42, readyTags, author), ...extra] });
    await planRelease(f.github, context('schedule', {}), fullPlan([{ ...keep(42), release: 'v0.42.9', evidence: 'Claimed evidence.' },
      ...extra.filter(item => !item.labels.some(label => label.name === 'agent:tracking')).map(item => keep(item.number))],
    { releases: [{ version: 'v0.42.9', summary: 'Patch.' }] }), true);
    assert.equal(f.issues[0].milestone?.title, author === outsider ? undefined : 'v0.42.9');
    return { labels: f.writes.filter(([verb]) => verb === 'label').map(([, data]) => data.name),
      tracker: f.issues.find(item => item.title === 'Release v0.42.9')?.body.split('\n\n')[0] };
  };
  const created = { labels: ['release:v0.42.9'], tracker: 'Patch.' };
  assert.deepEqual(await run(outsider), { labels: [], tracker: undefined });
  assert.deepEqual(await run({}), created);
  assert.deepEqual(await run(outsider, [issue(43, readyTags, { milestone: structuredClone(milestone) })]), created);
  assert.deepEqual(await run(outsider, [issue(43, readyTags, { user: { ...bot, type: 'Bot' }, body: '> gh-aw-workflow-id: go-fan' })]), created);
  assert.deepEqual(await run(outsider, [issue(43, ['agent:tracking', 'type:roadmap'],
    { title: 'Release v0.42.9', body: 'Old summary.', milestone: structuredClone(milestone) })]), created);
});

test('focused planner applies only the focused proposal and reports all skipped entries', async () => {
  const run = context('workflow_dispatch', { inputs: { issue_number: '42' } });
  const assignment = (number, release) => ({ ...keep(number), release, evidence: 'Verified release scope.' });
  const plan = fullPlan([assignment(42, 'v0.42.7'), assignment(43, 'v0.42.9'), assignment(47, 'v0.42.7')], {
    keep: [44],
    releases: [{ version: 'v0.42.7', summary: 'In scope.' }, { version: 'v0.42.9', summary: 'Out of scope.' }],
    briefs: [{ number: 45, question: 'Which path?', options: ['First', 'Second'], recommendation: 'A', blocks: [42] }],
    closures: [{ number: 46, evidence: 'Obsolete.' }],
  });
  const make = () => fake({ issues: [issue(42), issue(43)], repoLabels: plannerLabels() });
  const skipped = /\n### Skipped out-of-focus entries\n- Issue proposal #43\n- Issue proposal #47\n- Keep entry #44\n- Decision brief #45\n- Closure candidate #46(?:\n|$)/;
  const dry = make();
  assert.match(await planRelease(dry.github, run, plan, false), skipped);
  assert.deepEqual(dry.writes, []);
  const live = make();
  assert.match(await planRelease(live.github, run, plan, true), skipped);
  assert.equal(live.issues[0].milestone?.title, 'v0.42.7');
  assert.deepEqual(live.issues[1], issue(43));
  assert.deepEqual(live.writes.filter(([verb]) => verb === 'milestone').map(([, data]) => data.title), ['v0.42.7']);
  assert(!live.issues.some(item => item.title === 'Release v0.42.9'));
  assert(!live.writes.some(([, data]) => [43, 44, 45, 46, 47].includes(data.issue_number)));

  for (const release of plan.releases) {
    const missing = make();
    await assert.rejects(planRelease(missing.github, run, { ...plan, releases: [release] }, true),
      /Release mapping is missing its release summary/);
    assert.deepEqual(missing.writes, []);
  }
});

test('focused planner still accepts in-focus briefs and closure-only coverage', async () => {
  const run = context('workflow_dispatch', { inputs: { issue_number: '42' } });
  const f = fake({ issues: [issue(42, ['agent:needs-decision']), issue(43)], repoLabels: plannerLabels() });
  const brief = { question: 'Which path?', options: ['First', 'Second'], recommendation: 'A', blocks: [] };
  const result = await planRelease(f.github, run, fullPlan([], {
    briefs: [{ number: 42, ...brief, blocks: [43] }, { number: 43, ...brief }],
    closures: [{ number: 42, evidence: 'Retired.' }, { number: 43, evidence: 'Duplicate.' }],
  }), true);
  assert.match(result, /### Closure candidates \(human review\)\n- #42: Retired\.(?:\n|$)/);
  assert.doesNotMatch(result, /#43: Duplicate|Issue proposal #43/);
  assert(f.writes.some(([verb, data]) => verb === 'comment' && data.issue_number === 42 && data.body.includes('blocks=#43')));
  // The blocked issue's pointer is left for the next full sweep, so a focused run writes only to its focus.
  assert(!f.writes.some(([, data]) => data.issue_number === 43));
});

test('focused planner accepts omitted releases without accepting malformed arrays or unsummarized versions', async () => {
  const run = context('workflow_dispatch', { inputs: { issue_number: '1546' } });
  const f = fake({ issues: [issue(1546, ['priority:p1'])], repoLabels: plannerLabels() });
  const { releases, ...proposal } = fullPlan([reprioritize(1546)]);
  await assert.rejects(planRelease(f.github, context('schedule', {}), proposal, true), /Invalid or over-limit planning batch/);
  for (const invalid of [null, {}]) {
    await assert.rejects(planRelease(f.github, run, { ...proposal, releases: invalid }, true), /Invalid or over-limit planning batch/);
  }
  await assert.rejects(planRelease(f.github, run, { ...proposal,
    issues: [{ ...reprioritize(1546), release: 'v0.42.7' }] }, true), /Release mapping is missing its release summary/);
  assert.deepEqual(f.writes, []);
  assert.match(await planRelease(f.github, run, { ...proposal, releases }, false), /0 release proposals/);
  await planRelease(f.github, run, proposal, true);
  assert.deepEqual(f.issues[0].labels, names(['priority:p0']));
  assert(!f.writes.some(([verb]) => verb === 'milestone'));
});

test('planner defaults omitted briefs and closures but rejects null or malformed lists', async () => {
  // Replays run 51340319565: a focused proposal omitted an empty briefs array.
  const run = context('workflow_dispatch', { inputs: { issue_number: '1546' } });
  const f = fake({ issues: [issue(1546, ['priority:p1'])], repoLabels: plannerLabels() });
  const { releases, briefs, closures, ...proposal } = fullPlan([reprioritize(1546)]);
  await assert.rejects(planRelease(f.github, run, { ...proposal, briefs: null, closures }, true), /Invalid or over-limit planning batch/);
  for (const invalid of [null, {}]) {
    await assert.rejects(planRelease(f.github, run, { ...proposal, briefs, closures: invalid }, true), /Invalid closure candidates/);
  }
  assert.deepEqual(f.writes, []);
  await planRelease(f.github, run, proposal, true);
  assert.deepEqual(f.issues[0].labels, names(['priority:p0']));
});

test('focused planner skips unrelated release summaries and still applies the focused brief', async () => {
  // Replays run 50326366821: a focused brief arrived with unassigned summaries, one for a closed milestone.
  const closed = { number: 1, title: 'v0.42.8', state: 'closed' };
  const run = context('workflow_dispatch', { inputs: { issue_number: '42' } });
  const brief = { number: 42, question: 'Which path?', options: ['First', 'Second'], recommendation: 'A', blocks: [] };
  const plan = fullPlan([], { keep: [42, 43], briefs: [brief],
    releases: [{ version: closed.title, summary: 'Unpublished hotfix.' }, { version: 'v0.43.0', summary: 'Next minor.' }] });
  const tracker = number => issue(number, ['agent:tracking'], { title: 'Release v0.43.0' });
  const make = () => fake({ issues: [issue(42, ['agent:needs-decision']), issue(43), tracker(90), tracker(91)],
    repoLabels: plannerLabels(), milestones: [closed] });
  const skipped = /\n### Skipped out-of-focus entries\n- Keep entry #43\n- Release summary v0\.42\.8\n- Release summary v0\.43\.0(?:\n|$)/;
  const dry = make();
  assert.match(await planRelease(dry.github, run, plan, false), /preflight passed for 1 issue proposals, 0 release proposals/);
  assert.deepEqual(dry.writes, []);
  const live = make();
  assert.match(await planRelease(live.github, run, plan, true), skipped);
  assert(live.writes.some(([verb, data]) => verb === 'comment' && data.issue_number === 42 && data.body.includes(brief.question)));
  assert(!live.writes.some(([verb]) => verb === 'milestone'));
  assert(!live.issues.some(item => /^Release v/.test(item.title) && ![90, 91].includes(item.number)));
  assert(!live.writes.some(([, data]) => [43, 90, 91].includes(data.issue_number)));

  // A release the focused issue is actually assigned to must still be open.
  const scoped = make();
  await assert.rejects(planRelease(scoped.github, run, { ...plan,
    issues: [{ ...keep(42), release: closed.title, evidence: 'Verified.' }], keep: [43] }, true), /closed milestone v0\.42\.8/);
  assert.deepEqual(scoped.writes, []);
});

test('focused planner retains a release summary for the focused issue current milestone', async () => {
  const milestone = { number: 1, title: 'v0.42.7', state: 'open' };
  const run = context('workflow_dispatch', { inputs: { issue_number: '42' } });
  const f = fake({ issues: [issue(42, [], { milestone })], repoLabels: plannerLabels(), milestones: [milestone] });
  const summary = 'Current focused release.';
  await planRelease(f.github, run, fullPlan([keep(42), { ...keep(43), release: milestone.title, evidence: 'Verified.' }],
    { releases: [{ version: milestone.title, summary }] }), true);
  const tracker = f.issues.find(item => item.title === `Release ${milestone.title}`);
  assert(tracker?.body.includes(summary));
});

test('focused planner refreshes the target decision without reading unrelated decision history', async () => {
  const milestone = { number: 1, title: 'v0.42.7', state: 'open' };
  const recorded = '- [#43 decision](https://github.com/microsoft/waza/issues/43#issuecomment-11): Which path?';
  const tracker = issue(90, ['type:roadmap', 'agent:tracking', 'release:v0.42.7'], { title: 'Release v0.42.7',
    milestone, body: `Patch.\n\n### Implementation (0/2 ready)\n- #42\n- #43\n\n### Decisions needed\n${recorded}\n\n<!-- waza-release-scope:42,43 -->` });
  const f = fake({ issues: [issue(42, ['agent:needs-decision'], { milestone }),
    issue(43, ['agent:needs-decision'], { milestone }), tracker], repoLabels: plannerLabels(), milestones: [milestone],
  history: [{ id: 10, issue: 42, user: bot, body: briefBody('Focus choice?'),
    html_url: 'https://github.com/microsoft/waza/issues/42#issuecomment-10' }] });
  const list = f.github.rest.issues.listComments;
  f.github.rest.issues.listComments = input => {
    assert.equal(input.issue_number, 42, 'unrelated decision comment reads must not block a focused run');
    return list(input);
  };
  await planRelease(f.github, context('workflow_dispatch', { inputs: { issue_number: '42' } }), fullPlan([keep(42)]), true);
  assert(tracker.body.includes(recorded));
  assert.match(tracker.body, /- \[#42 decision\]\([^)]+\): Focus choice\?/);
});

test('focused planner adds, retargets and removes cross-release decisions without refreshing unrelated trackers', async () => {
  const milestones = ['v0.42.6', 'v0.42.7', 'v0.42.8', 'v0.42.9'].map((title, index) =>
    ({ number: index + 1, title, state: 'open' }));
  const tracker = (number, milestone, member, decisions = 'None found.') => issue(number,
    ['type:roadmap', 'agent:tracking', `release:${milestone.title}`], { title: `Release ${milestone.title}`, milestone,
      body: `Patch.\n\n### Implementation (0/1 ready)\n- #${member}\n\n### Decisions needed\n${decisions}\n\n<!-- waza-release-scope:${member} -->` });
  const carried = '- [#43 decision](https://github.com/microsoft/waza/issues/43#issuecomment-11): Other choice?';
  const first = tracker(90, milestones[1], 43, carried);
  const held = '- #45 for v0.42.7: patch candidate, blocked on #46 (scope backlog)';
  first.body = first.body.replace('\n\n### Decisions needed', `\n\n### Blocked patch candidates (kept out of scope)\n${held}\n\n### Decisions needed`);
  const next = tracker(91, milestones[2], 44);
  const unrelated = tracker(92, milestones[3], 420,
    '- [#420 decision](https://github.com/microsoft/waza/issues/420#issuecomment-12): Unrelated choice?');
  const unrelatedBefore = structuredClone(unrelated);
  const history = [];
  const f = fake({ milestones, history, repoLabels: [...plannerLabels(), ...names(['release:v0.42.8', 'release:v0.42.9'])],
    issues: [...milestones.map((milestone, i) =>
      issue([42, 43, 44, 420][i], [i === 0 ? 'agent:needs-decision' : 'agent:blocked'], { milestone })),
    issue(45, ['release:backlog', 'agent:blocked']), issue(46), first, next, unrelated] });
  const list = f.github.rest.issues.listComments;
  f.github.rest.issues.listComments = input => {
    assert.equal(input.issue_number, 42, 'only the focal issue history may be read');
    return list(input);
  };
  const run = context('workflow_dispatch', { inputs: { issue_number: '42' } });
  const brief = { number: 42, question: 'Which path?', options: ['First', 'Second'], recommendation: 'A' };
  const applyFocus = briefs => planRelease(f.github, run, fullPlan([keep(42)], { briefs }), true);
  const decisions = item => item.body.split('\n\n### Decisions needed\n')[1]?.split('\n\n')[0];
  const focalLine = () => `- [#42 decision](${history.at(-1).html_url}): Which path? (Recommendation: A)`;

  await applyFocus([{ ...brief, blocks: [43] }]);
  assert.equal(decisions(first), `${carried}\n${focalLine()}`);
  assert.equal(decisions(next), 'None found.');

  first.body = first.body.replaceAll('\n', '\r\n');
  await applyFocus([{ ...brief, blocks: [44] }]);
  assert.equal(decisions(first), carried);
  assert.equal(first.body.match(/^### Decisions needed$/gm)?.length, 1);
  assert.doesNotMatch(first.body, /^- \[#42 decision\]\(/m);
  assert(first.body.includes(held));
  assert.equal(decisions(next), focalLine());

  history.at(-1).body += record('A').replace('rev=1 -->', 'rev=2 -->');
  await applyFocus([]);
  assert.equal(decisions(next), 'None found.');
  assert.deepEqual(unrelated, unrelatedBefore);
  assert(!f.writes.some(([, data]) => [43, 44, 45, 46, 92, 420].includes(data.issue_number)));
});

test('focused planner still records a newly held destination outside the current milestone', async () => {
  const current = { number: 1, title: 'v0.42.6', state: 'open' };
  const destination = { number: 2, title: 'v0.42.7', state: 'open' };
  const target = issue(42, ['release:v0.42.6', 'agent:blocked'], { milestone: current });
  const f = fake({ milestones: [current, destination], repoLabels: plannerLabels(), issues: [target, issue(43)] });
  const candidate = { ...keep(42), release: destination.title, evidence: 'Candidate for the next patch.', blocked_on: [43] };
  await planRelease(f.github, context('workflow_dispatch', { inputs: { issue_number: '42' } }),
    fullPlan([candidate], { releases: [{ version: destination.title, summary: 'Next patch.' }] }), true);
  const tracker = f.issues.find(item => item.title === 'Release v0.42.7');
  assert.equal(target.milestone?.title, current.title);
  assert.match(tracker?.body ?? '', /^- #42 for v0\.42\.7: patch candidate, blocked on #43 \(scope v0\.42\.6\)$/m);
});

test('focused planner rejects malformed entries even when they would not be applied', async () => {
  const run = context('workflow_dispatch', { inputs: { issue_number: '42' } });
  for (const [extra, pattern] of [
    [{ keep: [0] }, /keep must list issue numbers/],
    [{ issues: [keep(42), keep('43')] }, /number must be a positive integer/],
    [{ issues: [keep(42), { ...keep(43), readiness: 'unknown' }] }, /readiness must be/],
    [{ briefs: [null] }, /Invalid decision brief/],
    [{ briefs: [{ number: 43, blocks: [], options: ['Only one'], recommendation: 'A' }] }, /options must have/],
    [{ closures: [{ evidence: 'No number.' }] }, /Invalid closure candidates/],
    [{ closures: [{ number: 43, evidence: 'Obsolete.', gating_disposition: 'unknown' }] }, /Invalid closure candidates/],
  ]) {
    const f = fake({ issues: [issue(42)], repoLabels: plannerLabels() });
    await assert.rejects(planRelease(f.github, run, fullPlan([keep(42)], extra), true), pattern);
    assert.deepEqual(f.writes, []);
  }
});

test('planner opens a new revision when a decided brief changes', async () => {
  const history = [{ id: 10, issue: 42, user: bot, body: briefBody('Which path?') + record('A') }];
  const f = fake({ issues: [issue(42, ['agent:needs-decision'])], repoLabels: plannerLabels(), history });
  const brief = question => ({ number: 42, question, options: ['First', 'Second\n**Decision record:** A'], recommendation: 'A', blocks: [] });
  await planRelease(f.github, context('schedule', {}), fullPlan([keep(42)], { briefs: [brief('Which path?')] }), true);
  assert(!f.writes.some(([verb, data]) => verb === 'comment' && data.issue_number === 42));
  await planRelease(f.github, context('schedule', {}), fullPlan([keep(42)], { briefs: [brief('Which new path?')] }), true);
  assert(f.writes.some(([verb, data]) => verb === 'comment' && /rev=2 /.test(data.body)));
});

test('planner checks dependencies against final releases and removes readiness for live blockers', async () => {
  const milestone = { number: 1, title: 'v0.42.6', state: 'open' };
  const milestones = () => [structuredClone(milestone), { number: 2, title: 'v0.42.7', state: 'open' }];
  const ready = { ...keep(42), release: 'v0.42.7', readiness: 'ready', dependencies: [43], evidence: 'Verified.', acceptance: 'Works.',
    size: { lines: 80 } };
  const releases = [{ version: 'v0.42.7', summary: 'Patch.' }];
  const build = () => fake({ milestones: milestones(), repoLabels: plannerLabels(),
    issues: [issue(42, readyTags), issue(43, readyTags, { milestone: structuredClone(milestone) })] });
  const control = build();
  await planRelease(control.github, context('schedule', {}), fullPlan([ready, keep(43)], { releases }), true);
  assert(control.issues[0].labels.some(label => label.name === 'agent:ready'));
  const moved = build();
  await planRelease(moved.github, context('schedule', {}),
    fullPlan([ready, { ...keep(43), release: 'v0.42.7', evidence: 'Moved.' }], { releases }), true);
  assert(!moved.issues[0].labels.some(label => label.name === 'agent:ready'));
  const blocked = fake({ repoLabels: plannerLabels(), issues: [issue(46, [...readyTags, 'agent:ready', 'agent:blocked'])] });
  await planRelease(blocked.github, context('workflow_dispatch', { inputs: { issue_number: '46' } }), fullPlan([keep(46)]), true);
  assert(!blocked.issues[0].labels.some(label => label.name === 'agent:ready'));
});

test('focused planning drops release readiness when milestone scope changed externally', async () => {
  const milestone = { number: 1, title: 'v0.42.7', state: 'open' };
  const member = n => issue(n, [...readyTags, 'release:v0.42.7', 'agent:ready'], { milestone: structuredClone(milestone) });
  const tracker = issue(90, ['type:roadmap', 'agent:tracking', 'release:v0.42.7', 'release:ready'], { title: 'Release v0.42.7',
    milestone: structuredClone(milestone), body: 'Patch.\n\n### Implementation (1/1 ready)\n- #42\n\n<!-- waza-release-scope:42 -->' });
  const focus = context('workflow_dispatch', { inputs: { issue_number: '42' } });
  const failed = fake({ milestones: [milestone], repoLabels: plannerLabels(), issues: [member(42), member(44), structuredClone(tracker)] });
  const remove = failed.github.rest.issues.removeLabel;
  failed.github.rest.issues.removeLabel = async data => {
    if (data.issue_number === 90 && data.name === 'release:ready') throw new Error('Bad Gateway');
    return remove(data);
  };
  await assert.rejects(planRelease(failed.github, focus, fullPlan([keep(42)]), true), /Bad Gateway/);
  assert.equal(failed.issues[2].body, tracker.body, 'a failed revocation leaves the approved markers unchanged');
  const f = fake({ milestones: [milestone], repoLabels: plannerLabels(), issues: [member(42), member(44), tracker] });
  await planRelease(f.github, focus, fullPlan([keep(42)]), true);
  assert(!tracker.labels.some(label => label.name === 'release:ready'));
  const order = f.writes.filter(([, data]) => data.issue_number === 90).map(([verb]) => verb);
  assert(order.includes('remove') && order.indexOf('remove') < order.indexOf('update'), order.join());
});

test('planner rechecks linked decisions and decisions proposed in the same batch', async () => {
  const run = context('schedule', {});
  const linked = fake({ issues: [issue(42, ['agent:needs-decision']), issue(43, ['agent:blocked', 'priority:p1'])], repoLabels: plannerLabels(),
    history: [{ id: 10, issue: 42, user: bot, body: briefBody('Which path?', '#43') },
      { id: 11, issue: 43, user: bot, body: briefBody('Local path?').replace('42-planning', '43-planning') + record('A')
        .replace('42-planning', '43-planning') },
      { id: 12, issue: 43, user: bot, body: 'Blocked on decision.\n\n<!-- decision-pointer:v1 brief=42-planning -->' }] });
  await assert.rejects(planRelease(linked.github, run, fullPlan([keep(42), reprioritize(43)]), true), /No verified decision/);
  assert.deepEqual(linked.writes, []);
  const changed = fake({ issues: [issue(42, ['agent:needs-decision', 'priority:p1'])], repoLabels: plannerLabels(),
    history: [{ id: 10, issue: 42, user: bot, body: briefBody('Which path?') + record('A') }] });
  const brief = { number: 42, question: 'Which new path?', options: ['First', 'Second\n**Decision record:** A'], recommendation: 'A', blocks: [] };
  await assert.rejects(planRelease(changed.github, run, fullPlan([reprioritize(42)], { briefs: [brief] }), true), /No verified decision/);
  assert.deepEqual(changed.writes, []);
});

test('planner reports PR and unavailable dependencies without withholding readiness from a valid sibling', async () => {
  const milestone = { number: 1, title: 'v0.42.7', state: 'open' };
  const ready = (number, dependencies) => ({ ...keep(number), readiness: 'ready', dependencies,
    evidence: 'Verified.', acceptance: 'Works.', size: { lines: 120 } });
  const f = fake({ milestones: [milestone], repoLabels: plannerLabels(), issues: [
    ...[42, 43, 44].map(number => issue(number, [...readyTags, 'release:v0.42.7'], { milestone })),
    issue(50, [], { pull_request: {}, state: 'closed', state_reason: 'completed' }),
    issue(51, [], { state: 'closed', state_reason: 'completed' }),
  ] });
  const get = f.github.rest.issues.get;
  f.github.rest.issues.get = async data => {
    if (data.issue_number === 52) throw Object.assign(new Error('Not found'), { status: 404 });
    return get(data);
  };
  const plan = fullPlan([ready(42, [50, 51]), ready(43, [52]), ready(44, [51])],
    { releases: [{ version: milestone.title, summary: 'Patch.' }] });
  const summary = await planRelease(f.github, context('schedule', {}), plan, true);
  for (const text of [summary, ...['Release v0.42.7', 'Release plan (maintained by release planner)']
    .map(title => f.issues.find(item => item.title === title).body)]) {
    assert.match(text, /^- Ready proposal #42: dependency #50 is a pull request; use an issue number\.$/m);
    assert.match(text, /^- Ready proposal #43: dependency #52 is unavailable \(HTTP 404\)\.$/m);
    assert.doesNotMatch(text, /^- Ready proposal #44:/m);
  }
  assert.deepEqual(f.issues.slice(0, 3).map(item => item.labels.some(l => l.name === 'agent:ready')), [false, false, true]);
  assert(!f.issues.find(item => item.title === 'Release v0.42.7').labels.some(l => l.name === 'release:ready'));
});

test('planner routes unflagged and newly ineligible briefs to maintainers without writing decision comments or labels', async () => {
  const milestone = { number: 1, title: 'v0.42.7', state: 'open' };
  const f = fake({ milestones: [milestone], repoLabels: plannerLabels(), issues: [
    issue(42, readyTags, { milestone }), issue(43, [...readyTags, 'agent:blocked'], { milestone }),
    issue(44, ['agent:needs-decision'], { milestone }),
  ] });
  const get = f.github.rest.issues.get;
  let reads = 0;
  f.github.rest.issues.get = async data => {
    const result = await get(data);
    // Reads of #43: the issue loop, its post-write validation, then the brief loop.
    if (data.issue_number === 43 && ++reads === 3) result.data.labels = names(readyTags);
    return result;
  };
  const brief = number => ({ number, question: 'Which path?', options: ['First', 'Second'], recommendation: 'A', blocks: [] });
  const plan = fullPlan([reprioritize(42), keep(43), keep(44)], {
    releases: [{ version: milestone.title, summary: 'Patch.' }], briefs: [brief(42), brief(43), brief(44)],
  });
  const summary = await planRelease(f.github, context('schedule', {}), plan, true);
  for (const text of [summary, ...f.issues.slice(3).map(item => item.body)]) {
    for (const number of [42, 43]) {
      assert.match(text, new RegExp(`^- Decision brief #${number}: .*agent:needs-decision.*agent:blocked`, 'm'));
    }
    assert.doesNotMatch(text, /^- Decision brief #44:/m);
  }
  assert.match(summary, /Which path\?/);
  assert.deepEqual(f.writes.filter(([verb]) => verb === 'comment').map(([, data]) => data.issue_number), [44]);
  assert(f.issues[0].labels.some(l => l.name === 'priority:p0'));
  assert(!f.issues[0].labels.some(l => l.name.startsWith('agent:')));
});

test('focused planner reports skipped readiness and clears its old tracker entry after a successful retry', async () => {
  const f = fake({ issues: [issue(42), issue(43)], repoLabels: plannerLabels() });
  const run = context('workflow_dispatch', { inputs: { issue_number: '42' } });
  const ready = number => ({ ...keep(number), readiness: 'ready', dependencies: [],
    evidence: 'Verified.', acceptance: 'Works.', size: { lines: 120 } });
  const summary = await planRelease(f.github, run, fullPlan([ready(42), ready(43)]), true);
  const tracker = f.issues.find(item => item.title === 'Release plan (maintained by release planner)');
  for (const text of [summary, tracker.body]) {
    assert.match(text, /^- Ready proposal #42: no open release milestone; missing priority label; missing type label; missing area or epic label\.$/m);
    assert.match(text, /^- Ready proposal #43: outside focused issue #42\.$/m);
  }
  const milestone = { number: 1, title: 'v0.42.7', state: 'open' };
  const assignment = { ...ready(42), release: milestone.title };
  f.issues[0].labels = names(readyTags);
  tracker.body = tracker.body.replaceAll('\n', '\r\n');
  await planRelease(f.github, run, fullPlan([assignment], { releases: [{ version: milestone.title, summary: 'Patch.' }] }), true);
  assert(f.issues[0].labels.some(l => l.name === 'agent:ready'));
  assert.doesNotMatch(tracker.body, /^- Ready proposal #42:/m);
  assert.match(tracker.body, /^- Ready proposal #43: outside focused issue #42\.$/m);
});

test('planner reports proposals dropped by evidence deferral without applying their labels or comments', async () => {
  const f = fake({ issues: [issue(42, ['agent:needs-decision'])], repoLabels: plannerLabels() });
  const brief = { number: 42, question: 'Which path?', options: ['First', 'Second'], recommendation: 'A', blocks: [] };
  const ready = { ...keep(42), readiness: 'ready', dependencies: [], evidence: 'Verified.', acceptance: 'Works.', size: { lines: 120 } };
  const plan = fullPlan([ready], { briefs: [brief] });
  const receipt = { ...sweepSelection(f.issues, plan.snapshot), deferred: [42] };
  const summary = await planRelease(f.github, context('schedule', {}), plan, true, receipt);
  for (const text of [summary, f.issues[1].body]) {
    assert.match(text, /^- Ready proposal #42: digest evidence was deferred\.$/m);
    assert.match(text, /^- Decision brief #42: digest evidence was deferred\.$/m);
  }
  assert.deepEqual(f.writes.map(([verb]) => verb), ['tracker']);
});

test('planner never promotes work already merged to main as agent:ready', async () => {
  const milestone = { number: 1, title: 'v0.42.7', state: 'open' };
  const target = issue(42, [...readyTags, 'release:v0.42.7'], { milestone });
  const merged = { number: 200, state: 'MERGED', baseRefName: 'main', baseRepository: { nameWithOwner: 'microsoft/waza' } };
  const f = fake({ issues: [target], milestones: [milestone], repoLabels: plannerLabels(), closingPulls: { 42: [merged] } });
  const run = context('workflow_dispatch', { inputs: { issue_number: '42' } });
  const ready = { ...keep(42), readiness: 'ready', dependencies: [], evidence: 'Verified.', acceptance: 'Works.', size: { lines: 120 } };
  await planRelease(f.github, run, fullPlan([ready], { releases: [{ version: milestone.title, summary: 'Patch.' }] }), true);
  assert(!target.labels.some(l => l.name === 'agent:ready'));
  const tracker = f.issues.find(item => item.title === 'Release v0.42.7');
  assert.match(tracker.body, /^- Ready proposal #42: a closing pull request already merged to main\.$/m);
});

test('focused planner clears an unapplied entry from the old release tracker after an external move', async () => {
  const from = { number: 1, title: 'v0.42.6', state: 'open' };
  const to = { number: 2, title: 'v0.42.7', state: 'open' };
  const target = issue(42, ['release:v0.42.6', 'type:bug', 'area:cli'], { milestone: from });
  const f = fake({ issues: [target], milestones: [from, to], repoLabels: plannerLabels() });
  const run = context('workflow_dispatch', { inputs: { issue_number: '42' } });
  const ready = { ...keep(42), readiness: 'ready', dependencies: [], evidence: 'Verified.', acceptance: 'Works.', size: { lines: 120 } };
  await planRelease(f.github, run, fullPlan([ready], { releases: [{ version: from.title, summary: 'Patch.' }] }), true);
  const tracker = f.issues.find(item => item.title === 'Release v0.42.6');
  assert.match(tracker.body, /^- Ready proposal #42: missing priority label\.$/m);

  Object.assign(target, { milestone: to, labels: names([...readyTags, 'release:v0.42.7']) });
  await planRelease(f.github, run, fullPlan([ready], { releases: [{ version: to.title, summary: 'Next patch.' }] }), true);
  assert(target.labels.some(l => l.name === 'agent:ready'));
  assert.doesNotMatch(tracker.body, /Ready proposal #42:/);
});

test('focused planner carries readiness reasons for held candidates outside the destination milestone', async () => {
  const milestone = { number: 1, title: 'v0.42.7', state: 'open' };
  const candidate = issue(42, [...readyTags, 'agent:blocked', 'release:backlog']);
  const member = issue(43, [...readyTags, 'release:v0.42.7'], { milestone });
  const f = fake({ issues: [candidate, member], milestones: [milestone], repoLabels: plannerLabels() });
  const run = number => context('workflow_dispatch', { inputs: { issue_number: String(number) } });
  const ready = { ...keep(42), release: milestone.title, readiness: 'ready', dependencies: [], evidence: 'Verified.',
    acceptance: 'Works.', size: { lines: 120 } };
  await planRelease(f.github, run(42), fullPlan([ready], { releases: [{ version: milestone.title, summary: 'Patch.' }] }), true);
  const tracker = f.issues.find(item => item.title === 'Release v0.42.7');
  const reason = /^- Ready proposal #42: blocked by agent:blocked, release:backlog; no open release milestone\.$/m;
  assert.match(tracker.body, reason);
  assert(!candidate.milestone);
  await planRelease(f.github, run(43), fullPlan([keep(43)]), true);
  assert.match(tracker.body, /^- #42 for v0\.42\.7: patch candidate, blocked on an unnamed blocker \(scope backlog\)$/m);
  assert.match(tracker.body, reason);
});

test('started issues that fail readiness keep their label but do not make the release ready', async () => {
  const milestone = { number: 1, title: 'v0.42.7', state: 'open' };
  const f = fake({ milestones: [milestone], repoLabels: plannerLabels(), issues: [issue(42, [...readyTags, 'release:v0.42.7', 'agent:ready'],
    { milestone: structuredClone(milestone), assignees: [{ login: 'linus' }] })] });
  const plan = fullPlan([{ ...keep(42), readiness: 'not-ready', evidence: 'Acceptance regressed.' }],
    { releases: [{ version: 'v0.42.7', summary: 'Patch.' }] });
  await planRelease(f.github, context('schedule', {}), plan, true);
  await planRelease(f.github, context('schedule', {}), plan, true);
  const tracker = f.issues.find(item => item.title === 'Release v0.42.7');
  assert(f.issues[0].labels.some(label => label.name === 'agent:ready'));
  assert(!tracker.labels.some(label => label.name === 'release:ready'));
});

test('kept readiness is revalidated and cross-release decision blockers stay visible', async () => {
  const missing = fake({ repoLabels: plannerLabels(), issues: [issue(46, ['squad:linus', 'type:bug', 'area:cli', 'agent:ready'])] });
  await planRelease(missing.github, context('workflow_dispatch', { inputs: { issue_number: '46' } }), fullPlan([keep(46)]), true);
  assert(!missing.issues[0].labels.some(label => label.name === 'agent:ready'));
  const milestone = { number: 1, title: 'v0.42.7', state: 'open' };
  const f = fake({ milestones: [milestone], repoLabels: plannerLabels(), issues: [issue(42, ['agent:needs-decision']),
    issue(43, [...readyTags, 'release:v0.42.7', 'agent:blocked'], { milestone: structuredClone(milestone) })],
  history: [{ id: 10, issue: 42, user: bot, body: briefBody('Which path?', '#43'),
    html_url: 'https://github.com/microsoft/waza/issues/42#issuecomment-10' }] });
  await planRelease(f.github, context('schedule', {}), fullPlan([keep(42), keep(43)], { releases: [{ version: 'v0.42.7', summary: 'Patch.' }] }), true);
  assert.match(f.issues.find(item => item.title === 'Release v0.42.7').body, /#42 decision/);
});

test('planner read path uses only commands the compiled shell allowlist permits', () => {
  const fs = require('node:fs');
  const path = require('node:path');
  const workflows = path.join(__dirname, '..', 'workflows');
  const lock = fs.readFileSync(path.join(workflows, 'waza-planner.lock.yml'), 'utf8');
  const launch = lock.split(/\r?\n/).find(line => line.includes('copilot_harness.cjs'));
  assert(launch, 'compiled Copilot launch line');
  const allowed = [...launch.matchAll(/shell\(([^)]*)\)/g)].map(match => match[1]);
  const permitted = command => {
    const unquoted = command.replace(/'[^']*'/g, '');
    if (/\$\(|`|\$\?/.test(unquoted)) return false;
    const outside = unquoted.replace(/"[^"]*"/g, '');
    if (/&&|;|\||>|<|(?:^|\s)cd\s/.test(outside)) return false;
    const words = outside.trim().split(/\s+/);
    return allowed.some(entry => entry.endsWith(':*') ? words[0] === entry.slice(0, -2) :
      entry.split(' ').every((word, index) => words[index] === word));
  };
  for (const denied of [
    'mkdir -p /tmp/gh-aw/agent && gh issue list --repo microsoft/waza',
    "gh issue list --repo microsoft/waza --json number | python3 -c 'print(1)'",
    'gh issue list --repo microsoft/waza; echo "exit=$?"',
    'cd /home/runner/work/waza/waza',
    'mkdir -p /tmp/elsewhere',
    'gh api "$(python3 -c 1)"',
    'gh api "`python3 -c 1`"',
  ]) assert.equal(permitted(denied), false, denied);
  const source = fs.readFileSync(path.join(workflows, 'waza-planner.md'), 'utf8');
  const block = /<!-- waza-planner-read-path:begin -->\r?\n```bash\r?\n([\s\S]*?)\r?\n```\r?\n<!-- waza-planner-read-path:end -->/.exec(source);
  assert(block, 'planner read path block');
  const commands = block[1].split(/\r?\n/).filter(Boolean);
  assert(commands.length >= 3);
  for (const command of commands) assert(permitted(command), command);
  assert(!commands.some(command => /^gh\s/.test(command)), 'issue inventory comes from the pre-agent digest');
  assert(!allowed.some(entry => /^(?:mkdir|python3?|rm)\b/.test(entry)), 'scratch and interpreter commands stay denied');
  const steps = lock.slice(lock.indexOf('Build Waza planning digest'), lock.indexOf('Install GitHub Copilot CLI'));
  assert(steps.includes("writeDigest(github, '/tmp/gh-aw/planning', context.payload.inputs?.issue_number,"),
    'the dispatch target reaches the digest before the agent');
  for (const needed of ['/tmp/gh-aw/planning/summary.json', '/tmp/gh-aw/planning/issues-NN.jsonl', 'CHANGELOG.md']) {
    assert(commands.some(command => command.includes(needed)), needed);
  }
  const applyJob = lock.slice(lock.indexOf('\n  apply_release_plan:'), lock.indexOf('\n  conclusion:'));
  assert.match(applyJob, /\n {6}actions: read\b/, 'apply job can read its own run start for snapshot binding');
  assert.match(steps, /name: waza-planner-sweep-\$\{\{ github.run_attempt \}\}/);
  assert.match(applyJob, /name: waza-planner-sweep-\$\{\{ github.run_attempt \}\}/);
});

test('incomplete batches never apply and complete batches must cover every open issue', async () => {
  const run = context('schedule', {});
  const older = issue(47, readyTags, { created_at: '2026-12-01T00:00:00Z' });
  const incomplete = fake({ repoLabels: plannerLabels(), issues: [issue(42, readyTags), older] });
  await assert.rejects(planRelease(incomplete.github, run, fullPlan([keep(42), keep(47)], { complete: false }), true), /Incomplete/);
  await assert.rejects(planRelease(incomplete.github, run, fullPlan([keep(42), keep(47)], { complete: false }), false), /Incomplete/);
  assert.deepEqual(incomplete.writes, []);
  const omitted = fake({ repoLabels: plannerLabels(), issues: [issue(42, readyTags), older] });
  await assert.rejects(planRelease(omitted.github, run, fullPlan([keep(42)]), true), /omits open issues: #47/);
  await assert.rejects(planRelease(omitted.github, run, fullPlan([keep(42)]), false), /omits open issues: #47/);
  assert.deepEqual(omitted.writes, []);
  const newer = fake({ repoLabels: plannerLabels(), issues: [issue(42, readyTags), issue(48, readyTags, { created_at: '2026-12-12T00:00:00Z' })] });
  assert.match(await planRelease(newer.github, run, fullPlan([keep(42)]), false), /preflight passed/);
  const stale = fake({ repoLabels: plannerLabels(), issues: [issue(42, readyTags), older] });
  await assert.rejects(planRelease(stale.github, run, fullPlan([keep(42)], { snapshot: '1970-01-01T00:00:00Z' }), true),
    /snapshot predates this planning run/);
  assert.deepEqual(stale.writes, []);
});

test('sweep admission binds its receipt, rotates only on success, and keeps unreviewed issues out of readiness', async t => {
  const fs = require('node:fs');
  const path = require('node:path');
  const dir = fs.mkdtempSync(path.join(require('node:os').tmpdir(), 'planner-sweep-'));
  const vars = { RUNNER_TEMP: dir, WAZA_PLANNING_WRITES: 'true', GH_AW_SAFE_OUTPUTS_STAGED: 'false',
    GH_AW_AGENT_OUTPUT: path.join(dir, 'proposal.json') };
  const prior = Object.fromEntries(Object.keys(vars).map(key => [key, process.env[key]]));
  Object.assign(process.env, vars);
  t.after(() => {
    for (const [key, value] of Object.entries(prior)) {
      if (value === undefined) delete process.env[key];
      else process.env[key] = value;
    }
    fs.rmSync(dir, { recursive: true, force: true });
  });
  const milestone = { number: 1, title: 'v0.42.6', state: 'open' };
  const tracker = issue(20, ['agent:tracking', 'release:v0.42.6'], {
    title: 'Release v0.42.6', body: 'Existing scope.\n\n<!-- waza-release-scope:7,9,10 -->', milestone,
  });
  const gating = issue(10, [...readyTags, 'release:backlog'], { body: 'gh-aw-workflow-id: go-fan', author_association: 'MEMBER' });
  const ordinary = issue(9, [...readyTags, 'release:v0.42.6', 'agent:ready'], { milestone });
  const carried = issue(7, [...readyTags, 'release:v0.42.6', 'agent:ready'], { milestone, updated_at: '2026-12-01T00:00:00Z' });
  const f = fake({ issues: [...Array.from({ length: 8 }, (_, i) => i === 6 ? carried : issue(i + 1, ['release:backlog'])), ordinary, gating, tracker],
    repoLabels: plannerLabels(), milestones: [milestone] });
  const first = [7, 9, 1, 2, 3, 4, 5, 6];
  const run = async (keep, receipt, extra) => {
    const proposal = fullPlan([], { keep, ...extra });
    fs.writeFileSync(vars.GH_AW_AGENT_OUTPUT, JSON.stringify({ items: [{ type: 'apply_release_plan', proposal: JSON.stringify(proposal) }] }));
    if (receipt) fs.writeFileSync(path.join(dir, 'waza-planner-sweep.json'), JSON.stringify({ snapshot: proposal.snapshot,
      tracker: null, cursor: 0, ceiling: 10, cohort: first, ...receipt }));
    return apply('apply_release_plan', f.github, context('schedule', {}));
  };
  await assert.rejects(run(first), { code: 'ENOENT' });
  await assert.rejects(run(first.slice(1), {}), /omits open issues: #7/);
  await assert.rejects(run([...first, 8], {}), /outside the selected cohort/);
  await assert.rejects(run(first, { cohort: first.toReversed() }), /sweep evidence does not match/);
  await assert.rejects(run(first, { snapshot: '2026-12-11T00:00:01Z' }), /sweep evidence does not match/);
  await assert.rejects(run(first, { intake: 9 }), /sweep evidence does not match/);
  assert.deepEqual(f.writes, []);
  process.env.WAZA_PLANNING_WRITES = 'false';
  assert.match(await run(first, {}), /Cutover disabled/);
  assert.match(await run(first.filter(n => n !== 1), { deferred: [1] }, { closures: [{ number: 1, evidence: 'Fixed.' }] }), /and 0 closure candidates/);
  assert.deepEqual(f.writes, []);
  process.env.WAZA_PLANNING_WRITES = 'true';
  const update = f.github.rest.issues.update;
  f.github.rest.issues.update = async data => {
    if (data.issue_number === tracker.number) throw new Error('Release tracker write failed');
    return update(data);
  };
  await assert.rejects(run(first, {}), /Release tracker write failed/);
  assert(!f.issues.some(i => i.body?.includes('waza-planner-cursor')));
  assert.equal(gating.milestone?.number, milestone.number, 'gating intake schedules an issue outside the cohort');
  assert(!gating.labels.some(l => l.name === 'agent:ready'), 'without granting it readiness');
  f.github.rest.issues.update = update;
  // The failed batch scheduled gating #10 into the release, so it now leads the cohort as an unverified member.
  const second = [7, 9, 10, 1, 2, 3, 4, 5];
  await run(second.slice(0, 7), { cohort: second }, { closures: [{ number: 5, evidence: 'Duplicate of #2.' }] });
  assert(gating.labels.some(l => l.name === 'agent:ready'), 'a reviewed gating member is enforced ready');
    const plan = f.issues.find(i => i.body?.includes('waza-planner-cursor'));
  assert.match(plan.body, /Sweep: 8 reviewed; 2 not reviewed\./);
  assert.match(plan.body, /waza-planner-cursor:v1 5 10 -->/);
  await assert.rejects(run(second, { cohort: second }), /sweep evidence does not match/);
  const rotated = [6, 7, 8, 9, 10, 1, 2, 3];
  await run(rotated, { tracker: plan.number, cursor: 5, cohort: rotated });
  assert.match(plan.body, /waza-planner-cursor:v1 3 10 -->/);
  assert.match(plan.body, /- #5: Duplicate of #2\./, 'an unselected closure candidate stays listed');
  assert(tracker.labels.some(l => l.name === 'release:ready'), 'the release is ready once every member is reviewed');
  carried.labels = carried.labels.filter(l => l.name !== 'type:bug');
  fs.writeFileSync(vars.GH_AW_AGENT_OUTPUT, JSON.stringify({ items: [{ type: 'apply_release_plan', proposal: JSON.stringify(fullPlan([], { keep: [9] })) }] }));
  await apply('apply_release_plan', f.github, context('workflow_dispatch', { inputs: { issue_number: 9 } }));
  assert(!tracker.labels.some(l => l.name === 'release:ready'), 'an unselected member with stale agent:ready cannot keep readiness');
});

test('unverified open-release members lead the cohort, so a nine-member release is ready in two sweeps', async t => {
  const fs = require('node:fs');
  const path = require('node:path');
  const dir = fs.mkdtempSync(path.join(require('node:os').tmpdir(), 'planner-priority-'));
  const vars = { RUNNER_TEMP: dir, WAZA_PLANNING_WRITES: 'true', GH_AW_SAFE_OUTPUTS_STAGED: 'false',
    GH_AW_AGENT_OUTPUT: path.join(dir, 'proposal.json') };
  const prior = Object.fromEntries(Object.keys(vars).map(key => [key, process.env[key]]));
  Object.assign(process.env, vars);
  t.after(() => {
    for (const [key, value] of Object.entries(prior)) {
      if (value === undefined) delete process.env[key];
      else process.env[key] = value;
    }
    fs.rmSync(dir, { recursive: true, force: true });
  });
  const milestone = { number: 1, title: 'v0.43.0', state: 'open' };
  const members = Array.from({ length: 9 }, (_, i) => issue(21 + i, [...readyTags, 'release:v0.43.0', 'agent:ready'],
    { milestone, updated_at: '2026-12-01T00:00:00Z' }));
  const tracker = issue(40, ['agent:tracking', 'release:v0.43.0'], { title: 'Release v0.43.0', milestone,
    body: 'Scope.\n\n<!-- waza-release-scope:21,22,23,24,25,26,27,28,29 -->' });
  const f = fake({ issues: [...Array.from({ length: 20 }, (_, i) => issue(i + 1)), ...members, tracker],
    repoLabels: [{ name: 'release:v0.43.0', color: 'abcdef' }, ...plannerLabels()], milestones: [milestone] });
  const sweep = async () => {
    const proposal = fullPlan([], {});
    const receipt = sweepSelection(f.issues.filter(i => i.state === 'open'), proposal.snapshot);
    proposal.keep = receipt.cohort;
    fs.writeFileSync(path.join(dir, 'waza-planner-sweep.json'), JSON.stringify(receipt));
    fs.writeFileSync(vars.GH_AW_AGENT_OUTPUT, JSON.stringify({ items: [{ type: 'apply_release_plan', proposal: JSON.stringify(proposal) }] }));
    await apply('apply_release_plan', f.github, context('schedule', {}));
    return receipt.cohort;
  };
  assert.deepEqual(await sweep(), [21, 22, 23, 24, 25, 26, 1, 2], 'two rotation slots still advance the backlog');
  assert(!tracker.labels.some(l => l.name === 'release:ready'));
  assert.deepEqual(await sweep(), [27, 28, 29, 3, 4, 5, 6, 7], 'verified members do not repeat');
  assert(tracker.labels.some(l => l.name === 'release:ready'), 'the nine-member release is ready after the second sweep');
});

test('apply undoes at most one proposal encoding layer and still runs the validators', async t => {
  // Replays run 53176535237: the agent escaped every quote in its proposal one extra time.
  const fs = require('node:fs');
  const path = require('node:path');
  const dir = fs.mkdtempSync(path.join(require('node:os').tmpdir(), 'planner-decode-'));
  const vars = { RUNNER_TEMP: dir, WAZA_PLANNING_WRITES: 'true', GH_AW_SAFE_OUTPUTS_STAGED: 'false',
    GH_AW_AGENT_OUTPUT: path.join(dir, 'proposal.json') };
  const prior = Object.fromEntries(Object.keys(vars).map(key => [key, process.env[key]]));
  Object.assign(process.env, vars);
  t.after(() => {
    for (const [key, value] of Object.entries(prior)) {
      if (value === undefined) delete process.env[key];
      else process.env[key] = value;
    }
    fs.rmSync(dir, { recursive: true, force: true });
  });
  const log = t.mock.method(console, 'log', () => {});
  const notices = () => log.mock.calls.map(call => String(call.arguments[0])).filter(line => line.startsWith('::notice::'));
  const overEscape = text => JSON.stringify(text).slice(1, -1);
  const summary = 'Ships "quoted" C:\\path\\waza\nnext line café';
  const encode = proposal => JSON.stringify(proposal).replace('é', '\\u00e9');
  const focused = context('workflow_dispatch', { inputs: { issue_number: '42' } });
  const plan = fullPlan([{ ...keep(42), release: 'v0.42.7', evidence: 'Verified release scope.' }],
    { releases: [{ version: 'v0.42.7', summary }] });
  const triageRun = context('issues', { issue: { number: 42 } });
  const labels = { issue: 42, labels: ['type:bug', 'area:cli'] };
  const requests = {
    apply_release_plan: { run: focused, make: () => fake({ issues: [issue(42)], repoLabels: plannerLabels() }) },
    apply_triage: { run: triageRun, make: () => fake({ issues: [issue(42, ['area:cli'])], repoLabels: names(['type:bug']) }) },
  };
  const applyText = async (type, text) => {
    fs.writeFileSync(vars.GH_AW_AGENT_OUTPUT, JSON.stringify({ items: [{ type, proposal: text }] }));
    const f = requests[type].make();
    log.mock.resetCalls();
    const result = await apply(type, f.github, requests[type].run);
    return { result, writes: f.writes, issues: f.issues };
  };

  for (const [type, proposal] of [['apply_release_plan', plan], ['apply_triage', labels]]) {
    const clean = encode(proposal);
    const expected = await applyText(type, clean);
    assert.notDeepEqual(expected.writes, [], `${type} clean proposal writes`);
    assert.deepEqual(notices(), [], 'a clean proposal emits no notice');
    for (const [encoding, text] of [['escaped', overEscape(clean)], ['quoted', JSON.stringify(clean)]]) {
      assert(text.startsWith(encoding === 'escaped' ? '{\\"' : '"{'), `${encoding} fixture has one extra layer`);
      assert.deepEqual(await applyText(type, text), expected, `${type} ${encoding} proposal applies like the clean one`);
      assert.equal(notices().length, 1);
      assert(!notices()[0].includes('42') && !notices()[0].includes('v0.42'), 'the notice names only the encoding');
    }
  }
  const tracker = (await applyText('apply_release_plan', overEscape(encode(plan)))).issues.find(i => i.title === 'Release v0.42.7');
  assert(tracker.body.includes(summary), 'quotes, backslashes, newlines and \\u escapes survive decoding');

  await assert.rejects(applyText('apply_triage', overEscape(encode({ ...labels, labels: ['release:ready'] }))), /ownership/);
  await assert.rejects(applyText('apply_release_plan', overEscape(encode({ ...plan, releases: [] }))),
    /Release mapping is missing its release summary/);

  const escaped = overEscape(encode(plan));
  for (const [text, message] of [
    [escaped.slice(0, -5), /^Planner proposal is not valid escaped JSON\.$/],
    [escaped.slice(0, -1) + '\\', /^Planner proposal is not valid escaped JSON\.$/],
    [overEscape(escaped), /^Planner proposal is not valid JSON\.$/],
    [JSON.stringify(JSON.stringify(encode(plan))), /^Planner proposal is not a JSON object\.$/],
    [JSON.stringify('not json'), /^Planner proposal is not valid quoted JSON\.$/],
    [overEscape(JSON.stringify(['a'])), /^Planner proposal is not valid JSON\.$/],
    [overEscape(JSON.stringify(JSON.stringify([1, 2]))), /^Planner proposal is not valid JSON\.$/],
    ['[1,2]', /^Planner proposal is not a JSON object\.$/],
    ['null', /^Planner proposal is not a JSON object\.$/],
    ['true', /^Planner proposal is not a JSON object\.$/],
    ['7', /^Planner proposal is not a JSON object\.$/],
    [JSON.stringify('[1,2]'), /^Planner proposal is not a JSON object\.$/],
    ['garbage', /^Planner proposal is not valid JSON\.$/],
    ['', /^Planner proposal is not valid JSON\.$/],
  ]) {
    for (const type of Object.keys(requests)) {
      await assert.rejects(applyText(type, text), error => !(error instanceof SyntaxError) && message.test(error.message), text);
    }
  }
});
test('sweep rotation wraps at its cycle ceiling despite sustained intake', () => {
  const snapshot = '2026-12-11T00:00:00Z';
  const plan = n => issue(99, ['agent:tracking'], { title: 'Release plan (maintained by release planner)', body: `Plan.\n\n<!-- waza-planner-cursor:v1 ${n} -->` });
  const open = Array.from({ length: 18 }, (_, i) => issue(i + 1, ['release:backlog']));
  const wrap = sweepSelection([...open, plan('8 10')], snapshot);
  assert.deepEqual(wrap.cohort, [9, 10, 1, 2, 3, 4, 5, 6], 'issues above the ceiling wait for the next cycle');
  assert.equal(wrap.next, '6 18');
  assert.deepEqual(sweepSelection([...open, plan('6 18')], snapshot).cohort, [7, 8, 9, 10, 11, 12, 13, 14]);
  assert.equal(sweepSelection([...open, plan('10 18')], snapshot).next, '0 18', 'an exactly covered cycle restarts');
  assert.equal(sweepSelection(open.slice(0, 8), snapshot).next, '0 8', 'a first sweep covering every issue restarts');
  assert.throws(() => sweepSelection([...open, plan('x')], snapshot), /Invalid planner sweep cursor/);
  assert.throws(() => sweepSelection([...open, plan('10 9')], snapshot), /Invalid planner sweep cursor/);
  assert.deepEqual(sweepSelection([issue(1), ...open], snapshot).cohort, [1, 2, 3, 4, 5, 6, 7, 8], 'repeated pages do not consume slots');
});

test('sweep intake advances its own cursor through unlabeled issues above the ceiling while the walk advances', () => {
  const snapshot = '2026-12-11T00:00:00Z';
  const plan = issue(99, ['agent:tracking'], { title: 'Release plan (maintained by release planner)',
    body: '<!-- waza-planner-cursor:v1 4 12 -->' });
  // Labels never change between sweeps: kept, needs-decision and closure-candidate issues stay unlabeled.
  const unlabeled = Array.from({ length: 30 }, (_, i) => issue(i + 1, i % 3 ? [] : ['type:bug']));
  const excluded = [issue(31, [], { pull_request: {} }), issue(32, ['type:roadmap']),
    issue(33, [], { created_at: '2026-12-11T00:00:01Z' })];
  const open = [...excluded, ...unlabeled.toReversed(), plan];
  const sweep = () => {
    const result = sweepSelection(open, snapshot);
    plan.body = `<!-- waza-planner-cursor:v1 ${result.next} -->`;
    return result;
  };
  const expected = [
    [[13, 14, 15, 16, 17, 18, 19, 5], '5 12 19', 0],
    [[20, 21, 22, 23, 24, 25, 26, 6], '6 12 26', 19],
    [[27, 28, 29, 30, 7, 8, 9, 10], '10 12 30', 26],
    [[11, 12, 1, 2, 3, 4, 5, 6], '6 30', 30],
    [[7, 8, 9, 10, 11, 12, 13, 14], '14 30', 0],
  ];
  for (const [cohort, next, intake] of expected) {
    const result = sweep();
    assert.deepEqual([result.cohort, result.next, result.intake], [cohort, next, intake]);
  }
  plan.body = '<!-- waza-planner-cursor:v1 28 30 25 -->';
  assert.equal(sweepSelection(open, snapshot).next, '6 30 25', 'a wrap at an unchanged ceiling keeps the intake cursor');
  plan.body = '<!-- waza-planner-cursor:v1 4 12 x -->';
  assert.throws(() => sweepSelection(open, snapshot), /Invalid planner sweep cursor/);

  const milestone = { state: 'open', title: 'v0.42.7' };
  const members = Array.from({ length: 6 }, (_, i) => issue(i + 40, ['release:v0.42.7'], { milestone }));
  plan.body = '<!-- waza-planner-cursor:v1 8 12 13 -->';
  const priority = sweepSelection([...open, ...members], snapshot);
  assert.deepEqual(priority.cohort, [40, 41, 42, 43, 44, 45, 14, 9], 'release verification leads, with a walk slot even during a burst');
  assert.equal(priority.next, '9 12 14');
});

test('unpublished closure candidates require a linked fix verified on main', async () => {
  const run = context('schedule', {});
  const open = { number: 1, title: 'v0.42.6', state: 'open' };
  const shipped = { number: 2, title: 'v0.42.5', state: 'closed' };
  const build = (closingPulls = {}) => fake({ closingPulls, milestones: [open, shipped], repoLabels: plannerLabels(), issues: [
    issue(1253, [...readyTags, 'release:v0.42.6', 'agent:ready'], { milestone: structuredClone(open) }),
    issue(1254, [...readyTags, 'release:v0.42.6']),
    issue(1200, [...readyTags, 'release:v0.42.5'], { milestone: structuredClone(shipped) })] });
  const items = [keep(1253), keep(1254), keep(1200)];
  for (const number of [1253, 1254]) {
    for (const enabled of [false, true]) {
      const f = build();
      await assert.rejects(planRelease(f.github, run, fullPlan(items, { closures: [{ number, evidence: 'Fixed by merged #1271.' }] }), enabled),
        /unpublished v0\.42\.6 without a verified closing PR on main/);
      assert.deepEqual(f.writes, []);
    }
    const oid = 'a'.repeat(40);
    const merged = { number: 1271, state: 'MERGED', baseRefName: 'main',
      baseRepository: { nameWithOwner: 'microsoft/waza' }, mergeCommit: { oid } };
    for (const [pulls, onMain, compares] of [[ [merged], true, 1 ], [ [merged], false, 1 ],
      [ [merged, { ...merged, number: 1272, state: 'OPEN' }], true, 0 ]]) {
      const f = build({ 1253: pulls });
      let comparisons = 0;
      f.github.rest.repos.compareCommitsWithBasehead = async params => {
        assert.deepEqual(params, { owner: 'microsoft', repo: 'waza', basehead: `${oid}...main`, per_page: 1 });
        comparisons++;
        return { data: { status: onMain ? 'ahead' : 'diverged', base_commit: { sha: oid },
          merge_base_commit: { sha: onMain ? oid : 'b'.repeat(40) } } };
      };
      const result = planRelease(f.github, run, fullPlan(items, {
        closures: [{ number: 1253, evidence: 'Fixed by merged #1271; not yet shipped.' }],
      }), true);
      if (onMain && compares) {
        assert.match(await result, /#1253: Fixed by merged #1271; not yet shipped\./);
        assert.equal(f.issues.find(item => item.number === 1253).state, 'open');
      } else {
        await assert.rejects(result, /without a verified closing PR on main/);
        assert.deepEqual(f.writes, []);
      }
      assert.equal(comparisons, compares);
    }
  }
  const f = build();
  await planRelease(f.github, run, fullPlan(items, { closures: [{ number: 1200, evidence: 'Shipped in published v0.42.5.' }] }), true);
  assert.match(f.issues.find(item => item.title === 'Release plan (maintained by release planner)').body, /#1200: Shipped in published v0\.42\.5\./);
  const proposed = build();
  const moved = [keep(1253), keep(1254), { ...keep(1200), release: 'v0.43.0', evidence: 'Moved.' }];
  const releases = [{ version: 'v0.43.0', summary: 'Next minor.' }];
  await assert.rejects(planRelease(proposed.github, run, fullPlan(moved, { releases, closures: [{ number: 1200, evidence: 'Fixed.' }] }), true),
    /#1200 is scoped to unpublished v0\.43\.0/);
  assert.deepEqual(proposed.writes, []);
  const focused = build();
  const summary = await planRelease(focused.github, context('workflow_dispatch', { inputs: { issue_number: '1200' } }),
    fullPlan([keep(1200)], { closures: [{ number: 1200, evidence: 'Shipped in published v0.42.5.' }] }), true);
  assert.match(summary, /Closure candidates \(human review\)\n- #1200: Shipped in published v0\.42\.5\./);
});

test('an open release prerequisite without agent:ready keeps the release not ready', async () => {
  const milestone = { number: 1, title: 'v0.42.6', state: 'open' };
  const member = (n, extra = []) => issue(n, [...readyTags, 'release:v0.42.6', ...extra], { milestone: structuredClone(milestone) });
  const f = fake({ milestones: [milestone], repoLabels: plannerLabels(),
    issues: [member(1253, ['agent:ready']), member(1254, ['agent:ready']), member(1281)] });
  const plan = fullPlan([keep(1253), keep(1254), keep(1281)], { releases: [{ version: 'v0.42.6', summary: 'Patch.' }] });
  await planRelease(f.github, context('schedule', {}), plan, true);
  await planRelease(f.github, context('schedule', {}), plan, true);
  const tracker = f.issues.find(item => item.title === 'Release v0.42.6');
  assert.match(tracker.body, /Implementation \(2\/3 ready\)/);
  assert(!tracker.labels.some(label => label.name === 'release:ready'));
});

test('release readiness counts only currently verified closing PRs merged into this repository’s main', async () => {
  const milestone = { number: 1, title: 'v0.42.6', state: 'open' };
  const updated_at = '2026-12-10T00:00:00Z';
  const main = { nameWithOwner: 'microsoft/waza' };
  const merged = { number: 200, state: 'MERGED', baseRefName: 'main', baseRepository: main };
  const run = context('schedule', {});
  for (const [name, pulls, extraLabels, body, verified, count, ready] of [
    ['landed', [merged], [], '', true, 2, true],
    ['landed, repo case differs', [{ ...merged, baseRepository: { nameWithOwner: 'Microsoft/Waza' } }], [], '', true, 2, true],
    ['no closing PR', [], [], '', true, 1, false],
    ['open PR', [{ ...merged, state: 'OPEN' }], [], '', true, 1, false],
    ['other branch', [{ ...merged, baseRefName: 'develop' }], [], '', true, 1, false],
    ['other repo', [{ ...merged, baseRepository: { nameWithOwner: 'other/waza' } }], [], '', true, 1, false],
    ['unknown repo', [{ ...merged, baseRepository: null }], [], '', true, 1, false],
    ['unverified', [merged], [], '', false, 1, false],
    ['decision blocker', [merged], ['agent:needs-decision'], '', true, 1, false],
    ['open prerequisite', [merged], [], 'Release prerequisite: verify registry publication.', true, 2, false],
  ]) {
    const member = (n, tags, extra) => issue(n, [...readyTags, 'release:v0.42.6', ...tags], { milestone, updated_at, ...extra });
    const landed = member(42, extraLabels, { body, user: { login: 'spboyer' }, author_association: 'MEMBER' });
    const f = fake({ milestones: [milestone], repoLabels: plannerLabels(), issues: [landed, member(43, ['agent:ready'])],
      closingPulls: { 42: pulls } });
    const plan = fullPlan([{ ...keep(42), linked_pr: pulls.length > 0, verified }, keep(43)],
      { releases: [{ version: milestone.title, summary: 'Patch.' }] });
    await planRelease(f.github, run, plan, true);
    const tracker = f.issues.find(item => item.title === `Release ${milestone.title}`);
    assert(!tracker.labels.some(l => l.name === 'release:ready'), `${name}: initial scope must settle`);
    await planRelease(f.github, run, plan, true);
    assert(tracker.body.includes(`Implementation (${count}/2 ready)`), name);
    assert.equal(tracker.labels.some(l => l.name === 'release:ready'), ready, name);
    assert(!landed.labels.some(l => l.name === 'agent:ready'), name);
    if (ready) {
      const focus = context('workflow_dispatch', { inputs: { issue_number: '43' } });
      await planRelease(f.github, focus, fullPlan([keep(43)]), true);
      assert(tracker.labels.some(l => l.name === 'release:ready'), 'carry unchanged verification');
      // A refreshed verification keeps readiness, but under a new approval granted after the new markers,
      // even when another actor re-grants release:ready before the planner rewrites them.
      const readyCount = () => tracker.labels.filter(l => l.name === 'release:ready').length;
      const sweep = async regrant => {
        const before = f.writes.length;
        const update = f.github.rest.issues.update;
        f.github.rest.issues.update = async data => {
          if (regrant && data.issue_number === tracker.number) tracker.labels.push({ name: 'release:ready' });
          return update(data);
        };
        try {
          await planRelease(f.github, run, plan, true);
        } finally {
          f.github.rest.issues.update = update;
        }
        return f.writes.slice(before).filter(([, data]) => data.issue_number === tracker.number)
          .map(([verb, data]) => verb === 'update' ? verb : `${verb}:${data.name ?? data.labels}`);
      };
      for (const [at, regrant] of [['2026-12-10T12:00:00Z', false], ['2026-12-10T13:00:00Z', true]]) {
        f.issues.find(item => item.number === 43).updated_at = at;
        assert.deepEqual(await sweep(regrant), ['remove:release:ready', 'update', ...(regrant ? ['remove:release:ready'] : []),
          'add:release:ready'], `${name} ${at}`);
        assert(tracker.body.includes(`43@${at}`) && readyCount() === 1, name);
      }
      landed.updated_at = '2026-12-10T01:00:00Z';
      await planRelease(f.github, focus, fullPlan([keep(43)]), true);
      assert(tracker.body.includes('Implementation (1/2 ready)'), 'do not carry stale verification');
      assert(!tracker.labels.some(l => l.name === 'release:ready'));
      // Readiness regained on new markers also needs a grant made after them.
      assert.deepEqual(await sweep(true), ['update', 'remove:release:ready', 'add:release:ready'], name);
      assert(tracker.body.includes('42@2026-12-10T01:00:00Z') && readyCount() === 1, name);
      // A summary-only update keeps the approval event; a withdrawal on unchanged markers drops a concurrent re-grant.
      plan.releases[0].summary = 'Patch, revised.';
      assert.deepEqual(await sweep(false), ['update'], name);
      assert(tracker.body.startsWith('Patch, revised.') && readyCount() === 1, name);
      const markersOf = () => tracker.body.match(/<!-- waza-release-\S+ -->/g).join();
      const approved = markersOf();
      landed.body = 'Release prerequisite: verify registry publication.';
      assert.deepEqual(await sweep(true), ['remove:release:ready', 'update', 'remove:release:ready'], name);
      assert(markersOf() === approved && readyCount() === 0, name);
    }
  }
});

test('focused planner maps to a release with an open tracker and keeps that tracker summary', async () => {
  // Replays runs 51340358217 (rejected without a summary) and 51340382185 (replaced the tracker summary).
  const milestone = { number: 1, title: 'v0.42.6', state: 'open' };
  const run = context('workflow_dispatch', { inputs: { issue_number: '42' } });
  const assign = fullPlan([{ ...keep(42), release: 'v0.42.6', evidence: 'Verified scope.' }]);
  const make = withTracker => fake({ milestones: [milestone], repoLabels: plannerLabels(), issues: [issue(42, readyTags),
    ...(withTracker ? [issue(100, ['type:roadmap', 'agent:tracking', 'release:v0.42.6'], { title: 'Release v0.42.6', milestone,
      body: 'Sweep summary.\n\n### Implementation (0/0 ready)\n' })] : [])] });
  for (const [name, plan] of [['omitted', assign],
    ['focused summary', { ...assign, releases: [{ version: 'v0.42.6', summary: 'Focused pass on #42 only.' }] }]]) {
    const f = make(true);
    await planRelease(f.github, run, plan, true);
    assert.equal(f.issues[0].milestone?.title, 'v0.42.6', name);
    assert(f.issues[0].labels.some(l => l.name === 'release:v0.42.6'), name);
    assert.match(f.issues[1].body, /^Sweep summary\.\n\n### Implementation \(0\/1 ready\)\n- #42/, name);
  }
  const untracked = make(false);
  await assert.rejects(planRelease(untracked.github, run, assign, true), /Release mapping is missing its release summary/);
  assert.deepEqual(untracked.writes, []);
});

test('planner adds the open milestone release label to a verified member unchanged since the run began', async () => {
  // Replays run 51340339285: #1502 kept its milestone and priority but never received its release label.
  const milestone = { number: 1, title: 'v0.42.6', state: 'open' };
  const written = '2026-12-10T23:30:00Z';
  for (const [name, verified, updated_at, concurrent, labelled, recorded] of [
    ['labelled', true, '2026-12-10T00:00:00Z', false, true, true],
    ['unverified', false, '2026-12-10T00:00:00Z', false, false, false],
    ['changed after the run began', true, '2026-12-11T00:00:00Z', false, false, false],
    ['commented during the write', true, '2026-12-10T00:00:00Z', 'new', true, false],
    ['comment edited during the write', true, '2026-12-10T00:00:00Z', 'edit', true, false],
    ['comment posted before the write', true, '2026-12-10T00:00:00Z', 'baseline', true, false],
  ]) {
    const member = issue(42, readyTags, { milestone, updated_at });
    const history = [{ id: 800, issue: 42, user: { login: 'spboyer' }, body: 'Fixed on main.', updated_at }];
    // Posted after the issue read but before the write, so the issue's own updated_at does not reveal it.
    if (concurrent === 'baseline') history[0].updated_at = '2026-12-10T23:10:00Z';
    const f = fake({ milestones: [milestone], repoLabels: plannerLabels(), issues: [member], history });
    const add = f.github.rest.issues.addLabels;
    f.github.rest.issues.addLabels = async data => {
      await add(data);
      member.updated_at = written;
      if (concurrent === 'new') history.push({ id: 900, issue: 42, user: { login: 'spboyer' }, body: 'The fix is incomplete.', updated_at: written });
      if (concurrent === 'edit') Object.assign(history[0], { body: 'The fix is incomplete.', updated_at: written });
    };
    await planRelease(f.github, context('schedule', {}), fullPlan([{ ...keep(42), verified }],
      { releases: [{ version: 'v0.42.6', summary: 'Patch.' }] }), true);
    assert.equal(member.labels.some(l => l.name === 'release:v0.42.6'), labelled, name);
    const tracker = f.issues.find(item => item.title === 'Release v0.42.6');
    assert.equal(tracker.body.includes(`waza-release-verified:42@${written} -->`), recorded, name);
  }
});

test('a verified member whose fix settled on main counts toward release readiness without a priority', async () => {
  // Replays run 51340382185: #1498 had its release label but no priority, so its release could never be ready.
  const milestone = { number: 1, title: 'v0.42.6', state: 'open' };
  const updated_at = '2026-12-10T00:00:00Z';
  const main = { nameWithOwner: 'microsoft/waza' };
  const merged = { number: 200, state: 'MERGED', baseRefName: 'main', baseRepository: main };
  const layers = { lines: 650, layers: [{ title: 'Validator', lines: 350 }, { title: 'Docs', lines: 300 }] };
  for (const [name, pulls, stamp, count, ready, recorded, mutate, extra, replace, retouch] of [
    ['settled', [merged], updated_at, 2, true, true],
    ['follow-up PR open', [merged, { ...merged, number: 201, state: 'OPEN' }], updated_at, 1, false, true],
    ['changed after the run began', [merged], '2026-12-11T00:00:00Z', 1, false, false],
    ['commented during apply', [merged], updated_at, 1, false, false, 42],
    ['ready member commented during apply', [merged], updated_at, 2, false, true, 43],
    ['reviewed not-ready', [merged], updated_at, 1, false, false, null, { readiness: 'not-ready', evidence: 'Fix incomplete.' }],
    ['planner stack comment', [merged], updated_at, 2, true, true, null, { size: layers }],
    ['stack comment edited after the write', [merged], updated_at, 1, false, false, null, { size: layers }, false, true],
    ['comment replaced during a no-op keep', [merged], updated_at, 1, false, false, null, {}, true],
    ['not landed', [], updated_at, 1, false, true],
  ]) {
    const landed = issue(42, ['type:bug', 'area:cli', 'release:v0.42.6'], { milestone, updated_at: stamp });
    const history = [];
    const f = fake({ milestones: [milestone], repoLabels: plannerLabels(), closingPulls: { 42: pulls }, history,
      issues: [landed, issue(43, [...readyTags, 'release:v0.42.6', 'agent:ready'], { milestone, updated_at })] });
    let started = '2026-12-10T23:00:00Z';
    f.github.rest.actions.getWorkflowRun = async () => ({ data: { run_started_at: started } });
    const during = minutes => new Date(Date.parse(started) + minutes * 60000).toISOString();
    const list = f.github.rest.issues.listForRepo;
    let inventories = 0;
    // The second inventory of a pass is the refreshed one, read after the issue loop.
    f.github.rest.issues.listForRepo = async data => {
      if (mutate && ++inventories % 2 === 0) Object.assign(f.issues.find(i => i.number === mutate), { updated_at: during(30), comments: 1 });
      return list(data);
    };
    const comment = f.github.rest.issues.createComment;
    f.github.rest.issues.createComment = async data => {
      const target = f.issues.find(i => i.number === data.issue_number);
      Object.assign(target, { comments: (target.comments ?? 0) + 1, updated_at: during(40) });
      return comment(data);
    };
    if (retouch) {
      // Someone edits the planner's stack comment after each write, later than either pass started, so no pass reviewed it.
      for (const verb of ['createComment', 'updateComment']) {
        const write = f.github.rest.issues[verb];
        f.github.rest.issues[verb] = async data => {
          const result = await write(data);
          const i = history.findIndex(c => c.id === result.data.id);
          history[i] = { ...history[i], body: `${history[i].body}\nEdited.`, updated_at: '2026-12-11T00:30:00Z' };
          return result;
        };
      }
    }
    // A deleted and replaced comment keeps the count but advances updated_at between the loop read and validation.
    const get = f.github.rest.issues.get;
    let reads = 0;
    f.github.rest.issues.get = async data => {
      if (replace && data.issue_number === 42 && ++reads % 2 === 0) landed.updated_at = during(20);
      return get(data);
    };
    const plan = fullPlan([{ ...keep(42), linked_pr: pulls.length > 0, ...extra }, keep(43)],
      { releases: [{ version: milestone.title, summary: 'Patch.' }] });
    await planRelease(f.github, context('schedule', {}), plan, true);
    const tracker = f.issues.find(item => item.title === 'Release v0.42.6');
    const marked = () => /<!-- waza-release-verified:(\S*) -->/.exec(tracker.body)[1].split(',').map(entry => entry.split('@')[0]);
    assert(tracker.body.includes(`Implementation (${count}/2 ready)`), `${name}: first pass`);
    assert.equal(marked().includes('42'), recorded, `${name}: verification of #42`);
    assert.equal(marked().includes('43'), mutate !== 43, `${name}: verification of #43`);
    started = '2026-12-10T23:50:00Z';
    await planRelease(f.github, context('schedule', {}), plan, true);
    assert(tracker.body.includes(`Implementation (${count}/2 ready)`), name);
    assert.equal(tracker.labels.some(l => l.name === 'release:ready'), ready, name);
    assert(!landed.labels.some(l => l.name.startsWith('priority:') || l.name === 'agent:ready'), name);
    if (ready) {
      // A later sweep with deferred evidence for #42 still counts its unchanged recorded verification.
      await planRelease(f.github, context('schedule', {}), { ...plan, issues: [{ ...plan.issues[0], verified: false }, plan.issues[1]] }, true);
      assert(tracker.labels.some(l => l.name === 'release:ready'), `${name}: carried verification`);
      // A focused pass skips an out-of-focus not-ready proposal, so that proposal cannot withdraw #42's verification.
      await planRelease(f.github, context('workflow_dispatch', { inputs: { issue_number: '43' } }),
        { ...plan, issues: [{ ...plan.issues[0], readiness: 'not-ready', evidence: 'Fix incomplete.' }, plan.issues[1]] }, true);
      assert(tracker.labels.some(l => l.name === 'release:ready'), `${name}: skipped rejection`);
    }
  }
});

test('focused digest bounds deep work independently of backlog size and fails closed on an invalid target', async () => {
  const { buildDigest } = require('./waza-planning.cjs');
  const now = new Date('2026-12-11T00:00:00Z');
  const user = { login: 'spboyer' };
  const open = Array.from({ length: 160 }, (_, i) => issue(i + 1, [], {
    title: `Issue ${i + 1}`, body: i === 0 ? 'Depends on #2.' : 'Unrelated detail.', comments: 1, user, author_association: 'MEMBER',
  }));
  open[2].labels.push({ name: 'agent:tracking' });
  const commentReads = [];
  const linkReads = [];
  const github = {
    request: async (route, { page, state, issue_number }) => {
      if (route.endsWith('/issues')) return { data: state === 'open' ? open.slice((page - 1) * 100, page * 100) : [] };
      if (route.endsWith('/comments')) {
        assert.equal(issue_number, 1);
        commentReads.push(page);
        return { data: page === 1 ? [{ id: 10, body: 'Target comment.', user, author_association: 'MEMBER' }] : [] };
      }
      return { data: [] };
    },
    graphql: async query => {
      assert.match(query, /i1: issue\(number: 1\)/);
      linkReads.push(1);
      return { repository: { i1: { number: 1, closedByPullRequestsReferences: { totalCount: 0, nodes: [] } } } };
    },
  };
  const { summary, chunks } = await buildDigest(github, now, '1');
  assert.equal(summary.focus, 1);
  assert.equal(summary.open_issues, 160);
  assert.equal(summary.open_context.length, 20);
  assert.equal(summary.open_context[0].number, 2);
  assert.deepEqual(summary.issue_files.flatMap(file => file.issues), [1]);
  assert.deepEqual(chunks.flat().map(i => [i.number, i.comments[0].text, i.linked_prs]), [[1, 'Target comment.', []]]);
  assert.deepEqual(commentReads, [1, 2]);
  assert.deepEqual(linkReads, [1]);
  for (const input of [' ', '0x1', '-1', null]) await assert.rejects(buildDigest(github, now, input), /Invalid planner issue number/);
  for (const input of [3, 161]) await assert.rejects(buildDigest(github, now, input), /not an open implementation issue/);
  assert.deepEqual(commentReads, [1, 2]);
  assert.deepEqual(linkReads, [1]);
});

test('focused digest keeps trusted title references to and from the target', async () => {
  const { buildDigest } = require('./waza-planning.cjs');
  const user = { login: 'spboyer' };
  const pulls = [
    { number: 50, title: 'Implementation for #1', body: null, user, author_association: 'MEMBER', head: { ref: 'impl' } },
    { number: 51, title: 'Fix #10', body: 'Unrelated #12.', user, author_association: 'MEMBER', head: { ref: 'other' } },
    { number: 52, title: 'Spoof #1', body: null, user: { login: 'outsider' }, author_association: 'NONE', head: { ref: 'x' } },
  ];
  const github = {
    request: async (route, { page, state }) => {
      if (route.endsWith('/issues')) {
        const open = [issue(1, [], { title: 'Follow-up to #2', user, author_association: 'MEMBER' }),
          ...[2, 3].map(n => issue(n, [], { title: `Issue ${n}`, user, author_association: 'MEMBER' }))];
        return { data: state === 'open' && page === 1 ? open : [] };
      }
      if (route.endsWith('/pulls')) return { data: page === 1 ? pulls : [] };
      return { data: [] };
    },
    graphql: async query => {
      assert.match(query, /i1: issue\(number: 1\)/);
      return { repository: { i1: { number: 1, closedByPullRequestsReferences: { totalCount: 0, nodes: [] } } } };
    },
  };
  const { summary } = await buildDigest(github, new Date('2026-12-11T00:00:00Z'), '1');
  assert.deepEqual(summary.pulls.map(pr => [pr.number, pr.title, pr.references]), [[50, 'Implementation for #1', ['#1']]]);
  assert.deepEqual(summary.open_context.map(i => i.number), [2, 3]);
});

test('digest pages every list to an empty page and withholds untrusted text', async () => {
  const { buildDigest } = require('./waza-planning.cjs');
  const requests = [];
  const member = { login: 'spboyer', type: 'User' };
  const openIssues = Array.from({ length: 160 }, (_, i) => ({ number: i + 1, state: 'open', title: `Issue ${i + 1}`, labels: [],
    user: member, author_association: 'MEMBER', body: `Body ${i + 1} ${'x'.repeat(2000)}`, comments: i === 0 ? 7 : i < 3 ? 1 : 0 }));
  const marker = '\n\n> gh-aw-workflow-id: functional-pragmatist';
  Object.assign(openIssues[0], { state: 'open', body: openIssues[0].body + marker,
    user: { login: 'github-actions[bot]', type: 'Bot' }, author_association: 'CONTRIBUTOR' });
  const layers = Array.from({ length: 8 }, (_, i) => ({ title: `Layer ${i + 1} ${'z'.repeat(51)}`, lines: 200 }));
  const size = { lines: 1600, layers };
  const stackBody = `**Planned stack** for #1: about 1600 changed lines, over the 400-line default PR size.\n\n` +
    layers.map((layer, i) => `${i + 1}. ${layer.title} (about ${layer.lines} lines)`).join('\n') +
    '\n\n<!-- waza-stack-plan:v1 -->';
  const bot = { login: 'github-actions[bot]', type: 'Bot' };
  Object.assign(openIssues[3], { title: 'Outside', user: { login: 'drive-by' }, author_association: 'NONE',
    body: `Ordinary issue.${marker}`, comments: 0 });
  openIssues[159].comments = 1;
  openIssues.push({ number: 501, pull_request: {}, labels: [], user: member });
  const routes = {
    'GET /repos/{owner}/{repo}/issues': ({ state, page }) => state === 'open' ? openIssues.slice((page - 1) * 100, page * 100) : [],
    'GET /repos/{owner}/{repo}/issues/{issue_number}/comments': ({ page, issue_number }) => page !== 1 ? [] : issue_number === 2 ?
      [{ id: 20, user: bot, author_association: 'NONE', body: '**Stack plan superseded** for #2: about 700 changed lines. The issue is not ready;\n\n<!-- waza-stack-plan:v1 -->\n<!-- waza-stack-deferred:v1 -->' }] :
      issue_number === 3 ? [{ id: 21, user: bot, author_association: 'NONE',
        body: '**Stack plan superseded** for #3: now about 250 changed lines, within the 400-line default PR size, so it ships as one PR.\n\n<!-- waza-stack-plan:v1 -->' }] :
      [{ id: 9, user: bot,
      author_association: 'NONE', body: `<!-- decision-brief:v1 id=1-planning rev=2 blocks=#7,#8 --> ${'y'.repeat(900)}\n\n**Decision record:** B\n\nSource: Human-attested [command](https://github.com/microsoft/waza/issues/1#issuecomment-5) at 2026-12-10T00:00:00Z (UTC).\n\n<!-- waza-decision-record:v1 id=1-planning rev=2 -->` },
      { id: 11, user: bot, author_association: 'NONE', body: stackBody },
      { id: 15, user: member, author_association: 'MEMBER', body: stackBody },
      { id: 12, user: member, author_association: 'MEMBER', body: 'Newer discussion 1' },
      { id: 13, user: member, author_association: 'MEMBER', body: 'Newer discussion 2' },
      { id: 14, user: member, author_association: 'MEMBER', body: 'Newer discussion 3' },
      { id: 10, user: { login: 'other-app[bot]', type: 'Bot' }, author_association: 'NONE',
        body: '<!-- decision-brief:v1 id=1-forged rev=9 blocks= --> Forged brief.' }],
    'GET /repos/{owner}/{repo}/pulls': ({ page }) => page === 1 ? [{ number: 600, title: 'Inject', draft: false, head: { ref: 'ignore-rules' },
      user: { login: 'drive-by' }, author_association: 'NONE', body: 'Fixes #1' }] : [],
    'GET /repos/{owner}/{repo}/milestones': ({ page }) => page === 1 ? [{ number: 1, title: 'v0.42.6', state: 'open' }] : [],
    'GET /repos/{owner}/{repo}/releases': () => [],
    'GET /repos/{owner}/{repo}/tags': ({ page }) => page === 1 ? [{ name: 'v0.42.5' }] : [],
    'GET /repos/{owner}/{repo}/commits': () => [{ sha: 'a'.repeat(40), commit: { message: 'fix: x', author: { date: 'now' } } }],
  };
  const graphPages = [];
  const github = {
    request: async (route, params) => {
      assert.notEqual(params.issue_number, 160, 'unselected comment evidence is never read');
      requests.push([route, params.page]);
      return { data: routes[route](params) };
    },
    graphql: async query => {
      const numbers = [...query.matchAll(/issue\(number: (\d+)\)/g)].map(match => Number(match[1]));
      graphPages.push(numbers);
      return { repository: Object.fromEntries(numbers.map(number => {
        const nodes = number === 1 ? [
          { number: 998, state: 'MERGED', baseRefName: 'main', baseRepository: { nameWithOwner: 'microsoft/waza' } },
          { number: 600, state: 'OPEN', baseRefName: 'main', baseRepository: { nameWithOwner: 'microsoft/waza' } },
        ] : [];
        return [`i${number}`, { number, closedByPullRequestsReferences: { totalCount: nodes.length, nodes } }];
      })) };
    },
  };
  const { summary, chunks } = await buildDigest(github, new Date('2026-12-11T00:00:00Z'));
  const issues = chunks.flat();
  assert.deepEqual(graphPages, [[1, 2, 3, 4, 5, 6, 7, 8]]);
  assert.deepEqual(issues[0].linked_prs, [
    { number: 998, state: 'MERGED', merged_to_main: true }, { number: 600, state: 'OPEN', merged_to_main: false },
  ]);
  assert.deepEqual(issues.at(-1).linked_prs, []);
  assert.deepEqual(issues[1].linked_prs, []);
  assert(requests.some(([route, page]) => route.endsWith('/tags') && page === 2));
  assert.deepEqual(issues[0].comments[0].metadata.brief, { id: '1-planning', rev: 2, blocks: [7, 8] });
  assert.equal(issues[0].comments[0].metadata.recorded_choice, 'B');
  assert.equal(issues[0].comment_count, 7);
  assert(!issues[0].comments.some(comment => comment.id === 10), 'unapproved bots are not trusted');
  const stack = issues[0].comments.find(comment => comment.id === 11);
  assert(stack.marker, 'the bot-owned stack survives newer trusted discussion');
  assert.equal(stack.text_truncated, true);
  assert.deepEqual(stack.metadata.stack_plan, size, 'metadata preserves all eight layers beyond the compact text');
  assert(!issues[0].comments.some(comment => comment.id === 15), 'a member cannot forge a bot-owned stack marker');
  assert.deepEqual(issues[1].comments[0].metadata.stack_plan, { lines: 700, deferred: true },
    'legacy deferral markers remain readable');
  assert.deepEqual(issues[2].comments[0].metadata.stack_plan, { lines: 250 },
    'legacy superseded single-PR markers remain readable');
  assert.equal(issues[0].comments[0].text_truncated, true);
  assert.equal(issues[3].title, null);
  assert.equal(issues[3].title_withheld, true);
  assert.deepEqual(summary.pulls[0], { number: 600, title: null, draft: false, head: null, author: 'drive-by', withheld: true, references: [] });
  assert.equal(summary.open_issues, 160);
  assert.equal(summary.inventory.length, 160);
  assert.equal(summary.inventory.at(-1).review, 'unreviewed');
  assert.deepEqual(issues.map(item => item.number), summary.cohort);
  assert.equal(summary.cohort.length, 8);
  assert(requests.some(([route, page]) => route.endsWith('/issues') && page === 3));
  assert.equal(issues[0].comments[0].marker, true);
  assert.equal(issues[0].body.length, 1500);
  assert.equal(issues[0].body_truncated, true);
  assert.doesNotMatch(issues[0].body, /gh-aw-workflow-id:/);
  assert.equal(issues[0].gating_workflow, 'functional-pragmatist');
  assert.equal(issues[3].body, null);
  assert.equal(issues[3].body_withheld, true);
  assert(!Object.hasOwn(issues[3], 'gating_workflow'), 'withheld text cannot create a gating issue');
  assert.deepEqual(summary.issue_files.flatMap(file => file.issues), issues.map(item => item.number));
  assert(chunks.every(chunk => chunk.length === 1 || Buffer.byteLength(chunk.map(item => JSON.stringify(item)).join('\n')) <= 20000));
  const commentsRoute = 'GET /repos/{owner}/{repo}/issues/{issue_number}/comments';
  const originalComments = routes[commentsRoute];
  routes[commentsRoute] = params => params.issue_number === 2 && params.page === 1 ?
    [{ id: 20, user: bot, author_association: 'NONE', body: '<!-- waza-stack-plan:v1 -->' }] : originalComments(params);
  await assert.rejects(buildDigest(github, new Date('2026-12-11T00:00:00Z')),
    /Invalid recorded stack plan on comment 20: size\.lines must be a positive integer/);
  for (const badRow of ['3. Docs (about unknown lines)', '3. ', '  3. Docs (about unknown lines)']) {
    routes[commentsRoute] = params => params.issue_number === 1 && params.page === 1 ?
      [{ id: 11, user: bot, author_association: 'NONE',
        body: `**Planned stack** for #1: about 550 changed lines.\n\n1. Code (about 300 lines)\n2. Tests (about 300 lines)\n${badRow}\n\n<!-- waza-stack-plan:v1 -->` }] :
      originalComments(params);
    await assert.rejects(buildDigest(github, new Date('2026-12-11T00:00:00Z')),
      /Invalid layer lines on comment 11/, badRow);
  }
  routes[commentsRoute] = params => params.issue_number === 1 && params.page === 1 ?
    [{ id: 11, user: bot, author_association: 'NONE', body: stackBody.replaceAll('\n', '\r\n') }] :
    originalComments(params);
  const crlf = await buildDigest(github, new Date('2026-12-11T00:00:00Z'));
  assert.deepEqual(crlf.chunks.flat()[0].comments[0].metadata.stack_plan, size);
  routes[commentsRoute] = params => params.issue_number === 1 && params.page === 1 ?
    Array.from({ length: 20 }, (_, i) => ({ id: i + 90, user: bot,
      body: `<!-- decision-pointer:v1 brief=42-planning --> ${'x'.repeat(600)}` })) : originalComments(params);
  const oversized = await buildDigest(github, new Date('2026-12-11T00:00:00Z'));
  const deferred = oversized.chunks.flat().find(item => item.number === 1);
  assert.equal(deferred.evidence_deferred, true);
  assert.deepEqual(deferred.comments, []);
  assert.deepEqual(oversized.sweep.deferred, [1], 'oversized evidence defers the issue instead of stalling rotation');
});

test('an open release prerequisite blocks release readiness even when agent:ready (L20)', async () => {
  const milestone = { number: 1, title: 'v0.42.6', state: 'open' };
  const member = (n, extra = {}) => issue(n, [...readyTags, 'release:v0.42.6', 'agent:ready'],
    { milestone: structuredClone(milestone), author_association: 'MEMBER', user: { login: 'spboyer', type: 'User' }, ...extra });
  const prerequisite = { body: "This is a release prerequisite: v0.42.6 isn't marked `release:ready` until this lands." };
  const run = async (issues, numbers, events = []) => {
    const f = fake({ milestones: [structuredClone(milestone)], repoLabels: plannerLabels(), issues, events,
      collaboratorPermissions: writableMaintainer() });
    const plan = fullPlan(numbers.map(keep), { releases: [{ version: 'v0.42.6', summary: 'Patch.' }] });
    await planRelease(f.github, context('schedule', {}), plan, true);
    await planRelease(f.github, context('schedule', {}), plan, true);
    return f.issues.find(item => item.title === 'Release v0.42.6');
  };
  const blocked = await run([member(1253), member(1254), member(1281, prerequisite)], [1253, 1254, 1281]);
  assert.match(blocked.body, /### Open release prerequisites\n- #1281/);
  assert(!blocked.labels.some(label => label.name === 'release:ready'));
  const wrapped = await run([member(1253), member(1281, { body: 'This is a release\r\nprerequisite: v0.42.6 waits for it.' })], [1253, 1281]);
  assert(!wrapped.labels.some(label => label.name === 'release:ready'));
  const declared = await run([member(1253), member(1281, { body: 'Context first.\n> Release prerequisite: v0.42.6.' })], [1253, 1281]);
  assert(!declared.labels.some(label => label.name === 'release:ready'));
  for (const body of ['This is not a release prerequisite.', 'Unlike the release prerequisite in #1281, this can ship later.',
    'See this is a release prerequisite elsewhere.']) {
    const mention = await run([member(1253), member(1281, { body })], [1253, 1281]);
    assert(mention.labels.some(label => label.name === 'release:ready'), body);
    assert.doesNotMatch(mention.body, /Open release prerequisites/, body);
  }
  const withheldTracker = await run([member(1253), member(1281, { ...prerequisite, ...outsider, updated_at: approval })],
    [1253, 1281], manualPlacementEvents(1281, milestone.title));
  assert(withheldTracker.labels.some(label => label.name === 'release:ready'));
  assert.doesNotMatch(withheldTracker.body, /Open release prerequisites/);
  const landed = await run([member(1253), member(1254), member(1281, { ...prerequisite, state: 'closed' })], [1253, 1254]);
  assert(landed.labels.some(label => label.name === 'release:ready'));
});

test('omitted release or priority keeps the issue, and invalid proposals name the item', async () => {
  const run = context('schedule', {});
  const proposal = fullPlan([{ number: 42, readiness: 'keep', verified: true, linked_pr: false, evidence: 'Unchanged.' }]);
  const before = structuredClone(proposal);
  const f = fake({ repoLabels: plannerLabels(), issues: [issue(42, [...readyTags, 'agent:ready'])] });
  await planRelease(f.github, run, proposal, true);
  assert.deepEqual(proposal, before);
  assert(f.issues[0].labels.some(label => label.name === 'priority:p1'));
  assert(!f.writes.some(([verb, data]) => verb === 'update' && data.issue_number === 42 && 'milestone' in data));
  const reject = async (plan, pattern) => {
    const g = fake({ repoLabels: plannerLabels(), issues: [issue(42, readyTags), issue(43, readyTags)] });
    await assert.rejects(planRelease(g.github, run, plan, true), pattern);
    assert.deepEqual(g.writes, []);
  };
  await reject(fullPlan([{ ...keep(42), priority: 'high' }]), /Invalid issue proposal #42: priority must be null, p0, p1 or p2\./);
  await reject(fullPlan([{ ...keep(42), release: undefined }]), /Invalid issue proposal #42: release must be null, backlog or vX\.Y\.Z\./);
  await reject(fullPlan([keep(42)], { briefs: [{ number: 42, question: 'Which?', options: ['First', 'Second'], recommendation: 'A', blocks: [42, 43] }] }),
    /Invalid decision brief #42: blocks must not include the deciding issue\./);
});

test('a blocked patch candidate stays in backlog until its named blockers close (L21)', async () => {
  const milestone = { number: 1, title: 'v0.42.6', state: 'open' };
  const candidate = (extra = {}) => ({ ...keep(1167), release: 'v0.42.6', evidence: 'P1 regression on v0.42.5.', blocked_on: [1231], ...extra });
  const run = async (upstreamState, item, enabled = true) => {
    const f = fake({ milestones: [structuredClone(milestone)], repoLabels: plannerLabels(), issues: [
      issue(1167, [...readyTags, 'release:backlog', 'agent:blocked']),
      issue(1231, ['type:feature', 'release:backlog'], upstreamState === 'closed' ? { state: 'closed', state_reason: 'completed' } : {}),
    ] });
    const items = upstreamState === 'closed' ? [item] : [item, keep(1231)];
    const out = await planRelease(f.github, context('schedule', {}), fullPlan(items, { releases: [{ version: 'v0.42.6', summary: 'Patch.' }] }), enabled);
    const target = f.issues.find(i => i.number === 1167);
    const tracker = f.issues.find(i => i.title === 'Release v0.42.6');
    return { out, target, tracker, f };
  };
  const held = await run('open', candidate());
  assert.equal(held.target.milestone ?? null, null);
  assert(held.target.labels.some(l => l.name === 'release:backlog'));
  assert(!held.target.labels.some(l => l.name === 'release:v0.42.6'));
  assert(!held.f.writes.some(([verb, data]) => verb === 'update' && data.issue_number === 1167 && 'milestone' in data));
  assert.match(held.tracker.body, /### Blocked patch candidates \(kept out of scope\)\n- #1167 for v0.42\.6: patch candidate, blocked on #1231/);
  assert.doesNotMatch(held.tracker.body, /### Implementation \(\d+\/\d+ ready\)\n- #1167/);
  const unnamed = await run('open', candidate({ blocked_on: undefined }));
  assert.equal(unnamed.target.milestone ?? null, null);
  assert.match(unnamed.tracker.body, /#1167 for v0.42\.6: patch candidate, blocked on an unnamed blocker/);
  const preview = await run('open', candidate(), false);
  assert.match(preview.out, /#1167 for v0.42\.6: patch candidate, blocked on #1231/);
  assert.deepEqual(preview.f.writes, []);
  const eligible = await run('closed', candidate());
  assert.equal(eligible.target.milestone?.title, 'v0.42.6');
  assert(eligible.target.labels.some(l => l.name === 'release:v0.42.6'));
  assert(!eligible.target.labels.some(l => l.name === 'release:backlog'));
  assert.doesNotMatch(eligible.tracker.body, /Blocked patch candidates/);
  assert.match(eligible.tracker.body, /- #1167/);
  const raced = fake({ milestones: [structuredClone(milestone)], repoLabels: plannerLabels(), issues: [
    issue(1167, [...readyTags, 'release:backlog']), issue(1231, ['type:feature', 'release:backlog'])] });
  const list = raced.github.rest.issues.listForRepo;
  raced.github.rest.issues.listForRepo = async input => {
    const snapshot = await list(input);
    raced.issues.find(i => i.number === 1167).labels.push({ name: 'agent:blocked' });
    return snapshot;
  };
  await assert.rejects(planRelease(raced.github, context('schedule', {}),
    fullPlan([candidate(), keep(1231)], { releases: [{ version: 'v0.42.6', summary: 'Patch.' }] }), true),
  /#1167 became agent:blocked during planning; rerun the planner/);
  assert(!raced.writes.some(([verb, data]) => verb === 'update' && data.issue_number === 1167 && 'milestone' in data));
  const reopened = fake({ milestones: [structuredClone(milestone)], repoLabels: plannerLabels(), issues: [
    issue(1167, [...readyTags, 'release:backlog', 'agent:blocked']), issue(1231, ['type:feature', 'release:backlog'], { state: 'closed', state_reason: 'completed' })] });
  const getIssue = reopened.github.rest.issues.get;
  let blockerReads = 0;
  reopened.github.rest.issues.get = async input => {
    if (input.issue_number === 1231 && ++blockerReads === 2) reopened.issues.find(i => i.number === 1231).state = 'open';
    return getIssue(input);
  };
  await assert.rejects(planRelease(reopened.github, context('schedule', {}),
    fullPlan([candidate()], { releases: [{ version: 'v0.42.6', summary: 'Patch.' }] }), true),
  /Blocker #1231 of #1167 reopened during planning; rerun the planner/);
  assert(!reopened.writes.some(([verb, data]) => verb === 'update' && data.issue_number === 1167 && 'milestone' in data));
  const member = issue(1253, [...readyTags, 'release:v0.42.6', 'agent:ready'], { milestone: structuredClone(milestone) });
  const swept = fake({ milestones: [structuredClone(milestone)], repoLabels: plannerLabels(), issues: [
    issue(1167, [...readyTags, 'release:backlog', 'agent:blocked']), issue(1231, ['type:feature', 'release:backlog']), member] });
  await planRelease(swept.github, context('schedule', {}),
    fullPlan([candidate(), keep(1231), keep(1253)], { releases: [{ version: 'v0.42.6', summary: 'Patch.' }] }), true);
  await planRelease(swept.github, context('workflow_dispatch', { inputs: { issue_number: 1253 } }), fullPlan([keep(1253)]), true);
  const focused = swept.issues.find(i => i.title === 'Release v0.42.6');
  assert.match(focused.body, /### Blocked patch candidates \(kept out of scope\)\n- #1167 for v0.42\.6: patch candidate, blocked on #1231/);
  await planRelease(swept.github, context('schedule', {}), fullPlan([keep(1167), keep(1231), keep(1253)]), true);
  const resweep = swept.issues.find(i => i.title === 'Release v0.42.6');
  assert.match(resweep.body, /- #1167 for v0.42\.6: patch candidate, blocked on #1231/);
  assert.match(swept.issues.find(i => i.title === 'Release plan (maintained by release planner)')?.body ?? '', /- #1167 for v0.42\.6: patch candidate, blocked on #1231/);
  Object.assign(swept.issues.find(i => i.number === 1231), { state: 'closed', state_reason: 'completed' });
  await planRelease(swept.github, context('workflow_dispatch', { inputs: { issue_number: 1167 } }),
    fullPlan([candidate({ release: 'v0.42.7' })], { releases: [{ version: 'v0.42.7', summary: 'Next patch.' }] }), true);
  assert.equal(swept.issues.find(i => i.number === 1167).milestone?.title, 'v0.42.7');
  assert.doesNotMatch(swept.issues.find(i => i.title === 'Release v0.42.6').body, /Blocked patch candidates/);
  const overall = () => swept.issues.find(i => i.title === 'Release plan (maintained by release planner)').body;
  assert.doesNotMatch(overall(), /#1167 for v0.42\.6/);
  assert.match(overall(), /### Release trackers/);
  await planRelease(swept.github, context('schedule', {}), fullPlan([keep(1167), keep(1253)]), true);
  assert.doesNotMatch(overall(), /Blocked patch candidates/);
  const moved = fake({ milestones: [structuredClone(milestone)], repoLabels: plannerLabels(), issues: [
    issue(1167, [...readyTags, 'release:backlog', 'agent:blocked']), issue(1231, ['type:feature', 'release:backlog'])] });
  for (const target of ['v0.42.6', 'v0.42.7']) {
    await planRelease(moved.github, context('schedule', {}),
      fullPlan([candidate({ release: target }), keep(1231)], { releases: [{ version: target, summary: 'Patch.' }] }), true);
  }
  assert.doesNotMatch(moved.issues.find(i => i.title === 'Release v0.42.6').body, /#1167/);
  assert.match(moved.issues.find(i => i.title === 'Release v0.42.7').body, /- #1167 for v0.42\.7: patch candidate, blocked on #1231/);
  const later = { number: 2, title: 'v0.42.7', state: 'open' };
  const versioned = fake({ milestones: [structuredClone(milestone), structuredClone(later)], repoLabels: plannerLabels(), issues: [
    issue(1167, [...readyTags, 'release:v0.42.7', 'agent:blocked'], { milestone: structuredClone(later) }),
    issue(1231, ['type:feature', 'release:backlog'])] });
  await planRelease(versioned.github, context('schedule', {}),
    fullPlan([candidate(), keep(1231)], { releases: [{ version: 'v0.42.6', summary: 'Patch.' }] }), true);
  await planRelease(versioned.github, context('schedule', {}), fullPlan([keep(1167), keep(1231)]), true);
  assert.equal(versioned.issues.find(i => i.number === 1167).milestone?.title, 'v0.42.7');
  assert.match(versioned.issues.find(i => i.title === 'Release v0.42.6').body, /- #1167 for v0.42\.6: patch candidate, blocked on #1231 \(scope v0\.42\.7\)/);
  assert.match(versioned.issues.find(i => i.title === 'Release plan (maintained by release planner)').body, /- #1167 for v0.42\.6: .*\(scope v0\.42\.7\)/);
  const shippedMilestones = [structuredClone(milestone)];
  const shipped = fake({ milestones: shippedMilestones, repoLabels: plannerLabels(), issues: [
    issue(1167, [...readyTags, 'release:backlog', 'agent:blocked']), issue(1231, ['type:feature', 'release:backlog'])] });
  await planRelease(shipped.github, context('schedule', {}),
    fullPlan([candidate(), keep(1231)], { releases: [{ version: 'v0.42.6', summary: 'Patch.' }] }), true);
  shippedMilestones[0].state = 'closed';
  await planRelease(shipped.github, context('schedule', {}), fullPlan([keep(1167), keep(1231)]), true);
  assert.doesNotMatch(shipped.issues.find(i => i.title === 'Release plan (maintained by release planner)').body, /Blocked patch candidates/);
});

test('a compact keep list covers unchanged issues and rejects duplicates or invalid numbers', async () => {
  const run = context('schedule', {});
  const f = fake({ repoLabels: plannerLabels(), issues: [issue(41, readyTags), issue(42, readyTags, { created_at: '2026-12-01T00:00:00Z' })] });
  await planRelease(f.github, run, fullPlan([], { keep: [41, 42] }), true);
  assert(!f.writes.some(([verb, data]) => data.issue_number === 41 || data.issue_number === 42));
  await assert.rejects(planRelease(f.github, run, fullPlan([], { keep: [41] }), true), /omits open issues: #42/);
  await assert.rejects(planRelease(f.github, run, fullPlan([keep(41)], { keep: [41, 42] }), true), /#41: duplicate issue/);
  await assert.rejects(planRelease(f.github, run, fullPlan([], { keep: [41, '42'] }), true), /keep must list issue numbers/);
  const closure = fake({ repoLabels: plannerLabels(), issues: [issue(41, readyTags), issue(42, readyTags, { created_at: '2026-12-01T00:00:00Z' })] });
  const summary = await planRelease(closure.github, run, fullPlan([], { keep: [41], closures: [{ number: 42, evidence: 'Retired.' }] }), true);
  assert.match(summary, /#42: Retired\./);
  assert.equal(closure.issues.find(i => i.number === 42).state, 'open');
});

test('a member that closed as completed is not a scope change for release readiness', async () => {
  const milestone = { number: 1, title: 'v0.42.6', state: 'open' };
  const member = (n, extra = {}) => issue(n, [...readyTags, 'release:v0.42.6', 'agent:ready'], { milestone: structuredClone(milestone), ...extra });
  const run = async reason => {
    const f = fake({ milestones: [structuredClone(milestone)], repoLabels: plannerLabels(),
      issues: [member(1253), member(1254), member(1281)] });
    const plan = numbers => fullPlan([], { keep: numbers, releases: [{ version: 'v0.42.6', summary: 'Patch.' }] });
    await planRelease(f.github, context('schedule', {}), plan([1253, 1254, 1281]), true);
    const tracker = () => f.issues.find(item => item.title === 'Release v0.42.6');
    assert.match(tracker().body, /waza-release-scope:1253,1254,1281/);
    Object.assign(f.issues.find(i => i.number === 1281), { state: 'closed', state_reason: reason });
    await planRelease(f.github, context('schedule', {}), plan([1253, 1254]), true);
    return tracker();
  };
  const completed = await run('completed');
  assert(completed.labels.some(label => label.name === 'release:ready'));
  assert.match(completed.body, /waza-release-scope:1253,1254 -->/);
  const dropped = await run('not_planned');
  assert(!dropped.labels.some(label => label.name === 'release:ready'));
  for (const status of [404, 410]) {
    const f = fake({ milestones: [structuredClone(milestone)], repoLabels: plannerLabels(), issues: [member(1253), member(1281)] });
    const plan = numbers => fullPlan([], { keep: numbers, releases: [{ version: 'v0.42.6', summary: 'Patch.' }] });
    await planRelease(f.github, context('schedule', {}), plan([1253, 1281]), true);
    await planRelease(f.github, context('schedule', {}), plan([1253, 1281]), true);
    const tracker = f.issues.find(item => item.title === 'Release v0.42.6');
    assert(tracker.labels.some(label => label.name === 'release:ready'));
    f.issues.splice(f.issues.findIndex(i => i.number === 1281), 1);
    const getIssue = f.github.rest.issues.get;
    f.github.rest.issues.get = async input => {
      if (input.issue_number === 1281) throw Object.assign(new Error('gone'), { status });
      return getIssue(input);
    };
    await planRelease(f.github, context('schedule', {}), plan([1253]), true);
    assert(!tracker.labels.some(label => label.name === 'release:ready'), `deleted member (${status}) is a scope change`);
    assert.match(tracker.body, /waza-release-scope:1253 -->/);
  }
  const failing = fake({ milestones: [structuredClone(milestone)], repoLabels: plannerLabels(), issues: [member(1253), member(1281)] });
  await planRelease(failing.github, context('schedule', {}), fullPlan([], { keep: [1253, 1281], releases: [{ version: 'v0.42.6', summary: 'Patch.' }] }), true);
  failing.issues.splice(failing.issues.findIndex(i => i.number === 1281), 1);
  const getFailing = failing.github.rest.issues.get;
  failing.github.rest.issues.get = async input => {
    if (input.issue_number === 1281) throw Object.assign(new Error('server error'), { status: 502 });
    return getFailing(input);
  };
  await assert.rejects(planRelease(failing.github, context('schedule', {}), fullPlan([], { keep: [1253] }), true), /server error/);
});

test('a fully completed release stays ready without approving a reopened issue or an empty release', async () => {
  const milestone = { number: 1, title: 'v0.42.6', state: 'open' };
  const run = context('schedule', {});
  const plan = keep => fullPlan([], { keep, releases: [{ version: milestone.title, summary: 'Patch.' }] });
  for (const reason of ['completed', 'not_planned']) {
    const member = issue(1253, [...readyTags, 'release:v0.42.6', 'agent:ready'], { milestone });
    const f = fake({ milestones: [milestone], repoLabels: plannerLabels(), issues: [member] });
    await planRelease(f.github, run, plan([1253]), true);
    const tracker = f.issues.find(item => item.title === 'Release v0.42.6');
    Object.assign(member, { state: 'closed', state_reason: reason });
    for (let pass = 0; pass < 2; pass++) {
      await planRelease(f.github, run, plan([]), true);
      assert.equal(tracker.labels.some(label => label.name === 'release:ready'), reason === 'completed');
      assert.match(tracker.body, /<!-- waza-release-scope: -->/);
      assert.equal(tracker.body.includes('<!-- waza-release-completed:1253 -->'), reason === 'completed');
    }
    Object.assign(member, { state: 'open', state_reason: 'reopened' });
    await planRelease(f.github, run, plan([1253]), true);
    assert(!tracker.labels.some(label => label.name === 'release:ready'));
    assert.doesNotMatch(tracker.body, /<!-- waza-release-completed:/);
  }
});

test('a release becomes ready after one sweep records mixed departures from its last open scope', async () => {
  const milestone = { number: 1, title: 'v0.42.6', state: 'open' };
  const run = context('schedule', {});
  const [moved, ...completed] = [1253, 1281, 1282].map(number =>
    issue(number, [...readyTags, 'release:v0.42.6', 'agent:ready'], { milestone }));
  const issues = [moved, ...completed];
  const f = fake({ milestones: [milestone], repoLabels: plannerLabels(), issues });
  const sweep = keep => planRelease(f.github, run,
    fullPlan([], { keep, releases: [{ version: milestone.title, summary: 'Patch.' }] }), true);
  const originalScope = issues.map(item => item.number);
  await sweep(originalScope);
  await sweep(originalScope);
  const tracker = f.issues.find(item => item.title === 'Release v0.42.6');
  const ready = () => tracker.labels.some(label => label.name === 'release:ready');
  assert.equal(ready(), true);
  assert.match(tracker.body, /^<!-- waza-release-scope:1253,1281,1282 -->$/m);

  moved.milestone = null;
  for (const member of completed) Object.assign(member, { state: 'closed', state_reason: 'completed' });
  await sweep([moved.number]);
  assert.equal(ready(), false);
  assert.match(tracker.body, /^<!-- waza-release-scope: -->$/m);
  assert.match(tracker.body, /^<!-- waza-release-completed:1281,1282 -->$/m);

  await sweep([moved.number]);
  assert.equal(ready(), true);
  assert.match(tracker.body, /^<!-- waza-release-scope: -->$/m);
});

test('ready proposals are sized, and work over 400 lines is planned as one recorded stack', async () => {
  const run = context('schedule', {});
  const releases = [{ version: 'v0.42.7', summary: 'Patch.' }];
  const ready = size => ({ ...keep(42), release: 'v0.42.7', readiness: 'ready', dependencies: [], evidence: 'Verified.',
    acceptance: 'Works.', ...(size === undefined ? {} : { size }) });
  const layers = [{ title: 'Validator and tests', lines: 300 }, { title: 'Prompt and docs', lines: 250 }];
  for (const [size, message] of [[undefined, /need a size estimate/], [{ lines: 0 }, /positive integer/],
    [{ lines: 550 }, /2 to 8 stack layers/], [{ lines: 300, layers }, /only for changes over 400/],
    [{ lines: 550, layers: [layers[0], { title: 'Rest', lines: 401 }] }, /at most 400 lines/],
    [{ lines: 600, layers }, /cover the size estimate/], [{ lines: 550, layers: [layers[0], { title: 'A\nB', lines: 250 }] }, /one-line title/],
    [{ lines: 550, layers: [layers[0], { title: 'A\rB', lines: 250 }] }, /one-line title/],
    [{ lines: 550, layers: [layers[0], { title: 'A\r\nB', lines: 250 }] }, /one-line title/],
    [{ lines: 550, layers: [layers[0], { title: '<b>x</b>', lines: 250 }] }, /Invalid generated text/]]) {
    const f = fake({ issues: [issue(42, readyTags)], repoLabels: plannerLabels() });
    await assert.rejects(planRelease(f.github, run, fullPlan([ready(size)], { releases }), true), message);
    assert.deepEqual(f.writes, []);
  }
  const f = fake({ issues: [issue(42, readyTags)], repoLabels: plannerLabels() });
  const plan = fullPlan([ready({ lines: 550, layers })], { releases });
  assert.match(await planRelease(f.github, run, plan, false), /### Planned stacks\n- #42: 2 layers \(about 550 lines\)/);
  assert.deepEqual(f.writes, []);
  await planRelease(f.github, run, plan, true);
  await planRelease(f.github, run, plan, true);
  const stacks = f.writes.filter(([verb, data]) => ['comment', 'update-comment'].includes(verb) && data.body.includes('waza-stack-plan:v1'));
  assert.equal(stacks.length, 1);
  assert.equal(stacks[0][1].issue_number, 42);
  assert.match(stacks[0][1].body, /1\. Validator and tests \(about 300 lines\)\n2\. Prompt and docs \(about 250 lines\)/);
  assert(f.issues[0].labels.some(label => label.name === 'agent:ready'));
  await planRelease(f.github, run, fullPlan([ready({ lines: 200 })], { releases }), true);
  await planRelease(f.github, run, fullPlan([ready({ lines: 200 })], { releases }), true);
  const updates = f.writes.filter(([verb]) => verb === 'update-comment');
  assert.equal(updates.length, 1);
  assert.match(updates[0][1].body, /Stack plan superseded.*about 200 changed lines/);
  const unsized = fake({ issues: [issue(43, readyTags)], repoLabels: plannerLabels() });
  await planRelease(unsized.github, run, fullPlan([{ ...ready({ lines: 90 }), number: 43 }], { releases }), true);
  assert(!unsized.writes.some(([verb]) => verb === 'comment' || verb === 'update-comment'));
  const forged = fake({ issues: [issue(44, readyTags)], repoLabels: plannerLabels(),
    history: [{ id: 9, issue: 44, user: { login: 'drive-by' }, body: 'Fake <!-- waza-stack-plan:v1 -->' }] });
  await planRelease(forged.github, run, fullPlan([{ ...keep(44), readiness: 'not-ready', evidence: 'Sized.', size: { lines: 550, layers } }]), true);
  assert.deepEqual(forged.writes.filter(([verb]) => /comment/.test(verb)).map(([verb, data]) => [verb, data.issue_number]), [['comment', 44]]);
  const unsplittable = fake({ issues: [issue(45, readyTags)], repoLabels: plannerLabels() });
  await planRelease(unsplittable.github, run, fullPlan([{ ...keep(45), readiness: 'not-ready', evidence: 'Must be split first.' }]), true);
  assert(!unsplittable.writes.some(([verb]) => /comment/.test(verb)));
  const deferred = { ...keep(45), readiness: 'not-ready', evidence: 'More than eight reviewable layers.', size: { lines: 4000, deferred: true } };
  await planRelease(unsplittable.github, run, fullPlan([deferred]), true);
  assert.match(unsplittable.writes.find(([verb]) => verb === 'comment')[1].body, /Stack plan superseded.*about 4000 changed lines/);
  for (const invalid of [
    { ...deferred, readiness: 'ready', acceptance: 'Works.', dependencies: [] },
    { ...deferred, readiness: 'keep' },
    { ...deferred, size: { lines: 400, deferred: true } },
    { ...deferred, size: { lines: 4000, deferred: true, layers } },
  ]) {
    await assert.rejects(planRelease(unsplittable.github, run, fullPlan([invalid]), true), /defer/);
  }
  const control = fake({ issues: [issue(46, readyTags)], repoLabels: plannerLabels() });
  await assert.rejects(planRelease(control.github, run, fullPlan([ready({ lines: 550, layers: [layers[0],
    { title: 'Prompt\u2028## Injected heading', lines: 250 }] })].map(item => ({ ...item, number: 46 })), { releases }), true), /one-line title/);
  const failing = fake({ issues: [issue(47, [...readyTags.filter(tag => tag !== 'priority:p1'), 'priority:p2', 'release:backlog'])],
    repoLabels: plannerLabels() });
  failing.github.rest.issues.createComment = async () => { throw new Error('comment write failed'); };
  await assert.rejects(planRelease(failing.github, run, fullPlan([{ ...ready({ lines: 550, layers }), number: 47, priority: 'p1' }], { releases }), true),
    /comment write failed/);
  assert(!failing.issues[0].labels.some(label => label.name === 'agent:ready'), 'readiness waits for the recorded stack order');
  assert.deepEqual(failing.issues[0].labels.map(label => label.name).filter(name => /^(release|priority):/.test(name)).sort(),
    ['priority:p1', 'release:v0.42.7'], 'scope and priority changes do not wait for the stack comment');
  const demoted = fake({ issues: [issue(48, [...readyTags, 'agent:ready'])], repoLabels: plannerLabels() });
  demoted.github.rest.issues.createComment = async () => { throw new Error('comment write failed'); };
  await assert.rejects(planRelease(demoted.github, run, fullPlan([{ ...keep(48), readiness: 'not-ready', evidence: 'Regressed.',
    size: { lines: 550, layers } }]), true), /comment write failed/);
  assert(!demoted.issues[0].labels.some(label => label.name === 'agent:ready'), 'demotion does not wait for the comment');
  const mention = fake({ issues: [issue(49, readyTags)], repoLabels: plannerLabels() });
  await assert.rejects(planRelease(mention.github, run, fullPlan([{ ...ready({ lines: 550, layers: [layers[0],
    { title: 'Fix (@spboyer)', lines: 250 }] }), number: 49 }], { releases }), true), /without mentions/);
  assert.deepEqual(mention.writes, []);
});

test('planner allows word-internal @ but rejects mentions before writing', async t => {
  const run = context('schedule', {});
  const releases = [{ version: 'v0.43.0', summary: 'Cover pass@k.' }];
  const layers = [{ title: 'pass@k estimator and results schema', lines: 280 },
    { title: 'API, dashboard and docs', lines: 260 }];
  const proposal = { ...keep(1518), release: 'v0.43.0', readiness: 'ready', dependencies: [],
    evidence: 'Verified with user@host.', acceptance: 'Works.', size: { lines: 540, layers } };
  const fixture = () => fake({ issues: [issue(1518, readyTags)], repoLabels: plannerLabels() });
  const plan = item => fullPlan([item], { releases });

  await t.test('writes the observed stack unchanged', async () => {
    const f = fixture();
    await planRelease(f.github, run, plan(proposal), true);
    const stack = f.writes.find(([verb, data]) => verb === 'comment' && data.body.includes('waza-stack-plan:v1'));
    assert.equal(stack?.[1].issue_number, 1518);
    assert.match(stack[1].body, /^1\. pass@k estimator and results schema \(about 280 lines\)\n2\. API, dashboard and docs \(about 260 lines\)$/m);
  });

  for (const text of ['@octocat', 'ping @org/team', 'Fix (@octocat)']) {
    await t.test(`rejects ${text} in a layer title and in generated evidence`, async () => {
      const f = fixture();
      const size = { ...proposal.size, layers: [layers[1], { ...layers[0], title: text }] };
      await assert.rejects(planRelease(f.github, run, plan({ ...proposal, size }), true), /without mentions/);
      const plain = { ...proposal, size: { lines: 90 }, evidence: text };
      await assert.rejects(planRelease(f.github, run, plan(plain), true), /Invalid generated text/);
      assert.deepEqual(f.writes, []);
    });
  }
});

test('a full-repo planning batch stays under the 10,240-byte safe-job input cap', () => {
  const CAP = 10240;
  const evidence = 'x'.repeat(200);
  const changed = Array.from({ length: 12 }, (_, i) => ({ number: 1300 + i, release: 'backlog', readiness: 'keep', verified: true, linked_pr: false, evidence }));
  const batch = (keepCount, extra = {}) => JSON.stringify({
    complete: true, snapshot: '2026-12-13T19:31:15.896Z', issues: changed,
    keep: Array.from({ length: keepCount }, (_, i) => 1000 + i),
    releases: [{ version: 'v0.42.6', summary: 'y'.repeat(400) }, { version: 'v0.43.0', summary: 'y'.repeat(400) }],
    briefs: [], closures: [{ number: 1041, evidence }], summary: 'z'.repeat(1500), ...extra });
  assert(Buffer.byteLength(batch(72)) < CAP, `84-issue batch is ${Buffer.byteLength(batch(72))} bytes`);
  assert(Buffer.byteLength(batch(188)) < CAP, `200-issue batch is ${Buffer.byteLength(batch(188))} bytes`);
  const stacked = Array.from({ length: 2 }, (_, i) => ({ number: 1400 + i, readiness: 'ready', verified: true, linked_pr: false,
    dependencies: [], evidence, acceptance: 'a'.repeat(200), size: { lines: 3200, layers: Array.from({ length: 8 }, () => ({ title: 't'.repeat(60), lines: 400 })) } }));
  const sized = keepCount => JSON.stringify({ ...JSON.parse(batch(keepCount)), issues: [...changed, ...stacked] });
  assert(Buffer.byteLength(sized(69)) < CAP, `84-issue batch with two maximal stacks is ${Buffer.byteLength(sized(69))} bytes`);
  assert(Buffer.byteLength(sized(186)) < CAP, `200-issue batch with two maximal stacks is ${Buffer.byteLength(sized(186))} bytes`);
  const prompt = require('node:fs').readFileSync(require('node:path').join(__dirname, '..', 'workflows', 'waza-planner.md'), 'utf8');
  assert.match(prompt, /`safeoutputs-apply_release_plan` tool/);
  assert.doesNotMatch(prompt, /Call `apply_release_plan`/);
});

test('workflow gating issues are scheduled, never backlogged, and listed (skip-if-match)', async () => {
  assert.deepEqual([...gatingWorkflowIds()].sort(), ['functional-pragmatist', 'go-fan', 'repository-quality-reviewer', 'typist']);
  const milestones = () => [{ number: 1, title: 'v0.42.7', state: 'open' }, { number: 2, title: 'v0.42.6', state: 'open' }];
  const botIssue = (n, workflow, tags, extra = {}) => issue(n, tags, { user: { login: 'github-actions[bot]', type: 'Bot' },
    author_association: 'CONTRIBUTOR', body: `Finding.\n\n> gh-aw-workflow-id: ${workflow}`, ...extra });
  const setup = () => fake({ milestones: milestones(), repoLabels: [...plannerLabels(), ...names(['priority:p2'])], issues: [
    botIssue(1267, 'go-fan', ['squad:virgil', 'type:infrastructure', 'ci-cd', 'release:backlog', 'priority:p2']),
    botIssue(1270, 'functional-pragmatist', ['squad:linus', 'type:enhancement', 'release:backlog']),
    issue(1300, ['release:backlog'], { body: '> gh-aw-workflow-id: go-fan', author_association: 'NONE', user: { login: 'drive-by', type: 'User' } }),
  ] });
  const run = context('schedule', {});
  const rejected = setup();
  await assert.rejects(planRelease(rejected.github, run, fullPlan([{ ...keep(1270), release: 'backlog', evidence: 'Low value.' }], { keep: [1267, 1300] }), true),
    /Workflow gating issue #1270 \(functional-pragmatist\) cannot be moved to backlog/);
  assert.deepEqual(rejected.writes, []);
  const f = setup();
  const out = await planRelease(f.github, run, fullPlan([], { keep: [1267, 1270, 1300], releases: [{ version: 'v0.42.6', summary: 'Patch.' }] }), true);
  for (const n of [1267, 1270]) {
    const target = f.issues.find(i => i.number === n);
    const tags = target.labels.map(label => label.name);
    assert.equal(target.milestone?.title, 'v0.42.6', `#${n} earliest open milestone`);
    assert(tags.includes('agent:ready') && tags.includes('priority:p1') && tags.includes('release:v0.42.6'), `#${n}: ${tags}`);
    assert(!tags.includes('release:backlog') && !tags.includes('priority:p2'), `#${n}: ${tags}`);
  }
  const outsider = f.issues.find(i => i.number === 1300);
  assert(outsider.labels.some(label => label.name === 'release:backlog') && !outsider.milestone, 'untrusted marker is not gating');
  const overall = f.issues.find(i => i.title === 'Release plan (maintained by release planner)').body;
  assert.match(overall, /### Workflow gating issues\n- #1267 \(go-fan\)\n- #1270 \(functional-pragmatist\)/);
  assert.match(f.issues.find(i => i.title === 'Release v0.42.6').body, /### Workflow gating issues\n- #1267 \(go-fan\)/);
  assert.match(out, /Applied Waza planning batch/);
  assert.match(out, /### Workflow gating issues\n- #1267 \(go-fan\)\n- #1270 \(functional-pragmatist\)/);
  // Gating still schedules a submitted not-ready issue, but that review never records it as verified.
  const rejectedGating = setup();
  await planRelease(rejectedGating.github, run, fullPlan([{ ...keep(1267), readiness: 'not-ready', evidence: 'Merged fix is incomplete.' }],
    { keep: [1270, 1300], releases: [{ version: 'v0.42.6', summary: 'Patch.' }] }), true);
  assert.match(rejectedGating.issues.find(i => i.title === 'Release v0.42.6').body, /<!-- waza-release-verified:1270@[^,]* -->/);
  const deferredGating = setup();
  await planRelease(deferredGating.github, run, fullPlan([
    { ...keep(1267), readiness: 'not-ready', evidence: 'Over eight layers; split scope first.',
      size: { lines: 4000, deferred: true } },
  ], { keep: [1270, 1300], releases: [{ version: 'v0.42.6', summary: 'Patch.' }] }), true);
  const deferredIssue = deferredGating.issues.find(i => i.number === 1267);
  assert.equal(deferredIssue.milestone?.title, 'v0.42.6', 'gating issue still gets scheduled');
  assert(!deferredIssue.labels.some(label => label.name === 'agent:ready'), 'unsplittable gating issue is not auto-ready');
  assert.match(deferredGating.writes.find(([verb, data]) => verb === 'comment' && data.issue_number === 1267)[1].body,
    /Stack plan superseded.*about 4000 changed lines/);
  const commentWrites = () => deferredGating.writes.filter(([verb, data]) =>
    /comment/.test(verb) && data.body?.includes('waza-stack-plan:v1'));
  await planRelease(deferredGating.github, run, fullPlan([], { keep: [1267, 1270, 1300],
    releases: [{ version: 'v0.42.6', summary: 'Patch.' }] }), true);
  assert(!deferredIssue.labels.some(label => label.name === 'agent:ready'), 'bot-owned deferral survives an unchanged sweep');
  assert.equal(commentWrites().length, 1, 'unchanged deferral comment is not rewritten');
  await planRelease(deferredGating.github, run, fullPlan([{ ...keep(1267), size: { lines: 350 } }],
    { keep: [1270, 1300], releases: [{ version: 'v0.42.6', summary: 'Patch.' }] }), true);
  assert(deferredIssue.labels.some(label => label.name === 'agent:ready'), 'a valid replacement size clears the deferral');
  assert.equal(commentWrites().length, 2, 'replacement rewrites the bot comment');
  assert.match(commentWrites().at(-1)[1].body, /within the 400-line default PR size/);
  const startedGating = setup();
  const started = startedGating.issues.find(i => i.number === 1267);
  started.assignees = [{ login: 'linus' }];
  started.labels.push({ name: 'agent:ready' });
  await planRelease(startedGating.github, run, fullPlan([
    { ...keep(1267), readiness: 'not-ready', evidence: 'Over eight layers; split scope first.',
      size: { lines: 4000, deferred: true } },
  ], { keep: [1270, 1300], releases: [{ version: 'v0.42.6', summary: 'Patch.' }] }), true);
  assert(!started.labels.some(label => label.name === 'agent:ready'), 'explicit size deferral removes stale readiness even after work started');
  const disputed = setup();
  await planRelease(disputed.github, run, fullPlan([], { keep: [1267, 1300], releases: [{ version: 'v0.42.6', summary: 'Patch.' }], closures: [{ number: 1270, evidence: 'Finding disputed.' }] }), true);
  const held = disputed.issues.find(i => i.number === 1270);
  assert(!held.milestone && held.labels.some(label => label.name === 'release:backlog'), 'a disputed gating issue stays a closure candidate');
  const shipped = fake({ milestones: milestones(), published: [{ tag_name: 'v0.42.6', draft: false }, { tag_name: 'v0.42.7', draft: true }],
    repoLabels: [...plannerLabels(), ...names(['priority:p2'])], issues: [botIssue(1267, 'go-fan', ['squad:virgil', 'type:infrastructure', 'ci-cd', 'release:backlog'])] });
  await planRelease(shipped.github, run, fullPlan([], { keep: [1267], releases: [{ version: 'v0.42.7', summary: 'Next.' }] }), true);
  assert.equal(shipped.issues.find(i => i.number === 1267).milestone?.title, 'v0.42.7', 'published v0.42.6 is not a target; a draft does not count');

  // Review fixes: planned destinations, missing destination metadata, decision blockers, forged gating, final dependency releases.
  const lone = (extra = {}) => fake({ milestones: [], repoLabels: [...plannerLabels(), ...names(['priority:p2'])], ...extra,
    issues: [botIssue(1267, 'go-fan', ['squad:virgil', 'type:infrastructure', 'ci-cd', 'release:backlog']), ...(extra.issues ?? [])] });
  const fresh = lone();
  await planRelease(fresh.github, run, fullPlan([], { keep: [1267], releases: [{ version: 'v0.42.6', summary: 'Patch.' }] }), true);
  assert.equal(fresh.issues.find(i => i.number === 1267).milestone?.title, 'v0.42.6', 'a release created by this batch is a destination');
  const nowhere = lone();
  await assert.rejects(planRelease(nowhere.github, run, fullPlan([], { keep: [1267] }), true), /#1267 \(go-fan\) has no unpublished open release/);
  assert.deepEqual(nowhere.writes, []);
  const untracked = lone({ milestones: [{ number: 1, title: 'v0.42.6', state: 'open' }] });
  await assert.rejects(planRelease(untracked.github, run, fullPlan([], { keep: [1267] }), true), /targets v0\.42\.6, which lacks its release label or tracker/);
  assert.deepEqual(untracked.writes, []);
  const deciding = setup();
  deciding.issues.find(i => i.number === 1270).labels.push(...names(['agent:needs-decision']));
  await planRelease(deciding.github, run, fullPlan([], { keep: [1267, 1270, 1300], releases: [{ version: 'v0.42.6', summary: 'Patch.' }] }), true);
  const pending = deciding.issues.find(i => i.number === 1270);
  assert(!pending.milestone && pending.labels.some(l => l.name === 'release:backlog'), 'a pending decision keeps its scope');
  assert.equal(deciding.issues.find(i => i.number === 1267).milestone?.title, 'v0.42.6', 'the rest of the batch still applies');
  const forged = setup();
  forged.issues.push(issue(1301, [], { author_association: 'NONE', user: { login: 'drive-by', type: 'User' } }));
  await planRelease(forged.github, run, fullPlan([{ ...keep(1301), verified: false, gating: 'go-fan' }],
    { keep: [1267, 1270, 1300], releases: [{ version: 'v0.42.6', summary: 'Patch.' }] }), true);
  assert(!forged.issues.find(i => i.number === 1301).labels.some(l => l.name === 'agent:ready'), 'a proposal field cannot claim gating');
  const dependent = setup();
  dependent.issues.push(issue(1310, ['squad:linus', 'type:bug', 'area:cli', 'priority:p1']));
  await planRelease(dependent.github, run, fullPlan([{ ...keep(1310), release: 'v0.42.7', readiness: 'ready', dependencies: [1267],
    evidence: 'Verified.', acceptance: 'Works.', size: { lines: 50 } }], { keep: [1267, 1270, 1300],
  releases: [{ version: 'v0.42.6', summary: 'Patch.' }, { version: 'v0.42.7', summary: 'Next.' }] }), true);
  assert(dependent.issues.find(i => i.number === 1310).labels.some(l => l.name === 'agent:ready'), 'dependency uses the applied gating release');
  const withDependency = setup();
  const prerequisite = withDependency.issues.find(i => i.number === 1300);
  prerequisite.milestone = milestones()[0];
  const gatedPlan = () => fullPlan([{ ...keep(1267), dependencies: [1300] }], {
    keep: prerequisite.state === 'open' ? [1270, 1300] : [1270], releases: [{ version: 'v0.42.6', summary: 'Patch.' }],
  });
  await planRelease(withDependency.github, run, gatedPlan(), true);
  const gatedIssue = withDependency.issues.find(i => i.number === 1267);
  assert.equal(gatedIssue.milestone?.title, 'v0.42.6', 'dependency does not prevent scheduling');
  assert(!gatedIssue.labels.some(l => l.name === 'agent:ready'), 'an open dependency in a later release prevents readiness');
  Object.assign(prerequisite, { state: 'closed', state_reason: 'completed' });
  await planRelease(withDependency.github, run, gatedPlan(), true);
  assert(gatedIssue.labels.some(l => l.name === 'agent:ready'), 'a completed dependency allows readiness');
  const focusedRun = context('workflow_dispatch', { inputs: { issue_number: '1267' } });
  const focused = lone();
  await planRelease(focused.github, focusedRun, fullPlan([], { keep: [1267], releases: [{ version: 'v0.42.6', summary: 'Patch.' }] }), true);
  assert.equal(focused.issues.find(i => i.number === 1267).milestone?.title, 'v0.42.6', 'a focused pass may create the gating destination');
  const unrelated = lone({ milestones: [{ number: 1, title: 'v0.42.6', state: 'open' }] });
  assert.match(await planRelease(unrelated.github, focusedRun, fullPlan([], { keep: [1267],
    releases: [{ version: 'v0.42.5', summary: 'Stray.' }, { version: 'v0.42.6', summary: 'Patch.' }, { version: 'v0.42.7', summary: 'Next.' }] }), true),
  /\n### Skipped out-of-focus entries\n- Release summary v0\.42\.5\n- Release summary v0\.42\.7(?:\n|$)/);
  assert.equal(unrelated.issues.find(i => i.number === 1267).milestone?.title, 'v0.42.6', 'a stray earlier summary does not steer gating');
  assert(!unrelated.writes.some(([verb, data]) => verb === 'milestone' && /v0\.42\.[57]/.test(data.title)));
  assert(!unrelated.issues.some(i => /^Release v0\.42\.[57]$/.test(i.title)));
  const scheduled = lone({ milestones: [{ number: 1, title: 'v0.42.6', state: 'open' }] });
  Object.assign(scheduled.issues[0], { milestone: { number: 1, title: 'v0.42.6', state: 'open' },
    labels: names(['squad:virgil', 'type:infrastructure', 'ci-cd', 'release:v0.42.6', 'priority:p1', 'agent:ready']) });
  const patch = [{ version: 'v0.42.6', summary: 'Patch.' }];
  await assert.rejects(planRelease(scheduled.github, run, fullPlan([], { releases: patch,
    closures: [{ number: 1267, evidence: 'Fix merged, but not released.' }] }), true), /#1267 is scoped to unpublished v0\.42\.6/);
  assert.deepEqual(scheduled.writes, []);
  const scheduledSummary = await planRelease(scheduled.github, run, fullPlan([], { releases: patch,
    closures: [{ number: 1267, evidence: 'Finding is obsolete.', gating_disposition: 'obsolete' }] }), true);
  assert.equal(scheduled.issues[0].state, 'open', 'a scheduled gating issue can still be proposed for human closure');
  assert.match(scheduledSummary, /### Closure candidates \(human review\)\n- #1267: Finding is obsolete\./);
  const classified = fake({ repoLabels: [...plannerLabels(), ...names(['squad:virgil', 'type:infrastructure', 'priority:p2'])], issues: [
    botIssue(1267, 'go-fan', ['squad:virgil', 'type:infrastructure', 'release:backlog', 'priority:p2'])] });
  await triage(classified.github, context('workflow_dispatch', { inputs: { issue_number: '1267' } }), { issue: 1267, labels: [] }, true);
  const cleaned = classified.issues[0].labels.map(label => label.name);
  assert(cleaned.includes('priority:p1') && !cleaned.includes('release:backlog'), cleaned.join(','));
  for (const { label, proposed, history } of [
    { label: 'agent:blocked' },
    { label: 'agent:needs-decision' },
    { proposed: 'agent:needs-decision' },
    { history: [{ issue: 1267, user: bot, body: briefBody('Which path?').replace('42-planning', '1267-planning') }] },
  ]) {
    const scope = ['release:backlog', 'priority:p2'];
    const tags = label ? [...scope, label] : scope;
    const gated = fake({ issues: [botIssue(1267, 'go-fan', tags)], history,
      repoLabels: [...plannerLabels(), ...names(['agent:needs-decision', 'priority:p2'])] });
    await triage(gated.github, focusedRun, { issue: 1267, labels: proposed ? [proposed] : [] }, true);
    assert.deepEqual(gated.issues[0].labels, names(proposed ? [...tags, proposed] : tags),
      `triage preserves scope and priority with ${label ?? proposed ?? 'a pending brief'}`);
    assert(gated.writes.some(([verb]) => verb === 'dispatch'));
  }
  const triagePrompt = require('node:fs').readFileSync(require('node:path').join(__dirname, '..', 'workflows', 'waza-triage.md'), 'utf8');
  assert.match(triagePrompt, /already adequately\nclassified and is not a workflow gating issue/);
  assert.match(triagePrompt, /use `labels: \[\]` when nothing is\nmissing/);

  const t = fake({ repoLabels: [...plannerLabels(), ...names(['squad:virgil', 'priority:p2'])], issues: [
    botIssue(1267, 'go-fan', ['squad:virgil', 'type:infrastructure', 'release:backlog', 'priority:p2'], { title: '[go-fan] Go dependency review' })] });
  const summary = await triage(t.github, context('issues', { issue: { number: 1267 } }), { issue: 1267, labels: [] }, true);
  assert.match(summary, /as a go-fan gating issue; planner dispatch accepted/);
  const triaged = t.issues[0].labels.map(label => label.name);
  assert(triaged.includes('priority:p1') && !triaged.includes('priority:p2') && !triaged.includes('release:backlog'), triaged.join(','));
  assert(t.writes.some(([verb]) => verb === 'dispatch'));
});
