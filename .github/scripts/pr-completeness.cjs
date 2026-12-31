const fs = require('node:fs');
const { execFileSync, spawnSync } = require('node:child_process');
const { TextDecoder } = require('node:util');
const { parseStrictJSON } = require('../../web/src/lib/strictJson.ts');

const producerTitle = 'actual offline producer outputs retain version boundaries and operational failures';
const releaseMediaFile = 'release-media.spec.ts';
const releaseMediaTitle = 'screenshots: Lab opt-in boundaries, lineage, lifecycle, checkpoint resume and evidence';
function shardUnits(prefix, count, steps) {
  return Object.fromEntries(Array.from({ length: count }, (_, shard) => [`${prefix}-${shard}`, [...steps]]));
}
const contracts = {
  go: {
    needs: ['lint', 'build-and-test', 'build-and-test-windows', 'windows-test-shards', 'windows-gate',
      'native-test-shards', 'linux-remaining-shards', 'linux-coverage-merge', 'linux-gate'],
    units: {
      lint: ['checkout', 'lint_controls', 'workflow_controls', 'deck', 'lint'],
      linux: ['checkout', 'verify_modules', 'download', 'node', 'guard', 'inventory', 'shard_controls', 'web_build', 'format', 'vet', 'no_launch', 'binary', 'integration'],
      windows: ['checkout', 'verify_modules', 'download', 'node', 'guard', 'web_build', 'vet', 'shell_controls', 'no_launch', 'binary', 'integration'],
      ...shardUnits('windows', 4, ['checkout', 'download', 'guard', 'web_build', 'windows_tests', 'no_launch', 'coverage', 'observation']),
      'windows-gate': ['requirements', 'checkout', 'download', 'inventory', 'coverage'],
      ...shardUnits('native', 9, ['checkout', 'guard', 'native_tests', 'coverage']),
      ...shardUnits('linux-remaining', 4, ['checkout', 'verify_modules', 'download', 'guard', 'web_dependencies', 'remaining_tests', 'coverage_sources', 'no_launch', 'coverage', 'observation']),
      'linux-coverage-merge': ['requirements', 'checkout', 'setup_go', 'node', 'sources', 'download', 'merge', 'coverage'],
      'linux-gate': ['requirements', 'checkout', 'coverage', 'inventory'],
      ...Object.fromEntries(['linux', 'windows'].map((os) => [`affected-${os}`,
        ['checkout', 'verify_modules', 'download', 'guard', 'web_build', 'select', 'affected_tests', 'no_launch']])),
      'linux-fast-gate': ['requirements', 'checkout'],
      'windows-fast-gate': ['requirements', 'checkout'],
    },
    // The fast tier runs on unlabeled pull requests and reports suffixed check
    // names; only a full-tier run can satisfy the required contexts.
    tiers: {
      fast: {
        needs: ['lint', 'build-and-test', 'build-and-test-windows', 'affected-tests', 'fast-gate'],
        units: ['lint', 'linux', 'windows', 'affected-linux', 'affected-windows', 'linux-fast-gate', 'windows-fast-gate'],
      },
      full: {
        needs: ['lint', 'build-and-test', 'build-and-test-windows', 'windows-test-shards', 'windows-gate',
          'native-test-shards', 'linux-remaining-shards', 'linux-coverage-merge', 'linux-gate'],
        units: ['lint', 'linux', 'windows', 'windows-0', 'windows-1', 'windows-2', 'windows-3', 'windows-gate',
          ...Array.from({ length: 9 }, (_, shard) => `native-${shard}`),
          ...Array.from({ length: 4 }, (_, shard) => `linux-remaining-${shard}`), 'linux-coverage-merge', 'linux-gate'],
      },
    },
  },
  dashboard: { needs: ['dashboard'], units: { dashboard: ['checkout', 'node', 'install', 'go', 'guard', 'lint', 'build', 'chromium', 'tests', 'release-media', 'no_launch'] } },
  site: { needs: ['documentation'], units: { site: ['checkout', 'node', 'install', 'build', 'chromium', 'tests'] } },
  examples: { needs: ['documentation'], units: { examples: ['checkout', 'build', 'examples'] } },
  assurance: {
    needs: ['assurance'],
    units: { assurance: ['checkout', 'build', 'custody', 'guard', 'qualification', 'export', 'preserved_export', 'consent', 'reader', 'preserved_reader', 'browser'] },
  },
  container: {
    needs: ['container'],
    units: { image: ['checkout', 'build', 'version'], reference: ['checkout', 'controls', 'subprocess', 'native'] },
  },
  tools: { needs: ['tools'], units: { linux: ['checkout', 'tests', 'regression_proof'], windows: ['checkout', 'tests', 'regression_proof'] } },
  runtime: { needs: ['runtime'], units: { linux: ['checkout', 'tests'], macos: ['checkout', 'tests'] } },
};
const browserCommands = { dashboard: ['browser', 'release_media'], site: ['browser'], assurance: ['browser'] };
const runtimeInputs = Object.freeze([
  'internal/agentevent', 'internal/cache', 'internal/commandmock', 'internal/config', 'internal/copilotconfig', 'internal/copilotevents', 'internal/dataset',
  'internal/embedded', 'internal/evidence', 'internal/execution', 'internal/executionbudget', 'internal/faultsequence', 'internal/fixtureliterals',
  'internal/failures', 'internal/graders', 'internal/hooks', 'internal/judgeevidence', 'internal/jsonrpc', 'internal/jsonutil',
  'internal/mcpmock', 'internal/models', 'internal/orchestration', 'internal/pathadmission', 'internal/projectconfig', 'internal/randname', 'internal/requirements', 'internal/responder', 'internal/rootedfile',
  'internal/scaffold', 'internal/schemaloader', 'internal/skill', 'internal/snapshot',
  'internal/statistics', 'internal/telemetry', 'internal/template', 'internal/testutil/copilotfake', 'internal/testutil/fixturedir', 'internal/tokens', 'internal/transcript', 'internal/trigger', 'internal/usagetelemetry', 'internal/utils', 'internal/validation', 'internal/workspace', 'schemas',
]);

