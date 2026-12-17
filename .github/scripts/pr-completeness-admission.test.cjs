const assert = require('node:assert/strict');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const { execFileSync, spawnSync } = require('node:child_process');
const test = require('node:test');
const { captureReceipt, contracts, planTier, producerTitle, releaseMediaFile, releaseMediaTitle, tierContract } = require('./pr-completeness.cjs');

const root = path.resolve(__dirname, '../..');
const planWorkflow = fs.readFileSync(path.join(root, '.github/workflows/pr-completeness-plan.yml'), 'utf8');
const admissionWorkflow = fs.readFileSync(path.join(root, '.github/workflows/pr-completeness-admission.yml'), 'utf8');
function workflowCommands(planSource, admissionSource) {
  const planCommand = planSource.replace(/\r\n/g, '\n').match(/^        run: (node .+)$/m)?.[1];
  const admissionCommand = admissionSource.replace(/\r\n/g, '\n')
    .match(/^        run: \|\n((?:          .+\n)+)/m)?.[1].replace(/^          /gm, '');
  const selectionCommand = admissionSource.replace(/\r\n/g, '\n')
    .match(/^        run: (node .+ select-receipts .+)$/m)?.[1];
  assert.ok(planCommand && admissionCommand && selectionCommand, 'execute actual production workflow commands, not handwritten substitutes');
  return { planCommand, admissionCommand, selectionCommand };
}
const commands = workflowCommands(planWorkflow, admissionWorkflow);

function browser(title = 'selected assertion', file = 'feature.spec.ts') {
  return {
    config: { projects: [{ name: 'chromium', retries: 0 }] },
    stats: { expected: 1, skipped: 0, unexpected: 0, flaky: 0 },
    suites: [{ specs: [{ title, file, tests: [{
      projectName: 'chromium', status: 'expected', results: [{ status: 'passed', retry: 0 }],
    }] }] }],
  };
}

