'use strict';

const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const test = require('node:test');

const {
  EVIDENCE_SUMMARY_COMMAND,
  EVIDENCE_SUMMARY_JQ,
  KNOWN_FLAKE_RULES,
  MAX_FAILED_JOBS,
  MAX_LOG_DOWNLOAD_BYTES,
  MAX_LOG_BYTES_PER_JOB,
  MAX_PROPOSALS,
  MAX_REGRESSION_ISSUES,
  PREVENTION_LABEL,
  SOURCE_ROUTES,
  admitSourceRun,
  applyEffects,
  classifyInfraFailures,
  goProxyStreamStep,
  classifyKnownFlakes,
  executeApprovedEffects,
  extractLogEvidence,
  failureClass,
  finalizeEffects,
  fingerprint,
  hasInfrastructureEvidence,
  knownReferenceEvidence,
  marker,
  patchAddedLines,
  prepareEvidence,
  publicationDecision,
  redactLine,
  resolveSourceRequest,
  validateRegressionCandidate,
  stepLogLineRange,
  listIssues,
  verifiedCurrentHeadRaceAssociation,
  encodePathSegment,
  knownFlakesComplete,
  patchIncomplete,
  runnerOS,
  unresolvedKnownFlakeRules,
} = require('./ci-doctor.cjs');

const repository = 'microsoft/waza';
const workflowPath = '.github/workflows/go-ci.yml';
const headSha = 'a'.repeat(40);
const workflowSha = 'f'.repeat(40);
const defaultRun = (overrides = {}) => ({
  id: 49169003316,
  name: 'Go Build and Test',
  path: workflowPath,
  workflow_id: 42,
  event: 'push',
  status: 'completed',
  conclusion: 'failure',
  head_branch: 'main',
  head_sha: headSha,
  run_attempt: 1,
  pull_requests: [],
  html_url: 'https://github.com/microsoft/waza/actions/runs/49169003316',
  ...overrides,
});
const eventRun = run => ({
  id: run.id,
  event: run.event,
  status: run.status,
  conclusion: run.conclusion,
  head_branch: run.head_branch,
  head_sha: run.head_sha,
  run_attempt: run.run_attempt,
});
const workflow = (overrides = {}) => ({
  id: 42,
  name: 'Go Build and Test',
  path: workflowPath,
  ...overrides,
});
const requestFor = run => resolveSourceRequest('workflow_run', eventRun(run), {});
const admit = run => admitSourceRun({
  eventName: 'workflow_run',
  eventRun: eventRun(run),
  request: requestFor(run),
  run,
  workflow: workflow(),
  repository,
});
const stepScoped = job => {
  const text = String(job.log ?? '');
  const numbered = /^\[\d+\] /m.test(text)
    ? text
    : text.split('\n').map((line, index) => `[${index + 1}] ${line}`).join('\n');
  const last = Math.max(1, ...[...numbered.matchAll(/^\[(\d+)\] /gm)].map(match => Number(match[1])));
  return {
    ...job,
    log: numbered,
    failed_steps: [{ number: 3, name: 'Execute Tests', conclusion: 'failure', log_lines: { first: 1, last } }],
  };
};
const references = {
  issueBody: [
    '`cmd/waza`: `TestCommandProvenanceVerifierBoundsOutputAndPipeDrain`',
    '`internal/webapi`: `TestRunnerTerminalExecutionDeadlinePhases/http2/delayed-admission` (Windows)',
  ].join('\n'),
  comments: {
    'issuecomment-7678856800':
      'internal/executioncheckpoint TestBeforePublicationSerializesConcurrentCreatorMutations/complete on Windows',
    'issuecomment-7680559768':
      'Another occurrence of the execution-checkpoint timing failure, this time `/dispatch`: ' +
      '[PR #1312, Windows attempt 1](https://github.com/microsoft/waza/actions/runs/49149992654/job/151194721790) ' +
      'reported `creator Distinct contender never reached the blocked mutation gate` after 5.57 s in ' +
      '`before_concurrency_test.go`. This was the only failed Go top-level test in the retained Windows evidence. ' +
      'The PR does not change that package, its fixtures, or the Go workflow. The required Windows receipt was ' +
      'not issued, so completeness failed downstream. A single full rerun on the unchanged head was requested to ' +
      'produce fresh same-attempt receipts; this is not a fix or a passing result.\n\n' +
      'AI-authored reply by GitHub Copilot.',
  },
};
const admittedEvidence = (overrides = {}) => ({
  kind: 'waza.ci-doctor-evidence',
  schema: 3,
  control: { eventName: 'workflow_run', workflowSha },
  admitted: true,
  manual: false,
  route: { path: workflowPath, id: '42', name: 'Go Build and Test' },
  source: {
    runId: 49169003316,
    runUrl: 'https://github.com/microsoft/waza/actions/runs/49169003316',
    event: 'push',
    branch: 'main',
    headSha,
    attempt: 1,
  },
  association: { kind: 'push-main', publishable: true, pullRequest: null },
  failed_jobs: [],
  known_flakes: [],
  known_flake_reference_evidence: {},
  known_flakes_complete: false,
  diff_files: [],
  diff_evidence_complete: true,
  summary_only: false,
  evidence_complete: true,
  ...overrides,
});
const automaticContext = {
  eventName: 'workflow_run',
  runId: 9001,
  payload: { workflow_run: eventRun(defaultRun()) },
  repo: { owner: 'microsoft', repo: 'waza' },
};
const writeFinalizerFixture = (directory, evidence, proposals = { items: [] }) => {
  const evidencePath = path.join(directory, 'evidence.json');
  const proposalsPath = path.join(directory, 'agent-proposals.json');
  const outputPath = path.join(directory, 'agent_output.json');
  fs.writeFileSync(evidencePath, JSON.stringify(evidence));
  fs.writeFileSync(proposalsPath, JSON.stringify(proposals));
  return { evidencePath, proposalsPath, outputPath };
};
const readFinalizerOutput = outputPath => JSON.parse(fs.readFileSync(outputPath, 'utf8')).items;

test('invalid and ignored trigger payloads fail closed', () => {
  assert.equal(resolveSourceRequest('schedule', {}, {}).runId, '');
  assert.throws(() => admitSourceRun({
    eventName: 'schedule',
    request: { runId: '1', headSha, attempt: '1' },
    run: defaultRun(),
    workflow: workflow(),
    repository,
  }), /unsupported event/);
  assert.throws(() => admitSourceRun({
    eventName: 'workflow_dispatch',
    request: { manual: true, runId: '0', headSha, attempt: '1' },
    run: defaultRun(),
    workflow: workflow(),
    repository,
  }), /positive integer/);
  assert.throws(() => admitSourceRun({
    eventName: 'workflow_run',
    eventRun: eventRun(defaultRun()),
    request: requestFor(defaultRun()),
    run: defaultRun({ path: '.github/workflows/release.yml', name: 'Release', workflow_id: 99 }),
    workflow: workflow({ id: 99, path: '.github/workflows/release.yml', name: 'Release' }),
    repository,
  }), /not admitted/);
  assert.throws(() => admitSourceRun({
    eventName: 'workflow_run',
    eventRun: eventRun(defaultRun()),
    request: requestFor(defaultRun()),
    run: defaultRun(),
    workflow: workflow(),
    repository: 'other/waza',
  }), /repository/);
});

test('source admission binds ID, authoritative workflow path, event, status, branch, SHA and attempt', () => {
  const run = defaultRun();
  const accepted = admit(run);
  assert.equal(accepted.route.path, workflowPath);
  assert.equal(accepted.source.runId, 49169003316);
  assert.equal(accepted.source.attempt, 1);
  assert.equal(accepted.association.kind, 'push-main');

  for (const [name, changed] of [
    ['run id', defaultRun({ id: 8 })],
    ['status', defaultRun({ status: 'in_progress' })],
    ['conclusion', defaultRun({ conclusion: 'success' })],
    ['attempt', defaultRun({ run_attempt: 2 })],
    ['head', defaultRun({ head_sha: 'b'.repeat(40) })],
    ['branch', defaultRun({ head_branch: 'develop' })],
    ['event', defaultRun({ event: 'workflow_dispatch' })],
  ]) {
    assert.throws(() => admitSourceRun({
      eventName: 'workflow_run',
      eventRun: eventRun(run),
      request: requestFor(run),
      run: changed,
      workflow: workflow(),
      repository,
    }), name);
  }
  assert.throws(() => admitSourceRun({
    eventName: 'workflow_run',
    eventRun: eventRun(run),
    request: requestFor(run),
    run,
    workflow: workflow({ id: 43 }),
    repository,
  }), /workflow ID/);
  assert.throws(() => admitSourceRun({
    eventName: 'workflow_run',
    eventRun: eventRun(run),
    request: requestFor(run),
    run,
    workflow: workflow({ path: '.github/workflows/site-ci.yml' }),
    repository,
  }), /workflow path/);
});

test('workflow trigger retains slash-containing and non-ASCII PR branches across all seven routes', () => {
  const slashRun = defaultRun({
    event: 'pull_request',
    head_branch: 'squad/42-fix-ci',
    pull_requests: [{ number: 88, base: { sha: 'c'.repeat(40) }, head: { sha: headSha } }],
  });
  const pull = {
    number: 88,
    base: { sha: 'c'.repeat(40), repo: { full_name: repository } },
    head: { sha: headSha, repo: { full_name: repository } },
  };
  const accepted = admitSourceRun({
    eventName: 'workflow_run',
    eventRun: eventRun(slashRun),
    request: requestFor(slashRun),
    run: slashRun,
    workflow: workflow(),
    pullRequest: pull,
    repository,
  });
  assert.equal(accepted.source.branch, 'squad/42-fix-ci');
  for (const branch of ['squad/42-fix-ci', '修复/ci-doctor', 'réglementation']) {
    assert.equal(/^[^/]/u.test(branch), true, branch);
  }

  assert.equal(Object.keys(SOURCE_ROUTES).length, 7);
  for (const [path, route] of Object.entries(SOURCE_ROUTES)) {
    assert.equal(route.pr, true, `${path} must admit PR caller context`);
    assert.equal(route.push, true, `${path} keeps main-only push admission`);
    const routeRun = defaultRun({
      name: route.name,
      path,
      workflow_id: 43,
      event: 'pull_request',
      head_branch: 'feature/ci-doctor',
      pull_requests: [{ number: 88, base: { sha: 'c'.repeat(40) }, head: { sha: headSha } }],
    });
    const routeAdmission = admitSourceRun({
      eventName: 'workflow_run',
      eventRun: eventRun(routeRun),
      request: requestFor(routeRun),
      run: routeRun,
      workflow: workflow({ id: 43, name: route.name, path }),
      pullRequest: pull,
      repository,
    });
    assert.equal(routeAdmission.association.kind, 'same-repository-pr', path);

    const pushRun = defaultRun({ name: route.name, path, workflow_id: 43 });
    const routeWorkflow = workflow({ id: 43, name: route.name, path });
    assert.equal(admitSourceRun({
      eventName: 'workflow_run',
      eventRun: eventRun(pushRun),
      request: requestFor(pushRun),
      run: pushRun,
      workflow: routeWorkflow,
      repository,
    }).association.kind, 'push-main', `${path} main push`);
    const developRun = { ...pushRun, head_branch: 'develop' };
    assert.throws(() => admitSourceRun({
      eventName: 'workflow_run',
      eventRun: eventRun(developRun),
      request: requestFor(developRun),
      run: developRun,
      workflow: routeWorkflow,
      repository,
    }), /push runs must use/, `${path} non-main push`);
  }
});

test('PR admission preserves same-repository current-head routing and withholds forks and stale heads', () => {
  const run = defaultRun({
    event: 'pull_request',
    head_branch: 'fix-ci',
    pull_requests: [{ number: 88, base: { sha: 'c'.repeat(40) }, head: { sha: headSha } }],
  });
  const pull = {
    number: 88,
    base: { sha: 'c'.repeat(40), repo: { full_name: repository } },
    head: { sha: headSha, repo: { full_name: repository } },
  };
  const accepted = admitSourceRun({
    eventName: 'workflow_run',
    eventRun: eventRun(run),
    request: requestFor(run),
    run,
    workflow: workflow(),
    pullRequest: pull,
    repository,
  });
  assert.equal(accepted.association.kind, 'same-repository-pr');
  assert.equal(accepted.association.publishable, true);

  const fork = admitSourceRun({
    eventName: 'workflow_run',
    eventRun: eventRun(run),
    request: requestFor(run),
    run,
    workflow: workflow(),
    pullRequest: { ...pull, head: { ...pull.head, repo: { full_name: 'contributor/waza' } } },
    repository,
  });
  assert.equal(fork.association.kind, 'fork-pr');
  assert.equal(fork.association.publishable, false);
  assert.throws(() => admitSourceRun({
    eventName: 'workflow_run',
    eventRun: eventRun(run),
    request: requestFor(run),
    run,
    workflow: workflow(),
    pullRequest: { ...pull, head: { ...pull.head, sha: 'b'.repeat(40) } },
    repository,
  }), /stale/);
  assert.throws(() => admitSourceRun({
    eventName: 'workflow_run',
    eventRun: eventRun(run),
    request: requestFor(run),
    run,
    workflow: workflow(),
    pullRequest: { ...pull, base: { ...pull.base, sha: 'd'.repeat(40) } },
    repository,
  }), /base\/merge-base/);
});

test('source workflow declarations prove the seven PR and main-push event surfaces', () => {
  const workflowsDirectory = path.join(__dirname, '..', 'workflows');
  for (const [workflowName, route] of Object.entries(SOURCE_ROUTES)) {
    const text = fs.readFileSync(path.join(workflowsDirectory, path.basename(workflowName)), 'utf8');
    assert.match(text, new RegExp(`^name: ${route.name}$`, 'm'), workflowName);
    assert.match(text, /  push:\s*\r?\n\s+branches:/, `${workflowName} push`);
    if (workflowName === '.github/workflows/go-ci.yml') {
      assert.match(text, /  pull_request:/, workflowName);
    } else {
      assert.match(text, /  workflow_call:/, workflowName);
      assert.match(text, /pr_completeness_plan:/, workflowName);
    }
  }

  const trigger = fs.readFileSync(path.join(workflowsDirectory, 'ci-doctor-trigger.yml'), 'utf8');
  assert.match(trigger, /workflow_run:\s*\n/);
  assert.doesNotMatch(trigger, /branches(?:-ignore)?:/);
});

test('manual admission requires the supplied postmerge push/main failure and success reruns stay ineligible', () => {
  const candidate = defaultRun();
  const request = {
    manual: true,
    runId: String(candidate.id),
    headSha: candidate.head_sha,
    attempt: '1',
  };
  const accepted = admitSourceRun({
    eventName: 'workflow_dispatch',
    request,
    run: candidate,
    workflow: workflow(),
    repository,
  });
  assert.equal(accepted.manual, true);
  assert.equal(accepted.source.runId, 49169003316);
  assert.equal(publicationDecision({ manual: true, admission: accepted }).action, 'summary');

  const rerun = defaultRun({ id: 49149992654, run_attempt: 2, conclusion: 'success' });
  assert.throws(() => admitSourceRun({
    eventName: 'workflow_dispatch',
    request: { manual: true, runId: String(rerun.id), headSha, attempt: '2' },
    run: rerun,
    workflow: workflow(),
    repository,
  }), /not failure/);
});

