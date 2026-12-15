'use strict';

const fs = require('node:fs');
const path = require('node:path');
const {
  REPO,
  createRequestBudget,
  paginateWithCap,
  priorReports,
  publishIssue,
  safeOutputItems,
  sha256,
  sanitizeText,
  tableCell,
  writesEnabled,
} = require('./waza-automation-report.cjs');

const WORKFLOW_PATH = '.github/workflows/waza-ci-coach.lock.yml';
const GO_CI_PATH = '.github/workflows/go-ci.yml';
const WRITE_VAR = 'WAZA_CI_COACH_WRITES';
const TITLE_PREFIX = '[ci-coach] ';
const LABELS = ['automated-analysis', 'type:infrastructure', 'ci:evidence-speed', 'squad:virgil'];
const MINUTE = 60 * 1000;
const DAY = 24 * 60 * MINUTE;
const FAILED = new Set(['failure', 'timed_out', 'startup_failure', 'action_required', 'cancelled']);

const link = suffix => `https://github.com/${REPO.owner}/${REPO.repo}/${suffix}`;
const elapsed = (start, end) => Math.max(0, (Date.parse(end) - Date.parse(start)) / MINUTE);
const round = value => Number(value.toFixed(2));
// Durations are whole seconds, so real ratios below the threshold differ by far more than this.
const RATIO_EPSILON = 1e-9;
const MIN_RUNS = 5;
const JOB_ROWS = 40;

function percentile(values, fraction) {
  if (!values.length) return null;
  const sorted = values.slice().sort((a, b) => a - b);
  return sorted[Math.max(0, Math.ceil(fraction * sorted.length) - 1)];
}

function statistics(values) {
  return {
    count: values.length,
    p50: values.length ? round(percentile(values, 0.5)) : null,
    p90: values.length ? round(percentile(values, 0.9)) : null,
    max: values.length ? round(Math.max(...values)) : null,
  };
}

async function listJobs(github, budget, run) {
  return paginateWithCap(github, budget,
    'GET /repos/{owner}/{repo}/actions/runs/{run_id}/attempts/{attempt_number}/jobs',
    { ...REPO, run_id: run.id, attempt_number: run.run_attempt }, 100, response => response.data.jobs);
}

function measureRun(run, jobs) {
  const successful = jobs.filter(job => job.conclusion === 'success');
  for (const job of successful) {
    const start = Date.parse(job.started_at);
    const end = Date.parse(job.completed_at);
    if (Number.isNaN(start) || Number.isNaN(end) || end < start) {
      throw new Error(`Successful run ${run.id} has incomplete job timing evidence for ${job.name ?? 'an unnamed job'}.`);
    }
  }
  const ends = successful.map(job => Date.parse(job.completed_at));
  const created = Date.parse(run.created_at);
  const started = Date.parse(run.run_started_at);
  if (!successful.length || Number.isNaN(created) || Number.isNaN(started) || started < created) {
    throw new Error(`Successful run ${run.id} has incomplete job timing evidence.`);
  }
  return {
    id: run.id,
    attempt: run.run_attempt,
    head_sha: run.head_sha,
    run_url: link(`actions/runs/${run.id}/attempts/${run.run_attempt}`),
    wall_minutes: round(elapsed(run.run_started_at, new Date(Math.max(...ends)).toISOString())),
    // Queue delay is run creation to run start, matching ci-evidence.cjs.
    queue_minutes: round((started - created) / MINUTE),
    runner_minutes: round(successful.reduce((sum, job) => sum + elapsed(job.started_at, job.completed_at), 0)),
    jobs: successful.map(job => ({
      // The raw name identifies the job for grouping; only the sanitized name leaves this module.
      key: String(job.name),
      name: sanitizeText(job.name, 120),
      // Unrounded so threshold decisions are exact; reported statistics round.
      minutes: elapsed(job.started_at, job.completed_at),
    })),
  };
}