function fixture(t, changed = 'AGENTS.md', retarget = false, selectedCommands = commands, { queued = false, tier = '' } = {}) {
  const directory = fs.mkdtempSync(path.join(os.tmpdir(), 'waza-admission-'));
  t.after(() => fs.rmSync(directory, { recursive: true, force: true }));
  const write = (file, value) => {
    fs.mkdirSync(path.dirname(path.join(directory, file)), { recursive: true });
    fs.writeFileSync(path.join(directory, file), value);
  };
  const json = (file, value) => write(file, JSON.stringify(value));
  const git = (...args) => execFileSync('git', args, { cwd: directory, encoding: 'utf8' }).trim();
  for (const file of ['.github/scripts/pr-completeness.cjs', '.github/scripts/pr-completeness-admission.cjs', 'web/src/lib/strictJson.ts']) {
    write(file, fs.readFileSync(path.join(root, file)));
  }
  write('AGENTS.md', 'unchanged baseline\n');
  git('init', '-q');
  git('config', 'core.autocrlf', 'false');
  git('config', 'user.name', 'Offline admission control');
  git('config', 'user.email', 'offline-admission@example.invalid');
  git('config', 'commit.gpgsign', 'false');
  git('add', '.');
  git('commit', '-qm', 'baseline production sources');
  git('checkout', '-qb', 'feature/stack-parent');
  write('parent-only', 'not in child scope\n');
  git('add', '.');
  git('commit', '-qm', 'stack parent');
  const base = git('rev-parse', 'HEAD');
  git('checkout', '-qb', 'feature/child');
  write(changed, 'changed production input\n');
  git('add', '.');
  git('commit', '-qm', 'child change');
  const head = git('rev-parse', 'HEAD');
  git('checkout', '-q', 'feature/stack-parent');
  git('merge', '--no-ff', '-qm', 'tested merge', 'feature/child');
  const tested = git('rev-parse', 'HEAD');
  json('event.json', queued ? {
    action: 'checks_requested',
    merge_group: {
      head_sha: tested, base_sha: base, base_ref: 'refs/heads/feature/stack-parent',
      head_ref: `refs/heads/gh-readonly-queue/feature/stack-parent/pr-900-${base}`,
    },
  } : {
    action: retarget ? 'edited' : 'synchronize', number: 900,
    ...(retarget ? { changes: { base: { ref: { from: 'feature/old-parent' }, sha: { from: 'a'.repeat(40) } } } } : {}),
    pull_request: { head: { sha: head }, base: { sha: base, ref: 'feature/stack-parent' } },
  });
  const currentPR = {
    number: 900, state: 'open', head: { sha: head },
    base: { sha: base, ref: 'feature/stack-parent', repo: { full_name: 'microsoft/waza' } },
  };
  json('pr.json', currentPR);
  write('output', '');
  write('summary', '');
  fs.mkdirSync(path.join(directory, 'runner'));
  fs.mkdirSync(path.join(directory, 'bin'));
  write('gh.go', `package main
import ("fmt"; "os"; "strings")
func main() {
  inventory := []string{"api", "--hostname", "github.com", "--paginate", "--slurp", "repos/microsoft/waza/actions/runs/123/artifacts?per_page=100"}
  if strings.Join(os.Args[1:], "|") == strings.Join(inventory, "|") {
    bytes, err := os.ReadFile(os.Getenv("ADMISSION_ARTIFACTS"))
    if err != nil { os.Exit(94) }
    os.Stdout.Write(bytes)
    return
  }
  expected := []string{"api", "--hostname", "github.com", "repos/microsoft/waza/pulls/900"}
  if strings.Join(os.Args[1:], "|") != strings.Join(expected, "|") { os.Exit(91) }
  if err := os.WriteFile(os.Getenv("ADMISSION_API_LOG"), []byte(strings.Join(os.Args[1:], "|")), 0600); err != nil { os.Exit(92) }
  if os.Getenv("ADMISSION_API_FAIL") == "1" { fmt.Fprintln(os.Stderr, "Resource not accessible by integration (HTTP 403)"); os.Exit(1) }
  bytes, err := os.ReadFile(os.Getenv("ADMISSION_API_PR"))
  if err != nil { os.Exit(93) }
  os.Stdout.Write(bytes)
}
`);
  execFileSync('go', ['build', '-o', path.join(directory, 'bin', process.platform === 'win32' ? 'gh.exe' : 'gh'), 'gh.go'], {
    cwd: directory, env: { ...process.env, GOFLAGS: '', GOWORK: 'off' },
  });
  const env = {
    ...process.env,
    PATH: `${path.join(directory, 'bin')}${path.delimiter}${process.env.PATH}`,
    GITHUB_REPOSITORY: 'microsoft/waza', GITHUB_EVENT_NAME: queued ? 'merge_group' : 'pull_request',
    GITHUB_WORKFLOW: 'Go Build and Test', GITHUB_RUN_ID: '123', GITHUB_RUN_ATTEMPT: '2',
    GITHUB_SHA: tested, GITHUB_EVENT_PATH: path.join(directory, 'event.json'),
    GITHUB_OUTPUT: path.join(directory, 'output'), GITHUB_STEP_SUMMARY: path.join(directory, 'summary'),
    RUNNER_TEMP: path.join(directory, 'runner'),
    GH_TOKEN: 'offline-placeholder',
    ADMISSION_API_PR: path.join(directory, 'pr.json'), ADMISSION_API_LOG: path.join(directory, 'api.log'),
  };
  env.WAZA_COMPLETENESS_TIER = tier;
  if (queued) env.ADMISSION_API_FAIL = '1';
  const run = (command) => spawnSync('bash', ['--noprofile', '--norc', '-e', '-o', 'pipefail', '-c', command], {
    cwd: directory, env, encoding: 'utf8',
  });
  const planned = run(selectedCommands.planCommand);
  assert.equal(planned.status, 0, planned.stderr);
  const plan = JSON.parse(fs.readFileSync(path.join(directory, 'runner/pr-completeness-plan/plan.json')));
  const outputs = JSON.parse(planned.stdout);
  env.WAZA_COMPLETENESS_PLAN = outputs.plan_artifact;
  const admissionEnvironment = { ...env };
  const needs = { 'pr-scope': { result: 'success' } };
  const receipts = [];
  for (const family of Object.keys(contracts)) {
    if (!plan.applicable[family]) continue;
    const contract = tierContract(family, planTier(plan));
    for (const dependency of contract.needs) needs[dependency] = { result: 'success' };
    for (const unit of contract.units) {
      const steps = Object.fromEntries(contracts[family].units[unit].map((command) => [command, { outcome: 'success', conclusion: 'success' }]));
      steps.checkout.outputs = { commit: tested };
      const reports = family === 'assurance' ? { browser: browser(producerTitle, 'assurance.spec.ts') } :
        family === 'site' ? { browser: browser() } :
          family === 'dashboard' ? { browser: browser(), release_media: browser(releaseMediaTitle, releaseMediaFile) } : undefined;
      receipts.push(captureReceipt(plan, family, unit, steps, tested, reports, plan.source));
    }
  }
  let invocation = 0;
  const admit = (mutate = () => {}, alterFiles = () => {}, transport) => {
    const input = structuredClone({ plan, needs, receipts, currentPR });
    invocation += 1;
    const prefix = `attempt-${invocation}`;
    fs.mkdirSync(path.join(directory, prefix));
    for (const key of Object.keys(env)) delete env[key];
    Object.assign(env, admissionEnvironment);
    env.RUNNER_TEMP = path.join(directory, prefix);
    mutate(input, env);
    json(`${prefix}/pr-completeness-plan/plan.json`, input.plan);
    for (const receipt of input.receipts) {
      json(`${prefix}/pr-completeness-receipts/${receipt.artifact_name}/receipt.json`, receipt);
    }
    json('pr.json', input.currentPR);
    env.WAZA_COMPLETENESS_NEEDS = JSON.stringify(input.needs);
    alterFiles(input, env);
    let selection;
    const downloads = [];
    if (transport) {
      const artifacts = input.receipts.map((receipt, index) => ({
        id: index + 1, name: receipt.artifact_name, expired: false, workflow_run: { id: 123 }, receipt,
      }));
      transport(artifacts, input);
      env.ADMISSION_ARTIFACTS = path.join(env.RUNNER_TEMP, 'artifacts.json');
      // Separate pages ensure selection consumes every --paginate --slurp page.
      fs.writeFileSync(env.ADMISSION_ARTIFACTS, JSON.stringify([
        { artifacts: artifacts.slice(0, 1) }, { artifacts: artifacts.slice(1) },
      ]));
      fs.writeFileSync(env.GITHUB_OUTPUT, '');
      selection = run(selectedCommands.selectionCommand);
      if (selection.status !== 0) return { ...selection, input, downloads };
      const selected = JSON.parse(selection.stdout);
      const ids = fs.readFileSync(env.GITHUB_OUTPUT, 'utf8').trim().match(/^artifact_ids=([0-9,]+)$/)?.[1];
      assert.equal(ids, selected.map(({ id }) => id).join(','), 'download consumes the exact workflow output IDs');
      fs.rmSync(path.join(env.RUNNER_TEMP, 'pr-completeness-receipts'), { recursive: true, force: true });
      // Model download-artifact's ID-only, merge-multiple:false extraction boundary.
      // Transfer faults are injected here; real content/source admission runs below.
      for (const id of ids.split(',').map(Number)) {
        const artifact = artifacts.find((artifact) => artifact.id === id);
        assert.ok(artifact, `selected ID ${id} must exist in the REST inventory`);
        downloads.push(id);
        if (artifact.downloadStatus) {
          return { status: 1, stderr: `HTTP ${artifact.downloadStatus}`, input, downloads, selection };
        }
        json(`${prefix}/pr-completeness-receipts/${artifact.name}/receipt.json`, artifact.receipt);
      }
    }
    const outcome = run(selectedCommands.admissionCommand);
    const resultFile = path.join(env.RUNNER_TEMP, 'pr-completeness-result/result.json');
    return { ...outcome, input, downloads, selection, result: fs.existsSync(resultFile) ? JSON.parse(fs.readFileSync(resultFile)) : undefined };
  };
  return { directory, plan, outputs, needs, receipts, env, json, run, admit };
}

