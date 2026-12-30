'use strict';

const assert = require('node:assert/strict');
const test = require('node:test');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const http = require('node:http');
const { spawn } = require('node:child_process');
const { createPlan } = require('./pr-completeness.cjs');
const { REQUIRED_CHECKS, VALIDATION_MARKER, attest, decide, fastName, planArtifact } = require('./pr-metadata-carry-forward.cjs');

const HEAD = 'a'.repeat(40);
const OTHER_HEAD = 'b'.repeat(40);
const BASE = 'c'.repeat(40);
const ADVANCED_BASE = 'd'.repeat(40);
const WORKFLOW = 'Go Build and Test';

function event(changes = { body: { from: 'old body' } }) {
  return { action: 'edited', number: 7, changes, pull_request: { number: 7, head: { sha: HEAD }, base: { ref: 'main', sha: BASE } } };
}

const pr = { number: 7, state: 'open', head: { sha: HEAD }, base: { ref: 'main', sha: BASE } };

function run(id, started, status = 'completed', headSha = HEAD) {
  return {
    id, run_number: id, run_attempt: 1, status, event: 'pull_request', head_sha: headSha,
    run_started_at: new Date(Date.UTC(2026, 10, 30, 0, started)).toISOString(), html_url: `https://example.test/runs/${id}`,
  };
}

function validationJobs(conclusion = 'success', status = 'completed', checks = REQUIRED_CHECKS) {
  return [
    { name: VALIDATION_MARKER, status: 'completed', conclusion: 'success', run_attempt: 1 },
    ...checks.map((name) => ({ name, status, conclusion: status === 'completed' ? conclusion : null, html_url: `https://example.test/jobs/${name}` })),
  ];
}

const metadataJobs = [{ name: 'pr-scope', status: 'completed', conclusion: 'skipped' },
  ...REQUIRED_CHECKS.map((name) => ({ name, status: 'completed', conclusion: 'success' }))];

function verdict(runs, jobs, overrides = {}) {
  return decide({ event: event(), pr, runs, jobsByRun: new Map(Object.entries(jobs)), check: 'Lint', currentRunId: 99, ...overrides });
}

function plan(overrides = {}, tier = 'full') {
  return createPlan({
    repository: 'microsoft/waza', event: 'pull_request', workflow: WORKFLOW, action: 'synchronize', pr: 7,
    head_sha: HEAD, base_sha: BASE, tested_sha: 'e'.repeat(40), base_ref: 'main', run_id: '1', run_attempt: '1',
    base_changed: false, ...overrides,
  }, ['internal/models/outcome.go'], tier);
}

function attestation(overrides = {}) {
  return attest({ event: event(), pr, plan: plan(), sourceRunId: 1, planAttempt: 1, repository: 'microsoft/waza', workflow: WORKFLOW, ...overrides });
}

test('metadata edit re-reports current-head validation success for every required check', () => {
  for (const check of REQUIRED_CHECKS) {
    const result = verdict([run(1, 1)], { 1: validationJobs() }, { check });
    assert.equal(result.outcome, 'success', check);
    assert.equal(result.source_run_id, 1);
  }
  const title = decide({ event: event({ title: { from: 'old' } }), pr, runs: [run(1, 1)], jobsByRun: new Map([['1', validationJobs()]]), check: 'Lint', currentRunId: 99 });
  assert.equal(title.outcome, 'success');
});

test('failed, cancelled or skipped validation is never turned into a pass', () => {
  for (const conclusion of ['failure', 'cancelled', 'skipped', 'timed_out']) {
    assert.equal(verdict([run(1, 1)], { 1: validationJobs(conclusion) }).outcome, 'failure', conclusion);
  }
});

test('missing validation fails closed', () => {
  assert.equal(verdict([], {}).outcome, 'failure');
  assert.equal(verdict([run(1, 1, 'completed', OTHER_HEAD)], { 1: validationJobs() }).outcome, 'failure');
  assert.equal(verdict([run(1, 1)], { 1: validationJobs('success', 'completed', ['ubuntu-latest']) }).outcome, 'failure');
  assert.equal(verdict([run(1, 1)], { 1: [] }).outcome, 'failure');
  assert.equal(verdict([run(5, 5)], { 5: metadataJobs }).outcome, 'failure');
  assert.throws(() => verdict([run(1, 1)], {}));
  assert.throws(() => verdict([{ ...run(1, 1), run_started_at: undefined }], { 1: validationJobs() }));
});

