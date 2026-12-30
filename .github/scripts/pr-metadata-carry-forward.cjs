'use strict';

// A body- or title-only PR edit, or a label other than ci:full-suite, starts a
// new Go Build and Test run on the same head. Branch rules evaluate required checks from that newest run, so the
// metadata run re-reports each required check from the latest validation run
// of the same workflow and head. It never validates anything itself: missing,
// stale, failed, cancelled or still-running validation is reported as a
// failure, and the source run must be attested by its source-bound
// completeness plan to have validated this PR against its current base.

const fs = require('node:fs');
const { planTier, prEventMode, validatePlan } = require('./pr-completeness.cjs');

const REQUIRED_CHECKS = Object.freeze(['Lint', 'ubuntu-latest', 'windows-latest', 'completeness / PR completeness']);
// Only validation runs execute the plan job; metadata runs record it skipped
// under the bare caller name.
const VALIDATION_MARKER = 'pr-scope / Determine source-bound PR applicability';
const METADATA_MARKER = 'pr-scope';
const POLL_SECONDS = 60;
const DEFAULT_WAIT_SECONDS = 100 * 60;
const SHA = /^[0-9a-f]{40}$/;
const POSITIVE_ID = /^[1-9][0-9]*$/;

class CarryForwardError extends Error {}

// Lint runs identically in both tiers and keeps its required name.
function fastName(check, fast) {
  return fast && check !== 'Lint' ? `${check} (fast)` : check;
}

function requireValue(condition, message) {
  if (!condition) throw new CarryForwardError(message);
}

function classifyRun(run, jobs) {
  if (jobs.some((job) => job.name === VALIDATION_MARKER)) return 'validation';
  if (jobs.some((job) => job.name === METADATA_MARKER && job.conclusion === 'skipped')) return 'metadata';
  // A completed run without either marker never executed validation; it must
  // not be skipped over in favour of an older, possibly stale result.
  return run.status === 'completed' ? 'validation' : 'unknown';
}

// GitHub reports the conclusion of the most recently started attempt, so a
// lower-numbered run rerun later supersedes a higher-numbered run.
function chronology(run) {
  const started = Date.parse(run.run_started_at ?? run.created_at);
  requireValue(Number.isFinite(started), `Run ${run.id} lacks a start time`);
  return started;
}

function newestFirst(runs, headSha, currentRunId) {
  return runs
    .filter((run) => String(run.id) !== String(currentRunId) && run.event === 'pull_request' && run.head_sha === headSha)
    .map((run) => ({ run, started: chronology(run) }))
    .sort((a, b) => b.started - a.started)
    .map(({ run }) => run);
}

function settledCancelled(run, jobs) {
  return run.status === 'completed' && run.conclusion === 'cancelled' && jobs.length > 0 &&
    jobs.every((job) => job.status === 'completed' && (job.run_attempt === undefined || Number(job.run_attempt) <= Number(run.run_attempt)));
}

function editedSource(event) {
  requireValue(prEventMode(event) === 'metadata', 'Only a body- or title-only PR edit or a non-full-suite label may carry validation forward');
  const source = {
    number: event.number ?? event.pull_request?.number,
    headSha: event.pull_request?.head?.sha,
    baseSha: event.pull_request?.base?.sha,
    baseRef: event.pull_request?.base?.ref,
  };
  requireValue(Number.isSafeInteger(source.number) && source.number > 0, 'Missing edited PR number');
  requireValue(typeof source.headSha === 'string' && SHA.test(source.headSha), 'Missing edited PR head');
  requireValue(typeof source.baseSha === 'string' && SHA.test(source.baseSha), 'Missing edited PR base SHA');
  requireValue(typeof source.baseRef === 'string' && source.baseRef.length > 0, 'Missing edited PR base');
  return source;
}

// stateChange reports why the fresh PR no longer matches the edited event.
// A fast-tier source tolerates base advance on the same base ref: it re-reports
// only suffixed checks that never satisfy required contexts.
function stateChange(pr, source, allowBaseAdvance = false) {
  if (pr?.state !== 'open') return 'PR is no longer open';
  if (pr?.number !== source.number) return 'PR snapshot is for a different PR';
  if (pr?.head?.sha !== source.headSha) return 'PR head moved after the edit; the new head must validate';
  if (pr?.base?.ref !== source.baseRef) return 'PR base changed after the edit; the retarget must validate';
  if (!allowBaseAdvance && pr?.base?.sha !== source.baseSha) return 'PR base advanced after the edit; validation must cover the current base';
  return null;
}

