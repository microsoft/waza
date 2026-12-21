'use strict';
const { execFileSync } = require('node:child_process');
const { readFileSync } = require('node:fs');
const { APP_ID, CHECK_NAME } = require('./pull-check.cjs');
const { api } = require('./snapshot.cjs');
const { firstTimestamp, positiveInt, repo, sha } = require('./run-source.cjs');
const queueWorkflow = '.github/workflows/independent-review-queue.yml';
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
  if (current.run_attempt !== attempt || !ref || workflow.path !== queueWorkflow || !positiveInt(workflow.id) ||
    !positiveInt(run.run_number) || !sha(run.head_sha) || run.display_title !== `waza-queue-v1 ${run.head_sha}` ||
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
  if (!await onMain(get, main, newest.receipt.base)) throw new Error(`PR #${pr} was reviewed against a base not on main`);
  // publish-pull PATCHes receipts in place, so the id alone does not identify the reviewed receipt.
  return { id: newest.check.id, external_id: newest.check.external_id };
}
async function onMain(get, main, commit) {
  const compare = await get(`${repo}/compare/${main}...${commit}?per_page=1`);
  return ['behind', 'identical'].includes(compare.status) && compare.base_commit?.sha === main &&
    compare.merge_base_commit?.sha === commit;
}
async function liveMain(get) {
  const main = (await get(`${repo}/git/ref/heads/main`)).object?.sha;
  if (!sha(main)) throw new Error('Invalid main ref');
  return main;
}
// A member merging mid-evaluation closes its PR and fails that plan; main having moved means a fresh plan can
// validate the remaining suffix, but only once every member dropped since the earliest membership read is proven
// merged. Bounded so a busy queue cannot loop indefinitely.
async function planQueue(get, identity) {
  for (let attempt = 1, observed; ; attempt++) {
    const main = await liveMain(get), plan = await planAt(get, identity, main);
    if (observed && plan.check.conclusion === 'success' &&
      !await mergedPrefix(get, observed, plan, (a, b) => a.pr === b.pr && a.head === b.head).catch(() => false)) return observed;
    if (plan.check.conclusion === 'success' || attempt === 3 || await liveMain(get) === main) return plan;
    if (plan.members.length && !observed) observed = plan;
  }
}
async function planAt(get, identity, main) {
  const { run } = identity;
  let members = [], conclusion = 'success', summary;
  try {
    members = await queueMembers(get, identity, main);
    for (const member of members) member.receipt = await memberReceipt(get, member, main);
    summary = `Every member has a passing receipt for its live head: ${members.map(m => `#${m.pr}`).join(', ')}.`;
  } catch (error) {
    conclusion = 'failure';
    summary = error.message;
  }
  const check = {
    name: CHECK_NAME, head_sha: run.head_sha, status: 'completed', conclusion,
    external_id: JSON.stringify({ v: 1, queue: true, base: main, prs: members.map(m => m.pr),
      run: run.id, attempt: run.run_attempt, sequence: run.run_number }),
    details_url: `https://github.com/microsoft/waza/actions/runs/${run.id}/attempts/${run.run_attempt}`,
    output: { title: `Independent review: ${conclusion}`, summary },
  };
  return { check, members };
}
async function unsupersededChecks(get, check) {
  const pages = await get(`${repo}/commits/${check.head_sha}/check-runs?check_name=${CHECK_NAME}&app_id=${APP_ID}&filter=all&per_page=100`,
    '--paginate', '--slurp');
  const checks = pages.flatMap(page => page.check_runs);
  if (checks.length !== pages[0]?.total_count || checks.some(old => !positiveInt(old?.id) || old.app?.id !== APP_ID ||
    old.head_sha !== check.head_sha || old.name !== CHECK_NAME)) throw new Error('Invalid App check listing');
  const order = JSON.parse(check.external_id);
  return checks.some(old => {
    let prior;
    try { prior = JSON.parse(old.external_id); } catch { return false; }
    return prior?.queue === true && (prior.sequence > order.sequence ||
      (prior.sequence === order.sequence && prior.attempt > order.attempt));
  }) ? null : checks;
}
// Earlier groups merging advances main and drops their members from this group's chain. Only that shrink is
// tolerated: the remaining members must match, and everything that left must have merged.
async function mergedPrefix(get, first, again, same) {
  const before = JSON.parse(first.check.external_id), after = JSON.parse(again.check.external_id);
  const left = first.members.length - again.members.length, gone = first.members.slice(0, left);
  if (again.check.conclusion !== 'success' || left < 1 ||
    first.members.slice(left).some((member, i) => !same(member, again.members[i])) ||
    !await onMain(get, after.base, before.base)) return false;
  for (const { pr, head } of gone) {
    const pull = await get(`${repo}/pulls/${pr}`);
    if (pull.number !== pr || pull.state !== 'closed' || pull.merged !== true || pull.head?.sha !== head ||
      pull.base?.ref !== 'main' || !sha(pull.merge_commit_sha) || !await onMain(get, after.base, pull.merge_commit_sha))
      return false;
  }
  return true;
}
async function publishQueueCheck(get, write, identity, first) {
  if (!await unsupersededChecks(get, first.check)) return;
  const again = await planQueue(get, await verifyQueueRun(get, identity.run.id, identity.run.run_attempt));
  let { check } = first;
  if (JSON.stringify(again) !== JSON.stringify(first)) {
    const merged = first.check.conclusion === 'success' && await mergedPrefix(get, first, again,
      (a, b) => JSON.stringify(a) === JSON.stringify(b)).catch(() => false);
    check = merged ? again.check : { ...again.check, conclusion: 'failure',
      output: { title: 'Independent review: failure', summary: 'Queue state changed during publication.' } };
  }
  const checks = await unsupersededChecks(get, check);
  if (!checks) return;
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
  const plan = await planQueue(api, identity);
  console.log(`${plan.check.conclusion}: ${plan.check.output.summary}`);
  if (mode === 'plan') return;
  const write = (route, method, body) => JSON.parse(execFileSync('gh', ['api', '--hostname', 'github.com',
    '--method', method, route, '--input', '-'], { input: JSON.stringify(body), timeout: 30_000,
    env: { ...env, GH_TOKEN: env.CHECK_TOKEN, CHECK_TOKEN: undefined } }));
  const id = await publishQueueCheck(api, write, identity, plan);
  console.log(id ? `Published queue check ${id}.` : 'A newer attempt already superseded this check.');
}
if (require.main === module) main(process.argv[2], process.env).catch(error => { console.error(error.message); process.exitCode = 1; });
module.exports = { memberReceipt, planQueue, publishQueueCheck, queueMembers, verifyQueueRun };
