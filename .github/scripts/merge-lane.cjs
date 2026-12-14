'use strict';

const { spawnSync } = require('node:child_process');

const DEFAULT_MAX_REFRESHES = 2;
const DEFAULT_MAX_STACK_DEPTH = 10;
const PAGE_SIZE = 100;
const DEFAULT_HOLD_LABELS = Object.freeze([
  'do-not-merge',
  'hold',
  'needs-decision',
  'release:hold',
  'needs-consent',
]);
const FAILURE_STATES = new Set(['failure', 'cancelled', 'timed_out', 'action_required', 'stale',
  'startup_failure', 'error', 'skipped']);
const PENDING_STATES = new Set(['queued', 'in_progress', 'pending', 'waiting', 'requested']);
const SUCCESS_STATES = new Set(['success', 'neutral']);

function fail(message) {
  throw new Error(message);
}

function object(value, label) {
  if (value === null || typeof value !== 'object' || Array.isArray(value)) fail(`${label} must be an object`);
  return value;
}

function integer(value, label, minimum = 0) {
  const number = Number(value);
  if (!Number.isSafeInteger(number) || number < minimum) fail(`${label} must be an integer >= ${minimum}`);
  return number;
}

function sha(value, label) {
  if (typeof value !== 'string' || !/^[0-9a-f]{40}$/i.test(value)) fail(`${label} must be a 40-character SHA`);
  return value.toLowerCase();
}

function sameRepo(first, second) {
  return typeof first === 'string' && typeof second === 'string' && first.toLowerCase() === second.toLowerCase();
}

// GitHub resolves owner/name case-insensitively and may redirect a renamed repository; all later
// identity comparisons use the canonical full_name, and a redirect to another name fails closed.
function canonicalRepo(repository, requested) {
  const name = repository?.full_name;
  if (typeof name !== 'string' || !sameRepo(name, requested)) {
    fail(`repository full_name ${JSON.stringify(name)} does not match --repo ${requested}`);
  }
  repoParts(name);
  return name;
}

const APPROVAL_PARAMETERS = ['required_approving_review_count', 'require_code_owner_review', 'require_last_push_approval'];
// Rule types whose merge-time effect the evaluator cannot verify; GitHub's "blocked" is unexplained when present.
const UNVERIFIED_MERGE_RULES = new Set(['merge_queue', 'required_deployments', 'required_signatures',
  'code_scanning', 'code_quality', 'workflows', 'update']);

function approvalRequired(rules) {
  if (!Array.isArray(rules)) return false;
  return rules.some((rule) => rule?.type === 'pull_request' && APPROVAL_PARAMETERS.some((key) => {
    const value = rule.parameters?.[key];
    return value === true || (typeof value === 'number' && value > 0);
  }));
}

function unverifiedMergeRules(rules) {
  if (!Array.isArray(rules)) return [];
  return [...new Set(rules.map((rule) => rule?.type).filter((type) => UNVERIFIED_MERGE_RULES.has(type)))].sort();
}

function repoParts(repo) {
  const parts = String(repo || '').split('/');
  if (parts.length !== 2 || parts.some((part) => !/^[A-Za-z0-9_.-]+$/.test(part))) {
    fail('--repo must be OWNER/NAME');
  }
  return parts;
}

function requiredCheckAppId(check) {
  const value = check.integration_id ?? check.app_id ?? check.appId;
  if (value === undefined || value === null) return null;
  const appId = Number(value);
  if (!Number.isSafeInteger(appId) || appId < 1) fail('required check app identity is invalid');
  return appId;
}

function uniqueRequiredChecks(checks) {
  const unique = new Map();
  for (const check of checks) {
    unique.set(`${check.context}\0${check.appId ?? ''}`, check);
  }
  return [...unique.values()];
}

// Every applicable ruleset contributes its own required_status_checks rule; all of them apply.
function requiredStatusRules(rules) {
  const matches = rules.filter((rule) => rule?.type === 'required_status_checks');
  if (matches.length === 0) fail('rules endpoint does not contain a required_status_checks rule');
  return matches;
}

function requiredCheckRequirements(rules) {
  if (Array.isArray(rules)) {
    const values = [];
    for (const rule of requiredStatusRules(rules)) {
      const parameters = object(rule.parameters, 'required_status_checks parameters');
      const checks = parameters.required_status_checks;
      if (!Array.isArray(checks) || checks.length === 0) fail('required_status_checks contains no required contexts');
      for (const check of checks) {
        object(check, 'required status check');
        if (typeof check.context !== 'string' || check.context.length === 0) fail('required check context is invalid');
        values.push({ context: check.context, appId: requiredCheckAppId(check) });
      }
    }
    return uniqueRequiredChecks(values);
  }
  object(rules, 'branch rules');
  const checks = object(rules.required_status_checks, 'required_status_checks');
  const values = [];
  if (checks.contexts !== undefined && !Array.isArray(checks.contexts)) {
    fail('required_status_checks.contexts must be an array');
  }
  if (checks.checks !== undefined && !Array.isArray(checks.checks)) {
    fail('required_status_checks.checks must be an array');
  }
  for (const check of checks.checks || []) {
    object(check, 'required status check');
    if (typeof check.context !== 'string' || check.context.length === 0) fail('required check context is invalid');
    values.push({ context: check.context, appId: requiredCheckAppId(check) });
  }
  const appRestrictedContexts = new Set(values.map((check) => check.context));
  for (const context of checks.contexts || []) {
    if (typeof context !== 'string' || context.length === 0) fail('required status context is invalid');
    if (!appRestrictedContexts.has(context)) values.push({ context, appId: null });
  }
  if (values.length === 0) fail('required_status_checks contains no required contexts');
  return uniqueRequiredChecks(values);
}

function requiredContexts(rules) {
  return [...new Set(requiredCheckRequirements(rules).map((check) => check.context))];
}