test('unfinished validation is pending, never success', () => {
  assert.equal(verdict([run(1, 1, 'in_progress')], { 1: validationJobs('success', 'in_progress') }).outcome, 'pending');
  assert.equal(verdict([run(1, 1, 'queued')], { 1: [] }).outcome, 'pending');
  assert.equal(verdict([run(1, 1, 'in_progress')], { 1: validationJobs('success', 'completed', []) }).outcome, 'pending');
});

test('the most recently started validation attempt wins', () => {
  const runs = [run(1, 1), run(2, 2), run(3, 3)];
  const jobs = { 1: validationJobs('success'), 2: validationJobs('failure'), 3: metadataJobs };
  const result = verdict(runs, jobs);
  assert.equal(result.outcome, 'failure');
  assert.equal(result.source_run_id, 2);
  assert.equal(verdict(runs, { ...jobs, 2: validationJobs('success', 'in_progress') }).outcome, 'pending');
  // A newer run that has not yet reported its kind blocks older results.
  assert.equal(verdict([...runs, run(4, 4, 'queued')], { ...jobs, 2: validationJobs(), 4: [] }).outcome, 'pending');
  // Earlier metadata runs and the current run are never sources.
  assert.equal(verdict([run(1, 1), run(99, 9)], { 1: validationJobs(), 99: validationJobs('failure') }).source_run_id, 1);
  // A lower-numbered run rerun later supersedes a higher-numbered success.
  const rerun = { ...run(3688, 20), run_attempt: 2 };
  const stale = { ...run(3689, 10), run_attempt: 2 };
  const later = verdict([stale, rerun], { 3688: validationJobs('failure'), 3689: validationJobs('success') }, { check: 'completeness / PR completeness' });
  assert.equal(later.outcome, 'failure');
  assert.equal(later.source_run_id, 3688);
});

test('a cancelled tied run is left out; any other tie stays ambiguous', () => {
  // Shape of runs 51651528083 (success) and 51651528022 (cancelled), both
  // created when a labeled PR opened (#1710).
  const cancelled = (id) => ({ ...run(id, 1), conclusion: 'cancelled' });
  const finished = (id, conclusion) => ({ ...run(id, 1), conclusion });
  const jobs = { 1: validationJobs(), 2: validationJobs('cancelled') };
  for (const runs of [[finished(1, 'success'), cancelled(2)], [cancelled(2), finished(1, 'success')]]) {
    for (const check of REQUIRED_CHECKS) {
      const result = verdict(runs, jobs, { check });
      assert.equal(result.outcome, 'success', check);
      assert.equal(result.source_run_id, 1);
      assert.equal(verdict(runs, jobs, { check, attested: { run_id: '1', base_sha: BASE } }).outcome, 'success', check);
    }
  }
  // A cancelled run whose required jobs passed still never becomes the source.
  assert.equal(verdict([finished(1, 'failure'), cancelled(2)], { 1: validationJobs('failure'), 2: validationJobs() }).source_run_id, 1);
  // A tied run that is still running is not left out.
  assert.equal(verdict([cancelled(2), run(1, 1, 'in_progress')], { ...jobs, 1: validationJobs('success', 'in_progress') }).outcome, 'pending');
  // A cancelled run rerun after listing shows newer jobs; the tie stays ambiguous.
  for (const rerunJobs of [validationJobs('success', 'in_progress'), [], validationJobs('cancelled').map((job) => ({ ...job, run_attempt: 2 }))]) {
    const rerun = verdict([finished(1, 'success'), cancelled(2)], { ...jobs, 2: rerunJobs });
    assert.equal(rerun.outcome, 'failure');
    assert.match(rerun.reason, /ambiguous/);
  }
  for (const [first, second] of [['success', 'success'], ['success', 'failure']]) {
    const result = verdict([finished(1, first), finished(2, second)], { 1: validationJobs(first), 2: validationJobs(second) });
    assert.equal(result.outcome, 'failure', `${first} and ${second}`);
    assert.match(result.reason, /ambiguous/);
  }
  const both = verdict([cancelled(1), cancelled(2)], { 1: validationJobs('cancelled'), 2: validationJobs('cancelled') });
  assert.equal(both.outcome, 'failure');
  assert.match(both.reason, /ambiguous/);
});

