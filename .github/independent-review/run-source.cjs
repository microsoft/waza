'use strict';
const repo = 'repos/microsoft/waza';
const dispatcher = '.github/workflows/independent-review-dispatch.yml';
const producer = '.github/workflows/independent-review-evidence.yml';
const main = 'refs/heads/main';
const sha = value => typeof value === 'string' && value.length === 40 && /^[a-f0-9]+$/.test(value);
const positiveInt = value => Number.isSafeInteger(value) && value > 0;
const firstTimestamp = Date.UTC(2008, 0, 1);
const reviewedPaths = [producer, ...['snapshot', 'review', 'verdict-v1', 'cited-context'].map(name => `.github/independent-review/${name}.cjs`)];
const pinnedPaths = [dispatcher, ...reviewedPaths];
const treeFilter = `{sha,truncated,tree:[.tree[] | select(.path as $p | ${pinnedPaths.map(path => `$p == ${JSON.stringify(path)}`).join(' or ')})]}`;
async function tree(get, commitSha) {
  const commit = await get(`${repo}/git/commits/${commitSha}`);
  if (commit.sha !== commitSha || !sha(commit.tree?.sha)) throw new Error('Invalid review commit');
  const listing = await get(`${repo}/git/trees/${commit.tree.sha}?recursive=1`, '--jq', treeFilter);
  if (listing.sha !== commit.tree.sha || listing.truncated !== false) throw new Error('Incomplete review tree');
  return new Map(listing.tree.map(blob => [blob.path, blob]));
}
async function verifyRun(get, id, attempt, trustedSha) {
  if (!positiveInt(id) || !positiveInt(attempt) || !sha(trustedSha)) throw new Error('Invalid run identity');
  const path = `${repo}/actions/runs/${id}`;
  const [current, run, workflow] = await Promise.all([
    get(path), get(`${path}/attempts/${attempt}`), get(`${repo}/actions/workflows/${dispatcher.split('/').at(-1)}`),
  ]);
  if (current.run_attempt !== attempt) throw new Error('Review attempt is no longer current');
  const name = /^waza-review-v1 ([1-9][0-9]*) ([a-f0-9]{40})$/.exec(run.display_title);
  const sequence = Date.parse(run.run_started_at);
  if (!name || name[0] !== run.display_title || !positiveInt(Number(name[1])) ||
    workflow.path !== dispatcher || !positiveInt(workflow.id) || !(sequence >= firstTimestamp) || !sha(run.head_sha) ||
    [current, run].some(item => item.id !== id || item.run_attempt !== attempt ||
      item.workflow_id !== workflow.id || item.path !== dispatcher || item.status !== 'completed' ||
      item.event !== 'workflow_dispatch' || item.head_branch !== 'main' || item.head_sha !== run.head_sha ||
      item.conclusion !== run.conclusion || item.display_title !== run.display_title ||
      item.repository?.full_name !== 'microsoft/waza' || !positiveInt(item.repository.id) ||
      item.head_repository?.id !== item.repository.id)) throw new Error('Not a completed main dispatch of the pinned workflow');
  const executed = await tree(get, run.head_sha);
  const trusted = run.head_sha === trustedSha ? executed : await tree(get, trustedSha);
  const refs = run.referenced_workflows;
  const reusable = Array.isArray(refs) && refs.length === 1 && refs[0]?.sha === run.head_sha && refs[0].ref === main &&
    refs[0].path === `microsoft/waza/${producer}@${run.head_sha}`;
  const pinned = file => {
    const blob = executed.get(file), pin = trusted.get(file);
    return blob?.type === 'blob' && blob.mode === '100644' && sha(blob.sha) &&
      blob.type === pin?.type && blob.mode === pin.mode && blob.sha === pin.sha;
  };
  return { run, pr: Number(name[1]), head: name[2], sequence,
    eligible: reusable && run.conclusion === 'success' && pinnedPaths.every(pinned) };
}
async function artifactId(get, { run, eligible }) {
  if (!eligible) return;
  const name = `independent-review-v1-${run.id}-${run.run_attempt}`;
  const result = await get(`${repo}/actions/runs/${run.id}/artifacts?name=${name}&per_page=2`);
  const [a] = result.artifacts;
  if (result.total_count === 1 && result.artifacts.length === 1 && a.name === name && a.expired === false &&
    positiveInt(a.id) && positiveInt(a.size_in_bytes) && a.size_in_bytes <= 70 * 1024 &&
    a.workflow_run?.id === run.id && a.workflow_run.head_sha === run.head_sha &&
    a.workflow_run.repository_id === run.repository.id && a.workflow_run.head_repository_id === run.repository.id) return a.id;
}
module.exports = { artifactId, firstTimestamp, positiveInt, repo, sha, verifyRun };
