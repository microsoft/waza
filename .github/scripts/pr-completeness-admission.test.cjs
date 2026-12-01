const assert = require('node:assert/strict');
const crypto = require('node:crypto');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const zlib = require('node:zlib');
const { execFileSync, spawnSync } = require('node:child_process');
const test = require('node:test');
const { captureReceipt, contracts, producerTitle } = require('./pr-completeness.cjs');

const root = path.resolve(__dirname, '../..');
const planWorkflow = fs.readFileSync(path.join(root, '.github/workflows/pr-completeness-plan.yml'), 'utf8');
const admissionWorkflow = fs.readFileSync(path.join(root, '.github/workflows/pr-completeness-admission.yml'), 'utf8');
function workflowCommands(planSource, admissionSource) {
  const planCommand = planSource.replace(/\r\n/g, '\n').match(/^        run: (node .+)$/m)?.[1];
  const downloadCommand = admissionSource.replace(/\r\n/g, '\n').match(/^        run: (node .+ download .+)$/m)?.[1];
  const admissionCommand = admissionSource.replace(/\r\n/g, '\n')
    .match(/^        run: \|\n((?:          .+\n)+)/m)?.[1].replace(/^          /gm, '');
  assert.ok(planCommand && downloadCommand && admissionCommand,
    'execute actual production workflow commands, not handwritten substitutes');
  return { planCommand, downloadCommand, admissionCommand };
}
const commands = workflowCommands(planWorkflow, admissionWorkflow);

// Matches the Actions artifact zip shape: one deflated entry with a data descriptor.
function zipReceipt(content, { name = 'receipt.json', entries = 1 } = {}) {
  const data = Buffer.from(content);
  const compressed = zlib.deflateRawSync(data);
  const crc = zlib.crc32(data);
  const fileName = Buffer.from(name);
  const locals = [];
  const centrals = [];
  let offset = 0;
  for (let i = 0; i < entries; i += 1) {
    const local = Buffer.alloc(30);
    local.writeUInt32LE(0x04034b50, 0);
    local.writeUInt16LE(20, 4);
    local.writeUInt16LE(8, 6);
    local.writeUInt16LE(8, 8);
    local.writeUInt16LE(fileName.length, 26);
    const descriptor = Buffer.alloc(16);
    descriptor.writeUInt32LE(0x08074b50, 0);
    descriptor.writeUInt32LE(crc, 4);
    descriptor.writeUInt32LE(compressed.length, 8);
    descriptor.writeUInt32LE(data.length, 12);
    const central = Buffer.alloc(46);
    central.writeUInt32LE(0x02014b50, 0);
    central.writeUInt16LE(20, 4);
    central.writeUInt16LE(20, 6);
    central.writeUInt16LE(8, 8);
    central.writeUInt16LE(8, 10);
    central.writeUInt32LE(crc, 16);
    central.writeUInt32LE(compressed.length, 20);
    central.writeUInt32LE(data.length, 24);
    central.writeUInt16LE(fileName.length, 28);
    central.writeUInt32LE(offset, 42);
    const entry = Buffer.concat([local, fileName, compressed, descriptor]);
    locals.push(entry);
    centrals.push(Buffer.concat([central, fileName]));
    offset += entry.length;
  }
  const directory = Buffer.concat(centrals);
  const end = Buffer.alloc(22);
  end.writeUInt32LE(0x06054b50, 0);
  end.writeUInt16LE(entries, 8);
  end.writeUInt16LE(entries, 10);
  end.writeUInt32LE(directory.length, 12);
  end.writeUInt32LE(offset, 16);
  return Buffer.concat([...locals, directory, end]);
}

function browser(title = 'selected assertion', file = 'feature.spec.ts') {
  return {
    config: { projects: [{ name: 'chromium', retries: 0 }] },
    stats: { expected: 1, skipped: 0, unexpected: 0, flaky: 0 },
    suites: [{ specs: [{ title, file, tests: [{
      projectName: 'chromium', status: 'expected', results: [{ status: 'passed', retry: 0 }],
    }] }] }],
  };
}

