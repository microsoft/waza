const assert = require('node:assert/strict');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const { execFileSync, spawnSync } = require('node:child_process');
const test = require('node:test');
const { applicability, captureReceipt, contracts, createPlan, discoverPlan, evaluate, planOutputs, planTier, prEventMode, prRouting, producerTitle, receiptArtifactName, releaseMediaFile, releaseMediaTitle, runtimeInputs, tierContract, verifyBrowser } = require('./pr-completeness.cjs');

const cli = path.join(__dirname, 'pr-completeness.cjs');
const consumedLeafInputs = [
  ['examples/runner/container/MAINTAINERS.md', 'site', true],
  ['examples/runner/container/published-image-test.mjs', 'site', true],
  ['examples/runner/unit.json', 'examples'],
  ['.gitattributes', 'assurance'],
  ['.gitattributes', 'container'],
  ...[
    'Makefile', 'web/playwright.config.ts', 'web/package-lock.json', 'web/e2e/runner-negotiation.spec.ts', 'cmd/waza/cmd_serve.go',
    'web/e2e/release-media.spec.ts',
    'cmd/waza/cmd_run_harbor.go', 'cmd/waza/cmd_run.go', 'cmd/waza/cmd_export.go', 'cmd/waza/cmd_results_import.go',
    '.squad/model-policy.md', 'DEMO-SCRIPT.md', 'LICENSE', 'meet-the-squad.md',
    'internal/interop/testdata/agentv/PROVENANCE.md', 'internal/runnercompat/testdata/eval-1.4.yaml',
    'internal/runnercompat/testdata/task.yaml', 'skills/waza-talk/scripts/install-cracktro.mjs',
  ].map((file) => [file, 'site']),
  ...[
    'examples/ci/basic-example.yml', 'examples/ci/eval-on-pr.yml', 'examples/ci/README.md',
    'examples/compatibility/README.md', 'examples/evidence-judge/eval.yaml',
    'examples/grader-challenges/authored-output/README.md', 'examples/grader-challenges/calibration/README.md',
    'examples/grader-challenges/cli-target/README.md', 'examples/interop/run.sh',
    'examples/README.md', 'examples/scenarios/README.md',
  ].map((file) => [file, 'site', true]),
];
const releaseLabInputs = [
  'cmd/waza/cmd_serve.go', 'docs/RELEASE-MEDIA.md', 'docs/templates/release-media-task.md',
];
const dashboardCaptureInputs = [
  'web/e2e/release-media.spec.ts', 'internal/manifestaggregate/evidence_states_test.go',
];
const siteDirectoryWitnesses = [
  ['examples/README.md', 'examples'],
  ['examples/controlled-comparison/eval.yaml', 'examples/controlled-comparison'],
  ['examples/scenarios/native-questions/eval.yaml', 'examples/scenarios/native-questions'],
];
const source = {
  repository: 'microsoft/waza', event: 'pull_request', action: 'synchronize', pr: 900,
  workflow: 'Go Build and Test',
  head_sha: 'a'.repeat(40), base_sha: 'b'.repeat(40), tested_sha: 'c'.repeat(40),
  base_ref: 'feature/stack-parent', run_id: '123', run_attempt: '1',
  base_changed: false,
};

function retargetChanges(previousRef = 'feature/old-parent', previousSHA = source.base_sha) {
  return { base: { ref: { from: previousRef }, sha: { from: previousSHA } } };
}

function browser(title = 'a real selected assertion', status = 'passed', file = 'feature.spec.ts') {
  return {
    config: { projects: [{ name: 'chromium', retries: 0 }] },
    stats: { expected: status === 'passed' ? 1 : 0, skipped: status === 'skipped' ? 1 : 0, unexpected: !['passed', 'skipped'].includes(status) ? 1 : 0, flaky: 0 },
    suites: [{ specs: [{ title, file, tests: [{ projectName: 'chromium', status: status === 'passed' ? 'expected' : status === 'skipped' ? 'skipped' : 'unexpected', results: [{ status, retry: 0 }] }] }] }],
  };
}

function releaseMediaBrowser(title = releaseMediaTitle, status = 'passed', file = releaseMediaFile) {
  return browser(title, status, file);
}

function fixture(paths = ['internal/models/outcome.go', '.squad/routing.md'], observedSource = source, tier = 'full') {
  const plan = createPlan(observedSource, paths, tier);
  const needs = { 'pr-scope': { result: 'success' } };
  const receipts = [];
  for (const family of Object.keys(contracts)) {
    if (!plan.applicable[family]) continue;
    const contract = tierContract(family, tier);
    for (const dependency of contract.needs) needs[dependency] = { result: 'success' };
    for (const unit of contract.units) {
      const steps = contracts[family].units[unit];
      const receipt = {
        kind: 'waza.pr-completeness-receipt', schema: 1, family, unit,
        artifact_name: receiptArtifactName(observedSource, family, unit),
        source: { ...observedSource }, tested_sha: observedSource.tested_sha,
        steps: Object.fromEntries(steps.map((step) => [step, { outcome: 'success', conclusion: 'success' }])),
      };
      if (receipt.steps.checkout) receipt.steps.checkout.outputs = { commit: observedSource.tested_sha };
      if (family === 'dashboard') {
        receipt.browser_reports = { browser: browser(), release_media: releaseMediaBrowser() };
      }
      if (family === 'site') receipt.browser_reports = { browser: browser() };
      if (family === 'assurance') receipt.browser_reports = { browser: browser(producerTitle, 'passed', 'assurance.spec.ts') };
      receipts.push(receipt);
    }
  }
  const current_pr = {
    number: observedSource.pr, state: 'open', head: { sha: observedSource.head_sha },
    base: { sha: observedSource.base_sha, ref: observedSource.base_ref, repo: { full_name: observedSource.repository } },
  };
  return { plan, needs, receipts, current_pr };
}

function scratch(t) {
  const directory = fs.mkdtempSync(path.join(os.tmpdir(), 'waza-completeness-control-'));
  t.after(() => fs.rmSync(directory, { recursive: true, force: true }));
  return directory;
}

test('actual API/model/schema and container paths select production consumers; unrelated prose does not', () => {
  for (const [file, family, nearMiss = false] of consumedLeafInputs) {
    assert.equal(fs.existsSync(path.resolve(__dirname, '../..', file)), true, file);
    assert.equal(applicability([file])[family], true, file);
    assert.equal(applicability([`${file}-near-miss`])[family], nearMiss, file);
  }
  for (const [file, directory] of siteDirectoryWitnesses) {
    assert.equal(fs.existsSync(path.resolve(__dirname, '../..', file)), true, file);
    assert.equal(fs.statSync(path.resolve(__dirname, '../..', directory)).isDirectory(), true, directory);
    assert.equal(applicability([file]).site, true, file);
    assert.equal(applicability([`${directory}-near-miss/${path.basename(file)}`]).site, directory !== 'examples', directory);
  }
  for (const file of releaseLabInputs) {
    assert.equal(fs.existsSync(path.resolve(__dirname, '../..', file)), true, file);
    assert.equal(applicability([file]).site, true, file);
  }
  for (const file of dashboardCaptureInputs) {
    assert.equal(fs.existsSync(path.resolve(__dirname, '../..', file)), true, file);
    assert.equal(applicability([file]).dashboard, true, file);
    assert.equal(applicability([file]).site, file === 'web/e2e/release-media.spec.ts', file);
  }
  assert.equal(applicability(['AGENTS.md']).site, false, 'instruction-only exemption remains an explicit coverage exception');
  for (const file of ['.docs/README.md', '.docs/build_deck.py']) {
    assert.equal(applicability([file]).site, false, `${file} remains outside site selection`);
  }
  for (const file of ['internal/webapi/handlers.go', 'internal/webapi/store.go', 'internal/models/outcome.go', 'schemas/eval.schema.json', 'cmd/waza/cmd_run.go', 'docs.go']) {
    assert.equal(fs.existsSync(path.resolve(__dirname, '../..', file)), true, file);
    const selected = applicability([file]);
    assert.equal(selected.dashboard, true, file);
    assert.equal(selected.assurance, true, file);
    assert.equal(selected.examples, true, file);
    assert.equal(selected.container, true, file);
    assert.equal(selected.go, true, file);
  }
  for (const file of ['.github/workflows/web-ci.yml', '.github/workflows/pr-feedback-reflection.yml',
    '.github/scripts/pr-completeness.cjs', 'web/src/lib/strictJson.ts',
    '.github/scripts/go_ci_test.go', '.github/scripts/docker_ci_test.go', '.github/scripts/pr_completeness_test.go',
    '.github/scripts/go_offline_env.sh']) {
    assert.equal(Object.values(applicability([file])).every(Boolean), true, file);
  }
  assert.equal(applicability(['.squad/routing.md']).tools, true);
  for (const file of [
    '.github/scripts/waza-planning.cjs', '.github/scripts/waza-planning.test.cjs',
    '.github/scripts/waza-watchdog.cjs', '.github/scripts/waza-watchdog.test.cjs',
    '.github/scripts/waza-ci-coach.cjs', '.github/scripts/waza-ci-coach.test.cjs',
    '.github/scripts/waza-automation-report.cjs',
    '.github/scripts/release-scope-guard.cjs', '.github/scripts/release-scope-guard.test.cjs',
  ]) {
    assert.equal(applicability([file]).tools, true, file);
  }
  for (const file of [
    '.github/pr-feedback-taxonomy.json',
    '.github/scripts/pr-feedback-reflection.cjs',
    '.github/scripts/pr-feedback-reflection.test.cjs',
    '.github/scripts/regression_proof.sh',
    '.github/scripts/regression_proof_test.sh',
    '.github/scripts/release_published.sh',
    '.github/scripts/preceding_published_release.sh',
    '.github/scripts/fixtures/release-published/gh',
    '.github/release-published-assets.txt',
  ]) {
    assert.equal(applicability([file]).tools, true, file);
  }
  assert.equal(applicability(['.github/scripts/waza-planner.cjs']).tools, false);
  assert.equal(applicability(['skills/waza-talk/scripts/install-cracktro.mjs.backup']).site, false);
  for (const file of ['.github/agents/squad.agent.md', '.github/PR_REQUIREMENTS.md', '.gitattributes']) {
    assert.equal(fs.existsSync(path.resolve(__dirname, '../..', file)), true, file);
    assert.equal(applicability([file]).tools, true, file);
  }
  const frozenReader = 'testdata/frozen-assurance-readers/manifest.json';
  assert.equal(fs.existsSync(path.resolve(__dirname, '../..', frozenReader)), true);
  assert.equal(applicability([frozenReader]).assurance, true);
  assert.equal(applicability(['testdata/frozen-assurance-readers-near-miss/manifest.json']).assurance, false);
  assert.equal(applicability(['internal/embedded/path.go']).runtime, true);
  assert.equal(applicability(['.gitattributes']).runtime, true);
  assert.equal(applicability(['.dockerignore']).container, true);
  assert.equal(applicability(['examples/runner/container/Dockerfile']).container, true);
  assert.equal(applicability(['.github/scripts/go_mod_download.sh']).container, true);
  assert.equal(applicability(['.github/scripts/go_mod_download_test.sh']).container, false);
  assert.deepEqual(applicability(['AGENTS.md']), {
    go: true, dashboard: false, site: false, examples: false, assurance: false, container: false, tools: false, runtime: false,
  });
  for (const file of ['docs/CI-CD-GUIDE.md', 'site/src/content/docs/guides/ci-cd.mdx']) {
    assert.equal(applicability([file]).site, true);
    assert.equal(applicability([file]).dashboard, false);
  }
});