// decide is pure: it receives the event, a fresh PR snapshot, the workflow's
// runs for the head and each run's latest-attempt jobs. When attested is
// given, the source must be the run whose plan was attested for this PR/base.
// Without attestation (source selection) base advance is deferred to attest,
// which knows the source tier.
function decide({ event, pr, runs, jobsByRun, check, currentRunId, attested }) {
  requireValue(REQUIRED_CHECKS.includes(check), `Unknown required check ${JSON.stringify(check)}`);
  const edited = editedSource(event);
  const result = (outcome, reason, extra = {}) => ({ outcome, check, reason, pr: edited.number, head_sha: edited.headSha, base_ref: edited.baseRef, base_sha: edited.baseSha, ...extra });
  const fast = attested?.tier === 'fast';
  const changed = stateChange(pr, edited, !attested || fast);
  if (changed) return result('failure', changed);

  const ordered = newestFirst(runs, edited.headSha, currentRunId);
  for (const newest of ordered) {
    const newestJobs = jobsByRun.get(String(newest.id));
    requireValue(Array.isArray(newestJobs), `Missing jobs for run ${newest.id}`);
    if (classifyRun(newest, newestJobs) === 'metadata') continue;
    const tied = ordered.filter((candidate) => chronology(candidate) === chronology(newest)).filter((candidate) => {
      const peerJobs = jobsByRun.get(String(candidate.id));
      requireValue(Array.isArray(peerJobs), `Missing jobs for run ${candidate.id}`);
      return classifyRun(candidate, peerJobs) !== 'metadata';
    });
    // Opening a labeled PR starts two runs in the same second and concurrency
    // cancels one. A cancelled tied run has no result to carry, so it never
    // makes the start time ambiguous. Its latest jobs must agree with the run
    // snapshot: a rerun started after listing leaves the tie ambiguous.
    const live = tied.length > 1 ? tied.filter((candidate) => !settledCancelled(candidate, jobsByRun.get(String(candidate.id)))) : tied;
    if (live.length !== 1) {
      return result('failure', 'Latest validation start time is ambiguous; tied runs must not carry a possibly stale result');
    }
    const [run] = live;
    const jobs = jobsByRun.get(String(run.id));
    const kind = classifyRun(run, jobs);
    const source = { source_run_id: run.id, source_run_url: run.html_url, source_run_attempt: run.run_attempt };
    if (kind === 'unknown') return result('pending', 'Newest run has not yet reported whether it validates', source);
    if (attested) {
      if (String(attested.run_id) !== String(run.id)) return result('failure', 'Latest validation run differs from the attested source', source);
      if (!fast && attested.base_sha !== edited.baseSha) return result('failure', 'Attested validation base differs from the current PR base', source);
    }
    // Fast-tier sources report suffixed check names that never satisfy the
    // required contexts; an attested fast source is looked up only by them.
    const sourceNames = attested ? [fastName(check, fast)] : [check, fastName(check, true)];
    const job = jobs.find((candidate) => sourceNames.includes(candidate.name));
    if (!job) {
      return run.status === 'completed' ?
        result('failure', 'Latest validation run did not report this required check', source) :
        result('pending', 'Latest validation run has not started this required check', source);
    }
    const detail = { ...source, source_job_url: job.html_url, source_conclusion: job.conclusion };
    if (job.status !== 'completed') return result('pending', 'Latest validation run is still running this required check', detail);
    return job.conclusion === 'success' ?
      result('success', 'Latest validation run passed this required check on the same head and base', detail) :
      result('failure', `Latest validation run concluded ${job.conclusion}`, detail);
  }
  return result('failure', 'No validation run exists for this PR head');
}

// planArtifact names the selected run's newest source-bound plan. Job
// run_attempt values cannot be used: a partial rerun relabels retained jobs
// with the new attempt although their plan artifact keeps the original one.
// The newest plan must exist and be unexpired; an older plan is never used
// in its place.
function planArtifact(run, artifacts) {
  requireValue(POSITIVE_ID.test(String(run?.id)) && POSITIVE_ID.test(String(run?.run_attempt)), 'Selected validation run lacks an attempt');
  const pattern = new RegExp(`^pr-completeness-plan-${run.id}-([1-9][0-9]*)$`);
  const plans = new Map();
  for (const artifact of artifacts) {
    const match = pattern.exec(artifact.name);
    if (!match) continue;
    const attempt = Number(match[1]);
    requireValue(String(artifact.workflow_run?.id) === String(run.id) && artifact.workflow_run?.head_sha === run.head_sha,
      `Plan artifact ${artifact.name} is not from the selected run and head`);
    requireValue(attempt <= Number(run.run_attempt), `Plan artifact ${artifact.name} exceeds the run's latest attempt`);
    requireValue(!plans.has(attempt), `Duplicate plan artifact ${artifact.name}`);
    plans.set(attempt, artifact);
  }
  requireValue(plans.size > 0, `Validation run ${run.id} has no source-bound plan artifact`);
  const attempt = Math.max(...plans.keys());
  const artifact = plans.get(attempt);
  requireValue(artifact.expired === false, `Newest plan artifact ${artifact.name} has expired`);
  return { plan_attempt: String(attempt), plan_artifact: artifact.name };
}

