'use strict';
const { execFileSync } = require('node:child_process');
const { appendFileSync, readFileSync } = require('node:fs');
const { setTimeout: delay } = require('node:timers/promises');
const { candidates, modelFamily, validateSource } = require('./verdict-v1.cjs');
const attestationPrefix = /^waza-review-author-v1 /i; // Matches the workflow trigger's case-insensitive startsWith.
const attestationPattern = /^waza-review-author-v1 ([a-f0-9]{40}) ([a-z0-9.-]+)$/;
const readyEvents = new Set(['opened', 'reopened', 'ready_for_review', 'synchronize']);
// Attributes from the empty tree stop the checkout's unpinned .gitattributes from moving function boundaries, so no
// repository content beyond the bound commits and the publisher's pinned blobs can change the reviewed bytes.
const diffOptions = ['--attr-source=4b825dc642cb6eb9a060e54bf8d69288fbee4904', 'diff', '--no-ext-diff', '--no-textconv', '--no-renames'];
const patchCap = 96 * 1024;
const repo = 'repos/microsoft/waza';
const api = (...args) => JSON.parse(execFileSync('gh', ['api', '--hostname', 'github.com', ...args], { timeout: 30_000 }));
async function writer(user, get) {
  if (user?.type !== 'User' || !Number.isSafeInteger(user.id) || !/^[a-zA-Z0-9-]{1,39}$/.test(user.login)) return false;
  const role = await get(`${repo}/collaborators/${user.login}/permission`);
  return role.user?.id === user.id && ['write', 'admin'].includes(role.permission);
}
async function sourceFromEvent(event, env, get = api, wait = delay, admit = async () => true) {
  const dispatch = env.GITHUB_EVENT_NAME === 'workflow_dispatch';
  const comment = env.GITHUB_EVENT_NAME === 'issue_comment';
  const source = {
    event: 'pull_request',
    repository: env.GITHUB_REPOSITORY, target: env.GITHUB_SHA,
    run: env.GITHUB_RUN_ID, attempt: env.GITHUB_RUN_ATTEMPT,
  };
  const pr = dispatch ? Number(event.inputs?.pr) : comment ? event.issue?.number : event.number;
  const original = event.pull_request, assertedHead = attestationPattern.exec(event.comment?.body)?.[1];
  const retarget = event?.action === 'edited' && typeof event.changes?.base?.ref?.from === 'string';
  if (env.GITHUB_REF !== 'refs/heads/main' || !Number.isSafeInteger(pr) || pr <= 0 ||
    (dispatch ? !await writer(event.sender, get) : comment ? event.action !== 'created' || !event.issue?.pull_request ||
      !assertedHead || !Number.isSafeInteger(event.comment.id) || event.comment.id <= 0 ||
      !await writer(event.comment.user, get) : env.GITHUB_EVENT_NAME !== 'pull_request_target' ||
      (!readyEvents.has(event.action) && !retarget) || original?.number !== pr)) throw new Error('Invalid review trigger');
  let admitted;
  for (let attempt = 0; attempt < 5; attempt++) {
    const live = await get(`${repo}/pulls/${pr}`);
    if (live.number !== pr || live.state !== 'open' || live.draft !== false ||
      live.base?.ref !== 'main' || live.base.repo?.full_name !== source.repository ||
      (dispatch && live.head?.sha !== event.inputs?.head) ||
      (comment && live.head?.sha !== assertedHead) || (admitted && live.head?.sha !== admitted) ||
      (!dispatch && !comment && (live.base.sha !== original.base?.sha || live.head?.sha !== original.head?.sha))) {
      throw new Error('PR no longer matches the review event');
    }
    // Admission precedes test-merge readiness, so an unadmitted PR never fails on conflicts or a slow merge.
    if (!admitted) {
      admitted = live.head?.sha;
      if (!await admit({ pr, head: admitted })) return null;
    }
    if (live.mergeable === false) throw new Error('PR has merge conflicts');
    if (live.mergeable === true && live.merge_commit_sha) {
      Object.assign(source, { pr, head: live.head?.sha, base: live.base.sha, target: live.merge_commit_sha });
      break;
    }
    if (attempt === 4) throw new Error('GitHub test merge is still pending');
    await wait(2_000);
  }
  validateSource(source);
  return source;
}
function localGit(cwd) {
  return (...args) => execFileSync('git', ['--no-replace-objects', ...args],
    { cwd, timeout: 15_000, maxBuffer: patchCap, stdio: ['ignore', 'pipe', 'pipe'] });
}
function testMergeBase(source, git) {
  const parents = git('show', '-s', '--format=%P', source.target).toString().trim().split(' ');
  if (parents.length !== 2 || parents[1] !== source.head) throw new Error('Test-merge parents do not match the pull request');
  return parents[0];
}
async function bindTestMergeBase(source, git, get) {
  // GitHub can regenerate a test merge while the PR API still reports its old base SHA.
  const reviewed = { ...source, base: testMergeBase(source, git) };
  validateSource(reviewed);
  const ref = await get(`${repo}/git/ref/heads/main`);
  const main = ref?.object?.sha;
  if (ref?.ref !== 'refs/heads/main' || ref.object?.type !== 'commit' ||
    typeof main !== 'string' || main.length !== 40 || !/^[a-f0-9]+$/.test(main)) throw new Error('Invalid main ref');
  const compare = await get(`${repo}/compare/${main}...${reviewed.base}?per_page=1`);
  if (!['behind', 'identical'].includes(compare?.status) || compare.base_commit?.sha !== main ||
    compare.merge_base_commit?.sha !== reviewed.base) throw new Error('Test-merge base is not on main');
  return reviewed;
}
function captureSnapshot(source, git) {
  validateSource(source);
  if (testMergeBase(source, git) !== source.base) throw new Error('Test-merge parents do not match the pull request');
  const range = [source.base, source.target, '--'];
  const changes = git(...diffOptions, '--numstat', '-z', ...range);
  let patch;
  try {
    // The tool-free reviewer sees only this patch, so whole functions expose guards and early returns between hunks.
    patch = git(...diffOptions, '--no-color', '--function-context', ...range);
  } catch (error) {
    if (error.code !== 'ENOBUFS') throw error;
    console.error(`::notice title=Independent review::Whole-function patch exceeds ${patchCap / 1024} KiB; reviewing the 3-line-context patch`);
    patch = git(...diffOptions, '--no-color', ...range);
  }
  if (!patch.length || patch.includes(0) || changes.toString().split('\0').some(change => change.startsWith('-\t-\t'))) {
    throw new Error('Empty or binary diff is not eligible for review');
  }
  const text = new TextDecoder('utf-8', { fatal: true }).decode(patch);
  if (/^[-+ ](?:version https:\/\/git-lfs\.github\.com\/spec\/v1|oid sha256:[0-9a-f]{64})\r?$/m.test(text))
    throw new Error('LFS object changes cannot be reviewed as text');
  return text;
}
async function authorProof({ pr, head, commentId }, get = api) {
  if (!Number.isSafeInteger(pr) || pr <= 0 || !/^[a-f0-9]{40}$/.test(head)) throw new Error('Invalid author subject');
  const pages = await get(`${repo}/issues/${pr}/comments?per_page=100`, '--paginate', '--slurp');
  const approved = [];
  let forged = false;
  // Any non-writer or malformed attestation fails; a writer's attestation for an earlier head is skipped.
  for (const comment of pages.flat()) {
    if (typeof comment?.body !== 'string' || !attestationPrefix.test(comment.body)) continue;
    const [, claimed, model] = attestationPattern.exec(comment.body) ?? [];
    const wellFormed = claimed && modelFamily(model) && Number.isSafeInteger(comment.id) && comment.id > 0;
    if (!await writer(comment.user, get)) forged = true;
    else if (!wellFormed) throw new Error(`PR ${pr} has a malformed author attestation`);
    else if (claimed === head) approved.push({ pr, head, model, attestation: comment.id });
  }
  if (forged) throw new Error(`PR ${pr} has an author attestation from a non-writer`);
  if (approved.length > 1) throw new Error(`PR ${pr} has conflicting author attestations for ${head}`);
  if (commentId !== undefined && approved[0]?.attestation !== commentId)
    throw new Error('Triggering comment is not the verified author attestation');
  if (!approved.length) return null;
  const live = await get(`${repo}/pulls/${pr}`);
  if (live.head?.sha !== head || (live.user?.id === 49699333) !== (approved[0].model === 'dependabot'))
    throw new Error('Author attribution did not match the live GitHub PR');
  return approved[0];
}
// A PR without a qualifying attestation for its current head yields no evidence, so no receipt is ever posted for it.
async function reviewInput(event, env, get, git, wait = delay) {
  const commentId = env.GITHUB_EVENT_NAME === 'issue_comment' ? event.comment.id : undefined;
  const prove = pull => authorProof({ ...pull, commentId }, get);
  let awaiting;
  let source = await sourceFromEvent(event, env, get, wait, async pull => {
    const proof = await prove(pull);
    if (!proof || !candidates([proof]).length) awaiting = { ...pull, routed: proof?.model };
    return !awaiting;
  });
  if (!source) return { awaiting };
  git('fetch', '--no-tags', '--depth=2', 'origin', source.target);
  source = await bindTestMergeBase(source, git, get);
  // Proving again once the test merge is ready catches attestations that changed while it was polled.
  const author = await prove({ pr: source.pr, head: source.head });
  if (!author) throw new Error(`PR ${source.pr} needs one authorized author attestation for its head`);
  return { source, authors: [author], diff: captureSnapshot(source, git) };
}
async function main(env = process.env, get = api, git = localGit(process.cwd()), wait = delay) {
  const input = await reviewInput(JSON.parse(readFileSync(env.GITHUB_EVENT_PATH, 'utf8')), env, get, git, wait);
  if (input.awaiting) {
    const { pr, head, routed } = input.awaiting;
    const notice = routed ? `an effective author model attestation for ${head}; ${routed} is routed` : `author attestation for ${head}`;
    console.error(`::notice title=Independent review::PR #${pr} awaiting ${notice}`);
    appendFileSync(env.GITHUB_OUTPUT, 'awaiting=true\n');
  } else process.stdout.write(`${JSON.stringify(input)}\n`);
}
if (require.main === module) main().catch(error => { console.error(error.message); process.exitCode = 1; });
module.exports = { api, authorProof, captureSnapshot, localGit, main, reviewInput, sourceFromEvent, writer };
