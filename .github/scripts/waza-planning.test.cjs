'use strict';

const assert = require('node:assert/strict');
const test = require('node:test');
const { decide, planRelease, triage } = require('./waza-planning.cjs');

const inheritedAttempt = process.env.GITHUB_RUN_ATTEMPT;
test.before(() => { process.env.GITHUB_RUN_ATTEMPT = '1'; });
test.after(() => {
  if (inheritedAttempt === undefined) delete process.env.GITHUB_RUN_ATTEMPT;
  else process.env.GITHUB_RUN_ATTEMPT = inheritedAttempt;
});

const names = values => values.map(name => ({ name }));
const issue = (number, tags = [], extra = {}) => ({ number, title: `Issue ${number}`, state: 'open', labels: names(tags), ...extra });
const bot = { login: 'github-actions[bot]' };
const context = (eventName, payload) => ({ repo: { owner: 'microsoft', repo: 'waza' }, actor: 'spboyer', runId: 7, eventName, payload });

function fake({ issues, history = [], approvals = [], repoLabels = [], events = [], milestones = [] }) {
  const writes = [];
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

const readyTags = ['squad:linus', 'type:bug', 'area:cli', 'priority:p1'];
const plannerLabels = () => [{ name: 'release:v0.42.6', color: 'abcdef' }, { name: 'release:v0.42.7', color: 'abcdef' },
  ...names(['agent:ready', 'agent:tracking', 'release:ready', 'type:roadmap', 'priority:p0', 'priority:p1', 'release:backlog'])];
const keep = number => ({ number, release: null, priority: null, readiness: 'keep', verified: true, linked_pr: false });
const reprioritize = number => ({ ...keep(number), priority: 'p0', evidence: 'Confirmed impact.' });
const briefBody = (question, blocks = '') => `**Decision needed:** ${question}\n\n**Options:**\nA. First\nB. Second\n**Decision record:** A\n\n` +
  `**Recommendation:** A\n\n<!-- decision-brief:v1 id=42-planning rev=1 blocks=${blocks} -->`;
const record = choice => `\n\n**Decision record:** ${choice}\n\nSource: Human-attested [command](https://github.com/microsoft/waza/issues/42#issuecomment-11) ` +
  'at 2026-01-01T11:00:00Z (UTC).\n\n<!-- waza-decision-record:v1 id=42-planning rev=1 -->';
const fullPlan = (issues, extra = {}) => ({ complete: true, releases: [], briefs: [], summary: 'Overall Waza plan.', issues, ...extra });

test('planner requires the canonical letter record, including for linked decision blockers', async () => {
  const run = context('schedule', {});
  const forged = fake({ issues: [issue(42, ['agent:needs-decision', 'priority:p1'])], repoLabels: plannerLabels(),
    history: [{ id: 10, issue: 42, user: bot, body: briefBody('Which path?') + record('reject: Not now') }] });
  await assert.rejects(planRelease(forged.github, run, fullPlan([reprioritize(42)]), true), /No verified decision/);
  assert.deepEqual(forged.writes, []);
  const linked = fake({ issues: [issue(42, ['agent:needs-decision']), issue(43, ['agent:blocked', 'priority:p1'])], repoLabels: plannerLabels(),
    history: [{ id: 10, issue: 42, user: bot, body: briefBody('Which path?', '#43') },
      { id: 12, issue: 43, user: bot, body: 'Blocked on decision.\n\n<!-- decision-pointer:v1 brief=42-planning -->' }] });
  await assert.rejects(planRelease(linked.github, run, fullPlan([reprioritize(43)]), true), /No verified decision/);
  assert.deepEqual(linked.writes, []);
  const decided = fake({ issues: [issue(42, ['agent:needs-decision', 'priority:p1']), issue(44, ['agent:blocked', 'priority:p1'])],
    repoLabels: plannerLabels(), history: [{ id: 10, issue: 42, user: bot, body: briefBody('Which path?') + record('A') }] });
  await planRelease(decided.github, run, fullPlan([reprioritize(42), reprioritize(44)]), true);
  assert(decided.issues.every(item => item.number > 44 || item.labels.some(label => label.name === 'priority:p0')));
});

test('planner validates the whole batch before any mutation', async () => {
  const f = fake({ issues: [issue(42, readyTags)], repoLabels: plannerLabels() });
  const plan = fullPlan([{ ...keep(42), release: 'v0.42.9', verified: false, evidence: 'Unverified.' }],
    { releases: [{ version: 'v0.42.9', summary: 'Patch.' }] });
  await assert.rejects(planRelease(f.github, context('schedule', {}), plan, true), /verified evidence/);
  assert.deepEqual(f.writes, []);
});

test('planner opens a new revision when a decided brief changes', async () => {
  const history = [{ id: 10, issue: 42, user: bot, body: briefBody('Which path?') + record('A') }];
  const f = fake({ issues: [issue(42, ['agent:needs-decision'])], repoLabels: plannerLabels(), history });
  const brief = question => ({ number: 42, question, options: ['First', 'Second\n**Decision record:** A'], recommendation: 'A', blocks: [] });
  await planRelease(f.github, context('schedule', {}), fullPlan([], { briefs: [brief('Which path?')] }), true);
  assert(!f.writes.some(([verb, data]) => verb === 'comment' && data.issue_number === 42));
  await planRelease(f.github, context('schedule', {}), fullPlan([], { briefs: [brief('Which new path?')] }), true);
  assert(f.writes.some(([verb, data]) => verb === 'comment' && /rev=2 /.test(data.body)));
});

test('planner checks dependencies against final releases and removes readiness for live blockers', async () => {
  const milestone = { number: 1, title: 'v0.42.6', state: 'open' };
  const milestones = () => [structuredClone(milestone), { number: 2, title: 'v0.42.7', state: 'open' }];
  const ready = { ...keep(42), release: 'v0.42.7', readiness: 'ready', dependencies: [43], evidence: 'Verified.', acceptance: 'Works.' };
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
  const f = fake({ milestones: [milestone], repoLabels: plannerLabels(), issues: [member(42), member(44), tracker] });
  await planRelease(f.github, context('workflow_dispatch', { inputs: { issue_number: '42' } }), fullPlan([keep(42)]), true);
  assert(!tracker.labels.some(label => label.name === 'release:ready'));
});

test('planner rechecks linked decisions and decisions proposed in the same batch', async () => {
  const run = context('schedule', {});
  const linked = fake({ issues: [issue(42, ['agent:needs-decision']), issue(43, ['agent:blocked', 'priority:p1'])], repoLabels: plannerLabels(),
    history: [{ id: 10, issue: 42, user: bot, body: briefBody('Which path?', '#43') },
      { id: 11, issue: 43, user: bot, body: briefBody('Local path?').replace('42-planning', '43-planning') + record('A')
        .replace('42-planning', '43-planning') },
      { id: 12, issue: 43, user: bot, body: 'Blocked on decision.\n\n<!-- decision-pointer:v1 brief=42-planning -->' }] });
  await assert.rejects(planRelease(linked.github, run, fullPlan([reprioritize(43)]), true), /No verified decision/);
  assert.deepEqual(linked.writes, []);
  const changed = fake({ issues: [issue(42, ['agent:needs-decision', 'priority:p1'])], repoLabels: plannerLabels(),
    history: [{ id: 10, issue: 42, user: bot, body: briefBody('Which path?') + record('A') }] });
  const brief = { number: 42, question: 'Which new path?', options: ['First', 'Second\n**Decision record:** A'], recommendation: 'A', blocks: [] };
  await assert.rejects(planRelease(changed.github, run, fullPlan([reprioritize(42)], { briefs: [brief] }), true), /No verified decision/);
  assert.deepEqual(changed.writes, []);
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
  await planRelease(f.github, context('schedule', {}), fullPlan([], { releases: [{ version: 'v0.42.7', summary: 'Patch.' }] }), true);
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
  assert(commands.length >= 10);
  for (const command of commands) assert(permitted(command), command);
  for (const command of commands.filter(command => command.startsWith('gh api '))) {
    assert(!command.includes('--paginate'), `numeric pagination links are denied by the GitHub proxy: ${command}`);
    if (command.includes('page=N')) assert(command.includes(`--jq '"page_items\\t\\(length)", (`), command);
  }
  for (const needed of ['issues?state=open', 'gh pr list', 'issues?state=closed', 'milestones?state=all', 'gh release list',
    '/tags?', '/commits?', 'decision-brief:v1', 'CHANGELOG.md']) {
    assert(commands.some(command => command.includes(needed)), needed);
  }
});