function ruleStrict(rules) {
  if (Array.isArray(rules)) {
    let strict = false;
    for (const rule of requiredStatusRules(rules)) {
      const value = rule.parameters?.strict_required_status_checks_policy;
      if (typeof value !== 'boolean') fail('required status rule strictness must be boolean');
      strict = strict || value;
    }
    return strict;
  }
  const checks = object(object(rules, 'branch rules').required_status_checks, 'required_status_checks');
  if (typeof checks.strict !== 'boolean') fail('required_status_checks.strict must be boolean');
  return checks.strict;
}

// GitHub assigns increasing ids, so a rerun or newly queued run always has a higher id.
// Timestamps are optional on queued runs and cannot order evidence safely.
function evidenceId(value, label) {
  const id = Number(value);
  if (!Number.isSafeInteger(id) || id < 1) fail(`${label} id is unreadable`);
  return id;
}

function normalizedCheck(item) {
  object(item, 'check item');
  const raw = item.status === 'completed' ? item.conclusion : item.status;
  let state = 'failed';
  if (SUCCESS_STATES.has(raw)) state = 'success';
  else if (PENDING_STATES.has(raw)) state = 'pending';
  else if (FAILURE_STATES.has(raw)) state = 'failed';
  let appId = null;
  if (item.app !== undefined && item.app !== null) {
    object(item.app, 'check app');
    appId = Number(item.app.id);
    if (!Number.isSafeInteger(appId) || appId < 1) fail('check app identity is invalid');
  }
  const suiteId = item.check_suite?.id;
  return {
    context: item.name,
    state,
    id: evidenceId(item.id, 'check run'),
    source: 'check-run',
    appId,
    suiteId: Number.isSafeInteger(suiteId) && suiteId > 0 ? suiteId : null,
  };
}

function normalizedStatus(item) {
  object(item, 'status item');
  const raw = item.state;
  let state = 'failed';
  if (raw === 'success') state = 'success';
  else if (raw === 'pending') state = 'pending';
  return {
    context: item.context,
    state,
    id: evidenceId(item.id, 'commit status'),
    source: 'commit-status',
    appId: null,
  };
}

function summarizeChecks(requirements, checkRuns, statuses) {
  if (!Array.isArray(requirements)) fail('required checks must be an array');
  if (!Array.isArray(checkRuns) || !Array.isArray(statuses)) fail('check evidence must be arrays');
  const required = requirements.map((requirement) => {
    if (typeof requirement === 'string') return { context: requirement, appId: null };
    object(requirement, 'required check');
    if (typeof requirement.context !== 'string' || requirement.context.length === 0) {
      fail('required check context is invalid');
    }
    return { context: requirement.context, appId: requiredCheckAppId(requirement) };
  });
  const evidence = [...checkRuns.map(normalizedCheck), ...statuses.map(normalizedStatus)];
  const stateByContext = new Map();
  for (const requirement of required) {
    const latest = new Map();
    const wanted = requirement.context.toLowerCase();
    for (const item of evidence) {
      // Case variants are collected so their failures block, but only an exact-case producer satisfies.
      if (typeof item.context !== 'string' || item.context.toLowerCase() !== wanted) continue;
      if (requirement.appId !== null &&
          (item.source !== 'check-run' || item.appId !== requirement.appId)) continue;
      // Each producer is resolved independently: a rerun replaces only the run it reran. Check runs are
      // keyed by app and check suite (one workflow run); a run without a readable suite is its own producer,
      // so an indistinguishable earlier failure is never hidden. Commit statuses are latest-per-context.
      const identity = item.source === 'commit-status'
        ? `commit-status:${item.context}`
        : `check-run:${item.appId ?? 'none'}:${item.suiteId ?? `run-${item.id}`}:${item.context}`;
      const previous = latest.get(identity);
      if (!previous || item.id > previous.id) {
        latest.set(identity, item);
      }
    }
    const producers = [...latest.values()];
    const states = producers.map((item) => item.state);
    let state = 'missing';
    if (states.includes('failed')) state = 'failed';
    else if (states.includes('pending')) state = 'pending';
    else if (states.length > 0 && states.every((value) => value === 'success') &&
      producers.some((item) => item.context === requirement.context)) state = 'success';
    const previous = stateByContext.get(requirement.context);
    const rank = { success: 0, missing: 1, pending: 2, failed: 3 };
    if (!previous || rank[state] > rank[previous]) stateByContext.set(requirement.context, state);
  }
  return [...stateByContext].map(([context, state]) => ({ context, state }));
}

function result(decision, reason, extra = {}) {
  return { decision, reason, ...extra };
}

function normalizedDiff(comparison) {
  const issue = fileComparisonIssue(comparison);
  if (issue) return { issue, files: null };
  const files = new Map();
  for (const file of comparison.files) {
    if (typeof file?.filename !== 'string') return { issue: 'file entry is unreadable', files: null };
    if (typeof file.patch !== 'string') return { issue: `patch unavailable for ${file.filename}`, files: null };
    // Exact patches, including hunk positions: equal text at different positions is a different edit.
    files.set(file.filename, `${file.status}\n${file.previous_filename || ''}\n${file.patch}`);
  }
  return { issue: null, files };
}

// GitHub's per-file patch omits Git mode headers and cannot show edits outside its hunks, so each
// changed file's tree entry (mode and blob SHA) is read from each tree. A truncated or unreadable tree
// is unverifiable evidence.
function treeModes(runGh, repo, sha) {
  const tree = ghJson(runGh, ['api', `repos/${repo}/git/trees/${sha}?recursive=1`], 'tree modes');
  if (!Array.isArray(tree?.tree) || tree.truncated !== false) return { issue: `tree for ${sha} is unreadable or truncated`, modes: null };
  if (!tree.tree.every((entry) => typeof entry?.path === 'string' && typeof entry.mode === 'string' &&
    typeof entry.sha === 'string')) {
    return { issue: `tree for ${sha} has unreadable entries`, modes: null };
  }
  return { issue: null, modes: new Map(tree.tree.map((entry) => [entry.path, `${entry.mode} ${entry.sha.toLowerCase()}`])) };
}