test('a cancelled tied full-suite run never lets a fast run satisfy a required check', () => {
  const fastChecks = REQUIRED_CHECKS.map((check) => fastName(check, true));
  const runs = [{ ...run(1, 1), conclusion: 'cancelled' }, { ...run(2, 1), conclusion: 'success' }];
  const jobs = { 1: validationJobs('cancelled'), 2: validationJobs('success', 'completed', fastChecks) };
  for (const check of REQUIRED_CHECKS) {
    assert.equal(verdict(runs, jobs, { check }).source_run_id, 2, check);
    // Attested as fast, the run reports only suffixed names; attested as full,
    // it has no required-name platform or completeness job.
    assert.equal(verdict(runs, jobs, { check, attested: { run_id: '2', base_sha: BASE, tier: 'full' } }).outcome, check === 'Lint' ? 'success' : 'failure', check);
    assert.equal(verdict(runs, jobs, { check, attested: { run_id: '1', base_sha: BASE, tier: 'full' } }).outcome, 'failure', check);
  }
});

test('state changed after the edit fails closed', () => {
  const jobs = { 1: validationJobs() };
  assert.equal(verdict([run(1, 1)], jobs, { pr: { ...pr, head: { sha: OTHER_HEAD } } }).outcome, 'failure');
  assert.equal(verdict([run(1, 1)], jobs, { pr: { ...pr, base: { ref: 'release', sha: BASE } } }).outcome, 'failure');
  // Source selection defers base advance to attestation, which knows the tier.
  assert.equal(verdict([run(1, 1)], jobs, { pr: { ...pr, base: { ref: 'main', sha: ADVANCED_BASE } } }).outcome, 'success');
  assert.equal(verdict([run(1, 1)], jobs, { pr: { ...pr, base: { ref: 'main', sha: ADVANCED_BASE } }, attested: { run_id: '1', base_sha: BASE, tier: 'full' } }).outcome, 'failure');
  assert.equal(verdict([run(1, 1)], jobs, { pr: { ...pr, state: 'closed' } }).outcome, 'failure');
  assert.equal(verdict([run(1, 1)], jobs, { pr: { ...pr, number: 8 } }).outcome, 'failure');
});

test('carried checks require the attested source run and base', () => {
  const jobs = { 1: validationJobs() };
  assert.equal(verdict([run(1, 1)], jobs, { attested: { run_id: '1', base_sha: BASE } }).outcome, 'success');
  assert.equal(verdict([run(1, 1), run(2, 2)], { ...jobs, 2: validationJobs() }, { attested: { run_id: '1', base_sha: BASE } }).outcome, 'failure');
  assert.equal(verdict([run(1, 1)], jobs, { attested: { run_id: '1', base_sha: ADVANCED_BASE } }).outcome, 'failure');
});

test('source-bound plan attests the validated PR, head, base and run', () => {
  assert.deepEqual(attestation(), { run_id: '1', base_sha: BASE, tier: 'full' });
  // Two PRs share a head but validate different PRs and bases.
  assert.throws(() => attestation({ plan: plan({ pr: 8, base_ref: 'feature', base_sha: ADVANCED_BASE }) }), /PR number/);
  assert.throws(() => attestation({ plan: plan({ base_sha: ADVANCED_BASE }) }), /base SHA/);
  assert.throws(() => attestation({ plan: plan({ base_ref: 'release' }) }), /base ref/);
  assert.throws(() => attestation({ plan: plan({ head_sha: OTHER_HEAD }) }), /head SHA/);
  assert.throws(() => attestation({ plan: plan({ run_id: '2' }) }), /run/);
  assert.throws(() => attestation({ planAttempt: 2 }), /run attempt/);
  assert.throws(() => attestation({ workflow: 'Web CI' }), /workflow/);
  assert.throws(() => attestation({ pr: { ...pr, base: { ref: 'main', sha: ADVANCED_BASE } } }), /base advanced/);
  assert.throws(() => attestation({ sourceRunId: undefined }), /selected validation source/);
  assert.throws(() => attestation({ plan: { ...plan(), kind: 'other' } }));
});

