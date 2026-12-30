'use strict';

const fs = require('node:fs');
const path = require('node:path');
const {
  REPO,
  createRequestBudget,
  paginateWithCap,
  priorReports,
  publishIssue,
  request,
  safeOutputItems,
  sanitizeBranch,
  sanitizeText,
  tableCell,
  sha256,
  writesEnabled,
} = require('./waza-automation-report.cjs');

// Runs per monitored workflow in the lookback; comment-triggered workflows can exceed 100.
const RUN_CAP = 1000;
// Check runs, statuses and reviews per PR; sharded, rerun or long-reviewed PRs pass 100.
const CHECK_CAP = 1000;
const WORKFLOW_PATH = '.github/workflows/waza-watchdog.lock.yml';
const WRITE_VAR = 'WAZA_WATCHDOG_WRITES';
const TITLE_PREFIX = '[machine-watchdog] ';
const LABELS = ['automated-analysis', 'type:infrastructure'];
const HOURS = 3600 * 1000;
const DAYS = 24 * HOURS;
const REQUIRED_JOBS = new Map([
  ['.github/workflows/waza-planner.lock.yml', 'apply_release_plan'],
  [WORKFLOW_PATH, 'publish_watchdog_report'],
  ['.github/workflows/waza-ci-coach.lock.yml', 'publish_ci_coach_report'],
]);
const FIXED = new Set(['.github/workflows/waza-decide.yml', '.github/workflows/pr-feedback-reflection.yml']);
const OWNERS = new Set(['shayne', 'unassigned']);
const RUN_FAILED = new Set(['failure', 'timed_out', 'startup_failure']);
const ISSUE_CAP = 500;
// GitHub allows 50 blocked-by dependencies per issue; the cap only bounds a misbehaving response.
const BLOCKER_CAP = 100;
const BRANCH_CAP = 1000;
const VERSION = /^v(?:0|[1-9]\d*)\.(?:0|[1-9]\d*)\.(?:0|[1-9]\d*)$/;
const CRON_GAP_CACHE = new Map();

const link = suffix => `https://github.com/${REPO.owner}/${REPO.repo}/${suffix}`;
const ageHours = (now, timestamp) => {
  const time = typeof timestamp === 'number' ? timestamp : Date.parse(timestamp);
  return Math.max(0, (now.getTime() - time) / HOURS);
};
const names = issue => (issue.labels ?? []).map(label => label.name);
const escalation = (age, threshold) => Math.min(3, Math.max(0, Math.floor(Math.log2(Math.max(1, age / threshold)))));

function finding(kind, fingerprint, subject, evidence, age, extra = {}) {
  return { kind, fingerprint, subject, evidence, age_hours: Number(age.toFixed(2)), ...extra };
}

function cronValues(field, min, max, namesMap = {}) {
  const values = new Set();
  for (const part of field.split(',')) {
    const match = /^(\*|(\d+|[A-Z]{3})(?:-(\d+|[A-Z]{3}))?)(?:\/(\d+))?$/.exec(part.toUpperCase());
    if (!match) throw new Error(`Invalid cron field: ${field}`);
    const step = match[4] === undefined ? 1 : Number(match[4]);
    if (!Number.isSafeInteger(step) || step < 1) throw new Error(`Invalid cron step: ${field}`);
    if (match[1] === '*') {
      for (let value = min; value <= max; value += step) values.add(value);
      continue;
    }
    const resolve = token => (/^\d+$/.test(token) ? Number(token) : namesMap[token]);
    const start = resolve(match[2]);
    // A stepped single value (20/15) runs from that value through the end of the field.
    const end = match[3] !== undefined ? resolve(match[3]) : match[4] !== undefined ? max : start;
    if (!Number.isSafeInteger(start) || !Number.isSafeInteger(end) || start < min || end > max || start > end) {
      throw new Error(`Invalid cron field: ${field}`);
    }
    for (let value = start; value <= end; value += step) values.add(value);
  }
  return values;
}

// Accepts one cron expression or every entry of a workflow's schedule; the gap is over their union.
// Returns null when the 800-day horizon holds fewer than two occurrences (for example 29 February).
function maxCronGap(expressions) {
  const list = Array.isArray(expressions) ? expressions : [expressions];
  const key = list.join('\n');
  if (CRON_GAP_CACHE.has(key)) return CRON_GAP_CACHE.get(key);
  const matchers = list.map(cronMatcher);
  const start = Date.UTC(2024, 0, 1);
  let previous = null;
  let largest = 0;
  let occurrences = 0;
  for (let minute = start; minute < start + 800 * DAYS; minute += 60 * 1000) {
    const date = new Date(minute);
    if (!matchers.some(matches => matches(date))) continue;
    occurrences += 1;
    if (previous !== null) largest = Math.max(largest, minute - previous);
    previous = minute;
  }
  const gapHours = occurrences < 2 ? null : largest / HOURS;
  CRON_GAP_CACHE.set(key, gapHours);
  return gapHours;
}