function requireValue(condition, message) {
  if (!condition) throw new Error(message);
}

function record(value) {
  return value !== null && typeof value === 'object' && !Array.isArray(value);
}

function sha(value) {
  return typeof value === 'string' && /^[0-9a-f]{40}$/.test(value);
}

const tiers = Object.freeze(['fast', 'full']);

// Plans written before tiers existed always selected the full suite.
function planTier(plan) {
  if (!Object.hasOwn(plan, 'tier')) return 'full';
  requireValue(tiers.includes(plan.tier), 'Invalid validation tier');
  return plan.tier;
}

function tierContract(family, tier) {
  requireValue(Object.hasOwn(contracts, family) && tiers.includes(tier), 'Unknown validation family or tier');
  const contract = contracts[family];
  const selected = contract.tiers?.[tier];
  return { needs: selected ? selected.needs : contract.needs, units: selected ? selected.units : Object.keys(contract.units) };
}

function requestedTier(env, event) {
  const value = env.WAZA_COMPLETENESS_TIER;
  const tier = value === undefined || value === '' ? 'full' : value;
  requireValue(tiers.includes(tier), 'Invalid requested validation tier');
  requireValue(tier === 'full' || event === 'pull_request', 'Only pull requests may use the fast tier');
  return tier;
}

// Adding the full-suite label revalidates the unchanged head; any other label
// is metadata. Actions compares strings case-insensitively, so this does too.
const fullSuiteLabel = 'ci:full-suite';

function prEventMode(event) {
  requireValue(record(event), 'Missing event');
  if (['opened', 'synchronize', 'reopened'].includes(event.action)) return 'validation';
  if (event.action === 'labeled') {
    const name = event.label?.name;
    requireValue(typeof name === 'string' && name.length > 0, 'Unavailable PR label');
    return name.toLowerCase() === fullSuiteLabel ? 'validation' : 'metadata';
  }
  requireValue(event.action === 'edited' && record(event.changes), 'Unsupported or unavailable PR edit');
  const fields = Object.keys(event.changes);
  requireValue(fields.length > 0 && fields.every((field) => ['base', 'body', 'title'].includes(field)), 'Unavailable PR edit classification');
  for (const field of fields.filter((field) => field !== 'base')) {
    const change = event.changes[field];
    requireValue(record(change) && Object.keys(change).length === 1 && Object.hasOwn(change, 'from') &&
      (typeof change.from === 'string' || (field === 'body' && change.from === null)), 'Invalid metadata change');
  }
  if (Object.hasOwn(event.changes, 'base')) {
    const change = event.changes.base;
    const previousRef = change?.ref?.from;
    const currentRef = event.pull_request?.base?.ref;
    requireValue(record(change) && Object.keys(change).length === 2 &&
      record(change.ref) && Object.keys(change.ref).length === 1 &&
      record(change.sha) && Object.keys(change.sha).length === 1 && sha(change.sha.from) &&
      typeof previousRef === 'string' && previousRef.length > 0 && !/[\0\r\n]/.test(previousRef) &&
      typeof currentRef === 'string' && currentRef.length > 0 && !/[\0\r\n]/.test(currentRef) &&
      previousRef !== currentRef, 'Unavailable or invalid base-retarget evidence');
    return 'validation';
  }
  return 'metadata';
}

function prRouting(eventName, event) {
  requireValue(typeof eventName === 'string' && eventName.length > 0, 'Missing workflow event name');
  const mode = eventName === 'pull_request' ? prEventMode(event) : 'non_pr';
  return {
    mode,
    validation: mode === 'validation',
    completeness_name: mode === 'validation' ? 'PR completeness' : `PR ${mode} (not validation)`,
    lint_name: mode === 'metadata' ? 'PR metadata (Lint not selected)' : 'Lint',
    linux_name: mode === 'metadata' ? 'PR metadata (ubuntu-latest not selected)' : 'ubuntu-latest',
    windows_name: mode === 'metadata' ? 'PR metadata (windows-latest not selected)' : 'windows-latest',
    concurrency_scope: mode,
    cancel_in_progress: mode === 'validation',
  };
}

