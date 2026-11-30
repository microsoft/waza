'use strict';

const assert = require('node:assert/strict');
const test = require('node:test');
const { createPlan } = require('./pr-completeness.cjs');
const { REQUIRED_CHECKS, VALIDATION_MARKER, attest, decide, planArtifact } = require('./pr-metadata-carry-forward.cjs');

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

function plan(overrides = {}) {
  return createPlan({
    repository: 'microsoft/waza', event: 'pull_request', workflow: WORKFLOW, action: 'synchronize', pr: 7,
    head_sha: HEAD, base_sha: BASE, tested_sha: 'e'.repeat(40), base_ref: 'main', run_id: '1', run_attempt: '1',
    base_changed: false, ...overrides,
  }, ['internal/models/outcome.go']);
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

test('state changed after the edit fails closed', () => {
  const jobs = { 1: validationJobs() };
  assert.equal(verdict([run(1, 1)], jobs, { pr: { ...pr, head: { sha: OTHER_HEAD } } }).outcome, 'failure');
  assert.equal(verdict([run(1, 1)], jobs, { pr: { ...pr, base: { ref: 'release', sha: BASE } } }).outcome, 'failure');
  assert.equal(verdict([run(1, 1)], jobs, { pr: { ...pr, base: { ref: 'main', sha: ADVANCED_BASE } } }).outcome, 'failure');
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
  assert.deepEqual(attestation(), { run_id: '1', base_sha: BASE });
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

test('only metadata-only edits and required checks may carry forward', () => {
  const jobs = new Map([['1', validationJobs()]]);
  const base = { event: event(), pr, runs: [run(1, 1)], jobsByRun: jobs, check: 'Lint', currentRunId: 99 };
  assert.throws(() => decide({ ...base, check: 'Linux build and support checks (ubuntu-latest)' }));
  assert.throws(() => decide({ ...base, event: { ...event(), action: 'synchronize', changes: undefined } }));
  assert.throws(() => decide({ ...base, event: event({ base: { ref: { from: 'feature' }, sha: { from: BASE } } }) }));
  assert.throws(() => decide({ ...base, event: event({ labels: { from: [] } }) }));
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