function isoWeek(date) {
  const day = new Date(Date.UTC(date.getUTCFullYear(), date.getUTCMonth(), date.getUTCDate()));
  const weekday = day.getUTCDay() || 7;
  day.setUTCDate(day.getUTCDate() + 4 - weekday);
  const year = day.getUTCFullYear();
  const yearStart = new Date(Date.UTC(year, 0, 1));
  const week = Math.ceil((((day - yearStart) / DAY) + 1) / 7);
  return `${year}-W${String(week).padStart(2, '0')}`;
}

function shardGroups(measurements) {
  const groups = new Map();
  for (const run of measurements) {
    const perRun = new Map();
    for (const job of run.jobs) {
      const match = /^(.*?)(?:\s+|-|\/)shard\s+(\d+)$/i.exec(job.key ?? job.name);
      if (!match) continue;
      const prefix = match[1].trim();
      if (!groups.has(prefix)) groups.set(prefix, { shards: new Map(), layouts: new Map(), newest: null });
      const values = groups.get(prefix).shards.get(match[2]) ?? [];
      values.push(job.minutes);
      groups.get(prefix).shards.set(match[2], values);
      perRun.set(prefix, [...(perRun.get(prefix) ?? []), job.minutes]);
    }
    // Compare shards within the same run so a shard-count change across runs cannot fake an imbalance.
    for (const [prefix, minutes] of perRun) {
      const min = Math.min(...minutes);
      if (minutes.length < 2 || min <= 0) continue;
      // Ratios are pooled only across runs with the same shard count, judged on the newest layout.
      const group = groups.get(prefix);
      group.newest ??= minutes.length;
      group.layouts.set(minutes.length, [...(group.layouts.get(minutes.length) ?? []), Math.max(...minutes) / min]);
    }
  }
  return [...groups.entries()].map(([prefix, { shards, layouts, newest }]) => {
    const ratios = newest === null ? [] : layouts.get(newest);
    const items = [...shards.entries()].sort((a, b) => Number(a[0]) - Number(b[0]))
      .map(([shard, values]) => ({ shard: Number(shard), stats: statistics(values) }));
    const imbalance = percentile(ratios, 0.5);
    return {
      group: sanitizeText(prefix, 120), shards: items, comparable_runs: ratios.length,
      // Rounded down, so a displayed 1.5 is always flagged.
      imbalance: imbalance === null ? null : Math.floor(imbalance * 100 + RATIO_EPSILON) / 100,
      // A group-level recommendation needs as many comparable runs as the report itself.
      flagged: ratios.length >= MIN_RUNS && imbalance >= 1.5 - RATIO_EPSILON,
    };
  }).filter(group => group.shards.length >= 2).sort((a, b) => a.group.localeCompare(b.group));
}