function validateSource(source) {
  requireValue(record(source), 'Missing PR source');
  const keys = ['repository', 'event', 'workflow', 'action', 'head_sha', 'base_sha', 'tested_sha', 'pr', 'run_id', 'run_attempt', 'base_ref', 'base_changed'];
  requireValue(Object.keys(source).length === keys.length && keys.every((key) => Object.hasOwn(source, key)), 'Incomplete or noncanonical PR source');
  requireValue(source.repository === 'microsoft/waza' && ['pull_request', 'merge_group'].includes(source.event), 'Not ordinary Waza PR evidence');
  requireValue(typeof source.workflow === 'string' && source.workflow.length > 0 && !/[\0\r\n]/.test(source.workflow), 'Missing or invalid caller workflow');
  requireValue(source.event === 'merge_group' ? source.action === 'checks_requested' :
    ['opened', 'synchronize', 'reopened', 'edited', 'labeled'].includes(source.action), 'Unsupported PR action');
  requireValue(typeof source.base_changed === 'boolean' && source.base_changed === (source.action === 'edited'), 'Metadata-only edit cannot supply validation source');
  for (const key of ['head_sha', 'base_sha', 'tested_sha']) requireValue(sha(source[key]), `Invalid source ${key}`);
  requireValue(Number.isSafeInteger(source.pr) && source.pr > 0, 'Invalid PR number');
  for (const key of ['run_id', 'run_attempt']) requireValue(typeof source[key] === 'string' && /^[1-9][0-9]*$/.test(source[key]), `Invalid source ${key}`);
  requireValue(typeof source.base_ref === 'string' && source.base_ref.length > 0 && !/[\0\r\n]/.test(source.base_ref), 'Invalid base ref');
}

function validatePaths(paths) {
  requireValue(Array.isArray(paths), 'Missing complete changed paths');
  for (const file of paths) {
    requireValue(typeof file === 'string' && file.length > 0 && !file.includes('\0') &&
      !file.includes('\\') && !file.startsWith('/') &&
      file.split('/').every((part) => part.length > 0 && part !== '.' && part !== '..'),
    'Invalid repository-relative changed path');
  }
  requireValue(new Set(paths).size === paths.length, 'Duplicate changed paths');
}

function applicability(paths) {
  validatePaths(paths);
  const matches = (...prefixes) => paths.some((file) => prefixes.some((prefix) => file === prefix || file.startsWith(`${prefix}/`)));
  const all = matches('.github/workflows', '.github/scripts/pr-completeness.cjs', '.github/scripts/pr-completeness.test.cjs',
    '.github/scripts/pr_completeness_test.go', '.github/scripts/go_ci_test.go', '.github/scripts/docker_ci_test.go',
    '.github/scripts/go_offline_env.sh', 'web/src/lib/strictJson.ts');
  const backend = matches('cmd', 'internal', 'schemas') || paths.some((file) => /^[^/]+\.go$/.test(file));
  const modules = matches('go.mod', 'go.sum');
  return {
    go: true,
    dashboard: all || backend || modules || matches('web', 'examples/runner') ||
      paths.some((file) => /^\.github\/scripts\/ci-evidence[^/]*$/.test(file)),
    site: all || matches('site', 'docs', 'README.md', 'CHANGELOG.md', 'version.txt', 'extension.yaml', 'registry.json', 'go.mod', 'cmd/waza/cmd_serve.go', 'schemas', 'internal/embedded',
      'cmd/waza/cmd_run_harbor.go', 'cmd/waza/cmd_run.go', 'cmd/waza/cmd_export.go', 'cmd/waza/cmd_results_import.go',
      'internal/models', 'internal/runneridentity/testdata', 'internal/runnerunit/testdata', 'internal/runnerterminal/testdata',
      'examples', 'Makefile', 'web/playwright.config.ts', 'web/package.json', 'web/package-lock.json', 'web/e2e/runner-negotiation.spec.ts',
      'web/e2e/screenshots.spec.ts', 'web/e2e/release-screenshots.spec.ts', 'web/e2e/release-media.spec.ts',
      '.squad/model-policy.md', 'DEMO-SCRIPT.md', 'LICENSE', 'meet-the-squad.md',
      'internal/interop/testdata/agentv/PROVENANCE.md', 'internal/runnercompat/testdata/eval-1.4.yaml',
      'internal/runnercompat/testdata/task.yaml', 'skills/waza-talk/scripts/install-cracktro.mjs'),
    examples: all || backend || modules || matches('site', 'docs', 'examples/interop', 'examples/runner/unit.json', 'README.md', 'registry.json', 'Makefile', 'web'),
    assurance: all || backend || modules || matches('web', 'scripts', 'docs/graders', 'examples', 'testdata/frozen-assurance-readers', '.gitattributes'),
    container: all || backend || modules || paths.some((file) => /^[^/]+\.go$/.test(file)) ||
      matches('Dockerfile', '.dockerignore', '.gitattributes', 'version.txt', 'web', 'examples/runner', 'docs/graders',
        '.github/scripts/testdata/runner-runtime', '.github/scripts/testdata/native-bundle-probe', '.github/scripts/go_mod_download.sh'),
    tools: all || matches('.squad', '.github/skills', '.github/agents', '.github/PR_REQUIREMENTS.md', '.gitattributes',
      '.github/pr-feedback-taxonomy.json', '.github/release-published-assets.txt', '.github/scripts/fixtures/release-published') ||
      paths.some((file) => /^\.github\/scripts\/(?:ralph|squad|waza-(?:planning|watchdog|ci-coach|automation-report)|pr-feedback-reflection|regression_proof|release-scope-guard|release_published|preceding_published_release)[^/]*\.(?:cjs|mjs|sh)$/.test(file)),
    runtime: all || modules || matches('.gitattributes', ...runtimeInputs),
  };
}