// attest binds the selected source run to this PR, head and current base via
// the source-bound plan that run's applicability job uploaded.
function attest({ event, pr, plan, sourceRunId, planAttempt, repository, workflow }) {
  const edited = editedSource(event);
  validatePlan(plan);
  const tier = planTier(plan);
  const changed = stateChange(pr, edited, tier === 'fast');
  requireValue(!changed, changed);
  requireValue(POSITIVE_ID.test(String(sourceRunId)) && POSITIVE_ID.test(String(planAttempt)), 'Missing selected validation source');
  const source = plan.source;
  for (const [actual, expected, label] of [
    [source.repository, repository, 'repository'],
    [source.workflow, workflow, 'workflow'],
    [source.pr, edited.number, 'PR number'],
    [source.head_sha, edited.headSha, 'head SHA'],
    ...(tier === 'fast' ? [] : [[source.base_sha, edited.baseSha, 'base SHA']]),
    [source.base_ref, edited.baseRef, 'base ref'],
    [source.run_id, String(sourceRunId), 'run'],
    [source.run_attempt, String(planAttempt), 'run attempt'],
  ]) {
    requireValue(actual === expected, `Validation source ${label} does not match this PR edit`);
  }
  return { run_id: source.run_id, base_sha: source.base_sha, tier };
}

async function github(path, { token, api = 'https://api.github.com' }) {
  const response = await fetch(`${api}${path}`, {
    headers: { accept: 'application/vnd.github+json', authorization: `Bearer ${token}`, 'x-github-api-version': '2022-11-28' },
  });
  requireValue(response.ok, `GitHub API ${path} returned ${response.status}`);
  return response.json();
}

async function paged(path, key, options) {
  const items = [];
  for (let page = 1; ; page += 1) {
    const separator = path.includes('?') ? '&' : '?';
    const body = await github(`${path}${separator}per_page=100&page=${page}`, options);
    requireValue(Array.isArray(body[key]), `GitHub API ${path} lacks ${key}`);
    items.push(...body[key]);
    if (body[key].length < 100 || items.length >= body.total_count) return items;
    requireValue(page < 10, `GitHub API ${path} exceeded the page limit`);
  }
}

function context(env) {
  const options = { token: env.GH_TOKEN, api: env.GITHUB_API_URL || undefined };
  requireValue(typeof options.token === 'string' && options.token.length > 0, 'Missing GH_TOKEN');
  const event = JSON.parse(fs.readFileSync(env.GITHUB_EVENT_PATH, 'utf8'));
  const edited = editedSource(event);
  return { options, event, edited, repo: env.GITHUB_REPOSITORY, currentRunId: env.GITHUB_RUN_ID };
}

// observe takes one snapshot per poll and loads jobs newest-first only until
// the first non-metadata start-time group, keeping API use small while
// inspecting all tied runs before deciding whether the source is unambiguous.
async function observe(checks, env, attested) {
  const { options, event, edited, repo, currentRunId } = context(env);
  const pr = await github(`/repos/${repo}/pulls/${edited.number}`, options);
  const current = await github(`/repos/${repo}/actions/runs/${currentRunId}`, options);
  const runs = await paged(`/repos/${repo}/actions/workflows/${current.workflow_id}/runs?event=pull_request&head_sha=${edited.headSha}`, 'workflow_runs', options);
  const jobsByRun = new Map();
  let selectedStart;
  for (const run of newestFirst(runs, edited.headSha, currentRunId)) {
    if (selectedStart !== undefined && chronology(run) < selectedStart) break;
    const jobs = await paged(`/repos/${repo}/actions/runs/${run.id}/jobs?filter=latest`, 'jobs', options);
    jobsByRun.set(String(run.id), jobs);
    if (classifyRun(run, jobs) !== 'metadata') selectedStart = chronology(run);
  }
  return checks.map((check) => decide({ event, pr, runs, jobsByRun, check, currentRunId, attested }));
}

function summarize(result, env) {
  const line = `${result.check}: ${result.outcome} - ${result.reason}`;
  process.stdout.write(`${JSON.stringify(result)}\n`);
  if (env.GITHUB_STEP_SUMMARY) {
    const rows = [
      ['Required check', result.check], ['Outcome', result.outcome], ['Reason', result.reason],
      ['PR', result.pr], ['PR head', result.head_sha], ['PR base', `${result.base_ref} @ ${result.base_sha}`],
      ['Validation run', result.source_run_url ?? 'none'], ['Validation job', result.source_job_url ?? 'none'],
    ];
    const table = rows.map(([key, value]) => `| ${key} | ${String(value).replaceAll('|', '&#124;')} |`).join('\n');
    fs.appendFileSync(env.GITHUB_STEP_SUMMARY, `### PR metadata carry-forward\n\n| Field | Value |\n|---|---|\n${table}\n\n`);
  }
  process.stdout.write(`::${result.outcome === 'success' ? 'notice' : 'error'} title=PR metadata carry-forward::${line}\n`);
}