async function buildCiCoachDigest(github, now = new Date(), budget = createRequestBudget()) {
  const since = new Date(now.getTime() - 14 * DAY);
  const runs = await paginateWithCap(github, budget,
    'GET /repos/{owner}/{repo}/actions/workflows/{workflow_id}/runs',
    { ...REPO, workflow_id: 'go-ci.yml', branch: 'main', event: 'push', created: `>=${since.toISOString()}` },
    300, response => response.data.workflow_runs);
  const completed = runs.filter(run => run.status === 'completed' &&
    Date.parse(run.created_at) >= since.getTime() && run.head_branch === 'main' && run.event === 'push');
  const failed = completed.filter(run => FAILED.has(run.conclusion)).length;
  // A failed-jobs rerun attempt lists only the rerun jobs, so only first attempts are complete timing samples.
  const successful = completed.filter(run => run.conclusion === 'success' && Number(run.run_attempt) === 1)
    .sort((a, b) => Date.parse(b.created_at) - Date.parse(a.created_at));
  const selected = successful.slice(0, 30);
  const measurements = [];
  for (const run of selected) measurements.push(measureRun(run, await listJobs(github, budget, run)));
  const byJob = new Map();
  for (const run of measurements) {
    for (const job of run.jobs) {
      const values = byJob.get(job.key ?? job.name) ?? [];
      values.push(job.minutes);
      byJob.set(job.key ?? job.name, values);
    }
  }
  const jobs = [...byJob.entries()].sort(([a], [b]) => a.localeCompare(b))
    .map(([key, values]) => ({ name: sanitizeText(key, 120), ...statistics(values) }));
  // The longest median is not necessarily the critical path; job dependencies are not measured.
  const longest = jobs.slice().sort((a, b) => b.p50 - a.p50 || a.name.localeCompare(b.name))[0] ?? null;
  const newest = measurements[0] ? {
    run_id: measurements[0].id,
    attempt: measurements[0].attempt,
    head_sha: measurements[0].head_sha,
    evidence: measurements[0].run_url,
  } : null;
  return {
    kind: 'waza.ci-coach-digest', schema: 1, snapshot: now.toISOString(), week: isoWeek(now),
    window_since: since.toISOString(), workflow: GO_CI_PATH, sample_runs: measurements.length, eligible_runs: successful.length,
    insufficient: measurements.length < MIN_RUNS, failed_runs: failed,
    rerun_count: completed.filter(run => Number(run.run_attempt) > 1).length,
    wall_minutes: statistics(measurements.map(run => run.wall_minutes)),
    queue_minutes: statistics(measurements.map(run => run.queue_minutes)),
    runner_minutes: statistics(measurements.map(run => run.runner_minutes)),
    jobs, longest_median_job: longest,
    // Binds advice to everything the agent may cite: the timing sample and the run counters.
    evidence_id: sha256(JSON.stringify([measurements.map(run => `${run.id}:${run.attempt}`).sort(),
      successful.length, failed, completed.filter(run => Number(run.run_attempt) > 1).length])),
    shard_groups: shardGroups(measurements), refresh_evidence: newest,
    request_count: budget.used,
  };
}

function renderDigest(digest, recommendations) {
  const lines = [
    '## CI coach evidence',
    '',
    `Timing sample: the newest ${digest.sample_runs} of ${digest.eligible_runs} successful first-attempt main push runs in the 14-day window. Runs whose latest attempt is a rerun: ${digest.rerun_count}; runs whose latest attempt failed, was cancelled or blocked: ${digest.failed_runs}.`,
    `Failures are counted only. CI failure diagnosis belongs to CI Doctor.`,
    '',
    `- Wall minutes: p50 ${digest.wall_minutes.p50}, p90 ${digest.wall_minutes.p90}, max ${digest.wall_minutes.max}`,
    `- Run dispatch delay minutes (run created to started; runner queueing is per job): p50 ${digest.queue_minutes.p50}, p90 ${digest.queue_minutes.p90}, max ${digest.queue_minutes.max}`,
    `- Runner minutes: p50 ${digest.runner_minutes.p50}, p90 ${digest.runner_minutes.p90}, max ${digest.runner_minutes.max}`,
    '',
    '| Job | n | p50 min | p90 min | max min |',
    '| --- | ---: | ---: | ---: | ---: |',
    ...digest.jobs.slice(0, JOB_ROWS).map(job => `| ${tableCell(sanitizeText(job.name, 120))} | ${job.count} | ${job.p50} | ${job.p90} | ${job.max} |`),
    ...(digest.jobs.length > JOB_ROWS ? [`\n${digest.jobs.length - JOB_ROWS} more job(s) omitted; the table is capped at ${JOB_ROWS} rows.`] : []),
    '',
  ];
  const flagged = digest.shard_groups.filter(group => group.flagged);
  for (const group of digest.shard_groups) {
    lines.push(`- ${sanitizeText(group.group, 120)} shard imbalance: ${group.imbalance ?? 'unavailable'} over ${group.comparable_runs} comparable run(s)${group.flagged ? ' (>= 1.5)' : ''}`);
  }
  if (digest.longest_median_job) {
    lines.push('', `Longest median job: ${sanitizeText(digest.longest_median_job.name, 120)} (p50 ${digest.longest_median_job.p50} min).`);
  }
  if (digest.refresh_evidence) {
    lines.push('', `[Refresh source](${digest.refresh_evidence.evidence}): run ${digest.refresh_evidence.run_id}, ` +
      `attempt ${digest.refresh_evidence.attempt}, SHA \`${digest.refresh_evidence.head_sha}\`.`);
  }
  lines.push('', '### Agent recommendations (unverified commentary)');
  lines.push(...(recommendations === null ? ['- Withheld: the recommendations were written for different evidence than this report shows.'] :
    recommendations.length ? recommendations.map(item => `- ${item}`) : ['- Review the evidence; no bounded recommendation was supplied.']));
  lines.push('', `Relates to #906. Reported units are runner-minutes, never dollars. ${flagged.length} shard group(s) reached the 1.5 imbalance threshold.`);
  return lines.join('\n');
}