function createPlan(source, paths, tier = 'full') {
  validateSource(source);
  requireValue(tiers.includes(tier) && (tier === 'full' || source.event === 'pull_request'), 'Invalid validation tier');
  const applicable = applicability(paths);
  return { kind: 'waza.pr-completeness', schema: 1, source: { ...source }, tier, paths: [...paths], applicable };
}

function sameSource(actual, expected) {
  validateSource(actual);
  for (const key of Object.keys(expected)) requireValue(actual[key] === expected[key], `Source mismatch: ${key}`);
}

function sameSourceFromEarlierAttempt(actual, expected) {
  validateSource(actual);
  for (const key of Object.keys(expected)) {
    if (key !== 'run_attempt') requireValue(actual[key] === expected[key], `Source mismatch: ${key}`);
  }
  requireValue(Number(actual.run_attempt) >= Number(expected.run_attempt),
    'Current workflow attempt precedes the stored plan attempt');
}

function sameReceiptSource(actual, expected) {
  validateSource(actual);
  for (const key of Object.keys(expected)) {
    if (key !== 'run_attempt') requireValue(actual[key] === expected[key], `Source mismatch: ${key}`);
  }
  requireValue(Number(actual.run_attempt) <= Number(expected.run_attempt),
    'Receipt attempt exceeds the current workflow attempt');
}

function validatePlan(plan) {
  requireValue(record(plan) && plan.kind === 'waza.pr-completeness' && plan.schema === 1, 'Invalid completeness plan');
  validateSource(plan.source);
  requireValue(planTier(plan) === 'full' || plan.source.event === 'pull_request', 'Only pull requests may use the fast tier');
  const selected = applicability(plan.paths);
  requireValue(record(plan.applicable) && Object.keys(plan.applicable).length === Object.keys(selected).length &&
    Object.entries(selected).every(([key, value]) => plan.applicable[key] === value), 'Applicability changed or incomplete');
  return selected;
}

function planOutputs(plan) {
  const selected = validatePlan(plan);
  return {
    plan_artifact: `pr-completeness-plan-${plan.source.run_id}-${plan.source.run_attempt}`,
    ...selected,
  };
}

function verifyBrowser(report, family, command = 'browser') {
  requireValue(record(report) && Array.isArray(report.suites), 'Missing Playwright JSON suites');
  requireValue(record(report.config) && Array.isArray(report.config.projects) &&
    report.config.projects.every(record), 'Missing Playwright project configuration');
  const chromium = report.config.projects.filter((project) => project.name === 'chromium');
  requireValue(chromium.length === 1 && chromium[0].retries === 0, 'Chromium retry configuration is not exactly zero');
  requireValue(record(report.stats), 'Missing Playwright result counts');
  requireValue(report.errors === undefined || (Array.isArray(report.errors) && report.errors.length === 0), 'Playwright global errors or invalid error inventory');
  let passed = 0;
  let skipped = 0;
  let producer = 0;
  let releaseMedia = 0;
  const walk = (suites) => {
    for (const suite of suites) {
      requireValue(record(suite), 'Invalid Playwright suite');
      requireValue(suite.specs === undefined || Array.isArray(suite.specs), 'Invalid Playwright spec inventory');
      for (const spec of suite.specs || []) {
        requireValue(record(spec) && Array.isArray(spec.tests) && spec.tests.length > 0, 'Missing Playwright tests');
        for (const test of spec.tests) {
          requireValue(record(test) && test.projectName === 'chromium' && Array.isArray(test.results) && test.results.length === 1, 'Missing Chromium result or retried browser case');
          const result = test.results[0];
          requireValue(record(result) && result.retry === 0, 'Invalid Chromium result or unavailable zero-retry evidence');
          const actualProducer = spec.file === 'assurance.spec.ts' && spec.title === producerTitle;
          if (test.status === 'skipped' && result.status === 'skipped' && actualProducer && family === 'dashboard') {
            skipped += 1;
          } else {
            requireValue(test.status === 'expected' && result.status === 'passed', 'Browser case failed, skipped, interrupted, or flaky');
            passed += 1;
            if (actualProducer) producer += 1;
            if (family === 'dashboard' && command === 'release_media' &&
              spec.file === releaseMediaFile && spec.title === releaseMediaTitle) releaseMedia += 1;
          }
        }
      }
      if (suite.suites !== undefined) {
        requireValue(Array.isArray(suite.suites), 'Invalid nested Playwright suites');
        walk(suite.suites);
      }
    }
  };
  walk(report.suites);
  requireValue(passed > 0 && skipped <= 1, 'Empty browser selection or duplicate intentional skip');
  requireValue(report.stats.expected === passed && report.stats.skipped === skipped &&
    report.stats.unexpected === 0 && report.stats.flaky === 0, 'Playwright counts disagree with selected case results');
  if (family === 'assurance') requireValue(producer === 1, 'Actual-producer assurance browser case did not pass exactly once');
  if (family === 'dashboard' && command === 'release_media') {
    requireValue(releaseMedia === 1 && passed === 1 && skipped === 0,
      'Release-media screenshot journey did not execute exactly once');
  }
  return { passed, skipped };
}

