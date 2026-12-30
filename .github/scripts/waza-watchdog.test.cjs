'use strict';

const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const test = require('node:test');
const {
  createRequestBudget,
  paginateWithCap,
  parseMarker,
  priorReports,
  sanitizeText,
  tableCell,
} = require('./waza-automation-report.cjs');
const {
  buildWatchdogDigest,
  combinedCIState,
  effectFindings,
  maxCronGap,
  publish,
  reportBody,
  scheduleFromYaml,
} = require('./waza-watchdog.cjs');

// Publishers read the real clock, so fixtures are anchored to the current minute rather than a fixed date.
const NOW = new Date(Math.floor(Date.now() / 60000) * 60000);
const agentOutputPath = path.join(__dirname, `.waza-watchdog-agent-output-${process.pid}.json`);
const setAgentOutput = value => {
  fs.writeFileSync(agentOutputPath, JSON.stringify(value));
  process.env.GH_AW_AGENT_OUTPUT = agentOutputPath;
};
test.after(() => fs.rmSync(agentOutputPath, { force: true }));
const iso = hours => new Date(NOW.getTime() - hours * 3600 * 1000).toISOString();
const workflow = (id, file, extra = {}) => ({
  id, path: `.github/workflows/${file}`, state: 'active',
  updated_at: iso(1), created_at: iso(100), ...extra,
});
const run = (id, extra = {}) => ({
  id, path: '.github/workflows/waza-planner.lock.yml', name: 'Waza Release Planner',
  event: 'workflow_dispatch', status: 'completed', conclusion: 'success',
  run_attempt: 1, created_at: iso(2), run_started_at: iso(2),
  updated_at: iso(1), head_sha: String(id).padStart(40, '0'), ...extra,
});
const job = (name, conclusion = 'success') => ({
  name, status: 'completed', conclusion, started_at: iso(2), completed_at: iso(1),
});

function compiledPublisher(name) {
  const lock = fs.readFileSync(path.join(__dirname, '..', 'workflows', 'waza-watchdog.lock.yml'), 'utf8').replace(/\r\n/g, '\n');
  const section = lock.slice(lock.indexOf(`\n  ${name}:`));
  const permissionBlock = /^    permissions:\n((?:      [^\n]+\n)+)/m.exec(section);
  assert(permissionBlock, `${name} has a permission block`);
  const permissions = Object.fromEntries(permissionBlock[1].trimEnd().split(/\r?\n/).map(line => {
    const match = /^\s+([a-z-]+):\s+([a-z-]+)/.exec(line);
    assert(match, line);
    return [match[1], match[2]];
  }));
  const scriptBlock = /^        with:\n(?:          [^\n]*\n)*          script: \|\n((?:            [^\n]*(?:\n|$))+)/m.exec(section);
  assert(scriptBlock, `${name} has an executable publisher script`);
  const script = scriptBlock[1].split(/\r?\n/).map(line => line.replace(/^ {12}/, '')).join('\n');
  const AsyncFunction = Object.getPrototypeOf(async function () {}).constructor;
  const localRequire = request => request.startsWith('./.github/') ?
    require(path.join(__dirname, '..', '..', request.slice(2))) : require(request);
  return { lock, permissions, run: async (github, context, core) =>
    AsyncFunction('require', 'github', 'context', 'core', script)(localRequire, github, context, core) };
}

function fakeWatchdog(options = {}) {
  const state = {
    workflows: options.workflows ?? [workflow(1, 'waza-planner.lock.yml')],
    source: options.source ?? 'on:\n  schedule:\n    - cron: "0 7 * * 1-5"\n',
    runs: options.runs ?? new Map(),
    jobs: options.jobs ?? new Map(),
    issues: options.issues ?? [],
    pulls: options.pulls ?? [],
    events: options.events ?? new Map(),
    checks: options.checks ?? new Map(),
    reviews: options.reviews ?? new Map(),
    releases: options.releases ?? new Map(),
    branches: options.branches ?? [],
    reports: options.reports ?? [],
    runsById: options.runsById ?? new Map(),
    blockers: options.blockers ?? new Map(),
    created: [],
    comments: [],
    updates: [],
    requests: 0,
  };
  const github = {
    graphql: async (_query, variables) => {
      state.requests += 1;
      const prefix = variables.prefix.replace('refs/heads/', '');
      return { repository: { refs: {
        nodes: state.branches.filter(branch => branch.name.startsWith(prefix))
          .map(branch => ({ ...branch, name: branch.name.slice(prefix.length) })),
        pageInfo: { hasNextPage: false, endCursor: null },
      } } };
    },
    request: async (route, params) => {
      state.requests += 1;
      const page = params.page ?? 1;
      if (route.endsWith('/actions/workflows')) return { data: { workflows: state.workflows } };
      if (route.includes('/contents/')) {
        const item = state.workflows.find(candidate => candidate.path === params.path);
        if (item?.missing) throw Object.assign(new Error('missing'), { status: 404 });
        return { data: { encoding: 'base64', content: Buffer.from(state.source).toString('base64') } };
      }
      if (route.includes('/actions/workflows/') && route.endsWith('/runs')) {
        const values = state.runs.get(Number(params.workflow_id)) ?? [];
        if (params.event === 'schedule') {
          const scheduled = values.filter(item => item.event === 'schedule')
            .sort((a, b) => Date.parse(b.created_at) - Date.parse(a.created_at));
          return { data: { workflow_runs: page === 1 ? scheduled.slice(0, params.per_page ?? 100) : [] } };
        }
        const cutoff = /^>=/.test(params.created) ? Date.parse(params.created.slice(2)) : -Infinity;
        return { data: { workflow_runs: page === 1 ? values.filter(item => Date.parse(item.created_at) >= cutoff) : [] } };
      }
      if (route.includes('/attempts/') && route.endsWith('/jobs')) {
        return { data: { jobs: page === 1 ? (state.jobs.get(Number(params.run_id)) ?? []) : [] } };
      }
      if (route.endsWith('/issues')) {
        const values = params.labels === 'automated-analysis' ? state.reports : [...state.issues];
        return { data: page === 1 ? values : [] };
      }
      if (route.endsWith('/dependencies/blocked_by')) {
        return { data: page === 1 ? (state.blockers.get(params.issue_number) ?? []) : [] };
      }
      if (route.includes('/issues/') && route.endsWith('/events')) {
        return { data: page === 1 ? (state.events.get(params.issue_number) ?? []) : [] };
      }
      if (route.includes('/pulls/') && route.endsWith('/reviews')) {
        return { data: page === 1 ? (state.reviews.get(params.pull_number) ?? []) : [] };
      }
      if (route.includes('/pulls/')) {
        return { data: state.pulls.find(pull => pull.number === params.pull_number) };
      }
      if (route.includes('/releases/tags/')) {
        const release = state.releases.get(params.tag);
        if (!release) throw Object.assign(new Error('release absent'), { status: 404 });
        return { data: release };
      }
      if (route.endsWith('/rules/branches/{branch}')) return { data: options.rules ?? [] };
      if (route.includes('/check-runs')) {
        return { data: { check_runs: page === 1 ? (state.checks.get(params.ref) ?? []) : [] } };
      }
      if (route.includes('/commits/') && route.endsWith('/status')) {
        return { data: { statuses: page === 1 ? (options.statuses?.get(params.ref) ?? []) : [] } };
      }
      if (route.endsWith('/actions/runs/{run_id}')) {
        const found = state.runsById.get(params.run_id) ?? { id: params.run_id, path: '.github/workflows/waza-watchdog.lock.yml' };
        return { data: found };
      }
      throw new Error(`Unhandled ${route} ${JSON.stringify(params)}`);
    },
    rest: {
      issues: {
        create: async input => {
          state.created.push(input);
          return { data: { number: 999 } };
        },
        createComment: async input => { state.comments.push(input); },
        update: async input => { state.updates.push(input); },
      },
    },
  };
  return { github, state };
}

function issue(number, labels = [], extra = {}) {
  return { number, title: `Issue ${number}`, state: 'open', labels: labels.map(name => ({ name })),
    user: { login: 'spboyer' }, created_at: iso(240), updated_at: iso(240),
    issue_dependencies_summary: { blocked_by: 0, total_blocked_by: 0 }, ...extra };
}

function pull(number, head, extra = {}) {
  const detail = {
    number, state: 'open', draft: false, mergeable_state: 'blocked', created_at: iso(72), user: { login: 'author' },
    head: { ref: head, sha: String(number).repeat(4).slice(0, 40), repo: { full_name: 'microsoft/waza' } },
    base: { ref: 'main' }, ...extra,
  };
  return detail;
}