test('a manifest-only PR selects site through production completeness admission', (t) => {
  const directory = scratch(t);
  const git = (...args) => execFileSync('git', args, { cwd: directory, encoding: 'utf8' }).trim();
  git('init', '-q', '-b', 'main');
  git('config', 'core.autocrlf', 'false');
  git('config', 'user.name', 'Offline Control');
  git('config', 'user.email', 'offline-control@example.invalid');
  git('config', 'commit.gpgsign', 'false');
  const manifest = path.join(directory, 'extension.yaml');
  fs.writeFileSync(manifest, 'version: 0.41.0\n');
  git('add', 'extension.yaml');
  git('commit', '-qm', 'control base');
  const base = git('rev-parse', 'HEAD');
  git('checkout', '-qb', 'manifest-change');
  fs.writeFileSync(manifest, 'version: 0.42.0\n');
  git('add', 'extension.yaml');
  git('commit', '-qm', 'control manifest change');
  const head = git('rev-parse', 'HEAD');
  git('checkout', '-q', 'main');
  git('merge', '--no-ff', '-qm', 'control tested merge', head);
  const tested = git('rev-parse', 'HEAD');
  const eventPath = path.join(directory, 'event.json');
  fs.writeFileSync(eventPath, JSON.stringify({
    action: 'synchronize', number: 900,
    pull_request: { head: { sha: head }, base: { sha: base, ref: 'main' } },
  }));
  const outputPath = path.join(directory, 'github-output');
  const planDir = path.join(directory, 'plan');
  const env = {
    ...process.env, GITHUB_EVENT_PATH: eventPath, GITHUB_REPOSITORY: 'microsoft/waza',
    GITHUB_EVENT_NAME: 'pull_request', GITHUB_WORKFLOW: 'Go Build and Test',
    GITHUB_SHA: tested, GITHUB_RUN_ID: '123', GITHUB_RUN_ATTEMPT: '1', GITHUB_OUTPUT: outputPath,
  };
  const result = spawnSync(process.execPath,
    [path.join(__dirname, 'pr-completeness-admission.cjs'), 'plan', planDir],
    { cwd: directory, env, encoding: 'utf8' });
  assert.equal(result.status, 0, result.stderr);
  const plan = JSON.parse(fs.readFileSync(path.join(planDir, 'plan.json'), 'utf8'));
  assert.deepEqual(plan.paths, ['extension.yaml']);
  const expected = {
    go: true, dashboard: false, site: true, examples: false,
    assurance: false, container: false, tools: false, runtime: false,
  };
  assert.deepEqual(plan.applicable, expected);
  const outputs = JSON.parse(result.stdout);
  assert.deepEqual(outputs, { plan_artifact: 'pr-completeness-plan-123-1', ...expected });
  const workflowOutputs = Object.fromEntries(fs.readFileSync(outputPath, 'utf8').trim().split('\n')
    .map((line) => line.split('=')));
  assert.deepEqual(workflowOutputs, Object.fromEntries(Object.entries(outputs).map(([key, value]) => [key, String(value)])));
  for (const nearMiss of ['extension.yml', 'extension.yaml.backup', 'config/extension.yaml']) {
    assert.equal(applicability([nearMiss]).site, false, nearMiss);
  }
});

test('plan applicability is a superset of every workflow-internal change filter it replaced', () => {
  const read = (file) => fs.readFileSync(path.resolve(__dirname, '../..', file), 'utf8').replace(/\r\n/g, '\n');
  const globs = (workflow, filter) => {
    const block = read(workflow).match(new RegExp(`^            ${filter}:\\n((?:              - '[^'\\n]+'\\n)+)`, 'm'))?.[1];
    assert.ok(block, `${workflow} ${filter} filter must exist`);
    return [...block.matchAll(/- '([^']+)'/g)].map((match) => match[1]);
  };
  for (const [workflow, filter, family] of [
    ['.github/workflows/web-ci.yml', 'web', 'dashboard'],
    ['.github/workflows/site-ci.yml', 'site', 'site'],
    ['.github/workflows/site-ci.yml', 'examples', 'examples'],
  ]) {
    for (const glob of globs(workflow, filter)) {
      const sample = glob.replace(/\*\*?/g, 'x');
      assert.equal(applicability([sample])[family], true, `${glob} (${workflow}) must select ${family}`);
    }
  }
  assert.equal(applicability(['.github/scripts/ci-evidence-cache.cjs']).dashboard, true);
  assert.equal(applicability(['.github/scripts/ci-evidence-near-miss/x.cjs']).dashboard, false);
});

test('dashboard capture inputs retain dashboard-only applicability and producer filter parity', () => {
  const workflow = fs.readFileSync(path.resolve(__dirname, '../..', '.github/workflows/web-ci.yml'), 'utf8')
    .replace(/\r\n/g, '\n');
  const push = workflow.match(/^  push:\n([\s\S]*?)(?=^  workflow_dispatch:)/m)?.[1];
  const filter = workflow.match(/^            web:\n([\s\S]*?)(?=^      - name: Setup Node)/m)?.[1];
  assert.ok(push && filter, 'dashboard push and PR filters must exist');
  const paths = (block) => [...block.matchAll(/^\s+- '([^'\n]+)'$/gm)].map((match) => match[1]);
  const matches = (pattern, file) => pattern.endsWith('/**')
    ? file.startsWith(pattern.slice(0, -2)) : pattern === file;
  for (const file of dashboardCaptureInputs) {
    assert.equal(fs.existsSync(path.resolve(__dirname, '../..', file)), true, file);
    assert.equal(applicability([file]).dashboard, true, file);
    assert.equal(applicability([file]).site, file === 'web/e2e/release-media.spec.ts', file);
    for (const [name, block] of [['push', push], ['PR filter', filter]]) {
      assert.ok(paths(block).some((pattern) => matches(pattern, file)), `${name} excludes ${file}`);
    }
  }
  const nearMiss = 'internal/manifestaggregate-near-miss/evidence_states_test.go';
  assert.equal(paths(push).some((pattern) => matches(pattern, nearMiss)), false);
  assert.equal(paths(filter).some((pattern) => matches(pattern, nearMiss)), false);
  assert.equal(applicability([nearMiss]).dashboard, true);
  assert.equal(applicability([nearMiss]).site, false);
  assert.equal(paths(push).some((pattern) => matches(pattern, 'web/e2e/release-media-near-miss.spec.ts')), true);
  assert.equal(paths(filter).some((pattern) => matches(pattern, 'web/e2e/release-media-near-miss.spec.ts')), true);
  assert.equal(applicability(['web/e2e/release-media-near-miss.spec.ts']).site, false);
  for (const [block, file, selector] of [
    [push, 'internal/manifestaggregate/evidence_states_test.go', 'internal/manifestaggregate/**'],
    [filter, 'internal/manifestaggregate/evidence_states_test.go', 'internal/manifestaggregate/**'],
    [push, 'web/e2e/release-media.spec.ts', 'web/**'],
    [filter, 'web/e2e/release-media.spec.ts', 'web/**'],
  ]) {
    const removed = paths(block).filter((pattern) => pattern !== selector);
    assert.equal(removed.some((pattern) => matches(pattern, file)), false,
      `${file} must depend on the intended ${selector} selector`);
  }
  const grep = workflow.match(/--grep '([^']+)'/)?.[1];
  assert.ok(grep, 'release-media smoke must expose the production grep pattern');
  const specPath = path.resolve(__dirname, '../../web/e2e/release-media.spec.ts');
  const spec = fs.readFileSync(specPath, 'utf8').replace(/\r\n/g, '\n');
  const parsedTitles = (source) => [...source.matchAll(/^\s*test\("([^"]+)",/gm)].map((match) => match[1]);
  const combined = (file, title) => ['', 'chromium', file, title].join(' ');
  const selects = (file, title) => new RegExp(grep, 'gi').test(combined(file, title));
  for (const [lineEndings, source] of [
    ['LF', spec],
    ['CRLF', spec.replace(/\n/g, '\r\n')],
  ]) {
    const titles = parsedTitles(source);
    assert.equal(titles.length, 4, `${lineEndings} release-media test inventory`);
    assert.deepEqual(titles, [
      releaseMediaTitle,
      'video: retries, lineage and lifecycle',
      'video: checkpoint resume',
      'video: evidence states in aggregates',
    ], `${lineEndings} release-media titles`);
    assert.equal(titles.filter((title) => selects(releaseMediaFile, title)).length, 1,
      `${lineEndings} exactly one release-media title is selected`);
  }
  assert.equal(selects(releaseMediaFile, releaseMediaTitle), true);
  for (const title of [
    'video: retries, lineage and lifecycle',
    'video: checkpoint resume',
    'video: evidence states in aggregates',
    `${releaseMediaTitle} extra`,
    `prefix ${releaseMediaTitle}`,
  ]) {
    assert.equal(selects(releaseMediaFile, title), false, title);
  }
  assert.equal(selects('release-media-near-miss.spec.ts', releaseMediaTitle), false,
    'same title in a near-miss file is rejected');
  const oldGrep = '(^| › )screenshots: Lab opt-in boundaries, lineage, lifecycle, checkpoint resume and evidence$';
  const oldSelected = parsedTitles(spec).filter((title) =>
    new RegExp(oldGrep, 'gi').test(combined(releaseMediaFile, title)));
  assert.equal(oldSelected.length, 0, 'old separator-based grep must be a non-vacuous zero-selection control');
});