function validateReceipt(receipt, plan, family, unit) {
  requireValue(receipt.kind === 'waza.pr-completeness-receipt' && receipt.schema === 1, 'Invalid execution receipt');
  sameReceiptSource(receipt.source, plan.source);
  requireValue(receipt.artifact_name === receiptArtifactName(receipt.source, family, unit), 'Invalid receipt artifact name');
  requireValue(receipt.tested_sha === plan.source.tested_sha, 'Actual checkout SHA mismatch');
  requireValue(record(receipt.steps), 'Missing command outcomes');
  requireValue(receipt.steps.checkout?.outputs?.commit === plan.source.tested_sha, 'Initial checkout SHA mismatch or unavailable');
  for (const step of contracts[family].units[unit]) {
    requireValue(receipt.steps[step]?.outcome === 'success' && receipt.steps[step]?.conclusion === 'success', `Required step ${step} did not succeed`);
  }
  if (browserCommands[family]) {
    requireValue(record(receipt.browser_reports), 'Missing browser command evidence');
    for (const command of browserCommands[family]) verifyBrowser(receipt.browser_reports[command], family, command);
  }
}

function receiptArtifactName(source, family, unit) {
  validateSource(source);
  requireValue(typeof family === 'string' && Object.hasOwn(contracts, family) &&
    typeof unit === 'string' && Object.hasOwn(contracts[family].units, unit), 'Unknown receipt unit');
  return `pr-completeness-receipt-${family}-${unit}-${source.run_id}-${source.run_attempt}`;
}

function validateReceiptSteps(plan, family, unit, steps) {
  const selected = validatePlan(plan);
  requireValue(typeof family === 'string' && Object.hasOwn(contracts, family) &&
    typeof unit === 'string' && Object.hasOwn(contracts[family].units, unit) &&
    selected[family] === true, 'Unknown or inapplicable receipt unit');
  requireValue(record(steps), 'Missing actual command outcomes');
  const outcomes = {};
  for (const key of contracts[family].units[unit]) {
    requireValue(record(steps[key]), `Missing command ${key}`);
    requireValue(steps[key].outcome === 'success' && steps[key].conclusion === 'success',
      `Required step ${key} did not succeed (outcome=${steps[key].outcome || 'missing'}, conclusion=${steps[key].conclusion || 'missing'})`);
    outcomes[key] = { outcome: steps[key].outcome, conclusion: steps[key].conclusion };
    if (key === 'checkout') outcomes[key].outputs = { commit: steps[key].outputs?.commit };
  }
  return outcomes;
}

function captureReceipt(plan, family, unit, steps, testedSHA, reports, observedSource) {
  sameSourceFromEarlierAttempt(observedSource, plan.source);
  const outcomes = validateReceiptSteps(plan, family, unit, steps);
  const receipt = {
    kind: 'waza.pr-completeness-receipt', schema: 1, family, unit,
    artifact_name: receiptArtifactName(observedSource, family, unit),
    source: { ...observedSource }, tested_sha: testedSHA, steps: outcomes,
  };
  if (browserCommands[family]) {
    const normalize = (suites) => suites.map((suite) => ({
      specs: (suite.specs || []).map((spec) => ({
        file: spec.file, title: spec.title,
        tests: spec.tests.map((test) => ({
          projectName: test.projectName, status: test.status,
          results: test.results.map((result) => ({ status: result.status, retry: result.retry })),
        })),
      })),
      suites: normalize(suite.suites || []),
    }));
    receipt.browser_reports = {};
    for (const command of browserCommands[family]) {
      const counts = verifyBrowser(reports?.[command], family, command);
      receipt.browser_reports[command] = {
        config: {
          projects: reports[command].config.projects.filter((project) => project.name === 'chromium')
            .map((project) => ({ name: project.name, retries: project.retries })),
        },
        suites: normalize(reports[command].suites),
        stats: { expected: counts.passed, skipped: counts.skipped, unexpected: 0, flaky: 0 },
      };
    }
  }
  validateReceipt(receipt, { ...plan, source: { ...observedSource } }, family, unit);
  return receipt;
}