// Changed files whose head-side mode differs between two heads. A removed file must be absent
// from both trees; any other changed file must be present in both with the same mode, so a
// tree that omits a changed file is treated as a mismatch rather than as equal absence.
function modeMismatches(files, before, after) {
  return [...files].filter(([file, change]) => {
    const removed = change.split('\n', 1)[0] === 'removed';
    if (removed) return before.has(file) || after.has(file);
    return !before.has(file) || !after.has(file) || before.get(file) !== after.get(file);
  }).map(([file]) => file).sort();
}

// The same check on the merge-base side: a file's starting mode is part of the change set, so a base
// that changed an edited file's mode turns a head-side match into a different mode transition.
// The base-side path of a rename is its previous filename; an added file must be absent from both bases.
function baseModeMismatches(files, before, after) {
  return [...files].filter(([file, change]) => {
    const [status, previous] = change.split('\n', 2);
    const basePath = previous || file;
    if (status === 'added') return before.has(basePath) || after.has(basePath);
    return !before.has(basePath) || !after.has(basePath) || before.get(basePath) !== after.get(basePath);
  }).map(([file]) => file).sort();
}

// Modes on both sides of two change sets; any unreadable merge base or tree is an incomplete comparison.
function changeSetModes(runGh, repo, sides) {
  const modes = {};
  for (const [label, comparison, head] of sides) {
    const mergeBase = comparison?.merge_base_commit?.sha;
    if (typeof mergeBase !== 'string' || !/^[0-9a-f]{40}$/i.test(mergeBase)) {
      return { issue: `merge base for ${label} is unreadable`, modes: null };
    }
    const baseTree = treeModes(runGh, repo, mergeBase.toLowerCase());
    const headTree = treeModes(runGh, repo, head);
    if (baseTree.issue || headTree.issue) return { issue: baseTree.issue || headTree.issue, modes: null };
    modes[label] = { base: baseTree.modes, head: headTree.modes };
  }
  return { issue: null, modes };
}

function changeSetModeMismatches(files, before, after) {
  return [...new Set([...modeMismatches(files, before.head, after.head),
    ...baseModeMismatches(files, before.base, after.base)])].sort();
}

// Extra entries in `current` that are absent from, or differ from, `reference`.
function diffExtras(current, reference) {
  return [...current].filter(([file, change]) => reference.get(file) !== change).map(([file]) => file).sort();
}

// A review of an older head still covers the current head only when the current head
// descends from it and the PR's own change set (relative to its merge base) is identical,
// i.e. intervening commits merely incorporated base-branch history.
function reviewCover(reviewedHead, head, comparisons = {}) {
  if (!reviewedHead) return false;
  if (reviewedHead === head) return true;
  const { ancestry, reviewed, current, reviewedModes, currentModes, reviewedBaseModes, currentBaseModes } = comparisons;
  if (!['ahead'].includes(ancestry?.status)) return false;
  const before = normalizedDiff(reviewed);
  const after = normalizedDiff(current);
  if (before.issue || after.issue || before.files.size !== after.files.size) return false;
  if (diffExtras(after.files, before.files).length !== 0) return false;
  if (![reviewedModes, currentModes, reviewedBaseModes, currentBaseModes].every((value) => value instanceof Map)) {
    return false;
  }
  return changeSetModeMismatches(after.files, { head: reviewedModes, base: reviewedBaseModes },
    { head: currentModes, base: currentBaseModes }).length === 0;
}

// Every other gate already passed. GitHub must agree: clean states merge as-is, and "blocked" is accepted
// only when it is explained by a ruleset approval requirement that external review evidence stands in for,
// with no unverifiable merge rule and no approval already recorded. Anything else fails closed.
function mergeStateExplanation(e) {
  const state = String(e.mergeableState || '').toLowerCase();
  if (['clean', 'has_hooks', 'unstable'].includes(state)) return 'none';
  if (state === 'blocked' && e.approvalRequired === true && e.reviewDecision !== 'APPROVED' &&
      (e.unverifiedRules || []).length === 0) {
    return 'review-approval';
  }
  return null;
}

