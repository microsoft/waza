'use strict';

// A body- or title-only PR edit starts a new Go Build and Test run on the same
// head. Branch rules evaluate required checks from that newest run, so the
// metadata run re-reports each required check from the latest validation run
// of the same workflow and head. It never validates anything itself: missing,
// failed, cancelled or still-running validation is reported as a failure.

const fs = require('node:fs');
const { prEventMode } = require('./pr-completeness.cjs');

const REQUIRED_CHECKS = Object.freeze(['Lint', 'ubuntu-latest', 'windows-latest', 'completeness / PR completeness']);
// Only validation runs execute the plan job; metadata runs record it skipped
// under the bare caller name.
const VALIDATION_MARKER = 'pr-scope / Determine source-bound PR applicability';
const METADATA_MARKER = 'pr-scope';
const POLL_SECONDS = 60;
const DEFAULT_WAIT_SECONDS = 100 * 60;

class CarryForwardError extends Error {}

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

// decide is pure: it receives the event, a fresh PR snapshot, the workflow's
// runs for the head and each run's latest-attempt jobs.
function decide({ event, pr, runs, jobsByRun, check, currentRunId }) {
  requireValue(REQUIRED_CHECKS.includes(check), `Unknown required check ${JSON.stringify(check)}`);
  requireValue(prEventMode(event) === 'metadata', 'Only a body- or title-only PR edit may carry validation forward');
  const headSha = event.pull_request?.head?.sha;
  const baseRef = event.pull_request?.base?.ref;
  requireValue(typeof headSha === 'string' && /^[0-9a-f]{40}$/.test(headSha), 'Missing edited PR head');
  requireValue(typeof baseRef === 'string' && baseRef.length > 0, 'Missing edited PR base');
  const result = (outcome, reason, extra = {}) => ({ outcome, check, reason, head_sha: headSha, base_ref: baseRef, ...extra });
  if (pr?.state !== 'open') return result('failure', 'PR is no longer open');
  if (pr?.head?.sha !== headSha) return result('failure', 'PR head moved after the edit; the new head must validate');
  if (pr?.base?.ref !== baseRef) return result('failure', 'PR base changed after the edit; the retarget must validate');

  const candidates = runs
    .filter((run) => String(run.id) !== String(currentRunId) && run.event === 'pull_request' && run.head_sha === headSha)
    .sort((a, b) => b.run_number - a.run_number);
  for (const run of candidates) {
    const jobs = jobsByRun.get(String(run.id));
    requireValue(Array.isArray(jobs), `Missing jobs for run ${run.id}`);
    const kind = classifyRun(run, jobs);
    if (kind === 'metadata') continue;
    const source = { source_run_id: run.id, source_run_url: run.html_url, source_run_attempt: run.run_attempt };
    if (kind === 'unknown') return result('pending', 'Newest run has not yet reported whether it validates', source);
    const job = jobs.find((candidate) => candidate.name === check);
    if (!job) {
      return run.status === 'completed' ?
        result('failure', 'Latest validation run did not report this required check', source) :
        result('pending', 'Latest validation run has not started this required check', source);
    }
    const detail = { ...source, source_job_url: job.html_url, source_conclusion: job.conclusion };
    if (job.status !== 'completed') return result('pending', 'Latest validation run is still running this required check', detail);
    return job.conclusion === 'success' ?
      result('success', 'Latest validation run passed this required check on the same head', detail) :
      result('failure', `Latest validation run concluded ${job.conclusion}`, detail);
  }
  return result('failure', 'No validation run exists for this PR head');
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

// observe takes one snapshot per poll and loads jobs newest-first only until
// the first run that is not a metadata run, keeping API use small.
async function observe(checks, env) {
  const options = { token: env.GH_TOKEN, api: env.GITHUB_API_URL || undefined };
  requireValue(typeof options.token === 'string' && options.token.length > 0, 'Missing GH_TOKEN');
  const repo = env.GITHUB_REPOSITORY;
  const currentRunId = env.GITHUB_RUN_ID;
  const event = JSON.parse(fs.readFileSync(env.GITHUB_EVENT_PATH, 'utf8'));
  const headSha = event.pull_request?.head?.sha;
  const pr = await github(`/repos/${repo}/pulls/${event.pull_request?.number}`, options);
  const current = await github(`/repos/${repo}/actions/runs/${currentRunId}`, options);
  const runs = await paged(`/repos/${repo}/actions/workflows/${current.workflow_id}/runs?event=pull_request&head_sha=${headSha}`, 'workflow_runs', options);
  const jobsByRun = new Map();
  const candidates = runs
    .filter((run) => run.head_sha === headSha && String(run.id) !== String(currentRunId))
    .sort((a, b) => b.run_number - a.run_number);
  for (const run of candidates) {
    const jobs = await paged(`/repos/${repo}/actions/runs/${run.id}/jobs?filter=latest`, 'jobs', options);
    jobsByRun.set(String(run.id), jobs);
    if (classifyRun(run, jobs) !== 'metadata') break;
  }
  return checks.map((check) => decide({ event, pr, runs, jobsByRun, check, currentRunId }));
}

function summarize(result, env) {
  const line = `${result.check}: ${result.outcome} - ${result.reason}`;
  process.stdout.write(`${JSON.stringify(result)}\n`);
  if (env.GITHUB_STEP_SUMMARY) {
    const rows = [
      ['Required check', result.check], ['Outcome', result.outcome], ['Reason', result.reason],
      ['PR head', result.head_sha], ['PR base', result.base_ref],
      ['Validation run', result.source_run_url ?? 'none'], ['Validation job', result.source_job_url ?? 'none'],
    ];
    const table = rows.map(([key, value]) => `| ${key} | ${String(value).replaceAll('|', '&#124;')} |`).join('\n');
    fs.appendFileSync(env.GITHUB_STEP_SUMMARY, `### PR metadata carry-forward\n\n| Field | Value |\n|---|---|\n${table}\n\n`);
  }
  process.stdout.write(`::${result.outcome === 'success' ? 'notice' : 'error'} title=PR metadata carry-forward::${line}\n`);
}

async function main(args, env = process.env) {
  const [command, ...checks] = args;
  requireValue(['wait', 'verify'].includes(command) && checks.length > 0, 'Usage: pr-metadata-carry-forward.cjs wait|verify CHECK...');
  const deadline = Date.now() + Number(env.WAZA_CARRY_FORWARD_WAIT_SECONDS ?? DEFAULT_WAIT_SECONDS) * 1000;
  for (;;) {
    const results = await observe(checks, env);
    const pending = results.filter((result) => result.outcome === 'pending');
    if (command === 'wait' && (pending.length === 0 || Date.now() >= deadline)) {
      // wait only orders the carry-forward after validation; verify decides.
      process.stdout.write(`${JSON.stringify(results)}\n`);
      return true;
    }
    if (command === 'verify') {
      for (const result of results) summarize(result.outcome === 'pending' ? { ...result, outcome: 'failure', reason: `${result.reason} (not complete)` } : result, env);
      return results.every((result) => result.outcome === 'success');
    }
    process.stdout.write(`Waiting for validation: ${pending.map((result) => `${result.check} (${result.reason})`).join('; ')}\n`);
    await new Promise((resolve) => setTimeout(resolve, POLL_SECONDS * 1000));
  }
}

if (require.main === module) {
  main(process.argv.slice(2)).then((passed) => {
    if (!passed) process.exitCode = 1;
  }, (error) => {
    process.stderr.write(`PR metadata carry-forward: ${error.message}\n`);
    process.exitCode = 1;
  });
}

module.exports = { REQUIRED_CHECKS, VALIDATION_MARKER, classifyRun, decide, main };