test('fast-tier sources tolerate base advance on the same base ref only', () => {
  const advanced = { ...pr, base: { ref: 'main', sha: ADVANCED_BASE } };
  const fastPlan = plan({}, 'fast');
  assert.deepEqual(attestation({ plan: fastPlan, pr: advanced, event: { ...event(), pull_request: { ...event().pull_request, base: { ref: 'main', sha: ADVANCED_BASE } } } }),
    { run_id: '1', base_sha: BASE, tier: 'fast' });
  assert.deepEqual(attestation({ plan: fastPlan, pr: advanced }), { run_id: '1', base_sha: BASE, tier: 'fast' });
  assert.throws(() => attestation({ plan: plan({}, 'full'), pr: advanced }), /base advanced/);
  assert.throws(() => attestation({ plan: plan({ base_ref: 'release' }, 'fast') }), /base ref/);
  assert.throws(() => attestation({ plan: fastPlan, pr: { ...pr, base: { ref: 'release', sha: ADVANCED_BASE } } }), /base changed/);
  assert.throws(() => attestation({ plan: plan({ head_sha: OTHER_HEAD }, 'fast') }), /head SHA/);
  const jobs = { 1: validationJobs() };
  assert.equal(verdict([run(1, 1)], jobs, { pr: advanced, attested: { run_id: '1', base_sha: BASE, tier: 'fast' } }).outcome, 'success');
  assert.equal(verdict([run(1, 1)], jobs, { attested: { run_id: '1', base_sha: ADVANCED_BASE, tier: 'fast' } }).outcome, 'success');
  assert.equal(verdict([run(1, 1)], jobs, { attested: { run_id: '1', base_sha: ADVANCED_BASE, tier: 'full' } }).outcome, 'failure');
});

test('fast-tier sources carry only suffixed checks; required names never come from fast evidence', () => {
  const fastChecks = REQUIRED_CHECKS.map((check) => fastName(check, true));
  assert.deepEqual(fastChecks, ['Lint', 'ubuntu-latest (fast)', 'windows-latest (fast)', 'completeness / PR completeness (fast)']);
  const fastJobs = { 1: validationJobs('success', 'completed', fastChecks) };
  const fullJobs = { 1: validationJobs() };
  const fast = { run_id: '1', base_sha: BASE, tier: 'fast' };
  const full = { run_id: '1', base_sha: BASE, tier: 'full' };
  for (const check of REQUIRED_CHECKS) {
    assert.equal(verdict([run(1, 1)], fastJobs, { check, attested: fast }).outcome, 'success', check);
    assert.equal(verdict([run(1, 1)], fastJobs, { check }).source_run_id, 1, `${check} selection finds the fast source`);
    const fullFromFast = verdict([run(1, 1)], fastJobs, { check, attested: full });
    assert.equal(fullFromFast.outcome, check === 'Lint' ? 'success' : 'failure', `${check} full attestation ignores fast jobs`);
  }
  for (const check of REQUIRED_CHECKS.filter((name) => name !== 'Lint')) {
    assert.equal(verdict([run(1, 1)], fullJobs, { check, attested: fast }).outcome, 'failure', `${check} fast attestation ignores required-name jobs`);
  }
});

test('only metadata-only edits and required checks may carry forward', () => {
  const jobs = new Map([['1', validationJobs()]]);
  const base = { event: event(), pr, runs: [run(1, 1)], jobsByRun: jobs, check: 'Lint', currentRunId: 99 };
  assert.throws(() => decide({ ...base, check: 'Linux build and support checks (ubuntu-latest)' }));
  assert.throws(() => decide({ ...base, event: { ...event(), action: 'synchronize', changes: undefined } }));
  assert.throws(() => decide({ ...base, event: event({ base: { ref: { from: 'feature' }, sha: { from: BASE } } }) }));
  assert.throws(() => decide({ ...base, event: event({ labels: { from: [] } }) }));
  const labeled = (name) => ({ ...event(), action: 'labeled', changes: undefined, label: { name } });
  assert.equal(decide({ ...base, event: labeled('documentation') }).outcome, 'success');
  assert.throws(() => decide({ ...base, event: labeled('ci:full-suite') }), /non-full-suite label/);
  assert.throws(() => attestation({ event: { ...event(), action: 'synchronize', changes: undefined } }));
});