function cronMatcher(expression) {
  const fields = expression.trim().split(/\s+/);
  if (fields.length !== 5) throw new Error(`Invalid cron expression: ${expression}`);
  const monthNames = { JAN: 1, FEB: 2, MAR: 3, APR: 4, MAY: 5, JUN: 6, JUL: 7, AUG: 8, SEP: 9, OCT: 10, NOV: 11, DEC: 12 };
  const dayNames = { SUN: 0, MON: 1, TUE: 2, WED: 3, THU: 4, FRI: 5, SAT: 6 };
  const minutes = cronValues(fields[0], 0, 59);
  const hours = cronValues(fields[1], 0, 23);
  const dom = cronValues(fields[2], 1, 31);
  const month = cronValues(fields[3], 1, 12, monthNames);
  const dow = cronValues(fields[4], 0, 6, dayNames);
  const domWildcard = fields[2] === '*';
  const dowWildcard = fields[4] === '*';
  const matches = date => {
    const day = date.getUTCDate();
    const weekday = date.getUTCDay();
    const dayMatch = domWildcard && dowWildcard ? true :
      !domWildcard && !dowWildcard ? dom.has(day) || dow.has(weekday) :
        !domWildcard ? dom.has(day) : dow.has(weekday);
    return month.has(date.getUTCMonth() + 1) && dayMatch &&
      hours.has(date.getUTCHours()) && minutes.has(date.getUTCMinutes());
  };
  return matches;
}