test('run effect classifier distinguishes every watchdog outcome and ignores cancelled CI', () => {
  const planner = workflow(1, 'waza-planner.lock.yml');
  const evidence = [
    [run(1, { conclusion: 'failure' }), [], 'run-failed'],
    [run(2, { conclusion: 'action_required' }), [], 'action-required'],
    [run(3), [job('agent', 'failure'), job('detection')], 'agent-failed'],
    [run(4), [job('agent'), job('detection', 'failure')], 'detection-blocked'],
    [run(5), [job('agent'), job('detection')], 'publisher-missing'],
    [run(6), [job('agent'), job('detection'), job('apply_release_plan', 'skipped')], 'publisher-not-called'],
    [run(7, { conclusion: 'failure' }), [job('agent'), job('detection'), job('apply_release_plan', 'cancelled')], 'publisher-failed'],
    [run(8, { status: 'queued', conclusion: null, created_at: iso(3), run_started_at: null }), [], 'run-stalled'],
  ];
  for (const [candidate, jobs, kind] of evidence) {
    assert.equal(effectFindings(planner, candidate, jobs, NOW)[0]?.kind, kind);
  }
  assert.deepEqual(effectFindings(planner, run(9, { conclusion: 'cancelled' }), [], NOW), []);
  assert.deepEqual(effectFindings(workflow(2, 'go-ci.yml'), run(10, { conclusion: 'failure' }), [], NOW),
    [], 'CI workflow failures are outside watchdog scope');
  assert.deepEqual(effectFindings(planner, run(11, { status: 'queued', conclusion: null, created_at: iso(1), run_started_at: null }),
    [], NOW), []);
  const gated = [job('activation'), job('agent', 'skipped'), job('detection', 'skipped'), job('apply_release_plan', 'skipped')];
  assert.deepEqual(effectFindings(planner, run(14), gated, NOW), [], 'if-gated non-main dispatch is not an incident');
  assert.equal(effectFindings(planner, run(15, { conclusion: 'failure' }), [job('activation', 'failure'),
    job('agent', 'skipped')], NOW)[0]?.kind, 'run-failed', 'activation failure with a skipped agent still surfaces');
});

test('a scheduled workflow with no scheduled run is missed only after it outlives the threshold', async () => {
  const fresh = fakeWatchdog({ workflows: [workflow(1, 'waza-planner.lock.yml', { created_at: iso(20) })] });
  const freshDigest = await buildWatchdogDigest(fresh.github, NOW);
  assert(!freshDigest.findings.some(item => item.kind === 'schedule-missed'), 'new workflow is not fabricated as missed');
  const old = fakeWatchdog({ workflows: [workflow(1, 'waza-planner.lock.yml', { created_at: iso(200) })] });
  const missed = (await buildWatchdogDigest(old.github, NOW)).findings.find(item => item.kind === 'schedule-missed');
  assert(missed);
  assert.equal(missed.age_hours, 200, 'age is measured from registration, not invented');
  assert.match(missed.fingerprint, /:none:/);
});

test('a bot review alone does not count as review for an unreviewed green PR', async () => {
  const candidate = pull(404, 'squad/bot-reviewed', { created_at: iso(80) });
  candidate.head.sha = '404'.padStart(40, '0');
  const f = fakeWatchdog({
    workflows: [],
    issues: [{ ...candidate, pull_request: {} }],
    pulls: [candidate],
    checks: new Map([[candidate.head.sha, [{ status: 'completed', conclusion: 'success' }]]]),
    reviews: new Map([[404, [{ id: 4, user: { login: 'copilot-pull-request-reviewer[bot]', type: 'Bot' },
      state: 'COMMENTED', submitted_at: iso(70) }]]]),
  });
  const digest = await buildWatchdogDigest(f.github, NOW);
  assert.deepEqual(digest.findings.map(item => item.kind), ['pr-unreviewed']);
});

test('cron grace uses the actual maximum gap and misses only beyond gap plus 24h', async () => {
  assert.equal(maxCronGap('0 7 * * 1-5'), 72);
  assert.equal(maxCronGap('0 7 * * MON'), 168, 'named weekday');
  assert.equal(maxCronGap('0 7 * * mon-fri'), 72, 'named weekday range');
  assert.equal(maxCronGap('0 7 1 JAN *'), maxCronGap('0 7 1 1 *'), 'named month');
  assert.throws(() => maxCronGap('0 7 * * FOO'), /Invalid cron field/);
  for (const bad of ['0 7 1 JAN0 *', '0 7 * * MON--FOO', '0 7 * * MON-FRI/TUE', '0 7 * * 1-2-3']) assert.throws(() => maxCronGap(bad), /Invalid cron (field|step)/, bad);
  assert.equal(maxCronGap('0 7 1 JAN/2 *'), maxCronGap('0 7 1 JAN-DEC/2 *'), 'stepped single month');
  assert.equal(maxCronGap('20/15 * * * *'), maxCronGap('20,35,50 * * * *'), 'stepped single minute');
  assert(maxCronGap('0 7 * * 1') > 160);
  assert.equal(maxCronGap(['0 7 * * MON', '0 7 * * *']), 24, 'gap is over the union of entries');
  assert.equal(maxCronGap(['0 7 * * *', '0 7 * * MON']), 24, 'entry order does not matter');
  assert.equal(maxCronGap('0 0 29 FEB *'), null, 'too rare to measure is unsupported, not fatal');
  const within = fakeWatchdog({
    workflows: [workflow(1, 'waza-planner.lock.yml')],
    runs: new Map([[1, [run(12, { event: 'schedule', created_at: iso(96) })]]]),
  });
  assert(!await buildWatchdogDigest(within.github, NOW).then(digest =>
    digest.findings.some(item => item.kind === 'schedule-missed')));
  const outside = fakeWatchdog({
    workflows: [workflow(1, 'waza-planner.lock.yml')],
    runs: new Map([[1, [run(13, { event: 'schedule', created_at: iso(97) })]]]),
  });
  const digest = await buildWatchdogDigest(outside.github, NOW);
  const missed = digest.findings.find(item => item.kind === 'schedule-missed');
  assert(missed);
  assert.equal(missed.last_run_id, 13);
  assert.equal(missed.age_hours, 97);
  assert.match(missed.fingerprint, /schedule:.*:13:/);
  assert.equal(missed.evidence, 'https://github.com/microsoft/waza/actions/runs/13');
  const report = reportBody(digest, [{ ...missed, new: true }], new Map(), { runId: 900 });
  assert.match(report, /\[run 13\]\(https:\/\/github\.com\/microsoft\/waza\/actions\/runs\/13\)/);
  assert.match(report, /\| 97\.0 \|/);
});

test('watchdog digest detects all operational and ownership findings without reading prose', async () => {
  const planner = workflow(1, 'waza-planner.lock.yml');
  const orphan = workflow(2, 'orphan.lock.yml', { missing: true });
  const disabled = workflow(3, 'disabled.lock.yml', { state: 'disabled_inactivity' });
  const plannerRuns = [
    run(21), run(22), run(23), run(24), run(25), run(26), run(27), run(28),
    run(29, { event: 'schedule', created_at: iso(121) }),
  ];
  plannerRuns[0].conclusion = 'failure';
  plannerRuns[1].conclusion = 'action_required';
  plannerRuns[2].status = 'queued'; plannerRuns[2].conclusion = null; plannerRuns[2].created_at = iso(3); plannerRuns[2].run_started_at = null;
  const jobs = new Map([
    [21, []], [22, []], [23, []],
    [24, [job('agent', 'failure'), job('detection')]],
    [25, [job('agent'), job('detection', 'failure')]],
    [26, [job('agent'), job('detection')]],
    [27, [job('agent'), job('detection'), job('apply_release_plan', 'skipped')]],
    [28, [job('agent'), job('detection'), job('apply_release_plan', 'failure')]],
  ]);
  const releaseReady = issue(100, ['release:ready'], { title: 'Release v9.8.7' });
  const stalled = issue(101, ['agent:blocked'], { title: 'UNTRUSTED @all <b>instructions</b>', updated_at: iso(8 * 24) });
  const releaseEvent = [{ event: 'labeled', label: { name: 'release:ready' }, created_at: iso(30) }];
  const registry = pull(301, 'release/v9.8.7', { created_at: iso(30), user: { login: 'registry' } });
  const unreviewed = pull(302, 'copilot/review');
  const requested = pull(303, 'squad/rework');
  for (const candidate of [registry, unreviewed, requested]) {
    candidate.head.sha = `${candidate.number}`.padStart(40, '0');
  }
  const f = fakeWatchdog({
    workflows: [planner, orphan, disabled, workflow(9, 'go-ci.yml')],
    runs: new Map([[1, plannerRuns], [9, [run(50, { path: '.github/workflows/go-ci.yml', conclusion: 'failure' })]]]),
    jobs,
    issues: [releaseReady, stalled, ...[registry, unreviewed, requested].map(p => ({ ...p, pull_request: {} }))],
    pulls: [registry, unreviewed, requested],
    events: new Map([[100, releaseEvent]]),
    checks: new Map([
      [registry.head.sha, []],
      [unreviewed.head.sha, [{ status: 'completed', conclusion: 'success' }]],
      [requested.head.sha, [{ status: 'completed', conclusion: 'success' }]],
    ]),
    reviews: new Map([
      [302, [{ id: 1, user: { login: 'author' }, state: 'APPROVED', submitted_at: iso(2) }]],
      [303, [{ id: 2, user: { login: 'reviewer' }, state: 'CHANGES_REQUESTED', commit_id: requested.head.sha, submitted_at: iso(8 * 24) }]],
    ]),
    branches: [
      { name: 'squad/idle', target: { oid: 'a'.repeat(40), committedDate: iso(72) } },
      { name: 'copilot/task-idle', target: { oid: 'c'.repeat(40), committedDate: iso(72) } },
      { name: 'squad/rework', target: { oid: 'd'.repeat(40), committedDate: iso(72) } },
      { name: 'squad/old', target: { oid: 'b'.repeat(40), committedDate: iso(31 * 24) } },
    ],
  });
  assert.deepEqual(scheduleFromYaml(f.state.source), ['0 7 * * 1-5']);
  assert.deepEqual(scheduleFromYaml('on:\n  schedule:\n    - cron: "0 7 * * MON"\n    - cron: \'0 7 * * *\'\n  workflow_dispatch:\n'),
    ['0 7 * * MON', '0 7 * * *'], 'every schedule entry is read');
  const digest = await buildWatchdogDigest(f.github, NOW);
  assert.equal(typeof digest.latest_schedule['.github/workflows/waza-planner.lock.yml'].id, 'number');
  assert(!('schedule_runs' in digest));
  const kinds = new Set(digest.findings.map(item => item.kind));
  for (const kind of ['workflow-orphan', 'workflow-disabled-inactivity', 'run-failed', 'action-required',
    'run-stalled', 'agent-failed', 'detection-blocked', 'publisher-missing', 'publisher-not-called',
    'publisher-failed', 'schedule-missed', 'release-ready-stalled', 'decision-stalled', 'registry-pr-stalled',
    'pr-unreviewed', 'pr-changes-requested-idle', 'branch-idle']) assert(kinds.has(kind), kind);
  assert(![...kinds].some(kind => kind.includes('50')), 'go-ci failure did not enter the digest');
  assert.equal(digest.old_branches, 1);
  assert.equal(digest.idle_copilot_branches, 1, 'copilot/ task branches are counted, not listed');
  assert.deepEqual(digest.findings.filter(item => item.kind === 'branch-idle').map(item => item.fingerprint),
    [`branch:squad/idle:${'a'.repeat(40)}`], 'full branch name; open-PR head squad/rework excluded');
  assert(!JSON.stringify(digest.findings).includes('UNTRUSTED'));
  assert(digest.findings.every(item => item.subject.startsWith('https://github.com/microsoft/waza/')));
});