function decide(evidence, opts = {}) {
  object(evidence, 'evidence');
  const e = evidence;
  const fields = {
    epoch: opts.epoch,
    pr: e.pr,
    lanePr: opts.lanePr ?? null,
    head: e.head,
    baseRef: e.baseRef,
    baseSha: e.baseSha,
    behindBy: e.behindBy,
    strict: e.strict,
    required: e.required,
    githubRequired: e.githubRequired || [],
    testMerge: e.testMerge || [],
    unresolvedThreads: e.unresolvedThreads,
    reviewCoversHead: Boolean(e.reviewCoversHead),
    baseMoved: Boolean(e.baseMoved),
  };
  if (e.merged) {
    if (!opts.expectedBase || !opts.expectedHead) {
      return result('merged-unverified', opts.expectedBase ? 'expected-head-missing' : 'expected-base-missing',
        { ...fields, mergeCommit: e.mergeCommit, parent0: e.parent0 });
    }
    if (e.head !== opts.expectedHead) {
      return result('merged-head-mismatch', 'merged-head-differs-from-admitted',
        { ...fields, expectedHead: opts.expectedHead, mergeCommit: e.mergeCommit, parent0: e.parent0 });
    }
    const baseParentMatches = e.parent0 === opts.expectedBase;
    const decision = baseParentMatches ? 'merged' : 'merged-base-moved';
    return result(decision, baseParentMatches ? 'merged-on-base-parent' : 'merged-parent-does-not-match',
      { ...fields, mergeCommit: e.mergeCommit, parent0: e.parent0, baseParentMatches });
  }
  if (e.closed) return result('blocked', 'closed-unmerged', fields);
  if (e.draft) return result('blocked', 'draft', fields);
  if (e.baseRef !== e.defaultBranch) {
    return result('blocked', 'stacked-not-root', { ...fields, stack: e.stack || [] });
  }
  if (e.crossRepoHead) return result('blocked', 'fork-head', fields);
  if (opts.lanePr !== null && opts.lanePr !== undefined && opts.lanePr !== e.pr) {
    return result('wait-for-lane', 'lane-occupied', fields);
  }
  const holdLabels = new Set((opts.holdLabels || DEFAULT_HOLD_LABELS).map((label) => String(label).toLowerCase()));
  const held = (e.labels || []).filter((label) => holdLabels.has(String(label).toLowerCase()));
  if (held.length) return result('blocked', 'hold-label', { ...fields, holdLabels: held });
  const failed = (e.required || []).filter((check) => check.state === 'failed')
    .map((check) => check.context);
  if (failed.length) return result('blocked', 'required-check-failed', { ...fields, failed });
  // GitHub's own required-check verdict on the exact head (statusCheckRollup.isRequired) must agree.
  const githubFailed = (e.githubRequired || []).filter((check) => check.state === 'failed')
    .map((check) => check.context);
  if (githubFailed.length) {
    return result('blocked', 'github-required-check-failed', { ...fields, githubFailed });
  }
  const testMergeFailed = (e.testMerge || []).filter((check) => check.state === 'failed').map((check) => check.context);
  if (testMergeFailed.length) return result('blocked', 'test-merge-check-failed', { ...fields, testMergeFailed });
  if (e.mergeable === false || e.mergeableState === 'dirty') {
    return result('blocked', 'merge-conflict', { ...fields, mergeable: e.mergeable, mergeableState: e.mergeableState });
  }
  if (e.mergeable !== true || e.mergeableState === 'unknown') {
    return result('wait', 'mergeability-unknown', {
      ...fields, mergeable: e.mergeable, mergeableState: e.mergeableState,
    });
  }
  if (e.unresolvedThreads > 0) {
    return result('blocked', 'unresolved-review-threads', fields);
  }
  if (e.reviewDecision === 'CHANGES_REQUESTED') return result('blocked', 'changes-requested', fields);
  if (opts.lanePr === null || opts.lanePr === undefined || opts.lanePr === 'none') {
    return result('admit', 'lane-available', fields);
  }
  if (!opts.expectedHead || !opts.expectedBase) fail('own lane requires --expected-head and --expected-base');
  if (e.head !== opts.expectedHead) {
    return result('stale', 'head-moved', { ...fields, expectedHead: opts.expectedHead });
  }
  if (e.reviewComparisonIssue) {
    return result('blocked', 'review-compare-incomplete', {
      ...fields, reviewComparisonIssue: e.reviewComparisonIssue,
    });
  }
  if (!e.reviewCoversHead) {
    return result('blocked', 'review-stale', { ...fields, reviewedHead: opts.reviewedHead || null });
  }
  if (e.reviewDecision !== 'APPROVED' && !opts.reviewEvidence) {
    return result('blocked', 'review-evidence-missing', fields);
  }
  const refreshesUsed = integer(opts.refreshesUsed ?? 0, '--refreshes-used');
  const maxRefreshes = integer(opts.maxRefreshes ?? DEFAULT_MAX_REFRESHES, '--max-refreshes');
  if (e.strict && e.behindBy > 0) {
    if (refreshesUsed < maxRefreshes) {
      return result('refresh', 'base-ahead', {
        ...fields, expectedHeadSha: e.head, expectedBaseSha: e.baseSha, refreshesUsed,
      });
    }
    return result('stale', 'refresh-budget-exhausted', { ...fields, refreshesUsed, maxRefreshes });
  }
  // Base moved since admission without a pending lane refresh: re-admission is required, never merge.
  if (e.baseSha !== opts.expectedBase) {
    return result('stale', 'base-moved', { ...fields, expectedBase: opts.expectedBase });
  }
  const pending = [...(e.required || []), ...(e.githubRequired || []), ...(e.testMerge || [])]
    .filter((check) => check.state !== 'success')
    .map((check) => check.context);
  if (pending.length) return result('wait', 'required-check-pending', { ...fields, pending: [...new Set(pending)] });
  const githubBlockedBy = mergeStateExplanation(e);
  if (githubBlockedBy === null) {
    return result('blocked', 'github-merge-state-disagrees', {
      ...fields, mergeableState: e.mergeableState, unverifiedRules: e.unverifiedRules || [],
    });
  }
  return result('merge-ready', 'all-gates-satisfied', {
    ...fields, matchHeadCommit: e.head, reviewEvidence: opts.reviewEvidence || null,
    mergeableState: e.mergeableState, githubBlockedBy,
  });
}

function runGhDefault(args) {
  const result = spawnSync(process.env.WAZA_GH_EXECUTABLE || 'gh', args, {
    encoding: 'utf8',
    shell: false,
    timeout: 120000,
    maxBuffer: 64 * 1024 * 1024,
    env: { ...process.env, GH_PROMPT_DISABLED: '1' },
  });
  if (result.error) return { status: null, stdout: '', stderr: result.error.message };
  return { status: result.status, stdout: result.stdout || '', stderr: result.stderr || '' };
}

function ghJson(runGh, args, label) {
  const response = runGh(args);
  if (!response || response.status !== 0) {
    const detail = String(response?.stderr || response?.stdout || '').trim().slice(0, 4000);
    fail(`gh ${label} failed${response?.status === null ? '' : ` with exit ${response?.status}`}${detail ? `: ${detail}` : ''}`);
  }
  try {
    return JSON.parse(response.stdout);
  } catch (error) {
    fail(`gh ${label} returned invalid JSON: ${error.message}`);
  }
}

function pages(runGh, endpoint, label) {
  const separator = endpoint.includes('?') ? '&' : '?';
  const value = ghJson(runGh,
    ['api', '--paginate', '--slurp', `${endpoint}${separator}per_page=${PAGE_SIZE}`], label);
  if (!Array.isArray(value) || (!value.every(Array.isArray) && !value.every(objectPage =>
    objectPage !== null && typeof objectPage === 'object' && !Array.isArray(objectPage)))) {
    fail(`gh ${label} did not return pages`);
  }
  return value.every(Array.isArray) ? value.flat() : value;
}