// Reads every cron entry of the first `schedule:` block. Comments and blank lines are skipped. A timezone field
// returns null, so the schedule check is skipped rather than measured in UTC.
function scheduleFromYaml(text) {
  const lines = text.replace(/\r\n/g, '\n').split('\n');
  const key = /^\s+["']?schedule["']?\s*:\s*(.*)$/;
  const start = lines.findIndex(line => key.test(line));
  if (start < 0) return null;
  const inline = key.exec(lines[start])[1].replace(/\s#.*$/, '').trim();
  if (inline.startsWith('[')) {
    // A flow sequence, possibly wrapped across lines: [{cron: "..."}, ...].
    let flow = inline;
    for (let next = start + 1; !flow.includes(']') && next < lines.length; next += 1) flow += ` ${lines[next].replace(/\s#.*$/, '').trim()}`;
    if (!flow.includes(']')) return null;
    if (/["']?timezone["']?\s*:/.test(flow)) return null;
    const crons = [...flow.matchAll(/["']?cron["']?\s*:\s*(?:"([^"]*)"|'([^']*)'|([^,}\]]+))/g)]
      .map(match => (match[1] ?? match[2] ?? match[3]).trim());
    return crons.length ? crons : null;
  }
  if (inline) return null;
  const indent = lines[start].search(/\S/);
  const crons = [];
  for (const line of lines.slice(start + 1)) {
    if (!line.trim() || line.trim().startsWith('#')) continue;
    // YAML allows sequence entries at the key's own indentation.
    const depth = line.search(/\S/);
    if (depth < indent || (depth === indent && !/^\s*-/.test(line))) break;
    // Quoted scalars are read whole (cron lists contain commas); a comment never counts as a key.
    const code = line.replace(/"[^"]*"|'[^']*'/g, quoted => quoted.replace(/#/g, ' ')).replace(/\s#.*$/, '');
    if (/["']?timezone["']?\s*:/.test(code)) return null;
    // Only a flow mapping ends a plain scalar at a comma; block plain scalars keep cron lists whole.
    const cron = (/^\s*(?:-\s*)?\{/.test(line) ?
      /^\s*(?:-\s*)?\{\s*["']?cron["']?\s*:\s*(?:"([^"]*)"|'([^']*)'|([^#,}]+))/ :
      /^\s*(?:-\s*)?["']?cron["']?\s*:\s*(?:"([^"]*)"|'([^']*)'|([^#]+))/).exec(line);
    if (cron) crons.push((cron[1] ?? cron[2] ?? cron[3]).trim());
  }
  return crons.length ? crons : null;
}

async function listWorkflowFile(github, budget, workflowPath) {
  try {
    const { data } = await request(github, budget, 'GET /repos/{owner}/{repo}/contents/{path}',
      { ...REPO, path: workflowPath, ref: 'main' });
    if (data?.encoding !== 'base64' || typeof data.content !== 'string') throw new Error(`Unsupported workflow content: ${workflowPath}`);
    return Buffer.from(data.content.replace(/\s/g, ''), 'base64').toString('utf8');
  } catch (error) {
    if (error.status === 404) return null;
    throw error;
  }
}

async function workflowInventory(github, budget) {
  const workflows = await paginateWithCap(github, budget, 'GET /repos/{owner}/{repo}/actions/workflows',
    REPO, 100, response => response.data.workflows);
  const monitored = workflows.filter(workflow =>
    workflow.path?.endsWith('.lock.yml') || FIXED.has(workflow.path));
  const inventory = [];
  for (const workflow of monitored) {
    const source = await listWorkflowFile(github, budget, workflow.path);
    inventory.push({ ...workflow, cron: source ? scheduleFromYaml(source) : null, missing: source === null });
  }
  return inventory;
}

async function runsForWorkflow(github, budget, workflow, cutoff) {
  return paginateWithCap(github, budget, 'GET /repos/{owner}/{repo}/actions/workflows/{workflow_id}/runs',
    { ...REPO, workflow_id: workflow.id, created: `>=${cutoff.toISOString()}` }, RUN_CAP,
    response => response.data.workflow_runs);
}

async function latestScheduledRun(github, budget, workflow) {
  const { data } = await request(github, budget,
    'GET /repos/{owner}/{repo}/actions/workflows/{workflow_id}/runs',
    { ...REPO, workflow_id: workflow.id, event: 'schedule', per_page: 1, page: 1 });
  if (!Array.isArray(data?.workflow_runs) || data.workflow_runs.length > 1) {
    throw new Error(`Unexpected latest schedule response for ${workflow.path}.`);
  }
  return data.workflow_runs[0] ?? null;
}

async function jobsForAttempt(github, budget, run) {
  return paginateWithCap(github, budget, 'GET /repos/{owner}/{repo}/actions/runs/{run_id}/attempts/{attempt_number}/jobs',
    { ...REPO, run_id: run.id, attempt_number: run.run_attempt }, 100, response => response.data.jobs);
}

function effectFindings(workflow, run, jobs, now) {
  if (!workflow.path?.endsWith('.lock.yml') && !FIXED.has(workflow.path)) return [];
  if (run.conclusion === 'cancelled') return [];
  const base = `run:${workflow.path}:${run.id}:${run.run_attempt}`;
  const evidence = link(`actions/runs/${run.id}/attempts/${run.run_attempt}`);
  if (run.status !== 'completed') {
    // Waiting states (queued, pending, waiting, requested) stall after 2h; a running attempt after 3h.
    const threshold = run.status === 'in_progress' ? 3 : 2;
    const age = ageHours(now, run.run_started_at ?? run.created_at);
    return age > threshold ? [finding('run-stalled', `${base}:stalled:${run.status}`, evidence, evidence, age, { workflow: workflow.path })] : [];
  }
  if (run.conclusion === 'action_required') {
    return [finding('action-required', `${base}:action-required`, evidence, evidence,
      ageHours(now, run.updated_at ?? run.created_at), { workflow: workflow.path })];
  }
  const agent = jobs.find(job => job.name === 'agent');
  const detection = jobs.find(job => job.name === 'detection');
  if (agent?.conclusion === 'skipped') {
    // An `if:` gate (for example a dispatch from a non-main ref) skips the agent without an incident.
    return RUN_FAILED.has(run.conclusion) ? [finding('run-failed', `${base}:failed`, evidence, evidence,
      ageHours(now, run.updated_at ?? run.created_at), { workflow: workflow.path })] : [];
  }
  if (agent && agent.conclusion !== 'success') {
    return [finding('agent-failed', `${base}:agent-failed`, evidence, evidence,
      ageHours(now, run.updated_at ?? run.created_at), { workflow: workflow.path })];
  }
  if (detection && detection.conclusion !== 'success') {
    return [finding('detection-blocked', `${base}:detection-blocked`, evidence, evidence,
      ageHours(now, run.updated_at ?? run.created_at), { workflow: workflow.path })];
  }
  const required = REQUIRED_JOBS.get(workflow.path);
  if (!required || agent?.conclusion !== 'success' || detection?.conclusion !== 'success') {
    return ['failure', 'timed_out', 'startup_failure'].includes(run.conclusion) ?
      [finding('run-failed', `${base}:failed`, evidence, evidence,
        ageHours(now, run.updated_at ?? run.created_at), { workflow: workflow.path })] : [];
  }
  const publisher = jobs.find(job => job.name === required);
  if (!publisher) return [finding('publisher-missing', `${base}:publisher-missing`, evidence, evidence,
    ageHours(now, run.updated_at ?? run.created_at), { workflow: workflow.path })];
  if (publisher.conclusion === 'skipped') return [finding('publisher-not-called', `${base}:publisher-not-called`,
    evidence, evidence, ageHours(now, run.updated_at ?? run.created_at), { workflow: workflow.path })];
  if (publisher.conclusion !== 'success') return [finding('publisher-failed', `${base}:publisher-failed`,
    evidence, evidence, ageHours(now, run.updated_at ?? run.created_at), { workflow: workflow.path })];
  if (['failure', 'timed_out', 'startup_failure'].includes(run.conclusion)) {
    return [finding('run-failed', `${base}:failed`, evidence, evidence,
      ageHours(now, run.updated_at ?? run.created_at), { workflow: workflow.path })];
  }
  return [];
}

async function issueEvents(github, budget, number) {
  return paginateWithCap(github, budget, 'GET /repos/{owner}/{repo}/issues/{issue_number}/events',
    { ...REPO, issue_number: number }, 100, response => response.data);
}

// Native `blocked_by` dependencies only; an issue merely mentioned in prose does not block.
// A malformed summary fails the run; an absent one is read from the dependencies endpoint.
async function openBlockers(github, budget, issue) {
  const summary = issue.issue_dependencies_summary;
  if (summary !== undefined && summary !== null) {
    const total = summary.total_blocked_by;
    if (!Number.isSafeInteger(total) || total < 0) throw new Error(`Invalid dependency summary for issue #${issue.number}.`);
    if (total === 0) return [];
  }
  const blockers = await paginateWithCap(github, budget, 'GET /repos/{owner}/{repo}/issues/{issue_number}/dependencies/blocked_by',
    { ...REPO, issue_number: issue.number }, BLOCKER_CAP);
  return blockers.filter(blocker => blocker?.state === 'open' && Number.isSafeInteger(blocker.number))
    .map(blocker => blocker.number);
}

async function issueAndPullInventory(github, budget) {
  const params = { ...REPO, state: 'open', sort: 'created', direction: 'asc' };
  const issues = await paginateWithCap(github, budget, 'GET /repos/{owner}/{repo}/issues', params, ISSUE_CAP);
  if (issues.length >= 100) {
    // Offset pages can skip an item when another closes mid-read; a second identical read must agree.
    const again = await paginateWithCap(github, budget, 'GET /repos/{owner}/{repo}/issues', params, ISSUE_CAP);
    const key = list => JSON.stringify(list.map(item => [item.number, item.updated_at, names(item).sort()]));
    if (key(again) !== key(issues)) throw new Error('Open issue inventory changed during pagination.');
  }
  const pulls = issues.filter(item => item.pull_request).map(item => item.number);
  const pullDetails = [];
  for (const number of pulls) {
    const { data } = await request(github, budget, 'GET /repos/{owner}/{repo}/pulls/{pull_number}',
      { ...REPO, pull_number: number });
    // A PR closed after the inventory read is no longer stalled and no longer holds its branch.
    if (data?.state === 'open') pullDetails.push(data);
  }
  return { issues: issues.filter(item => !item.pull_request), pulls: pullDetails };
}

async function combinedCIState(github, budget, sha) {
  const checks = await paginateWithCap(github, budget, 'GET /repos/{owner}/{repo}/commits/{ref}/check-runs',
    { ...REPO, ref: sha }, CHECK_CAP, response => response.data.check_runs);
  const statuses = await paginateWithCap(github, budget, 'GET /repos/{owner}/{repo}/commits/{ref}/status',
    { ...REPO, ref: sha }, CHECK_CAP, response => response.data.statuses);
  const states = checks.map(check => check.conclusion ?? check.status);
  states.push(...statuses.map(status => status.state));
  if (states.length === 0) return 'absent';
  if (states.some(state => ['failure', 'timed_out', 'cancelled', 'action_required', 'error', 'stale'].includes(state))) return 'failing';
  if (states.some(state => ['queued', 'in_progress', 'pending', 'waiting', 'requested'].includes(state))) return 'pending';
  return states.every(state => ['success', 'neutral', 'skipped'].includes(state)) ? 'passing' : 'pending';
}

async function commitStatuses(github, budget, sha) {
  return paginateWithCap(github, budget, 'GET /repos/{owner}/{repo}/commits/{ref}/status',
    { ...REPO, ref: sha }, CHECK_CAP, response => response.data.statuses);
}

// Required status contexts for main from the branch rules; a PR missing one is not waiting only on review.
async function requiredContexts(github, budget) {
  try {
    const { data } = await request(github, budget, 'GET /repos/{owner}/{repo}/rules/branches/{branch}', { ...REPO, branch: 'main' });
    if (!Array.isArray(data)) throw new Error('Unexpected branch rules response.');
    return [...new Set(data.filter(rule => rule.type === 'required_status_checks')
      .flatMap(rule => rule.parameters?.required_status_checks ?? []).filter(check => check.context)
      .map(check => JSON.stringify([check.context, check.integration_id ?? null])))].map(key => JSON.parse(key));
  } catch (error) {
    if (error.status === 404) return [];
    throw error;
  }
}

async function reviewsFor(github, budget, number) {
  return paginateWithCap(github, budget, 'GET /repos/{owner}/{repo}/pulls/{pull_number}/reviews',
    { ...REPO, pull_number: number }, CHECK_CAP, response => response.data);
}

async function branchInventory(github, budget) {
  const branches = [];
  for (const prefix of ['refs/heads/squad/', 'refs/heads/copilot/']) {
    let after = null;
    for (let page = 1; ; page += 1) {
      budget.consume('GraphQL repository.refs');
      const response = await github.graphql(`query($owner: String!, $repo: String!, $prefix: String!, $after: String) {
        repository(owner: $owner, name: $repo) {
          refs(refPrefix: $prefix, first: 100, after: $after) {
            pageInfo { hasNextPage endCursor }
            nodes { name target { ... on Commit { oid committedDate } } }
          }
        }
      }`, { ...REPO, prefix, after });
      const refs = response.repository?.refs;
      if (!refs || !Array.isArray(refs.nodes)) throw new Error('Unexpected branches page shape.');
      if (branches.length + refs.nodes.length >= BRANCH_CAP) throw new Error(`Pagination cap ${BRANCH_CAP} reached for branches.`);
      branches.push(...refs.nodes.map(node => ({ ...node, name: `${prefix.slice('refs/heads/'.length)}${node.name}` })));
      if (!refs.pageInfo.hasNextPage) break;
      if (page >= BRANCH_CAP / 100 || refs.nodes.length === 0) throw new Error('Branch pagination cap reached.');
      after = refs.pageInfo.endCursor;
    }
  }
  return branches;
}

async function buildWatchdogDigest(github, now = new Date(), budget = createRequestBudget(), known = new Set()) {
  const findings = [];
  const workflows = await workflowInventory(github, budget);
  const runCutoff = new Date(now.getTime() - 80 * HOURS);
  const latestSchedules = new Map();
  for (const workflow of workflows) {
    if (workflow.missing && workflow.state === 'active') {
      findings.push(finding('workflow-orphan', `orphan:${workflow.path}`, link(`tree/main`), link(`actions/workflows`), 0,
        { workflow: workflow.path }));
    }
    if (workflow.state === 'disabled_inactivity') {
      findings.push(finding('workflow-disabled-inactivity', `disabled:${workflow.path}:${workflow.updated_at}`,
        link(`actions/workflows`), link(`actions/workflows`), ageHours(now, workflow.updated_at), { workflow: workflow.path }));
    }
    if (workflow.state !== 'active') continue;
    const gap = workflow.cron ? maxCronGap(workflow.cron) : null;
    const scheduleThreshold = gap === null ? 0 : gap + 24;
    const runs = await runsForWorkflow(github, budget, workflow, runCutoff);
    const recentRuns = runs.filter(run => Date.parse(run.created_at) >= runCutoff.getTime());
    const latestSchedule = workflow.cron ? await latestScheduledRun(github, budget, workflow) : null;
    if (workflow.cron) latestSchedules.set(workflow.path, latestSchedule);
    // Comment-triggered workflows create many if-skipped runs; they cannot hold an incident, so no job read.
    for (const run of recentRuns.filter(item => item.conclusion !== 'skipped')) {
      const jobs = await jobsForAttempt(github, budget, run);
      findings.push(...effectFindings(workflow, run, jobs, now));
    }
    if (gap !== null) {
      const latest = latestSchedule;
      const threshold = scheduleThreshold;
      const last = latest ? Date.parse(latest.created_at) : null;
      const registeredAt = Date.parse(workflow.created_at);
      // Without a scheduled run, only a workflow registered for longer than the threshold has missed one.
      const age = last ? ageHours(now, last) : Number.isNaN(registeredAt) ? null : ageHours(now, registeredAt);
      if (age !== null && age > threshold) {
        const bucket = escalation(age, threshold);
        findings.push(finding('schedule-missed',
          `schedule:${workflow.path}:${latest?.id ?? 'none'}:${bucket}`, link(`actions/workflows`),
          latest ? link(`actions/runs/${latest.id}`) : link(`actions/workflows`), age, {
            workflow: workflow.path,
            last_run_id: latest?.id ?? null,
          }));
      }
    }
  }

  const { issues, pulls } = await issueAndPullInventory(github, budget);
  const dependencyBlocked = [];
  for (const issue of issues) {
    const labels = names(issue);
    if (labels.includes('release:ready')) {
      const events = await issueEvents(github, budget, issue.number);
      const labeled = events.filter(event => event.event === 'labeled' && event.label?.name === 'release:ready')
        .sort((a, b) => Date.parse(b.created_at) - Date.parse(a.created_at))[0];
      const version = /^Release (v\d+\.\d+\.\d+)$/.exec(issue.title)?.[1];
      if (labeled && version && VERSION.test(version) && ageHours(now, labeled.created_at) >= 24) {
        let release = null;
        try {
          ({ data: release } = await request(github, budget, 'GET /repos/{owner}/{repo}/releases/tags/{tag}',
            { ...REPO, tag: version }));
        } catch (error) {
          if (error.status !== 404) throw error;
        }
        if (!release || release.draft) {
          const age = ageHours(now, labeled.created_at);
          const bucket = escalation(age, 24);
          findings.push(finding('release-ready-stalled', `release-ready:#${issue.number}:${labeled.created_at}:${bucket}`,
            link(`issues/${issue.number}`), link(`releases/tag/${version}`), age));
        }
      }
    }
    const stalled = ['agent:blocked', 'agent:needs-decision'].filter(label => labels.includes(label));
    if (stalled.length && ageHours(now, issue.updated_at) >= 7 * 24) {
      const blockers = await openBlockers(github, budget, issue);
      // Waiting on an open native blocker is a dependency, not a stalled decision.
      if (blockers.length) {
        dependencyBlocked.push({ issue: issue.number, blocked_by: blockers });
        continue;
      }
      const age = ageHours(now, issue.updated_at);
      const bucket = escalation(age, 7 * 24);
      for (const label of stalled) {
        findings.push(finding('decision-stalled', `stale:${label}:#${issue.number}:${issue.updated_at}:${bucket}`,
          link(`issues/${issue.number}`), link(`issues/${issue.number}#issue-events`), age));
      }
    }
  }

  // Only same-repository heads hold an upstream branch or can be the registry-sync PR.
  const sameRepo = pull => pull.head?.repo?.full_name === `${REPO.owner}/${REPO.repo}`;
  const openByHead = new Set(pulls.filter(sameRepo).map(pull => sanitizeBranch(pull.head?.ref)).filter(Boolean));
  let required = null;
  for (const pull of pulls) {
    const age = ageHours(now, pull.created_at);
    const sha = pull.head?.sha;
    const base = pull.base?.ref;
    const registry = sameRepo(pull) && /^release\/v(?:0|[1-9]\d*)\.(?:0|[1-9]\d*)\.(?:0|[1-9]\d*)$/.test(pull.head?.ref ?? '');
    if (registry && base === 'main' && age >= 24 && /^[0-9a-f]{40}$/.test(sha ?? '')) {
      const state = await combinedCIState(github, budget, sha);
      findings.push(finding('registry-pr-stalled', `registry-pr:#${pull.number}:${sha}:${state}`,
        link(`pull/${pull.number}`), link(`pull/${pull.number}/checks`), age, { ci_state: state }));
    } else if (!registry && !pull.draft && base === 'main' && age >= 48 && /^[0-9a-f]{40}$/.test(sha ?? '')) {
      // Checks and commit statuses must both be green before a PR counts as waiting only on review.
      // Statuses are read only after every check passed, so non-green PRs cost no extra request.
      const checks = await paginateWithCap(github, budget, 'GET /repos/{owner}/{repo}/commits/{ref}/check-runs',
        { ...REPO, ref: sha }, CHECK_CAP, response => response.data.check_runs);
      const checksPassed = checks.length > 0 && checks.every(check =>
        check.status === 'completed' && ['success', 'neutral', 'skipped'].includes(check.conclusion));
      let allPassed = false;
      if (checksPassed) {
        const statuses = await commitStatuses(github, budget, sha);
        required ??= await requiredContexts(github, budget);
        // A rule restricted to an app (integration_id) is satisfied only by that app's check.
        const satisfied = ([context, app]) => checks.some(check => check.name === context && (app === null || check.app?.id === app)) ||
          (app === null && statuses.some(status => status.context === context && status.state === 'success'));
        allPassed = statuses.every(status => status.state === 'success') && required.every(satisfied);
      }
      const reviews = await reviewsFor(github, budget, pull.number);
      // Only a resolved, mergeable state can be waiting on review alone; behind, dirty and the asynchronous
      // unknown state are withheld until a later run sees them resolved.
      if (allPassed && ['blocked', 'clean', 'unstable', 'has_hooks'].includes(pull.mergeable_state)) {
        // Stale reviews are dismissed on push and the last push needs its own review, so bind to the head.
        const reviewed = reviews.some(review => review.user?.login && review.user.type !== 'Bot' &&
          review.user.login !== pull.user?.login && review.state !== 'DISMISSED' && review.commit_id === sha);
        if (!reviewed) findings.push(finding('pr-unreviewed', `pr-unreviewed:#${pull.number}:${sha}`,
          link(`pull/${pull.number}`), link(`pull/${pull.number}/checks`), age));
      }
      const latest = new Map();
      for (const review of reviews.sort((a, b) => a.id - b.id)) {
        // Only approvals, change requests and dismissals change a reviewer's blocking decision.
        if (review.user?.login && ['APPROVED', 'CHANGES_REQUESTED', 'DISMISSED'].includes(review.state)) {
          latest.set(review.user.login, review);
        }
      }
      // A push after the change request hands the PR back to its reviewer, so only a request on the
      // current head is idle on the author.
      for (const stale of [...latest.values()].filter(review => review.state === 'CHANGES_REQUESTED' &&
        review.commit_id === sha && ageHours(now, review.submitted_at) >= 7 * 24)) {
        const reviewAge = ageHours(now, stale.submitted_at);
        const bucket = escalation(reviewAge, 7 * 24);
        findings.push(finding('pr-changes-requested-idle',
          `pr-cr:#${pull.number}:${sha}:${stale.id}:${bucket}`, link(`pull/${pull.number}`), link(`pull/${pull.number}/files`), reviewAge));
      }
    }
  }

  const branches = await branchInventory(github, budget);
  let oldBranches = 0;
  let idleCopilotBranches = 0;
  for (const branch of branches) {
    const date = branch.target?.committedDate;
    const sha = branch.target?.oid;
    const name = sanitizeBranch(branch.name);
    if (!name || !date || !/^[0-9a-f]{40}$/.test(sha ?? '') || openByHead.has(name)) continue;
    const age = ageHours(now, date);
    if (age > 30 * 24) oldBranches += 1;
    // Copilot cloud-agent task branches are numerous and ephemeral; count them instead of listing each.
    else if (age >= 48 && name.startsWith('copilot/')) idleCopilotBranches += 1;
    else if (age >= 48) findings.push(finding('branch-idle', `branch:${name}:${sha}`,
      link(`tree/${encodeURIComponent(name)}`), link(`commits/${sha}`), age));
  }

  const grouped = new Map();
  const truncation = {};
  // Unreported fingerprints take cap slots first so known incidents cannot crowd out new ones.
  const order = (a, b) => Number(known.has(a.fingerprint)) - Number(known.has(b.fingerprint)) ||
    a.kind.localeCompare(b.kind) || a.fingerprint.localeCompare(b.fingerprint);
  for (const item of findings.slice().sort(order)) {
    const kind = item.kind;
    const list = grouped.get(kind) ?? [];
    if (list.length < 20) list.push(item);
    else truncation[kind] = (truncation[kind] ?? 0) + 1;
    grouped.set(kind, list);
  }
  const active = [...grouped.values()].flat().sort(order).slice(0, 60)
    .sort((a, b) => a.kind.localeCompare(b.kind) || a.fingerprint.localeCompare(b.fingerprint));
  const totalTruncated = findings.length - active.length;
  if (totalTruncated) truncation.total = totalTruncated;
  const fingerprints = active.map(item => item.fingerprint);
  return {
    kind: 'waza.machine-watchdog-digest', schema: 1, snapshot: now.toISOString(),
    workflow_path: WORKFLOW_PATH, snapshot_sha256: sha256(fingerprints.slice().sort().join('\n')),
    workflows_monitored: workflows.length, request_count: budget.used, findings: active,
    truncation, old_branches: oldBranches, idle_copilot_branches: idleCopilotBranches,
    dependency_blocked: dependencyBlocked,
    // Only the schedule evidence a finding can use; unscheduled workflows contribute nothing.
    latest_schedule: Object.fromEntries([...latestSchedules].map(([workflow, run]) => [workflow,
      run ? { id: run.id, created_at: run.created_at, conclusion: run.conclusion } : null])),
  };
}

async function knownFingerprints(github, budget, now) {
  const previous = await priorReports(github, budget, 'watchdog', WORKFLOW_PATH, now);
  return { previous, known: new Set(previous.flatMap(marker => marker.fingerprints ?? [])) };
}

async function writeDigest(github, directory) {
  const now = new Date();
  const budget = createRequestBudget();
  const { known } = await knownFingerprints(github, budget, now);
  const safe = await buildWatchdogDigest(github, now, budget, known);
  fs.mkdirSync(directory, { recursive: true });
  fs.writeFileSync(path.join(directory, 'summary.json'), `${JSON.stringify(safe)}\n`);
  return `Machine watchdog digest: ${safe.findings.length} active findings at ${safe.snapshot}; ${safe.request_count} requests.`;
}

function parseAnnotations(digest) {
  const item = safeOutputItems().filter(entry => entry.type === 'publish_watchdog_report');
  if (item.length !== 1 || typeof item[0].annotations !== 'string') throw new Error('Exactly one watchdog report request is required.');
  let annotations;
  try {
    annotations = JSON.parse(item[0].annotations);
  } catch {
    throw new Error('Invalid watchdog annotations JSON.');
  }
  if (!Array.isArray(annotations)) throw new Error('Watchdog annotations must be an array.');
  const active = new Set(digest.findings.map(entry => entry.fingerprint));
  const result = new Map();
  for (const entry of annotations.slice(0, 60)) {
    if (!entry || !active.has(entry.fingerprint) || result.has(entry.fingerprint)) continue;
    const owner = typeof entry.owner === 'string' && OWNERS.has(entry.owner) ? entry.owner : 'unassigned';
    const rank = Number.isSafeInteger(entry.rank) && entry.rank >= 1 && entry.rank <= 3 ? entry.rank : 3;
    result.set(entry.fingerprint, { owner, rank, note: sanitizeText(entry.note, 240) });
  }
  return result;
}

function dependencyLine(entries) {
  if (!entries.length) return 'none';
  return entries.map(entry => `[#${entry.issue}](${link(`issues/${entry.issue}`)}) (${entry.blocked_by.length} open)`).join(', ');
}

function reportBody(digest, findings, annotations, context) {
  const rows = findings.map(entry => {
    const annotation = annotations.get(entry.fingerprint) ?? { owner: 'unassigned', rank: 3, note: '' };
    // Workflow paths come from the workflows API, not prose, and name the subject of workflow-level rows.
    const subject = /^\.github\/workflows\/[A-Za-z0-9._-]+$/.test(entry.workflow ?? '') ? `\`${entry.workflow}\`` : 'subject';
    const evidence = entry.last_run_id ? `[run ${entry.last_run_id}](${entry.evidence})` : `[evidence](${entry.evidence})`;
    const kind = entry.ci_state ? `${entry.kind} (CI ${entry.ci_state})` : entry.kind;
    return `| ${kind} | [${subject}](${entry.subject}) | ${evidence} | ${entry.age_hours.toFixed(1)} | ${entry.new ? 'new' : 'still active'} | ${annotation.rank} | ${annotation.owner} | ${tableCell(annotation.note)} |`;
  });
  const encoded = Buffer.from(JSON.stringify(findings.map(entry => entry.fingerprint).sort())).toString('base64');
  return [
    '## Machine watchdog report',
    '',
    `Snapshot: \`${digest.snapshot}\` (${digest.snapshot_sha256})`,
    '',
    '| Kind | Subject | Evidence | Age (h) | State | Rank | Owner | Agent note (unverified) |',
    '| --- | --- | --- | ---: | --- | ---: | --- | --- |',
    ...rows,
    '',
    `Older-than-30-day idle branches: ${digest.old_branches}. Idle (48h-30d) copilot/ branches without an open PR: ${digest.idle_copilot_branches}.`,
    `Dependency-blocked (open native blockers, not decision-stalled): ${dependencyLine(digest.dependency_blocked ?? [])}.`,
    `Truncation: ${Object.keys(digest.truncation).length ? JSON.stringify(digest.truncation) : 'none'}.`,
    '',
    `Generated by [machine watchdog](${link(`actions/runs/${context.runId}`)}). Relates to release and developer-infrastructure health; no CI failure diagnosis is performed.`,
    '',
    `<!-- waza-watchdog:v1 workflow=${WORKFLOW_PATH} run=${context.runId} snapshot=${digest.snapshot_sha256} fingerprints=${encoded} -->`,
  ].join('\n');
}

async function publish(github, context, annotationsJson = process.env.GH_AW_AGENT_OUTPUT, core = undefined, now = new Date()) {
  if (annotationsJson !== process.env.GH_AW_AGENT_OUTPUT) process.env.GH_AW_AGENT_OUTPUT = annotationsJson;
  const budget = createRequestBudget();
  const { previous, known } = await knownFingerprints(github, budget, now);
  const digest = await buildWatchdogDigest(github, now, budget, known);
  const annotations = parseAnnotations(digest);
  const active = digest.findings;
  const enabled = writesEnabled(WRITE_VAR);
  // Without a new report the newest open verified report stays current, so a rerun repairs a partial supersede.
  const keepNewest = (markers, message) => supersede(github, budget, enabled, markers,
    markers.find(marker => marker.state === 'open')?.issue_number, message);
  if (previous.some(marker => marker.snapshot === digest.snapshot_sha256)) {
    return keepNewest(previous, `Machine watchdog snapshot ${digest.snapshot_sha256} was already reported.`);
  }
  let findings = active.map(item => ({ ...item, new: !known.has(item.fingerprint) }));
  if (!findings.some(item => item.new)) return keepNewest(previous, 'No new machine-watchdog fingerprints; no report created.');
  const body = reportBody(digest, findings, annotations, context);
  const finalMarkers = await priorReports(github, budget, 'watchdog', WORKFLOW_PATH, new Date(digest.snapshot));
  const finalKnown = new Set(finalMarkers.flatMap(marker => marker.fingerprints ?? []));
  if (finalMarkers.some(marker => marker.snapshot === digest.snapshot_sha256) ||
      !findings.some(item => !finalKnown.has(item.fingerprint))) {
    return keepNewest(finalMarkers, 'A concurrent machine-watchdog report covered this snapshot or its new fingerprints.');
  }
  findings = active.map(item => ({ ...item, new: !finalKnown.has(item.fingerprint) }));
  const open = finalMarkers.filter(marker => marker.state === 'open').length;
  if (enabled && budget.used + 1 + 2 * open > budget.limit) {
    throw new Error(`Request budget cannot cover the report and superseding ${open} prior report(s).`);
  }
  const result = await publishIssue(github, {
    budget,
    enabled,
    title: `${TITLE_PREFIX}${new Date(digest.snapshot).toISOString().slice(0, 10)} automation health`,
    body: reportBody(digest, findings, annotations, context),
    labels: LABELS,
    core,
    reason: `${findings.filter(item => item.new).length} new automation-health fingerprint(s) observed; cutover variable ${WRITE_VAR} is not exactly true.`,
  });
  if (!result.created) return result.markdown;
  return supersede(github, budget, enabled, finalMarkers, result.number, result.markdown);
}

// Closes every open verified report except `current`. Only reports admitted by the verified-marker scan are
// closed; annotations never name an issue. Previews write nothing.
async function supersede(github, budget, enabled, markers, current, message) {
  const stale = enabled ? markers.filter(marker => marker.state === 'open' && marker.issue_number !== current) : [];
  if (!stale.length) return message;
  if (!Number.isSafeInteger(current)) throw new Error('Current report number is unavailable; prior reports were not superseded.');
  if (budget.used + 2 * stale.length > budget.limit) {
    throw new Error(`Request budget cannot cover superseding ${stale.length} prior report(s).`);
  }
  for (const { issue_number: issueNumber } of stale) {
    try {
      budget.consume('POST /repos/{owner}/{repo}/issues/{issue_number}/comments');
      await github.rest.issues.createComment({ ...REPO, issue_number: issueNumber, body: `Superseded by #${current}.` });
      budget.consume('PATCH /repos/{owner}/{repo}/issues/{issue_number}');
      await github.rest.issues.update({ ...REPO, issue_number: issueNumber, state: 'closed', state_reason: 'not_planned' });
    } catch (error) {
      throw new Error(`Report #${current} is current, but superseding #${issueNumber} failed: ${error.message}`, { cause: error });
    }
  }
  return `${message}\n\nSuperseded ${stale.length} prior report(s) with #${current}.`;
}

module.exports = {
  buildWatchdogDigest,
  combinedCIState,
  cronValues,
  effectFindings,
  maxCronGap,
  parseAnnotations,
  publish,
  reportBody,
  scheduleFromYaml,
  writeDigest,
};