test('real plan and admission callers validate a stacked merge and expose legitimate non-applicability', (t) => {
  const control = fixture(t);
  assert.deepEqual(control.plan.paths, ['AGENTS.md']);
  assert.equal(control.plan.source.base_ref, 'feature/stack-parent');
  assert.equal(control.outputs.plan_artifact, 'pr-completeness-plan-123-2');
  assert.equal(fs.existsSync(path.join(control.directory, 'api.log')), false, 'planning must not query the API');
  const output = fs.readFileSync(path.join(control.directory, 'output'), 'utf8');
  assert.match(output, /^go=true$/m);
  assert.match(output, /^dashboard=false$/m);
  const result = control.admit();
  assert.equal(result.status, 0, result.stderr);
  assert.equal(result.result.passed, true);
  assert.deepEqual(result.input.receipts.map(({ unit }) => unit).sort(), [...tierContract('go', 'full').units].sort(),
    'all required Go workflow units must be exercised');
  assert.deepEqual(result.result.scopes, {
    go: 'validated', dashboard: 'not_applicable', site: 'not_applicable', examples: 'not_applicable',
    assurance: 'not_applicable', container: 'not_applicable', tools: 'not_applicable', runtime: 'not_applicable',
  });
  assert.match(fs.readFileSync(path.join(control.directory, 'summary'), 'utf8'), /\| dashboard \| not_applicable \|/);
  assert.equal(fs.readFileSync(path.join(control.directory, 'api.log'), 'utf8'),
    'api|--hostname|github.com|repos/microsoft/waza/pulls/900');
  assert.equal(JSON.stringify(result.result).includes('offline-placeholder'), false);
  assert.equal(fs.readFileSync(path.join(control.directory, 'summary'), 'utf8').includes('offline-placeholder'), false);
  const retarget = fixture(t, 'AGENTS.md', true);
  assert.equal(retarget.plan.source.action, 'edited');
  assert.equal(retarget.plan.source.base_changed, true);
  assert.equal(retarget.admit().status, 0, 'a genuine base-retarget-shaped event must remain alternative-valid');
  const lfPlan = planWorkflow.replace(/\r\n/g, '\n');
  const lfAdmission = admissionWorkflow.replace(/\r\n/g, '\n');
  const crlfPlan = lfPlan.replace(/\n/g, '\r\n');
  const crlfAdmission = lfAdmission.replace(/\n/g, '\r\n');
  assert.notEqual(crlfPlan, lfPlan, 'the CRLF control must change actual production workflow bytes');
  assert.notEqual(crlfAdmission, lfAdmission, 'the admission workflow must also contain CRLF');
  const lfCommands = workflowCommands(lfPlan, lfAdmission);
  const crlfCommands = workflowCommands(crlfPlan, crlfAdmission);
  assert.deepEqual(crlfCommands, lfCommands);
  const crlf = fixture(t, 'AGENTS.md', false, crlfCommands);
  const crlfResult = crlf.admit();
  assert.equal(crlfResult.status, 0, crlfResult.stderr);
  assert.equal(crlfResult.result.scopes.go, 'validated');
});

