'use strict';

const assert = require('node:assert/strict');
const test = require('node:test');
const { REQUIRED_CHECKS, VALIDATION_MARKER, decide } = require('./pr-metadata-carry-forward.cjs');

const HEAD = 'a'.repeat(40);
const OTHER_HEAD = 'b'.repeat(40);
const BASE = 'c'.repeat(40);

function event(changes = { body: { from: 'old body' } }) {
  return { action: 'edited', changes, pull_request: { number: 7, head: { sha: HEAD }, base: { ref: 'main', sha: BASE } } };
}

const pr = { state: 'open', head: { sha: HEAD }, base: { ref: 'main' } };

function run(id, number, status = 'completed', headSha = HEAD) {
  return { id, run_number: number, status, event: 'pull_request', head_sha: headSha, html_url: `https://example.test/runs/${id}` };
}

function validationJobs(conclusion = 'success', status = 'completed', checks = REQUIRED_CHECKS) {
  return [
    { name: VALIDATION_MARKER, status: 'completed', conclusion: 'success' },
    ...checks.map((name) => ({ name, status, conclusion: status === 'completed' ? conclusion : null, html_url: `https://example.test/jobs/${name}` })),
  ];
}

const metadataJobs = [{ name: 'pr-scope', status: 'completed', conclusion: 'skipped' },
  ...REQUIRED_CHECKS.map((name) => ({ name, status: 'completed', conclusion: 'success' }))];

function verdict(runs, jobs, overrides = {}) {
  return decide({ event: event(), pr, runs, jobsByRun: new Map(Object.entries(jobs)), check: 'Lint', currentRunId: 99, ...overrides });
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
});

test('unfinished validation is pending, never success', () => {
  assert.equal(verdict([run(1, 1, 'in_progress')], { 1: validationJobs('success', 'in_progress') }).outcome, 'pending');
  assert.equal(verdict([run(1, 1, 'queued')], { 1: [] }).outcome, 'pending');
  assert.equal(verdict([run(1, 1, 'in_progress')], { 1: validationJobs('success', 'completed', []) }).outcome, 'pending');
});

test('the newest validation run wins, so a base retarget run supersedes the pre-retarget result', () => {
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
});

test('state changed after the edit fails closed', () => {
  const jobs = { 1: validationJobs() };
  assert.equal(verdict([run(1, 1)], jobs, { pr: { ...pr, head: { sha: OTHER_HEAD } } }).outcome, 'failure');
  assert.equal(verdict([run(1, 1)], jobs, { pr: { ...pr, base: { ref: 'release' } } }).outcome, 'failure');
  assert.equal(verdict([run(1, 1)], jobs, { pr: { ...pr, state: 'closed' } }).outcome, 'failure');
});

test('only metadata-only edits and required checks may carry forward', () => {
  const jobs = new Map([['1', validationJobs()]]);
  const base = { event: event(), pr, runs: [run(1, 1)], jobsByRun: jobs, check: 'Lint', currentRunId: 99 };
  assert.throws(() => decide({ ...base, check: 'Linux build and support checks (ubuntu-latest)' }));
  assert.throws(() => decide({ ...base, event: { ...event(), action: 'synchronize', changes: undefined } }));
  assert.throws(() => decide({ ...base, event: event({ base: { ref: { from: 'feature' }, sha: { from: BASE } } }) }));
  assert.throws(() => decide({ ...base, event: event({ labels: { from: [] } }) }));
});