function compare(runGh, repo, first, second, label = 'compare') {
  return ghJson(runGh, ['api', `repos/${repo}/compare/${first}...${second}`], label);
}

function fileComparisonIssue(comparison) {
  if (!Array.isArray(comparison?.files)) return 'files are unreadable';
  if (comparison.files.length >= 300) return 'file list reached the 300-file API limit';
  return null;
}

// A GraphQL page without readable pageInfo is a partial read, never the last page.
function nextCursor(pageInfo, label) {
  if (typeof pageInfo?.hasNextPage !== 'boolean') fail(`${label} pageInfo is unreadable`);
  if (!pageInfo.hasNextPage) return null;
  if (typeof pageInfo.endCursor !== 'string' || pageInfo.endCursor.length === 0) {
    fail(`${label} pagination cursor is missing`);
  }
  return pageInfo.endCursor;
}

// filter=all returns every run, not only the latest per name, so each producer is resolved by the caller.
function checkRunsFor(runGh, repo, commit) {
  const checkRuns = pages(runGh, `repos/${repo}/commits/${commit}/check-runs?filter=all`, 'check runs');
  const checkObjects = [];
  let checkTotal = null;
  for (const page of checkRuns) {
    if (!page || !Array.isArray(page.check_runs) || !Number.isSafeInteger(page.total_count)) {
      fail('check-runs response is unreadable');
    }
    checkTotal = page.total_count;
    checkObjects.push(...page.check_runs);
  }
  if (checkTotal !== null && checkObjects.length !== checkTotal) {
    fail(`check-runs read is partial: ${checkObjects.length} of ${checkTotal}`);
  }
  return checkObjects;
}

async function reviewEvidence(runGh, repo, number) {
  const [owner, name] = repoParts(repo);
  const query = `query($owner:String!,$name:String!,$number:Int!,$cursor:String) {
    repository(owner:$owner,name:$name) {
      pullRequest(number:$number) {
        reviewDecision
        reviewThreads(first:100,after:$cursor) {
          pageInfo { hasNextPage endCursor }
          nodes { isResolved }
        }
      }
    }
  }`;
  let cursor = null;
  let unresolved = 0;
  let decision = null;
  let pageCount = 0;
  do {
    const args = ['api', 'graphql', '-f', `query=${query}`, '-f', `owner=${owner}`, '-f', `name=${name}`,
      '-F', `number=${number}`];
    if (cursor !== null) args.push('-f', `cursor=${cursor}`);
    const payload = ghJson(runGh, args, 'review evidence');
    const pr = payload?.data?.repository?.pullRequest;
    if (!pr || !Array.isArray(pr.reviewThreads?.nodes) ||
        !pr.reviewThreads.nodes.every((thread) => typeof thread?.isResolved === 'boolean')) {
      fail('reviewThreads response is unreadable');
    }
    if (!('reviewDecision' in pr) || (pageCount > 0 && pr.reviewDecision !== decision)) {
      fail('reviewDecision is unreadable or changed between pages');
    }
    decision = pr.reviewDecision;
    unresolved += pr.reviewThreads.nodes.filter((thread) => thread?.isResolved === false).length;
    cursor = nextCursor(pr.reviewThreads.pageInfo, 'reviewThreads');
    pageCount += 1;
    if (pageCount > 1000) fail('reviewThreads pagination did not terminate');
  } while (cursor);
  return { reviewDecision: decision, unresolvedThreads: unresolved };
}

const ROLLUP_SUCCESS = new Set(['SUCCESS', 'NEUTRAL']);
const ROLLUP_PENDING = new Set(['QUEUED', 'IN_PROGRESS', 'PENDING', 'WAITING', 'REQUESTED', 'EXPECTED']);

function rollupState(node) {
  if (node.__typename === 'CheckRun') {
    if (node.status !== 'COMPLETED') return ROLLUP_PENDING.has(node.status) ? 'pending' : 'failed';
    return ROLLUP_SUCCESS.has(node.conclusion) ? 'success' : 'failed';
  }
  if (node.state === 'SUCCESS') return 'success';
  return ROLLUP_PENDING.has(node.state) ? 'pending' : 'failed';
}

// GitHub's own view of which contexts on the exact head are required for this PR, read completely.
async function requiredRollup(runGh, repo, number, head) {
  const [owner, name] = repoParts(repo);
  const query = `query($owner:String!,$name:String!,$number:Int!,$head:GitObjectID!,$cursor:String) {
    repository(owner:$owner,name:$name) {
      object(oid:$head) {
        ... on Commit {
          oid
          statusCheckRollup {
            contexts(first:100,after:$cursor) {
              pageInfo { hasNextPage endCursor }
              nodes {
                __typename
                ... on CheckRun { name status conclusion isRequired(pullRequestNumber:$number) }
                ... on StatusContext { context state isRequired(pullRequestNumber:$number) }
              }
            }
          }
        }
      }
    }
  }`;
  const required = [];
  let cursor = null;
  let pageCount = 0;
  do {
    const args = ['api', 'graphql', '-f', `query=${query}`, '-f', `owner=${owner}`, '-f', `name=${name}`,
      '-F', `number=${number}`, '-f', `head=${head}`];
    if (cursor !== null) args.push('-f', `cursor=${cursor}`);
    const commit = ghJson(runGh, args, 'required check rollup')?.data?.repository?.object;
    if (!commit || String(commit.oid || '').toLowerCase() !== head) fail('required check rollup head is unreadable');
    if (commit.statusCheckRollup === null) return required;
    const contexts = commit.statusCheckRollup?.contexts;
    if (!Array.isArray(contexts?.nodes)) fail('required check rollup is unreadable');
    for (const node of contexts.nodes) {
      if (typeof node?.isRequired !== 'boolean') fail('required check rollup entry is unreadable');
      if (!node.isRequired) continue;
      const context = node.__typename === 'CheckRun' ? node.name : node.context;
      if (typeof context !== 'string') fail('required check rollup entry is unreadable');
      required.push({ context, state: rollupState(node) });
    }
    cursor = nextCursor(contexts.pageInfo, 'required check rollup');
    pageCount += 1;
    if (pageCount > 1000) fail('required check rollup pagination did not terminate');
  } while (cursor);
  return required;
}