test('merge-group production callers require full shard evidence without a PR API request', (t) => {
  const control = fixture(t, 'AGENTS.md', false, commands, { queued: true });
  assert.equal(control.plan.source.event, 'merge_group');
  assert.equal(control.plan.tier, 'full');
  const result = control.admit(() => {}, () => {}, () => {});
  assert.equal(result.status, 0, result.stderr);
  assert.equal(result.result.scopes.go, 'validated');
  assert.equal(result.downloads.length, tierContract('go', 'full').units.length);
  const input = JSON.parse(fs.readFileSync(path.join(control.directory, 'attempt-1/pr-completeness-result/input.json')));
  assert.equal(input.current_pr, null);
  const missing = control.admit(() => {}, () => {}, (artifacts) => {
    const index = artifacts.findIndex(({ receipt }) => receipt.family === 'go' && receipt.unit === 'native-0');
    assert.notEqual(index, -1, 'negative control must remove an actual required shard');
    artifacts.splice(index, 1);
  });
  assert.equal(missing.status, 1);
  assert.match(missing.stderr, /Missing required receipt artifact: go\/native-0/);
  assert.equal(fs.existsSync(path.join(control.directory, 'api.log')), false, 'failure must not query the PR API');
});

test('selection skips broken superseded blobs on a full rerun and retains mixed-attempt partial evidence', (t) => {
  const control = fixture(t);
  const older = (artifact, id, downloadStatus) => {
    const receipt = structuredClone(artifact.receipt);
    receipt.source.run_attempt = '1';
    receipt.artifact_name = receipt.artifact_name.replace(/-2$/, '-1');
    return { ...artifact, id, name: receipt.artifact_name, receipt, downloadStatus };
  };
  for (const status of [404, 500]) {
    const result = control.admit(() => {}, () => {}, (artifacts) => {
      artifacts.unshift(older(artifacts[0], 900, status));
    });
    assert.equal(result.status, 0, result.stderr);
    assert.equal(result.result.scopes.go, 'validated');
    assert.equal(result.downloads.includes(900), false, 'broken superseded artifact must never be fetched');
    assert.equal(result.downloads.length, tierContract('go', 'full').units.length);
    for (const id of result.downloads) {
      assert.match(result.selection.stderr, new RegExp(`Selected receipt artifact ID=${id} name=pr-completeness-receipt-go-.+-123-2 attempt=2`));
    }
  }
  const partial = control.admit(() => {}, () => {}, (artifacts) => {
    artifacts[0] = older(artifacts[0], 900);
  });
  assert.equal(partial.status, 0, partial.stderr);
  assert.equal(partial.result.scopes.go, 'validated');
  assert.equal(partial.downloads.includes(900), true);
  assert.match(partial.selection.stderr, /ID=900 name=.+-123-1 attempt=1/);
});

test('tier changes ignore only earlier-attempt receipts unique to the other tier', (t) => {
  const full = fixture(t);
  const fast = fixture(t, 'AGENTS.md', false, commands, { tier: 'fast' });
  for (const [current, previous] of [[fast, full], [full, fast]]) {
    const currentUnits = tierContract('go', planTier(current.plan)).units;
    const obsolete = previous.receipts.find((receipt) => receipt.family === 'go' && !currentUnits.includes(receipt.unit));
    assert.ok(obsolete, 'each tier must have an exclusive receipt unit');
    const addObsolete = (attempt) => (artifacts) => {
      const receipt = structuredClone(obsolete);
      receipt.source = { ...current.plan.source, run_attempt: attempt };
      receipt.tested_sha = receipt.steps.checkout.outputs.commit = receipt.source.tested_sha;
      receipt.artifact_name = receipt.artifact_name.replace(/-2$/, `-${attempt}`);
      artifacts.push({ id: 10000, name: receipt.artifact_name, expired: false, workflow_run: { id: 123 }, receipt });
    };
    const valid = current.admit(() => {}, () => {}, addObsolete('1'));
    assert.equal(valid.status, 0, valid.stderr);
    assert.equal(valid.result.scopes.go, 'validated');
    assert.equal(valid.downloads.includes(10000), false, 'obsolete tier receipt must not be downloaded');
    const invalid = current.admit(() => {}, () => {}, addObsolete('2'));
    assert.equal(invalid.status, 1, 'unexpected receipts from the current attempt must fail');
    assert.ok(invalid.result.diagnostics.includes('Unexpected or inapplicable execution receipt'));
    const rerun = (_input, env) => { env.GITHUB_RUN_ATTEMPT = '3'; };
    const retry = current.admit(rerun, () => {}, addObsolete('2'));
    assert.equal(current.plan.source.run_attempt, '2');
    assert.equal(retry.status, 1, 'retrying admission without a new plan must not hide unexpected receipts');
  }
});

