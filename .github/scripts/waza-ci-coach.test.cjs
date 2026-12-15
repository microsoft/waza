'use strict';

const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const test = require('node:test');
const {
  buildCiCoachDigest,
  isoWeek,
  measureRun,
  publish,
  renderDigest,
  shardGroups,
} = require('./waza-ci-coach.cjs');

// Publishers read the real clock, so fixtures are anchored to the current minute rather than a fixed date.
const NOW = new Date(Math.floor(Date.now() / 60000) * 60000);
const agentOutputPath = path.join(__dirname, `.waza-ci-coach-agent-output-${process.pid}.json`);
const setAgentOutput = value => {
  fs.writeFileSync(agentOutputPath, JSON.stringify(value));
  process.env.GH_AW_AGENT_OUTPUT = agentOutputPath;
};
test.after(() => fs.rmSync(agentOutputPath, { force: true }));
const minute = 60 * 1000;
const timestamp = (minutesAgo, base = NOW) => new Date(base.getTime() - minutesAgo * minute).toISOString();
const sha = id => String(id).padStart(40, 'a');

function fakeCoach({ runs = [], jobs = new Map(), reports = [], runPath = '.github/workflows/waza-ci-coach.lock.yml' } = {}) {
  const state = { runs, jobs, reports, created: [], requests: 0 };
  const github = {
    request: async (route, params) => {
      state.requests += 1;
      if (route.includes('/actions/workflows/') && route.endsWith('/runs')) {
        return { data: { workflow_runs: params.page === 1 ? runs : [] } };
      }
      if (route.includes('/attempts/') && route.endsWith('/jobs')) {
        return { data: { jobs: params.page === 1 ? (jobs.get(params.run_id) ?? []) : [] } };
      }
      if (route.endsWith('/issues')) return { data: params.page === 1 ? reports : [] };
      if (route.endsWith('/actions/runs/{run_id}')) return {
        data: { id: params.run_id, path: runPath, conclusion: 'success' },
      };
      throw new Error(`Unhandled ${route}`);
    },
    rest: {
      issues: {
        create: async input => {
          state.created.push(input);
          return { data: { number: 777 } };
        },
      },
    },
  };
  return { github, state };
}

function coachRun(id, extra = {}) {
  return {
    id, name: 'Go Build and Test', status: 'completed', conclusion: 'success',
    event: 'push', head_branch: 'main', head_sha: sha(id), run_attempt: 1,
    created_at: timestamp(id * 60 + 3), run_started_at: timestamp(id * 60),
    updated_at: timestamp(id * 60 - 30), ...extra,
  };
}

function coachJobs(id, shard0 = 10, shard1 = 20) {
  const start = timestamp(id * 60 - 2);
  const finish = minutes => new Date(Date.parse(start) + minutes * minute).toISOString();
  return [
    { name: 'Linux shard 0', conclusion: 'success', started_at: start, completed_at: finish(shard0) },
    { name: 'Linux shard 1', conclusion: 'success', started_at: start, completed_at: finish(shard1) },
    { name: 'Lint', conclusion: 'success', started_at: start, completed_at: finish(5) },
  ];
}

