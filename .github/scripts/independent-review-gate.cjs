'use strict';

// Deterministic gate for the independent cross-family PR review. The agent only
// proposes a verdict; this gate re-reads the live PR and alone decides whether
// github-actions[bot] approves, requests changes, or merely comments.

const fs = require('node:fs');

const SAFE_OUTPUT_TYPE = 'submit_independent_review';
const GPT_REVIEWER = 'gpt-6.1-sol';
const MAI_REVIEWER = 'mai-code-2';
const AUTHOR_MODEL_LINE = /^Author model:[ \t]*`?([A-Za-z0-9][A-Za-z0-9._-]*)`?[ \t]*$/i;
const DEFAULT_APPROVER_LOGIN = 'github-actions[bot]';
const SHA = /^[0-9a-f]{40}$/;
const SEVERITIES = ['HIGH', 'MEDIUM', 'LOW'];
const VERDICTS = ['clean', 'findings'];
const MAX_FINDINGS = 50;
const VERDICT_KEYS = ['pr', 'head_sha', 'reviewer_model', 'author_model', 'verdict', 'findings'];
const FINDING_KEYS = ['severity', 'path', 'line', 'summary'];
// The review workflows' lock files, mapped to their pinned reviewer models.
const REVIEW_LOCKS = {
  '.github/workflows/independent-review-gpt.lock.yml': GPT_REVIEWER,
  '.github/workflows/independent-review-mai.lock.yml': MAI_REVIEWER,
};
// Every file a review run executes or imports; each must equal the default branch.
const REVIEW_MACHINERY = [
  ...Object.keys(REVIEW_LOCKS),
  '.github/workflows/independent-review-gpt.md',
  '.github/workflows/independent-review-mai.md',
  '.github/workflows/shared/independent-review.md',
];
// A PR that changes the review machinery itself must not be approved by it.
const PROTECTED_PATH = /^\.github\/(?:workflows\/(?:shared\/)?independent-review|scripts\/independent[-_]review)/;

function protectedChanges(files) {
  return files.flatMap(file => [file.filename, file.previous_filename]).filter(name => typeof name === 'string' && PROTECTED_PATH.test(name));
}

// The declaration must be the body's first line, matching the workflows'
// startsWith routing, so prose elsewhere cannot steer either.
function parseAuthorModel(body) {
  const firstLine = (typeof body === 'string' ? body : '').split(/\r?\n/, 1)[0];
  const match = AUTHOR_MODEL_LINE.exec(firstLine);
  return match ? match[1].toLowerCase() : null;
}

function modelFamily(model) {
  if (typeof model !== 'string' || model.trim() === '') return null;
  const id = model.trim().toLowerCase();
  if (id.startsWith('mai-')) return 'mai';
  if (id.startsWith('gpt-')) return 'gpt';
  if (['auto', 'fusion', 'router'].includes(id) || id.startsWith('hydrafusion') || id.startsWith('fusion-')) return 'fusion';
  return id.split(/[-.]/)[0];
}

// MAI and Auto/Fusion authors get a GPT reviewer; everyone else gets MAI.
function reviewerFor(authorModel) {
  const family = modelFamily(authorModel);
  if (!family) return null;
  return family === 'mai' || family === 'fusion' ? GPT_REVIEWER : MAI_REVIEWER;
}

function isPlainObject(value) {
  return value !== null && typeof value === 'object' && !Array.isArray(value);
}

function nonEmptyString(value, max) {
  return typeof value === 'string' && value.trim() !== '' && value.length <= max;
}