test('plan attempt comes from the selected run artifacts, not relabelled jobs', () => {
  // Real shape of run 46498838945: a partial rerun (run_attempt 2) whose
  // retained pr-scope job is reported as attempt 2 by filter=latest, while
  // the only plan artifact is from attempt 1.
  const rerun = { id: 46498838945, run_attempt: 2, head_sha: HEAD };
  const artifact = (attempt, overrides = {}) => ({
    name: `pr-completeness-plan-46498838945-${attempt}`, expired: false,
    workflow_run: { id: 46498838945, head_sha: HEAD }, ...overrides,
  });
  const other = { name: 'go-remaining-coverage-source-46498838945-2-0', expired: false, workflow_run: { id: 46498838945, head_sha: HEAD } };
  assert.deepEqual(planArtifact(rerun, [other, artifact(1)]), { plan_attempt: '1', plan_artifact: 'pr-completeness-plan-46498838945-1' });
  assert.deepEqual(planArtifact(rerun, [artifact(1), artifact(2)]), { plan_attempt: '2', plan_artifact: 'pr-completeness-plan-46498838945-2' });
  assert.equal(verdict([run(1, 1)], { 1: validationJobs() }).plan_attempt, undefined);
  assert.throws(() => planArtifact(rerun, [other]), /no source-bound plan/);
  assert.throws(() => planArtifact(rerun, [artifact(1), artifact(3)]), /exceeds/);
  assert.throws(() => planArtifact(rerun, [artifact(1), artifact(2, { expired: true })]), /expired/);
  assert.throws(() => planArtifact(rerun, [artifact(1), artifact(1)]), /Duplicate/);
  assert.throws(() => planArtifact(rerun, [artifact(1, { workflow_run: { id: 1, head_sha: HEAD } })]), /selected run/);
  assert.throws(() => planArtifact(rerun, [artifact(1, { workflow_run: { id: 46498838945, head_sha: OTHER_HEAD } })]), /selected run/);
  assert.throws(() => planArtifact({ id: 46498838945, head_sha: HEAD }, [artifact(1)]), /attempt/);
  // The plan artifact still has to attest this PR, head and base.
  assert.throws(() => attestation({ sourceRunId: 46498838945, planAttempt: 1 }), /run/);
});