function parseOptions(args, command) {
  const opts = {};
  opts.holdLabels = [...DEFAULT_HOLD_LABELS];
  for (let index = 0; index < args.length; index += 1) {
    const key = args[index];
    const next = args[index + 1];
    if (!key.startsWith('--') || next === undefined || next.startsWith('--')) fail(`missing value after ${key}`);
    index += 1;
    if (key === '--repo') opts.repo = next.replace(/\/$/, '');
    else if (key === '--pr') opts.pr = integer(next, '--pr', 1);
    else if (key === '--epoch') opts.epoch = integer(next, '--epoch');
    else if (key === '--lane-pr') opts.lanePr = next === 'none' ? null : integer(next, '--lane-pr', 1);
    else if (key === '--expected-head') opts.expectedHead = sha(next, '--expected-head');
    else if (key === '--expected-base') opts.expectedBase = sha(next, '--expected-base');
    else if (key === '--reviewed-head') opts.reviewedHead = sha(next, '--reviewed-head');
    else if (key === '--review-evidence') opts.reviewEvidence = next;
    else if (key === '--refreshes-used') opts.refreshesUsed = integer(next, '--refreshes-used');
    else if (key === '--max-refreshes') opts.maxRefreshes = integer(next, '--max-refreshes', 1);
    else if (key === '--hold-label') opts.holdLabels.push(next);
    else if (command === 'stack' && key === '--parent-head') opts.parentHead = sha(next, '--parent-head');
    else if (command === 'stack' && key === '--parent-pr') opts.parentPr = integer(next, '--parent-pr', 1);
    else if (command === 'stack' && key === '--retarget-from') opts.retargetFrom = sha(next, '--retarget-from');
    else if (command === 'stack' && key === '--retarget-head') opts.retargetHead = sha(next, '--retarget-head');
    else fail(`unknown option ${key}`);
  }
  if (!opts.repo || !opts.pr) fail('--repo and --pr are required');
  repoParts(opts.repo);
  if (command === 'evaluate' && opts.epoch === undefined) fail('--epoch is required for evaluate');
  if (opts.retargetFrom && !opts.parentPr) fail('--retarget-from requires --parent-pr');
  if (Boolean(opts.retargetFrom) !== Boolean(opts.retargetHead)) {
    fail('--retarget-from and --retarget-head must be given together');
  }
  return opts;
}

// Fields that gate merging must be present: a missing draft, merged, state or label list is a partial read.
function readablePullRequest(pr) {
  object(pr, 'pull request');
  if (!['open', 'closed'].includes(pr.state)) fail('pull request state is unreadable');
  if (typeof pr.draft !== 'boolean' || typeof pr.merged !== 'boolean') fail('pull request draft/merged is unreadable');
  if (!Array.isArray(pr.labels) || !pr.labels.every((label) => typeof label?.name === 'string')) {
    fail('pull request labels are unreadable');
  }
  return pr;
}

async function pullRequest(runGh, repo, number, label = 'pull request') {
  return ghJson(runGh, ['api', `repos/${repo}/pulls/${number}`], label);
}