function currentPRDiagnostics(currentPR, source, tier, testedBase) {
  // The merge queue owns freshness of a queued group; its tested head is not
  // the PR head, so no PR snapshot is admitted for merge_group evidence.
  if (source.event === 'merge_group') return currentPR === null ? [] : ['Merge group evidence must not carry a PR snapshot'];
  if (!record(currentPR)) return ['Current PR API evidence is unavailable'];
  const errors = [];
  for (const [actual, expected, label] of [
    [currentPR.number, source.pr, 'number'],
    [currentPR.state, 'open', 'state'],
    [currentPR.base?.repo?.full_name, source.repository, 'repository'],
    [currentPR.head?.sha, source.head_sha, 'head SHA'],
    [currentPR.base?.ref, source.base_ref, 'base ref'],
  ]) {
    if (actual !== expected) errors.push(`Current PR ${label} differs from the tested event`);
  }
  // Under the merge queue the fast tier tolerates base advance; the queue
  // revalidates against the latest base before anything merges. The live
  // base.sha lags like the event's, so either the event base or the base
  // the merge actually tested is current.
  const currentBases = [source.base_sha, testedBase].filter((value) => sha(value));
  if (tier !== 'fast' && !currentBases.includes(currentPR.base?.sha)) errors.push('Current PR base SHA differs from the tested event');
  return errors;
}

function evaluate(plan, needs, receipts, currentPR, testedBase) {
  const selected = validatePlan(plan);
  const tier = planTier(plan);
  requireValue(record(needs) && Array.isArray(receipts), 'Missing same-run dependency or receipt inventory');
  const diagnostics = currentPRDiagnostics(currentPR, plan.source, tier, testedBase);
  const scopes = {};
  const sourceAvailable = needs['pr-scope']?.result === 'success' && diagnostics.length === 0;
  if (needs['pr-scope']?.result !== 'success') diagnostics.push('Applicability/source job did not succeed');
  for (const family of Object.keys(contracts)) {
    if (!selected[family]) {
      scopes[family] = sourceAvailable ? 'not_applicable' : 'unavailable';
      continue;
    }
    const contract = tierContract(family, tier);
    const errors = [];
    for (const dependency of contract.needs) {
      if (needs[dependency]?.result !== 'success') errors.push(`Dependency ${dependency}: ${needs[dependency]?.result || 'missing'}`);
    }
    for (const unit of contract.units) {
      const found = receipts.filter((receipt) => record(receipt) && receipt.family === family && receipt.unit === unit);
      if (found.length === 0) {
        errors.push(`${unit}: expected at least one execution receipt, found none`);
        continue;
      }
      try {
        for (const receipt of found) {
          sameReceiptSource(receipt.source, plan.source);
          requireValue(receipt.artifact_name === receiptArtifactName(receipt.source, family, unit), 'Invalid receipt artifact name');
        }
        const latestAttempt = Math.max(...found.map((receipt) => Number(receipt.source.run_attempt)));
        const latest = found.filter((receipt) => Number(receipt.source.run_attempt) === latestAttempt);
        requireValue(latest.length === 1, `Expected one receipt from latest attempt ${latestAttempt}, found ${latest.length}`);
        validateReceipt(latest[0], plan, family, unit);
      } catch (error) {
        errors.push(`${unit}: ${error.message}`);
      }
    }
    scopes[family] = errors.length === 0 && sourceAvailable ? 'validated' : 'unavailable';
    diagnostics.push(...errors.map((error) => `${family}: ${error}`));
  }
  for (const receipt of receipts) {
    if (!record(receipt) || typeof receipt.family !== 'string' || !Object.hasOwn(contracts, receipt.family) ||
      typeof receipt.unit !== 'string' || !tierContract(receipt.family, tier).units.includes(receipt.unit) || !selected[receipt.family]) {
      diagnostics.push('Unexpected or inapplicable execution receipt');
    }
  }
  return { kind: 'waza.pr-completeness-result', schema: 1, source: plan.source, passed: diagnostics.length === 0, scopes, diagnostics };
}

const mergeQueueRef = /^refs\/heads\/gh-readonly-queue\/(.+)\/pr-([1-9][0-9]*)-[0-9a-f]{40}$/;
// GitHub caps a merge group at 100 PRs, each squashed onto the base; deeper
// history is never fetched.
const mergeGroupFetchDepth = 101;

