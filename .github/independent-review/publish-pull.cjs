'use strict';
const { execFileSync } = require('node:child_process');
const { appendFileSync, lstatSync, readFileSync } = require('node:fs');
const { join } = require('node:path');
const { APP_ID, CHECK_NAME, livePull } = require('./pull-check.cjs');
const { api, authorProof, writer } = require('./snapshot.cjs');
const { artifactId, positiveInt, repo, verifyRun } = require('./run-source.cjs');
const { validatePassingVerdict, validateSource } = require('./verdict-v1.cjs');
async function subject(get, { pr, target, run }) {
  return {
    event: 'pull_request', repository: 'microsoft/waza', pr, target,
    ...await livePull(pr, target, n => get(`${repo}/pulls/${n}`), sha => get(`${repo}/git/commits/${sha}`)),
    run: String(run.id), attempt: String(run.run_attempt),
  };
}
async function planCheck(get, identity, readVerdict) {
  const source = await subject(get, identity);
  validateSource(source);
  const { pr, head, base, target } = source;
  const { id, run_number, run_attempt } = identity.run;
  let conclusion = 'failure', summary = 'No eligible verdict for this review attempt.';
  if (identity.eligible && readVerdict) {
    try {
      const author = await authorProof({ pr, head }, get);
      const verdict = validatePassingVerdict(readVerdict(), source, [author]);
      conclusion = 'success';
      summary = `PR #${pr} reviewed by ${verdict.attempts.at(-1).model} at ${head} on main at ${base}.`;
    } catch (error) {
      console.error(`Independent review evidence rejected: ${JSON.stringify(error.message)}`);
      summary = 'The verdict or current author attestation was rejected. See publisher logs.';
    }
  }
  return {
    name: CHECK_NAME, head_sha: target, status: 'completed', conclusion,
    external_id: JSON.stringify({ v: 1, pr, ref: 'main', base, head, run: id, attempt: run_attempt, sequence: run_number }),
    details_url: `https://github.com/microsoft/waza/actions/runs/${id}/attempts/${run_attempt}`,
    output: { title: `Independent review: ${conclusion}`, summary },
  };
}
async function publish(get, write, identity, check) {
  const pages = await get(`${repo}/commits/${identity.target}/check-runs?check_name=${CHECK_NAME}&app_id=${APP_ID}&filter=all&per_page=100`, '--paginate', '--slurp');
  const checks = pages.flatMap(page => page.check_runs);
  if (checks.length !== pages[0]?.total_count || checks.some(old => !positiveInt(old?.id) ||
    old.app?.id !== APP_ID || old.head_sha !== check.head_sha || old.name !== CHECK_NAME)) throw new Error('Invalid App check listing');
  const receipt = JSON.parse(check.external_id);
  let legacy = false;
  const superseded = checks.some(old => {
    let order;
    try { order = JSON.parse(old.external_id); } catch { order = null; }
    if (order?.v !== 1 || !positiveInt(order.sequence) || !positiveInt(order.attempt)) {
      legacy = true;
      return false;
    }
    return order.sequence > receipt.sequence || (order.sequence === receipt.sequence && order.attempt > receipt.attempt);
  });
  if (superseded) return;
  if (legacy) check = { ...check, conclusion: 'failure', output: { title: 'Legacy review receipt invalidated',
    summary: 'Dispatch again to publish a verdict after replacing the legacy receipt.' } };
  const live = await subject(get, identity);
  const latest = await get(`${repo}/actions/runs/${identity.run.id}`);
  if (live.base !== receipt.base || live.head !== receipt.head || latest.run_attempt !== receipt.attempt ||
    latest.status !== 'completed') throw new Error('Review execution or target changed before publication');
  const { head_sha, ...update } = check;
  const ids = await Promise.all((checks.length ? checks : [null]).map(async previous => {
    const saved = await (previous ? write(`${repo}/check-runs/${previous.id}`, 'PATCH', update) :
      write(`${repo}/check-runs`, 'POST', check));
    if (saved.app?.id !== APP_ID || saved.name !== CHECK_NAME || saved.head_sha !== head_sha ||
      saved.external_id !== check.external_id || saved.status !== check.status || saved.conclusion !== check.conclusion ||
      !positiveInt(saved.id) || (previous && saved.id !== previous.id)) throw new Error('GitHub did not confirm the requested check');
    return saved.id;
  }));
  return ids.at(-1);
}

async function main(mode, env) {
  const { workflow_run: event } = JSON.parse(readFileSync(env.GITHUB_EVENT_PATH, 'utf8'));
  const identity = await verifyRun(api, event.id, event.run_attempt, env.GITHUB_SHA);
  if (identity.eligible && !await writer(identity.run.triggering_actor, api)) {
    console.error('Dispatch operator no longer has write permission.');
    identity.eligible = false;
  }
  if (mode === 'artifact') {
    const id = await artifactId(api, identity);
    if (id) appendFileSync(env.GITHUB_OUTPUT, `id=${id}\n`);
    return;
  }
  const file = join(env.RUNNER_TEMP, 'independent-review-result', 'verdict.json');
  const readVerdict = env.ARTIFACT_OK === 'success' ? () => {
    const stat = lstatSync(file);
    if (!stat.isFile() || stat.size > 64 * 1024) throw new Error('Invalid verdict file');
    return readFileSync(file);
  } : null;
  const check = await planCheck(api, identity, readVerdict);
  if (mode === 'plan') return;
  const write = (route, method, body) => JSON.parse(execFileSync('gh', ['api', '--hostname', 'github.com',
    '--method', method, route, '--input', '-'], { input: JSON.stringify(body), timeout: 30_000,
    env: { ...env, GH_TOKEN: env.CHECK_TOKEN, CHECK_TOKEN: undefined } }));
  const id = await publish(api, write, identity, check);
  console.log(id ? `Published independent review check ${id}.` : 'A newer check already superseded this attempt.');
}

if (require.main === module) main(process.argv[2], process.env).catch(error => { console.error(error.message); process.exitCode = 1; });
module.exports = { planCheck, publish };