test('producer capture failures reject older valid receipts without forbidding partial reruns', (t) => {
  const fullControl = fixture(t);
  const fastControl = fixture(t, undefined, undefined, undefined, { tier: 'fast' });
  assert.equal(planTier(fullControl.plan), 'full');
  assert.equal(planTier(fastControl.plan), 'fast');
  const environments = new Map([[fullControl, { ...fullControl.env }], [fastControl, { ...fastControl.env }]]);
  const fullUnits = tierContract('go', 'full').units;
  const sources = ['go-ci.yml', 'go-native-shards.yml', 'go-remaining-shards.yml', 'go-windows-shards.yml'];
  const captures = sources.flatMap((file) => {
    const source = fs.readFileSync(path.join(root, '.github/workflows', file), 'utf8').replace(/\r\n/g, '\n');
    return [...source.matchAll(/^      - name: Capture PR completeness receipt\n([\s\S]+?)^      - name: Upload PR completeness receipt\n        if: (.+)$/gm)]
      .map((match) => ({ file, source: match[1], uploadIf: match[2] }));
  });
  assert.equal(captures.length, 10, 'exercise every production Go capture block');
  // The production caller hands every producer job result to admission.
  const goCI = fs.readFileSync(path.join(root, '.github/workflows/go-ci.yml'), 'utf8').replace(/\r\n/g, '\n');
  const caller = goCI.match(/^  completeness:\n    needs: \[([^\]]+)\][\s\S]+?^      dependency_results: (.+)$/m);
  assert.ok(caller, 'go-ci.yml must call admission from its completeness job');
  const callerNeeds = caller[1].split(',').map((name) => name.trim());
  const exercisedTiers = new Set();
  assert.equal(caller[2], '${{ toJSON(needs) }}');
  assert.match(admissionWorkflow.replace(/\r\n/g, '\n'), /^          WAZA_COMPLETENESS_NEEDS: \$\{\{ inputs\.dependency_results \}\}$/m);
  for (const [index, capture] of captures.entries()) {
    const script = capture.source.match(/^        run: \|\n([\s\S]+)$/m)?.[1].replace(/^          /gm, '');
    assert.ok(script, `${capture.file} must execute its actual capture commands`);
    const matrixUnit = "${{ matrix.os == 'windows-latest' && 'windows' || 'linux' }}";
    for (const platform of script.includes(matrixUnit) ? ['linux', 'windows'] : ['linux']) {
      const command = script.replaceAll(matrixUnit, platform).replaceAll('${{ matrix.shard }}', '0');
      assert.equal(command.includes('${{'), false, 'all runner expressions must be resolved');
      const unit = command.match(/"\$receipt_dir\/plan.json" go "([^"]+)"/)?.[1];
      assert.ok(Object.hasOwn(contracts.go.units, unit), `known production receipt unit: ${unit}`);
      const control = fullUnits.includes(unit) ? fullControl : fastControl;
      assert.ok(tierContract('go', planTier(control.plan)).units.includes(unit), `${unit} belongs to its control tier`);
      exercisedTiers.add(planTier(control.plan));
      const environment = environments.get(control);
      const dependency = unit.startsWith('native-') ? 'native-test-shards' :
        unit.startsWith('linux-remaining-') ? 'linux-remaining-shards' :
          /^windows-[0-9]+$/.test(unit) ? 'windows-test-shards' :
          unit.startsWith('affected-') ? 'affected-tests' : unit.endsWith('-fast-gate') ? 'fast-gate' :
            unit === 'linux' ? 'build-and-test' : unit === 'windows' ? 'build-and-test-windows' : unit;
      assert.ok(Object.hasOwn(control.needs, dependency));
      assert.ok(callerNeeds.includes(dependency), `completeness must receive ${dependency}'s result`);
      assert.equal(capture.uploadIf, "always() && steps.receipt.outcome == 'success'", 'a failed capture must not upload');
      const steps = Object.fromEntries(contracts.go.units[unit].map((id) =>
        [id, { outcome: 'success', conclusion: 'success' }]));
      steps.checkout.outputs = { commit: control.plan.source.tested_sha };
      const runCapture = (attempt, invalid = false) => {
        Object.assign(control.env, environment, {
          RUNNER_TEMP: path.join(control.directory, `producer-${index}-${platform}-${attempt}-${invalid}`),
          GITHUB_RUN_ATTEMPT: attempt,
          WAZA_COMPLETENESS_STEPS: invalid ? '{invalid-json' : JSON.stringify(steps),
        });
        fs.mkdirSync(control.env.RUNNER_TEMP);
        const execution = control.run(command);
        const receiptDirectory = fs.readdirSync(control.env.RUNNER_TEMP).find((name) => name.startsWith('pr-completeness-receipt-'));
        const receiptFile = path.join(control.env.RUNNER_TEMP, receiptDirectory, 'receipt.json');
        return { execution, receiptFile };
      };
      const older = runCapture('1');
      assert.equal(older.execution.status, 0, older.execution.stderr);
      const oldReceipt = JSON.parse(fs.readFileSync(older.receiptFile));
      assert.equal(oldReceipt.source.run_attempt, '1');
      assert.equal(oldReceipt.tested_sha, control.plan.source.tested_sha);
      const admit = (result, newer) => control.admit((input) => {
        input.needs[dependency].result = result;
        input.receipts = input.receipts.filter((receipt) => receipt.family !== 'go' || receipt.unit !== unit);
        input.receipts.push(oldReceipt, ...(newer ? [newer] : []));
      }, () => {}, () => {});
      const partial = admit('success');
      assert.equal(partial.status, 0, partial.stderr);
      assert.equal(partial.result.scopes.go, 'validated', 'untouched units retain valid older same-source evidence');
      assert.match(partial.selection.stderr, new RegExp(`go-${unit}-123-1 attempt=1`));
      const failed = runCapture('2', true);
      assert.equal(failed.execution.status, 1, failed.execution.stderr);
      assert.match(failed.execution.stderr, /PR completeness:/, 'failure must come from the real capture interpreter');
      assert.equal(fs.existsSync(failed.receiptFile), false,
        'failed capture must withhold the receipt file');
      // Derive the job result from the real capture exit status using Actions'
      // step semantics: a failed step fails its job unless continue-on-error
      // is set. The upload guard above skips the failed receipt, so admission
      // sees only the older receipt plus this producer result.
      const captureOutcome = failed.execution.status === 0 ? 'success' : 'failure';
      const tolerated = /^        continue-on-error: (?!false$).+$/m.test(capture.source);
      const producerResult = captureOutcome === 'failure' && !tolerated ? 'failure' : 'success';
      assert.equal(producerResult, 'failure', `${capture.file}/${unit} capture failure must fail its producer job`);
      const rejected = admit(producerResult);
      assert.equal(rejected.status, 1, `${capture.file}/${unit} must not hide a failed capture behind an older receipt`);
      assert.equal(rejected.result.passed, false);
      assert.ok(rejected.result.diagnostics.some((message) => message.includes(dependency) && message.includes('failure')));
      const successful = runCapture('2');
      assert.equal(successful.execution.status, 0, successful.execution.stderr);
      const newReceipt = JSON.parse(fs.readFileSync(successful.receiptFile));
      const admitted = admit('success', newReceipt);
      assert.equal(admitted.status, 0, admitted.stderr);
      assert.equal(admitted.result.scopes.go, 'validated');
      assert.match(admitted.selection.stderr, new RegExp(`go-${unit}-123-2 attempt=2`));
      assert.equal(admitted.selection.stderr.includes(`go-${unit}-123-1 attempt=1`), false);
    }
  }
  assert.deepEqual([...exercisedTiers].sort(), ['fast', 'full'], 'exercise producers of both tiers');
});