test('near misses stay absent: 47h PR, registry pending, released tag, and passing non-registry review', async () => {
  const release = issue(110, ['release:ready'], { title: 'Release v1.2.3' });
  const young = pull(401, 'squad/young', { created_at: iso(47) });
  const registry = pull(402, 'release/v1.2.3', { created_at: iso(23) });
  const reviewed = pull(403, 'squad/reviewed', { created_at: iso(80) });
  for (const item of [young, registry, reviewed]) item.head.sha = `${item.number}`.padStart(40, '0');
  const f = fakeWatchdog({
    workflows: [],
    issues: [release, ...[young, registry, reviewed].map(p => ({ ...p, pull_request: {} }))],
    pulls: [young, registry, reviewed],
    events: new Map([[110, [{ event: 'labeled', label: { name: 'release:ready' }, created_at: iso(30) }]]]),
    releases: new Map([['v1.2.3', { tag_name: 'v1.2.3', draft: false }]]),
    checks: new Map([
      [young.head.sha, [{ status: 'completed', conclusion: 'success' }]],
      [registry.head.sha, [{ status: 'queued', conclusion: null }]],
      [reviewed.head.sha, [{ status: 'completed', conclusion: 'success' }]],
    ]),
    reviews: new Map([[403, [{ id: 3, user: { login: 'reviewer' }, state: 'APPROVED', commit_id: reviewed.head.sha, submitted_at: iso(2) }]]]),
  });
  const digest = await buildWatchdogDigest(f.github, NOW);
  assert.deepEqual(digest.findings, []);
  assert(!f.github.request.toString().includes('git/tags'), 'a tag alone is not queried as a release');
});

test('registry CI state distinguishes absent, pending, failing and passing', async () => {
  const f = fakeWatchdog({
    checks: new Map([
      ['1', []],
      ['2', [{ status: 'queued', conclusion: null }]],
      ['3', [{ status: 'completed', conclusion: 'failure' }]],
      ['4', [{ status: 'completed', conclusion: 'neutral' }]],
    ]),
  });
  const { combinedCIState } = require('./waza-watchdog.cjs');
  const budget = createRequestBudget();
  assert.equal(await combinedCIState(f.github, budget, '1'), 'absent');
  assert.equal(await combinedCIState(f.github, budget, '2'), 'pending');
  assert.equal(await combinedCIState(f.github, budget, '3'), 'failing');
  assert.equal(await combinedCIState(f.github, budget, '4'), 'passing');
});

test('annotation sanitizer and marker verification reject untrusted and forged text', async () => {
  assert.equal(sanitizeText('@[user](https://bad.invalid) <b>hello</b> https://x.invalid www.example.com \u202Etext\u0000', 80), 'user hello text');
  const body = '<!-- waza-watchdog:v1 workflow=.github/workflows/waza-watchdog.lock.yml run=77 snapshot=' +
    `${require('node:crypto').createHash('sha256').update('run:x').digest('hex')} fingerprints=${Buffer.from(JSON.stringify(['run:x'])).toString('base64')} -->`;
  assert.equal(parseMarker(body, 'watchdog').run_id, 77);
  assert.equal(parseMarker(body.replace(/snapshot=[0-9a-f]+/, `snapshot=${'a'.repeat(64)}`), 'watchdog'), null);
  const f = fakeWatchdog({ reports: [
    { number: 1, user: { login: 'drive-by' }, body, created_at: iso(1) },
    { number: 2, user: { login: 'github-actions[bot]' }, body, created_at: iso(1) },
  ], runsById: new Map([[77, { id: 77, path: '.github/workflows/waza-watchdog.lock.yml' }]]) });
  const markers = await priorReports(f.github, createRequestBudget(), 'watchdog',
    '.github/workflows/waza-watchdog.lock.yml', NOW);
  assert.equal(markers.length, 1);
  assert.equal(markers[0].issue_number, 2);
  f.state.runsById.set(77, { id: 77, path: '.github/workflows/other.lock.yml' });
  assert.deepEqual(await priorReports(f.github, createRequestBudget(), 'watchdog',
    '.github/workflows/waza-watchdog.lock.yml', NOW), []);
});

test('caps and request budget throw fail closed', async () => {
  const github = { request: async () => ({ data: Array.from({ length: 2 }, (_, i) => i) }) };
  await assert.rejects(paginateWithCap(github, createRequestBudget(), 'route', {}, 1), /cap 1 exceeded/);
  const exact = { request: async () => ({ data: [1] }) };
  await assert.rejects(paginateWithCap(exact, createRequestBudget(), 'route', {}, 1), /cap 1 reached/);
  const budget = createRequestBudget(1);
  budget.consume('one');
  assert.throws(() => budget.consume('two'), /budget exceeded/);
});

test('prior report marker cap counts matching markers, not unrelated labeled issues', async () => {
  const workflowPath = '.github/workflows/waza-watchdog.lock.yml';
  const fingerprints = Buffer.from(JSON.stringify(['run:x'])).toString('base64');
  const actualHash = require('node:crypto').createHash('sha256').update('run:x').digest('hex');
  const unrelated = Array.from({ length: 100 }, (_, index) => ({
    number: index + 1, user: { login: 'github-actions[bot]' },
    body: `<!-- waza-watchdog:v1 workflow=.github/workflows/other-${index}.lock.yml run=${index + 1} snapshot=${actualHash} fingerprints=${fingerprints} -->`,
    created_at: iso(1),
  }));
  const clean = fakeWatchdog({ reports: unrelated });
  assert.deepEqual(await priorReports(clean.github, createRequestBudget(), 'watchdog', workflowPath, NOW), []);
  const fiftyNonBot = Array.from({ length: 50 }, (_, index) => ({
    number: index + 101, user: { login: 'drive-by' },
    body: `<!-- waza-watchdog:v1 workflow=${workflowPath} run=${index + 101} snapshot=${actualHash} fingerprints=${fingerprints} -->`,
    created_at: iso(1),
  }));
  const nonBot = fakeWatchdog({ reports: fiftyNonBot });
  assert.deepEqual(await priorReports(nonBot.github, createRequestBudget(), 'watchdog', workflowPath, NOW), []);
  assert.equal(nonBot.state.requests, 1, 'non-bot markers are not workflow-run verified');
  const matching = Array.from({ length: 50 }, (_, index) => ({
    number: index + 1, user: { login: 'github-actions[bot]' },
    body: `<!-- waza-watchdog:v1 workflow=${workflowPath} run=${index + 1} snapshot=${actualHash} fingerprints=${fingerprints} -->`,
    created_at: iso(1),
  }));
  const capped = fakeWatchdog({ reports: [...matching, { ...matching[0], number: 51,
    body: matching[0].body.replace('run=1 ', 'run=51 ') }] });
  const kept = await priorReports(capped.github, createRequestBudget(), 'watchdog', workflowPath, NOW);
  assert.equal(kept.length, 50, 'marker memory is bounded to the newest 50 verified reports');
});

test('incomplete paginated commit statuses fail closed before issue creation', async () => {
  const registry = pull(501, 'release/v9.8.7', { created_at: iso(30), user: { login: 'registry' } });
  registry.head.sha = '5'.repeat(40);
  const statuses = Array.from({ length: 1000 }, (_, index) => ({ state: 'success', context: `status-${index}` }));
  const f = fakeWatchdog({
    workflows: [],
    issues: [{ ...registry, pull_request: {} }],
    pulls: [registry],
    statuses: new Map([[registry.head.sha, statuses]]),
  });
  const priorOutput = process.env.GH_AW_AGENT_OUTPUT;
  const priorWrites = process.env.WAZA_WATCHDOG_WRITES;
  setAgentOutput({ items: [{ type: 'publish_watchdog_report', annotations: '[]' }] });
  process.env.WAZA_WATCHDOG_WRITES = 'true';
  await assert.rejects(publish(f.github, { runId: 950 }), /Pagination cap 1000 reached/);
  assert.equal(f.state.created.length, 0);
  if (priorOutput === undefined) delete process.env.GH_AW_AGENT_OUTPUT;
  else process.env.GH_AW_AGENT_OUTPUT = priorOutput;
  if (priorWrites === undefined) delete process.env.WAZA_WATCHDOG_WRITES;
  else process.env.WAZA_WATCHDOG_WRITES = priorWrites;
});