async function cliFixture(t, { attempt = 1, jobs = validationJobs(), runs = [run(1, 1)], peerJobs = [] } = {}) {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'waza-carry-cli-'));
  t.after(() => fs.rmSync(dir, { recursive: true, force: true }));
  const eventPath = path.join(dir, 'event.json');
  const planPath = path.join(dir, 'plan.json');
  fs.writeFileSync(eventPath, JSON.stringify(event()));
  fs.writeFileSync(planPath, JSON.stringify(plan()));
  const requests = [];
  const routes = {
    '/repos/microsoft/waza/pulls/7': pr,
    '/repos/microsoft/waza/actions/runs/99': { workflow_id: 42 },
    '/repos/microsoft/waza/actions/workflows/42/runs': { workflow_runs: runs, total_count: runs.length },
    '/repos/microsoft/waza/actions/runs/1/jobs': {
      jobs: jobs.map((job) => ({ ...job, run_attempt: attempt })), total_count: jobs.length,
    },
    '/repos/microsoft/waza/actions/runs/1': { ...run(1, 1), run_attempt: attempt },
    '/repos/microsoft/waza/actions/runs/1/artifacts': {
      artifacts: [{
        name: 'pr-completeness-plan-1-1', expired: false,
        workflow_run: { id: 1, head_sha: HEAD },
      }], total_count: 1,
    },
  };
  for (const candidate of runs.filter((item) => item.id !== 1)) {
    routes[`/repos/microsoft/waza/actions/runs/${candidate.id}/jobs`] = { jobs: peerJobs, total_count: peerJobs.length };
  }
  const server = http.createServer((request, response) => {
    requests.push(request.url);
    const body = routes[new URL(request.url, 'http://localhost').pathname];
    response.writeHead(body ? 200 : 404, { 'content-type': 'application/json' });
    response.end(JSON.stringify(body ?? { message: 'Unexpected fixture route' }));
  });
  await new Promise((resolve) => server.listen(0, '127.0.0.1', resolve));
  t.after(() => new Promise((resolve) => server.close(resolve)));
  let invocation = 0;
  return {
    planPath, requests,
    async command(args, extraEnv = {}) {
      invocation += 1;
      const outputPath = path.join(dir, `output-${invocation}`);
      const summaryPath = path.join(dir, `summary-${invocation}`);
      const child = spawn(process.execPath, [path.join(__dirname, 'pr-metadata-carry-forward.cjs'), ...args], {
        env: {
          ...process.env, GH_TOKEN: 'fixture-token',
          GITHUB_API_URL: `http://127.0.0.1:${server.address().port}`,
          GITHUB_REPOSITORY: 'microsoft/waza', GITHUB_WORKFLOW: WORKFLOW,
          GITHUB_EVENT_PATH: eventPath, GITHUB_RUN_ID: '99',
          GITHUB_OUTPUT: outputPath, GITHUB_STEP_SUMMARY: summaryPath,
          WAZA_CARRY_FORWARD_WAIT_SECONDS: '0',
          SOURCE_RUN_ID: '', PLAN_ATTEMPT: '', ATTESTED_RUN_ID: '', ATTESTED_BASE_SHA: '',
          ...extraEnv,
        },
        stdio: ['ignore', 'pipe', 'pipe'],
      });
      let stdout = '';
      let stderr = '';
      child.stdout.setEncoding('utf8').on('data', (data) => { stdout += data; });
      child.stderr.setEncoding('utf8').on('data', (data) => { stderr += data; });
      const code = await new Promise((resolve, reject) => {
        child.once('error', reject);
        child.once('close', resolve);
      });
      const output = fs.existsSync(outputPath) ? fs.readFileSync(outputPath, 'utf8') : '';
      return {
        code, stdout, stderr,
        outputs: Object.fromEntries(output.trim().split('\n').filter(Boolean).map((line) => line.split('='))),
        summary: fs.existsSync(summaryPath) ? fs.readFileSync(summaryPath, 'utf8') : '',
      };
    },
  };
}

test('CLI hands off selected and attested outputs, including a partial rerun', { timeout: 30000 }, async (t) => {
  for (const attempt of [1, 2]) {
    const fixture = await cliFixture(t, { attempt });
    const selected = await fixture.command(['select']);
    assert.equal(selected.code, 0, selected.stderr);
    assert.deepEqual(selected.outputs, {
      source_run_id: '1', plan_attempt: '1', plan_artifact: 'pr-completeness-plan-1-1',
    });
    const attested = await fixture.command(['attest', fixture.planPath], {
      SOURCE_RUN_ID: selected.outputs.source_run_id, PLAN_ATTEMPT: selected.outputs.plan_attempt,
    });
    assert.equal(attested.code, 0, attested.stderr);
    assert.deepEqual(attested.outputs, { run_id: '1', base_sha: BASE, tier: 'full' });
    const verified = await fixture.command(['verify', ...REQUIRED_CHECKS], {
      ATTESTED_RUN_ID: attested.outputs.run_id, ATTESTED_BASE_SHA: attested.outputs.base_sha,
    });
    assert.equal(verified.code, 0, verified.stderr);
    for (const check of REQUIRED_CHECKS) assert.match(verified.stdout, new RegExp(`${check}: success`));
    assert.match(verified.summary, /Validation run/);
    assert.ok(fixture.requests.some((url) => url.includes('/jobs?filter=latest')));
    assert.ok(fixture.requests.some((url) => url.includes('/artifacts?')));
  }
});