test('bounded evidence preparation verifies the supplied manual candidate without live writes', async t => {
  const outputDirectory = fs.mkdtempSync(path.join(__dirname, '.ci-doctor-evidence-test-'));
  t.after(() => fs.rmSync(outputDirectory, { recursive: true, force: true }));
  const run = defaultRun();
  const summaries = [];
  const github = {
    paginate: async () => [{
      id: 501,
      name: 'Execute Tests (windows-latest)',
      labels: ['windows-latest'],
      conclusion: 'failure',
      html_url: 'https://github.com/microsoft/waza/actions/runs/49169003316/job/501',
      steps: [{
        number: 3,
        name: 'Execute Tests',
        conclusion: 'failure',
        started_at: '2026-12-14T10:00:05Z',
        completed_at: '2026-12-14T10:00:09Z',
      }],
    }],
    rest: {
      actions: {
        getWorkflowRun: async () => ({ data: run }),
        getWorkflow: async () => ({ data: workflow() }),
        listJobsForWorkflowRunAttempt: async () => { throw new Error('paginate should own listing'); },
        downloadJobLogsForWorkflowRun: async () => ({ data: Buffer.from([
          '2026-12-14T10:00:06.1000000Z --- FAIL: TestBeforePublicationSerializesConcurrentCreatorMutations/dispatch',
          '2026-12-14T10:00:06.2000000Z FAIL github.com/microsoft/waza/internal/executioncheckpoint',
          '2026-12-14T10:00:06.3000000Z creator Distinct contender never reached the blocked mutation gate',
        ].join('\n')) }),
      },
      pulls: { get: async () => { throw new Error('push candidate must not query a pull request'); } },
      issues: {
        get: async () => ({ data: { body: references.issueBody } }),
        getComment: async ({ comment_id }) => ({
          data: { body: references.comments[`issuecomment-${comment_id}`] },
        }),
      },
    },
  };
  const context = {
    eventName: 'workflow_dispatch',
    payload: {},
    repo: { owner: 'microsoft', repo: 'waza' },
    summary: { addRaw: value => {
      summaries.push(value);
      return { write: async () => {} };
    } },
  };
  const evidence = await prepareEvidence(github, context, {
    source_run_id: String(run.id),
    source_head_sha: run.head_sha,
    source_run_attempt: String(run.run_attempt),
  }, { outputDirectory, workflowSha });
  assert.equal(evidence.admitted, true);
  assert.equal(evidence.manual, true);
  assert.equal(evidence.known_flakes.length, 1);
  assert.equal(evidence.known_flakes[0].id, 'checkpoint-creator-dispatch');
  assert.equal(evidence.failed_jobs.length, 1);
  assert.match(fs.readFileSync(path.join(outputDirectory, 'evidence.json'), 'utf8'),
    /"waza\.ci-doctor-evidence"/);
  assert.equal(summaries.length, 1);
  assert.match(summaries[0], /Publication allowed in mode: no \(summary only\)/);
  assert.match(summaries[0], /branch: `[^`\n]*`;/, 'the branch renders as one closed code span');
});

test('failed-job evidence is explicit for mixed cancellation, cancellation-only and >20 failures', async t => {
  const outputDirectory = fs.mkdtempSync(path.join(__dirname, '.ci-doctor-job-bounds-'));
  t.after(() => fs.rmSync(outputDirectory, { recursive: true, force: true }));
  const run = defaultRun();
  const failedJob = index => ({
    id: 700 + index,
    name: `Regression ${index} (ubuntu-latest)`,
    labels: ['ubuntu-latest'],
    conclusion: 'failure',
    html_url: `https://github.com/microsoft/waza/actions/runs/${run.id}/job/${700 + index}`,
    steps: [{ number: 3, name: 'Execute Tests', conclusion: 'failure' }],
  });
  const cancelledJob = {
    id: 900,
    name: 'Cancelled shard',
    conclusion: 'cancelled',
    steps: [{ number: 2, name: 'Execute Tests', conclusion: 'cancelled' }],
  };
  let jobs = [failedJob(0), cancelledJob];
  const rawLogs = {};
  const github = {
    paginate: async () => jobs,
    rest: {
      actions: {
        getWorkflowRun: async () => ({ data: run }),
        getWorkflow: async () => ({ data: workflow() }),
        listJobsForWorkflowRunAttempt: async () => { throw new Error('paginate should own listing'); },
        downloadJobLogsForWorkflowRun: async ({ job_id }) => ({
          data: rawLogs[job_id] ?? `--- FAIL: Novel${job_id}`,
        }),
      },
      issues: {
        get: async () => ({ data: { body: references.issueBody } }),
        getComment: async ({ comment_id }) => ({
          data: { body: references.comments[`issuecomment-${comment_id}`] },
        }),
      },
      repos: {
        getCommit: async () => ({
          data: { sha: run.head_sha, files: [] },
        }),
      },
    },
  };
  const context = {
    eventName: 'workflow_run',
    payload: { workflow_run: eventRun(run) },
    repo: { owner: 'microsoft', repo: 'waza' },
    summary: { addRaw: () => ({ write: async () => {} }) },
  };

  const mixed = await prepareEvidence(github, context, {}, { outputDirectory, workflowSha });
  assert.equal(mixed.cancelled_job_count, 1);
  assert.equal(mixed.failed_job_count, 1);
  assert.equal(mixed.evidence_complete, true);
  assert.equal(mixed.summary_only, false);

  jobs = [failedJob(0), { ...cancelledJob, id: 901, conclusion: 'timed_out' }];
  const timedOut = await prepareEvidence(github, context, {}, { outputDirectory, workflowSha });
  assert.equal(timedOut.unexamined_terminal_job_count, 1);
  assert.equal(timedOut.evidence_complete, false, 'an uninventoried timed-out job withholds publication');
  assert.equal(timedOut.summary_only, true);

  jobs = [cancelledJob];
  const cancelledOnly = await prepareEvidence(github, context, {}, { outputDirectory, workflowSha });
  assert.equal(cancelledOnly.failed_job_count, 0);
  assert.equal(cancelledOnly.cancelled_job_count, 1);
  assert.equal(cancelledOnly.evidence_complete, false);
  assert.equal(cancelledOnly.summary_only, true);
  assert.deepEqual(cancelledOnly.infra_failures, [], 'a cancelled non-Lint job is not a timeout');
  jobs = [{ ...cancelledJob, name: 'Lint', started_at: '2026-12-16T00:00:00Z', completed_at: '2026-12-16T00:10:00Z',
    steps: [{ number: 3, name: 'Verify configuration and run golangci-lint', conclusion: 'cancelled' }] }];
  const lintTimeout = await prepareEvidence(github, context, {}, { outputDirectory, workflowSha });
  assert.equal(lintTimeout.summary_only, true);
  assert.deepEqual(lintTimeout.infra_failures.map(match => match.id), ['lint-timeout']);

  const proxyError = '2026-12-16T00:00:05.0000000Z go: google.golang.org/protobuf@v1.36.12: read ' +
    '"https://proxy.golang.org/google.golang.org/protobuf/@v/v1.36.12.zip": stream error: stream ID 979; INTERNAL_ERROR; received from peer';
  const proxyJob = { ...failedJob(0), id: 950, name: 'Docker', steps: [{ number: 4, name: 'Download modules', conclusion: 'failure',
    started_at: '2026-12-16T00:00:04Z', completed_at: '2026-12-16T00:00:06Z' }] };
  jobs = [proxyJob];
  rawLogs[950] = `2026-12-16T00:00:03.0000000Z setup\n${proxyError}`;
  const proxy = await prepareEvidence(github, context, {}, { outputDirectory, workflowSha });
  assert.deepEqual(proxy.infra_failures, [{ id: 'go-module-proxy-stream', jobId: 950, job: 'Docker', step: 'Download modules' }]);
  assert.equal(JSON.stringify(proxy).includes('proxy.golang.org'), false, 'retained evidence keeps the URL redacted');
  rawLogs[950] = `${proxyError.replace('00:00:05', '00:00:03')}\n2026-12-16T00:00:05.0000000Z failed`;
  const outOfStep = await prepareEvidence(github, context, {}, { outputDirectory, workflowSha });
  assert.deepEqual(outOfStep.infra_failures, [], 'a proxy line outside the failed step is not attributed to it');
  delete rawLogs[950];

  jobs = Array.from({ length: MAX_FAILED_JOBS + 1 }, (_, index) => failedJob(index));
  const overflow = await prepareEvidence(github, context, {}, { outputDirectory, workflowSha });
  assert.equal(overflow.failed_job_count, MAX_FAILED_JOBS + 1);
  assert.equal(overflow.failed_job_inventoried_count, MAX_FAILED_JOBS);
  assert.equal(overflow.failed_jobs_omitted, 1);
  assert.equal(overflow.failed_job_limit, MAX_FAILED_JOBS);
  assert.equal(overflow.evidence_complete, false);
  assert.equal(overflow.summary_only, true);
});