test('newest selection never falls back after transfer or content failure', (t) => {
  const control = fixture(t);
  for (const failure of ['download', 'content']) {
    const result = control.admit(() => {}, () => {}, (artifacts) => {
      const newest = artifacts[0];
      const receipt = structuredClone(newest.receipt);
      receipt.source.run_attempt = '1';
      receipt.artifact_name = receipt.artifact_name.replace(/-2$/, '-1');
      artifacts.push({ ...newest, id: 900, name: receipt.artifact_name, receipt });
      if (failure === 'download') newest.downloadStatus = 404;
      else newest.receipt.steps.checkout.outcome = 'failure';
    });
    assert.equal(result.status, 1, failure);
    assert.equal(result.downloads.includes(900), false, 'valid older receipt cannot replace failed newest evidence');
    assert.equal(result.downloads.includes(1), true);
    if (failure === 'download') {
      assert.match(result.stderr, /HTTP 404/);
      assert.equal(result.result, undefined);
    } else {
      assert.equal(result.result.passed, false);
      assert.ok(result.result.diagnostics.some((diagnostic) => diagnostic.includes('checkout')));
    }
  }
});

test('selection rejects missing, ambiguous, future, foreign and malformed artifact inventory before download', (t) => {
  const control = fixture(t);
  for (const [label, mutate, diagnostic] of [
    ['missing', (artifacts) => { artifacts.shift(); }, /Missing required receipt artifact/],
    ['duplicate', (artifacts) => { artifacts.push({ ...artifacts[0], id: 900 }); }, /Duplicate newest/],
    ['future', (artifacts) => { artifacts[0].name = artifacts[0].name.replace(/-2$/, '-3'); }, /Future-attempt/],
    ['cross-run-name', (artifacts) => { artifacts[0].name = artifacts[0].name.replace('-123-', '-124-'); }, /Cross-run/],
    ['cross-run-metadata', (artifacts) => { artifacts[0].workflow_run.id = 124; }, /Cross-run/],
    ['malformed', (artifacts) => { artifacts[0].name += '-bad'; }, /Malformed/],
    ['unknown-unit', (artifacts) => { artifacts[0].name = 'pr-completeness-receipt-go-unknown-123-2'; }, /Unknown receipt artifact unit/],
    ['expired-newest', (artifacts) => { artifacts[0].expired = true; }, /Selected receipt artifact expired/],
  ]) {
    const result = control.admit(() => {}, () => {}, mutate);
    assert.equal(result.status, 1, label);
    assert.match(result.stderr, diagnostic, label);
    assert.deepEqual(result.downloads, [], label);
    assert.equal(result.result, undefined, label);
    assert.equal(fs.readFileSync(control.env.GITHUB_OUTPUT, 'utf8'), '', 'failed selection must not publish download IDs');
  }
});