function parseVerdict(raw) {
  let value;
  try {
    value = typeof raw === 'string' ? JSON.parse(raw) : raw;
  } catch (error) {
    return { error: `verdict is not valid JSON (${error.message})` };
  }
  if (!isPlainObject(value)) return { error: 'verdict must be a JSON object' };
  const extra = Object.keys(value).filter(key => !VERDICT_KEYS.includes(key));
  if (extra.length) return { error: `verdict has unexpected keys: ${extra.join(', ')}` };
  if (!Number.isSafeInteger(value.pr) || value.pr <= 0) return { error: 'verdict.pr must be a positive integer' };
  if (typeof value.head_sha !== 'string' || !SHA.test(value.head_sha)) return { error: 'verdict.head_sha must be a 40-character lowercase hex SHA' };
  if (!nonEmptyString(value.reviewer_model, 100)) return { error: 'verdict.reviewer_model must be a non-empty string' };
  if (!(value.author_model === null || nonEmptyString(value.author_model, 100))) return { error: 'verdict.author_model must be a non-empty string or null' };
  if (!VERDICTS.includes(value.verdict)) return { error: `verdict.verdict must be one of ${VERDICTS.join(', ')}` };
  if (!Array.isArray(value.findings) || value.findings.length > MAX_FINDINGS) return { error: `verdict.findings must be an array of at most ${MAX_FINDINGS} items` };
  for (const [index, finding] of value.findings.entries()) {
    if (!isPlainObject(finding)) return { error: `finding ${index} must be an object` };
    const unknown = Object.keys(finding).filter(key => !FINDING_KEYS.includes(key));
    if (unknown.length) return { error: `finding ${index} has unexpected keys: ${unknown.join(', ')}` };
    if (!SEVERITIES.includes(finding.severity)) return { error: `finding ${index} severity must be one of ${SEVERITIES.join(', ')}` };
    if (!nonEmptyString(finding.path, 500)) return { error: `finding ${index} path must be a non-empty string` };
    if (!(finding.line === null || (Number.isSafeInteger(finding.line) && finding.line > 0))) return { error: `finding ${index} line must be a positive integer or null` };
    if (!nonEmptyString(finding.summary, 1000)) return { error: `finding ${index} summary must be a non-empty string` };
  }
  const blocking = value.findings.some(finding => finding.severity !== 'LOW');
  if (value.verdict === 'clean' && blocking) return { error: 'verdict "clean" cannot contain HIGH or MEDIUM findings' };
  if (value.verdict === 'findings' && !blocking) return { error: 'verdict "findings" requires at least one HIGH or MEDIUM finding' };
  return { verdict: value };
}

function oneLine(text) {
  return String(text).replace(/[\r\n]+/g, ' ').replace(/@/g, '@\u200b').slice(0, 1000);
}

function formatFindings(findings) {
  return findings.map(f => `- **${f.severity}** \`${oneLine(f.path)}${f.line ? `:${f.line}` : ''}\` ${oneLine(f.summary)}`).join('\n');
}

function comment(reason) {
  return { event: 'COMMENT', reason };
}

// Pure decision. `live` is re-read state: { number, state, draft, headSha, body,
// headRepo, threadsResolved, protectedChanges }. `reviewerModel` is the workflow's pinned model.
function decide({ raw, triggerPr, reviewerModel, live, runHeadSha, baseRef }) {
  const parsed = parseVerdict(raw);
  if (parsed.error) return comment(`Malformed verdict: ${parsed.error}.`);
  const verdict = parsed.verdict;
  if (!Number.isSafeInteger(triggerPr) || verdict.pr !== triggerPr || live.number !== triggerPr) {
    return comment(`Verdict is for PR #${verdict.pr}, not the triggering PR #${triggerPr}.`);
  }
  if (live.state !== 'open' || live.draft) return comment('PR is closed or a draft; no review state is recorded.');
  if (live.headRepo !== 'microsoft/waza') return comment('PR head is not in microsoft/waza; fork PRs are not reviewed.');
  if (typeof baseRef !== 'string' || live.baseRef !== baseRef) {
    return comment(`PR targets ${oneLine(live.baseRef)}, not the reviewed base ${oneLine(baseRef)}; a new review is required.`);
  }
  if (verdict.head_sha !== live.headSha) {
    return comment(`Verdict reviewed ${verdict.head_sha}, but the PR head is now ${live.headSha}; a new review is required.`);
  }
  if (runHeadSha !== undefined && verdict.head_sha !== runHeadSha) {
    return comment(`Verdict claims ${verdict.head_sha}, but the review run was for ${oneLine(runHeadSha)}.`);
  }
  const authorModel = parseAuthorModel(live.body);
  if (!authorModel) return comment('The PR body must start with an `Author model: <id>` line, so cross-family independence cannot be established.');
  if (verdict.author_model === null || verdict.author_model.toLowerCase() !== authorModel) {
    return comment(`Verdict author model \`${oneLine(verdict.author_model)}\` does not match the PR body's \`${authorModel}\`.`);
  }
  if (verdict.reviewer_model.toLowerCase() !== reviewerModel) {
    return comment(`Verdict reviewer model \`${oneLine(verdict.reviewer_model)}\` does not match this workflow's pinned \`${reviewerModel}\`.`);
  }
  if (modelFamily(reviewerModel) === modelFamily(authorModel) || reviewerFor(authorModel) !== reviewerModel) {
    return comment(`Reviewer \`${reviewerModel}\` is not the required cross-family reviewer for author \`${authorModel}\`.`);
  }
  const record = `Reviewer model: \`${reviewerModel}\`\nAuthor model: \`${authorModel}\`\nHead SHA: \`${live.headSha}\``;
  if (verdict.verdict === 'findings') {
    return {
      event: 'REQUEST_CHANGES',
      commitId: verdict.head_sha,
      body: `Independent cross-family review found blocking issues.\n\n${formatFindings(verdict.findings)}\n\n${record}`,
    };
  }
  if (live.threadsResolved !== true) return comment('Review is clean, but unresolved review threads remain; approval is withheld.');
  if (!Array.isArray(live.protectedChanges) || live.protectedChanges.length) {
    return comment('This PR changes the independent-review workflows or gate; a human reviewer must approve it.');
  }
  const low = verdict.findings.length ? `\n\nNon-blocking notes:\n${formatFindings(verdict.findings)}` : '';
  return {
    event: 'APPROVE',
    commitId: verdict.head_sha,
    body: `Independent cross-family review: no HIGH or MEDIUM findings.${low}\n\n${record}`,
  };
}

