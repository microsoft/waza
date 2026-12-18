'use strict';
const { execFileSync } = require('node:child_process');
const { readFileSync } = require('node:fs');
const { APP_ID, CHECK_NAME } = require('./pull-check.cjs');
const { api } = require('./snapshot.cjs');
const { firstTimestamp, positiveInt, repo, sha } = require('./run-source.cjs');
const queueWorkflow = '.github/workflows/independent-review-queue.yml';
const producer = '.github/workflows/independent-review-evidence.yml';
const receiptKeys = ['v', 'pr', 'ref', 'base', 'head', 'run', 'attempt', 'sequence'];
const entriesQuery = 'query{repository(owner:"microsoft",name:"waza"){mergeQueue(branch:"main"){entries(first:100){' +
  'pageInfo{hasNextPage} nodes{headCommit{oid} baseCommit{oid} pullRequest{number headRefOid}}}}}}';
async function verifyQueueRun(get, id, attempt) {
  if (!positiveInt(id) || !positiveInt(attempt)) throw new Error('Invalid run identity');
  const path = `${repo}/actions/runs/${id}`;
  const [current, run, workflow] = await Promise.all([
    get(path), get(`${path}/attempts/${attempt}`), get(`${repo}/actions/workflows/${queueWorkflow.split('/').at(-1)}`),
  ]);
  const ref = /^gh-readonly-queue\/main\/pr-([1-9][0-9]*)-([a-f0-9]{40})$/.exec(run.head_branch);
  const refs = run.referenced_workflows;
  if (current.run_attempt !== attempt || !ref || workflow.path !== queueWorkflow || !positiveInt(workflow.id) ||
    !positiveInt(run.run_number) || !sha(run.head_sha) || run.display_title !== `waza-queue-v1 ${run.head_sha}` ||
    !Array.isArray(refs) || refs.length !== 1 || refs[0]?.sha !== run.head_sha ||
    refs[0].ref !== `refs/heads/${run.head_branch}` || refs[0].path !== `microsoft/waza/${producer}@${run.head_sha}` ||
    [current, run].some(item => item.id !== id || item.run_attempt !== attempt || item.workflow_id !== workflow.id ||
      item.path !== queueWorkflow || item.event !== 'merge_group' || item.status !== 'completed' ||
      item.head_branch !== run.head_branch || item.head_sha !== run.head_sha ||
      item.repository?.full_name !== 'microsoft/waza' || !positiveInt(item.repository.id) ||
      item.head_repository?.id !== item.repository.id)) throw new Error('Not a completed merge-group run of the pinned workflow');
  return { run, pr: Number(ref[1]), base: ref[2] };
}
// Membership comes only from live queue entries; commit parents only prove the chain.
async function queueMembers(get, { run, pr, base }, main) {
  const response = await get('graphql', '-f', `query=${entriesQuery}`);
  const entries = response.errors === undefined ? response.data?.repository?.mergeQueue?.entries : undefined;
  if (entries?.pageInfo?.hasNextPage !== false || !Array.isArray(entries.nodes)) throw new Error('Incomplete queue entries');
  const members = [];
  for (let commit = run.head_sha; commit !== main;) {
    const matches = entries.nodes.filter(entry => entry?.headCommit?.oid === commit);
    const entry = matches[0], parent = entry?.baseCommit?.oid, number = entry?.pullRequest?.number;
    if (members.length === entries.nodes.length || matches.length !== 1 || !sha(parent) || !positiveInt(number) ||
      !sha(entry.pullRequest.headRefOid) || members.some(member => member.pr === number) ||
      (!members.length && (number !== pr || parent !== base))) throw new Error('Queue membership is not bound to the group head');
    const squash = await get(`${repo}/git/commits/${commit}`);
    if (squash.sha !== commit || squash.parents?.length !== 1 || squash.parents[0]?.sha !== parent)
      throw new Error('Queue commit chain does not match its entries');
    members.unshift({ pr: number, head: entry.pullRequest.headRefOid });
    commit = parent;
  }
  if (!members.length) throw new Error('Merge group has no members');
  return members;
}
async function memberReceipt(get, { pr, head }, main) {
  const pull = await get(`${repo}/pulls/${pr}`);
  if (pull.number !== pr || pull.state !== 'open' || pull.draft !== false || pull.head?.sha !== head ||
    pull.base?.ref !== 'main' || pull.base.repo?.full_name !== 'microsoft/waza') throw new Error(`PR #${pr} changed after enqueue`);
  const pages = await get(`${repo}/commits/${head}/check-runs?check_name=${CHECK_NAME}&app_id=${APP_ID}&filter=all&per_page=100`,
    '--paginate', '--slurp');
  const checks = pages.flatMap(page => page.check_runs);
  const bound = checks.map(check => {
    let receipt;
    try { receipt = JSON.parse(check?.external_id); } catch { receipt = null; }
    return receipt !== null && typeof receipt === 'object' && Object.keys(receipt).length === receiptKeys.length &&
      receiptKeys.every(key => Object.hasOwn(receipt, key)) && receipt.v === 1 && receipt.pr === pr &&
      receipt.ref === 'main' && receipt.head === head && sha(receipt.base) && receipt.sequence >= firstTimestamp &&
      ['run', 'attempt', 'sequence'].every(key => positiveInt(receipt[key])) && { check, receipt };
  });
  if (!checks.length || checks.length !== pages[0]?.total_count || bound.some(item => !item ||
    item.check.app?.id !== APP_ID || item.check.name !== CHECK_NAME || item.check.head_sha !== head))
    throw new Error(`PR #${pr} has no bound receipt`);
  const order = ({ receipt: r }) => [r.sequence, r.run, r.attempt];
  const newest = bound.reduce((best, item) => {
    const [a, b] = [order(item), order(best)], i = a.findIndex((value, index) => value !== b[index]);
    return i >= 0 && a[i] > b[i] ? item : best;
  });
  if (bound.some(item => item !== newest && order(item).every((value, index) => value === order(newest)[index])) ||
    newest.check.status !== 'completed' || newest.check.conclusion !== 'success') throw new Error(`PR #${pr} has no passing receipt`);
  const { receipt } = newest;
  const compare = await get(`${repo}/compare/${main}...${receipt.base}?per_page=1`);
  if (!['behind', 'identical'].includes(compare.status) || compare.base_commit?.sha !== main ||
    compare.merge_base_commit?.sha !== receipt.base) throw new Error(`PR #${pr} was reviewed against a base not on main`);
}
async function planQueueCheck(get, identity) {
  const main = (await get(`${repo}/git/ref/heads/main`)).object?.sha;
  if (!sha(main)) throw new Error('Invalid main ref');
  const { run } = identity;
  let members = [], conclusion = 'success', summary;
  try {
    members = await queueMembers(get, identity, main);
    for (const member of members) await memberReceipt(get, member, main);
    summary = `Every member has a passing receipt for its live head: ${members.map(m => `#${m.pr}`).join(', ')}.`;
  } catch (error) {
    conclusion = 'failure';
    summary = error.message;
  }
  return {
    name: CHECK_NAME, head_sha: run.head_sha, status: 'completed', conclusion,
    external_id: JSON.stringify({ v: 1, queue: true, base: main, prs: members.map(m => m.pr),
      run: run.id, attempt: run.run_attempt, sequence: run.run_number }),
    details_url: `https://github.com/microsoft/waza/actions/runs/${run.id}/attempts/${run.run_attempt}`,
    output: { title: `Independent review: ${conclusion}`, summary },
  };
}
async function publishQueueCheck(get, write, identity, check) {
  const pages = await get(`${repo}/commits/${check.head_sha}/check-runs?check_name=${CHECK_NAME}&app_id=${APP_ID}&filter=all&per_page=100`,
    '--paginate', '--slurp');
  const checks = pages.flatMap(page => page.check_runs);
  if (checks.length !== pages[0]?.total_count || checks.some(old => !positiveInt(old?.id) || old.app?.id !== APP_ID ||
    old.head_sha !== check.head_sha || old.name !== CHECK_NAME)) throw new Error('Invalid App check listing');
  const order = JSON.parse(check.external_id);
  if (checks.some(old => {
    let prior;
    try { prior = JSON.parse(old.external_id); } catch { return false; }
    return prior?.queue === true && (prior.sequence > order.sequence ||
      (prior.sequence === order.sequence && prior.attempt > order.attempt));
  })) return;
  const again = await planQueueCheck(get, await verifyQueueRun(get, identity.run.id, identity.run.run_attempt));
  if (JSON.stringify(again) !== JSON.stringify(check)) check = { ...again, conclusion: 'failure',
    output: { title: 'Independent review: failure', summary: 'Queue state changed during publication.' } };
  const { head_sha, ...update } = check;
  const ids = await Promise.all((checks.length ? checks : [null]).map(async previous => {
    const saved = await (previous ? write(`${repo}/check-runs/${previous.id}`, 'PATCH', update) :
      write(`${repo}/check-runs`, 'POST', check));
    if (saved.app?.id !== APP_ID || saved.name !== CHECK_NAME || saved.head_sha !== head_sha ||
      saved.external_id !== check.external_id || saved.conclusion !== check.conclusion || !positiveInt(saved.id) ||
      (previous && saved.id !== previous.id)) throw new Error('GitHub did not confirm the requested check');
    return saved.id;
  }));
  return ids.at(-1);
}
async function main(mode, env) {
  const { workflow_run: event } = JSON.parse(readFileSync(env.GITHUB_EVENT_PATH, 'utf8'));
  const identity = await verifyQueueRun(api, event.id, event.run_attempt);
  const check = await planQueueCheck(api, identity);
  console.log(`${check.conclusion}: ${check.output.summary}`);
  if (mode === 'plan') return;
  const write = (route, method, body) => JSON.parse(execFileSync('gh', ['api', '--hostname', 'github.com',
    '--method', method, route, '--input', '-'], { input: JSON.stringify(body), timeout: 30_000,
    env: { ...env, GH_TOKEN: env.CHECK_TOKEN, CHECK_TOKEN: undefined } }));
  const id = await publishQueueCheck(api, write, identity, check);
  console.log(id ? `Published queue check ${id}.` : 'A newer attempt already superseded this check.');
}
if (require.main === module) main(process.argv[2], process.env).catch(error => { console.error(error.message); process.exitCode = 1; });
module.exports = { memberReceipt, planQueueCheck, publishQueueCheck, queueMembers, verifyQueueRun };