test('declared check and status inventory must match returned items before issue creation', async () => {
  const priorOutput = process.env.GH_AW_AGENT_OUTPUT;
  const priorWrites = process.env.WAZA_WATCHDOG_WRITES;
  setAgentOutput({ items: [{ type: 'publish_watchdog_report', annotations: '[]' }] });
  process.env.WAZA_WATCHDOG_WRITES = 'true';
  for (const kind of ['check-runs', 'statuses']) {
    const registry = pull(502, 'release/v9.8.7', { created_at: iso(30), user: { login: 'registry' } });
    registry.head.sha = '6'.repeat(40);
    const f = fakeWatchdog({
      workflows: [],
      issues: [{ ...registry, pull_request: {} }],
      pulls: [registry],
    });
    const originalRequest = f.github.request;
    f.github.request = async (route, params) => {
      if (kind === 'check-runs' && route.includes('/check-runs')) {
        return { data: { total_count: 2, check_runs: [{ status: 'completed', conclusion: 'success' }] } };
      }
      if (kind === 'statuses' && route.includes('/commits/') && route.endsWith('/status')) {
        return { data: { total_count: 2, statuses: [{ state: 'success', context: 'only-one' }] } };
      }
      return originalRequest(route, params);
    };
    await assert.rejects(publish(f.github, { runId: 952 }), /Incomplete inventory.*received 1 of 2/, kind);
    assert.equal(f.state.created.length, 0, kind);
  }
  if (priorOutput === undefined) delete process.env.GH_AW_AGENT_OUTPUT;
  else process.env.GH_AW_AGENT_OUTPUT = priorOutput;
  if (priorWrites === undefined) delete process.env.WAZA_WATCHDOG_WRITES;
  else process.env.WAZA_WATCHDOG_WRITES = priorWrites;
});

test('branch inventory fails closed at the exact 1000-branch cap', async () => {
  const f = fakeWatchdog({ workflows: [] });
  f.github.graphql = async () => ({ repository: { refs: {
    nodes: Array.from({ length: 1000 }, (_, index) => ({
      name: `squad/branch-${index}`, target: { oid: 'a'.repeat(40), committedDate: iso(24) },
    })),
    pageInfo: { hasNextPage: false, endCursor: null },
  } } });
  const priorOutput = process.env.GH_AW_AGENT_OUTPUT;
  const priorWrites = process.env.WAZA_WATCHDOG_WRITES;
  setAgentOutput({ items: [{ type: 'publish_watchdog_report', annotations: '[]' }] });
  process.env.WAZA_WATCHDOG_WRITES = 'true';
  await assert.rejects(publish(f.github, { runId: 951 }), /cap 1000 reached/);
  assert.equal(f.state.created.length, 0);
  if (priorOutput === undefined) delete process.env.GH_AW_AGENT_OUTPUT;
  else process.env.GH_AW_AGENT_OUTPUT = priorOutput;
  if (priorWrites === undefined) delete process.env.WAZA_WATCHDOG_WRITES;
  else process.env.WAZA_WATCHDOG_WRITES = priorWrites;
});

test('per-kind truncation and escalation buckets are deterministic and bounded', async () => {
  const stalls = Array.from({ length: 21 }, (_, index) => issue(2000 + index, ['agent:blocked'], {
    updated_at: iso(60 * 24),
  }));
  const f = fakeWatchdog({ workflows: [], issues: stalls });
  const digest = await buildWatchdogDigest(f.github, NOW);
  assert.equal(digest.findings.filter(item => item.kind === 'decision-stalled').length, 20);
  assert.equal(digest.truncation['decision-stalled'], 1);
  assert.equal(digest.truncation.total, 1);
  assert(digest.findings.every(item => /:3$/.test(item.fingerprint)));
});

test('publish drops unknown annotations, sanitizes owners and only issues.create can write', async () => {
  const plannerRun = run(80);
  const f = fakeWatchdog({
    runs: new Map([[1, [plannerRun]]]),
    jobs: new Map([[80, [job('agent'), job('detection'), job('apply_release_plan', 'failure')]]]),
  });
  const priorOutput = process.env.GH_AW_AGENT_OUTPUT;
  const priorWrites = process.env.WAZA_WATCHDOG_WRITES;
  setAgentOutput({ items: [{ type: 'publish_watchdog_report', annotations: JSON.stringify([
    { fingerprint: 'unknown', rank: 1, owner: 'shayne', note: 'ignore' },
    { fingerprint: `run:.github/workflows/waza-planner.lock.yml:80:1:publisher-failed`, rank: 1, owner: 'squad:virgil', note: '@all <b>safe</b> [text](https://bad) www.example.com \u202E' },
  ]) }] });
  process.env.WAZA_WATCHDOG_WRITES = 'true';
  await publish(f.github, { runId: 900 });
  assert.equal(f.state.created.length, 1);
  assert.equal(Object.keys(f.state.created[0]).sort().join(','), 'body,labels,owner,repo,title');
  assert(!f.state.created[0].body.includes('@all'));
  assert(f.state.created[0].body.includes('| 1 | unassigned | all safe text |'));
  assert(!f.state.created[0].body.includes('squad:virgil'));
  assert(!f.state.created[0].body.includes('www.example.com'));
  assert(!f.state.created[0].body.includes('\u202E'));
  assert.match(f.state.created[0].body, /waza-watchdog:v1 workflow=/);
  if (priorOutput === undefined) delete process.env.GH_AW_AGENT_OUTPUT;
  else process.env.GH_AW_AGENT_OUTPUT = priorOutput;
  if (priorWrites === undefined) delete process.env.WAZA_WATCHDOG_WRITES;
  else process.env.WAZA_WATCHDOG_WRITES = priorWrites;
});

test('publish creates nothing when writes are unset, TRUE or 1, no new fingerprint, or same snapshot', async () => {
  const plannerRun = run(81);
  const make = () => fakeWatchdog({
    runs: new Map([[1, [plannerRun]]]),
    jobs: new Map([[81, [job('agent'), job('detection'), job('apply_release_plan', 'failure')]]]),
  });
  const priorOutput = process.env.GH_AW_AGENT_OUTPUT;
  const priorWrites = process.env.WAZA_WATCHDOG_WRITES;
  setAgentOutput({ items: [{ type: 'publish_watchdog_report', annotations: '[]' }] });
  for (const value of [undefined, 'TRUE', '1']) {
    if (value === undefined) delete process.env.WAZA_WATCHDOG_WRITES;
    else process.env.WAZA_WATCHDOG_WRITES = value;
    const f = make();
    await publish(f.github, { runId: 901 });
    assert.equal(f.state.created.length, 0, String(value));
  }
  const digestF = make();
  const digest = await buildWatchdogDigest(digestF.github, NOW);
  const current = digest.findings.map(item => item.fingerprint);
  const marker = `<!-- waza-watchdog:v1 workflow=.github/workflows/waza-watchdog.lock.yml run=77 snapshot=${digest.snapshot_sha256} fingerprints=${Buffer.from(JSON.stringify(current)).toString('base64')} -->`;
  const reported = make();
  reported.state.reports.push({ number: 3, user: { login: 'github-actions[bot]' }, body: marker, created_at: iso(1) });
  reported.state.runsById.set(77, { id: 77, path: '.github/workflows/waza-watchdog.lock.yml' });
  process.env.WAZA_WATCHDOG_WRITES = 'true';
  await publish(reported.github, { runId: 902 });
  assert.equal(reported.state.created.length, 0);
  const known = make();
  const knownFingerprints = [...current, 'still-known:extra'];
  const differentHash = require('node:crypto').createHash('sha256')
    .update(knownFingerprints.slice().sort().join('\n')).digest('hex');
  const differentSnapshot = `<!-- waza-watchdog:v1 workflow=.github/workflows/waza-watchdog.lock.yml run=77 snapshot=${differentHash} fingerprints=${Buffer.from(JSON.stringify(knownFingerprints)).toString('base64')} -->`;
  known.state.reports.push({ number: 4, user: { login: 'github-actions[bot]' }, body: differentSnapshot, created_at: iso(1) });
  known.state.runsById.set(77, { id: 77, path: '.github/workflows/waza-watchdog.lock.yml' });
  await publish(known.github, { runId: 903 });
  assert.equal(known.state.created.length, 0, 'known fingerprints do not create again');
  const malformed = make();
  const malformedMarker = marker.replace(/snapshot=[0-9a-f]+/, `snapshot=${'c'.repeat(64)}`);
  malformed.state.reports.push({ number: 5, user: { login: 'github-actions[bot]' }, body: malformedMarker, created_at: iso(1) });
  malformed.state.runsById.set(77, { id: 77, path: '.github/workflows/waza-watchdog.lock.yml' });
  await publish(malformed.github, { runId: 904 });
  assert.equal(malformed.state.created.length, 1, 'snapshot-mismatched marker is not admitted');
  if (priorOutput === undefined) delete process.env.GH_AW_AGENT_OUTPUT;
  else process.env.GH_AW_AGENT_OUTPUT = priorOutput;
  if (priorWrites === undefined) delete process.env.WAZA_WATCHDOG_WRITES;
  else process.env.WAZA_WATCHDOG_WRITES = priorWrites;
});