async function stackWalk(runGh, requested) {
  const repository = ghJson(runGh, ['api', `repos/${requested.repo}`], 'repository');
  const opts = { ...requested, repo: canonicalRepo(repository, requested.repo) };
  const defaultBranch = repository.default_branch;
  if (typeof defaultBranch !== 'string' || !defaultBranch) fail('repository default_branch is unreadable');
  const root = await pullRequest(runGh, opts.repo, opts.pr);
  const chain = [];
  if (opts.retargetFrom) {
    // Post-retarget validation applies only to a same-repo child that now targets the default branch;
    // a fork head is dependency-only and is never validated as a native retarget.
    const rootEntry = [{ pr: root.number, headRef: root.head?.ref, headSha: root.head?.sha, baseRef: root.base?.ref }];
    if (!sameRepo(root.head?.repo?.full_name, opts.repo)) {
      return { kind: 'dependency-only', ok: false, reason: 'retarget-not-native', chain: rootEntry };
    }
    if (root.base?.ref !== defaultBranch) {
      return { kind: 'native-stack', ok: false, reason: 'not-retargeted', chain: rootEntry };
    }
  }
  const visited = new Set();
  let current = root;
  let immediate = true;
  while (true) {
    const currentNumber = integer(current.number, 'pull request number', 1);
    if (visited.has(currentNumber)) return result('blocked', 'cycle', { kind: 'native-stack', ok: false, chain });
    visited.add(currentNumber);
    if (chain.length >= DEFAULT_MAX_STACK_DEPTH) {
      return result('blocked', 'stack-depth-exceeded', { kind: 'native-stack', ok: false, chain });
    }
    const headRepo = current.head?.repo?.full_name;
    const headRef = current.head?.ref;
    const headSha = current.head?.sha;
    const baseRef = current.base?.ref;
    if (!headRepo || !headRef || !headSha || !baseRef) fail('pull request head/base is unreadable');
    chain.push({ pr: currentNumber, headRef, headSha, baseRef });
    if (!sameRepo(headRepo, opts.repo)) return result('dependency-only', 'fork-head', {
      kind: 'dependency-only', ok: true, reason: 'fork-head', chain,
    });
    if (baseRef === defaultBranch) break;
    const candidates = pages(runGh, `repos/${opts.repo}/pulls?state=open`, 'open pull requests')
      .filter((pr) => sameRepo(pr.head?.repo?.full_name, opts.repo) && pr.head?.ref === baseRef);
    if (candidates.length === 0) return { kind: 'native-stack', ok: false, reason: 'orphan', chain };
    if (candidates.length !== 1) return {
      kind: 'native-stack', ok: false, reason: 'ambiguous-parent', candidates: candidates.map((pr) => pr.number), chain,
    };
    if (immediate && opts.parentHead && String(candidates[0].head?.sha || '').toLowerCase() !== opts.parentHead) {
      return { kind: 'native-stack', ok: false, reason: 'parent-moved', chain,
        expectedParentHead: opts.parentHead, parentHead: candidates[0].head?.sha || null };
    }
    current = candidates[0];
    immediate = false;
  }
  if (opts.retargetFrom) {
    const ref = ghJson(runGh, ['api', `repos/${opts.repo}/git/ref/heads/${encodeURIComponent(defaultBranch)}`], 'default branch');
    const defaultSha = ref.object?.sha;
    if (!defaultSha) fail('default branch SHA is unreadable');
    const rootHead = sha(root.head.sha, 'pull request head SHA');
    const currentComparison = compare(runGh, opts.repo, sha(defaultSha, 'default branch SHA'), rootHead, 'retarget current');
    // Pin the reviewed pre-retarget change set (old parent...old child head) so a later push that
    // drops child changes cannot remove them from both sides of the comparison.
    const priorComparison = compare(runGh, opts.repo, opts.retargetFrom, opts.retargetHead, 'retarget source');
    const currentDiff = normalizedDiff(currentComparison);
    const priorDiff = normalizedDiff(priorComparison);
    if (currentDiff.issue || priorDiff.issue) {
      return {
        kind: 'native-stack', ok: false, reason: 'retarget-compare-incomplete',
        comparisonIssue: { current: currentDiff.issue, prior: priorDiff.issue }, chain,
      };
    }
    const extras = diffExtras(currentDiff.files, priorDiff.files);
    const missing = diffExtras(priorDiff.files, currentDiff.files);
    if (extras.length || missing.length) return {
      kind: 'native-stack', ok: false, reason: 'retarget-diff-mismatch', extras, missing, chain,
    };
    const trees = changeSetModes(runGh, opts.repo, [['prior', priorComparison, opts.retargetHead],
      ['current', currentComparison, rootHead]]);
    if (trees.issue) {
      return { kind: 'native-stack', ok: false, reason: 'retarget-compare-incomplete',
        comparisonIssue: { modes: trees.issue }, chain };
    }
    // Mode or content (blob) of a changed file differs on either side, e.g. an upstream edit outside the hunks.
    const entryChanged = changeSetModeMismatches(currentDiff.files, trees.modes.prior, trees.modes.current);
    if (entryChanged.length) return {
      kind: 'native-stack', ok: false, reason: 'retarget-diff-mismatch', extras: [], missing: [], entryChanged, chain,
    };
  }
  if (opts.parentPr) {
    const parent = await pullRequest(runGh, opts.repo, opts.parentPr, 'parent pull request');
    if (!parent.merged && root.base?.ref === defaultBranch) {
      return {
        kind: 'native-stack', ok: false, reason: 'parent-not-landed',
        parentPr: parent.number, parentMerged: false, chain,
      };
    }
    if (parent.merged) {
      const ref = ghJson(runGh, ['api', `repos/${opts.repo}/git/ref/heads/${encodeURIComponent(defaultBranch)}`], 'default branch');
      const comparison = compare(runGh, opts.repo, sha(parent.merge_commit_sha, 'parent merge commit'),
        sha(ref.object?.sha, 'default branch SHA'), 'parent ancestry');
      if (!['identical', 'ahead'].includes(comparison.status)) {
        return {
          kind: 'native-stack', ok: false, reason: 'parent-not-landed',
          parentPr: parent.number, parentMerged: true, mergeCommit: parent.merge_commit_sha,
          defaultContainsParent: false, chain,
        };
      }
      return { kind: chain.length > 1 ? 'native-stack' : 'independent', ok: true,
        reason: 'parent-landed', parentPr: parent.number, parentMerged: true,
        mergeCommit: parent.merge_commit_sha, defaultContainsParent: true, chain };
    }
  }
  const native = chain.length > 1;
  return { kind: native ? 'native-stack' : 'independent', ok: true,
    reason: native ? 'stack-ok' : 'independent', chain };
}