function mergeGroupSource(event, env) {
  requireValue(record(event) && record(event.merge_group), 'Missing merge group event payload');
  const group = event.merge_group;
  const baseRef = typeof group.base_ref === 'string' && group.base_ref.startsWith('refs/heads/') ?
    group.base_ref.slice('refs/heads/'.length) : undefined;
  const queued = typeof group.head_ref === 'string' ? mergeQueueRef.exec(group.head_ref) : null;
  requireValue(baseRef && queued && queued[1] === baseRef, 'Invalid merge queue head or base ref');
  const source = {
    repository: env.GITHUB_REPOSITORY, event: env.GITHUB_EVENT_NAME, workflow: env.GITHUB_WORKFLOW, action: event.action,
    pr: Number(queued[2]), head_sha: group.head_sha, base_sha: group.base_sha, base_ref: baseRef,
    tested_sha: env.GITHUB_SHA, run_id: env.GITHUB_RUN_ID, run_attempt: env.GITHUB_RUN_ATTEMPT,
    base_changed: false,
  };
  validateSource(source);
  requireValue(source.tested_sha === source.head_sha, 'Merge group checks must test the queued head');
  return source;
}

function eventSource(event, env) {
  if (env.GITHUB_EVENT_NAME === 'merge_group') return mergeGroupSource(event, env);
  requireValue(record(event) && record(event.pull_request), 'Missing PR event payload');
  const mode = prEventMode(event);
  requireValue(mode === 'validation', 'Metadata-only edit is not PR validation');
  const pr = event.pull_request;
  const source = {
    repository: env.GITHUB_REPOSITORY, event: env.GITHUB_EVENT_NAME, workflow: env.GITHUB_WORKFLOW, action: event.action,
    pr: event.number, head_sha: pr.head?.sha, base_sha: pr.base?.sha, base_ref: pr.base?.ref,
    tested_sha: env.GITHUB_SHA, run_id: env.GITHUB_RUN_ID, run_attempt: env.GITHUB_RUN_ATTEMPT,
    base_changed: event.action === 'edited',
  };
  validateSource(source);
  return source;
}

// A queued group stacks one or more squashed PRs on its base, so the base is
// an ancestor of the tested head rather than a merge parent.
function requireMergeGroupBase(source, cwd, git) {
  const ancestor = () => spawnSync('git', ['merge-base', '--is-ancestor', source.base_sha, source.tested_sha], { cwd }).status === 0;
  if (!ancestor() && git('rev-parse', '--is-shallow-repository').toString().trim() === 'true') {
    git('fetch', '--no-tags', '--quiet', `--depth=${mergeGroupFetchDepth}`, 'origin', source.tested_sha);
  }
  requireValue(ancestor(), 'Merge group base is not an ancestor of the queued head');
}

// Bounds the history fetched to prove a lagging event base is an ancestor of
// the base GitHub actually merged; deeper lag fails closed.
const baseLagFetchDepth = 256;

function mergeParents(git, testedSha) {
  return git('show', '-s', '--format=%P', testedSha).toString().trim().split(' ');
}

// GitHub can build the triggering merge on a newer base tip than the lazily
// updated payload base.sha. Accept only that forward lag and return the base
// the merge actually tested.
function requirePullRequestMerge(source, cwd, git) {
  const parents = mergeParents(git, source.tested_sha);
  requireValue(parents.length === 2 && parents[1] === source.head_sha, 'Merge parents do not match event base and head; fetch depth must include both parents');
  const testedBase = parents[0];
  if (testedBase === source.base_sha) return testedBase;
  // A retarget can still carry the merge built for the previous base
  // (actions/checkout#919), so it must test the new base exactly.
  requireValue(!source.base_changed, 'Merge parents do not match event base and head; a retargeted PR must test its new base exactly');
  const ancestor = () => spawnSync('git', ['merge-base', '--is-ancestor', source.base_sha, testedBase], { cwd }).status === 0;
  if (!ancestor() && git('rev-parse', '--is-shallow-repository').toString().trim() === 'true') {
    git('fetch', '--no-tags', '--quiet', `--depth=${baseLagFetchDepth}`, 'origin', testedBase);
  }
  requireValue(ancestor(), 'Merge parents do not match event base and head; the tested base does not descend from the event base');
  return testedBase;
}

function discoverPlan(event, env, cwd) {
  const source = eventSource(event, env);
  const tier = requestedTier(env, source.event);
  const git = (...args) => execFileSync('git', args, { cwd, maxBuffer: 128 * 1024 * 1024 });
  requireValue(git('rev-parse', 'HEAD').toString().trim() === source.tested_sha, 'Checkout does not match triggering merge SHA');
  let diffBase = source.base_sha;
  if (source.event === 'merge_group') {
    requireMergeGroupBase(source, cwd, git);
  } else {
    diffBase = requirePullRequestMerge(source, cwd, git);
  }
  const bytes = git('diff', '--no-ext-diff', '--no-textconv', '--no-renames', '--name-only', '-z', diffBase, source.tested_sha, '--');
  const text = new TextDecoder('utf-8', { fatal: true }).decode(bytes);
  requireValue(text === '' || text.endsWith('\0'), 'Incomplete changed-path inventory');
  return createPlan(source, text === '' ? [] : text.slice(0, -1).split('\0'), tier);
}