test('CLI fails required checks for missing, failed and unfinished validation', { timeout: 30000 }, async (t) => {
  for (const [options, selectCode] of [
    [{ runs: [] }, 1],
    [{ jobs: validationJobs('failure') }, 0],
    [{ jobs: validationJobs('success', 'completed', []) }, 0],
    [{ jobs: validationJobs('success', 'in_progress') }, 1],
  ]) {
    const fixture = await cliFixture(t, options);
    const selected = await fixture.command(['select']);
    // Selecting a failed source is allowed; verifying it must remain red.
    assert.equal(selected.code, selectCode, selected.stderr);
    if (selectCode !== 0) assert.deepEqual(selected.outputs, {});
    const verified = await fixture.command(['verify', ...REQUIRED_CHECKS], {
      ATTESTED_RUN_ID: '1', ATTESTED_BASE_SHA: BASE,
    });
    assert.equal(verified.code, 1, verified.stdout);
    assert.match(verified.stdout, /::error title=PR metadata carry-forward::/);
    assert.doesNotMatch(verified.stdout, /Lint: success/);
  }
});

test('CLI rejects missing and mismatched attestation without emitting trusted outputs', { timeout: 30000 }, async (t) => {
  const fixture = await cliFixture(t);
  for (const extraEnv of [
    {},
    { SOURCE_RUN_ID: '2', PLAN_ATTEMPT: '1' },
    { SOURCE_RUN_ID: '1', PLAN_ATTEMPT: '2' },
  ]) {
    const result = await fixture.command(['attest', fixture.planPath], extraEnv);
    assert.equal(result.code, 1);
    assert.deepEqual(result.outputs, {});
    assert.match(result.stderr, /PR metadata carry-forward:/);
  }
  for (const extraEnv of [
    {},
    { ATTESTED_RUN_ID: '2', ATTESTED_BASE_SHA: BASE },
    { ATTESTED_RUN_ID: '1', ATTESTED_BASE_SHA: ADVANCED_BASE },
  ]) {
    const result = await fixture.command(['verify', ...REQUIRED_CHECKS], extraEnv);
    assert.equal(result.code, 1);
    for (const check of REQUIRED_CHECKS) assert.match(result.stdout, new RegExp(`${check}: failure`));
    assert.doesNotMatch(result.stdout, /::notice/);
  }
});

test('CLI refuses tied validation starts but ignores tied metadata runs', { timeout: 30000 }, async (t) => {
  for (const metadataOnly of [false, true]) {
    // Both runs started within the same second; a failed lower-numbered
    // rerun cannot be ordered behind the higher-numbered successful run.
    const fixture = await cliFixture(t, {
      runs: [run(2, 1), run(1, 1)],
      jobs: metadataOnly ? validationJobs() : validationJobs('failure'),
      peerJobs: metadataOnly ? metadataJobs : validationJobs(),
    });
    const selected = await fixture.command(['select']);
    const verified = await fixture.command(['verify', ...REQUIRED_CHECKS], {
      ATTESTED_RUN_ID: '1', ATTESTED_BASE_SHA: BASE,
    });
    if (metadataOnly) {
      assert.equal(selected.code, 0, selected.stderr);
      assert.equal(selected.outputs.source_run_id, '1');
      assert.equal(verified.code, 0, verified.stderr);
    } else {
      assert.equal(selected.code, 1);
      assert.deepEqual(selected.outputs, {});
      assert.match(selected.stderr, /ambiguous/);
      assert.equal(verified.code, 1);
      assert.match(verified.stdout, /ambiguous/);
      assert.doesNotMatch(verified.stdout, /::notice/);
    }
  }
});

test('CLI carries the surviving run when a tied run was cancelled', { timeout: 30000 }, async (t) => {
  const fixture = await cliFixture(t, {
    runs: [{ ...run(2, 1), conclusion: 'cancelled' }, { ...run(1, 1), conclusion: 'success' }],
    peerJobs: validationJobs('cancelled'),
  });
  const selected = await fixture.command(['select']);
  assert.equal(selected.code, 0, selected.stderr);
  assert.equal(selected.outputs.source_run_id, '1');
  const verified = await fixture.command(['verify', ...REQUIRED_CHECKS], {
    ATTESTED_RUN_ID: '1', ATTESTED_BASE_SHA: BASE,
  });
  assert.equal(verified.code, 0, verified.stderr);
  for (const check of REQUIRED_CHECKS) assert.match(verified.stdout, new RegExp(`${check}: success`));
});