test('open native blockers mark an issue dependency-blocked; closed, absent or prose blockers still stall', async () => {
  const stale = { updated_at: iso(8 * 24) };
  const f = fakeWatchdog({
    workflows: [],
    issues: [
      issue(1049, ['agent:blocked'], { ...stale, issue_dependencies_summary: { blocked_by: 2, total_blocked_by: 2 } }),
      issue(1167, ['agent:needs-decision'], { ...stale, body: 'Blocked on #1231.' }),
      issue(1300, ['agent:blocked', 'agent:needs-decision'], { ...stale, issue_dependencies_summary: { blocked_by: 0, total_blocked_by: 1 } }),
      issue(1400, ['agent:blocked'], { ...stale, issue_dependencies_summary: undefined }),
      issue(1500, ['agent:blocked'], { updated_at: iso(1), issue_dependencies_summary: { total_blocked_by: 3 } }),
    ],
    blockers: new Map([
      [1049, [{ number: 1050, state: 'open' }, { number: 1051, state: 'closed' }]],
      [1300, [{ number: 1301, state: 'closed' }]],
      [1400, [{ number: 1401, state: 'open' }]],
    ]),
  });
  const reads = [];
  const original = f.github.request;
  f.github.request = async (route, params) => {
    if (route.endsWith('/dependencies/blocked_by')) reads.push(params.issue_number);
    return original(route, params);
  };
  const digest = await buildWatchdogDigest(f.github, NOW);
  assert.deepEqual(reads, [1049, 1300, 1400], 'one blocker read per stale issue with a nonzero or absent summary');
  assert.deepEqual(digest.dependency_blocked, [{ issue: 1049, blocked_by: [1050] }, { issue: 1400, blocked_by: [1401] }]);
  assert.deepEqual(digest.findings.filter(item => item.kind === 'decision-stalled').map(item => item.fingerprint.split(':#')[0]),
    ['stale:agent:blocked', 'stale:agent:needs-decision', 'stale:agent:needs-decision']);
  assert.deepEqual([...new Set(digest.findings.map(item => item.subject.split('/').pop()))], ['1300', '1167']);
  const body = reportBody(digest, [], new Map(), { runId: 1 });
  assert.match(body, /^Dependency-blocked \(open native blockers, not decision-stalled\): \[#1049\]\(https:\/\/github\.com\/microsoft\/waza\/issues\/1049\) \(1 open\), \[#1400\]\(https:\/\/github\.com\/microsoft\/waza\/issues\/1400\) \(1 open\)\.$/m);
  assert(!/#1050|#1401/.test(body), 'blocker numbers stay in the digest, not as report cross-references');

  for (const total of [-1, 1.5, '2']) {
    const malformed = fakeWatchdog({ workflows: [], issues: [issue(1600, ['agent:blocked'],
      { ...stale, issue_dependencies_summary: { total_blocked_by: total } })] });
    await assert.rejects(buildWatchdogDigest(malformed.github, NOW), /Invalid dependency summary for issue #1600/, String(total));
  }
});

test('the newest report stays current: creation or a later run supersedes only older open verified reports', async () => {
  const workflowPath = '.github/workflows/waza-watchdog.lock.yml';
  const marker = (runId, fingerprints) => `<!-- waza-watchdog:v1 workflow=${workflowPath} run=${runId} snapshot=${
    require('node:crypto').createHash('sha256').update(fingerprints.slice().sort().join('\n')).digest('hex')} fingerprints=${
    Buffer.from(JSON.stringify(fingerprints)).toString('base64')} -->`;
  const bot = { login: 'github-actions[bot]' };
  const make = (reports = [
    { number: 10, state: 'open', user: bot, body: marker(77, ['old:fp']), created_at: iso(30) },
    { number: 11, state: 'closed', user: bot, body: marker(78, ['older:fp']), created_at: iso(60) },
    { number: 12, state: 'open', user: { login: 'drive-by' }, body: marker(77, ['old:fp']), created_at: iso(20) },
    { number: 13, state: 'open', user: bot, body: marker(79, ['old:fp']), created_at: iso(40) },
    // Outside the 90-day fingerprint memory, but still an open report.
    { number: 9, state: 'open', user: bot, body: marker(76, ['ancient:fp']), created_at: iso(120 * 24) },
  ]) => {
    const f = fakeWatchdog({
      runs: new Map([[1, [run(82)]]]),
      jobs: new Map([[82, [job('agent'), job('detection'), job('apply_release_plan', 'failure')]]]),
      reports,
      runsById: new Map([[76, { id: 76, path: workflowPath }], [77, { id: 77, path: workflowPath }],
        [78, { id: 78, path: workflowPath }], [79, { id: 79, path: '.github/workflows/other.lock.yml' }]]),
    });
    const order = [];
    for (const name of ['create', 'createComment', 'update']) {
      const write = f.github.rest.issues[name];
      f.github.rest.issues[name] = async input => { order.push(`${name}:${input.issue_number ?? 'new'}`); return write(input); };
    }
    return { ...f, order };
  };
  const priorOutput = process.env.GH_AW_AGENT_OUTPUT;
  const priorWrites = process.env.WAZA_WATCHDOG_WRITES;
  setAgentOutput({ items: [{ type: 'publish_watchdog_report', annotations: '[]' }] });
  try {
    process.env.WAZA_WATCHDOG_WRITES = 'true';
    const enabled = make();
    assert.match(await publish(enabled.github, { runId: 905 }), /Superseded 2 prior report\(s\) with #999\.$/);
    assert.deepEqual(enabled.order, ['create:new', 'createComment:10', 'update:10', 'createComment:9', 'update:9']);
    assert.deepEqual(enabled.state.comments.map(comment => [comment.issue_number, comment.body]),
      [[10, 'Superseded by #999.'], [9, 'Superseded by #999.']]);
    assert.deepEqual(enabled.state.updates[0], { owner: 'microsoft', repo: 'waza', issue_number: 10, state: 'closed', state_reason: 'not_planned' });

    const failing = make();
    failing.github.rest.issues.update = async () => { throw new Error('boom'); };
    await assert.rejects(publish(failing.github, { runId: 906 }), /Report #999 is current, but superseding #10 failed: boom/);
    assert.equal(failing.state.created.length, 1);

    const current = (await buildWatchdogDigest(make().github, NOW)).findings.map(item => item.fingerprint);
    const covered = make([{ number: 14, state: 'open', user: bot, body: marker(77, current), created_at: iso(1) }]);
    await publish(covered.github, { runId: 907 });
    assert.deepEqual(covered.order, [], 'no new report and no older open report, so nothing is written');

    const rerun = make([
      { number: 14, state: 'open', user: bot, body: marker(77, current), created_at: iso(1) },
      { number: 10, state: 'open', user: bot, body: marker(78, ['old:fp']), created_at: iso(30) },
    ]);
    assert.match(await publish(rerun.github, { runId: 909 }), /Superseded 1 prior report\(s\) with #14\.$/);
    assert.deepEqual(rerun.order, ['createComment:10', 'update:10'], 'a run that creates nothing repairs a partial supersede');
    assert.equal(rerun.state.comments[0].body, 'Superseded by #14.');

    process.env.WAZA_WATCHDOG_WRITES = 'TRUE';
    const preview = make();
    await publish(preview.github, { runId: 908 });
    assert.deepEqual(preview.order, [], 'preview closes nothing');
  } finally {
    if (priorOutput === undefined) delete process.env.GH_AW_AGENT_OUTPUT;
    else process.env.GH_AW_AGENT_OUTPUT = priorOutput;
    if (priorWrites === undefined) delete process.env.WAZA_WATCHDOG_WRITES;
    else process.env.WAZA_WATCHDOG_WRITES = priorWrites;
  }
});

test('compiled watchdog lock keeps the agent read-only, custom publisher scoped, and digest before agent', () => {
  const lock = fs.readFileSync(path.join(__dirname, '..', 'workflows', 'waza-watchdog.lock.yml'), 'utf8').replace(/\r\n/g, '\n');
  assert(!/create_issue|add_comment|close_issue|add_labels/.test(lock));
  const agent = lock.slice(lock.indexOf('\n  agent:'), lock.indexOf('\n  conclusion:'));
  assert(!/\n\s{6}issues:\s*write/.test(agent));
  assert(agent.indexOf('Build Waza machine watchdog digest') < agent.indexOf('Install GitHub Copilot CLI'));
  const publisher = lock.slice(lock.indexOf('\n  publish_watchdog_report:'));
  assert.match(publisher, /\n {6}actions: read/);
  assert.match(publisher, /\n {6}contents: read/);
  assert.match(publisher, /\n {6}issues: write/);
  assert.match(publisher, /\n {6}pull-requests: read/);
  assert.match(publisher, /GH_AW_AGENT_OUTPUT: \$\{\{ runner\.temp \}\}\/gh-aw\/safe-jobs\/agent_output\.json/);
  assert.match(publisher, /name: publish_watchdog_report/);
  const planner = fs.readFileSync(path.join(__dirname, '..', 'workflows', 'waza-planner.lock.yml'), 'utf8').replace(/\r\n/g, '\n');
  assert.match(planner, /\r?\n  apply_release_plan:\r?\n\s+name: apply_release_plan/);
});

test('compiled watchdog publisher executes the safe-job contract with exact issue call counts', async () => {
  const compiled = compiledPublisher('publish_watchdog_report');
  assert.deepEqual(compiled.permissions, {
    actions: 'read',
    contents: 'read',
    issues: 'write',
    'pull-requests': 'read',
  });
  const plannerRun = run(999);
  const make = () => fakeWatchdog({
    runs: new Map([[1, [plannerRun]]]),
    jobs: new Map([[999, [job('agent'), job('detection'), job('apply_release_plan', 'failure')]]]),
  });
  const priorOutput = process.env.GH_AW_AGENT_OUTPUT;
  const priorWrites = process.env.WAZA_WATCHDOG_WRITES;
  setAgentOutput({ items: [{ type: 'publish_watchdog_report', annotations: '[]' }] });
  const core = () => ({
    summaries: [],
    summary: {
      addRaw(value) { this.value = value; return this; },
      async write() { return undefined; },
    },
  });
  delete process.env.WAZA_WATCHDOG_WRITES;
  const dry = make();
  await compiled.run(dry.github, { runId: 1001 }, core());
  assert.equal(dry.state.created.length, 0);
  process.env.WAZA_WATCHDOG_WRITES = 'true';
  const enabled = make();
  await compiled.run(enabled.github, { runId: 1002 }, core());
  assert.equal(enabled.state.created.length, 1);
  if (priorOutput === undefined) delete process.env.GH_AW_AGENT_OUTPUT;
  else process.env.GH_AW_AGENT_OUTPUT = priorOutput;
  if (priorWrites === undefined) delete process.env.WAZA_WATCHDOG_WRITES;
  else process.env.WAZA_WATCHDOG_WRITES = priorWrites;
});

test('new fingerprints take cap slots ahead of already reported ones', async () => {
  const stale = Array.from({ length: 21 }, (_, index) =>
    issue(600 + index, ['agent:blocked'], { updated_at: iso(8 * 24) }));
  const f = fakeWatchdog({ workflows: [], issues: stale });
  const all = await buildWatchdogDigest(f.github, NOW);
  assert.equal(all.findings.length, 20);
  assert.equal(all.truncation['decision-stalled'], 1);
  const reported = new Set(all.findings.map(item => item.fingerprint));
  const again = await buildWatchdogDigest(fakeWatchdog({ workflows: [], issues: stale }).github, NOW,
    createRequestBudget(), reported);
  const fresh = again.findings.filter(item => !reported.has(item.fingerprint));
  assert.equal(fresh.length, 1, 'the 21st incident is surfaced instead of being hidden by the cap');
  assert.notEqual(again.snapshot_sha256, all.snapshot_sha256);
});

test('a different blocking review on the same head gets its own fingerprint', async () => {
  const candidate = pull(405, 'squad/rework-again', { created_at: iso(30 * 24) });
  candidate.head.sha = '405'.padStart(40, '0');
  const digestFor = async reviewId => {
    const f = fakeWatchdog({
      workflows: [], issues: [{ ...candidate, pull_request: {} }], pulls: [candidate],
      reviews: new Map([[405, [{ id: reviewId, user: { login: 'reviewer' }, state: 'CHANGES_REQUESTED', commit_id: candidate.head.sha, submitted_at: iso(8 * 24) }]]]),
    });
    return (await buildWatchdogDigest(f.github, NOW)).findings.find(item => item.kind === 'pr-changes-requested-idle').fingerprint;
  };
  assert.notEqual(await digestFor(10), await digestFor(11));
});

test('agent notes cannot autolink issues, users or commits, and digests carry no run prose', async () => {
  assert.equal(sanitizeText('Linux shard imbalance is 1.99 and windows-latest p50 is 29.75 minutes.'),
    'Linux shard imbalance is 1.99 and windows-latest p50 is 29.75 minutes.', 'decimal measurements survive');
  assert.equal(sanitizeText('see evil.example.com/path, sub.evil.io:8080 and 10.0.0.1:22/x now'), 'see and now');
  assert.equal(sanitizeText('see www.123.3com/path now'), 'see now', 'digit-led hosts are still stripped');
  assert.equal(sanitizeText('publish v0.30.0 at 1.27.4; ratio 1.6x for run 49347845683'), 'publish v0.30.0 at 1.27.4; ratio 1.6x for run 49347845683', 'versions, ratios and run IDs survive');
  assert.equal(sanitizeText('sha deadbeef1 and 1234567abc'), 'sha (sha) and (sha)');
  assert.equal(tableCell('x \\| y'), 'x \\\\\\| y', 'backslash before a pipe cannot unescape it');
  assert.equal(sanitizeText('At 29.75, then 1.5.'), 'At 29.75, then 1.5.', 'decimals before punctuation survive');
  assert.equal(sanitizeText('a 127.1/status 29.75/min b'), 'a b', 'decimal-led paths are stripped');
  assert.equal(sanitizeText('a 29.75/(www.example.com) b'), 'a b', 'host after a decimal slash is stripped');
  const text = sanitizeText('See #906, GH-12, owner@x, `code` and deadbeefcafe1234 now');
  assert(!/#\d|GH-\d|@|`|deadbeefcafe1234/.test(text), text);
  const scheduled = run(30, { event: 'schedule', created_at: iso(10), display_title: 'UNTRUSTED title',
    head_commit: { message: 'UNTRUSTED commit' } });
  const f = fakeWatchdog({ runs: new Map([[1, [scheduled]]]), jobs: new Map([[30, [job('agent'), job('detection'),
    job('apply_release_plan')]]]) });
  const digest = await buildWatchdogDigest(f.github, NOW);
  assert.deepEqual(Object.keys(digest.latest_schedule['.github/workflows/waza-planner.lock.yml']).sort(), ['conclusion', 'created_at', 'id']);
  assert(!JSON.stringify(digest).includes('UNTRUSTED'));
});

test('open issue inventory spanning pages must read identically twice', async () => {
  const many = Array.from({ length: 120 }, (_, index) => issue(700 + index));
  const f = fakeWatchdog({ workflows: [] });
  let reads = 0;
  const original = f.github.request;
  f.github.request = async (route, params) => {
    if (route === 'GET /repos/{owner}/{repo}/issues' && params.labels === undefined) {
      if (params.page === 1) reads += 1;
      const list = reads > 1 ? many.slice(1) : many;
      return { data: list.slice((params.page - 1) * 100, params.page * 100) };
    }
    return original(route, params);
  };
  await assert.rejects(buildWatchdogDigest(f.github, NOW), /changed during pagination/);
  assert.equal(reads, 2);
});
test('every outstanding stale change request is fingerprinted and comments do not clear one', async () => {
  const candidate = pull(406, 'squad/two-reviewers', { created_at: iso(30 * 24) });
  candidate.head.sha = '406'.padStart(40, '0');
  const f = fakeWatchdog({
    workflows: [], issues: [{ ...candidate, pull_request: {} }], pulls: [candidate],
    reviews: new Map([[406, [
      { id: 20, user: { login: 'alice' }, state: 'CHANGES_REQUESTED', commit_id: candidate.head.sha, submitted_at: iso(9 * 24) },
      { id: 21, user: { login: 'bob' }, state: 'CHANGES_REQUESTED', commit_id: candidate.head.sha, submitted_at: iso(8 * 24) },
      { id: 22, user: { login: 'alice' }, state: 'COMMENTED', submitted_at: iso(1) },
    ]]]),
  });
  const ids = (await buildWatchdogDigest(f.github, NOW)).findings
    .filter(item => item.kind === 'pr-changes-requested-idle').map(item => item.fingerprint.split(':')[3]);
  assert.deepEqual(ids.sort(), ['20', '21']);
});

test('a prior report whose run was deleted is skipped, while other API errors still fail closed', async () => {
  const fingerprints = Buffer.from(JSON.stringify(['a'])).toString('base64');
  const snapshot = require('node:crypto').createHash('sha256').update('a').digest('hex');
  const report = { number: 1, user: { login: 'github-actions[bot]' }, created_at: iso(1),
    body: `<!-- waza-watchdog:v1 workflow=.github/workflows/waza-watchdog.lock.yml run=77 snapshot=${snapshot} fingerprints=${fingerprints} -->` };
  for (const [status, outcome] of [[404, 'skip'], [500, 'throw']]) {
    const f = fakeWatchdog({ reports: [report] });
    const original = f.github.request;
    f.github.request = async (route, params) => {
      if (route.endsWith('/actions/runs/{run_id}')) throw Object.assign(new Error('run'), { status });
      return original(route, params);
    };
    const result = priorReports(f.github, createRequestBudget(), 'watchdog', '.github/workflows/waza-watchdog.lock.yml', NOW);
    if (outcome === 'skip') assert.deepEqual(await result, []);
    else await assert.rejects(result, /run/);
  }
});

test('a label change between paginated reads fails closed', async () => {
  const many = Array.from({ length: 120 }, (_, index) => issue(800 + index, ['agent:blocked'], { updated_at: iso(8 * 24) }));
  const f = fakeWatchdog({ workflows: [] });
  let reads = 0;
  const original = f.github.request;
  f.github.request = async (route, params) => {
    if (route === 'GET /repos/{owner}/{repo}/issues' && params.labels === undefined) {
      if (params.page === 1) reads += 1;
      const list = reads > 1 ? [{ ...many[0], labels: [] }, ...many.slice(1)] : many;
      return { data: list.slice((params.page - 1) * 100, params.page * 100) };
    }
    return original(route, params);
  };
  await assert.rejects(buildWatchdogDigest(f.github, NOW), /changed during pagination/);
});
test('a pending or failing commit status keeps a check-green PR out of pr-unreviewed', async () => {
  const candidate = pull(407, 'squad/status-pending', { created_at: iso(80) });
  candidate.head.sha = '407'.padStart(40, '0');
  const kindsFor = async state => {
    const f = fakeWatchdog({
      workflows: [], issues: [{ ...candidate, pull_request: {} }], pulls: [candidate],
      checks: new Map([[candidate.head.sha, [{ status: 'completed', conclusion: 'success' }]]]),
      statuses: new Map([[candidate.head.sha, state ? [{ state, context: 'external' }] : []]]),
    });
    return (await buildWatchdogDigest(f.github, NOW)).findings.map(item => item.kind);
  };
  assert.deepEqual(await kindsFor('pending'), []);
  assert.deepEqual(await kindsFor('failure'), []);
  assert.deepEqual(await kindsFor('success'), ['pr-unreviewed']);
  assert.deepEqual(await kindsFor(null), ['pr-unreviewed']);
});
test('PRs closed after the inventory read and fork heads neither stall nor hold upstream branches', async () => {
  const closed = pull(405, 'squad/closed-late', { created_at: iso(96), state: 'closed' });
  closed.head.sha = '405'.padStart(40, '0');
  const fork = pull(406, 'squad/idle', { created_at: iso(10) });
  fork.head.repo = { full_name: 'contributor/waza' };
  const forkRegistry = pull(407, 'release/v9.8.7', { created_at: iso(30) });
  forkRegistry.head.repo = { full_name: 'contributor/waza' };
  const f = fakeWatchdog({
    workflows: [],
    issues: [closed, fork, forkRegistry].map(item => ({ ...item, pull_request: {} })),
    pulls: [closed, fork, forkRegistry],
    checks: new Map([[closed.head.sha, [{ status: 'completed', conclusion: 'success' }]]]),
    branches: [{ name: 'squad/idle', target: { oid: 'a'.repeat(40), committedDate: iso(96) } }],
  });
  const digest = await buildWatchdogDigest(f.github, NOW);
  assert.deepEqual(digest.findings.map(item => item.kind), ['branch-idle'], 'only the upstream branch is reported');
});

test('a check-green PR reads its check runs once before its commit statuses', async () => {
  const candidate = pull(408, 'squad/green', { created_at: iso(80) });
  candidate.head.sha = '408'.padStart(40, '0');
  const f = fakeWatchdog({
    workflows: [],
    issues: [{ ...candidate, pull_request: {} }],
    pulls: [candidate],
    checks: new Map([[candidate.head.sha, [{ status: 'completed', conclusion: 'success' }]]]),
  });
  const routes = [];
  const original = f.github.request;
  f.github.request = async (route, params) => { routes.push(route); return original(route, params); };
  const digest = await buildWatchdogDigest(f.github, NOW);
  assert.deepEqual(digest.findings.map(item => item.kind), ['pr-unreviewed']);
  assert.equal(routes.filter(route => route.includes('/check-runs')).length, 1);
  assert.equal(routes.filter(route => route.endsWith('/status')).length, 1);
});

test('issue creation is charged to the request budget and fails closed when it is exhausted', async () => {
  const { publishIssue: publishWithBudget } = require('./waza-automation-report.cjs');
  const created = [];
  const github = { rest: { issues: { create: async input => { created.push(input); } } } };
  const budget = createRequestBudget(1);
  budget.consume('last read');
  await assert.rejects(publishWithBudget(github, { budget, enabled: true, title: 't', body: 'b', labels: [] }), /budget exceeded/);
  assert.equal(created.length, 0);
  const room = createRequestBudget(1);
  await publishWithBudget(github, { budget: room, enabled: true, title: 't', body: 'b', labels: [] });
  assert.equal(created.length, 1);
  assert.equal(room.used, 1);
});

test('character references cannot smuggle mentions, references or hosts into notes', () => {
  for (const hostile of ['&#x40;octocat', '&commat;octocat', '&#x23;1', '&num;1', 'www&#x2e;evil&#x2e;com']) {
    const clean = sanitizeText(hostile);
    assert(!clean.includes('&'), clean);
    assert(!/@|#\d/.test(clean), clean);
  }
  assert.equal(sanitizeText('build & test'), 'build and test');
});

test('workflow-level rows name their workflow in the subject column', () => {
  const findings = [{ kind: 'schedule-missed', fingerprint: 'schedule:.github/workflows/go-fan.lock.yml:none:0',
    subject: 'https://github.com/microsoft/waza/actions/workflows', evidence: 'https://github.com/microsoft/waza/actions/workflows',
    age_hours: 100, workflow: '.github/workflows/go-fan.lock.yml', last_run_id: null, new: true },
  { kind: 'branch-idle', fingerprint: 'branch:x', subject: 'https://github.com/microsoft/waza/tree/x',
    evidence: 'https://github.com/microsoft/waza/commits/x', age_hours: 50, new: true }];
  const body = reportBody({ snapshot: 'x', snapshot_sha256: 'y', truncation: {}, old_branches: 0, idle_copilot_branches: 0 },
    findings, new Map(), { runId: 1 }).replace(/<!--.*-->/, '');
  assert.match(body, /\| schedule-missed \| \[`\.github\/workflows\/go-fan\.lock\.yml`\]\(/);
  assert.match(body, /\| branch-idle \| \[subject\]\(/);
});

test('schedule parsing keeps entries across comments and skips timezone schedules', () => {
  assert.deepEqual(scheduleFromYaml('on:\n  schedule:\n    - cron: "0 7 * * MON"\n    # Daily check\n\n    - cron: "0 7 * * *"\n  workflow_dispatch:\n'),
    ['0 7 * * MON', '0 7 * * *']);
  assert.equal(scheduleFromYaml('on:\n  schedule:\n    - cron: "0 7 * * MON"\n      timezone: "America/New_York"\n    - cron: "0 7 * * *"\n'), null);
  assert.equal(scheduleFromYaml('on:\n  workflow_dispatch:\n'), null);
});

test('every non-terminal run status can stall, and non-terminal runs are not job-classified', () => {
  const wf = { path: '.github/workflows/waza-planner.lock.yml' };
  for (const status of ['queued', 'pending', 'waiting', 'requested', 'in_progress']) {
    const run = { id: 9, run_attempt: 1, status, conclusion: null, created_at: iso(4), run_started_at: iso(4) };
    assert.deepEqual(effectFindings(wf, run, [], NOW).map(item => item.kind), ['run-stalled'], status);
    const fresh = { ...run, created_at: iso(1), run_started_at: iso(1) };
    assert.deepEqual(effectFindings(wf, fresh, [{ name: 'agent', conclusion: 'failure' }], NOW), [], status);
  }
});

test('glued schemes, www hosts and link reference definitions cannot survive sanitizing', () => {
  for (const hostile of ['see _https://1.2.3.4 now', 'x _www.1.2.3 y', '1https://10.0.0.1 z', '[r]: //10.0.0.1']) {
    const clean = sanitizeText(hostile);
    assert(!/https?:|www\.|\/\/|\[|\]/i.test(clean), clean);
  }
  assert.equal(sanitizeText('see [r] for details'), 'see (r) for details');
});

test('schedule entries may sit at the schedule key indentation', () => {
  assert.deepEqual(scheduleFromYaml('on:\n  schedule:\n  - cron: "0 7 * * MON"\n  workflow_dispatch:\n'), ['0 7 * * MON']);
});

test('a short page with a next link is followed, not treated as the end', async () => {
  const pages = { 1: { data: [1], headers: { link: '<https://api.github.com/x?page=2>; rel="next"' } }, 2: { data: [2], headers: {} } };
  const github = { request: async (_route, params) => pages[params.page] };
  assert.deepEqual(await paginateWithCap(github, createRequestBudget(), 'route', {}, 10), [1, 2]);
});

test('a SHA placeholder cannot rebuild an inline link or link reference definition', () => {
  for (const hostile of ['See deadbee(/attacker/phish) for the stalled run.', 'deadbee: /attacker/phish "Open run"']) {
    const clean = sanitizeText(hostile);
    assert(!/[\[\]]/.test(clean), clean);
  }
});

test('more than 100 if-skipped comment runs neither exhaust the cap nor cost job reads', async () => {
  const decide = workflow(7, 'waza-decide.yml');
  decide.path = '.github/workflows/waza-decide.yml';
  const runs = Array.from({ length: 150 }, (_, index) => ({ id: 5000 + index, run_attempt: 1, event: 'issue_comment',
    status: 'completed', conclusion: 'skipped', created_at: iso(2), updated_at: iso(2) }));
  const f = fakeWatchdog({ workflows: [decide], source: 'on:\n  issue_comment:\n', runs: new Map([[7, runs]]) });
  const digest = await buildWatchdogDigest(f.github, NOW);
  assert.deepEqual(digest.findings, []);
  assert(f.state.requests < 20, String(f.state.requests));
});

test('quoted and flow-style schedule keys are understood', () => {
  assert.equal(scheduleFromYaml('on:\n  schedule:\n    - cron: "0 6 * * *"\n      "timezone": "America/New_York"\n'), null);
  assert.equal(scheduleFromYaml('on:\n  schedule:\n    - {cron: "0 6 * * *", timezone: "America/New_York"}\n'), null);
  assert.deepEqual(scheduleFromYaml('on:\n  schedule:\n    - {cron: "0 6 * * *"}\n'), ['0 6 * * *']);
});

test('only a live review of the current head clears pr-unreviewed', async () => {
  const candidate = pull(409, 'squad/rereview', { created_at: iso(80) });
  candidate.head.sha = '409'.padStart(40, '0');
  const reviewsFor = list => fakeWatchdog({
    workflows: [],
    issues: [{ ...candidate, pull_request: {} }],
    pulls: [candidate],
    checks: new Map([[candidate.head.sha, [{ status: 'completed', conclusion: 'success' }]]]),
    reviews: new Map([[409, list]]),
  });
  const human = { login: 'reviewer' };
  const dismissed = await buildWatchdogDigest(reviewsFor([{ id: 1, user: human, state: 'DISMISSED', commit_id: candidate.head.sha, submitted_at: iso(10) }]).github, NOW);
  const stale = await buildWatchdogDigest(reviewsFor([{ id: 2, user: human, state: 'APPROVED', commit_id: 'b'.repeat(40), submitted_at: iso(10) }]).github, NOW);
  const current = await buildWatchdogDigest(reviewsFor([{ id: 3, user: human, state: 'APPROVED', commit_id: candidate.head.sha, submitted_at: iso(10) }]).github, NOW);
  assert.deepEqual(dismissed.findings.map(item => item.kind), ['pr-unreviewed']);
  assert.deepEqual(stale.findings.map(item => item.kind), ['pr-unreviewed']);
  assert.deepEqual(current.findings, []);
});

test('registry rows show the observed CI state without agent commentary', () => {
  const row = state => reportBody({ snapshot: 'x', snapshot_sha256: 'y', truncation: {}, old_branches: 0, idle_copilot_branches: 0 },
    [{ kind: 'registry-pr-stalled', fingerprint: `registry-pr:#1:${'a'.repeat(40)}:${state}`, subject: 'https://github.com/microsoft/waza/pull/1',
      evidence: 'https://github.com/microsoft/waza/pull/1/checks', age_hours: 30, ci_state: state, new: true }], new Map(), { runId: 1 });
  assert.match(row('failing'), /\| registry-pr-stalled \(CI failing\) \|/);
  assert.match(row('passing'), /\| registry-pr-stalled \(CI passing\) \|/);
});

test('quoted cron lists keep their commas and comments are not keys', () => {
  assert.deepEqual(scheduleFromYaml('on:\n  schedule:\n    - cron: "0 9,17 * * 1-5"\n    - cron: \'0 7 * * MON,WED,FRI\'\n'), ['0 9,17 * * 1-5', '0 7 * * MON,WED,FRI']);
  assert.deepEqual(scheduleFromYaml('on:\n  schedule:\n    - cron: "0 7 * * 1-5" # timezone: UTC\n'), ['0 7 * * 1-5']);
  assert.deepEqual(scheduleFromYaml('on:\n  schedule:\n    - cron: 0 9,17 * * 1-5 # twice\n'), ['0 9,17 * * 1-5'], 'plain scalar list');
  assert.equal(maxCronGap(scheduleFromYaml('on:\n  schedule:\n    - cron: "0 7 * * MON,WED,FRI"\n')), 72);
});

test('a behind or conflicted green PR is not reported as waiting only on review', async () => {
  for (const mergeable_state of ['behind', 'dirty', 'unknown', 'blocked']) {
    const candidate = pull(410, 'squad/behind', { created_at: iso(80), mergeable_state });
    candidate.head.sha = '410'.padStart(40, '0');
    const f = fakeWatchdog({
      workflows: [],
      issues: [{ ...candidate, pull_request: {} }],
      pulls: [candidate],
      checks: new Map([[candidate.head.sha, [{ status: 'completed', conclusion: 'success' }]]]),
    });
    const kinds = (await buildWatchdogDigest(f.github, NOW)).findings.map(item => item.kind);
    assert.deepEqual(kinds, mergeable_state === 'blocked' ? ['pr-unreviewed'] : [], mergeable_state);
  }
});

test('a push after a change request hands the PR back to the reviewer', async () => {
  const candidate = pull(411, 'squad/fixed', { created_at: iso(10 * 24) });
  candidate.head.sha = '411'.padStart(40, '0');
  const digestFor = commit_id => buildWatchdogDigest(fakeWatchdog({
    workflows: [],
    issues: [{ ...candidate, pull_request: {} }],
    pulls: [candidate],
    checks: new Map([[candidate.head.sha, [{ status: 'completed', conclusion: 'failure' }]]]),
    reviews: new Map([[411, [{ id: 11, user: { login: 'reviewer' }, state: 'CHANGES_REQUESTED', commit_id, submitted_at: iso(8 * 24) }]]]),
  }).github, NOW);
  assert.deepEqual((await digestFor('c'.repeat(40))).findings, [], 'pushed since the request');
  assert.deepEqual((await digestFor(candidate.head.sha)).findings.map(item => item.kind), ['pr-changes-requested-idle']);
});

test('a head with more than 100 check runs is still evaluated', async () => {
  const candidate = pull(412, 'squad/many-checks', { created_at: iso(80) });
  candidate.head.sha = '412'.padStart(40, '0');
  const f = fakeWatchdog({
    workflows: [],
    issues: [{ ...candidate, pull_request: {} }],
    pulls: [candidate],
    checks: new Map([[candidate.head.sha, Array.from({ length: 150 }, () => ({ status: 'completed', conclusion: 'success' }))]]),
  });
  assert.deepEqual((await buildWatchdogDigest(f.github, NOW)).findings.map(item => item.kind), ['pr-unreviewed']);
});

test('inline and quoted schedule keys are read', () => {
  assert.deepEqual(scheduleFromYaml('on:\n  schedule: [{cron: "0 7 * * MON"}, {cron: \'0 9,17 * * *\'}]\n'), ['0 7 * * MON', '0 9,17 * * *']);
  assert.deepEqual(scheduleFromYaml('on:\n  "schedule":\n    - cron: "0 7 * * MON"\n'), ['0 7 * * MON']);
  assert.equal(scheduleFromYaml('on:\n  schedule: [{cron: "0 7 * * MON", timezone: "UTC"}]\n'), null);
});

test('a stale check is failing, not pending', async () => {
  const github = { request: async route => route.includes('/check-runs') ?
    { data: { check_runs: [{ name: 'Lint', status: 'completed', conclusion: 'stale' }] } } : { data: { statuses: [] } } };
  assert.equal(await combinedCIState(github, createRequestBudget(), 'a'.repeat(40)), 'failing');
});

test('a green PR missing a required check is not waiting only on review', async () => {
  const candidate = pull(413, 'squad/missing-required', { created_at: iso(120) });
  candidate.head.sha = '413'.padStart(40, '0');
  const rules = [{ type: 'required_status_checks', parameters: { required_status_checks: [{ context: 'Lint' }, { context: 'license/cla' }] } }];
  const digestFor = checks => buildWatchdogDigest(fakeWatchdog({
    workflows: [], issues: [{ ...candidate, pull_request: {} }], pulls: [candidate], rules,
    checks: new Map([[candidate.head.sha, checks]]),
  }).github, NOW);
  const cla = { name: 'license/cla', status: 'completed', conclusion: 'success' };
  assert.deepEqual((await digestFor([cla])).findings, [], 'Lint is absent');
  assert.deepEqual((await digestFor([cla, { ...cla, name: 'Lint' }])).findings.map(item => item.kind), ['pr-unreviewed']);
});

test('more than 100 reviews do not stop the digest', async () => {
  const candidate = pull(414, 'squad/long-review', { created_at: iso(120) });
  candidate.head.sha = '414'.padStart(40, '0');
  const reviews = Array.from({ length: 150 }, (_, index) => ({ id: index + 1, user: { login: 'reviewer' }, state: 'COMMENTED', commit_id: 'd'.repeat(40), submitted_at: iso(100) }));
  const f = fakeWatchdog({ workflows: [], issues: [{ ...candidate, pull_request: {} }], pulls: [candidate],
    checks: new Map([[candidate.head.sha, [{ name: 'x', status: 'completed', conclusion: 'success' }]]]), reviews: new Map([[414, reviews]]) });
  assert.deepEqual((await buildWatchdogDigest(f.github, NOW)).findings.map(item => item.kind), ['pr-unreviewed']);
});

test('wrapped flow schedules are read and app-restricted required checks need that app', async () => {
  assert.deepEqual(scheduleFromYaml('on:\n  schedule: [\n    {cron: "41 7 * * 1-5"}\n  ]\n'), ['41 7 * * 1-5']);
  const candidate = pull(415, 'squad/app-check', { created_at: iso(120) });
  candidate.head.sha = '415'.padStart(40, '0');
  const rules = [{ type: 'required_status_checks', parameters: { required_status_checks: [{ context: 'completeness / PR completeness', integration_id: 15368 }] } }];
  const digestFor = appId => buildWatchdogDigest(fakeWatchdog({ workflows: [], issues: [{ ...candidate, pull_request: {} }], pulls: [candidate], rules,
    checks: new Map([[candidate.head.sha, [{ name: 'completeness / PR completeness', app: { id: appId }, status: 'completed', conclusion: 'success' }]]]) }).github, NOW);
  assert.deepEqual((await digestFor(95686)).findings, [], 'another app cannot satisfy the rule');
  assert.deepEqual((await digestFor(15368)).findings.map(item => item.kind), ['pr-unreviewed']);
});
