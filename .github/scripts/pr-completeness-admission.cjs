const crypto = require('node:crypto');
const fs = require('node:fs');
const path = require('node:path');
const zlib = require('node:zlib');
const { spawnSync } = require('node:child_process');
const { TextDecoder } = require('node:util');
const { parseStrictJSON } = require('../../web/src/lib/strictJson.ts');
const { contracts } = require('./pr-completeness.cjs');

const interpreter = path.join(__dirname, 'pr-completeness.cjs');
const repository = 'microsoft/waza';
const receiptPrefix = 'pr-completeness-receipt-';
const artifactPageSize = 100;
const maxReceiptBytes = 16 * 1024 * 1024;
const decode = (bytes) => parseStrictJSON(new TextDecoder('utf-8', { fatal: true }).decode(bytes));

function requireValue(condition, message) {
  if (!condition) throw new Error(message);
}

function readJSON(file) {
  requireValue(fs.lstatSync(file).isFile(), `Expected regular JSON file: ${path.basename(file)}`);
  return decode(fs.readFileSync(file));
}

function execute(command, args) {
  const result = spawnSync(command, args, { encoding: 'buffer', timeout: 60_000, maxBuffer: 128 * 1024 * 1024 });
  if (result.stderr?.length) process.stderr.write(result.stderr);
  requireValue(!result.error && result.signal === null && Number.isInteger(result.status), 'Evidence command did not complete');
  return result;
}

function invoke(args) {
  const result = execute(process.execPath, [interpreter, ...args]);
  requireValue(result.status === 0, 'PR source/plan admission failed');
  return decode(result.stdout);
}

function writeJSON(file, value) {
  fs.writeFileSync(file, `${JSON.stringify(value)}\n`, { flag: 'wx' });
}

function plan(directory) {
  const value = invoke(['plan']);
  fs.mkdirSync(directory);
  const file = path.join(directory, 'plan.json');
  writeJSON(file, value);
  const outputs = invoke(['outputs', file]);
  requireValue(process.env.GITHUB_OUTPUT, 'Missing workflow output destination');
  fs.appendFileSync(process.env.GITHUB_OUTPUT,
    Object.entries(outputs).map(([name, value]) => `${name}=${value}\n`).join(''));
  return outputs;
}

function record(value) {
  return value !== null && typeof value === 'object' && !Array.isArray(value);
}

function api(route) {
  const result = execute('gh', ['api', '--hostname', 'github.com', route]);
  requireValue(result.status === 0, `GitHub API request failed: ${route}`);
  return result.stdout;
}

function listRunArtifacts(runID) {
  const artifacts = [];
  let total;
  for (let page = 1; ; page += 1) {
    const response = decode(api(`repos/${repository}/actions/runs/${runID}/artifacts?per_page=${artifactPageSize}&page=${page}`));
    requireValue(record(response) && Number.isSafeInteger(response.total_count) && response.total_count >= 0 &&
      Array.isArray(response.artifacts), 'Invalid run artifact listing');
    total ??= response.total_count;
    requireValue(response.total_count === total, 'Run artifact listing changed during pagination');
    artifacts.push(...response.artifacts);
    if (response.artifacts.length < artifactPageSize || artifacts.length >= total) break;
  }
  requireValue(artifacts.length === total, `Run artifact listing returned ${artifacts.length} of ${total} artifacts`);
  requireValue(artifacts.every((artifact) => record(artifact) && Number.isSafeInteger(artifact.id) && artifact.id > 0 &&
    typeof artifact.name === 'string'), 'Invalid run artifact metadata');
  requireValue(new Set(artifacts.map(({ id }) => id)).size === artifacts.length, 'Run artifact listing repeats an artifact');
  return artifacts;
}

// Superseded attempts are never downloaded: their blobs may be inaccessible,
// and the interpreter only admits the newest receipt for each unit.
function selectReceiptArtifacts(artifacts, runID, runAttempt) {
  const units = new Map();
  for (const [family, contract] of Object.entries(contracts)) {
    for (const unit of Object.keys(contract.units)) {
      requireValue(!units.has(`${family}-${unit}`), `Ambiguous receipt unit name ${family}-${unit}`);
      units.set(`${family}-${unit}`, { family, unit });
    }
  }
  const groups = new Map();
  for (const artifact of artifacts) {
    if (!artifact.name.startsWith(receiptPrefix)) continue;
    const match = /^pr-completeness-receipt-(.+)-([1-9][0-9]*)-([1-9][0-9]*)$/.exec(artifact.name);
    requireValue(match, `Malformed receipt artifact name ${artifact.name}`);
    const [, key, nameRun, attempt] = match;
    requireValue(nameRun === runID && record(artifact.workflow_run) && Number.isSafeInteger(artifact.workflow_run.id) &&
      String(artifact.workflow_run.id) === runID, `Receipt artifact ${artifact.name} belongs to another run`);
    requireValue(Number(attempt) <= Number(runAttempt), `Receipt artifact ${artifact.name} is from a future attempt`);
    requireValue(units.has(key), `Receipt artifact ${artifact.name} names an unknown unit`);
    if (!groups.has(key)) groups.set(key, []);
    groups.get(key).push({ artifact, attempt: Number(attempt) });
  }
  const selected = [];
  const superseded = [];
  for (const key of [...groups.keys()].sort()) {
    const candidates = groups.get(key);
    const newest = Math.max(...candidates.map(({ attempt }) => attempt));
    const latest = candidates.filter(({ attempt }) => attempt === newest);
    requireValue(latest.length === 1, `Expected one ${key} receipt artifact from newest attempt ${newest}, found ${latest.length}`);
    const [{ artifact }] = latest;
    requireValue(artifact.expired === false, `Newest receipt artifact ${artifact.name} is expired or has unknown retention`);
    requireValue(typeof artifact.digest === 'string' && /^sha256:[0-9a-f]{64}$/.test(artifact.digest),
      `Newest receipt artifact ${artifact.name} lacks a SHA-256 digest`);
    selected.push({ ...units.get(key), ...latest[0] });
    for (const older of candidates.filter(({ attempt }) => attempt !== newest)) superseded.push({ ...older, newest });
  }
  return { selected, superseded };
}