function compiledPublisher(name) {
  const lock = fs.readFileSync(path.join(__dirname, '..', 'workflows', 'waza-ci-coach.lock.yml'), 'utf8').replace(/\r\n/g, '\n');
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

test('successful exact-attempt main push runs produce bounded timing evidence and count only failures/reruns', async () => {
  const runs = Array.from({ length: 6 }, (_, index) => coachRun(index + 1));
  runs.push(coachRun(7, { conclusion: 'failure' }));
  runs.push(coachRun(8, { event: 'pull_request', head_branch: 'feature/x', conclusion: 'failure' }));
  runs[4].run_attempt = 2;
  const jobs = new Map(runs.slice(0, 6).map(run => [run.id, coachJobs(run.id, 10, run.id === 1 ? 20 : 12)]));
  const f = fakeCoach({ runs, jobs });
  const digest = await buildCiCoachDigest(f.github, NOW);
  assert.equal(digest.sample_runs, 5, 'a rerun attempt is counted but not used as a complete timing sample');
  assert.equal(digest.insufficient, false);
  assert.equal(digest.failed_runs, 1);
  assert.equal(digest.rerun_count, 1);
  assert.equal(digest.wall_minutes.p50, 14);
  assert.equal(digest.queue_minutes.p50, 3);
  assert.equal(digest.runner_minutes.p50, 27);
  assert.equal(digest.refresh_evidence.run_id, 1);
  assert.equal(digest.refresh_evidence.attempt, 1);
  assert.equal(digest.longest_median_job.name, 'Linux shard 1');
  assert.equal(digest.longest_median_job.p50, 12);
  assert.match(digest.refresh_evidence.evidence, /actions\/runs\/1\/attempts\/1/);
  assert(!JSON.stringify(digest).includes('dollars'));
});

test('run measurement uses successful jobs, exact attempt, wall, queue and runner minutes', () => {
  const run = coachRun(9);
  const jobs = coachJobs(9);
  jobs.push({ name: 'Failed setup', conclusion: 'failure', started_at: timestamp(200), completed_at: timestamp(1) });
  const measured = measureRun(run, jobs);
  assert.equal(measured.wall_minutes, 22);
  assert.equal(measured.queue_minutes, 3);
  const delayed = measureRun({ ...run, created_at: '2026-01-05T10:00:00Z', run_started_at: '2026-01-05T10:05:00Z' }, [
    { name: 'Lint', conclusion: 'success', started_at: '2026-01-05T10:05:00Z', completed_at: '2026-01-05T10:15:00Z' }]);
  assert.equal(delayed.queue_minutes, 5, 'queue is run creation to run start');
  assert.throws(() => measureRun({ ...run, created_at: '2026-01-05T10:06:00Z', run_started_at: '2026-01-05T10:05:00Z' },
    jobs), /incomplete job timing/);
  assert.throws(() => measureRun({ ...run, created_at: null }, jobs), /incomplete job timing/);
  assert.equal(measured.runner_minutes, 35);
  assert.equal(measured.attempt, 1);
  assert.throws(() => measureRun(run, [{ name: 'missing timing', conclusion: 'success' }]), /incomplete job timing/);
  assert.throws(() => measureRun(run, [
    ...coachJobs(9),
    { name: 'also missing timing', conclusion: 'success', started_at: timestamp(2), completed_at: null },
  ]), /also missing timing/);
});

test('hostile job names are removed from digest and rendered Markdown', async () => {
  const runs = Array.from({ length: 5 }, (_, index) => coachRun(index + 1));
  const jobs = new Map(runs.map(run => {
    const items = coachJobs(run.id);
    items[0].name = 'Linux \u202Ewww.example.com shard 0';
    return [run.id, items];
  }));
  const digest = await buildCiCoachDigest(fakeCoach({ runs, jobs }).github, NOW);
  const rendered = renderDigest(digest, ['@[owner](https://bad.invalid) safe']);
  assert(!JSON.stringify(digest).includes('example.com'));
  assert(!JSON.stringify(digest).includes('\u202E'));
  assert(!rendered.includes('example.com'));
  assert(!rendered.includes('\u202E'));
  assert.match(rendered, /Longest median job:/);
});

test('shard imbalance threshold is 1.5 and cites evidence without diagnosing failures', () => {
  const runs = (count, a, b) => [...Array(count)].map(() => ({ jobs: [{ name: 'Native shard 0', minutes: a }, { name: 'Native shard 1', minutes: b }] }));
  const low = shardGroups(runs(5, 10, 14.9))[0];
  const high = shardGroups(runs(5, 10, 15))[0];
  const single = shardGroups([...runs(1, 10, 20), ...[...Array(4)].map(() => ({ jobs: [{ name: 'Lint', minutes: 5 }] }))])[0];
  assert.equal(single.imbalance, 2);
  assert.equal(single.comparable_runs, 1);
  assert.equal(single.flagged, false, 'one comparable run cannot flag a group');
  assert.equal(low.flagged, false);
  assert.equal(low.imbalance, 1.49);
  assert.equal(high.flagged, true);
  assert.equal(high.imbalance, 1.5);
  const exact = shardGroups(runs(5, 604 / 60, 906 / 60))[0];
  assert.equal(exact.flagged, true, '604s vs 906s is exactly 1.5 before rounding');
  const floatExact = shardGroups([...Array(5)].map(() => ({ jobs: [
    { name: 'Native shard 0', minutes: 618 / 60 }, { name: 'Native shard 1', minutes: 927 / 60 },
  ] })))[0];
  assert.equal(floatExact.flagged, true, '618s vs 927s is exactly 1.5 despite float error');
  assert.equal(shardGroups(runs(5, 600 / 60, 899 / 60))[0].flagged, false, '1.4983 stays below');
  const balanced = (count, minutes) => ({ jobs: Array.from({ length: count }, (_, shard) => ({ name: `Native shard ${shard}`, minutes })) });
  const topology = shardGroups([...Array(6)].map(() => balanced(2, 100)).concat([...Array(5)].map(() => balanced(3, 10))))[0];
  assert.equal(topology.imbalance, 1, 'shard-count change across runs is not an imbalance');
  assert.equal(topology.flagged, false);
  assert.match(isoWeek(new Date('2025-12-29T00:00:00Z')), /^2026-W01$/);
});

test('CI coach retains at most thirty successful complete runs', async () => {
  const runs = Array.from({ length: 31 }, (_, index) => coachRun(index + 1));
  const f = fakeCoach({ runs, jobs: new Map(runs.map(run => [run.id, coachJobs(run.id)])) });
  const digest = await buildCiCoachDigest(f.github, NOW);
  assert.equal(digest.sample_runs, 30);
  assert.equal(digest.eligible_runs, 31);
  assert.match(renderDigest(digest, []), /newest 30 of 31 successful first-attempt/);
  assert.equal(digest.refresh_evidence.run_id, 1);
});

test('fewer than five successful runs is insufficient and never publishes', async () => {
  const runs = Array.from({ length: 4 }, (_, index) => coachRun(index + 1));
  const f = fakeCoach({ runs, jobs: new Map(runs.map(run => [run.id, coachJobs(run.id)])) });
  const digest = await buildCiCoachDigest(f.github, NOW);
  assert.equal(digest.insufficient, true);
  const priorOutput = process.env.GH_AW_AGENT_OUTPUT;
  const priorWrites = process.env.WAZA_CI_COACH_WRITES;
  setAgentOutput({ items: [{ type: 'publish_ci_coach_report', recommendations: '[]' }] });
  process.env.WAZA_CI_COACH_WRITES = 'true';
  await publish(f.github, { runId: 701 });
  assert.equal(f.state.created.length, 0);
  restoreEnv(priorOutput, priorWrites);
});

test('publish sanitizes at most five recommendations and writes only issues.create', async () => {
  const runs = Array.from({ length: 5 }, (_, index) => coachRun(index + 1));
  const f = fakeCoach({ runs, jobs: new Map(runs.map(run => [run.id, coachJobs(run.id, 10, 20)])) });
  const priorOutput = process.env.GH_AW_AGENT_OUTPUT;
  const priorWrites = process.env.WAZA_CI_COACH_WRITES;
  const { evidence_id } = await buildCiCoachDigest(fakeCoach({ runs, jobs: new Map(runs.map(run => [run.id, coachJobs(run.id, 10, 20)])) }).github, NOW);
  setAgentOutput({ items: [{ type: 'publish_ci_coach_report', evidence_id,
    recommendations: JSON.stringify(['@[u](https://bad) <b>safe</b> www.example.com \u202E', 'two', 'three', 'four', 'five', 'six']) }] });
  process.env.WAZA_CI_COACH_WRITES = 'true';
  await publish(f.github, { runId: 702 });
  assert.equal(f.state.created.length, 1);
  const created = f.state.created[0];
  assert.equal(Object.keys(created).sort().join(','), 'body,labels,owner,repo,title');
  assert.match(created.body, /Relates to #906/);
  assert.match(created.body, /runner-minutes, never dollars/);
  assert.match(created.body, /waza-ci-coach:v1 workflow=/);
  assert(!created.body.includes('@[u]'));
  assert(created.body.includes('- u safe'));
  assert(!created.body.includes('example.com'));
  assert(!created.body.includes('\u202E'));
  assert(!created.body.includes('- six'));
  restoreEnv(priorOutput, priorWrites);
});

test('publish does not create for write values other than true or an existing ISO week marker', async () => {
  const runs = Array.from({ length: 5 }, (_, index) => coachRun(index + 1));
  const jobs = new Map(runs.map(run => [run.id, coachJobs(run.id)]));
  const priorOutput = process.env.GH_AW_AGENT_OUTPUT;
  const priorWrites = process.env.WAZA_CI_COACH_WRITES;
  setAgentOutput({ items: [{ type: 'publish_ci_coach_report', recommendations: '[]' }] });
  for (const value of [undefined, 'TRUE', '1']) {
    if (value === undefined) delete process.env.WAZA_CI_COACH_WRITES;
    else process.env.WAZA_CI_COACH_WRITES = value;
    const f = fakeCoach({ runs, jobs });
    await publish(f.github, { runId: 703 });
    assert.equal(f.state.created.length, 0, String(value));
  }
  const week = isoWeek(NOW);
  const marker = `<!-- waza-ci-coach:v1 workflow=.github/workflows/waza-ci-coach.lock.yml run=99 week=${week} -->`;
  const deduped = fakeCoach({ runs, jobs, reports: [{ number: 4, user: { login: 'github-actions[bot]' }, body: marker, created_at: NOW.toISOString() }] });
  process.env.WAZA_CI_COACH_WRITES = 'true';
  await publish(deduped.github, { runId: 704 }, process.env.GH_AW_AGENT_OUTPUT, undefined, NOW);
  assert.equal(deduped.state.created.length, 0);
  restoreEnv(priorOutput, priorWrites);
});

test('forged coach markers are ignored while verified bot markers dedupe', async () => {
  const runs = Array.from({ length: 5 }, (_, index) => coachRun(index + 1));
  const jobs = new Map(runs.map(run => [run.id, coachJobs(run.id)]));
  const week = isoWeek(NOW);
  const marker = `<!-- waza-ci-coach:v1 workflow=.github/workflows/waza-ci-coach.lock.yml run=99 week=${week} -->`;
  const priorOutput = process.env.GH_AW_AGENT_OUTPUT;
  const priorWrites = process.env.WAZA_CI_COACH_WRITES;
  setAgentOutput({ items: [{ type: 'publish_ci_coach_report', recommendations: '[]' }] });
  process.env.WAZA_CI_COACH_WRITES = 'true';
  const forged = fakeCoach({ runs, jobs, reports: [
    { number: 1, user: { login: 'someone' }, body: marker, created_at: NOW.toISOString() },
  ] });
  await publish(forged.github, { runId: 705 }, process.env.GH_AW_AGENT_OUTPUT, undefined, NOW);
  assert.equal(forged.state.created.length, 1);
  const wrongPath = fakeCoach({ runs, jobs, runPath: '.github/workflows/other.lock.yml', reports: [
    { number: 2, user: { login: 'github-actions[bot]' }, body: marker, created_at: NOW.toISOString() },
  ] });
  await publish(wrongPath.github, { runId: 706 }, process.env.GH_AW_AGENT_OUTPUT, undefined, NOW);
  assert.equal(wrongPath.state.created.length, 1);
  restoreEnv(priorOutput, priorWrites);
});

test('compiled CI coach lock keeps the agent read-only, custom publisher scoped, and digest before agent', () => {
  const lock = fs.readFileSync(path.join(__dirname, '..', 'workflows', 'waza-ci-coach.lock.yml'), 'utf8').replace(/\r\n/g, '\n');
  assert(!/create_issue|add_comment|close_issue|add_labels/.test(lock));
  const agent = lock.slice(lock.indexOf('\n  agent:'), lock.indexOf('\n  conclusion:'));
  assert(!/\n\s{6}issues:\s*write/.test(agent));
  assert(agent.indexOf('Build Waza CI coach digest') < agent.indexOf('Install GitHub Copilot CLI'));
  const publisher = lock.slice(lock.indexOf('\n  publish_ci_coach_report:'));
  assert.match(publisher, /\n {6}actions: read/);
  assert.match(publisher, /\n {6}contents: read/);
  assert.match(publisher, /\n {6}issues: write/);
  assert.match(publisher, /\n {6}pull-requests: read/);
  assert.match(publisher, /GH_AW_AGENT_OUTPUT: \$\{\{ runner\.temp \}\}\/gh-aw\/safe-jobs\/agent_output\.json/);
  assert.match(publisher, /name: publish_ci_coach_report/);
});

test('compiled CI coach publisher executes the safe-job contract with exact issue call counts', async () => {
  const compiled = compiledPublisher('publish_ci_coach_report');
  assert.deepEqual(compiled.permissions, {
    actions: 'read',
    contents: 'read',
    issues: 'write',
    'pull-requests': 'read',
  });
  const runs = Array.from({ length: 5 }, (_, index) => coachRun(index + 1));
  const jobs = new Map(runs.map(run => [run.id, coachJobs(run.id)]));
  const priorOutput = process.env.GH_AW_AGENT_OUTPUT;
  const priorWrites = process.env.WAZA_CI_COACH_WRITES;
  setAgentOutput({ items: [{ type: 'publish_ci_coach_report', recommendations: '[]' }] });
  const core = () => ({
    summary: {
      addRaw() { return this; },
      async write() { return undefined; },
    },
  });
  delete process.env.WAZA_CI_COACH_WRITES;
  const dry = fakeCoach({ runs, jobs });
  await compiled.run(dry.github, { runId: 1101 }, core());
  assert.equal(dry.state.created.length, 0);
  process.env.WAZA_CI_COACH_WRITES = 'true';
  const enabled = fakeCoach({ runs, jobs });
  await compiled.run(enabled.github, { runId: 1102 }, core());
  assert.equal(enabled.state.created.length, 1);
  restoreEnv(priorOutput, priorWrites);
});

function restoreEnv(output, writes) {
  if (output === undefined) delete process.env.GH_AW_AGENT_OUTPUT;
  else process.env.GH_AW_AGENT_OUTPUT = output;
  if (writes === undefined) delete process.env.WAZA_CI_COACH_WRITES;
  else process.env.WAZA_CI_COACH_WRITES = writes;
}

test('jobs whose sanitized names collide still form separate shard cohorts', () => {
  const runs = [...Array(5)].map(() => ({ jobs: [
    { key: 'Unit 1.27.x shard 0', name: 'Unit shard 0', minutes: 1 },
    { key: 'Unit 1.28.x shard 1', name: 'Unit shard 1', minutes: 3 },
  ] }));
  assert.deepEqual(shardGroups(runs).filter(group => group.flagged), [], 'no run holds two shards of one cohort');
});

test('recommendations written for different evidence are withheld', async () => {
  const runs = Array.from({ length: 5 }, (_, index) => coachRun(index + 1));
  const jobs = new Map(runs.map(run => [run.id, coachJobs(run.id)]));
  const priorOutput = process.env.GH_AW_AGENT_OUTPUT;
  const priorWrites = process.env.WAZA_CI_COACH_WRITES;
  setAgentOutput({ items: [{ type: 'publish_ci_coach_report', evidence_id: 'stale', recommendations: JSON.stringify(['refresh from run 30']) }] });
  process.env.WAZA_CI_COACH_WRITES = 'true';
  const f = fakeCoach({ runs, jobs });
  await publish(f.github, { runId: 707 }, process.env.GH_AW_AGENT_OUTPUT, undefined, NOW);
  assert.equal(f.state.created.length, 1);
  assert(!f.state.created[0].body.includes('refresh from run 30'));
  assert.match(f.state.created[0].body, /Withheld: the recommendations were written for different evidence/);
  restoreEnv(priorOutput, priorWrites);
});

test('the job table is capped so the report body stays bounded', () => {
  const jobs = Array.from({ length: 720 }, (_, index) => ({ name: `Job ${'x'.repeat(100)} ${index}`, count: 1, p50: 1, p90: 1, max: 1 }));
  const digest = { sample_runs: 30, eligible_runs: 30, rerun_count: 0, failed_runs: 0, wall_minutes: { p50: 1, p90: 1, max: 1 },
    queue_minutes: { p50: 0 }, runner_minutes: { p50: 1 }, jobs, shard_groups: [], longest_median_job: null, refresh_evidence: null };
  const body = renderDigest(digest, []);
  assert(body.length < 20000, String(body.length));
  assert.match(body, /680 more job\(s\) omitted/);
});

test('evidence_id changes when a counter the agent may cite changes', async () => {
  const runs = Array.from({ length: 5 }, (_, index) => coachRun(index + 1));
  const jobs = new Map(runs.map(run => [run.id, coachJobs(run.id)]));
  const before = await buildCiCoachDigest(fakeCoach({ runs, jobs }).github, NOW);
  const failed = { ...coachRun(6), conclusion: 'failure' };
  const after = await buildCiCoachDigest(fakeCoach({ runs: [...runs, failed], jobs }).github, NOW);
  assert.equal(after.sample_runs, before.sample_runs);
  assert.notEqual(after.evidence_id, before.evidence_id);
});

test('a ratio just under the threshold never displays as 1.5, and queue and runner spread are rendered', () => {
  const runs = [...Array(5)].map(() => ({ jobs: [{ key: 'T shard 0', name: 'T shard 0', minutes: 2000 / 60 }, { key: 'T shard 1', name: 'T shard 1', minutes: 2999 / 60 }] }));
  const group = shardGroups(runs)[0];
  assert.equal(group.flagged, false);
  assert.equal(group.imbalance, 1.49);
  const body = renderDigest({ sample_runs: 5, eligible_runs: 5, rerun_count: 0, failed_runs: 0, wall_minutes: { p50: 1, p90: 1, max: 1 },
    queue_minutes: { p50: 1, p90: 15, max: 15 }, runner_minutes: { p50: 45, p90: 150, max: 150 }, jobs: [], shard_groups: [],
    longest_median_job: null, refresh_evidence: null }, []);
  assert.match(body, /Run dispatch delay minutes \(run created to started; runner queueing is per job\): p50 1, p90 15, max 15/);
  assert.match(body, /Runner minutes: p50 45, p90 150, max 150/);
});

test('a rebalance is judged on the newest shard layout only', () => {
  const run = minutes => ({ jobs: minutes.map((value, shard) => ({ key: `Native shard ${shard}`, name: `Native shard ${shard}`, minutes: value })) });
  const groups = shardGroups([run([10, 10, 10, 10]), run([10, 10, 10, 10]), run([20, 10, 10, 10, 10]), run([20, 10, 10, 10, 10]), run([20, 10, 10, 10, 10])]);
  assert.equal(groups[0].comparable_runs, 2);
  assert.equal(groups[0].flagged, false);
});