async function evaluate(runGh, requested) {
  const repository = ghJson(runGh, ['api', `repos/${requested.repo}`], 'repository');
  const opts = { ...requested, repo: canonicalRepo(repository, requested.repo) };
  const pr = await pullRequest(runGh, opts.repo, opts.pr);
  const defaultBranch = repository.default_branch;
  const baseRef = pr.base?.ref;
  if (typeof defaultBranch !== 'string' || typeof baseRef !== 'string') fail('repository or PR refs are unreadable');
  readablePullRequest(pr);
  const head = sha(pr.head?.sha, 'pull request head SHA');
  const stacked = pr.state === 'open' && baseRef !== defaultBranch;
  if (stacked || pr.draft || (pr.state === 'closed' && !pr.merged)) {
    return decide({
      pr: opts.pr,
      merged: Boolean(pr.merged),
      mergeCommit: pr.merge_commit_sha ? sha(pr.merge_commit_sha, 'merge commit SHA') : null,
      parent0: null,
      closed: pr.state === 'closed' && !pr.merged,
      draft: Boolean(pr.draft),
      defaultBranch,
      baseRef,
      baseSha: pr.base?.sha ? sha(pr.base.sha, 'pull request base SHA') : null,
      head,
      behindBy: 0,
      strict: undefined,
      required: [],
      unresolvedThreads: 0,
      reviewDecision: null,
      labels: (pr.labels || []).map((label) => label.name),
      mergeable: pr.mergeable,
      mergeableState: pr.mergeable_state,
      crossRepoHead: !sameRepo(pr.head?.repo?.full_name, opts.repo),
      reviewCoversHead: false,
      baseMoved: false,
      stack: [],
    }, opts);
  }
  // The branch-rules endpoint is paginated; a later page can carry another required_status_checks rule.
  const rules = pages(runGh, `repos/${opts.repo}/rules/branches/${encodeURIComponent(baseRef)}`, 'branch rules');
  const requirements = requiredCheckRequirements(rules);
  const strict = ruleStrict(rules);
  const base = ghJson(runGh,
    ['api', `repos/${opts.repo}/git/ref/heads/${encodeURIComponent(baseRef)}`], 'base branch');
  const baseSha = sha(base.object?.sha, 'base branch SHA');
  const comparison = compare(runGh, opts.repo, baseSha, head);
  const checkObjects = checkRunsFor(runGh, opts.repo, head);
  // The full status list (not the combined endpoint's first page) carries every status with its id.
  const statuses = pages(runGh, `repos/${opts.repo}/commits/${head}/statuses`, 'commit statuses');
  const githubRequired = await requiredRollup(runGh, opts.repo, opts.pr, head);
  // GitHub also requires a required context reported on the test merge commit to pass.
  let testMerge = [];
  if (pr.state === 'open' && pr.mergeable === true) {
    const mergeSha = sha(pr.merge_commit_sha, 'test merge commit SHA');
    const mergeChecks = checkRunsFor(runGh, opts.repo, mergeSha);
    const mergeStatuses = pages(runGh, `repos/${opts.repo}/commits/${mergeSha}/statuses`, 'test merge statuses');
    testMerge = summarizeChecks(requirements, mergeChecks, mergeStatuses).filter((check) => check.state !== 'missing');
  }
  const reviews = await reviewEvidence(runGh, opts.repo, opts.pr);
  let reviewComparisons = null;
  let reviewComparisonIssue = null;
  if (opts.reviewedHead && opts.reviewedHead !== head) {
    reviewComparisons = {
      ancestry: compare(runGh, opts.repo, opts.reviewedHead, head, 'review ancestry'),
      reviewed: compare(runGh, opts.repo, baseSha, opts.reviewedHead, 'reviewed change set'),
      current: comparison,
    };
    const reviewedDiff = normalizedDiff(reviewComparisons.reviewed);
    const currentDiff = normalizedDiff(comparison);
    reviewComparisonIssue = reviewedDiff.issue || currentDiff.issue;
    // Modes matter only when the patches already match; a patch difference is conclusive on its own.
    const patchesMatch = !reviewComparisonIssue && reviewedDiff.files.size === currentDiff.files.size &&
      diffExtras(currentDiff.files, reviewedDiff.files).length === 0;
    if (patchesMatch) {
      const trees = changeSetModes(runGh, opts.repo, [['reviewed', reviewComparisons.reviewed, opts.reviewedHead],
        ['current', comparison, head]]);
      reviewComparisonIssue = trees.issue;
      if (!trees.issue) {
        reviewComparisons.reviewedModes = trees.modes.reviewed.head;
        reviewComparisons.reviewedBaseModes = trees.modes.reviewed.base;
        reviewComparisons.currentModes = trees.modes.current.head;
        reviewComparisons.currentBaseModes = trees.modes.current.base;
      }
    }
  }
  let stack = [];
  if (pr.base?.ref !== defaultBranch && pr.state === 'open') {
    stack = (await stackWalk(runGh, { repo: opts.repo, pr: opts.pr })).chain || [];
  }
  const evidence = {
    pr: opts.pr,
    merged: Boolean(pr.merged),
    mergeCommit: pr.merge_commit_sha ? sha(pr.merge_commit_sha, 'merge commit SHA') : null,
    parent0: null,
    closed: pr.state === 'closed' && !pr.merged,
    draft: Boolean(pr.draft),
    defaultBranch,
    baseRef,
    baseSha,
    head,
    behindBy: integer(comparison.behind_by, 'compare behind_by'),
    strict,
    required: summarizeChecks(requirements, checkObjects, statuses),
    githubRequired,
    testMerge,
    approvalRequired: approvalRequired(rules),
    unverifiedRules: unverifiedMergeRules(rules),
    unresolvedThreads: reviews.unresolvedThreads,
    reviewDecision: reviews.reviewDecision,
    labels: (pr.labels || []).map((label) => label.name),
    mergeable: pr.mergeable,
    mergeableState: pr.mergeable_state,
    crossRepoHead: !sameRepo(pr.head?.repo?.full_name, opts.repo),
    reviewCoversHead: reviewCover(opts.reviewedHead, head, reviewComparisons || {}),
    reviewComparisonIssue,
    baseMoved: Boolean(opts.expectedBase && opts.expectedBase !== baseSha),
    stack,
  };
  if (pr.merged && pr.merge_commit_sha) {
    const commit = ghJson(runGh, ['api', `repos/${opts.repo}/git/commits/${pr.merge_commit_sha}`], 'merge commit');
    evidence.parent0 = commit.parents?.[0]?.sha ? sha(commit.parents[0].sha, 'merge commit parent') : null;
  }
  return decide(evidence, opts);
}

async function main(argv, deps = {}) {
  const runGh = deps.runGh || runGhDefault;
  const command = argv[0];
  if (!['evaluate', 'stack'].includes(command)) {
    fail('Usage: merge-lane.cjs evaluate ... | stack ...');
  }
  const opts = parseOptions(argv.slice(1), command);
  const output = command === 'evaluate' ? await evaluate(runGh, opts) : await stackWalk(runGh, opts);
  const exitCode = output.ok === false || ['wait', 'wait-for-lane', 'blocked', 'stale',
    'merged-base-moved', 'merged-unverified', 'merged-head-mismatch'].includes(output.decision) ? 2 : 0;
  return { output, exitCode };
}

if (require.main === module) {
  main(process.argv.slice(2)).then(({ output, exitCode }) => {
    process.stdout.write(`${JSON.stringify(output)}\n`);
    process.exitCode = exitCode;
  }).catch((error) => {
    process.stdout.write(`${JSON.stringify({ decision: 'error', reason: error.message })}\n`);
    process.exitCode = 1;
  });
}

module.exports = {
  decide,
  main,
  requiredContexts,
  reviewCover,
  stackWalk,
  summarizeChecks,
};