function extractReceipt(archive) {
  const end = archive.length - 22;
  requireValue(end >= 0 && archive.readUInt32LE(end) === 0x06054b50 && archive.readUInt16LE(end + 20) === 0,
    'Receipt archive lacks a plain end record');
  requireValue(archive.readUInt16LE(end + 4) === 0 && archive.readUInt16LE(end + 6) === 0 &&
    archive.readUInt16LE(end + 8) === 1 && archive.readUInt16LE(end + 10) === 1,
  'Receipt archive must contain exactly one entry');
  const directorySize = archive.readUInt32LE(end + 12);
  const central = archive.readUInt32LE(end + 16);
  requireValue(central + directorySize === end && archive.readUInt32LE(central) === 0x02014b50,
    'Invalid receipt archive directory');
  const flags = archive.readUInt16LE(central + 8);
  const method = archive.readUInt16LE(central + 10);
  const crc = archive.readUInt32LE(central + 16);
  const compressed = archive.readUInt32LE(central + 20);
  const size = archive.readUInt32LE(central + 24);
  const nameLength = archive.readUInt16LE(central + 28);
  const entryName = archive.toString('utf8', central + 46, central + 46 + nameLength);
  const local = archive.readUInt32LE(central + 42);
  requireValue(46 + nameLength + archive.readUInt16LE(central + 30) + archive.readUInt16LE(central + 32) === directorySize &&
    entryName === 'receipt.json', 'Receipt artifact must contain exactly receipt.json');
  requireValue((flags & 1) === 0 && (method === 0 || method === 8) && size <= maxReceiptBytes,
    'Unsupported receipt archive encoding');
  requireValue(local + 30 <= central && archive.readUInt32LE(local) === 0x04034b50 &&
    archive.toString('utf8', local + 30, local + 30 + archive.readUInt16LE(local + 26)) === entryName,
  'Invalid receipt archive entry');
  const start = local + 30 + archive.readUInt16LE(local + 26) + archive.readUInt16LE(local + 28);
  requireValue(start + compressed <= central, 'Truncated receipt archive entry');
  const data = archive.subarray(start, start + compressed);
  const content = method === 8 ? zlib.inflateRawSync(data, { maxOutputLength: maxReceiptBytes }) : data;
  requireValue(content.length === size && zlib.crc32(content) === crc, 'Receipt archive content failed integrity checks');
  return content;
}

function download(directory) {
  const runID = process.env.GITHUB_RUN_ID;
  const runAttempt = process.env.GITHUB_RUN_ATTEMPT;
  requireValue(/^[1-9][0-9]*$/.test(runID ?? '') && /^[1-9][0-9]*$/.test(runAttempt ?? ''),
    'Missing workflow run identity');
  requireValue(typeof process.env.GH_TOKEN === 'string' && process.env.GH_TOKEN.length > 0,
    'Missing artifact read token');
  const { selected, superseded } = selectReceiptArtifacts(listRunArtifacts(runID), runID, runAttempt);
  for (const { artifact, attempt, newest } of superseded) {
    process.stderr.write(`Ignoring superseded receipt ${artifact.name} (artifact ${artifact.id}, attempt ${attempt}; newest attempt ${newest})\n`);
  }
  fs.mkdirSync(directory);
  for (const { artifact, attempt } of selected) {
    process.stderr.write(`Selected receipt ${artifact.name} (artifact ${artifact.id}, attempt ${attempt})\n`);
    const archive = api(`repos/${repository}/actions/artifacts/${artifact.id}/zip`);
    requireValue(`sha256:${crypto.createHash('sha256').update(archive).digest('hex')}` === artifact.digest,
      `Receipt artifact ${artifact.name} digest mismatch`);
    const content = extractReceipt(archive);
    fs.mkdirSync(path.join(directory, artifact.name));
    fs.writeFileSync(path.join(directory, artifact.name, 'receipt.json'), content, { flag: 'wx' });
  }
  const summarize = ({ artifact, attempt }) => ({ name: artifact.name, id: artifact.id, attempt });
  return {
    kind: 'waza.pr-completeness-receipt-selection', run_id: runID, run_attempt: runAttempt,
    selected: selected.map(summarize), superseded: superseded.map(summarize),
  };
}