test('release-media spec retains an exact Site filter and broad main-push coverage across line endings', () => {
  const source = fs.readFileSync(path.resolve(__dirname, '../..', '.github/workflows/site-ci.yml'), 'utf8')
    .replace(/\r\n/g, '\n');
  const patterns = (block) => [...block.matchAll(/^[ \t]+- '([^'\r\n]+)'\r?$/gm)].map((match) => match[1]);
  const matches = (path) => (pattern) => pattern === path ||
    (pattern.endsWith('/**') && path.startsWith(pattern.slice(0, -2)));
  for (const [name, workflow] of [
    ['LF', source],
    ['CRLF', source.replace(/\n/g, '\r\n')],
  ]) {
    const push = workflow.match(/^  push:\r?\n([\s\S]*?)(?=^  workflow_call:)/m)?.[1];
    const site = workflow.match(/^            site:\r?\n((?:              - '[^'\r\n]+'\r?\n)+)/m)?.[1];
    assert.ok(push && site, `${name} Site push and filter must exist`);
    const pushPatterns = patterns(push);
    const filterPatterns = patterns(site);
    assert.equal(pushPatterns.some(matches('web/e2e/release-media.spec.ts')), true, `${name} push exact input`);
    assert.equal(pushPatterns.some(matches('web/e2e/release-media-near-miss.spec.ts')), true,
      `${name} push broad dashboard source input`);
    assert.equal(pushPatterns.some(matches('web/src/App.tsx')), true, `${name} push dashboard source input`);
    assert.equal(filterPatterns.some(matches('web/e2e/release-media.spec.ts')), true, `${name} filter exact input`);
    assert.equal(filterPatterns.some(matches('web/e2e/release-media-near-miss.spec.ts')), false,
      `${name} filter near miss`);
    assert.equal(filterPatterns.some(matches('web/src/App.tsx')), false, `${name} filter dashboard source near miss`);
    const withoutBroadPush = workflow.replace(/^      - 'web\/\*\*'\r?\n/m, '');
    const pushWithoutBroad = withoutBroadPush.match(/^  push:\r?\n([\s\S]*?)(?=^  workflow_call:)/m)?.[1];
    assert.equal(patterns(pushWithoutBroad).some(matches('web/src/App.tsx')), false,
      `${name} push broad-pattern mutation must remove dashboard source selection`);
    const withoutExactFilter = workflow.replace(
      /^[ \t]+- 'web\/e2e\/release-media\.spec\.ts'\r?\n/gm, '');
    const filterWithoutExact = withoutExactFilter.match(/^            site:\r?\n((?:              - '[^'\r\n]+'\r?\n)+)/m)?.[1];
    assert.equal(patterns(filterWithoutExact).some(matches('web/e2e/release-media.spec.ts')), false,
      `${name} filter mutation must remove exact selection`);
    const broad = workflow.replace(/^([ \t]+)- 'web\/package\.json'(\r?\n)/gm, "$1- 'web/**'$2");
    const broadFilter = broad.match(/^            site:\r?\n((?:              - '[^'\r\n]+'\r?\n)+)/m)?.[1];
    assert.equal(patterns(broadFilter).some(matches('web/e2e/release-media-near-miss.spec.ts')), true,
      `${name} broad mutation control must be non-vacuous`);
  }
  assert.equal(applicability(['web/e2e/release-media.spec.ts']).site, true);
  assert.equal(applicability(['web/e2e/release-media.spec.ts']).dashboard, true);
  assert.equal(applicability(['web/e2e/release-media.spec.ts']).examples, true);
  assert.equal(applicability(['web/e2e/release-media-near-miss.spec.ts']).site, false);
});

test('runtime package and reader/schema helpers select the proof, while adjacent unrelated prefixes do not', () => {
  for (const directory of runtimeInputs) {
    const root = path.resolve(__dirname, '../..', directory);
    const file = fs.readdirSync(root).sort().find((file) => file.endsWith('.go') && !file.endsWith('_test.go'));
    assert.ok(file, `${directory} must have an actual repository Go input`);
    assert.equal(applicability([`${directory}/${file}`]).runtime, true, directory);
    assert.equal(applicability([`${directory}-near-miss/${file}`]).runtime, false, directory);
  }
  assert.equal(Object.isFrozen(runtimeInputs), true);
  assert.equal(applicability(['internal/rootedfile/open_unix.go']).runtime, true, 'imported by the pinned execution test binary');
  assert.equal(applicability(['internal/workspace/workspace.go']).runtime, true, 'imported by the pinned execution test binary');
  assert.equal(applicability(['internal/rootedfile-near-miss/open_unix.go']).runtime, false);
  assert.equal(applicability(['internal/workspace-near-miss/workspace.go']).runtime, false);
});

test('site completeness requires the standard browser report and test outcome', () => {
  const workflow = fs.readFileSync(path.resolve(__dirname, '../..', '.github/workflows/site-ci.yml'), 'utf8');
  assert.ok(workflow.includes('npm run test:e2e -- --project=chromium --retries=0 --reporter=github,line,json --output=test-results/site'));
  assert.equal(contracts.site.units.site.includes('tests'), true);
  const control = fixture(['site/package.json']);
  const site = control.receipts.find((receipt) => receipt.family === 'site');
  assert.equal(evaluate(control.plan, control.needs, control.receipts, control.current_pr).passed, true);
  site.steps.tests.outcome = 'failure';
  assert.equal(evaluate(control.plan, control.needs, control.receipts, control.current_pr).passed, false);
  site.steps.tests.outcome = 'success';
  site.browser_reports.browser = browser('site assertion', 'failed');
  assert.equal(evaluate(control.plan, control.needs, control.receipts, control.current_pr).passed, false);
});

test('tools completeness requires both reflection regression controls', () => {
  for (const unit of ['linux', 'windows']) {
    assert.equal(contracts.tools.units[unit].includes('tests'), true);
    assert.equal(contracts.tools.units[unit].includes('regression_proof'), true);
  }
  const control = fixture(['.github/pr-feedback-taxonomy.json']);
  const receipt = control.receipts.find((candidate) =>
    candidate.family === 'tools' && candidate.unit === 'linux');
  assert.equal(evaluate(control.plan, control.needs, control.receipts, control.current_pr).passed, true);
  receipt.steps.regression_proof = { outcome: 'skipped', conclusion: 'skipped' };
  assert.equal(evaluate(control.plan, control.needs, control.receipts, control.current_pr).passed, false);
});

test('body-only edits have distinct checks/concurrency; real validation retains legacy contexts', () => {
  const real = prRouting('pull_request', { action: 'synchronize' });
  assert.deepEqual([real.lint_name, real.linux_name, real.windows_name, real.completeness_name],
    ['Lint', 'ubuntu-latest', 'windows-latest', 'PR completeness']);
  assert.equal(real.cancel_in_progress, true);
  for (const changes of [{ body: { from: null } }, { body: { from: '' } }, { title: { from: 'old title' } }]) {
    const metadata = prRouting('pull_request', { action: 'edited', changes });
    assert.equal(metadata.validation, false);
    assert.equal(metadata.cancel_in_progress, false);
    assert.notEqual(metadata.concurrency_scope, real.concurrency_scope);
    for (const key of ['lint_name', 'linux_name', 'windows_name', 'completeness_name']) assert.notEqual(metadata[key], real[key]);
  }
  for (const event of ['workflow_dispatch', 'push', 'workflow_call']) {
    const manual = prRouting(event, {});
    assert.notEqual(manual.completeness_name, 'PR completeness');
    assert.equal(manual.validation, false);
    assert.equal(manual.lint_name, 'Lint');
  }
  const baseEdit = prRouting('pull_request', {
    action: 'edited', changes: retargetChanges(),
    pull_request: { base: { ref: 'feature/stack-parent' } },
  });
  assert.deepEqual(baseEdit, real);
  for (const event of [{ action: 'edited' }, { action: 'edited', changes: {} }, { action: 'edited', changes: { base: null } },
    { action: 'edited', changes: { body: {} } }, { action: 'edited', changes: { title: { from: false } } },
    { action: 'edited', changes: { base: { unknown: true } } },
    { action: 'edited', changes: { base: { ref: { from: false } } }, pull_request: { base: { ref: 'main' } } },
    { action: 'edited', changes: { base: { ref: { from: 'main' } } }, pull_request: { base: { ref: 'main' } } }]) {
    assert.throws(() => prEventMode(event));
  }
  assert.throws(() => createPlan({ ...source, action: 'edited' }, []), /Metadata-only/);
  assert.throws(() => createPlan({ ...source, base_changed: null }, []));
});

test('ci:full-suite labels validate the unchanged head; other labels are metadata', () => {
  const real = prRouting('pull_request', { action: 'synchronize' });
  const body = prRouting('pull_request', { action: 'edited', changes: { body: { from: '' } } });
  for (const name of ['ci:full-suite', 'CI:Full-Suite']) {
    assert.deepEqual(prRouting('pull_request', { action: 'labeled', label: { name } }), real);
  }
  for (const name of ['ci:fast', 'ci:full-suite-x', 'documentation']) {
    assert.deepEqual(prRouting('pull_request', { action: 'labeled', label: { name } }), body);
  }
  for (const event of [{ action: 'labeled' }, { action: 'labeled', label: null }, { action: 'labeled', label: {} },
    { action: 'labeled', label: { name: '' } }, { action: 'labeled', label: { name: 7 } },
    { action: 'unlabeled', label: { name: 'ci:full-suite' } }]) {
    assert.throws(() => prEventMode(event));
  }
  for (const event of ['push', 'merge_group', 'workflow_dispatch']) {
    assert.equal(prRouting(event, { action: 'labeled', label: { name: 'documentation' } }).mode, 'non_pr');
  }
  assert.equal(createPlan({ ...source, action: 'labeled' }, ['internal/models/outcome.go']).source.action, 'labeled');
  assert.throws(() => createPlan({ ...source, action: 'labeled', base_changed: true }, []), /Metadata-only/);
  assert.throws(() => createPlan({ ...source, action: 'unlabeled' }, []), /Unsupported PR action/);
});

test('pinned edited-event contract requires old ref and SHA, but same-SHA different-ref retargets remain valid', () => {
  // octokit/webhooks aa80c24: pull_request/edited.schema.json requires both ref.from and sha.from.
  const event = {
    action: 'edited', changes: retargetChanges(),
    pull_request: { base: { ref: source.base_ref, sha: source.base_sha } },
  };
  assert.equal(event.changes.base.sha.from, event.pull_request.base.sha);
  assert.equal(prEventMode(event), 'validation');
  for (const mutate of [
    (event) => { delete event.changes.base.sha; },
    (event) => { delete event.changes.base.sha.from; },
    (event) => { event.changes.base.sha.from = false; },
    (event) => { event.changes.base.sha.from = 'not-a-sha'; },
    (event) => { event.changes.base.extra = true; },
    (event) => { event.changes.base.ref.extra = true; },
    (event) => { event.changes.body = { from: false }; },
    (event) => { event.changes.unknown = { from: 'old' }; },
  ]) {
    const changed = structuredClone(event);
    mutate(changed);
    assert.notDeepEqual(changed, event);
    assert.throws(() => prEventMode(changed));
  }
  const combined = structuredClone(event);
  combined.changes.body = { from: null };
  combined.changes.title = { from: 'old title' };
  assert.equal(prEventMode(combined), 'validation');
});

test('unavailable applicability never becomes an empty/not-applicable plan', () => {
  for (const paths of [undefined, null, '', [''], ['/tmp/x'], ['../x'], ['a/../x'], ['a\\b'], ['a', 'a']]) {
    assert.throws(() => createPlan(source, paths));
  }
  const good = fixture();
  const before = structuredClone(good);
  assert.equal(evaluate(good.plan, good.needs, good.receipts, good.current_pr).passed, true);
  assert.deepEqual(good, before);
  good.plan.applicable.dashboard = false;
  assert.throws(() => evaluate(good.plan, good.needs, good.receipts, good.current_pr), /Applicability changed/);
});

test('large complete manifests stay in artifacts, while routing outputs remain bounded and attempt-scoped', () => {
  const paths = Array.from({ length: 80000 }, (_, index) => `docs/changed-page-${index}.md`);
  const plan = createPlan(source, paths);
  assert.ok(Buffer.byteLength(JSON.stringify(plan)) > 1024 * 1024);
  const outputs = planOutputs(plan);
  assert.ok(Buffer.byteLength(JSON.stringify(outputs)) < 1024);
  assert.equal(outputs.plan_artifact, 'pr-completeness-plan-123-1');
  assert.equal(outputs.site, true);
  assert.equal(outputs.dashboard, false);
  assert.equal(Object.hasOwn(outputs, 'paths'), false);
  assert.deepEqual(plan.paths, paths);
  assert.notEqual(planOutputs(createPlan({ ...source, run_attempt: '2' }, paths)).plan_artifact, outputs.plan_artifact);
  plan.applicable.site = false;
  assert.throws(() => planOutputs(plan), /Applicability changed/);
});

test('receipt artifacts are source-attempt and matrix-unit scoped', () => {
  assert.equal(receiptArtifactName(source, 'assurance', 'assurance'),
    'pr-completeness-receipt-assurance-assurance-123-1');
  assert.equal(receiptArtifactName(source, 'tools', 'windows'),
    'pr-completeness-receipt-tools-windows-123-1');
  const retrySource = { ...source, run_attempt: '2' };
  const retryPlan = fixture(['AGENTS.md'], source).plan;
  const retrySteps = Object.fromEntries(contracts.go.units.lint.map((step) =>
    [step, { outcome: 'success', conclusion: 'success' }]));
  retrySteps.checkout.outputs = { commit: source.tested_sha };
  const retryReceipt = captureReceipt(retryPlan, 'go', 'lint', retrySteps, source.tested_sha, undefined, retrySource);
  assert.equal(retryReceipt.source.run_attempt, '2');
  assert.equal(retryReceipt.artifact_name, receiptArtifactName(retrySource, 'go', 'lint'));
  const futurePlan = createPlan({ ...source, run_attempt: '2' }, retryPlan.paths);
  assert.throws(() => captureReceipt(futurePlan, 'go', 'lint', retrySteps, source.tested_sha, undefined, source),
  /Current workflow attempt precedes the stored plan attempt/);
  assert.equal(receiptArtifactName({ ...source, run_attempt: '2' }, 'runtime', 'macos'),
    'pr-completeness-receipt-runtime-macos-123-2');
  assert.throws(() => receiptArtifactName(source, 'tools', 'unknown'));
  assert.throws(() => receiptArtifactName({ ...source, run_id: '0' }, 'tools', 'linux'));
});

test('every applicable dependency fails closed for failure, cancellation, skip, absence and unknown', () => {
  const baseline = fixture();
  assert.equal(evaluate(baseline.plan, baseline.needs, baseline.receipts, baseline.current_pr).passed, true);
  for (const dependency of Object.keys(baseline.needs)) {
    for (const state of ['failure', 'cancelled', 'skipped', 'pending', undefined, null, false]) {
      const control = structuredClone(baseline);
      if (state === undefined) delete control.needs[dependency];
      else control.needs[dependency] = { result: state };
      const result = evaluate(control.plan, control.needs, control.receipts, control.current_pr);
      assert.equal(result.passed, false, `${dependency}/${state}`);
      assert.ok(result.diagnostics.length > 0);
    }
  }
});

test('nested skips and tolerated failures cannot hide behind successful called jobs', () => {
  const baseline = fixture();
  for (let index = 0; index < baseline.receipts.length; index += 1) {
    for (const step of Object.keys(baseline.receipts[index].steps)) {
      for (const outcome of ['skipped', 'failure', 'cancelled', undefined]) {
        const control = structuredClone(baseline);
        if (outcome === undefined) delete control.receipts[index].steps[step];
        else control.receipts[index].steps[step].outcome = outcome;
        assert.equal(evaluate(control.plan, control.needs, control.receipts, control.current_pr).passed, false, `${index}/${step}/${outcome}`);
      }
    }
  }
});

test('missing matrix members, duplicates and mismatched source/attempt/base/actual checkout are rejected', () => {
  const baseline = fixture();
  for (let index = 0; index < baseline.receipts.length; index += 1) {
    const missing = structuredClone(baseline);
    missing.receipts.splice(index, 1);
    assert.equal(evaluate(missing.plan, missing.needs, missing.receipts, missing.current_pr).passed, false);
  }
  for (const key of ['head_sha', 'base_sha', 'tested_sha', 'base_ref', 'run_id', 'run_attempt', 'event', 'workflow']) {
    const control = structuredClone(baseline);
    control.receipts[0].source[key] = key.endsWith('_sha') ? 'd'.repeat(40) : 'different';
    assert.equal(evaluate(control.plan, control.needs, control.receipts, control.current_pr).passed, false, key);
  }
  const duplicate = structuredClone(baseline);
  duplicate.receipts.push(duplicate.receipts[0]);
  assert.equal(evaluate(duplicate.plan, duplicate.needs, duplicate.receipts, duplicate.current_pr).passed, false);
  const checkout = structuredClone(baseline);
  checkout.receipts[0].tested_sha = 'd'.repeat(40);
  assert.equal(evaluate(checkout.plan, checkout.needs, checkout.receipts, checkout.current_pr).passed, false);
  const artifact = structuredClone(baseline);
  artifact.receipts[0].artifact_name = 'pr-completeness-receipt-go-lint-999-1';
  assert.equal(evaluate(artifact.plan, artifact.needs, artifact.receipts, artifact.current_pr).passed, false);
  const initial = structuredClone(baseline);
  initial.receipts[0].steps.checkout.outputs.commit = 'd'.repeat(40);
  assert.equal(evaluate(initial.plan, initial.needs, initial.receipts, initial.current_pr).passed, false);
});

test('intentional non-applicability is visible, not missing-as-success', () => {
  const control = fixture(['AGENTS.md']);
  const result = evaluate(control.plan, control.needs, control.receipts, control.current_pr);
  assert.equal(result.passed, true);
  assert.equal(result.scopes.go, 'validated');
  assert.equal(result.scopes.dashboard, 'not_applicable');
  assert.equal(control.needs.dashboard, undefined);
  const noSource = structuredClone(control);
  delete noSource.needs['pr-scope'];
  const unavailable = evaluate(noSource.plan, noSource.needs, noSource.receipts, noSource.current_pr);
  assert.equal(unavailable.passed, false);
  assert.equal(Object.values(unavailable.scopes).every((scope) => scope === 'unavailable'), true);
  control.receipts.push({ family: 'dashboard', unit: 'dashboard' });
  assert.equal(evaluate(control.plan, control.needs, control.receipts, control.current_pr).passed, false);
  for (const family of ['constructor', '__proto__', 'unknown']) {
    const unexpected = fixture(['AGENTS.md']);
    unexpected.receipts.push({ family, unit: 'constructor' });
    assert.equal(evaluate(unexpected.plan, unexpected.needs, unexpected.receipts, unexpected.current_pr).passed, false);
  }
});

test('final admission rejects a moved PR head/base, closure, missing API evidence and simultaneous mismatches', () => {
  const baseline = fixture(['AGENTS.md']);
  assert.equal(evaluate(baseline.plan, baseline.needs, baseline.receipts, baseline.current_pr).passed, true);
  for (const mutate of [
    (pr) => { pr.number = 901; },
    (pr) => { pr.state = 'closed'; },
    (pr) => { pr.base.repo.full_name = 'other/repository'; },
    (pr) => { pr.head.sha = 'd'.repeat(40); },
    (pr) => { pr.base.sha = 'e'.repeat(40); },
    (pr) => { pr.base.ref = 'feature/new-parent'; },
    (pr) => { delete pr.base.sha; },
  ]) {
    const current = structuredClone(baseline.current_pr);
    mutate(current);
    assert.notDeepEqual(current, baseline.current_pr);
    const result = evaluate(baseline.plan, baseline.needs, baseline.receipts, current);
    assert.equal(result.passed, false);
    assert.equal(Object.values(result.scopes).every((scope) => scope === 'unavailable'), true);
    assert.equal(result.diagnostics.length, 1);
  }
  for (const missing of [undefined, null, false, {}]) {
    assert.equal(evaluate(baseline.plan, baseline.needs, baseline.receipts, missing).passed, false);
  }
  const multiple = structuredClone(baseline.current_pr);
  multiple.head.sha = 'd'.repeat(40);
  multiple.base.ref = 'feature/new-parent';
  assert.equal(evaluate(baseline.plan, baseline.needs, baseline.receipts, multiple).diagnostics.length, 2);
  baseline.needs.lint.result = 'failure';
  assert.ok(evaluate(baseline.plan, baseline.needs, baseline.receipts, multiple).diagnostics.length > 2);
});

test('failed-job retries reuse same-source receipts and select the newest attempt per unit', () => {
  const baseline = fixture(['AGENTS.md']);
  const plan = createPlan({ ...source, run_attempt: '2' }, baseline.plan.paths);
  const prior = baseline.receipts.find((receipt) => receipt.family === 'go' && receipt.unit === 'lint');
  const retry = structuredClone(prior);
  retry.source.run_attempt = '2';
  retry.artifact_name = receiptArtifactName(retry.source, retry.family, retry.unit);
  const receipts = [...baseline.receipts, retry];
  assert.equal(evaluate(plan, baseline.needs, receipts, baseline.current_pr).passed, true);

  const failedRetry = structuredClone(retry);
  failedRetry.steps[contracts.go.units.lint[0]] = { outcome: 'failure', conclusion: 'failure' };
  const failedReceipts = [...baseline.receipts, failedRetry];
  const failed = evaluate(plan, baseline.needs, failedReceipts, baseline.current_pr);
  assert.equal(failed.passed, false, 'a failed latest attempt must not fall back to an older passing receipt');

  const future = structuredClone(retry);
  future.source.run_attempt = '3';
  future.artifact_name = receiptArtifactName(future.source, future.family, future.unit);
  assert.equal(evaluate(plan, baseline.needs, [...baseline.receipts, future], baseline.current_pr).passed, false,
    'receipts from a future attempt are rejected');

  const wrongSource = structuredClone(retry);
  wrongSource.source.base_sha = 'd'.repeat(40);
  wrongSource.artifact_name = receiptArtifactName(wrongSource.source, wrongSource.family, wrongSource.unit);
  assert.equal(evaluate(plan, baseline.needs, [...baseline.receipts, wrongSource], baseline.current_pr).passed, false,
    'retry receipts must retain the exact tested source');
});

test('receipt capture strips unrelated outputs and browser logs rather than retaining secrets', () => {
  const control = fixture();
  const candidate = control.receipts.find((receipt) => receipt.family === 'dashboard');
  const steps = { ...candidate.steps, other: { outputs: { sensitive: 'must-not-retain' } } };
  steps.checkout.outputs.unrelated = 'must-not-retain';
  const reports = structuredClone(candidate.browser_reports);
  reports.browser.config.metadata = { private: 'must-not-retain' };
  reports.browser.suites[0].specs[0].tests[0].results[0].stdout = [{ text: 'must-not-retain' }];
  const before = structuredClone({ steps, reports });
  const receipt = captureReceipt(control.plan, 'dashboard', 'dashboard', steps, source.tested_sha, reports, source);
  assert.equal(JSON.stringify(receipt).includes('must-not-retain'), false);
  assert.deepEqual({ steps, reports }, before);
  assert.throws(() => captureReceipt(control.plan, 'unknown', 'dashboard', steps, source.tested_sha, reports, source));
  assert.throws(() => captureReceipt(control.plan, 'dashboard', 'dashboard', steps, 'd'.repeat(40), reports, source));
  assert.throws(() => captureReceipt(control.plan, 'dashboard', 'dashboard', steps, source.tested_sha, reports, { ...source, workflow: 'Independent observation' }), /Source mismatch: workflow/);
  const retryReceipt = captureReceipt(control.plan, 'dashboard', 'dashboard', steps, source.tested_sha, reports,
    { ...source, run_attempt: '2' });
  assert.equal(retryReceipt.source.run_attempt, '2');
  assert.equal(retryReceipt.artifact_name, receiptArtifactName({ ...source, run_attempt: '2' }, 'dashboard', 'dashboard'));
  delete steps.tests;
  assert.throws(() => captureReceipt(control.plan, 'dashboard', 'dashboard', steps, source.tested_sha, reports, source));
  steps.tests = { outcome: 'skipped', conclusion: 'skipped' };
  let reportAccessed = false;
  const unavailableReports = new Proxy({}, {
    get() {
      reportAccessed = true;
      throw new Error('browser reports must not be read after a required step failed');
    },
  });
  assert.throws(
    () => captureReceipt(control.plan, 'dashboard', 'dashboard', steps, source.tested_sha, unavailableReports, source),
    /Required step tests did not succeed/,
  );
  assert.equal(reportAccessed, false, 'receipt step outcomes must fail before report access');

  const windows = control.receipts.find((receipt) => receipt.family === 'go' && receipt.unit === 'windows');
  const windowsSteps = structuredClone(windows.steps);
  assert.equal(captureReceipt(control.plan, 'go', 'windows', windowsSteps, source.tested_sha, undefined, source)
    .steps.shell_controls.outcome, 'success');
  delete windowsSteps.shell_controls;
  assert.throws(() => captureReceipt(control.plan, 'go', 'windows', windowsSteps, source.tested_sha, undefined, source),
    /Missing command shell_controls/);
  windowsSteps.shell_controls = { outcome: 'skipped', conclusion: 'skipped' };
  assert.throws(() => captureReceipt(control.plan, 'go', 'windows', windowsSteps, source.tested_sha, undefined, source),
    /Required step shell_controls did not succeed/);
});

test('dashboard admission rejects missing, skipped, failed or near-miss release-media smoke evidence', () => {
  const accepted = fixture(['web/e2e/release-media.spec.ts', 'internal/manifestaggregate/evidence_states_test.go']);
  assert.equal(evaluate(accepted.plan, accepted.needs, accepted.receipts, accepted.current_pr).passed, true);
  for (const mutate of [
    (receipt) => { delete receipt.steps.guard; },
    (receipt) => { receipt.steps.guard = { outcome: 'skipped', conclusion: 'skipped' }; },
    (receipt) => { receipt.steps.guard = { outcome: 'failure', conclusion: 'failure' }; },
    (receipt) => { delete receipt.steps['release-media']; },
    (receipt) => { receipt.steps['release_media'] = receipt.steps['release-media']; delete receipt.steps['release-media']; },
    (receipt) => { receipt.steps['release-media'] = { outcome: 'skipped', conclusion: 'skipped' }; },
    (receipt) => { receipt.steps['release-media'] = { outcome: 'failure', conclusion: 'failure' }; },
    (receipt) => { delete receipt.steps.guard; },
    (receipt) => { receipt.steps.guard = { outcome: 'skipped', conclusion: 'skipped' }; },
    (receipt) => { receipt.steps.guard = { outcome: 'failure', conclusion: 'failure' }; },
    (receipt) => { delete receipt.steps.no_launch; },
    (receipt) => { receipt.steps.no_launch = { outcome: 'skipped', conclusion: 'skipped' }; },
    (receipt) => { receipt.steps.no_launch = { outcome: 'failure', conclusion: 'failure' }; },
    (receipt) => { delete receipt.browser_reports.release_media; },
    (receipt) => { receipt.browser_reports.release_media = releaseMediaBrowser(`${releaseMediaTitle} extra`); },
    (receipt) => { receipt.browser_reports.release_media = releaseMediaBrowser(releaseMediaTitle, 'passed', 'release-media-near-miss.spec.ts'); },
    (receipt) => { receipt.browser_reports.release_media = releaseMediaBrowser(releaseMediaTitle, 'skipped'); },
  ]) {
    const control = structuredClone(accepted);
    const receipt = control.receipts.find((candidate) => candidate.family === 'dashboard');
    mutate(receipt);
    assert.equal(evaluate(control.plan, control.needs, control.receipts, control.current_pr).passed, false);
  }
  const control = fixture(['internal/manifestaggregate/evidence_states_test.go']);
  const receipt = control.receipts.find((candidate) => candidate.family === 'dashboard');
  const reports = structuredClone(receipt.browser_reports);
  delete reports.release_media;
  assert.throws(() => captureReceipt(control.plan, 'dashboard', 'dashboard', receipt.steps, source.tested_sha, reports, source));
});

test('browser discovery rejects empty, retried, failed, near-miss and unexpected skip evidence', () => {
  const producer = browser(producerTitle, 'passed', 'assurance.spec.ts');
  assert.equal(fs.readFileSync(path.resolve(__dirname, '../../web/e2e/assurance.spec.ts'), 'utf8').includes(`test("${producerTitle}",`), true);
  assert.deepEqual(verifyBrowser(producer, 'assurance'), { passed: 1, skipped: 0 });
  assert.throws(() => verifyBrowser({ ...browser(), suites: [], stats: { expected: 0, skipped: 0, unexpected: 0, flaky: 0 } }, 'dashboard'), /Empty browser selection/);
  assert.throws(() => verifyBrowser(browser(`${producerTitle} extra`, 'passed', 'assurance.spec.ts'), 'assurance'));
  assert.throws(() => verifyBrowser(browser(producerTitle, 'passed', 'other/assurance.spec.ts'), 'assurance'));
  for (const status of ['failed', 'skipped', 'interrupted', 'timedOut']) assert.throws(() => verifyBrowser(browser('ordinary', status), 'dashboard'));
  assert.deepEqual(verifyBrowser(releaseMediaBrowser(), 'dashboard', 'release_media'), { passed: 1, skipped: 0 });
  assert.throws(() => verifyBrowser(releaseMediaBrowser(`${releaseMediaTitle} extra`), 'dashboard', 'release_media'));
  assert.throws(() => verifyBrowser(browser(releaseMediaTitle, 'passed', 'release-media-near-miss.spec.ts'), 'dashboard', 'release_media'));
  assert.throws(() => verifyBrowser(releaseMediaBrowser(releaseMediaTitle, 'skipped'), 'dashboard', 'release_media'));
  const retried = browser();
  retried.suites[0].specs[0].tests[0].results.push({ status: 'passed' });
  assert.throws(() => verifyBrowser(retried, 'dashboard'));
  const ordinary = browser();
  ordinary.suites[0].specs.push(...browser(producerTitle, 'skipped', 'assurance.spec.ts').suites[0].specs);
  ordinary.stats.skipped = 1;
  assert.deepEqual(verifyBrowser(ordinary, 'dashboard'), { passed: 1, skipped: 1 });
  assert.throws(() => verifyBrowser(ordinary, 'assurance'));
  ordinary.suites[0].specs.push(ordinary.suites[0].specs[1]);
  assert.throws(() => verifyBrowser(ordinary, 'dashboard'));
  for (const mutate of [
    (report) => { report.stats.expected = 2; },
    (report) => { report.stats.flaky = 1; },
    (report) => { report.errors = [{ message: 'after-all failure' }]; },
    (report) => { report.suites.push({ specs: null }); },
    (report) => { delete report.stats; },
    (report) => { report.suites[0].specs[0].tests[0].results[0].retry = 1; },
    (report) => { delete report.suites[0].specs[0].tests[0].results[0].retry; },
    (report) => { delete report.config; },
    (report) => { report.config.projects[0].retries = 1; },
    (report) => { report.config.projects[0].retries = false; },
    (report) => { report.config.projects.push({ name: 'chromium', retries: 0 }); },
  ]) {
    const malformed = browser();
    mutate(malformed);
    assert.throws(() => verifyBrowser(malformed, 'dashboard'));
  }
});

test('production evaluate CLI rejects ambiguous JSON before source admission', (t) => {
  const directory = scratch(t);
  const input = path.join(directory, 'input.json');
  const control = fixture(['AGENTS.md']);
  const invoke = () => spawnSync(process.execPath, [cli, 'evaluate', input], { encoding: 'utf8' });
  for (const bytes of [
    Buffer.from(JSON.stringify(control).replace('"schema":1', '"schema":1,"schema":1')),
    Buffer.from(JSON.stringify(control).replace('"pr":900', '"pr":900.000000000000000001')),
    Buffer.concat([Buffer.from('{"plan":"'), Buffer.from([0xff]), Buffer.from('"}')]),
  ]) {
    fs.writeFileSync(input, bytes);
    const result = invoke();
    assert.equal(result.status, 1);
    assert.equal(result.stdout, '');
    assert.match(result.stderr, /PR completeness:/);
  }
});

test('production Git discovery covers renamed/deleted inputs and stacked bases; missing source fails closed', (t) => {
  const directory = scratch(t);
  const git = (...args) => execFileSync('git', args, { cwd: directory, encoding: 'utf8' }).trim();
  git('init', '-q');
  git('config', 'core.autocrlf', 'false');
  git('config', 'user.name', 'Offline Control');
  git('config', 'user.email', 'offline-control@example.invalid');
  git('config', 'commit.gpgsign', 'false');
  fs.mkdirSync(path.join(directory, 'internal/webapi'), { recursive: true });
  fs.writeFileSync(path.join(directory, 'internal/webapi/handlers.go'), 'old API input\n');
  fs.mkdirSync(path.join(directory, 'internal/schemaloader'), { recursive: true });
  const helperPath = 'internal/schemaloader/runtime-input.go';
  fs.writeFileSync(path.join(directory, helperPath), 'baseline helper input\n');
  fs.writeFileSync(path.join(directory, 'baseline'), 'base\n');
  git('add', '.');
  git('commit', '-qm', 'control base');
  const initialMain = git('rev-parse', 'HEAD');
  const branch = 'feature/stack-parent';
  git('checkout', '-qb', branch);
  fs.writeFileSync(path.join(directory, 'parent-only'), 'must not enter child changed-path scope\n');
  git('add', '.');
  git('commit', '-qm', 'control stacked parent');
  const base = git('rev-parse', 'HEAD');
  assert.notEqual(base, initialMain);
  git('checkout', '-qb', 'feature/stack-child');
  fs.renameSync(path.join(directory, 'internal/webapi/handlers.go'), path.join(directory, 'renamed-input'));
  fs.writeFileSync(path.join(directory, helperPath), 'changed helper input\n');
  const literalPath = process.platform === 'win32' ? 'portable-input' : 'a\nnewline-input';
  fs.writeFileSync(path.join(directory, literalPath), 'name control\n');
  git('add', '.');
  git('commit', '-qm', 'control head');
  const head = git('rev-parse', 'HEAD');
  git('checkout', '-q', branch);
  git('merge', '--no-ff', '-qm', 'control tested merge', head);
  const tested = git('rev-parse', 'HEAD');
  const eventPath = path.join(directory, 'event.json');
  const event = { action: 'synchronize', number: 900, pull_request: { head: { sha: head }, base: { sha: base, ref: 'feature/stack-parent' } } };
  fs.writeFileSync(eventPath, JSON.stringify(event));
  const env = {
    ...process.env, GITHUB_EVENT_PATH: eventPath, GITHUB_REPOSITORY: 'microsoft/waza',
    GITHUB_EVENT_NAME: 'pull_request', GITHUB_WORKFLOW: 'Go Build and Test', GITHUB_SHA: tested, GITHUB_RUN_ID: '123', GITHUB_RUN_ATTEMPT: '1',
  };
  const invoke = () => spawnSync(process.execPath, [cli, 'plan'], { cwd: directory, env, encoding: 'utf8' });
  const good = invoke();
  assert.equal(good.status, 0, good.stderr);
  const plan = JSON.parse(good.stdout);
  assert.deepEqual(plan.paths, [literalPath, helperPath, 'internal/webapi/handlers.go', 'renamed-input'].sort());
  assert.equal(plan.applicable.dashboard, true);
  assert.equal(plan.applicable.runtime, true);
  assert.equal(createPlan(plan.source, plan.paths.filter((file) => file !== helperPath)).applicable.runtime, false,
    'the changed transitive helper must actually cause runtime selection');
  assert.equal(plan.source.base_ref, 'feature/stack-parent');
  assert.equal(plan.paths.includes('parent-only'), false);
  for (const [name, status] of [['CI:Full-Suite', 0], ['documentation', 1]]) {
    fs.writeFileSync(eventPath, JSON.stringify({ ...event, action: 'labeled', label: { name } }));
    const labeled = invoke();
    assert.equal(labeled.status, status, labeled.stderr);
    if (status === 0) assert.deepEqual(JSON.parse(labeled.stdout), { ...plan, source: { ...plan.source, action: 'labeled' } });
    else assert.match(labeled.stderr, /Metadata-only edit is not PR validation/);
  }
  fs.writeFileSync(eventPath, JSON.stringify(event));
  const planPath = path.join(directory, 'plan.json');
  const stepsPath = path.join(directory, 'steps.json');
  const evaluationPath = path.join(directory, 'evaluation.json');
  const evaluation = fixture(plan.paths, plan.source);
  fs.writeFileSync(evaluationPath, JSON.stringify(evaluation));
  const evaluateCLI = (extra = {}) => spawnSync(process.execPath, [cli, 'evaluate', evaluationPath], {
    cwd: directory, env: { ...env, ...extra }, encoding: 'utf8',
  });
  const evaluated = evaluateCLI();
  assert.equal(evaluated.status, 0, evaluated.stderr);
  assert.equal(JSON.parse(evaluated.stdout).passed, true);
  const retryEvaluation = evaluateCLI({ GITHUB_RUN_ATTEMPT: '2' });
  assert.equal(retryEvaluation.status, 0, retryEvaluation.stderr);
  assert.equal(JSON.parse(retryEvaluation.stdout).passed, true, 'same-source receipts from the prior attempt remain admissible');
  const reorderedEvaluation = structuredClone(evaluation);
  reorderedEvaluation.plan.paths.reverse();
  fs.writeFileSync(evaluationPath, JSON.stringify(reorderedEvaluation));
  const reorderedResult = evaluateCLI();
  assert.equal(reorderedResult.status, 0, reorderedResult.stderr);
  assert.equal(JSON.parse(reorderedResult.stdout).passed, true);
  fs.writeFileSync(evaluationPath, JSON.stringify(evaluation));
  for (const extra of [
    { GITHUB_EVENT_NAME: 'push', GITHUB_RUN_ID: '999', GITHUB_RUN_ATTEMPT: '2', GITHUB_SHA: head },
    { GITHUB_EVENT_NAME: 'push' }, { GITHUB_WORKFLOW: 'Unrelated workflow' },
    { GITHUB_RUN_ID: '999' }, { GITHUB_SHA: head },
    { GITHUB_REPOSITORY: 'unrelated/repository' },
    { GITHUB_EVENT_PATH: path.join(directory, 'missing-event.json') },
  ]) {
    const replayed = evaluateCLI(extra);
    assert.equal(replayed.status, 1);
    assert.equal(replayed.stdout, '');
    assert.match(replayed.stderr, /PR completeness:/);
  }
  const omittedEvaluation = fixture(plan.paths.filter((file) => file !== helperPath), plan.source);
  fs.writeFileSync(evaluationPath, JSON.stringify(omittedEvaluation));
  const omittedEvaluationInput = evaluateCLI();
  assert.equal(omittedEvaluationInput.status, 1);
  assert.equal(omittedEvaluationInput.stdout, '');
  assert.match(omittedEvaluationInput.stderr, /Changed-path inventory does not match actual tested merge/);
  for (const mutate of [
    (input) => { delete input.current_pr; },
    (input) => { input.needs.lint.result = 'skipped'; },
  ]) {
    const unavailableInput = structuredClone(evaluation);
    mutate(unavailableInput);
    fs.writeFileSync(evaluationPath, JSON.stringify(unavailableInput));
    const unavailable = evaluateCLI();
    assert.equal(unavailable.status, 1, unavailable.stderr);
    const result = JSON.parse(unavailable.stdout);
    assert.equal(result.passed, false);
    if (!unavailableInput.current_pr) {
      assert.equal(Object.values(result.scopes).every((scope) => scope === 'unavailable'), true);
    }
  }
  fs.writeFileSync(evaluationPath, JSON.stringify(evaluation));
  fs.writeFileSync(planPath, JSON.stringify(plan));
  const outputs = spawnSync(process.execPath, [cli, 'outputs', planPath], { cwd: directory, env, encoding: 'utf8' });
  assert.equal(outputs.status, 0, outputs.stderr);
  assert.deepEqual(JSON.parse(outputs.stdout), planOutputs(plan));
  const retryOutputs = spawnSync(process.execPath, [cli, 'outputs', planPath], {
    cwd: directory, env: { ...env, GITHUB_RUN_ATTEMPT: '2' }, encoding: 'utf8',
  });
  assert.equal(retryOutputs.status, 0, retryOutputs.stderr);
  assert.deepEqual(JSON.parse(retryOutputs.stdout), planOutputs(plan),
    'a failed-job rerun keeps using the immutable plan artifact from the initial attempt');
  const steps = Object.fromEntries(contracts.go.units.lint.map((step) => [step, { outcome: 'success', conclusion: 'success' }]));
  steps.checkout.outputs = { commit: tested };
  fs.writeFileSync(stepsPath, JSON.stringify(steps));
  const capture = (extra = {}) => spawnSync(process.execPath, [cli, 'receipt', planPath, 'go', 'lint', stepsPath], { cwd: directory, env: { ...env, ...extra }, encoding: 'utf8' });
  const checkSteps = () => spawnSync(process.execPath, [cli, 'check-steps', planPath, 'go', 'lint', stepsPath],
    { cwd: directory, env, encoding: 'utf8' });
  assert.deepEqual(JSON.parse(checkSteps().stdout), {
    family: 'go', unit: 'lint', required_steps_succeeded: true,
  });
  const captured = capture();
  assert.equal(captured.status, 0, captured.stderr);
  assert.equal(JSON.parse(captured.stdout).tested_sha, tested);
  const retryCaptured = capture({ GITHUB_RUN_ATTEMPT: '2' });
  assert.equal(retryCaptured.status, 0, retryCaptured.stderr);
  assert.equal(JSON.parse(retryCaptured.stdout).source.run_attempt, '2');
  assert.equal(JSON.parse(retryCaptured.stdout).artifact_name, `pr-completeness-receipt-go-lint-123-2`);
  const select = (family) => spawnSync(process.execPath, [cli, 'select', planPath, family], { cwd: directory, env, encoding: 'utf8' });
  assert.deepEqual(JSON.parse(select('dashboard').stdout), { family: 'dashboard', applicable: true, source: plan.source });
  assert.deepEqual(JSON.parse(select('runtime').stdout), { family: 'runtime', applicable: true, source: plan.source });
  const retrySelection = spawnSync(process.execPath, [cli, 'select', planPath, 'dashboard'], {
    cwd: directory, env: { ...env, GITHUB_RUN_ATTEMPT: '2' }, encoding: 'utf8',
  });
  assert.equal(retrySelection.status, 0, retrySelection.stderr);
  assert.equal(JSON.parse(retrySelection.stdout).source.run_attempt, '2');
  fs.writeFileSync(planPath, JSON.stringify(createPlan(plan.source, plan.paths.filter((file) => file !== helperPath))));
  const omittedHelper = select('runtime');
  assert.equal(omittedHelper.status, 1);
  assert.equal(omittedHelper.stdout, '');
  assert.match(omittedHelper.stderr, /Changed-path inventory does not match actual tested merge/);
  fs.writeFileSync(planPath, JSON.stringify(plan));
  const notApplicable = select('tools');
  assert.equal(notApplicable.status, 0, notApplicable.stderr);
  assert.equal(JSON.parse(notApplicable.stdout).applicable, false);
  const unknown = select('constructor');
  assert.equal(unknown.status, 1);
  assert.equal(unknown.stdout, '');
  const incomplete = createPlan(plan.source, ['renamed-input']);
  assert.equal(incomplete.applicable.dashboard, false, 'omitting the old API path must alter the proposed applicability');
  fs.writeFileSync(planPath, JSON.stringify(incomplete));
  const incompleteOutputs = spawnSync(process.execPath, [cli, 'outputs', planPath], { cwd: directory, env, encoding: 'utf8' });
  for (const rejected of [select('dashboard'), capture(), incompleteOutputs]) {
    assert.equal(rejected.status, 1);
    assert.equal(rejected.stdout, '');
    assert.match(rejected.stderr, /Changed-path inventory does not match actual tested merge/);
  }
  fs.writeFileSync(planPath, JSON.stringify({ ...plan, paths: [...plan.paths].reverse() }));
  assert.equal(select('dashboard').status, 0, 'alternative path ordering must retain complete scope');
  fs.writeFileSync(planPath, JSON.stringify(plan));
  for (const extra of [
    { GITHUB_WORKFLOW: 'Independent observation' }, { GITHUB_WORKFLOW: '' },
    { GITHUB_RUN_ID: '124' },
    { GITHUB_EVENT_NAME: 'workflow_dispatch' }, { GITHUB_SHA: head },
  ]) {
    const wrongSource = capture(extra);
    assert.equal(wrongSource.status, 1);
    assert.equal(wrongSource.stdout, '');
    assert.match(wrongSource.stderr, /(?:Source mismatch:|caller workflow|Not ordinary Waza PR evidence|Checkout does not match triggering merge SHA)/);
  }
  const wrongEvent = structuredClone(event);
  wrongEvent.pull_request.base.sha = initialMain;
  fs.writeFileSync(eventPath, JSON.stringify(wrongEvent));
  const lagging = invoke();
  assert.equal(lagging.status, 0, lagging.stderr);
  const laggingPlan = JSON.parse(lagging.stdout);
  assert.equal(laggingPlan.source.base_sha, initialMain, 'the event base remains the recorded source identity');
  assert.deepEqual(laggingPlan.paths, plan.paths, 'paths must come from the tested base, excluding parent-only history');
  const laggingEvaluation = fixture(laggingPlan.paths, laggingPlan.source);
  for (const [liveBase, passed] of [[base, true], [initialMain, true], [head, false]]) {
    laggingEvaluation.current_pr.base.sha = liveBase;
    fs.writeFileSync(evaluationPath, JSON.stringify(laggingEvaluation));
    const lagResult = evaluateCLI();
    assert.equal(lagResult.status, passed ? 0 : 1, lagResult.stderr);
    assert.equal(JSON.parse(lagResult.stdout).passed, passed, `live base ${liveBase} admission`);
  }
  fs.writeFileSync(evaluationPath, JSON.stringify(evaluation));
  const wrongParents = capture();
  assert.equal(wrongParents.status, 1);
  assert.equal(wrongParents.stdout, '');
  assert.match(wrongParents.stderr, /Source mismatch: base_sha/);
  assert.equal(evaluateCLI().status, 1, 'evaluation must reject a source whose event base differs from the plan');
  wrongEvent.pull_request.base.sha = git('commit-tree', '-p', initialMain, '-m', 'unrelated sibling', `${base}^{tree}`);
  fs.writeFileSync(eventPath, JSON.stringify(wrongEvent));
  const unrelated = invoke();
  assert.equal(unrelated.status, 1);
  assert.equal(unrelated.stdout, '');
  assert.match(unrelated.stderr, /Merge parents do not match event base and head; the tested base does not descend from the event base/);
  wrongEvent.pull_request.base.sha = base;
  wrongEvent.pull_request.head.sha = initialMain;
  fs.writeFileSync(eventPath, JSON.stringify(wrongEvent));
  const wrongHead = invoke();
  assert.equal(wrongHead.status, 1);
  assert.equal(wrongHead.stdout, '');
  assert.match(wrongHead.stderr, /Merge parents do not match event base and head; fetch depth must include both parents/);
  wrongEvent.pull_request.head.sha = head;
  wrongEvent.pull_request.base.sha = base;
  wrongEvent.pull_request.base.ref = 'feature/different-parent';
  fs.writeFileSync(eventPath, JSON.stringify(wrongEvent));
  const wrongRef = capture();
  assert.equal(wrongRef.status, 1);
  assert.equal(wrongRef.stdout, '');
  assert.match(wrongRef.stderr, /Source mismatch: base_ref/);
  assert.equal(evaluateCLI().status, 1, 'evaluation must reject a stale base ref');
  fs.writeFileSync(eventPath, JSON.stringify(event));
  assert.equal(capture().status, 0, 'source-negative controls must retain successful steps');
  steps.lint.outcome = 'skipped';
  fs.writeFileSync(stepsPath, JSON.stringify(steps));
  const rejectedCheck = checkSteps();
  assert.equal(rejectedCheck.status, 1);
  assert.equal(rejectedCheck.stdout, '');
  assert.match(rejectedCheck.stderr, /Required step lint did not succeed.*outcome=skipped/);
  const rejected = capture();
  assert.equal(rejected.status, 1);
  assert.equal(rejected.stdout, '');
  env.GITHUB_SHA = head;
  const mismatch = invoke();
  assert.equal(mismatch.status, 1);
  assert.equal(mismatch.stdout, '');
  env.GITHUB_SHA = tested;
  event.pull_request.base.sha = 'f'.repeat(40);
  fs.writeFileSync(eventPath, JSON.stringify(event));
  assert.equal(invoke().status, 1);
  event.pull_request.base.sha = base;
  event.action = 'edited';
  event.changes = { body: { from: null } };
  fs.writeFileSync(eventPath, JSON.stringify(event));
  const routed = spawnSync(process.execPath, [cli, 'route'], { cwd: directory, env, encoding: 'utf8' });
  assert.equal(routed.status, 0, routed.stderr);
  const route = JSON.parse(routed.stdout);
  assert.equal(route.validation, false);
  assert.notEqual(route.completeness_name, 'PR completeness');
  assert.equal(route.cancel_in_progress, false);
  const metadata = invoke();
  assert.equal(metadata.status, 1);
  assert.match(metadata.stderr, /Metadata-only edit is not PR validation/);
  assert.equal(evaluateCLI().status, 1, 'metadata edits cannot replay ordinary evaluation evidence');
  event.changes = retargetChanges();
  fs.writeFileSync(eventPath, JSON.stringify(event));
  const retarget = invoke();
  assert.equal(retarget.status, 0, retarget.stderr);
  const retargetPlan = JSON.parse(retarget.stdout);
  assert.equal(retargetPlan.source.base_changed, true);
  assert.equal(retargetPlan.source.base_sha, base);
  assert.equal(retargetPlan.source.tested_sha, tested);
  assert.deepEqual(retargetPlan.paths, plan.paths);
  assert.equal(evaluateCLI().status, 1, 'retarget requires freshly bound evaluation input');
  fs.writeFileSync(evaluationPath, JSON.stringify(fixture(retargetPlan.paths, retargetPlan.source)));
  const retargetEvaluation = evaluateCLI();
  assert.equal(retargetEvaluation.status, 0, retargetEvaluation.stderr);
  assert.equal(JSON.parse(retargetEvaluation.stdout).passed, true);
  // The tested merge descends from this new base, as a stale pre-retarget merge would.
  event.pull_request.base.sha = initialMain;
  fs.writeFileSync(eventPath, JSON.stringify(event));
  const staleRetarget = invoke();
  assert.equal(staleRetarget.status, 1);
  assert.equal(staleRetarget.stdout, '');
  assert.match(staleRetarget.stderr, /a retargeted PR must test its new base exactly/);
  event.pull_request.base.sha = base;
  fs.writeFileSync(eventPath, JSON.stringify(event));
  let leafControl = 0;
  const leafCases = consumedLeafInputs.flatMap(([file, family, nearMiss = false]) => [
    [file, family, true], [`${file}-near-miss`, family, nearMiss],
  ]);
  leafCases.push(...siteDirectoryWitnesses.map(([file, directory]) => [file, 'site', true, directory]));
  leafCases.push(['examples-near-miss/README.md', 'site', false]);
  for (const [changedFile, family, applicable, directoryWitness] of leafCases) {
    const operations = directoryWitness || changedFile === 'Makefile' || changedFile === 'web/e2e/runner-negotiation.spec.ts'
      ? ['add', 'delete', 'rename'] : ['add'];
    for (const operation of operations) {
      const suffix = String(++leafControl);
      let leafBase = initialMain;
      if (operation !== 'add') {
        git('checkout', '-qb', `consumer-setup-${suffix}`, initialMain);
        fs.mkdirSync(path.dirname(path.join(directory, changedFile)), { recursive: true });
        fs.writeFileSync(path.join(directory, changedFile), '# original consumer input\n');
        git('add', '-f', '--', changedFile);
        git('commit', '-qm', 'prepare one consumer input');
        leafBase = git('rev-parse', 'HEAD');
        if (directoryWitness) {
          assert.deepEqual(git('ls-tree', '-r', '--name-only', leafBase, '--', directoryWitness).split('\n'), [changedFile],
            'directory control must contain exactly its final tracked leaf');
          assert.equal(fs.statSync(path.join(directory, directoryWitness)).isDirectory(), true);
        }
      }
      git('checkout', '-qb', `consumer-head-${suffix}`, leafBase);
      const renamedFile = `renamed-consumer-${suffix}`;
      if (operation === 'add') {
        fs.mkdirSync(path.dirname(path.join(directory, changedFile)), { recursive: true });
        fs.writeFileSync(path.join(directory, changedFile), '# changed consumer input\n');
        git('add', '-f', '--', changedFile);
      } else if (operation === 'delete') {
        git('rm', '--', changedFile);
      } else {
        git('mv', '--', changedFile, renamedFile);
      }
      git('commit', '-qm', 'change one consumer input');
      const leafHead = git('rev-parse', 'HEAD');
      const leafBaseRef = `consumer-base-${suffix}`;
      git('checkout', '-qb', leafBaseRef, leafBase);
      git('merge', '--no-ff', '-qm', 'test one consumer input', leafHead);
      env.GITHUB_SHA = git('rev-parse', 'HEAD');
      if (directoryWitness && operation !== 'add') {
        const checkout = path.join(directory, `consumer-checkout-${suffix}`);
        git('clone', '--shared', '--quiet', '--no-checkout', directory, checkout);
        git('-C', checkout, 'checkout', '--detach', '-q', env.GITHUB_SHA);
        assert.equal(git('-C', checkout, 'ls-tree', '-r', '--name-only', 'HEAD', '--', directoryWitness), '');
        assert.equal(fs.existsSync(path.join(checkout, directoryWitness)), false,
          'removing the final tracked leaf must remove the consumed directory from a fresh checkout');
      }
      const leafEvent = {
        action: 'synchronize', number: source.pr,
        pull_request: { head: { sha: leafHead }, base: { sha: leafBase, ref: leafBaseRef } },
      };
      fs.writeFileSync(eventPath, JSON.stringify(leafEvent));
      const leafPlan = discoverPlan(leafEvent, env, directory);
      assert.deepEqual(leafPlan.paths, operation === 'rename' ? [changedFile, renamedFile].sort() : [changedFile]);
      assert.equal(leafPlan.applicable[family], applicable, changedFile);
    }
  }
});

test('merge_group sources bind the queued head, base ancestry and queue ref without a PR snapshot', (t) => {
  const directory = scratch(t);
  const git = (...args) => execFileSync('git', args, { cwd: directory, encoding: 'utf8' }).trim();
  git('init', '-q', '-b', 'main');
  git('config', 'core.autocrlf', 'false');
  git('config', 'user.name', 'Offline Control');
  git('config', 'user.email', 'offline-control@example.invalid');
  git('config', 'commit.gpgsign', 'false');
  fs.writeFileSync(path.join(directory, 'README.md'), 'base\n');
  git('add', '.');
  git('commit', '-qm', 'base');
  const base = git('rev-parse', 'HEAD');
  // A two-PR queue group stacks squashed commits on the base; neither is a merge.
  fs.mkdirSync(path.join(directory, 'internal/models'), { recursive: true });
  fs.writeFileSync(path.join(directory, 'internal/models/outcome.go'), 'package models\n');
  git('add', '.');
  git('commit', '-qm', 'first queued PR');
  fs.mkdirSync(path.join(directory, 'web'), { recursive: true });
  fs.writeFileSync(path.join(directory, 'web/app.ts'), 'export {};\n');
  git('add', '.');
  git('commit', '-qm', 'second queued PR');
  const head = git('rev-parse', 'HEAD');
  const queued = (overrides = {}) => ({
    action: 'checks_requested',
    merge_group: { head_sha: head, base_sha: base, base_ref: 'refs/heads/main', head_ref: `refs/heads/gh-readonly-queue/main/pr-1339-${base}`, ...overrides },
  });
  const env = {
    ...process.env, GITHUB_REPOSITORY: 'microsoft/waza', GITHUB_EVENT_NAME: 'merge_group',
    GITHUB_WORKFLOW: 'Go Build and Test', GITHUB_SHA: head, GITHUB_RUN_ID: '321', GITHUB_RUN_ATTEMPT: '1', WAZA_COMPLETENESS_TIER: '',
  };
  const plan = discoverPlan(queued(), env, directory);
  assert.equal(plan.tier, 'full');
  assert.deepEqual(plan.source, {
    repository: 'microsoft/waza', event: 'merge_group', workflow: 'Go Build and Test', action: 'checks_requested', pr: 1339,
    head_sha: head, base_sha: base, base_ref: 'main', tested_sha: head, run_id: '321', run_attempt: '1', base_changed: false,
  });
  assert.deepEqual(plan.paths, ['internal/models/outcome.go', 'web/app.ts']);
  assert.equal(plan.applicable.dashboard, true);
  // Queue checkouts are shallow; discovery deepens only as far as a full group.
  const shallow = path.join(directory, 'shallow');
  execFileSync('git', ['clone', '--quiet', '--depth', '1', `file://${directory.replace(/\\/g, '/')}`, shallow]);
  assert.equal(execFileSync('git', ['rev-parse', '--is-shallow-repository'], { cwd: shallow, encoding: 'utf8' }).trim(), 'true');
  assert.deepEqual(discoverPlan(queued(), env, shallow).paths, plan.paths);
  assert.throws(() => discoverPlan(queued({ base_sha: 'f'.repeat(40) }), env, shallow), /not an ancestor/);
  for (const [overrides, extra, message] of [
    [{ base_sha: 'f'.repeat(40) }, {}, /not an ancestor/],
    [{ head_ref: 'refs/heads/feature/pr-1339' }, {}, /merge queue head or base ref/],
    [{ head_ref: `refs/heads/gh-readonly-queue/release/pr-1339-${base}` }, {}, /merge queue head or base ref/],
    [{ base_ref: 'main' }, {}, /merge queue head or base ref/],
    [{ head_ref: `refs/heads/gh-readonly-queue/main/pr-0-${base}` }, {}, /merge queue head or base ref/],
    [{}, { GITHUB_SHA: base }, /queued head|Checkout/],
    [{}, { WAZA_COMPLETENESS_TIER: 'fast' }, /Only pull requests may use the fast tier/],
    [{}, { GITHUB_REPOSITORY: 'other/repository' }, /Not ordinary Waza PR evidence/],
  ]) {
    assert.throws(() => discoverPlan(queued(overrides), { ...env, ...extra }, directory), message, JSON.stringify([overrides, extra]));
  }
  assert.throws(() => discoverPlan({ ...queued(), action: 'destroyed' }, env, directory), /Unsupported PR action/);
  assert.throws(() => createPlan(plan.source, plan.paths, 'fast'), /Invalid validation tier/);
  const evaluation = fixture(plan.paths, plan.source);
  assert.match(evaluate(evaluation.plan, evaluation.needs, evaluation.receipts, evaluation.current_pr).diagnostics.join('\n'),
    /must not carry a PR snapshot/);
});

test('fast tier requires affected-package and fast-gate receipts, rejects full-tier shards, and tolerates base advance', () => {
  const paths = ['internal/models/outcome.go'];
  const fast = fixture(paths, source, 'fast');
  assert.equal(planTier(fast.plan), 'fast');
  assert.equal(evaluate(fast.plan, fast.needs, fast.receipts, fast.current_pr).passed, true);
  const advanced = structuredClone(fast.current_pr);
  advanced.base.sha = 'f'.repeat(40);
  assert.equal(evaluate(fast.plan, fast.needs, fast.receipts, advanced).passed, true, 'base advance is revalidated by the queue');
  const full = fixture(paths, source, 'full');
  assert.equal(evaluate(full.plan, full.needs, full.receipts, advanced).passed, false, 'the full PR tier keeps strict base binding');
  for (const field of [['ref', 'other'], ['repo', { full_name: 'other/repository' }]]) {
    const moved = structuredClone(fast.current_pr);
    moved.base[field[0]] = field[1];
    assert.equal(evaluate(fast.plan, fast.needs, fast.receipts, moved).passed, false, field[0]);
  }
  const headMoved = structuredClone(fast.current_pr);
  headMoved.head.sha = 'f'.repeat(40);
  assert.equal(evaluate(fast.plan, fast.needs, fast.receipts, headMoved).passed, false);
  for (const unit of ['affected-linux', 'affected-windows', 'linux-fast-gate', 'windows-fast-gate']) {
    const without = fast.receipts.filter((receipt) => receipt.unit !== unit);
    assert.equal(evaluate(fast.plan, fast.needs, without, fast.current_pr).passed, false, unit);
  }
  const needs = structuredClone(fast.needs);
  needs['affected-tests'].result = 'skipped';
  assert.equal(evaluate(fast.plan, needs, fast.receipts, fast.current_pr).passed, false);
  const shard = full.receipts.find((receipt) => receipt.unit === 'native-0');
  assert.equal(evaluate(fast.plan, fast.needs, [...fast.receipts, shard], fast.current_pr).passed, false);
  const legacy = structuredClone(full.plan);
  delete legacy.tier;
  assert.equal(planTier(legacy), 'full');
  assert.equal(evaluate(legacy, full.needs, full.receipts, full.current_pr).passed, true, 'pre-tier plans remain full-suite plans');
  assert.throws(() => planTier({ ...full.plan, tier: 'quick' }), /Invalid validation tier/);
  assert.throws(() => evaluate({ ...full.plan, tier: null }, full.needs, full.receipts, full.current_pr), /Invalid validation tier/);
});
test('shallow PR checkouts deepen a bounded history to prove forward base lag', (t) => {
  const origin = scratch(t);
  const run = (cwd, ...args) => execFileSync('git', args, { cwd, encoding: 'utf8' }).trim();
  run(origin, 'init', '-q');
  for (const [key, value] of [['core.autocrlf', 'false'], ['user.name', 'Offline Control'],
    ['user.email', 'offline-control@example.invalid'], ['commit.gpgsign', 'false'], ['uploadpack.allowAnySHA1InWant', 'true']]) {
    run(origin, 'config', key, value);
  }
  fs.writeFileSync(path.join(origin, 'baseline'), 'base\n');
  run(origin, 'add', '.');
  run(origin, 'commit', '-qm', 'base 0');
  const chain = [run(origin, 'rev-parse', 'HEAD')];
  const tree = run(origin, 'rev-parse', 'HEAD^{tree}');
  for (let index = 1; index <= 257; index += 1) chain.push(run(origin, 'commit-tree', '-p', chain[index - 1], '-m', `base ${index}`, tree));
  run(origin, 'update-ref', 'refs/heads/main', chain[257]);
  run(origin, 'checkout', '-qb', 'feature', chain[0]);
  fs.writeFileSync(path.join(origin, 'feature-input'), 'head\n');
  run(origin, 'add', '.');
  run(origin, 'commit', '-qm', 'head');
  const head = run(origin, 'rev-parse', 'HEAD');
  const tested = run(origin, 'commit-tree', '-p', chain[257], '-p', head, '-m', 'tested merge', `${head}^{tree}`);
  run(origin, 'update-ref', 'refs/pull/1/merge', tested);
  const discover = (eventBase) => {
    const clone = scratch(t);
    run(clone, 'init', '-q');
    run(clone, 'remote', 'add', 'origin', `file://${origin.replace(/\\/g, '/')}`);
    run(clone, 'fetch', '-q', '--no-tags', '--depth=2', 'origin', tested);
    run(clone, 'checkout', '-q', tested);
    assert.equal(run(clone, 'rev-parse', '--is-shallow-repository'), 'true');
    assert.notEqual(spawnSync('git', ['cat-file', '-e', `${eventBase}^{commit}`], { cwd: clone }).status, 0, 'the event base must start unavailable');
    const eventPath = path.join(clone, 'event.json');
    fs.writeFileSync(eventPath, JSON.stringify({ action: 'synchronize', number: 1, pull_request: { head: { sha: head }, base: { sha: eventBase, ref: 'main' } } }));
    return spawnSync(process.execPath, [cli, 'plan'], { cwd: clone, encoding: 'utf8', env: {
      ...process.env, GITHUB_EVENT_PATH: eventPath, GITHUB_REPOSITORY: 'microsoft/waza', GITHUB_EVENT_NAME: 'pull_request',
      GITHUB_WORKFLOW: 'Go Build and Test', GITHUB_SHA: tested, GITHUB_RUN_ID: '123', GITHUB_RUN_ATTEMPT: '1',
    } });
  };
  const withinBound = discover(chain[255]);
  assert.equal(withinBound.status, 0, withinBound.stderr);
  const plan = JSON.parse(withinBound.stdout);
  assert.equal(plan.source.base_sha, chain[255]);
  assert.deepEqual(plan.paths, ['feature-input']);
  const beyondBound = discover(chain[0]);
  assert.equal(beyondBound.status, 1);
  assert.equal(beyondBound.stdout, '');
  assert.match(beyondBound.stderr, /the tested base does not descend from the event base/);
});