test('all-family caller consumes individual native and actual-producer browser receipt controls', (t) => {
  const control = fixture(t, '.github/workflows/changed.yml');
  assert.equal(Object.values(control.plan.applicable).every(Boolean), true);
  const result = control.admit();
  assert.equal(result.status, 0, result.stderr);
  assert.equal(result.result.passed, true);
  assert.equal(Object.values(result.result.scopes).every((scope) => scope === 'validated'), true);
  for (const family of Object.keys(contracts)) {
    assert.equal(result.input.receipts.filter((receipt) => receipt.family === family).length,
      tierContract(family, 'full').units.length, family);
  }
  const producer = result.input.receipts.find((receipt) => receipt.family === 'assurance');
  assert.equal(producer.browser_reports.browser.suites[0].specs[0].title, producerTitle);
});

test('caller rejects missing, failed, cancelled and skipped dependencies and nested receipt failures', (t) => {
  const control = fixture(t, '.github/workflows/changed.yml');
  for (const dependency of Object.keys(control.needs)) {
    for (const status of ['missing', 'failure', 'cancelled', 'skipped']) {
      const result = control.admit((input) => {
        if (status === 'missing') delete input.needs[dependency];
        else input.needs[dependency].result = status;
      });
      assert.equal(result.status, 1, `${dependency}: ${status}`);
      assert.equal(result.result.passed, false);
      assert.ok(result.result.diagnostics.some((diagnostic) =>
        diagnostic.includes(dependency) || (dependency === 'pr-scope' && diagnostic.includes('Applicability/source'))));
    }
  }
  for (const mutate of [
    (input) => { input.receipts = []; },
    (input) => { input.receipts[0].steps.checkout.outcome = 'skipped'; },
    (input) => { input.receipts[0].source.run_attempt = '1'; },
    (input) => { input.receipts[0].tested_sha = 'f'.repeat(40); },
    (input) => { input.receipts[0].steps.checkout.outputs.commit = 'f'.repeat(40); },
    (input) => {
      input.receipts.find((receipt) => receipt.family === 'assurance')
        .browser_reports.browser.suites[0].specs[0].tests[0].results[0].status = 'skipped';
    },
  ]) {
    const result = control.admit(mutate);
    assert.equal(result.status, 1, result.stdout);
    assert.equal(result.result.passed, false);
    assert.ok(result.result.diagnostics.length > 0);
  }
  assert.equal(control.admit().status, 0, 'a previous rejected invocation must not contaminate the next one');
});

test('caller rejects removed, skipped and failed dashboard guard and no_launch steps', (t) => {
  const control = fixture(t, '.github/workflows/changed.yml');
  for (const step of ['guard', 'no_launch']) {
    for (const status of ['removed', 'skipped', 'failure']) {
      const result = control.admit((input) => {
        const receipt = input.receipts.find((candidate) => candidate.family === 'dashboard');
        if (status === 'removed') delete receipt.steps[step];
        else receipt.steps[step] = { outcome: status, conclusion: status };
      });
      assert.equal(result.status, 1, `${step}: ${status}`);
      assert.equal(result.result.passed, false, `${step}: ${status}`);
      assert.ok(result.result.diagnostics.some((diagnostic) => diagnostic.includes(step)),
        `${step}: ${status} must fail for that required step`);
    }
  }
});

test('caller rechecks API source and rejects denied, stale head/base and closed PR evidence', (t) => {
  const control = fixture(t);
  for (const mutate of [
    (input) => { input.currentPR.head.sha = 'e'.repeat(40); },
    (input) => { input.currentPR.base.sha = 'e'.repeat(40); },
    (input) => { input.currentPR.base.ref = 'main'; },
    (input) => { input.currentPR.state = 'closed'; },
    (input) => { input.currentPR.number = 901; },
  ]) {
    const result = control.admit(mutate);
    assert.equal(result.status, 1);
    assert.equal(Object.values(result.result.scopes).every((scope) => scope === 'unavailable'), true);
    assert.ok(result.result.diagnostics.some((diagnostic) => diagnostic.startsWith('Current PR')));
  }
  const denied = control.admit((_, env) => { env.ADMISSION_API_FAIL = '1'; });
  assert.equal(denied.status, 1);
  assert.equal(denied.result, undefined, 'API failure must not invent a result');
  assert.match(denied.stderr, /Resource not accessible by integration \(HTTP 403\)/);
  assert.match(denied.stderr, /Current PR API evidence is unavailable/);
  const missingToken = control.admit((_, env) => { delete env.GH_TOKEN; });
  assert.equal(missingToken.status, 1);
  assert.equal(missingToken.result, undefined);
  assert.match(missingToken.stderr, /Missing admission read token/);
});