async function allThreadsResolved(github, owner, repo, number) {
  let cursor = null;
  for (;;) {
    const result = await github.graphql(
      `query($owner: String!, $repo: String!, $number: Int!, $cursor: String) {
        repository(owner: $owner, name: $repo) {
          pullRequest(number: $number) {
            reviewThreads(first: 100, after: $cursor) {
              nodes { isResolved }
              pageInfo { hasNextPage endCursor }
            }
          }
        }
      }`,
      { owner, repo, number, cursor },
    );
    const threads = result?.repository?.pullRequest?.reviewThreads;
    if (!threads || !Array.isArray(threads.nodes)) throw new Error('Could not read review threads.');
    if (threads.nodes.some(node => node?.isResolved !== true)) return false;
    if (!threads.pageInfo?.hasNextPage) return true;
    cursor = threads.pageInfo.endCursor;
  }
}

async function readLive(github, owner, repo, number) {
  const { data: pr } = await github.rest.pulls.get({ owner, repo, pull_number: number });
  return {
    number: pr.number,
    state: pr.state,
    draft: pr.draft === true,
    headSha: pr.head?.sha,
    headRepo: pr.head?.repo?.full_name ?? null,
    baseRef: pr.base?.ref ?? null,
    body: pr.body ?? '',
    threadsResolved: await allThreadsResolved(github, owner, repo, number),
    protectedChanges: protectedChanges(await github.paginate(github.rest.pulls.listFiles, { owner, repo, pull_number: number, per_page: 100 })),
  };
}

// A COMMENT does not change a reviewer's latest state, so a refusal must
// dismiss this approver's earlier approvals or a stale approval keeps counting.
async function dismissPriorApprovals(github, owner, repo, number, login, reason) {
  const reviews = await github.paginate(github.rest.pulls.listReviews, { owner, repo, pull_number: number, per_page: 100 });
  for (const review of reviews) {
    if (review?.user?.login === login && review.state === 'APPROVED') {
      await github.rest.pulls.dismissReview({ owner, repo, pull_number: number, review_id: review.id, message: `Independent review no longer approves: ${oneLine(reason)}` });
    }
  }
}

