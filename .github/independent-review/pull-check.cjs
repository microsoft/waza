'use strict';

const REPO = { owner: 'microsoft', repo: 'waza' };
const BASE_REF = 'main';
const APP_ID = 6234645;
const CHECK_NAME = 'independent-review';
const SHA = /^[a-f0-9]{40}$/;
const REVIEWERS = { mai: 'gpt-6.1-sol', other: 'mai-code-2' };

function modelFamily(model) {
  const match = typeof model === 'string' &&
    /^(mai|gpt|claude|gemini|grok|deepseek|mistral)-[a-z0-9][a-z0-9.-]*$/.exec(model);
  return match && match[0] === model ? match[1] : null;
}

function positiveInt(value) {
  return Number.isSafeInteger(value) && value > 0;
}

// The caller must attest run provenance and actual model identity before this
// step. This function binds that evidence to GitHub's live test-merge commit.
async function preparePullCheck(github, review, verdict) {
  const family = modelFamily(review?.author_model);
  const reviewer = family === 'mai' ? REVIEWERS.mai : REVIEWERS.other;
  if (!family || review.reviewer_model !== reviewer ||
      !positiveInt(review.pr) || !positiveInt(review.run_id) || !positiveInt(review.run_attempt) ||
      review.base_ref !== BASE_REF || ![review.base_sha, review.head_sha, review.merge_sha]
        .every(value => typeof value === 'string' && value.length === 40 && SHA.test(value))) {
    throw new Error('Review has no admitted model route or immutable PR identity');
  }
  const binding = [
    'pr', 'run_id', 'run_attempt', 'author_model', 'reviewer_model',
    'base_ref', 'base_sha', 'head_sha', 'merge_sha',
  ];
  if (!verdict || binding.some(key => verdict[key] !== review[key]) ||
      verdict.verdict !== 'clean' || !Array.isArray(verdict.findings) ||
      verdict.findings.some(finding => finding?.severity !== 'LOW')) {
    throw new Error('Verdict is not clean or does not bind to the reviewed PR');
  }

  await livePull(review.pr, review.merge_sha,
    async pr => (await github.rest.pulls.get({ ...REPO, pull_number: pr })).data,
    async sha => (await github.rest.git.getCommit({ ...REPO, commit_sha: sha })).data, review);
  return receipt(review);
}

async function livePull(pr, target, readPull, readCommit, expected) {
  const pull = await readPull(pr);
  const base = pull.base?.sha, head = pull.head?.sha;
  if (pull.number !== pr || pull.state !== 'open' || pull.draft !== false ||
      pull.base?.repo?.full_name !== `${REPO.owner}/${REPO.repo}` ||
      pull.base.ref !== BASE_REF || pull.merge_commit_sha !== target ||
      (expected && (base !== expected.base_sha || head !== expected.head_sha))) {
    throw new Error('Review is no longer for the live PR and test-merge commit');
  }
  const commit = await readCommit(target);
  if (commit.sha !== target || commit.parents?.length !== 2 ||
      commit.parents[0]?.sha !== base || commit.parents[1]?.sha !== head) {
    throw new Error('Test-merge commit does not bind the reviewed base and head');
  }
  return { base, head };
}

function receipt(review) {
  return {
    ...REPO,
    name: CHECK_NAME,
    head_sha: review.merge_sha,
    status: 'completed',
    conclusion: 'success',
    external_id: JSON.stringify({
      v: 1, pr: review.pr, ref: review.base_ref, base: review.base_sha, head: review.head_sha,
      run: review.run_id, attempt: review.run_attempt,
    }),
    details_url: `https://github.com/${REPO.owner}/${REPO.repo}/actions/runs/${review.run_id}/attempts/${review.run_attempt}`,
    output: {
      title: 'Independent review passed',
      summary: `PR #${review.pr} was reviewed by ${review.reviewer_model} at head ${review.head_sha} on ${BASE_REF} at ${review.base_sha}.`,
    },
  };
}

async function postPullCheck(github, review, verdict, getApp) {
  const check = await preparePullCheck(github, review, verdict);
  const { id, client } = await getApp();
  if (id !== APP_ID) {
    throw new Error('Review check requires the waza-review-pilot App');
  }
  const { data } = await client.rest.checks.create(check);
  if (data.app?.id !== APP_ID || data.name !== CHECK_NAME || data.head_sha !== check.head_sha ||
      data.external_id !== check.external_id ||
      data.status !== check.status || data.conclusion !== check.conclusion || !positiveInt(data.id)) {
    throw new Error('GitHub did not confirm the requested independent review check');
  }
  return data.id;
}

module.exports = { APP_ID, CHECK_NAME, livePull, preparePullCheck, postPullCheck };