test('caller refuses filtered path plans, foreign attempts and non-validation events', (t) => {
  const control = fixture(t);
  for (const mutate of [
    (input) => { input.plan.paths = []; },
    (input) => { input.plan.source.base_ref = 'main'; },
    (input) => { input.plan.source.run_attempt = '1'; },
    (input, env) => { env.WAZA_COMPLETENESS_PLAN = 'pr-completeness-plan-123-1'; },
    (_, env) => { env.GITHUB_EVENT_NAME = 'push'; },
    (_, env) => { env.GITHUB_SHA = 'e'.repeat(40); },
  ]) {
    const result = control.admit(mutate);
    assert.equal(result.status, 1);
    assert.equal(result.result, undefined);
  }
  const metadata = JSON.parse(fs.readFileSync(control.env.GITHUB_EVENT_PATH));
  metadata.action = 'edited';
  metadata.changes = { body: { from: 'old body' } };
  control.json('event.json', metadata);
  const result = control.admit();
  assert.equal(result.status, 1);
  assert.equal(result.result, undefined);
});

test('downloaded artifact layout and ambiguous JSON cannot bypass admission', (t) => {
  const control = fixture(t);
  for (const kind of ['wrong-name', 'extra-file', 'non-receipt', 'extra-plan-file', 'null-needs']) {
    const result = control.admit((input, env) => {
      if (kind === 'wrong-name') input.receipts[0].artifact_name = 'unrelated-artifact';
      if (kind === 'extra-file') control.json(
        `${path.relative(control.directory, env.RUNNER_TEMP)}/pr-completeness-receipts/extra/steps.json`, {});
      if (kind === 'non-receipt') input.receipts[0] = { ...input.receipts[0], kind: 'steps' };
      if (kind === 'extra-plan-file') {
        control.json(`${path.relative(control.directory, env.RUNNER_TEMP)}/pr-completeness-plan/extra.json`, {});
      }
      if (kind === 'null-needs') input.needs = null;
    });
    assert.equal(result.status, 1, kind);
    if (result.result) assert.equal(result.result.passed, false, kind);
  }
  for (const kind of ['duplicate-plan-key', 'duplicate-receipt-key', 'duplicate-needs-key', 'invalid-utf8', 'artifact-name-disagreement', 'wrong-leaf']) {
    const result = control.admit(() => {}, (input, env) => {
      const planFile = path.join(env.RUNNER_TEMP, 'pr-completeness-plan/plan.json');
      const receiptFile = path.join(env.RUNNER_TEMP, 'pr-completeness-receipts', input.receipts[0].artifact_name, 'receipt.json');
      if (kind === 'duplicate-plan-key') {
        fs.writeFileSync(planFile, fs.readFileSync(planFile, 'utf8').replace('"schema":1', '"schema":1,"schema":1'));
      }
      if (kind === 'duplicate-receipt-key') {
        fs.writeFileSync(receiptFile, fs.readFileSync(receiptFile, 'utf8').replace('"schema":1', '"schema":1,"schema":1'));
      }
      if (kind === 'duplicate-needs-key') {
        env.WAZA_COMPLETENESS_NEEDS = '{"pr-scope":{"result":"failure"},"pr-scope":{"result":"success"}}';
      }
      if (kind === 'invalid-utf8') fs.writeFileSync(receiptFile, Buffer.from([0xff]));
      if (kind === 'artifact-name-disagreement') {
        fs.renameSync(path.dirname(receiptFile), `${path.dirname(receiptFile)}-different-name`);
      }
      if (kind === 'wrong-leaf') fs.renameSync(receiptFile, path.join(path.dirname(receiptFile), 'steps.json'));
    });
    assert.equal(result.status, 1, kind);
    assert.equal(result.result, undefined, kind);
  }
  const preservedPlan = fs.readFileSync(path.join(control.env.RUNNER_TEMP, 'pr-completeness-plan/plan.json'));
  const repeatedPlan = control.run(commands.planCommand);
  assert.equal(repeatedPlan.status, 1, 'existing plan directory cannot be overwritten');
  assert.deepEqual(fs.readFileSync(path.join(control.env.RUNNER_TEMP, 'pr-completeness-plan/plan.json')), preservedPlan);
  const occupied = control.admit(() => {}, (_, env) => {
    fs.mkdirSync(path.join(env.RUNNER_TEMP, 'pr-completeness-result'));
    fs.writeFileSync(path.join(env.RUNNER_TEMP, 'pr-completeness-result/owned-elsewhere'), 'preserve');
  });
  assert.equal(occupied.status, 1);
  assert.equal(occupied.result, undefined);
  assert.equal(fs.readFileSync(path.join(control.env.RUNNER_TEMP, 'pr-completeness-result/owned-elsewhere'), 'utf8'), 'preserve');
  if (process.platform !== 'win32') {
    const linked = control.admit(() => {}, (input, env) => {
      const file = path.join(env.RUNNER_TEMP, 'pr-completeness-receipts', input.receipts[0].artifact_name, 'receipt.json');
      const target = path.join(control.directory, 'linked-receipt.json');
      fs.renameSync(file, target);
      fs.symlinkSync(target, file);
    });
    assert.equal(linked.status, 1);
    assert.equal(linked.result, undefined);
    assert.match(linked.stderr, /Expected regular JSON file/);
  }
});