test('admission rejection becomes persisted summary evidence instead of opening inference writes', async t => {
  const outputDirectory = fs.mkdtempSync(path.join(__dirname, '.ci-doctor-rejection-test-'));
  t.after(() => fs.rmSync(outputDirectory, { recursive: true, force: true }));
  const trigger = defaultRun();
  const run = defaultRun({ id: trigger.id, run_attempt: 2 });
  const summaries = [];
  const github = {
    rest: {
      actions: {
        getWorkflowRun: async () => ({ data: run }),
        getWorkflow: async () => ({ data: workflow() }),
      },
    },
  };
  const evidence = await prepareEvidence(github, {
    eventName: 'workflow_run',
    payload: { workflow_run: eventRun(trigger) },
    repo: { owner: 'microsoft', repo: 'waza' },
    summary: { addRaw: value => {
      summaries.push(value);
      return { write: async () => {} };
    } },
  }, {}, { outputDirectory, workflowSha });
  assert.equal(evidence.admitted, false);
  assert.equal(evidence.summary_only, true);
  assert.match(evidence.rejection, /attempt differs/);
  assert.equal(evidence.failed_jobs.length, 0);
  assert.match(summaries[0], /rejected as summary-only evidence/);
  assert.doesNotMatch(summaries[0], /merge the PR base branch/);

  const staleRun = defaultRun({
    event: 'pull_request',
    head_branch: 'fix`ci@octocat',
    pull_requests: [{ number: 88, base: { sha: 'c'.repeat(40) }, head: { sha: headSha } }],
  });
  const staleSummaries = [];
  const raceLine = '2026-12-14T10:00:05.5000000Z Error: Merge parents do not match event base and head';
  let staleLog = raceLine;
  let staleJobs = [{
      id: 7001,
      conclusion: 'failure',
      run_attempt: 1,
      steps: [
        { number: 2, name: 'Setup', conclusion: 'success', started_at: '2026-12-14T10:00:01Z', completed_at: '2026-12-14T10:00:02Z' },
        { number: 3, name: 'Admission', conclusion: 'failure', started_at: '2026-12-14T10:00:05Z', completed_at: '2026-12-14T10:00:06Z' },
      ],
    }];
  const staleGithub = {
    paginate: async (_endpoint, parameters) => {
      assert.equal(parameters.attempt_number, 1);
      return staleJobs;
    },
    rest: {
      actions: {
        getWorkflowRun: async () => ({ data: staleRun }),
        getWorkflow: async () => ({ data: workflow() }),
        downloadJobLogsForWorkflowRun: async () => ({ data: staleLog }),
      },
      pulls: {
        get: async () => ({ data: {
          number: 88,
          base: { sha: 'd'.repeat(40), repo: { full_name: repository } },
          head: { sha: headSha, repo: { full_name: repository } },
        } }),
      },
    },
  };
  const unrelatedLog = 'value_test.go:9: unrelated assertion failed';
  staleLog = unrelatedLog;
  const driftOnly = await prepareEvidence(staleGithub, {
    eventName: 'workflow_run',
    payload: { workflow_run: eventRun(staleRun) },
    repo: { owner: 'microsoft', repo: 'waza' },
  }, {}, { outputDirectory, workflowSha });
  assert.equal(driftOnly.association.kind, 'none');
  assert.equal(driftOnly.next_action, null);
  staleLog = `Merge parents do not match event base and head\n${'x'.repeat(MAX_LOG_DOWNLOAD_BYTES + 1)}`;
  const oversized = await prepareEvidence(staleGithub, {
    eventName: 'workflow_run',
    payload: { workflow_run: eventRun(staleRun) },
    repo: { owner: 'microsoft', repo: 'waza' },
  }, {}, { outputDirectory, workflowSha });
  assert.equal(oversized.association.kind, 'none', 'an incomplete log must not enable the race note');
  const realPaginate = staleGithub.paginate;
  staleGithub.paginate = async () => Array.from({ length: MAX_FAILED_JOBS + 1 },
    (_, index) => ({ id: 7100 + index, conclusion: 'failure', run_attempt: 1 }));
  staleLog = raceLine;
  const overflowing = await prepareEvidence(staleGithub, {
    eventName: 'workflow_run',
    payload: { workflow_run: eventRun(staleRun) },
    repo: { owner: 'microsoft', repo: 'waza' },
  }, {}, { outputDirectory, workflowSha });
  assert.equal(overflowing.association.kind, 'none', 'an overflowing inventory must not enable the race note');
  staleGithub.paginate = realPaginate;
  staleLog = '2026-12-14T10:00:01.5000000Z Error: Merge parents do not match event base and head';
  const successfulStepOnly = await prepareEvidence(staleGithub, {
    eventName: 'workflow_run',
    payload: { workflow_run: eventRun(staleRun) },
    repo: { owner: 'microsoft', repo: 'waza' },
  }, {}, { outputDirectory, workflowSha });
  assert.equal(successfulStepOnly.association.kind, 'none', 'a marker from a successful step must not enable the race note');
  staleLog = raceLine;
  const failedJobs = staleJobs;
  staleJobs = [...failedJobs, { id: 7002, conclusion: 'timed_out', run_attempt: 1 }];
  const withTimeout = await prepareEvidence(staleGithub, {
    eventName: 'workflow_run',
    payload: { workflow_run: eventRun(staleRun) },
    repo: { owner: 'microsoft', repo: 'waza' },
  }, {}, { outputDirectory, workflowSha });
  assert.equal(withTimeout.association.kind, 'none', 'an unexamined timed-out job must not enable the race note');
  staleJobs = failedJobs;
  const staleEvidence = await prepareEvidence(staleGithub, {
    eventName: 'workflow_run',
    payload: { workflow_run: eventRun(staleRun) },
    repo: { owner: 'microsoft', repo: 'waza' },
    summary: { addRaw: value => {
      staleSummaries.push(value);
      return { write: async () => {} };
    } },
  }, {}, { outputDirectory, workflowSha });
  assert.equal(staleEvidence.admitted, false);
  assert.equal(staleEvidence.association.kind, 'same-repository-pr-current-head');
  assert.equal(staleEvidence.association.pullRequest, 88);
  assert.equal(staleEvidence.association.noteEligible, true);
  assert.match(staleEvidence.next_action, /merge the PR base branch/);
  assert.match(staleSummaries[0], /merge the PR base branch/);
  assert.match(staleSummaries[0], /branch: `fix'ci@octocat`;/, 'an untrusted branch renders as one closed code span');
  assert.match(staleSummaries[0], /trusted output validation can target current same-repository PR #88/);
  const note = publicationDecision({
    admission: staleEvidence,
    summaryOnly: true,
    dedupVerified: true,
  });
  assert.equal(note.action, 'comment');
  assert.equal(note.target, 88);
  assert.equal(
    note.marker,
    'CI-Doctor-Key: `ci-doctor:v3:merge-base-race:49169003316`',
  );
});

test('exact known-flake references and Windows evidence aggregate into one target comment', () => {
  const verified = knownReferenceEvidence(references);
  assert(verified['checkpoint-creator-dispatch']);
  const jobs = [
    {
      id: 501,
      name: 'Execute Tests (windows-latest)',
      labels: ['self-hosted', 'windows-latest'],
      conclusion: 'failure',
      log: [
        '--- FAIL: TestBeforePublicationSerializesConcurrentCreatorMutations/dispatch',
        'FAIL github.com/microsoft/waza/internal/executioncheckpoint',
        'creator Distinct contender never reached the blocked mutation gate',
      ].join('\n'),
    },
    {
      id: 502,
      name: 'Execute Tests (windows-latest, other)',
      labels: ['windows-latest'],
      conclusion: 'failure',
      log: [
        '--- FAIL: TestCommandProvenanceVerifierBoundsOutputAndPipeDrain',
        'FAIL github.com/microsoft/waza/cmd/waza',
      ].join('\n'),
    },
  ];
  const matches = classifyKnownFlakes(jobs.map(stepScoped), references);
  assert.deepEqual(matches.map(item => item.id),
    ['checkpoint-creator-dispatch']);
  const admission = admit(defaultRun());
  const decision = publicationDecision({
    admission,
    failedJobs: jobs,
    knownFlakes: matches,
    dedupVerified: true,
  });
  assert.equal(decision.action, 'comment');
  assert.equal(decision.target, 1295);
  assert.equal(decision.matches.length, 1);
  assert.equal(
    decision.marker,
    'CI-Doctor-Key: `ci-doctor:v3:known-flake:49169003316`',
  );
});

test('near-miss known flakes never route to #1295', () => {
  const base = {
    id: 501,
    name: 'Execute Tests (windows-latest)',
    labels: ['windows-latest'],
    conclusion: 'failure',
    log: [
      '--- FAIL: TestBeforePublicationSerializesConcurrentCreatorMutations/dispatch',
      'FAIL github.com/microsoft/waza/internal/executioncheckpoint',
      'creator Distinct contender never reached the blocked mutation gate',
    ].join('\n'),
  };
  for (const [name, changed] of [
    ['non-Windows', { ...base, name: 'Execute Tests (ubuntu-latest)', labels: ['ubuntu-latest'] }],
    ['near test path', { ...base, log: base.log.replace('/dispatch', '/dispatching') }],
    ['missing package', { ...base, log: base.log.replace('FAIL github.com/microsoft/waza/internal/executioncheckpoint', '') }],
    ['missing gate evidence', { ...base, log: base.log.replace('creator Distinct contender never reached the blocked mutation gate', 'gate timeout') }],
    // The event-driven wait's stall message must stay reportable, not absorbed by the retired polling signature.
    ['event-driven gate stall', { ...base, log: base.log.replace('creator Distinct contender never reached the blocked mutation gate',
      'TestBeforePublicationSerializesConcurrentCreatorMutations/dispatch: creator Distinct contender did not report the contended mutation gate before the package deadline: context deadline exceeded') }],
    ['near reference evidence', { ...base, referenceOverride: { ...references,
      comments: { ...references.comments, 'issuecomment-7680559768':
        'internal/executioncheckpoint TestBeforePublicationSerializesConcurrentCreatorMutations/dispatch on Linux' } } }],
  ]) {
    const matches = classifyKnownFlakes([stepScoped(changed)], changed.referenceOverride ?? references);
    assert.equal(matches.length, 0, name);
  }
  assert.equal(KNOWN_FLAKE_RULES.length, 4);
});

test('bounded log extraction reaches the real late failure and enforces an explicit byte cap', () => {
  const failureOffset = 1_046_282;
  const earlierFailures = Array.from({ length: 100 }, (_, index) =>
    `earlier diagnostic timeout ${index}`).join('\n');
  const raw = earlierFailures + 'x'.repeat(failureOffset - earlierFailures.length) +
    '\n--- FAIL: TestBeforePublicationSerializesConcurrentCreatorMutations/dispatch (5.57s)\n' +
    'before_concurrency_test.go:102: creator Distinct contender never reached the blocked mutation gate\n' +
    'FAIL\tgithub.com/microsoft/waza/internal/executioncheckpoint\t20.685s\n' +
    'y'.repeat(128 * 1024);
  assert(raw.length > 1_000_000);
  const extracted = extractLogEvidence(raw);
  assert.equal(extracted.complete, true);
  assert.match(extracted.log, /--- FAIL: TestBeforePublicationSerializesConcurrentCreatorMutations\/dispatch/);
  assert.match(extracted.log, /creator Distinct contender never reached the blocked mutation gate/);
  assert.match(extracted.log, /FAIL\tgithub\.com\/microsoft\/waza\/internal\/executioncheckpoint/);
  assert(extracted.retained_bytes <= MAX_LOG_BYTES_PER_JOB);
  assert(extracted.source_bytes > 1_000_000);

  const capped = extractLogEvidence(Buffer.alloc(MAX_LOG_DOWNLOAD_BYTES + 1, 120));
  assert.equal(capped.complete, false);
  assert.equal(capped.source_bytes, MAX_LOG_DOWNLOAD_BYTES + 1);
  assert.equal(capped.retained_bytes, 0);
});

test('bounded log extraction retains interleaved checkpoint stall diagnostics', () => {
  for (const [subtest, operation] of [['dispatch', 'Distinct'], ['complete', 'Complete']]) {
    const test = `TestBeforePublicationSerializesConcurrentCreatorMutations/${subtest}`;
    const symptom = `creator ${operation} contender did not report the contended mutation gate before the package deadline: context deadline exceeded`;
    const diagnostic = `${test}: ${symptom}`;
    const raw = [
      `    before_concurrency_test.go:59: ${diagnostic}`,
      ...Array.from({ length: 320 }, (_, index) => `--- PASS: TestOtherPackage/error_case_${index} (0.01s)`),
      `--- FAIL: ${test} (89s)`,
      'FAIL\tgithub.com/microsoft/waza/internal/executioncheckpoint\t89.0s',
    ].join('\n');
    const extracted = extractLogEvidence(raw);
    assert.equal(extracted.complete, true, subtest);
    assert(extracted.log.includes(diagnostic), `${subtest}: missing stall diagnostic`);
  }
});

test('tracker-linked failure signatures require the observed symptom and platform', () => {
  const cases = [
    ['provenance-output-and-pipe-drain', 'ubuntu-latest', [
      'Error: "configured provenance verifier returned an invalid response" does not contain "output drain exceeded"',
      '--- FAIL: TestCommandProvenanceVerifierBoundsOutputAndPipeDrain (1.55s)',
      'FAIL github.com/microsoft/waza/cmd/waza',
    ]],
    ['http2-delayed-admission', 'windows-latest', [
      'Error: Max difference between 2026-12-12 00:08:00 and 2026-12-12 00:08:04 allowed is 1s, but difference was -4.4035703s',
      '--- FAIL: TestRunnerTerminalExecutionDeadlinePhases/http2/delayed-admission (6.54s)',
      'FAIL github.com/microsoft/waza/internal/webapi',
    ]],
    ['checkpoint-creator-complete', 'windows-latest', [
      'before_concurrency_test.go:102: creator Complete contender never reached the blocked mutation gate',
      '--- FAIL: TestBeforePublicationSerializesConcurrentCreatorMutations/complete (5.21s)',
      'FAIL github.com/microsoft/waza/internal/executioncheckpoint',
    ]],
  ];
  for (const [id, runner, log] of cases) {
    const job = {
      id: 700,
      name: runner,
      labels: [runner],
      conclusion: 'failure',
      log: extractLogEvidence(log.join('\n')).log,
    };
    assert.deepEqual(classifyKnownFlakes([stepScoped(job)], references).map(match => match.id), [id]);
    assert.equal(classifyKnownFlakes([stepScoped({ ...job, log: log.slice(1).join('\n') })], references).length, 0, id);
  }
});

test('replays, existing fingerprints and source-admission evidence skip publication', () => {
  const admission = admit(defaultRun());
  const knownMarker = marker(49169003316, 1, headSha, 'known-flake-batch');
  const knownJob = {
    id: 501,
    name: 'Execute Tests (windows-latest)',
    labels: ['windows-latest'],
    conclusion: 'failure',
    log: KNOWN_FLAKE_RULES[3].logTokens.join('\n'),
  };
  const known = publicationDecision({
    admission,
    failedJobs: [knownJob],
    knownFlakes: [{ ...KNOWN_FLAKE_RULES[3], jobId: 501, os: 'windows', job: knownJob.name }],
    existingBodies: [`prior comment\n${knownMarker}`],
    dedupVerified: true,
  });
  assert.equal(known.action, 'skip');

  const stable = fingerprint('go-ci:internal/foo:timeout');
  const skipped = publicationDecision({
    admission,
    proposedFingerprint: stable,
    diffLinks: ['internal/foo.go:42'],
    existingBodies: [`Fingerprint: \`${stable}\``],
    dedupVerified: true,
  });
  assert.equal(skipped.action, 'issue', 'only the durable structured key deduplicates an issue');
  const replay = publicationDecision({
    admission,
    proposedFingerprint: stable,
    diffLinks: ['internal/foo.go:42'],
    existingBodies: [marker(49169003316, 1, headSha, stable)],
    dedupVerified: true,
  });
  assert.equal(replay.action, 'skip');

  for (const log of [
    'PR metadata awaits validation',
    'Re-report the required check from current-head validation',
    'Merge parents do not match event base and head',
  ]) {
    const decision = publicationDecision({
      admission,
      failedJobs: [{ name: 'admission', conclusion: 'failure', log }],
      proposedFingerprint: stable,
      diffLinks: ['go-ci.yml:1'],
      dedupVerified: true,
    });
    assert.equal(decision.action, 'summary', log);
  }
});

test('durable dedup keys are stable across attempts and different heads', () => {
  const attemptOne = marker(49169003316, 1, headSha, 'known-flake-batch');
  const attemptTwo = marker(49169003316, 2, 'b'.repeat(40), 'known-flake-batch');
  assert.equal(attemptOne, attemptTwo);
  assert.doesNotMatch(attemptOne, /attempt=/);
  assert.doesNotMatch(attemptOne, /<!--/);
  assert.equal(
    marker(49169003316, 1, headSha, 'merge-base-race'),
    marker(49169003316, 2, headSha, 'merge-base-race'),
  );

  const fingerprintValue = fingerprint('same regression');
  assert.equal(
    marker(7, 1, headSha, fingerprintValue),
    marker(8, 9, 'b'.repeat(40), fingerprintValue),
    'cross-head regression identity is fingerprint-only',
  );
});

test('regression proposals require diff-linked evidence and fork associations remain summary-only', () => {
  const admission = admit(defaultRun());
  const stable = fingerprint('go-ci:TestSomething:internal/value.go');
  assert.equal(publicationDecision({
    admission,
    proposedFingerprint: stable,
    dedupVerified: true,
  }).action, 'summary');
  const issue = publicationDecision({
    admission,
    proposedFingerprint: stable,
    diffLinks: ['internal/value.go:42'],
    dedupVerified: true,
  });
  assert.equal(issue.action, 'issue');
  assert.equal(issue.fingerprint, stable);

  admission.association = { kind: 'fork-pr', publishable: false, pullRequest: 88 };
  assert.equal(publicationDecision({
    admission,
    proposedFingerprint: stable,
    diffLinks: ['internal/value.go:42'],
    dedupVerified: true,
  }).action, 'summary');
});

test('summary-only withholding never creates an effect when evidence or dedup is unavailable', () => {
  const admission = admit(defaultRun());
  const stable = fingerprint('go-ci:TestSomething:internal/value.go');
  const base = {
    admission,
    proposedFingerprint: stable,
    diffLinks: ['internal/value.go:42'],
  };
  assert.deepEqual(publicationDecision(base), {
    action: 'summary',
    reason: 'deduplication is unavailable or unverified',
  });
  assert.equal(publicationDecision({ ...base, dedupVerified: true, summaryOnly: true }).action, 'summary');
  assert.equal(hasInfrastructureEvidence([{
    name: 'CI infrastructure',
    log: 'runner lost: infrastructure failure',
  }]), true);
  assert.equal(hasInfrastructureEvidence([{
    name: 'tests',
    log: '--- FAIL: TestSomething',
  }]), false);
  assert.equal(publicationDecision({
    admission,
    knownFlakes: [KNOWN_FLAKE_RULES[3]],
    dedupVerified: true,
    summaryOnly: true,
  }).action, 'summary');
});

test('race-note classification requires a verified same-repository current head', () => {
  const run = defaultRun({
    event: 'pull_request',
    head_branch: 'feature/race',
    pull_requests: [{ number: 88, base: { sha: 'c'.repeat(40) }, head: { sha: headSha } }],
  });
  const currentPull = {
    number: 88,
    base: { sha: 'd'.repeat(40), repo: { full_name: repository } },
    head: { sha: headSha, repo: { full_name: repository } },
  };
  const race = 'CI Doctor admission rejected: pull request base/merge-base admission is stale or unavailable';
  assert.equal(verifiedCurrentHeadRaceAssociation({
    run,
    pullRequest: currentPull,
    rejection: race,
  }), null, 'base drift without merge-parent log evidence must stay summary-only');
  assert.equal(verifiedCurrentHeadRaceAssociation({
    run,
    pullRequest: currentPull,
    rejection: race,
    logMarkerVerified: true,
  }).pullRequest, 88);
  assert.equal(verifiedCurrentHeadRaceAssociation({
    run,
    pullRequest: { ...currentPull, head: { ...currentPull.head, sha: 'b'.repeat(40) } },
    rejection: race,
    logMarkerVerified: true,
  }), null);
  assert.equal(verifiedCurrentHeadRaceAssociation({
    run,
    pullRequest: {
      ...currentPull,
      head: { ...currentPull.head, repo: { full_name: 'contributor/waza' } },
    },
    rejection: race,
    logMarkerVerified: true,
  }), null);
});

test('trusted output boundary fixes known-flake type and target and honors replay dedup', async t => {
  const directory = fs.mkdtempSync(path.join(__dirname, '.ci-doctor-finalize-known-'));
  t.after(() => fs.rmSync(directory, { recursive: true, force: true }));
  const job = {
    id: 501,
    name: 'Execute Tests (windows-latest)',
    labels: ['windows-latest'],
    conclusion: 'failure',
    failed_steps: [{ number: 3, name: 'Execute Tests', conclusion: 'failure', log_lines: { first: 1, last: 3 } }],
    log: [
      '[1] --- FAIL: TestBeforePublicationSerializesConcurrentCreatorMutations/dispatch',
      '[2] FAIL github.com/microsoft/waza/internal/executioncheckpoint',
      '[3] creator Distinct contender never reached the blocked mutation gate',
    ].join('\n'),
  };
  const knownFlakes = classifyKnownFlakes([job], references);
  const evidence = admittedEvidence({
    failed_jobs: [job],
    known_flakes: knownFlakes,
    known_flake_reference_evidence: knownReferenceEvidence(references),
    known_flakes_complete: true,
  });
  const fixture = writeFinalizerFixture(directory, evidence, {
    items: [{
      type: 'ci_doctor_effect',
      proposal: JSON.stringify({
        schema: 1,
        kind: 'waza.ci-doctor-evidence-request',
        classification: 'verify-evidence',
      }),
    }],
  });
  let comments = [];
  const github = {
    paginate: async () => comments,
    rest: {
      issues: { listComments: async () => { throw new Error('paginate should own listing'); } },
    },
  };
  const result = await finalizeEffects(github, automaticContext, null, {
    ...fixture,
    workflowSha,
  });
  const output = readFinalizerOutput(fixture.outputPath);
  assert.equal(result.action, 'comment');
  assert.equal(output.length, 1);
  assert.equal(output[0].type, 'add_comment');
  assert.equal(output[0].item_number, 1295);
  assert.match(output[0].body, /CI-Doctor-Key: `ci-doctor:v3:known-flake:49169003316`/);
  assert.match(output[0].body, /Generated by \[Waza CI Doctor\].*\/actions\/runs\/9001/);
  assert.doesNotMatch(output[0].body, /item_number|update_issue|target/);

  comments = [{ body: output[0].body }];
  const replay = await finalizeEffects(github, automaticContext, null, {
    ...fixture,
    workflowSha,
  });
  assert.equal(replay.action, 'skip');
  assert.deepEqual(readFinalizerOutput(fixture.outputPath), []);
});

test('trusted executor permits only fixed issue and comment API effects', async () => {
  const calls = [];
  const github = {
    rest: {
      issues: {
        createComment: async request => calls.push(['comment', request]),
        create: async request => calls.push(['issue', request]),
      },
    },
  };
  const comment = {
    type: 'add_comment',
    repo: repository,
    item_number: 1295,
    body: 'verified',
  };
  const issue = {
    type: 'create_issue',
    repo: repository,
    title: 'Novel regression',
    body: 'verified',
  };
  await executeApprovedEffects(github, { action: 'comment', approvedItems: [comment] }, comment);
  await executeApprovedEffects(github, { action: 'issue', approvedItems: [issue] }, issue);
  assert.equal(calls[0][0], 'comment');
  assert.equal(calls[0][1].issue_number, 1295);
  assert.equal(calls[1][0], 'issue');
  assert.equal(calls[1][1].title, '[ci-doctor] Novel regression');
  assert.equal(calls[1][1].labels, undefined);
  const invalid = {
    type: 'update_issue',
    repo: repository,
  };
  await assert.rejects(() => executeApprovedEffects(
    github,
    { action: 'issue', approvedItems: [invalid] },
    invalid,
  ), /effect type/);
  assert.equal(calls.length, 2);
});

test('trusted output boundary routes only a verified current-head stale-base race note', async t => {
  const directory = fs.mkdtempSync(path.join(__dirname, '.ci-doctor-finalize-race-'));
  t.after(() => fs.rmSync(directory, { recursive: true, force: true }));
  const raceEvidence = admittedEvidence({
    admitted: false,
    route: { path: workflowPath, id: '42', name: 'Go Build and Test' },
    source: {
      ...admittedEvidence().source,
      event: 'pull_request',
      branch: 'feature/race',
    },
    association: {
      kind: 'same-repository-pr-current-head',
      publishable: false,
      pullRequest: 88,
      noteEligible: true,
      reason: 'base-mismatch',
      logMarkerVerified: true,
      sourceBaseSha: 'c'.repeat(40),
      currentBaseSha: 'd'.repeat(40),
      headSha,
      headRepository: repository,
    },
    evidence_complete: false,
    summary_only: true,
  });
  const fixture = writeFinalizerFixture(directory, raceEvidence, {
    items: [{
      type: 'ci_doctor_effect',
      proposal: JSON.stringify({
        schema: 1,
        kind: 'waza.ci-doctor-evidence-request',
        classification: 'verify-evidence',
      }),
    }],
  });
  const pull = {
    number: 88,
    state: 'open',
    base: { sha: 'd'.repeat(40), repo: { full_name: repository } },
    head: { sha: headSha, repo: { full_name: repository } },
  };
  const github = {
    paginate: async () => [],
    rest: {
      pulls: { get: async () => ({ data: pull }) },
      issues: { listComments: async () => { throw new Error('paginate should own listing'); } },
    },
  };
  const result = await finalizeEffects(github, automaticContext, null, {
    ...fixture,
    workflowSha,
  });
  const output = readFinalizerOutput(fixture.outputPath);
  assert.equal(result.action, 'comment');
  assert.equal(output[0].type, 'add_comment');
  assert.equal(output[0].item_number, 88);
  assert.match(output[0].body, /refresh the PR base branch/);
  assert.match(output[0].body, /CI-Doctor-Key: `ci-doctor:v3:merge-base-race:49169003316`/);

  github.rest.pulls.get = async () => ({ data: { ...pull, head: { ...pull.head, sha: 'b'.repeat(40) } } });
  const stale = await finalizeEffects(github, automaticContext, null, {
    ...fixture,
    workflowSha,
  });
  assert.equal(stale.action, 'summary');
  assert.deepEqual(readFinalizerOutput(fixture.outputPath), []);
});

test('trusted output boundary validates exact candidate line and source binding', async t => {
  const directory = fs.mkdtempSync(path.join(__dirname, '.ci-doctor-finalize-regression-'));
  t.after(() => fs.rmSync(directory, { recursive: true, force: true }));
  const patch = '@@ -1,1 +1,2 @@\n old\n+new';
  const job = {
    id: 501,
    name: 'Execute Tests (ubuntu-latest)',
    labels: ['ubuntu-latest'],
    conclusion: 'failure',
    failed_steps: [{ number: 3, name: 'Execute Tests', conclusion: 'failure', log_lines: { first: 1, last: 1 } }],
    log: '[1] TestSomething failed for Value',
  };
  const candidate = {
    schema: 1,
    kind: 'waza.ci-doctor-diagnostic-candidate',
    classification: 'novel-regression',
    source: {
      run_id: 49169003316,
      run_attempt: 1,
      head_sha: headSha,
      workflow_path: workflowPath,
    },
    job_id: 501,
    step_number: 3,
    step: 'Execute Tests',
    failure_key: 'TestSomething failed for Value',
    diff: { path: 'internal/value.go', line: 2 },
    summary: 'The exact changed value now rejects the observed command.',
  };
  const evidence = admittedEvidence({
    failed_jobs: [job],
    diff_files: [{
      path: 'internal/value.go',
      status: 'modified',
      patch,
      added_lines: patchAddedLines(patch),
    }],
  });
  const fixture = writeFinalizerFixture(directory, evidence, {
    items: [{ type: 'ci_doctor_effect', proposal: JSON.stringify(candidate) }],
  });
  const github = {
    paginate: async (endpoint) => endpoint ? [] : [],
    rest: {
      issues: { listForRepo: async () => { throw new Error('paginate should own listing'); } },
    },
  };
  const result = await finalizeEffects(github, automaticContext, null, {
    ...fixture,
    workflowSha,
  });
  const output = readFinalizerOutput(fixture.outputPath);
  assert.equal(result.action, 'issue');
  assert.equal(output.length, 1);
  assert.equal(output[0].type, 'create_issue');
  assert.equal(output[0].repo, repository);
  assert.match(output[0].body, /internal\/value\.go#L2/);
  assert.match(output[0].body, /Head SHA: `aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa`/);
  assert.match(output[0].body, /Generated by \[Waza CI Doctor\]/);
  assert.doesNotMatch(output[0].body, /The exact changed value now rejects/);

  candidate.source.head_sha = 'b'.repeat(40);
  fs.writeFileSync(fixture.proposalsPath, JSON.stringify({
    items: [{ type: 'ci_doctor_effect', proposal: JSON.stringify(candidate) }],
  }));
  const invalid = await finalizeEffects(github, automaticContext, null, {
    ...fixture,
    workflowSha,
  });
  assert.equal(invalid.action, 'summary');
  assert.deepEqual(readFinalizerOutput(fixture.outputPath), []);
});

test('trusted output boundary publishes a bounded set of distinct fingerprints and dedups each', async t => {
  const directory = fs.mkdtempSync(path.join(__dirname, '.ci-doctor-finalize-many-'));
  t.after(() => fs.rmSync(directory, { recursive: true, force: true }));
  const evidence = admittedEvidence({
    failed_jobs: [501, 502].map(id => ({
      id,
      name: `Execute Tests ${id}`,
      labels: ['ubuntu-latest'],
      conclusion: 'failure',
      failed_steps: [{ number: 3, name: 'Execute Tests', conclusion: 'failure', log_lines: { first: 1, last: 1 } }],
      log: `[1] Regression ${id} failed`,
    })),
    diff_files: [1, 2].map(line => ({
      path: `internal/value${line}.go`,
      status: 'modified',
      patch: `@@ -1,1 +1,2 @@\n old\n+new${line}`,
      added_lines: [2],
    })),
  });
  const candidates = [501, 502].map((jobId, index) => ({
    schema: 1,
    kind: 'waza.ci-doctor-diagnostic-candidate',
    classification: 'novel-regression',
    source: {
      run_id: evidence.source.runId,
      run_attempt: evidence.source.attempt,
      head_sha: evidence.source.headSha,
      workflow_path: evidence.route.path,
    },
    job_id: jobId,
    step_number: 3,
    step: 'Execute Tests',
    failure_key: `Regression ${jobId} failed`,
    diff: { path: `internal/value${index + 1}.go`, line: 2 },
  }));
  const fixture = writeFinalizerFixture(directory, evidence, {
    items: candidates.map(candidate => ({
      type: 'ci_doctor_effect',
      proposal: JSON.stringify(candidate),
    })),
  });
  let persistedBodies = [];
  const github = {
    paginate: async () => persistedBodies.map(body => ({ title: '[ci-doctor] Previous regression', body })),
    rest: {
      issues: { listForRepo: async () => { throw new Error('paginate should own listing'); } },
    },
  };
  const result = await finalizeEffects(github, automaticContext, null, {
    ...fixture,
    workflowSha,
  });
  const output = readFinalizerOutput(fixture.outputPath);
  assert.equal(result.action, 'effects');
  assert.equal(output.length, 2);
  assert.equal(new Set(output.map(item => item.body.match(/CI-Doctor-Key: `([^`]+)`/)[1])).size, 2);

  persistedBodies = output.map(item => item.body);
  const replay = await finalizeEffects(github, automaticContext, null, {
    ...fixture,
    workflowSha,
  });
  assert.equal(replay.action, 'skip');
  assert.deepEqual(readFinalizerOutput(fixture.outputPath), []);
  fs.writeFileSync(fixture.proposalsPath, JSON.stringify({
    items: [
      ...candidates.map(candidate => ({
        type: 'ci_doctor_effect',
        proposal: JSON.stringify(candidate),
      })),
      { type: 'ci_doctor_effect', proposal: '{"target":999}' },
    ],
  }));
  const malformedBatch = await finalizeEffects(github, automaticContext, null, {
    ...fixture,
    workflowSha,
  });
  assert.equal(malformedBatch.action, 'summary');
  assert.match(malformedBatch.reason, /proposal|evidence request/);
  assert.deepEqual(readFinalizerOutput(fixture.outputPath), []);
  fs.writeFileSync(fixture.proposalsPath, JSON.stringify({
    items: Array.from({ length: MAX_PROPOSALS + 1 }, () => ({
      type: 'ci_doctor_effect',
      proposal: JSON.stringify(candidates[0]),
    })),
  }));
  const overBound = await finalizeEffects(github, automaticContext, null, {
    ...fixture,
    workflowSha,
  });
  assert.equal(overBound.action, 'summary');
  assert.deepEqual(readFinalizerOutput(fixture.outputPath), []);
  assert.equal(MAX_PROPOSALS, MAX_REGRESSION_ISSUES);
  assert(MAX_PROPOSALS < 10);
});

test('recurring failure classes require a prevention check and label each recurrence once', async t => {
  const directory = fs.mkdtempSync(path.join(__dirname, '.ci-doctor-finalize-prevention-'));
  t.after(() => fs.rmSync(directory, { recursive: true, force: true }));
  const failureKey = 'complexity internal/value.go:Fn: recorded 20, measured 18';
  const patch = '@@ -1,1 +1,2 @@\n old\n+new';
  const evidence = admittedEvidence({
    failed_jobs: [{
      id: 501,
      name: 'Lint',
      labels: ['ubuntu-latest'],
      conclusion: 'failure',
      failed_steps: [{ number: 3, name: 'Run lint', conclusion: 'failure', log_lines: { first: 1, last: 1 } }],
      log: `[1] ${failureKey}`,
    }],
    diff_files: [{ path: 'internal/value.go', status: 'modified', patch, added_lines: patchAddedLines(patch) }],
  });
  const fixture = writeFinalizerFixture(directory, evidence, {
    items: [{
      type: 'ci_doctor_effect',
      proposal: JSON.stringify({
        schema: 1,
        kind: 'waza.ci-doctor-diagnostic-candidate',
        classification: 'novel-regression',
        source: {
          run_id: evidence.source.runId,
          run_attempt: evidence.source.attempt,
          head_sha: evidence.source.headSha,
          workflow_path: evidence.route.path,
        },
        job_id: 501,
        step_number: 3,
        step: 'Run lint',
        failure_key: failureKey,
        diff: { path: 'internal/value.go', line: 2 },
      }),
    }],
  });
  let issues = [];
  let comments = [];
  const listComments = async () => { throw new Error('paginate should own listing'); };
  const github = {
    paginate: async method => method === listComments
      ? comments
      : issues.map(issue => ({ title: '[ci-doctor] Earlier regression', labels: [], ...issue })),
    rest: { issues: { listComments, listForRepo: async () => { throw new Error('paginate should own listing'); } } },
  };
  const finalize = async () => {
    const result = await finalizeEffects(github, automaticContext, null, { ...fixture, workflowSha });
    return { result, output: readFinalizerOutput(fixture.outputPath) };
  };

  const first = await finalize();
  assert.equal(first.result.action, 'issue');
  assert.equal(first.output[0].labels, undefined);
  assert.doesNotMatch(first.output[0].body, /## Prevention check/);
  const classLine = first.output[0].body.match(/^CI-Doctor-Class: `ci-doctor:v3:class:[0-9a-f]{20}`$/m)?.[0];
  const keyLine = first.output[0].body.match(/^CI-Doctor-Key: `ci-doctor:v3:regression:[0-9a-f]{20}`$/m)?.[0];
  assert(classLine && keyLine, 'new issues carry durable class and fingerprint markers');
  const otherRun = '- Source: [run 1](https://github.com/microsoft/waza/actions/runs/1)';

  issues = [{ number: 77, body: `${otherRun}\n\n${classLine}` }];
  const classRecurrence = await finalize();
  assert.equal(classRecurrence.result.action, 'issue');
  assert.deepEqual(classRecurrence.output[0].labels, [PREVENTION_LABEL]);
  assert.match(classRecurrence.output[0].body, /## Prevention check\n\nThis failure class has recurred \(2 CI Doctor occurrences\)/);
  assert.match(classRecurrence.output[0].body, /- Related occurrences: #77\n- Required check: `go run \.\/\.github\/scripts\/complexity check/);

  issues = [{ number: 88, body: `${otherRun}\n\n${keyLine}` }];
  const exactRecurrence = await finalize();
  assert.equal(exactRecurrence.result.action, 'effects');
  assert.equal(exactRecurrence.output.length, 1);
  assert.equal(exactRecurrence.output[0].type, 'label_prevention');
  assert.equal(exactRecurrence.output[0].item_number, 88);
  assert.match(exactRecurrence.output[0].body, /^## Prevention check\n/);
  assert.match(exactRecurrence.output[0].body, /Recurred in \[run 49169003316\]/);
  assert.match(exactRecurrence.output[0].body, /CI-Doctor-Key: `ci-doctor:v3:prevention:[0-9a-f]{20}`/);

  issues = [{ number: 90, state: 'closed', body: `${otherRun}\n\n${keyLine}` }];
  const closedRecurrence = await finalize();
  assert.equal(closedRecurrence.result.action, 'issue', 'a closed issue does not absorb a returning failure');
  assert.deepEqual(closedRecurrence.output[0].labels, [PREVENTION_LABEL]);
  assert.match(closedRecurrence.output[0].body, /- Related occurrences: #90\n/);

  const preventionBody = exactRecurrence.output[0].body;
  const preventionComment = { user: { login: 'github-actions[bot]' }, body: preventionBody };
  issues = [{ number: 88, body: `${otherRun}\n\n${keyLine}`, labels: [{ name: PREVENTION_LABEL }] }];
  for (const untrusted of [
    { user: { login: 'someone' }, body: preventionBody },
    { user: { login: 'github-actions[bot]' }, body: `quoted: ${preventionBody}` },
  ]) {
    comments = [untrusted];
    const spoofed = await finalize();
    assert.equal(spoofed.output[0].type, 'label_prevention', 'untrusted or quoted markers do not count');
    assert.match(spoofed.output[0].body, /^## Prevention check\n/);
  }
  comments = [];
  const labelOnly = await finalize();
  assert.equal(labelOnly.output[0].type, 'label_prevention', 'a label without the comment is reconciled');
  assert.match(labelOnly.output[0].body, /^## Prevention check\n/);
  comments = [{ ...preventionComment, body: preventionBody.replace(/\n/g, '\r\n') }];
  issues = [{ number: 88, body: `${otherRun}\n\n${keyLine}`, labels: [{ name: PREVENTION_LABEL }] }];
  assert.equal((await finalize()).result.action, 'skip', 'a CRLF prevention comment is recognized');
  comments = [preventionComment];
  issues = [{ number: 88, body: `${otherRun}\n\n${keyLine}` }];
  const commentOnly = await finalize();
  assert.equal(commentOnly.output[0].type, 'label_prevention', 'a comment without the label is reconciled');
  assert.equal(commentOnly.output[0].body, undefined, 'the published comment is not repeated');

  for (const replay of [
    { number: 88, body: `${otherRun}\n\n${keyLine}`, labels: [{ name: PREVENTION_LABEL }] },
    { number: 89, body: `- Source: [run ${evidence.source.runId}](x)\n\n${keyLine}` },
  ]) {
    issues = [replay];
    const skipped = await finalize();
    assert.equal(skipped.result.action, 'skip', `issue #${replay.number} must not be labeled again`);
    assert.deepEqual(skipped.output, []);
  }

  issues = [];
  const proposal = JSON.parse(JSON.parse(fs.readFileSync(fixture.proposalsPath, 'utf8')).items[0].proposal);
  fs.writeFileSync(fixture.proposalsPath, JSON.stringify({
    items: [{ type: 'ci_doctor_effect', proposal: JSON.stringify({ ...proposal, failure_key: 'recorded 20, measured 18' }) }],
  }));
  const substring = await finalize();
  assert.equal(substring.output[0].body.match(/^CI-Doctor-Class: .*$/m)?.[0], classLine,
    'the class comes from the trusted log line, not the selected substring');

  for (const [same, left, right] of [
    [true, ['Shard 1', 'pkg/a.go:9 failed 3 times'], ['Shard 2', 'other/a.go:12 failed 4 times']],
    [false, ['Tests', 'config_test.go:42: expected 3, got 4'], ['Tests', 'runner/cache_test.go:100: expected 1, got 2']],
    [true, ['Lint', 'complexity internal/a.go:Fn: recorded 20, measured 18'], ['Lint', 'complexity cmd/b.go:G: recorded 39, measured 40']],
    [false, ['Shard 1', 'pkg/a.go:9 failed 3 times'], ['Shard 1', 'pkg/a.go:9 passed 3 times']],
    [false, ['Tests', '--- FAIL: TestParseConfig/invalid_yaml'], ['Tests', '--- FAIL: TestDeleteWorkspace/symlink_escape']],
    [false, ['Tests', '--- FAIL: TestParseSkillName/valid_SKILL.md'], ['Tests', '--- FAIL: TestDiscover/finds_trigger_tests.yaml']],
    [false, ['Tests', '--- FAIL: TestParse/item1'], ['Tests', '--- FAIL: TestParse/item2']],
    [true, ['Tests', 'value_test.go:9: TestX failed'], ['Tests', 'other/value_test.go:41: TestX failed']],
    [false, ['Tests', 'TestBatch1: timed out'], ['Tests', 'TestBatch2: timed out']],
    [false, ['Tests', '{TestBatch1}'], ['Tests', '{TestBatch2}']],
    [true, ['Tests', '--- FAIL: TestParse/item1'], ['Tests', '--- FAIL: {TestParse/item1}']],
    [true, ['Site', 'one/styles.css:9 invalid'], ['Site', 'two/styles.css:42 invalid']],
    [true, ['Pack', 'a/archive.7z:1 bad'], ['Pack', 'b/archive.7z:2 bad']],
    [false, ['Pack', 'a/file.css/target1'], ['Pack', 'b/file.css/target2']],
  ]) {
    assert.equal(failureClass(workflowPath, ...left) === failureClass(workflowPath, ...right), same,
      `${left[1]} vs ${right[1]}`);
  }
});

test('infrastructure failure classes are recorded without a changed line', async t => {
  const proxyLine = 'go: google.golang.org/protobuf@v1.36.12: read "https://proxy.golang.org/google.golang.org/protobuf/@v/v1.36.12.zip": stream error: stream ID 979; INTERNAL_ERROR; received from peer';
  const proxySteps = [{ number: 4, name: 'Download modules', log_lines: { first: 2, last: 2 } }];
  assert.equal(goProxyStreamStep(`setup\n${proxyLine}`, proxySteps), 'Download modules');
  assert.equal(goProxyStreamStep(`${proxyLine}\nsetup`, proxySteps), undefined, 'lines outside the failed step do not match');
  const proxyJob = { id: 601, name: 'Docker', failed_steps: proxySteps, log: '' };
  const buildxJob = { id: 602, name: 'Image', failed_steps: [{ number: 2, name: 'Set up Docker Buildx' }], log: '' };
  const lint = minutes => ({
    id: 603, name: 'Lint', started_at: '2026-12-16T00:00:00Z',
    completed_at: new Date(Date.parse('2026-12-16T00:00:00Z') + minutes * 60000).toISOString(),
    steps: [{ name: 'Verify configuration and run golangci-lint', conclusion: 'cancelled' }],
  });
  assert.deepEqual(classifyInfraFailures([proxyJob, buildxJob], [lint(10)], new Map([[601, 'Download modules']]))
    .map(match => [match.id, match.jobId]),
    [['go-module-proxy-stream', 601], ['docker-buildx-setup', 602], ['lint-timeout', 603]]);
  assert.deepEqual(classifyInfraFailures([proxyJob], [lint(9.5)]), [],
    'an unmatched proxy job and a superseded Lint cancellation are not infrastructure classes');

  const directory = fs.mkdtempSync(path.join(__dirname, '.ci-doctor-finalize-infra-'));
  t.after(() => fs.rmSync(directory, { recursive: true, force: true }));
  const failure = { id: 'docker-buildx-setup', jobId: 602, job: 'Image', step: 'Set up Docker Buildx' };
  const request = { items: [{ type: 'ci_doctor_effect',
    proposal: JSON.stringify({ schema: 1, kind: 'waza.ci-doctor-evidence-request', classification: 'verify-evidence' }) }] };
  const fixture = writeFinalizerFixture(directory,
    admittedEvidence({ infra_failures: [failure], summary_only: true, evidence_complete: false }), request);
  let issues = [];
  let comments = [];
  const listComments = async () => [];
  const github = {
    paginate: async method => method === listComments ? comments
      : issues.map(issue => ({ title: '[ci-doctor] Infrastructure', labels: [], ...issue })),
    rest: { issues: { listComments, listForRepo: async () => [] } },
  };
  const finalize = async () => {
    const result = await finalizeEffects(github, automaticContext, null, { ...fixture, workflowSha });
    return { result, output: readFinalizerOutput(fixture.outputPath) };
  };
  const key = 'CI-Doctor-Key: `ci-doctor:v3:infra:docker-buildx-setup`';
  const first = await finalize();
  assert.equal(first.result.action, 'issue');
  assert.equal(first.output[0].title, 'Infrastructure: Docker Buildx setup failure');
  assert.equal(first.output[0].labels, undefined);
  assert(first.output[0].body.split('\n').includes(key));

  const otherRun = `- Source: [run 1](x)\n\n${key}`;
  issues = [{ number: 70, body: otherRun }];
  const repeat = await finalize();
  assert.equal(repeat.output[0].type, 'label_prevention');
  assert.equal(repeat.output[0].item_number, 70);
  assert.match(repeat.output[0].body, /^## Prevention check\n[\s\S]*registry login[\s\S]*ci-doctor:v3:prevention:infra:docker-buildx-setup`/);

  comments = [{ user: { login: 'github-actions[bot]' }, body: repeat.output[0].body }];
  issues = [{ number: 70, body: otherRun, labels: [{ name: PREVENTION_LABEL }] }];
  assert.equal((await finalize()).result.action, 'skip', 'a reconciled recurrence is not repeated');
  issues = [{ number: 71, body: `- Source: [run 49169003316](x)\n\n${key}` }];
  assert.equal((await finalize()).result.action, 'skip', 'a replay of the creating run is skipped');

  issues = [{ number: 70, state: 'closed', body: otherRun }];
  const reopened = await finalize();
  assert.equal(reopened.result.action, 'issue');
  assert.deepEqual(reopened.output[0].labels, [PREVENTION_LABEL]);
  assert.match(reopened.output[0].body, /- Related occurrences: #70\n/);

  fs.writeFileSync(fixture.evidencePath, JSON.stringify(admittedEvidence({ infra_failures: [{ ...failure, id: 'toString' }] })));
  assert.equal((await finalize()).result.action, 'summary', 'only trusted rule IDs are recorded');

  const writes = [];
  const executor = { rest: { issues: { create: async request => writes.push(request) } } };
  const bounded = Array.from({ length: MAX_REGRESSION_ISSUES + 4 }, (_, index) =>
    ({ type: 'create_issue', repo: repository, title: `Effect ${index}`, body: 'verified' }));
  await executeApprovedEffects(executor, { approvedItems: bounded }, bounded);
  assert.equal(writes.length, MAX_REGRESSION_ISSUES + 4, 'every infrastructure rule fits beside a full batch');
  const overflow = [...bounded, bounded[0]];
  await assert.rejects(executeApprovedEffects(executor, { approvedItems: overflow }, overflow), /explicit bound/);
});

test('trusted executor labels only with the fixed prevention label', async () => {
  const calls = [];
  const github = {
    rest: {
      issues: {
        addLabels: async request => calls.push(['label', request]),
        createComment: async request => calls.push(['comment', request]),
        create: async request => calls.push(['issue', request]),
      },
    },
  };
  const prevention = { type: 'label_prevention', repo: repository, item_number: 88, body: 'verified' };
  const labeled = { type: 'create_issue', repo: repository, title: 'Recurring', body: 'verified', labels: [PREVENTION_LABEL] };
  await executeApprovedEffects(github, { approvedItems: [prevention, labeled] }, [prevention, labeled]);
  assert.deepEqual(calls.map(([kind, request]) => [kind, request.issue_number, request.labels]), [
    ['comment', 88, undefined],
    ['label', 88, [PREVENTION_LABEL]],
    ['issue', undefined, [PREVENTION_LABEL]],
  ]);
  const labelOnly = { type: 'label_prevention', repo: repository, item_number: 88 };
  await executeApprovedEffects(github, { approvedItems: [labelOnly] }, labelOnly);
  assert.deepEqual(calls.slice(3).map(([kind]) => kind), ['label']);
  calls.length = 3;
  let stale = false;
  await assert.rejects(() => executeApprovedEffects(github, { approvedItems: [prevention] }, prevention, {
    beforeWrite: async () => {
      if (stale) throw new Error('PR head changed');
      stale = true;
    },
  }), /PR head changed/);
  assert.deepEqual(calls.slice(3).map(([kind]) => kind), ['comment'], 'the label write rechecks the boundary');
  calls.length = 3;
  for (const invalid of [
    { ...labeled, labels: ['go:yes'] },
    { ...labeled, labels: [PREVENTION_LABEL, 'go:yes'] },
    { ...prevention, item_number: 0 },
  ]) {
    await assert.rejects(() => executeApprovedEffects(github, { approvedItems: [invalid] }, invalid),
      /labels are invalid|prevention target is invalid/);
  }
  assert.equal(calls.length, 3);
});

test('compiler-emitted custom safe-output path reruns validation before performing one real API effect in the mock', async t => {
  const directory = fs.mkdtempSync(path.join(__dirname, '.ci-doctor-apply-effects-'));
  t.after(() => fs.rmSync(directory, { recursive: true, force: true }));
  const run = defaultRun();
  const patchSecret = `github_pat_11PATCH0${'q7R'.repeat(20)}`;
  const labelSecret = `ghp_${'L4b'.repeat(12)}`;
  const job = {
    id: 801,
    name: 'Execute Tests (ubuntu-latest)',
    labels: ['ubuntu-latest', labelSecret],
    conclusion: 'failure',
    html_url: `https://github.com/microsoft/waza/actions/runs/${run.id}/job/801`,
    steps: [{
      number: 3,
      name: 'Execute Tests',
      conclusion: 'failure',
      started_at: '2026-12-14T10:00:05Z',
      completed_at: '2026-12-14T10:00:06Z',
    }],
  };
  const candidate = {
    schema: 1,
    kind: 'waza.ci-doctor-diagnostic-candidate',
    classification: 'novel-regression',
    source: {
      run_id: run.id,
      run_attempt: run.run_attempt,
      head_sha: run.head_sha,
      workflow_path: workflowPath,
    },
    job_id: job.id,
    step_number: 3,
    step: 'Execute Tests',
    failure_key: 'RegressionOne failed',
    diff: { path: 'internal/value.go', line: 2 },
  };
  const proposalsPath = path.join(directory, 'agent_output.json');
  fs.writeFileSync(proposalsPath, JSON.stringify({
    items: [{ type: 'ci_doctor_effect', proposal: JSON.stringify(candidate) }],
  }));
  const writes = [];
  const listJobs = async () => {};
  const listIssues = async () => {};
  const github = {
    paginate: async (endpoint, parameters) => {
      if (endpoint === listJobs) {
        assert.equal(parameters.attempt_number, 1);
        return [{ ...job, run_attempt: 1 }];
      }
      if (endpoint === listIssues) return [];
      throw new Error('unexpected pagination endpoint');
    },
    rest: {
      actions: {
        getWorkflowRun: async () => ({ data: run }),
        getWorkflow: async ({ workflow_id }) => {
          assert.equal(workflow_id, run.workflow_id);
          return { data: workflow() };
        },
        listJobsForWorkflowRunAttempt: listJobs,
        downloadJobLogsForWorkflowRun: async () => ({
          data: '2026-12-14T10:00:01.0000000Z setup\n2026-12-14T10:00:05.5000000Z RegressionOne failed',
        }),
      },
      issues: {
        get: async () => ({ data: { body: references.issueBody } }),
        getComment: async ({ comment_id }) => ({
          data: { body: references.comments[`issuecomment-${comment_id}`] },
        }),
        listForRepo: listIssues,
        create: async request => {
          writes.push(request);
          return { data: { number: 1400 } };
        },
      },
      repos: {
        getCommit: async () => ({
          data: {
            sha: run.head_sha,
            files: [{
              filename: 'internal/value.go',
              status: 'modified',
              additions: 1,
              deletions: 0,
              patch: `@@ -1,1 +1,3 @@\n old\n+new\n+const leaked = "${patchSecret}";`,
            }],
          },
        }),
      },
    },
  };
  const context = {
    eventName: 'workflow_run',
    runId: 9001,
    payload: { workflow_run: eventRun(run) },
    get repo() { return { owner: 'microsoft', repo: 'waza' }; },
  };
  const result = await applyEffects(github, context, {
    summary: { addRaw: () => ({ write: async () => {} }) },
  }, {
    proposalsPath,
    workflowSha,
    outputDirectory: directory,
  });
  assert.equal(result.action, 'issue');
  assert.equal(writes.length, 1);
  assert.equal(writes[0].title.startsWith('[ci-doctor]'), true);
  assert.equal(writes[0].labels, undefined);
  const written = fs.readdirSync(directory)
    .map(name => fs.readFileSync(path.join(directory, name), 'utf8')).join('\n');
  assert.match(written, /\[credential-redacted\]/, 'evidence was written and inspected');
  assert.equal(written.includes(patchSecret), false, 'diff patch credentials are redacted from evidence');
  assert.equal(written.includes(labelSecret), false, 'runner label credentials are redacted from evidence');
  assert.equal(JSON.stringify(writes).includes(patchSecret), false);
});

test('review regressions: diff, flake, fingerprint, infrastructure and admission bindings', async t => {
  assert.deepEqual(patchAddedLines('@@ -1,1 +1,3 @@\n old\n+++count;\n+next'), [2, 3]);

  const passingCancelSubtest = '--- PASS: TestRunnerTerminalUnsupportedDeadlinePreservesCallerFile/canceled (0.01s)';
  assert.equal(hasInfrastructureEvidence([{ log: `${passingCancelSubtest}\n--- FAIL: TestReal` }]), false);
  assert.equal(hasInfrastructureEvidence([{ log: 'No space left on device' }]), true);

  const flakeRule = KNOWN_FLAKE_RULES.find(rule => rule.id === 'checkpoint-creator-dispatch');
  const job = {
    id: 901,
    name: 'Execute Tests (windows-latest)',
    failed_steps: [{ number: 4, name: 'Execute Tests', conclusion: 'failure', log_lines: { first: 2, last: 3 } }],
    log: [
      '[1] setup_test.go:4: earlier step printed value_test.go:9: EarlierStepOnly',
      '[2] before_concurrency_test.go:102: creator Distinct contender never reached the blocked mutation gate',
      '[3] value_test.go:9: NovelFailure happened',
    ].join('\n'),
  };
  const evidence = admittedEvidence({
    failed_jobs: [job],
    known_flakes: [{ ...flakeRule, jobId: job.id, job: job.name }],
    diff_files: [{
      path: 'internal/value.go',
      added_lines: [2, 3],
      patch: '@@ -1,1 +1,3 @@\n old\n+first change\n+second change',
    }],
  });
  const candidate = (failureKey, line) => ({
    schema: 1,
    kind: 'waza.ci-doctor-diagnostic-candidate',
    classification: 'novel-regression',
    source: { run_id: evidence.source.runId, run_attempt: 1, head_sha: headSha, workflow_path: workflowPath },
    job_id: job.id,
    step_number: 4,
    step: 'Execute Tests',
    failure_key: failureKey,
    diff: { path: 'internal/value.go', line },
  });
  assert.throws(() => validateRegressionCandidate(evidence,
    candidate('before_concurrency_test.go:102: creator Distinct contender never reached the blocked mutation gate', 2)),
  /known-flake signature/);
  const first = validateRegressionCandidate(evidence, candidate('value_test.go:9: NovelFailure happened', 2));
  const second = validateRegressionCandidate(evidence, candidate('value_test.go:9: NovelFailure happened', 3));
  assert.notEqual(first.fingerprint, second.fingerprint);
  assert.equal(first.fingerprint,
    validateRegressionCandidate(evidence, candidate('value_test.go:9: NovelFailure happened', 2)).fingerprint);
  assert.throws(() => validateRegressionCandidate(evidence,
    candidate('value_test.go:9: EarlierStepOnly', 2)), /failed step log evidence/);
  assert.throws(() => validateRegressionCandidate(evidence,
    candidate('before_concurrency_test.go:102', 2)), /known-flake signature/,
  'a prefix of a known-flake log entry cannot become a novel failure key');
  const repeated = structuredClone(evidence);
  repeated.diff_files[0] = {
    path: 'internal/value.go',
    added_lines: [2, 3],
    patch: '@@ -1,1 +1,3 @@\n old\n+return err\n+return err',
  };
  assert.notEqual(
    validateRegressionCandidate(repeated, candidate('value_test.go:9: NovelFailure happened', 2)).fingerprint,
    validateRegressionCandidate(repeated, candidate('value_test.go:9: NovelFailure happened', 3)).fingerprint,
    'identical added lines at different occurrences have distinct fingerprints');
  const packageOnly = structuredClone(evidence);
  packageOnly.failed_jobs[0].log += '\n[3] FAIL github.com/microsoft/waza/internal/executioncheckpoint [build failed]';
  assert.doesNotThrow(() => validateRegressionCandidate(packageOnly,
    candidate('github.com/microsoft/waza/internal/executioncheckpoint [build failed]', 2)),
  'sharing only the package with a known flake does not suppress a distinct failure');
  assert.throws(() => validateRegressionCandidate(evidence, candidate('happened', 2)), /too short/);
  assert.throws(() => validateRegressionCandidate({ ...evidence, known_flakes_complete: true },
    candidate('value_test.go:9: NovelFailure happened', 2)), /fully explained by verified known flakes/);
  const flakeOnlyInSetup = {
    id: 902,
    name: 'Execute Tests (windows-latest)',
    labels: ['windows-latest'],
    conclusion: 'failure',
    failed_steps: [{ number: 4, name: 'Execute Tests', conclusion: 'failure', log_lines: { first: 4, last: 4 } }],
    log: [
      '[1] --- FAIL: TestBeforePublicationSerializesConcurrentCreatorMutations/dispatch',
      '[2] FAIL github.com/microsoft/waza/internal/executioncheckpoint',
      '[3] creator Distinct contender never reached the blocked mutation gate',
      '[4] value_test.go:9: NovelFailure happened',
    ].join('\n'),
  };
  assert.equal(classifyKnownFlakes([flakeOnlyInSetup], references).length, 0,
    'known-flake signatures outside the failed step do not verify a flake');
  assert.equal(classifyKnownFlakes([{ ...flakeOnlyInSetup,
    failed_steps: [{ ...flakeOnlyInSetup.failed_steps[0], log_lines: { first: 1, last: 4 } }] }], references).length, 1);
  let issueQuery;
  await listIssues({
    paginate: async (_method, query) => { issueQuery = query; return []; },
    rest: { issues: { listForRepo: async () => [] } },
  });
  assert.equal(issueQuery.creator, 'github-actions[bot]', 'issue dedup inventory is scoped to the workflow identity');
  const unscoped = structuredClone(evidence);
  delete unscoped.failed_jobs[0].failed_steps[0].log_lines;
  assert.throws(() => validateRegressionCandidate(unscoped,
    candidate('value_test.go:9: NovelFailure happened', 2)), /no verified log line range/);
  const stepLog = [
    '2026-12-14T10:00:00.1000000Z setup output',
    '2026-12-14T10:00:05.2000000Z test output',
    '2026-12-14T10:00:06.9000000Z --- FAIL: TestX',
    '2026-12-14T10:00:08.0000000Z post step',
  ].join('\r\n');
  assert.deepEqual(stepLogLineRange(stepLog,
    { started_at: '2026-12-14T10:00:05Z', completed_at: '2026-12-14T10:00:06Z' }), { first: 2, last: 3 });
  assert.equal(stepLogLineRange(stepLog, { started_at: null, completed_at: null }), null);
  assert.equal(stepLogLineRange('untimestamped', {
    started_at: '2026-12-14T10:00:05Z', completed_at: '2026-12-14T10:00:06Z' }), null);
  const boundaryLog = [
    '2026-12-14T10:00:04.1000000Z setup warning: value_test.go:9: BoundaryOnly',
    '2026-12-14T10:00:05.2000000Z setup still running',
    '2026-12-14T10:00:06.5000000Z --- FAIL: TestX',
    '2026-12-14T10:00:07.2000000Z post step',
  ].join('\n');
  const failedStep = { number: 4, started_at: '2026-12-14T10:00:05Z', completed_at: '2026-12-14T10:00:07Z' };
  const adjacent = [
    { number: 3, started_at: '2026-12-14T10:00:04Z', completed_at: '2026-12-14T10:00:05Z' },
    failedStep,
    { number: 5, started_at: '2026-12-14T10:00:07Z', completed_at: '2026-12-14T10:00:08Z' },
  ];
  assert.deepEqual(stepLogLineRange(boundaryLog, failedStep, adjacent), { first: 3, last: 3 },
    'boundary seconds shared with adjacent steps are excluded');
  assert.equal(stepLogLineRange(boundaryLog, failedStep, [
    { number: 3, started_at: '2026-12-14T10:00:05Z', completed_at: '2026-12-14T10:00:07Z' },
  ]), null, 'a step fully overlapped by another step has no attributable lines');
  assert.equal(stepLogLineRange(boundaryLog, failedStep, [
    { number: 9, started_at: '2026-12-14T10:00:06Z', completed_at: '2026-12-14T10:00:06Z' },
  ]), null, 'an excluded line inside the range withholds the range');

  const directory = fs.mkdtempSync(path.join(__dirname, '.ci-doctor-pr-diff-'));
  t.after(() => fs.rmSync(directory, { recursive: true, force: true }));
  const baseSha = 'b'.repeat(40);
  const run = defaultRun({
    event: 'pull_request',
    head_branch: 'feature',
    pull_requests: [{ number: 77, base: { sha: baseSha } }],
  });
  const pullRequest = {
    number: 77,
    state: 'open',
    base: { sha: baseSha, repo: { full_name: repository } },
    head: { sha: headSha, repo: { full_name: repository } },
  };
  const comparisons = [];
  const github = {
    paginate: async (_endpoint, parameters) => {
      if (parameters.attempt_number !== undefined) {
        return [{ id: 1, name: 'Execute Tests (ubuntu-latest)', conclusion: 'failure', run_attempt: 2, steps: [] }];
      }
      return [];
    },
    rest: {
      actions: {
        getWorkflowRun: async () => ({ data: run }),
        getWorkflow: async ({ workflow_id }) => {
          assert.equal(workflow_id, 42);
          return { data: workflow() };
        },
        downloadJobLogsForWorkflowRun: async () => ({ data: 'failure' }),
      },
      pulls: {
        get: async () => ({ data: pullRequest }),
        listFiles: async () => { throw new Error('PR diff must use immutable SHAs'); },
      },
      repos: {
        compareCommitsWithBasehead: async ({ basehead }) => {
          comparisons.push(basehead);
          return { data: { files: [] } };
        },
      },
      issues: {
        get: async () => ({ data: { body: references.issueBody } }),
        getComment: async ({ comment_id }) => ({
          data: { body: references.comments[`issuecomment-${comment_id}`] },
        }),
      },
    },
  };
  const prContext = { ...automaticContext, payload: { workflow_run: eventRun(run) } };
  const rerunAttempt = await prepareEvidence(github, prContext, {}, { outputDirectory: directory, workflowSha });
  assert.equal(rerunAttempt.summary_only, true);
  assert.match(rerunAttempt.rejection, /admitted source attempt/);

  github.paginate = async () => [];
  const admitted = await prepareEvidence(github, prContext, {}, { outputDirectory: directory, workflowSha });
  assert.equal(admitted.admitted, true);
  assert.deepEqual(comparisons, [`${baseSha}...${headSha}`]);
});

test('verified stale-base race rejection asks for exactly one evidence request', async t => {
  const directory = fs.mkdtempSync(path.join(__dirname, '.ci-doctor-race-notice-'));
  t.after(() => fs.rmSync(directory, { recursive: true, force: true }));
  const run = defaultRun({
    event: 'pull_request',
    head_branch: 'feature',
    pull_requests: [{ number: 78, base: { sha: 'c'.repeat(40) } }],
  });
  const github = {
    paginate: async () => [{
      id: 7002,
      conclusion: 'failure',
      run_attempt: 1,
      steps: [
        { number: 2, name: 'Setup', conclusion: 'success', started_at: '2026-12-14T10:00:01Z', completed_at: '2026-12-14T10:00:02Z' },
        { number: 3, name: 'Admission', conclusion: 'failure', started_at: '2026-12-14T10:00:05Z', completed_at: '2026-12-14T10:00:06Z' },
      ],
    }],
    rest: {
      actions: {
        getWorkflowRun: async () => ({ data: run }),
        getWorkflow: async () => ({ data: workflow() }),
        downloadJobLogsForWorkflowRun: async () => ({
          data: '2026-12-14T10:00:05.5000000Z Merge parents do not match event base and head',
        }),
      },
      pulls: {
        get: async () => ({
          data: {
            number: 78,
            state: 'open',
            base: { sha: 'd'.repeat(40), repo: { full_name: repository } },
            head: { sha: headSha, repo: { full_name: repository } },
          },
        }),
      },
    },
  };
  const evidence = await prepareEvidence(github, {
    ...automaticContext,
    payload: { workflow_run: eventRun(run) },
  }, {}, { outputDirectory: directory, workflowSha });
  assert.equal(evidence.admitted, false);
  assert.equal(evidence.association.noteEligible, true);
  assert.match(evidence.evidence_notice, /exactly one verify-evidence request/);
  const prompt = fs.readFileSync(path.join(__dirname, '..', 'workflows', 'ci-doctor.md'), 'utf8');
  assert.match(prompt, /`association\.noteEligible` is true,\s+emit exactly one `verify-evidence` request/);
});

test('known-flake reports recheck the PR head and escape untrusted display text', async t => {
  const directory = fs.mkdtempSync(path.join(__dirname, '.ci-doctor-flake-head-'));
  t.after(() => fs.rmSync(directory, { recursive: true, force: true }));
  const job = {
    id: 601,
    name: 'Execute Tests (windows-latest) @octocat\n[click](https://example.com)',
    labels: ['windows-latest'],
    conclusion: 'failure',
    failed_steps: [{ number: 3, name: 'Execute Tests', conclusion: 'failure', log_lines: { first: 1, last: 3 } }],
    log: [
      '[1] --- FAIL: TestBeforePublicationSerializesConcurrentCreatorMutations/dispatch',
      '[2] FAIL github.com/microsoft/waza/internal/executioncheckpoint',
      '[3] creator Distinct contender never reached the blocked mutation gate',
    ].join('\n'),
  };
  const baseSha = 'e'.repeat(40);
  const evidence = admittedEvidence({
    source: { ...admittedEvidence().source, event: 'pull_request', branch: 'feature/flake' },
    association: {
      kind: 'same-repository-pr',
      publishable: true,
      pullRequest: 90,
      sourceBaseSha: baseSha,
      currentBaseSha: baseSha,
      headSha,
      headRepository: repository,
    },
    failed_jobs: [job],
    known_flakes: classifyKnownFlakes([job], references),
    known_flake_reference_evidence: knownReferenceEvidence(references),
    known_flakes_complete: true,
  });
  assert.equal(evidence.known_flakes.length, 1);
  const fixture = writeFinalizerFixture(directory, evidence, {
    items: [{
      type: 'ci_doctor_effect',
      proposal: JSON.stringify({ schema: 1, kind: 'waza.ci-doctor-evidence-request', classification: 'verify-evidence' }),
    }],
  });
  let pullHead = 'b'.repeat(40);
  const github = {
    paginate: async () => [],
    rest: {
      pulls: {
        get: async () => ({ data: {
          number: 90,
          state: 'open',
          base: { sha: baseSha, repo: { full_name: repository } },
          head: { sha: pullHead, repo: { full_name: repository } },
        } }),
      },
      issues: { listComments: async () => { throw new Error('paginate should own listing'); } },
    },
  };
  const stale = await finalizeEffects(github, automaticContext, null, { ...fixture, workflowSha });
  assert.equal(stale.action, 'summary');
  assert.match(stale.reason, /head or base changed/);
  assert.deepEqual(readFinalizerOutput(fixture.outputPath), []);

  pullHead = headSha;
  const current = await finalizeEffects(github, automaticContext, null, { ...fixture, workflowSha });
  assert.equal(current.action, 'comment');
  const [comment] = readFinalizerOutput(fixture.outputPath);
  assert.match(comment.body, /job: `Execute Tests \(windows-latest\) @octocat \[click\]\(https:\/\/example\.com\)`/);
  assert.doesNotMatch(comment.body, /\n\[click\]/);
});

test('final review: credentials, omitted log windows and per-write PR rechecks fail closed', async () => {
  const header = redactLine('curl -H "Authorization: Bearer abcdefghijklmnop123" -H "authorization: Basic dXNlcjpwYXNzd29yZA=="');
  assert.doesNotMatch(header, /abcdefghijklmnop123|dXNlcjpwYXNzd29yZA/);
  assert.doesNotMatch(redactLine('sent Bearer zyxwvutsrqponm987 upstream'), /zyxwvutsrqponm987/);
  assert.doesNotMatch(redactLine('Bearer abc123 and Basic xy9'), /abc123|xy9/);
  for (const [secretLine, secret] of [
    ['{"password": "hunter2pass"}', 'hunter2pass'],
    ['config "token":"tok_live_9988"', 'tok_live_9988'],
    ['api_key=AbCdEf123456', 'AbCdEf123456'],
    ['DefaultEndpointsProtocol=https;AccountKey=Zm9vYmFyYmF6==;EndpointSuffix=core', 'Zm9vYmFyYmF6=='],
    ['SharedAccessSignature=sv2026sigvalue', 'sv2026sigvalue'],
    ['jwt eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiJ4In0.c2lnbmF0dXJl', 'eyJzdWIiOiJ4In0'],
    ['aws AKIAABCDEFGHIJKLMNOP used', 'AKIAABCDEFGHIJKLMNOP'],
    ['see https://github.com/microsoft/waza/blob?sig=abc123SIG&x=1', 'abc123SIG'],
  ]) {
    assert.equal(redactLine(secretLine).includes(secret), false, secretLine);
  }
  const pemLog = extractLogEvidence([
    'Error: leaked key follows',
    '-----BEGIN RSA PRIVATE KEY-----',
    'MIIEowIBAAKCAQEAsecretbody',
    '-----END RSA PRIVATE KEY-----',
  ].join('\n')).log;
  assert.equal(pemLog.includes('MIIEowIBAAKCAQEAsecretbody'), false, 'multi-line private keys are redacted');
  assert.equal(redactLine('--- FAIL: TestTokenRefresh (0.01s)'), '--- FAIL: TestTokenRefresh (0.01s)',
    'ordinary test output is not redacted');
  const finePat = `github_pat_11ABCDEFG0${'a1B2'.repeat(20)}`;
  assert.equal(extractLogEvidence(`Error: rejected credential ${finePat}`).log.includes(finePat), false,
    'fine-grained PATs are redacted');
  assert.doesNotMatch(redactLine(`legacy ghp_${'Z9'.repeat(18)}`), /ghp_/);

  const crowded = [
    'No space left on device',
    ...Array.from({ length: 80 }, (_, index) => `Error: supporting record ${index} ${'x'.repeat(40)}`),
  ].join('\n');
  const extraction = extractLogEvidence(crowded);
  assert.match(extraction.log, /No space left on device/, 'infrastructure markers are retained as critical');
  assert.equal(hasInfrastructureEvidence([{ log: extraction.log }]), true);

  const truncatedMarker = extractLogEvidence(`Error: ${'x'.repeat(1_100)} No space left on device`);
  assert.equal(truncatedMarker.complete, false, 'a critical marker past the line limit marks extraction incomplete');
  assert.equal(extractLogEvidence(`--- FAIL: TestX ${'y'.repeat(1_100)}`).complete, true,
    'a critical marker inside the line limit stays complete');
  assert.equal(extractLogEvidence(`panic: ${'x'.repeat(1_100)} no space left on device`).complete, false,
    'a second critical marker past the line limit marks extraction incomplete');
  assert.equal(extractLogEvidence('token=no space left on device').complete, false,
    'a critical marker removed by redaction marks extraction incomplete');

  const writes = [];
  let checks = 0;
  const items = [
    { type: 'create_issue', repo: repository, title: 'one', body: 'one' },
    { type: 'create_issue', repo: repository, title: 'two', body: 'two' },
  ];
  await assert.rejects(executeApprovedEffects({
    rest: { issues: { create: async request => { writes.push(request); } } },
  }, { approvedItems: items }, items, {
    beforeWrite: async () => {
      checks++;
      if (checks > 1) throw new Error('CI Doctor admission rejected: regression pull request head or base changed');
    },
  }), /head or base changed/);
  assert.equal(writes.length, 1, 'a head change between writes aborts the remaining batch');
});

test('pre-review: flake completeness, candidate binding, redaction and diff evidence fail closed', () => {
  assert.equal(runnerOS({ name: 'Windows compatibility tests', labels: ['ubuntu-latest'] }), 'linux',
    'runner OS comes from labels, not the job name');

  assert.doesNotMatch(redactLine('password="horse battery staple"'), /horse|battery|staple/);
  assert.doesNotMatch(redactLine('password="foo\\"bar"'), /bar/, 'escaped quotes stay inside the redacted value');
  assert.doesNotMatch(redactLine('token="alpha \\"beta\\" gamma" next'), /beta|gamma/);
  assert.doesNotMatch(redactLine("client_secret='a\\'b' x"), /'b'/);
  assert.match(redactLine('token="alpha \\"beta\\" gamma" next'), / next$/);
  assert.doesNotMatch(redactLine('token="alpha https://example.com/path\\"very-sensitive-value omega"'),
    /very-sensitive-value|omega/, 'URL redaction cannot split a quoted secret');
  assert.equal(redactLine('token="abc\\'), 'token="[redacted]"', 'a dangling escape is consumed with the value');
  assert.doesNotMatch(redactLine('see https://github.com/microsoft/waza/actions?auth=credentialsecret'),
    /credentialsecret/);
  assert.equal(patchIncomplete({ filename: 'big.go', additions: 10_000, deletions: 0 }), true,
    'a changed file without a patch is incomplete diff evidence');
  assert.equal(patchIncomplete({ filename: 'image.png', status: 'modified', additions: 0, deletions: 0 }), true,
    'binary or rename-only records without a patch are incomplete');
  assert.equal(patchIncomplete({ filename: 'value.go', patch: '@@ -1 +1 @@\n-a\n+b' }), false);
  assert.equal(encodePathSegment('fix).go'), 'fix%29.go');

  const dispatch = KNOWN_FLAKE_RULES.find(rule => rule.id === 'checkpoint-creator-dispatch');
  const flakeLog = dispatch.logTokens.join('\n');
  const windowsJob = extra => ({
    id: 1, name: 'Execute Tests', labels: ['windows-latest'], conclusion: 'failure', ...extra,
  });
  const match = [{ ...dispatch, jobId: 1 }];
  assert.equal(knownFlakesComplete([windowsJob({ log: flakeLog })], match), true);
  assert.equal(knownFlakesComplete([windowsJob({
    log: `${flakeLog}\nFAIL github.com/microsoft/waza/otherpkg [build failed]`,
  })], match), false, 'an unrelated package failure is not explained by the flake');
  assert.equal(knownFlakesComplete([windowsJob({
    log: `${flakeLog}\nsignal: killed\nFAIL github.com/microsoft/waza/internal/executioncheckpoint`,
  })], match), false, 'an unclassified process termination is not explained by the flake');
  assert.equal(knownFlakesComplete([windowsJob({
    log: `${flakeLog}\nFATAL ERROR: Reached heap limit Allocation failed`,
  })], match), false, 'termination markers match case-insensitively');
  assert.match(extractLogEvidence(`${'Error: filler\n'.repeat(200)}fatal error: concurrent map writes\n${'ok\n'.repeat(400)}`).log,
    /fatal error: concurrent map writes/, 'termination markers are retained as critical evidence');
  assert.equal(knownFlakesComplete([windowsJob({
    log: flakeLog,
    failed_steps: [{ number: 3, name: 'Execute Tests' }, { number: 4, name: 'Upload receipts' }],
  })], match), false, 'every failed step must be explained');

  assert.deepEqual(unresolvedKnownFlakeRules([windowsJob({ log: flakeLog })], {}),
    ['checkpoint-creator-dispatch'], 'a matching signature with an unverified reference is withheld');
  for (const [id, operation] of [['checkpoint-creator-dispatch', 'Distinct'], ['checkpoint-creator-complete', 'Complete']]) {
    const rule = KNOWN_FLAKE_RULES.find(rule => rule.id === id);
    const [test, packageName] = rule.logTokens;
    const symptom = `creator ${operation} contender did not report the contended mutation gate before the package deadline: context deadline exceeded`;
    const stallLog = [test, packageName,
      `before_concurrency_test.go:65: ${rule.test}: ${symptom}`,
    ].join('\n');
    assert.deepEqual(unresolvedKnownFlakeRules([stepScoped(windowsJob({ log: stallLog }))], {}), [],
      `${id}: an event-driven gate stall stays eligible for regression reporting`);
    assert.deepEqual(unresolvedKnownFlakeRules([stepScoped(windowsJob({ log: [test, packageName, 'gate timeout'].join('\n') }))], {}),
      [id], `${id}: an unrecognized symptom remains an unresolved near-miss`);
    const mixedFailures = [test, 'gate timeout',
      '--- FAIL: TestWaitForCreatorContentionDeadlineTakesPrecedence/contention',
      `before_concurrency_test.go:106: got <nil>, want "${symptom}"`,
      packageName,
    ].join('\n');
    assert.deepEqual(unresolvedKnownFlakeRules([stepScoped(windowsJob({ log: mixedFailures }))], {}), [id],
      `${id}: a separate helper failure quoting the diagnostic cannot explain this subtest`);
    const crossStep = stepScoped(windowsJob({ log: [test, packageName, 'gate timeout', stallLog.split('\n')[2]].join('\n') }));
    crossStep.failed_steps = [{ ...crossStep.failed_steps[0], log_lines: { first: 1, last: 3 } }];
    assert.deepEqual(unresolvedKnownFlakeRules([crossStep], {}), [id],
      `${id}: a stall message outside the failed step cannot clear an unresolved failure`);
    const twoFailedSteps = { ...crossStep, failed_steps: [
      { ...crossStep.failed_steps[0], log_lines: { first: 1, last: 3 } },
      { ...crossStep.failed_steps[0], number: 4, log_lines: { first: 4, last: 4 } },
    ] };
    assert.deepEqual(unresolvedKnownFlakeRules([twoFailedSteps], {}), [id],
      `${id}: a stall in another failed step cannot clear an unresolved failure`);

    const partiallyScoped = stepScoped(windowsJob({ log: `${stallLog}\n${test}\n${packageName}\ngate timeout` }));
    const firstStep = { ...partiallyScoped.failed_steps[0], log_lines: { first: 1, last: 3 } };
    for (const range of [undefined, { first: 0, last: 6 }, { first: 6, last: 4 }]) {
      partiallyScoped.failed_steps = [firstStep, { number: 4, name: 'Retry tests', log_lines: range }];
      assert.deepEqual(unresolvedKnownFlakeRules([partiallyScoped], {}), [id],
        `${id}: an unusable second failed-step range cannot clear an unresolved failure (${JSON.stringify(range)})`);
    }

    const fullyScoped = stepScoped(windowsJob({ log: `${stallLog}\nother step failed` }));
    fullyScoped.failed_steps = [firstStep, { number: 4, name: 'Upload receipts', log_lines: { first: 4, last: 4 } }];
    assert.deepEqual(unresolvedKnownFlakeRules([fullyScoped], {}), [],
      `${id}: a scoped second failed step that does not report this test does not mask the stall`);
  }
});

test('manual and summary-only evidence independently produce no persistent output', async t => {
  const directory = fs.mkdtempSync(path.join(__dirname, '.ci-doctor-finalize-none-'));
  t.after(() => fs.rmSync(directory, { recursive: true, force: true }));
  const manualEvidence = admittedEvidence({
    control: { eventName: 'workflow_dispatch', workflowSha },
    manual: true,
    summary_only: true,
  });
  const fixture = writeFinalizerFixture(directory, manualEvidence, {
    items: [{ type: 'ci_doctor_effect', proposal: '{"target":999}' }],
  });
  const noApi = { paginate: async () => { throw new Error('manual writes must not query'); } };
  const manual = await finalizeEffects(noApi, {
    eventName: 'workflow_dispatch',
    payload: {},
    repo: { owner: 'microsoft', repo: 'waza' },
  }, null, { ...fixture, workflowSha });
  assert.equal(manual.action, 'summary');
  assert.deepEqual(readFinalizerOutput(fixture.outputPath), []);

  const summaryEvidence = admittedEvidence({ summary_only: true });
  fs.writeFileSync(fixture.evidencePath, JSON.stringify(summaryEvidence));
  const summary = await finalizeEffects(noApi, automaticContext, null, {
    ...fixture,
    workflowSha,
  });
  assert.equal(summary.action, 'summary');
  assert.deepEqual(readFinalizerOutput(fixture.outputPath), []);
});

const evaluateSummaryFilter = (filter, value, { requirePopulated = true } = {}) => {
  const tokens = filter.match(/\[\]\?|[{}[\]:,|]|\.?[A-Za-z_][A-Za-z0-9_]*(?:\.[A-Za-z_][A-Za-z0-9_]*)*/g);
  assert.equal(tokens.join(''), filter.replace(/[ \t\r\n]/g, ''), 'unsupported jq syntax');
  const missing = [];
  let index = 0;
  const take = expected => {
    assert.equal(tokens[index], expected, `expected ${expected} at token ${index}`);
    index += 1;
  };
  const read = (target, field, where) => {
    if (target === null || typeof target !== 'object' || !Object.hasOwn(target, field)) {
      missing.push(where);
      return undefined;
    }
    return target[field];
  };
  const readPath = (target, dotted, where) => {
    assert.match(dotted ?? '', /^\.[A-Za-z_]/, `expected a .path at ${where}`);
    return dotted.slice(1).split('.').reduce((current, field) => read(current, field, where), target);
  };
  const object = (target, scope) => {
    take('{');
    const result = {};
    while (tokens[index] !== '}') {
      const key = tokens[index++];
      assert.match(key ?? '', /^[A-Za-z_][A-Za-z0-9_]*$/, `expected an object key at token ${index - 1}`);
      if (tokens[index] === ':') {
        take(':');
        result[key] = expression(target, `${scope}${key}`);
      } else {
        result[key] = read(target, key, `${scope}${key}`);
      }
      if (tokens[index] === ',') take(',');
      else assert.equal(tokens[index], '}', `expected , or } at token ${index}`);
    }
    take('}');
    return result;
  };
  const expression = (target, scope) => {
    if (tokens[index] === '{') return object(target, `${scope}.`);
    if (tokens[index] === '[') {
      take('[');
      const source = tokens[index++];
      take('[]?');
      take('|');
      const items = readPath(target, source, scope);
      if (requirePopulated) {
        assert(Array.isArray(items) && items.length > 0, `${scope} must be a populated array in the fixture`);
      }
      const start = index;
      if (!Array.isArray(items) || items.length === 0) {
        object({}, `${scope}[].`);
        take(']');
        return items;
      }
      const mapped = items.map(item => {
        index = start;
        return object(item, `${scope}[].`);
      });
      take(']');
      return mapped;
    }
    return readPath(target, tokens[index++], scope);
  };
  const result = object(value, '');
  assert.equal(index, tokens.length, 'trailing jq syntax');
  return { result, missing };
};

const evidenceFieldNames = value => {
  const names = new Set();
  const walk = (node, prefix) => {
    if (Array.isArray(node)) return node.forEach(item => walk(item, prefix));
    if (node === null || typeof node !== 'object') return;
    for (const [key, child] of Object.entries(node)) {
      names.add(key);
      names.add(`.${prefix}${key}`);
      walk(child, `${prefix}${key}.`);
    }
  };
  walk(value, '');
  return names;
};

const PROMPT_NON_EVIDENCE_IDENTIFIERS = new Set([
  '.env', '.items', 'applyEffects', 'ci_doctor_effect', 'github.event_name', 'github.workflow_sha',
  'issues.addLabels', 'issues.create', 'issues.createComment', 'jq', 'main', 'max', 'proposal', 'queue', 'workflow_run',
]);
const PROMPT_NON_EVIDENCE_SPANS = new Set(['Admit and bound source evidence', PREVENTION_LABEL, '## Prevention check']);
const JQ_LITERALS = new Set(['true', 'false', 'null']);
const PROMPT_IDENTIFIER = /^[A-Za-z_][A-Za-z0-9_]*(?:\.[A-Za-z_][A-Za-z0-9_]*)*$/;
const PATH_REFERENCE = /(?<![\w./-])\.?[A-Za-z_]\w*(?:\[\]\??)?(?:\.[A-Za-z_]\w*(?:\[\]\??)?)*(?![\w/-])/g;
// Dotted or indexed references resolve from the evidence root; bare names may be any evidence key.
const unknownPromptFields = (prompt, fields) => {
  const references = [];
  for (const [, span] of prompt.replace(/```[\s\S]*?```/g, '').matchAll(/`([^`\n]+)`/g)) {
    if (PROMPT_IDENTIFIER.test(span)) references.push(span);
    else if (!PROMPT_NON_EVIDENCE_SPANS.has(span)) {
      references.push(...(span.replace(/'[^']*'|"[^"]*"/g, '').match(PATH_REFERENCE) ?? []));
    }
  }
  const unknown = references.flatMap(reference => {
    const written = reference.replace(/\[\]\??/g, '');
    const name = written.replace(/^\./, '');
    const rooted = reference.startsWith('.') || /[.[]/.test(reference);
    if (JQ_LITERALS.has(written) || PROMPT_NON_EVIDENCE_IDENTIFIERS.has(written)) return [];
    return fields.has(rooted ? `.${name}` : name) ? [] : [name];
  });
  return [...new Set(unknown)];
};

test('prompt evidence summary and field names match the evidence schema', async t => {
  const outputDirectory = fs.mkdtempSync(path.join(__dirname, '.ci-doctor-summary-contract-'));
  t.after(() => fs.rmSync(outputDirectory, { recursive: true, force: true }));
  const run = defaultRun();
  const github = {
    paginate: async () => [{
      id: 501,
      name: 'Execute Tests (windows-latest)',
      labels: ['windows-latest'],
      conclusion: 'failure',
      html_url: `https://github.com/microsoft/waza/actions/runs/${run.id}/job/501`,
      steps: [{
        number: 3,
        name: 'Execute Tests',
        conclusion: 'failure',
        started_at: '2026-12-14T10:00:05Z',
        completed_at: '2026-12-14T10:00:09Z',
      }],
    }],
    rest: {
      actions: {
        getWorkflowRun: async () => ({ data: run }),
        getWorkflow: async () => ({ data: workflow() }),
        downloadJobLogsForWorkflowRun: async () => ({ data: Buffer.from([
          '2026-12-14T10:00:06.1000000Z --- FAIL: TestBeforePublicationSerializesConcurrentCreatorMutations/dispatch',
          '2026-12-14T10:00:06.2000000Z FAIL github.com/microsoft/waza/internal/executioncheckpoint',
          '2026-12-14T10:00:06.3000000Z creator Distinct contender never reached the blocked mutation gate',
          '2026-12-14T10:00:06.4000000Z proxy.golang.org/x: stream error: stream ID 3; INTERNAL_ERROR',
        ].join('\n')) }),
      },
      issues: {
        get: async () => ({ data: { body: references.issueBody } }),
        getComment: async ({ comment_id }) => ({
          data: { body: references.comments[`issuecomment-${comment_id}`] },
        }),
      },
      repos: {
        getCommit: async () => ({ data: { sha: run.head_sha, files: [{
          filename: 'internal/value.go',
          status: 'modified',
          additions: 1,
          deletions: 0,
          patch: '@@ -1,1 +1,2 @@\n old\n+new',
        }] } }),
      },
    },
  };
  const evidence = await prepareEvidence(github, {
    eventName: 'workflow_run',
    payload: { workflow_run: eventRun(run) },
    repo: { owner: 'microsoft', repo: 'waza' },
    summary: { addRaw: () => ({ write: async () => {} }) },
  }, {}, { outputDirectory, workflowSha });
  assert.equal(
    fs.readFileSync(path.join(outputDirectory, 'evidence-summary.jq'), 'utf8'),
    EVIDENCE_SUMMARY_JQ,
    'the admission step writes the trusted filter beside the evidence',
  );

  const staleRun = defaultRun({
    event: 'pull_request',
    pull_requests: [{ number: 88, base: { sha: 'c'.repeat(40) }, head: { sha: headSha } }],
  });
  const rejected = await prepareEvidence({
    paginate: async () => [{
      id: 7001,
      conclusion: 'failure',
      run_attempt: 1,
      steps: [{ number: 3, name: 'Admission', conclusion: 'failure', started_at: '2026-12-14T10:00:05Z', completed_at: '2026-12-14T10:00:06Z' }],
    }],
    rest: {
      actions: {
        getWorkflowRun: async () => ({ data: staleRun }),
        getWorkflow: async () => ({ data: workflow() }),
        downloadJobLogsForWorkflowRun: async () => ({
          data: '2026-12-14T10:00:05.5000000Z Error: Merge parents do not match event base and head',
        }),
      },
      pulls: {
        get: async () => ({ data: {
          number: 88,
          base: { sha: 'd'.repeat(40), repo: { full_name: repository } },
          head: { sha: headSha, repo: { full_name: repository } },
        } }),
      },
    },
  }, {
    eventName: 'workflow_run',
    payload: { workflow_run: eventRun(staleRun) },
    repo: { owner: 'microsoft', repo: 'waza' },
  }, {}, { outputDirectory: fs.mkdtempSync(path.join(outputDirectory, 'rejected-')), workflowSha });
  assert.equal(rejected.admitted, false);
  assert.equal(rejected.association.noteEligible, true);

  const unproducedFields = filter => {
    const admittedMissing = evaluateSummaryFilter(filter, evidence).missing;
    const rejectedMissing = evaluateSummaryFilter(filter, rejected, { requirePopulated: false }).missing;
    return admittedMissing.filter(field => rejectedMissing.includes(field));
  };
  assert.deepEqual(unproducedFields(EVIDENCE_SUMMARY_JQ), [],
    'every summary field exists in admitted or rejected evidence');
  const { result } = evaluateSummaryFilter(EVIDENCE_SUMMARY_JQ, evidence);
  assert.equal(result.failed_jobs.length, 1);
  assert.equal(result.failed_jobs[0].failed_steps[0].number, 3);
  assert.equal(result.known_flakes.length, 1);
  assert.equal(result.diff_files[0].path, 'internal/value.go');
  assert.deepEqual(
    unproducedFields(EVIDENCE_SUMMARY_JQ.replace('failed_job_count', 'failedJobs')),
    ['failedJobs'],
    'a renamed field is reported rather than summarized as null',
  );

  const workflowText = fs.readFileSync(path.join(__dirname, '..', 'workflows', 'ci-doctor.md'), 'utf8')
    .replace(/\r\n/g, '\n');
  const [, frontmatter, prompt] = workflowText.match(/^---\n([\s\S]*?)\n---\n([\s\S]*)$/);
  assert(frontmatter.includes(`\n    - ${EVIDENCE_SUMMARY_COMMAND}\n`), 'the summary command is allowlisted');
  assert(
    prompt.includes(`<!-- ci-doctor:evidence-summary -->\n\`\`\`bash\n${EVIDENCE_SUMMARY_COMMAND}\n\`\`\``),
    'the prompt runs the exact summary command',
  );
  const fields = new Set([...evidenceFieldNames(evidence), ...evidenceFieldNames(rejected)]);
  assert.deepEqual(unknownPromptFields(prompt, fields), []);
  assert.deepEqual(unknownPromptFields(`${prompt}\nRead \`failedJobs\`.`, fields), ['failedJobs']);
  assert.deepEqual(unknownPromptFields(`${prompt}\nWhen \`evidence_completed: false\`, stop.`, fields), ['evidence_completed']);
  assert.deepEqual(unknownPromptFields(`${prompt}\nWhen \`manul: false\`, stop.`, fields), ['manul']);
  assert.throws(() => evaluateSummaryFilter('{kind schema}', evidence), /expected , or }/);
  assert.throws(() => evaluateSummaryFilter('{kind, schema', evidence), /expected , or }/);
  assert.throws(() => evaluateSummaryFilter('{kind,', evidence), /expected an object key/);
  assert.throws(() => evaluateSummaryFilter('{kind: xkind}', evidence), /expected a \.path/);
  assert.throws(() => evaluateSummaryFilter('{kind,\u00a0schema}', evidence), /unsupported jq syntax/);
  assert.deepEqual(unknownPromptFields(`${prompt}\nCheck \`.failedJobs == 0\`.`, fields), ['failedJobs']);
  assert.deepEqual(unknownPromptFields(`${prompt}\nCheck \`.id == 1\` and \`manul == false\`.`, fields), ['id', 'manul']);
  assert.deepEqual(unknownPromptFields(`${prompt}\nCheck \`.max == false\` and \`manul is false\`.`, fields), ['max', 'manul', 'is']);
  assert.deepEqual(unknownPromptFields(`${prompt}\nCheck \`failed_jobs[].idd != null\`.`, fields), ['failed_jobs.idd']);
  assert.throws(() => evaluateSummaryFilter('{jobs: [xfailed_jobs[]? | {id}]}', evidence), /expected a \.path/);
  assert.deepEqual(
    unproducedFields(EVIDENCE_SUMMARY_JQ.replace('{id, name, log_evidence_complete,', '{id, nam, log_evidence_complete,')),
    ['failed_jobs[].nam'],
    'a nested rename is reported even though rejected evidence has no failed jobs',
  );
});

test('workflow stays discoverable and exposes only the intended safe output and trigger surface', () => {
  const workflowFile = path.join(__dirname, '..', 'workflows', 'ci-doctor.md');
  const triggerFile = path.join(__dirname, '..', 'workflows', 'ci-doctor-trigger.yml');
  const lockFile = path.join(__dirname, '..', 'workflows', 'ci-doctor.lock.yml');
  const text = fs.readFileSync(workflowFile, 'utf8');
  const trigger = fs.readFileSync(triggerFile, 'utf8');
  const names = Object.values(SOURCE_ROUTES).map(route => route.name);
  assert.match(text, /^## Docs$/m);
  assert.match(text, /githubnext\/agentics\/workflows\/ci-doctor\.md@578e0e0ea6291fed42a36d3fd46cec6a0e86afd8/);
  assert.match(text, /source-sha: "578e0e0ea6291fed42a36d3fd46cec6a0e86afd8"/);
  for (const name of names) assert(trigger.includes(`- ${name}`), name);
  assert.doesNotMatch(trigger, /branches(?:-ignore)?:/);
  assert.match(trigger, /types:\s*\[completed]/);
  assert.match(trigger, /github\.event\.workflow_run\.conclusion == 'failure'/);
  assert.match(trigger, /github\.event\.workflow_run\.run_attempt == 1/);
  assert.match(trigger, /group: ci-doctor-head-\$\{\{ github\.event\.workflow_run\.head_sha \}\}/);
  assert.match(trigger, /queue: max/);
  assert.match(trigger, /uses: \.\/\.github\/workflows\/ci-doctor\.lock\.yml/);
  assert.doesNotMatch(trigger, /\bsteps:/);
  assert.match(text, /create-issue: false/);
  assert.match(text, /jobs:\s*\n\s*ci-doctor-effect:/);
  assert.doesNotMatch(text, /add-comment:\s*\n/);
  assert.doesNotMatch(text, /skip-if-match/);
  assert.doesNotMatch(text, /\b(?:rerun|workflow-rerun|label|edit-issue|close-issue|merge|push|dispatch):/);
  assert.match(text, /model-provider: github/);
  assert.match(text, /^  github: false$/m);
  assert.match(text, /actions: read/);
  assert.match(text, /issues: read/);
  assert.match(text, /pull-requests: read/);
  assert.match(text, /No persistent|never persists|summary only/i);
  assert.match(text, /if: github\.event_name == 'workflow_run'/);
  assert.match(text, /ref: \$\{\{ github\.workflow_sha \}\}/);
  assert.match(text, /ci-doctor-effect/);
  assert.match(text, /Validate and apply trusted CI Doctor effect/);
  assert.match(text, /applyEffects/);
  assert.match(text, /group: ci-doctor-effects-v3/);
  assert.match(text, /queue: max/);
  assert.match(text, /at most 100 pending workflows/);
  assert.match(text, /8 MiB of returned log text, checked after download,\s+and 96 KiB retained/);
  assert.match(text, /schema-3/);
  assert.match(text, /CI-Doctor-Key/);
  assert.match(text, /strips\s+(?:them|HTML comments)/);
  assert.match(text, /up to eight distinct novel-regression issues/);
  assert.doesNotMatch(text, /<!-- ci-doctor:source-run/);
  assert.doesNotMatch(text, /pull-requests: write/);
  assert.doesNotMatch(text.split('\n---\n')[0], /core\.setFailed/);
  assert.match(text, /missing-dedup/);
  assert.match(text, /global workflow concurrency group serializes source heads/);

  assert(fs.existsSync(lockFile), 'the strict compiled lock must be tracked beside the Markdown source');
  const lock = fs.readFileSync(lockFile, 'utf8').replace(/\r\n/g, '\n');
  assert.match(lock, /compiler_version":"v1\.4\.8"/);
  assert.doesNotMatch(lock, /--allow-tool (?:github|shell\(gh:)/);
  assert.match(lock, /--allow-tool shell\(cat \/tmp\/gh-aw\/ci-doctor\/evidence\.json\)/);
  assert(lock.includes(`--allow-tool shell(${EVIDENCE_SUMMARY_COMMAND})`), 'the lock allowlists the summary');
  assert.match(lock, /name: "Waza CI Doctor"/);
  assert.match(lock, /group: ci-doctor-effects-v3/);
  assert.match(lock, /queue: max/);
  assert.match(lock, /^  workflow_call:/m);
  assert.match(lock, /  ci_doctor_effect:\r?\n[\s\S]{0,500}github\.event_name == 'workflow_run'/);
  assert.match(lock, /\\"ci-doctor-effect\\":/);
  assert.doesNotMatch(lock, /\\"add_comment\\":\{/);
  assert.doesNotMatch(lock, /\\"create_issue\\":\{/);
  assert.match(lock, /Validate and apply trusted CI Doctor effect/);
  assert.match(lock, /ref: \$\{\{ github\.workflow_sha \}\}/);
  const agentJob = lock.match(/  agent:\n[\s\S]*?\n  (?:ci_doctor_effect|conclusion|detection):/)[0];
  assert.match(agentJob, /issues: read/);
  assert.match(agentJob, /pull-requests: read/);
  assert.doesNotMatch(agentJob, /issues: write/);
  assert.doesNotMatch(agentJob, /pull-requests: write/);
  const trustedEffectJob = lock.match(/  ci_doctor_effect:\n[\s\S]*?\n  conclusion:/)[0];
  assert.match(trustedEffectJob, /issues: write/);
  assert.match(trustedEffectJob, /pull-requests: read/);
  assert.match(trustedEffectJob, /github\.workflow_sha/);
  assert.match(trustedEffectJob, /applyEffects/);
});