// Verifies a completed review run before its verdict may be used: it must come
// from one of the genuine review workflows, for one same-repository PR into the
// default branch, with every review-machinery file identical to the default
// branch at the run's head. Throws on any failure.
async function verifyReviewRun(github, { owner, repo, run, defaultBranch, defaultSha }) {
  const reviewerModel = REVIEW_LOCKS[run?.path];
  if (!reviewerModel) throw new Error(`Run path ${run?.path} is not an independent-review workflow.`);
  if (run.event !== 'pull_request' || run.conclusion !== 'success') throw new Error('Run is not a successful pull_request review.');
  if (run.head_repository?.full_name !== `${owner}/${repo}`) throw new Error('Run head is not in this repository.');
  if (typeof run.head_sha !== 'string' || !SHA.test(run.head_sha)) throw new Error('Run head SHA is invalid.');
  const prs = Array.isArray(run.pull_requests) ? run.pull_requests : [];
  if (prs.length !== 1) throw new Error(`Run must belong to exactly one PR, found ${prs.length}.`);
  const [pr] = prs;
  if (pr?.base?.ref !== defaultBranch || pr?.head?.sha !== run.head_sha) throw new Error('Run PR does not target the default branch at the run head.');
  for (const file of REVIEW_MACHINERY) {
    const [atHead, atDefault] = await Promise.all([run.head_sha, defaultSha].map(ref =>
      github.rest.repos.getContent({ owner, repo, path: file, ref }).then(({ data }) => data?.sha)));
    if (typeof atHead !== 'string' || atHead !== atDefault) throw new Error(`${file} at the run head differs from ${defaultBranch}.`);
  }
  return { pr: pr.number, reviewerModel, headSha: run.head_sha };
}

function readRawVerdict(path) {
  const { items } = JSON.parse(fs.readFileSync(path, 'utf8'));
  const selected = (items ?? []).filter(item => item.type === SAFE_OUTPUT_TYPE);
  if (selected.length !== 1) return { error: `expected exactly one ${SAFE_OUTPUT_TYPE} output, found ${selected.length}` };
  return { raw: selected[0].verdict };
}

async function run(github, context, env = process.env) {
  const { owner, repo } = context.repo;
  const triggerPr = context.payload?.pull_request?.number;
  const reviewerModel = String(env.WAZA_REVIEWER_MODEL ?? '').toLowerCase();
  if (![GPT_REVIEWER, MAI_REVIEWER].includes(reviewerModel)) throw new Error(`Unsupported reviewer model ${reviewerModel || '(unset)'}.`);
  if (!Number.isSafeInteger(triggerPr)) throw new Error('Independent review requires a pull_request event.');
  const baseRef = env.WAZA_BASE_REF;
  if (typeof baseRef !== 'string' || baseRef === '') throw new Error('WAZA_BASE_REF must name the reviewed base branch.');
  const read = readRawVerdict(env.GH_AW_AGENT_OUTPUT);
  const live = await readLive(github, owner, repo, triggerPr);
  const decision = read.error
    ? comment(`Malformed verdict: ${read.error}.`)
    : decide({ raw: read.raw, triggerPr, reviewerModel, live, runHeadSha: env.WAZA_RUN_HEAD_SHA || undefined, baseRef });
  const body = decision.body ?? `Independent cross-family review did not approve: ${decision.reason}\n\nReviewer model: \`${reviewerModel}\``;
  if (env.GH_AW_SAFE_OUTPUTS_STAGED === 'true') return `Staged: would submit ${decision.event} on #${triggerPr}.`;
  if (decision.event !== 'APPROVE' && live.state === 'open') {
    await dismissPriorApprovals(github, owner, repo, triggerPr, env.WAZA_APPROVER_LOGIN || DEFAULT_APPROVER_LOGIN, decision.reason ?? 'blocking findings');
  }
  if (decision.event === 'COMMENT') {
    if (live.state === 'open') await github.rest.pulls.createReview({ owner, repo, pull_number: triggerPr, event: 'COMMENT', body });
  } else {
    await github.rest.pulls.createReview({ owner, repo, pull_number: triggerPr, commit_id: decision.commitId, event: decision.event, body });
  }
  return `Independent review on #${triggerPr}: ${decision.event}.`;
}

module.exports = { GPT_REVIEWER, MAI_REVIEWER, REVIEW_MACHINERY, SAFE_OUTPUT_TYPE, decide, modelFamily, parseAuthorModel, parseVerdict, protectedChanges, reviewerFor, run, verifyReviewRun };