function fixture(t, changed = 'AGENTS.md', retarget = false, selectedCommands = commands) {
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
  json('event.json', {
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
import ("fmt"; "os"; "path/filepath"; "regexp"; "strings")
func main() {
  args := os.Args[1:]
  if len(args) != 4 || strings.Join(args[:3], "|") != "api|--hostname|github.com" { os.Exit(91) }
  route := args[3]
  if page := regexp.MustCompile(\`^repos/microsoft/waza/actions/runs/123/artifacts\\?per_page=100&page=([1-9][0-9]*)$\`).FindStringSubmatch(route); page != nil {
    serve(route, filepath.Join(os.Getenv("ADMISSION_ARTIFACT_STORE"), "page-"+page[1]+".json"))
    return
  }
  if id := regexp.MustCompile(\`^repos/microsoft/waza/actions/artifacts/([1-9][0-9]*)/zip$\`).FindStringSubmatch(route); id != nil {
    serve(route, filepath.Join(os.Getenv("ADMISSION_ARTIFACT_STORE"), id[1]+".zip"))
    return
  }
  if route != "repos/microsoft/waza/pulls/900" { os.Exit(91) }
  if err := os.WriteFile(os.Getenv("ADMISSION_API_LOG"), []byte(strings.Join(args, "|")), 0600); err != nil { os.Exit(92) }
  if os.Getenv("ADMISSION_API_FAIL") == "1" { fmt.Fprintln(os.Stderr, "Resource not accessible by integration (HTTP 403)"); os.Exit(1) }
  bytes, err := os.ReadFile(os.Getenv("ADMISSION_API_PR"))
  if err != nil { os.Exit(93) }
  os.Stdout.Write(bytes)
}
func serve(route, file string) {
  log, err := os.OpenFile(os.Getenv("ADMISSION_ARTIFACT_LOG"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0600)
  if err != nil { os.Exit(94) }
  fmt.Fprintln(log, route)
  log.Close()
  bytes, err := os.ReadFile(file)
  if err != nil { fmt.Fprintln(os.Stderr, "gh: Not Found (HTTP 404)"); os.Exit(1) }
  os.Stdout.Write(bytes)
}
`);
  execFileSync('go', ['build', '-o', path.join(directory, 'bin', process.platform === 'win32' ? 'gh.exe' : 'gh'), 'gh.go'], {
    cwd: directory, env: { ...process.env, GOFLAGS: '', GOWORK: 'off' },
  });
  const env = {
    ...process.env,
    PATH: `${path.join(directory, 'bin')}${path.delimiter}${process.env.PATH}`,
    GITHUB_REPOSITORY: 'microsoft/waza', GITHUB_EVENT_NAME: 'pull_request',
    GITHUB_WORKFLOW: 'Go Build and Test', GITHUB_RUN_ID: '123', GITHUB_RUN_ATTEMPT: '2',
    GITHUB_SHA: tested, GITHUB_EVENT_PATH: path.join(directory, 'event.json'),
    GITHUB_OUTPUT: path.join(directory, 'output'), GITHUB_STEP_SUMMARY: path.join(directory, 'summary'),
    RUNNER_TEMP: path.join(directory, 'runner'),
    GH_TOKEN: 'offline-placeholder',
    ADMISSION_API_PR: path.join(directory, 'pr.json'), ADMISSION_API_LOG: path.join(directory, 'api.log'),
  };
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
  const capture = (family, unit, attempt = plan.source.run_attempt) => {
    const commandsForUnit = contracts[family].units[unit];
    const steps = Object.fromEntries(commandsForUnit.map((command) => [command, { outcome: 'success', conclusion: 'success' }]));
    steps.checkout.outputs = { commit: tested };
    const reports = family === 'assurance' ? { browser: browser(producerTitle, 'assurance.spec.ts') } :
      family === 'site' ? { browser: browser(), chat: browser(), chat_unavailable: browser() } :
        family === 'dashboard' ? { browser: browser() } : undefined;
    const source = { ...plan.source, run_attempt: attempt };
    return captureReceipt({ ...plan, source }, family, unit, steps, tested, reports, source);
  };
  for (const [family, contract] of Object.entries(contracts)) {
    if (!plan.applicable[family]) continue;
    for (const dependency of contract.needs) needs[dependency] = { result: 'success' };
    for (const unit of Object.keys(contract.units)) receipts.push(capture(family, unit));
  }
  let invocation = 0;
  let nextArtifact = 1000;
  // Artifacts mirror the Actions REST listing; a missing zip is served as HTTP 404.
  const artifact = (name, content, overrides = {}) => {
    const zip = content === undefined ? undefined : zipReceipt(content);
    return {
      meta: {
        id: nextArtifact++, name, size_in_bytes: zip?.length ?? 0, expired: false,
        digest: `sha256:${crypto.createHash('sha256').update(zip ?? '').digest('hex')}`,
        workflow_run: { id: 123 }, ...overrides,
      },
      zip,
    };
  };
  const admit = (mutate = () => {}, alterFiles = () => {}, alterArtifacts = () => {}) => {
    const input = structuredClone({ plan, needs, receipts, currentPR });
    invocation += 1;
    const prefix = `attempt-${invocation}`;
    fs.mkdirSync(path.join(directory, prefix));
    for (const key of Object.keys(env)) delete env[key];
    Object.assign(env, admissionEnvironment);
    env.RUNNER_TEMP = path.join(directory, prefix);
    env.ADMISSION_ARTIFACT_STORE = path.join(directory, prefix, 'store');
    env.ADMISSION_ARTIFACT_LOG = path.join(directory, prefix, 'artifact-api.log');
    mutate(input, env);
    json(`${prefix}/pr-completeness-plan/plan.json`, input.plan);
    const artifacts = [
      artifact(env.WAZA_COMPLETENESS_PLAN, '{}'),
      ...input.receipts.map((receipt) => artifact(receipt.artifact_name, JSON.stringify(receipt))),
    ];
    alterArtifacts(artifacts, { artifact, capture, input });
    fs.mkdirSync(env.ADMISSION_ARTIFACT_STORE);
    for (const { meta, zip } of artifacts) if (zip) fs.writeFileSync(path.join(env.ADMISSION_ARTIFACT_STORE, `${meta.id}.zip`), zip);
    const total = artifacts.length;
    for (let page = 1; page === 1 || (page - 1) * 100 < total; page += 1) {
      json(`${prefix}/store/page-${page}.json`, {
        total_count: total, artifacts: artifacts.slice((page - 1) * 100, page * 100).map(({ meta }) => meta),
      });
    }
    json('pr.json', input.currentPR);
    env.WAZA_COMPLETENESS_NEEDS = JSON.stringify(input.needs);
    const downloaded = run(selectedCommands.downloadCommand);
    const requests = () => fs.existsSync(env.ADMISSION_ARTIFACT_LOG) ?
      fs.readFileSync(env.ADMISSION_ARTIFACT_LOG, 'utf8').trim().split('\n') : [];
    // A failed download step skips admission and result upload in the workflow.
    if (downloaded.status !== 0) return { ...downloaded, download: downloaded, input, artifacts, requests: requests(), result: undefined };
    alterFiles(input, env);
    const outcome = run(selectedCommands.admissionCommand);
    const resultFile = path.join(env.RUNNER_TEMP, 'pr-completeness-result/result.json');
    return {
      ...outcome, download: downloaded, input, artifacts, requests: requests(),
      result: fs.existsSync(resultFile) ? JSON.parse(fs.readFileSync(resultFile)) : undefined,
    };
  };
  return { directory, plan, outputs, needs, receipts, env, json, run, admit, capture };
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
  assert.deepEqual(result.input.receipts.map(({ unit }) => unit).sort(), Object.keys(contracts.go.units).sort(),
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

test('all-family caller consumes individual native and actual-producer browser receipt controls', (t) => {
  const control = fixture(t, '.github/workflows/changed.yml');
  assert.equal(Object.values(control.plan.applicable).every(Boolean), true);
  const result = control.admit();
  assert.equal(result.status, 0, result.stderr);
  assert.equal(result.result.passed, true);
  assert.equal(Object.values(result.result.scopes).every((scope) => scope === 'validated'), true);
  for (const family of Object.keys(contracts)) {
    assert.equal(result.input.receipts.filter((receipt) => receipt.family === family).length,
      Object.keys(contracts[family].units).length, family);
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
  const missingToken = control.admit(() => {}, (_, env) => { delete env.GH_TOKEN; });
  assert.equal(missingToken.status, 1);
  assert.equal(missingToken.result, undefined);
  assert.match(missingToken.stderr, /Missing admission read token/);
  const missingDownloadToken = control.admit((_, env) => { delete env.GH_TOKEN; });
  assert.equal(missingDownloadToken.status, 1);
  assert.equal(missingDownloadToken.result, undefined);
  assert.match(missingDownloadToken.stderr, /Missing artifact read token/);
  assert.deepEqual(missingDownloadToken.requests, [], 'no artifact request may be made without a token');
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
      if (kind === 'non-receipt') input.receipts[0] = { ...input.receipts[0], kind: 'steps' };
      if (kind === 'extra-plan-file') {
        control.json(`${path.relative(control.directory, env.RUNNER_TEMP)}/pr-completeness-plan/extra.json`, {});
      }
      if (kind === 'null-needs') input.needs = null;
    }, (_, env) => {
      if (kind === 'extra-file') control.json(
        `${path.relative(control.directory, env.RUNNER_TEMP)}/pr-completeness-receipts/extra/steps.json`, {});
    });
    assert.equal(result.download.status, 0, `${kind}: ${result.download.stderr}`);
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

test('download selects only the newest receipt per unit and never fetches superseded artifacts', (t) => {
  const control = fixture(t);
  const stale = [];
  const full = control.admit(() => {}, () => {}, (artifacts, { artifact, capture, input }) => {
    // Full rerun: every attempt-1 receipt blob is inaccessible (HTTP 404), as in run 46543244029.
    for (const receipt of input.receipts) {
      const old = artifact(capture(receipt.family, receipt.unit, '1').artifact_name, undefined);
      stale.push(old.meta);
      artifacts.unshift(old);
    }
  });
  assert.equal(full.download.status, 0, full.download.stderr);
  assert.equal(full.status, 0, full.stderr);
  assert.equal(full.result.passed, true);
  assert.ok(stale.length > 0);
  for (const meta of stale) {
    assert.equal(full.requests.some((route) => route.includes(`/artifacts/${meta.id}/`)), false, meta.name);
    assert.match(full.download.stderr, new RegExp(`Ignoring superseded receipt ${meta.name} \\(artifact ${meta.id}, attempt 1; newest attempt 2\\)`));
  }
  const selection = JSON.parse(full.download.stdout);
  assert.equal(selection.kind, 'waza.pr-completeness-receipt-selection');
  assert.deepEqual(selection.selected.map(({ name, attempt }) => [name, attempt]),
    full.input.receipts.map(({ artifact_name: name }) => [name, 2]).sort());
  for (const { name, id } of selection.selected) {
    assert.match(full.download.stderr, new RegExp(`Selected receipt ${name} \\(artifact ${id}, attempt 2\\)`));
    assert.ok(full.requests.includes(`repos/microsoft/waza/actions/artifacts/${id}/zip`));
  }
  assert.deepEqual(selection.superseded.map(({ id }) => id).sort(), stale.map(({ id }) => id).sort());

  // Partial rerun: only the first unit reran; the others retain valid attempt-1 evidence.
  const partial = control.admit(() => {}, () => {}, (artifacts, { artifact, capture, input }) => {
    artifacts.splice(2);
    for (const receipt of input.receipts.slice(1)) {
      const old = capture(receipt.family, receipt.unit, '1');
      artifacts.push(artifact(old.artifact_name, JSON.stringify(old)));
    }
    const first = capture(input.receipts[0].family, input.receipts[0].unit, '1');
    artifacts.push(artifact(first.artifact_name, JSON.stringify(first)));
  });
  assert.equal(partial.download.status, 0, partial.download.stderr);
  assert.equal(partial.status, 0, partial.stderr);
  assert.equal(partial.result.passed, true);
  const attempts = JSON.parse(partial.download.stdout).selected.map(({ attempt }) => attempt);
  assert.ok(attempts.includes(1) && attempts.includes(2), 'mixed-attempt evidence must be retained');
});

test('download fails closed on inaccessible or invalid newest evidence without falling back', (t) => {
  const control = fixture(t);
  const withOlder = (replaceNewest) => (artifacts, { artifact, capture, input }) => {
    const older = capture(input.receipts[0].family, input.receipts[0].unit, '1');
    const entry = artifact(older.artifact_name, JSON.stringify(older));
    artifacts.push(entry);
    replaceNewest(artifacts[1], { artifact, capture, input });
    return entry;
  };
  let older;
  const missing = control.admit(() => {}, () => {}, (artifacts, helpers) => {
    older = withOlder((newest) => { newest.zip = undefined; })(artifacts, helpers);
  });
  assert.equal(missing.download.status, 1);
  assert.equal(missing.result, undefined);
  assert.match(missing.download.stderr, /HTTP 404/);
  assert.equal(missing.requests.some((route) => route.includes(`/artifacts/${older.meta.id}/`)), false);

  const failed = control.admit(() => {}, () => {}, (artifacts, helpers) => {
    older = withOlder((newest, { artifact, capture, input }) => {
      const bad = capture(input.receipts[0].family, input.receipts[0].unit, '2');
      const step = Object.keys(bad.steps).find((name) => name !== 'checkout');
      bad.steps[step] = { outcome: 'failure', conclusion: 'failure' };
      Object.assign(newest, artifact(bad.artifact_name, JSON.stringify(bad), { id: newest.meta.id }));
    })(artifacts, helpers);
  });
  assert.equal(failed.download.status, 0, failed.download.stderr);
  assert.equal(failed.status, 1);
  assert.equal(failed.result.passed, false);
  assert.equal(failed.requests.some((route) => route.includes(`/artifacts/${older.meta.id}/`)), false);

  const digest = control.admit(() => {}, () => {}, (artifacts) => { artifacts[1].meta.digest = `sha256:${'0'.repeat(64)}`; });
  assert.equal(digest.download.status, 1);
  assert.match(digest.download.stderr, /digest mismatch/);
  assert.equal(digest.result, undefined);

  const absent = control.admit(() => {}, () => {}, (artifacts) => { artifacts.splice(1, 1); });
  assert.equal(absent.download.status, 0, absent.download.stderr);
  assert.equal(absent.status, 1);
  assert.equal(absent.result.passed, false, 'a missing required unit must not be admitted');
});

test('download rejects ambiguous, foreign, future, expired and malformed receipt artifacts', (t) => {
  const control = fixture(t);
  const receiptOf = (artifacts) => artifacts[1];
  const cases = {
    'duplicate-newest': (artifacts) => {
      const { meta, zip } = receiptOf(artifacts);
      artifacts.push({ meta: { ...meta, id: 9999 }, zip });
    },
    'future-attempt': (artifacts, { artifact, capture, input }) => {
      const future = capture(input.receipts[0].family, input.receipts[0].unit, '2');
      artifacts.push(artifact(future.artifact_name.replace(/-2$/, '-3'), JSON.stringify(future)));
    },
    'cross-run-name': (artifacts, { artifact, input }) => {
      artifacts.push(artifact(input.receipts[0].artifact_name.replace(/-123-2$/, '-124-1'), JSON.stringify(input.receipts[0])));
    },
    'cross-run-metadata': (artifacts) => { receiptOf(artifacts).meta.workflow_run = { id: 124 }; },
    expired: (artifacts) => { receiptOf(artifacts).meta.expired = true; },
    'unknown-unit': (artifacts, { artifact }) => {
      artifacts.push(artifact('pr-completeness-receipt-go-unknown-123-2', '{}'));
    },
    'malformed-name': (artifacts, { artifact }) => { artifacts.push(artifact('pr-completeness-receipt-go', '{}')); },
    'multi-entry-zip': (artifacts, { input }) => {
      artifacts[1].zip = zipReceipt(JSON.stringify(input.receipts[0]), { entries: 2 });
    },
    'wrong-entry-zip': (artifacts, { input }) => {
      artifacts[1].zip = zipReceipt(JSON.stringify(input.receipts[0]), { name: 'steps.json' });
    },
    'truncated-zip': (artifacts) => { artifacts[1].zip = artifacts[1].zip.subarray(0, artifacts[1].zip.length - 1); },
  };
  const reasons = {
    'duplicate-newest': /Expected one .+ receipt artifact from newest attempt 2, found 2/,
    'future-attempt': /is from a future attempt/,
    'cross-run-name': /belongs to another run/,
    'cross-run-metadata': /belongs to another run/,
    expired: /is expired/,
    'unknown-unit': /names an unknown unit/,
    'malformed-name': /Malformed receipt artifact name/,
    'multi-entry-zip': /exactly one entry/,
    'wrong-entry-zip': /must contain exactly receipt\.json/,
    'truncated-zip': /lacks a plain end record/,
  };
  for (const [kind, alter] of Object.entries(cases)) {
    const result = control.admit(() => {}, () => {}, (artifacts, helpers) => {
      alter(artifacts, helpers);
      // Keep digests truthful so the archive validation itself is exercised.
      if (kind.endsWith('-zip')) {
        artifacts[1].meta.digest = `sha256:${crypto.createHash('sha256').update(artifacts[1].zip).digest('hex')}`;
      }
    });
    assert.equal(result.download.status, 1, `${kind}: ${result.download.stdout}`);
    assert.match(result.download.stderr, reasons[kind], kind);
    assert.equal(result.result, undefined, kind);
  }
  const occupied = control.admit((_, env) => { fs.mkdirSync(path.join(env.RUNNER_TEMP, 'pr-completeness-receipts')); });
  assert.equal(occupied.download.status, 1, 'an existing receipt root must not be merged into');
  assert.match(occupied.download.stderr, /EEXIST/);
  assert.equal(occupied.result, undefined);
});

test('download paginates the run artifact listing and ignores non-receipt artifacts', (t) => {
  const control = fixture(t);
  const result = control.admit(() => {}, () => {}, (artifacts, { artifact }) => {
    for (let i = 0; i < 150; i += 1) artifacts.unshift(artifact(`unrelated-${i}`, undefined));
  });
  assert.equal(result.download.status, 0, result.download.stderr);
  assert.equal(result.status, 0, result.stderr);
  assert.ok(result.requests.includes('repos/microsoft/waza/actions/runs/123/artifacts?per_page=100&page=2'));
  assert.equal(result.requests.filter((route) => route.endsWith('/zip')).length, result.input.receipts.length);
});