function writeOutputs(outputs, env) {
  requireValue(typeof env.GITHUB_OUTPUT === 'string' && env.GITHUB_OUTPUT.length > 0, 'Missing GITHUB_OUTPUT');
  fs.appendFileSync(env.GITHUB_OUTPUT, Object.entries(outputs).map(([key, value]) => `${key}=${value}\n`).join(''));
}

// select waits for the newest validation run on the head and names the plan
// artifact that must attest it. A failed source still carries its failure.
async function select(env) {
  const deadline = Date.now() + Number(env.WAZA_CARRY_FORWARD_WAIT_SECONDS ?? DEFAULT_WAIT_SECONDS) * 1000;
  for (;;) {
    const results = await observe(REQUIRED_CHECKS, env);
    const pending = results.filter((result) => result.outcome === 'pending');
    if (pending.length === 0) {
      process.stdout.write(`${JSON.stringify(results)}\n`);
      const sources = new Set(results.map((result) => String(result.source_run_id ?? '')));
      const [first] = results;
      requireValue(sources.size === 1 && first.source_run_id !== undefined, `No single validation source: ${first.reason}`);
      const { options, repo } = context(env);
      const run = await github(`/repos/${repo}/actions/runs/${first.source_run_id}`, options);
      const artifacts = await paged(`/repos/${repo}/actions/runs/${first.source_run_id}/artifacts`, 'artifacts', options);
      const plan = planArtifact(run, artifacts);
      writeOutputs({ source_run_id: first.source_run_id, ...plan }, env);
      process.stdout.write(`Selected ${plan.plan_artifact} from run ${run.id} attempt ${run.run_attempt}\n`);
      return true;
    }
    requireValue(Date.now() < deadline, `Validation did not finish: ${pending.map((result) => result.check).join(', ')}`);
    process.stdout.write(`Waiting for validation: ${pending.map((result) => `${result.check} (${result.reason})`).join('; ')}\n`);
    await new Promise((resolve) => setTimeout(resolve, POLL_SECONDS * 1000));
  }
}

async function attestCommand(planPath, env) {
  const { options, event, edited, repo } = context(env);
  const pr = await github(`/repos/${repo}/pulls/${edited.number}`, options);
  const plan = JSON.parse(fs.readFileSync(planPath, 'utf8'));
  const attested = attest({ event, pr, plan, sourceRunId: env.SOURCE_RUN_ID, planAttempt: env.PLAN_ATTEMPT, repository: repo, workflow: env.GITHUB_WORKFLOW });
  writeOutputs(attested, env);
  process.stdout.write(`Attested validation run ${attested.run_id} for PR ${edited.number} at base ${attested.base_sha}\n`);
  return true;
}

async function verify(checks, env) {
  const attested = { run_id: env.ATTESTED_RUN_ID, base_sha: env.ATTESTED_BASE_SHA, tier: env.ATTESTED_TIER || 'full' };
  let results;
  if (!POSITIVE_ID.test(attested.run_id ?? '') || !SHA.test(attested.base_sha ?? '') || !['fast', 'full'].includes(attested.tier)) {
    const { edited } = context(env);
    results = checks.map((check) => ({ outcome: 'failure', check, reason: 'No attested validation source for this PR and base', pr: edited.number, head_sha: edited.headSha, base_ref: edited.baseRef, base_sha: edited.baseSha }));
  } else {
    results = await observe(checks, env, attested);
  }
  for (const result of results) summarize(result.outcome === 'pending' ? { ...result, outcome: 'failure', reason: `${result.reason} (not complete)` } : result, env);
  return results.every((result) => result.outcome === 'success');
}

async function main(args, env = process.env) {
  const [command, ...rest] = args;
  if (command === 'select' && rest.length === 0) return select(env);
  if (command === 'attest' && rest.length === 1) return attestCommand(rest[0], env);
  if (command === 'verify' && rest.length > 0 && rest.every((check) => REQUIRED_CHECKS.includes(check))) return verify(rest, env);
  throw new CarryForwardError('Usage: pr-metadata-carry-forward.cjs select | attest PLAN | verify CHECK...');
}

if (require.main === module) {
  main(process.argv.slice(2)).then((passed) => {
    if (!passed) process.exitCode = 1;
  }, (error) => {
    process.stderr.write(`PR metadata carry-forward: ${error.message}\n`);
    process.exitCode = 1;
  });
}

module.exports = { REQUIRED_CHECKS, VALIDATION_MARKER, attest, classifyRun, decide, fastName, main, planArtifact };