function recommendations(digest) {
  const item = safeOutputItems().filter(entry => entry.type === 'publish_ci_coach_report');
  if (item.length !== 1 || typeof item[0].recommendations !== 'string') {
    throw new Error('Exactly one CI coach report request is required.');
  }
  // Advice written for other evidence (a run finished while the agent worked) is withheld, not re-attached.
  if (item[0].evidence_id !== digest.evidence_id) return null;
  let parsed;
  try {
    parsed = JSON.parse(item[0].recommendations);
  } catch {
    throw new Error('Invalid CI coach recommendations JSON.');
  }
  if (!Array.isArray(parsed)) throw new Error('CI coach recommendations must be an array.');
  return parsed.slice(0, 5).map(value => sanitizeText(value, 240)).filter(Boolean);
}

async function writeDigest(github, directory) {
  const digest = await buildCiCoachDigest(github);
  fs.mkdirSync(directory, { recursive: true });
  fs.writeFileSync(path.join(directory, 'summary.json'), `${JSON.stringify(digest)}\n`);
  return `CI coach digest: ${digest.sample_runs} successful runs at ${digest.snapshot}; ${digest.request_count} requests.`;
}

async function publish(github, context, recommendationsJson = process.env.GH_AW_AGENT_OUTPUT, core = undefined, now = new Date()) {
  if (recommendationsJson !== process.env.GH_AW_AGENT_OUTPUT) process.env.GH_AW_AGENT_OUTPUT = recommendationsJson;
  const budget = createRequestBudget();
  const digest = await buildCiCoachDigest(github, now, budget);
  const notes = recommendations(digest);
  if (digest.insufficient) return `Insufficient CI coach evidence: ${digest.sample_runs} successful runs; no report created.`;
  const previous = await priorReports(github, budget, 'ci-coach', WORKFLOW_PATH, new Date(digest.snapshot));
  if (previous.some(marker => marker.week === digest.week)) return `CI coach report for ${digest.week} already exists.`;
  const marker = `<!-- waza-ci-coach:v1 workflow=${WORKFLOW_PATH} run=${context.runId} week=${digest.week} -->`;
  const body = `${renderDigest(digest, notes)}\n\nGenerated by [CI coach](${link(`actions/runs/${context.runId}`)}).\n\n${marker}`;
  const final = await priorReports(github, budget, 'ci-coach', WORKFLOW_PATH, new Date(digest.snapshot));
  if (final.some(existing => existing.week === digest.week)) return `A concurrent CI coach report already covered ${digest.week}.`;
  const result = await publishIssue(github, {
    budget,
    enabled: writesEnabled(WRITE_VAR),
    title: `${TITLE_PREFIX}main CI speed evidence ${digest.week}`,
    body,
    labels: LABELS,
    core,
    reason: `CI coach evidence for ${digest.week} is ready; ${WRITE_VAR} is not exactly true.`,
  });
  return result.markdown;
}

module.exports = {
  buildCiCoachDigest,
  isoWeek,
  measureRun,
  percentile,
  publish,
  recommendations,
  renderDigest,
  shardGroups,
  statistics,
  writeDigest,
};