function receipts(directory) {
  if (!fs.existsSync(directory)) return [];
  requireValue(fs.lstatSync(directory).isDirectory(), 'Receipt download root is not a directory');
  return fs.readdirSync(directory).sort().map((name) => {
    const artifact = path.join(directory, name);
    requireValue(fs.lstatSync(artifact).isDirectory(), 'Receipt artifact is not a directory');
    const files = fs.readdirSync(artifact);
    requireValue(files.length === 1 && files[0] === 'receipt.json', 'Receipt artifact must contain exactly receipt.json');
    const receipt = readJSON(path.join(artifact, 'receipt.json'));
    requireValue(receipt !== null && typeof receipt === 'object' && receipt.artifact_name === name,
      'Downloaded artifact name does not match receipt');
    return receipt;
  });
}

function admit(planDirectory, receiptDirectory, resultDirectory) {
  requireValue(fs.lstatSync(planDirectory).isDirectory(), 'Plan download root is not a directory');
  const files = fs.readdirSync(planDirectory);
  requireValue(files.length === 1 && files[0] === 'plan.json', 'Plan artifact must contain exactly plan.json');
  const planFile = path.join(planDirectory, 'plan.json');
  const outputs = invoke(['outputs', planFile]);
  requireValue(outputs.plan_artifact === process.env.WAZA_COMPLETENESS_PLAN, 'Plan artifact name does not match current run/attempt');
  const value = readJSON(planFile);
  requireValue(typeof process.env.WAZA_COMPLETENESS_NEEDS === 'string', 'Missing caller dependency inventory');
  const needs = parseStrictJSON(process.env.WAZA_COMPLETENESS_NEEDS);
  const inventory = receipts(receiptDirectory);
  fs.mkdirSync(resultDirectory);

  // Read current PR state only after local evidence is assembled, immediately
  // before the interpreter repeats source/path admission and evaluates it.
  requireValue(typeof process.env.GH_TOKEN === 'string' && process.env.GH_TOKEN.length > 0,
    'Missing admission read token');
  const response = execute('gh', ['api', '--hostname', 'github.com', `repos/microsoft/waza/pulls/${value.source.pr}`]);
  requireValue(response.status === 0, 'Current PR API evidence is unavailable');
  const input = { plan: value, needs, receipts: inventory, current_pr: decode(response.stdout) };
  const inputFile = path.join(resultDirectory, 'input.json');
  writeJSON(inputFile, input);
  const evaluation = execute(process.execPath, [interpreter, 'evaluate', inputFile]);
  requireValue(evaluation.status === 0 || evaluation.status === 1, 'Completeness interpreter did not complete normally');
  const result = decode(evaluation.stdout);
  requireValue(result.kind === 'waza.pr-completeness-result' &&
    typeof result.passed === 'boolean' && evaluation.status === (result.passed ? 0 : 1),
  'Completeness result and exit status disagree');
  writeJSON(path.join(resultDirectory, 'result.json'), result);
  if (process.env.GITHUB_STEP_SUMMARY) {
    fs.appendFileSync(process.env.GITHUB_STEP_SUMMARY,
      `## PR completeness: ${result.passed ? 'passed' : 'unavailable'}\n\n` +
      '| Family | Evidence |\n| --- | --- |\n' +
      Object.entries(result.scopes).map(([family, status]) => `| ${family} | ${status} |\n`).join('') +
      `\nDiagnostics: ${result.diagnostics.length}. See the result artifact for details.\n`);
  }
  return result;
}

if (require.main === module) {
  try {
    const args = process.argv.slice(2);
    let result;
    if (args[0] === 'plan' && args.length === 2) result = plan(args[1]);
    else if (args[0] === 'download' && args.length === 2) result = download(args[1]);
    else {
      requireValue(args[0] === 'admit' && args.length === 4,
        'Usage: pr-completeness-admission.cjs plan DIRECTORY | download RECEIPT_DIRECTORY | admit PLAN_DIRECTORY RECEIPT_DIRECTORY RESULT_DIRECTORY');
      result = admit(...args.slice(1));
    }
    process.stdout.write(`${JSON.stringify(result)}\n`);
    if (result.passed === false) process.exitCode = 1;
  } catch (error) {
    process.stderr.write(`PR completeness admission: ${error.message}\n`);
    if (process.env.GITHUB_STEP_SUMMARY) {
      fs.appendFileSync(process.env.GITHUB_STEP_SUMMARY,
        '## PR completeness: unavailable\n\nSource, applicability, artifact transfer, or current PR admission failed. See the failing step; no passing result was produced.\n');
    }
    process.exitCode = 1;
  }
}