// Receipt and admission steps rediscover the source without the requested
// tier; the stored plan's tier remains authoritative for the run.
function invocationPlan(plan, event, env, cwd, allowEarlierPlanAttempt = false) {
  validatePlan(plan);
  const observed = { ...discoverPlan(event, { ...env, WAZA_COMPLETENESS_TIER: '' }, cwd), tier: planTier(plan) };
  if (allowEarlierPlanAttempt) sameSourceFromEarlierAttempt(observed.source, plan.source);
  else sameSource(observed.source, plan.source);
  const actualPaths = [...observed.paths].sort();
  const expectedPaths = [...plan.paths].sort();
  requireValue(actualPaths.length === expectedPaths.length &&
    actualPaths.every((file, index) => file === expectedPaths[index]), 'Changed-path inventory does not match actual tested merge');
  return observed;
}

function main(args) {
  const readJSON = (file) => parseStrictJSON(new TextDecoder('utf-8', { fatal: true }).decode(fs.readFileSync(file)));
  if (args[0] === 'route' && args.length === 1) {
    return prRouting(process.env.GITHUB_EVENT_NAME, readJSON(process.env.GITHUB_EVENT_PATH));
  }
  if (args[0] === 'plan' && args.length === 1) {
    return discoverPlan(readJSON(process.env.GITHUB_EVENT_PATH), process.env, process.cwd());
  }
  if (args[0] === 'select' && args.length === 3) {
    requireValue(Object.hasOwn(contracts, args[2]), 'Unknown validation family');
    const observed = invocationPlan(readJSON(args[1]), readJSON(process.env.GITHUB_EVENT_PATH), process.env, process.cwd(), true);
    return { family: args[2], applicable: observed.applicable[args[2]], source: observed.source };
  }
  if (args[0] === 'outputs' && args.length === 2) {
    const plan = readJSON(args[1]);
    const observed = invocationPlan(plan, readJSON(process.env.GITHUB_EVENT_PATH), process.env, process.cwd(), true);
    return { ...planOutputs(observed), plan_artifact: planOutputs(plan).plan_artifact };
  }
  if (args[0] === 'receipt' && [5, 6].includes(args.length)) {
    const plan = readJSON(args[1]);
    const observed = invocationPlan(plan, readJSON(process.env.GITHUB_EVENT_PATH), process.env, process.cwd(), true);
    return captureReceipt(plan, args[2], args[3], readJSON(args[4]), observed.source.tested_sha, args[5] === undefined ? undefined : readJSON(args[5]), observed.source);
  }
  if (args[0] === 'check-steps' && args.length === 5) {
    const plan = readJSON(args[1]);
    invocationPlan(plan, readJSON(process.env.GITHUB_EVENT_PATH), process.env, process.cwd(), true);
    validateReceiptSteps(plan, args[2], args[3], readJSON(args[4]));
    return { family: args[2], unit: args[3], required_steps_succeeded: true };
  }
  if (args[0] === 'verify-browser' && args.length === 4) {
    requireValue(Array.isArray(browserCommands[args[1]]) && browserCommands[args[1]].includes(args[2]),
      'Unknown browser evidence command');
    return verifyBrowser(readJSON(args[3]), args[1], args[2]);
  }
  requireValue(args[0] === 'evaluate' && args.length === 2, 'Usage: pr-completeness.cjs route | plan | outputs PLAN.json | select PLAN.json FAMILY | check-steps PLAN.json FAMILY UNIT STEPS.json | receipt PLAN.json FAMILY UNIT STEPS.json [BROWSER.json] | verify-browser FAMILY COMMAND REPORT.json | evaluate INPUT.json');
  const input = readJSON(args[1]);
  const observed = invocationPlan(input.plan, readJSON(process.env.GITHUB_EVENT_PATH), process.env, process.cwd(), true);
  const testedBase = observed.source.event === 'pull_request' ?
    mergeParents((...gitArgs) => execFileSync('git', gitArgs, { cwd: process.cwd() }), observed.source.tested_sha)[0] : undefined;
  return evaluate(observed, input.needs, input.receipts, input.current_pr, testedBase);
}

if (require.main === module) {
  try {
    const result = main(process.argv.slice(2));
    process.stdout.write(`${JSON.stringify(result)}\n`);
    if (result.passed === false) process.exitCode = 1;
  } catch (error) {
    process.stderr.write(`PR completeness: ${error.message}\n`);
    process.exitCode = 1;
  }
}

module.exports = { applicability, captureReceipt, contracts, createPlan, discoverPlan, evaluate, eventSource, planOutputs, planTier, tierContract, prEventMode, prRouting, producerTitle, receiptArtifactName, releaseMediaFile, releaseMediaTitle, runtimeInputs, validatePlan, validateReceiptSteps, verifyBrowser };
