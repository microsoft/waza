#!/usr/bin/env node
'use strict';

const crypto = require('node:crypto');
const fs = require('node:fs');
const path = require('node:path');
const { execFileSync } = require('node:child_process');

const SCHEMA = 'waza.pr-feedback-reflection/v1';
const COMMENT_MARKER = 'waza:pr-feedback-reflection:v1';
const FOLLOWUP_MARKER = 'waza:pr-feedback-followup:v1';
const STABLE_TAG = /^v(0|[1-9]\d*)\.(0|[1-9]\d*)\.(0|[1-9]\d*)$/;
const REPOSITORY = /^[A-Za-z0-9_.-]+\/[A-Za-z0-9_.-]+$/;
const MAX_EXCERPT = 160;
const MAX_FOLLOWUPS = 3;
const FOLLOWUP_ASK = 'Add an executable check that fails on the recurring condition before the next release.';
const CHECK_ROLLUP_STATES = new Set(['EXPECTED', 'ERROR', 'FAILURE', 'PENDING', 'SUCCESS']);
const AUTOMATION_LOGIN = 'github-actions[bot]';
const AUTOMATION_SOURCE = 'github-actions';
const AUTOMATION_WORKFLOW = '.github/workflows/pr-feedback-reflection.yml';

function requireValue(condition, message) {
  if (!condition) throw new Error(message);
}

function object(value) {
  return value !== null && typeof value === 'object' && !Array.isArray(value);
}

function parseJSON(value, label) {
  try {
    const parsed = JSON.parse(value);
    requireValue(parsed !== undefined, `Missing ${label}`);
    return parsed;
  } catch (error) {
    if (error.message.startsWith('Missing ')) throw error;
    throw new Error(`Invalid ${label}: ${error.message}`);
  }
}

function stableTag(tag) {
  const match = STABLE_TAG.exec(tag || '');
  requireValue(match, `Tag must be a stable semver vX.Y.Z tag: ${tag || '<missing>'}`);
  return match.slice(1).map(Number);
}

function repositoryParts(repository) {
  requireValue(REPOSITORY.test(repository || ''), `Invalid repository: ${repository || '<missing>'}`);
  const [owner, name] = repository.split('/');
  return { owner, name };
}

function compareSemver(left, right) {
  const a = stableTag(left);
  const b = stableTag(right);
  for (let index = 0; index < 3; index += 1) {
    if (a[index] !== b[index]) return a[index] - b[index];
  }
  return 0;
}

function selectPreviousTag(tags, tag) {
  stableTag(tag);
  const candidates = [...new Set(tags.filter((candidate) => STABLE_TAG.test(candidate)))]
    .filter((candidate) => compareSemver(candidate, tag) < 0)
    .sort(compareSemver);
  requireValue(candidates.length > 0, `No prior stable semver tag exists before ${tag}`);
  return candidates[candidates.length - 1];
}

function sanitizeExcerpt(text) {
  if (typeof text !== 'string') return '';
  return text
    .replace(/```[\s\S]*?```/g, ' code omitted ')
    .replace(/<[^>]*>/g, ' ')
    .replace(/!\[[^\]]*]\([^)]*\)/g, ' image ')
    .replace(/\[([^\]]+)]\([^)]*\)/g, '$1')
    .replace(/https?:\/\/\S+/gi, ' link omitted ')
    .replace(/@[A-Za-z0-9_.-]+/g, ' mention omitted ')
    .replace(/[`$\\{}\[\]]/g, ' ')
    .replace(/[^\x20-\x7e]+/g, ' ')
    .replace(/\s+/g, ' ')
    .trim()
    .slice(0, MAX_EXCERPT);
}

function safeURL(url, repository) {
  if (typeof url !== 'string') return '';
  const prefix = `https://github.com/${repository}/`;
  if (!url.startsWith(prefix) || url.includes('\0') || /[\r\n]/.test(url)) return '';
  return url;
}

function loadTaxonomy(file) {
  const taxonomy = parseJSON(fs.readFileSync(file, 'utf8'), 'taxonomy JSON');
  requireValue(object(taxonomy) && taxonomy.version === 1 && Array.isArray(taxonomy.patterns), 'Invalid taxonomy schema');
  const ids = new Set();
  return taxonomy.patterns.map((pattern) => {
    requireValue(object(pattern) && /^[a-z0-9-]+$/.test(pattern.id) && !ids.has(pattern.id), 'Invalid or duplicate pattern ID');
    ids.add(pattern.id);
    requireValue(typeof pattern.title === 'string' && typeof pattern.owner === 'string' &&
      (pattern.check === null || typeof pattern.check === 'string') && typeof pattern.regex === 'string',
    `Invalid pattern ${pattern.id}`);
    let regex;
    try {
      regex = new RegExp(pattern.regex, 'i');
    } catch (error) {
      throw new Error(`Invalid pattern regex ${pattern.id}: ${error.message}`);
    }
    return { ...pattern, regex };
  });
}

function fingerprint(repository, patternID) {
  // Release-independent so a pattern that recurs across releases reuses one open issue.
  return crypto.createHash('sha256')
    .update(`${repository}\0${patternID}`)
    .digest('hex')
    .slice(0, 20);
}

function commentMarker(tag) {
  return `<!-- ${COMMENT_MARKER} tag=${tag} -->`;
}

function followupMarker(value) {
  return `<!-- ${FOLLOWUP_MARKER} fingerprint=${value} -->`;
}

function squashPull(subject) {
  const match = /\(#([1-9]\d*)\)\s*$/.exec(subject || '');
  return match ? Number(match[1]) : null;
}

function ghJSON(io, endpoint, method = 'GET', body) {
  const args = ['api', '--hostname', 'github.com'];
  if (method !== 'GET') args.push('--method', method);
  args.push(endpoint);
  let input;
  if (body !== undefined) {
    args.push('--input', '-');
    input = JSON.stringify(body);
  }
  const stdout = io.execFileSync('gh', args, {
    encoding: 'utf8',
    maxBuffer: 64 * 1024 * 1024,
    input,
  });
  return parseJSON(stdout, `GitHub response for ${endpoint}`);
}

function ghPages(io, endpoint) {
  const stdout = io.execFileSync('gh', ['api', '--hostname', 'github.com', '--paginate', '--slurp', endpoint], {
    encoding: 'utf8',
    maxBuffer: 128 * 1024 * 1024,
  });
  const pages = parseJSON(stdout, `GitHub pages for ${endpoint}`);
  requireValue(Array.isArray(pages), `Invalid paginated response for ${endpoint}`);
  return pages;
}

function restList(io, endpoint) {
  return ghPages(io, endpoint).flatMap((page) => {
    requireValue(Array.isArray(page), `Invalid REST page for ${endpoint}`);
    return page;
  });
}

function graphqlPage(io, query, variables) {
  const stdout = io.execFileSync('gh', [
    'api', 'graphql',
    '-f', `query=${query}`,
    ...Object.entries(variables)
      .filter(([, value]) => value !== null)
      .flatMap(([key, value]) => ['-F', `${key}=${String(value)}`]),
  ], { encoding: 'utf8', maxBuffer: 64 * 1024 * 1024 });
  const result = parseJSON(stdout, 'GraphQL response');
  requireValue(!result.errors, 'GraphQL query failed');
  requireValue(object(result.data), 'GraphQL response omitted data');
  return result.data;
}

function graphqlConnection(io, query, variables, select) {
  const nodes = [];
  let cursor = null;
  do {
    const data = graphqlPage(io, query, { ...variables, cursor });
    const selected = select(data);
    requireValue(object(selected) && Array.isArray(selected.nodes) && object(selected.pageInfo), 'Invalid GraphQL connection');
    nodes.push(...selected.nodes);
    requireValue(typeof selected.pageInfo.hasNextPage === 'boolean', 'GraphQL pageInfo is incomplete');
    cursor = selected.pageInfo.hasNextPage ? selected.pageInfo.endCursor : null;
    requireValue(!selected.pageInfo.hasNextPage || typeof cursor === 'string' && cursor.length > 0,
      'GraphQL next page omitted endCursor');
  } while (cursor !== null);
  return nodes;
}

function fetchPullRequest(io, repository, number) {
  const { owner, name } = repositoryParts(repository);
  const metadataQuery = [
    'query($owner:String!,$name:String!,$number:Int!){',
    'repository(owner:$owner,name:$name){pullRequest(number:$number){',
    'number url author{login} body headRefOid',
    '}}}',
  ].join('');
  const metadata = graphqlPage(io, metadataQuery, { owner, name, number })
    .repository?.pullRequest;
  requireValue(object(metadata) && metadata.number === number, `Missing PR #${number}`);

  const threadsQuery = [
    'query($owner:String!,$name:String!,$number:Int!,$cursor:String){',
    'repository(owner:$owner,name:$name){pullRequest(number:$number){',
    'reviewThreads(first:100,after:$cursor){nodes{isResolved comments(first:1){nodes{body url author{login} path}}}',
    'pageInfo{hasNextPage endCursor}}}}}',
  ].join('');
  const threads = graphqlConnection(io, threadsQuery, { owner, name, number },
    (data) => data.repository.pullRequest.reviewThreads);

  const reviewsQuery = [
    'query($owner:String!,$name:String!,$number:Int!,$cursor:String){',
    'repository(owner:$owner,name:$name){pullRequest(number:$number){',
    'reviews(first:100,after:$cursor){nodes{body url author{login}}',
    'pageInfo{hasNextPage endCursor}}}}}',
  ].join('');
  const reviews = graphqlConnection(io, reviewsQuery, { owner, name, number },
    (data) => data.repository.pullRequest.reviews);

  const commentsQuery = [
    'query($owner:String!,$name:String!,$number:Int!,$cursor:String){',
    'repository(owner:$owner,name:$name){pullRequest(number:$number){',
    'comments(first:100,after:$cursor){nodes{body url author{login}}',
    'pageInfo{hasNextPage endCursor}}}}}',
  ].join('');
  const comments = graphqlConnection(io, commentsQuery, { owner, name, number },
    (data) => data.repository.pullRequest.comments);

  const commitsQuery = [
    'query($owner:String!,$name:String!,$number:Int!,$cursor:String){',
    'repository(owner:$owner,name:$name){pullRequest(number:$number){',
    'commits(first:100,after:$cursor){nodes{commit{oid statusCheckRollup{state}}}',
    'pageInfo{hasNextPage endCursor}}}}}',
  ].join('');
  const commits = graphqlConnection(io, commitsQuery, { owner, name, number },
    (data) => data.repository.pullRequest.commits);

  return { ...metadata, reviewThreads: threads, reviews, issueComments: comments, commits };
}

function textRecords(pr, repository) {
  const records = [];
  const add = (kind, body, url, author) => {
    const clean = typeof body === 'string' ? body.trim() : '';
    if (!clean) return;
    records.push({ kind, body: clean, url: safeURL(url, repository), author: author || null });
  };
  // PR bodies are author narrative, not review feedback; classifying them inflated counts.
  for (const thread of pr.reviewThreads) {
    const first = thread.comments?.nodes?.[0];
    if (first) add('review_thread', first.body, first.url, first.author?.login);
  }
  for (const review of pr.reviews) add('review', review.body, review.url, review.author?.login);
  for (const comment of pr.issueComments) add('issue_comment', comment.body, comment.url, comment.author?.login);
  return records;
}

function classify(records, patterns) {
  const matches = patterns.map((pattern) => ({
    id: pattern.id,
    title: pattern.title,
    owner: pattern.owner,
    check: pattern.check,
    count: 0,
    pull_requests: [],
    examples: [],
  }));
  const byID = new Map(matches.map((pattern) => [pattern.id, pattern]));
  let unclassified = 0;
  const unclassifiedExamples = [];
  for (const record of records) {
    const matched = patterns.filter((pattern) => pattern.regex.test(record.body));
    if (matched.length === 0) {
      unclassified += 1;
      if (unclassifiedExamples.length < 3) {
        const excerpt = sanitizeExcerpt(record.body);
        if (excerpt) unclassifiedExamples.push({ pr: record.pr, url: record.url, excerpt });
      }
      continue;
    }
    for (const pattern of matched) {
      const result = byID.get(pattern.id);
      result.count += 1;
      if (!result.pull_requests.includes(record.pr)) result.pull_requests.push(record.pr);
      if (result.examples.length < 3) {
        const excerpt = sanitizeExcerpt(record.body);
        if (excerpt) result.examples.push({ pr: record.pr, url: record.url, excerpt });
      }
    }
  }
  return { matches, unclassified: { count: unclassified, examples: unclassifiedExamples } };
}

function commitCheckEvidence(pr) {
  requireValue(Array.isArray(pr.commits), `PR #${pr.number} omitted commits`);
  requireValue(typeof pr.headRefOid === 'string' && pr.headRefOid.length > 0,
    `PR #${pr.number} omitted headRefOid`);
  let missing = 0;
  let incomplete = 0;
  let failing = 0;
  for (const node of pr.commits) {
    const commit = node?.commit;
    requireValue(object(commit) && typeof commit.oid === 'string' && commit.oid.length > 0,
      `PR #${pr.number} commit omitted oid`);
    if (commit.oid === pr.headRefOid) continue;
    if (!Object.hasOwn(commit, 'statusCheckRollup') || commit.statusCheckRollup === null) {
      missing += 1;
      continue;
    }
    if (!object(commit.statusCheckRollup) ||
      !CHECK_ROLLUP_STATES.has(commit.statusCheckRollup.state)) {
      incomplete += 1;
      continue;
    }
    if (['ERROR', 'FAILURE'].includes(commit.statusCheckRollup.state)) failing += 1;
  }
  return {
    failing: missing > 0 || incomplete > 0 ? null : failing,
    missing,
    incomplete,
  };
}

function buildReflection(input) {
  const {
    repository, tag, previousTag, patterns, pullRequests, compareCommits, commitPullLookups,
  } = input;
  repositoryParts(repository);
  stableTag(tag);
  stableTag(previousTag);
  const records = [];
  const coverage = {
    commits_compared: compareCommits.length,
    commit_pull_lookups: commitPullLookups,
    pull_requests: pullRequests.length,
    dependabot_pull_requests: 0,
    analyzed_pull_requests: 0,
    review_threads: 0,
    resolved_review_threads: 0,
    review_bodies: 0,
    issue_comments: 0,
    non_final_commits_with_failing_checks: 0,
    non_final_commits_with_missing_checks: 0,
    non_final_commits_with_incomplete_checks: 0,
  };
  let checkEvidenceIncomplete = false;
  for (const pr of pullRequests) {
    const dependency = /^dependabot(?:\[bot\])?$/i.test(pr.author?.login || '');
    coverage.review_threads += pr.reviewThreads.length;
    coverage.resolved_review_threads += pr.reviewThreads.filter((thread) => thread.isResolved === true).length;
    coverage.review_bodies += pr.reviews.filter((review) => typeof review.body === 'string' && review.body.trim()).length;
    coverage.issue_comments += pr.issueComments.length;
    const evidence = commitCheckEvidence(pr);
    if (evidence.failing === null) {
      checkEvidenceIncomplete = true;
    } else if (!checkEvidenceIncomplete) {
      coverage.non_final_commits_with_failing_checks += evidence.failing;
    }
    coverage.non_final_commits_with_missing_checks += evidence.missing;
    coverage.non_final_commits_with_incomplete_checks += evidence.incomplete;
    if (dependency) {
      coverage.dependabot_pull_requests += 1;
      continue;
    }
    coverage.analyzed_pull_requests += 1;
    records.push(...textRecords(pr, repository).map((record) => ({ ...record, pr: pr.number })));
  }
  if (checkEvidenceIncomplete) coverage.non_final_commits_with_failing_checks = null;
  const classified = classify(records, patterns);
  const patternResults = classified.matches.map((pattern) => ({
    ...pattern,
    pull_requests: [...pattern.pull_requests].sort((a, b) => a - b),
    recurring: pattern.pull_requests.length >= 3,
    needs_check: pattern.pull_requests.length >= 3 && pattern.check === null,
  }));
  const followups = patternResults
    .filter((pattern) => pattern.needs_check)
    .sort((left, right) => right.pull_requests.length - left.pull_requests.length ||
      left.id.localeCompare(right.id))
    .slice(0, MAX_FOLLOWUPS)
    .map((pattern) => {
      const id = fingerprint(repository, pattern.id);
      return {
        fingerprint: id,
        pattern_id: pattern.id,
        title: pattern.title,
        owner: pattern.owner,
        release: tag,
        pull_requests: pattern.pull_requests,
        evidence_urls: [...new Set(pattern.examples.map((example) => example.url).filter(Boolean))].slice(0, 3),
        ask: FOLLOWUP_ASK,
      };
    });
  const reflection = {
    schema: SCHEMA,
    repository,
    tag,
    previous_tag: previousTag,
    range: `${previousTag}...${tag}`,
    coverage,
    patterns: patternResults,
    unclassified: classified.unclassified,
    followups,
    publication: {
      requested: false,
      tracker: null,
      comment: null,
      issues: [],
    },
    actions: [],
  };
  reflection.markdown = renderMarkdown(reflection);
  return reflection;
}

function renderMarkdown(reflection) {
  const failingChecks = reflection.coverage.non_final_commits_with_failing_checks === null
    ? `unavailable (${reflection.coverage.non_final_commits_with_missing_checks} missing, ` +
      `${reflection.coverage.non_final_commits_with_incomplete_checks} incomplete)`
    : String(reflection.coverage.non_final_commits_with_failing_checks);
  const lines = [
    `${commentMarker(reflection.tag)}`,
    `# PR feedback reflection: ${reflection.tag}`,
    '',
    `Range: \`${reflection.previous_tag}...${reflection.tag}\` for \`${reflection.repository}\`.`,
    '',
    '| Measure | Value |',
    '| --- | ---: |',
    `| Pull requests | ${reflection.coverage.pull_requests} (${reflection.coverage.dependabot_pull_requests} Dependabot) |`,
    `| Review threads | ${reflection.coverage.review_threads} (${reflection.coverage.resolved_review_threads} resolved) |`,
    `| Review bodies | ${reflection.coverage.review_bodies} |`,
    `| Issue comments | ${reflection.coverage.issue_comments} |`,
    `| Failing non-final commits | ${failingChecks} |`,
    '',
    '## Recurring patterns',
    '',
  ];
  const recurring = reflection.patterns.filter((pattern) => pattern.recurring);
  if (recurring.length === 0) {
    lines.push('No pattern recurred in three or more analyzed pull requests.');
  } else {
    lines.push('| Pattern | PRs | Existing check |', '| --- | ---: | --- |');
    for (const pattern of recurring.slice(0, 12)) {
      lines.push(`| \`${pattern.id}\` | ${pattern.pull_requests.length} | ${pattern.check || 'none'} |`);
    }
  }
  lines.push('', '## Follow-ups', '');
  if (reflection.followups.length === 0) lines.push('No recurring pattern without an existing check was selected.');
  else {
    for (const followup of reflection.followups) {
      lines.push(`- \`${followup.pattern_id}\` — PRs ${followup.pull_requests.map((pr) => `#${pr}`).join(', ')}; owner ${followup.owner}`);
    }
  }
  lines.push('', `Unclassified feedback items: ${reflection.unclassified.count}. Text is untrusted and omitted from actions except bounded neutral excerpts.`);
  requireValue(lines.length <= 60, 'Reflection markdown exceeds 60 lines');
  return `${lines.join('\n')}\n`;
}

async function analyze(options, io = { execFileSync }) {
  repositoryParts(options.repository);
  stableTag(options.tag);
  const taxonomy = loadTaxonomy(options.taxonomy);
  const encodedRepo = options.repository;
  const tags = restList(io, `repos/${encodedRepo}/tags?per_page=100`)
    .map((item) => item?.name);
  const previousTag = options.previousTag || selectPreviousTag(tags, options.tag);
  stableTag(previousTag);
  requireValue(compareSemver(previousTag, options.tag) < 0, 'Previous tag must precede the release tag');
  requireValue(tags.includes(options.tag), `Release tag does not exist: ${options.tag}`);
  requireValue(tags.includes(previousTag), `Previous tag does not exist: ${previousTag}`);

  const comparePages = ghPages(io,
    `repos/${encodedRepo}/compare/${encodeURIComponent(previousTag)}...${encodeURIComponent(options.tag)}?per_page=100`);
  const commits = [];
  const seenCommits = new Set();
  for (const page of comparePages) {
    requireValue(object(page) && Array.isArray(page.commits), 'Compare response omitted commits');
    for (const commit of page.commits) {
      if (object(commit) && typeof commit.sha === 'string' && !seenCommits.has(commit.sha)) {
        seenCommits.add(commit.sha);
        commits.push(commit);
      }
    }
  }
  const pullNumbers = new Set();
  let commitPullLookups = 0;
  for (const commit of commits) {
    const squash = squashPull(commit.commit?.message?.split('\n')[0]);
    if (squash) {
      pullNumbers.add(squash);
      continue;
    }
    commitPullLookups += 1;
    const pulls = restList(io,
      `repos/${encodedRepo}/commits/${encodeURIComponent(commit.sha)}/pulls?per_page=100`);
    for (const pull of pulls) {
      if (Number.isSafeInteger(pull?.number) && pull.number > 0) pullNumbers.add(pull.number);
    }
  }
  const pullRequests = [];
  for (const number of [...pullNumbers].sort((a, b) => a - b)) {
    pullRequests.push(fetchPullRequest(io, options.repository, number));
  }
  const reflection = buildReflection({
    repository: options.repository,
    tag: options.tag,
    previousTag,
    patterns: taxonomy,
    pullRequests,
    compareCommits: commits,
    commitPullLookups,
  });
  fs.mkdirSync(path.dirname(path.resolve(options.out)), { recursive: true });
  fs.writeFileSync(options.out, `${JSON.stringify(reflection, null, 2)}\n`, { flag: 'w' });
  return reflection;
}

function validateReflection(reflection) {
  requireValue(object(reflection) && reflection.schema === SCHEMA, `Invalid reflection schema; expected ${SCHEMA}`);
  const exactKeys = (value, keys, label) => {
    requireValue(object(value) && Object.keys(value).length === keys.length &&
      keys.every((key) => Object.hasOwn(value, key)), `Invalid ${label} fields`);
  };
  exactKeys(reflection, [
    'schema', 'repository', 'tag', 'previous_tag', 'range', 'coverage', 'patterns',
    'unclassified', 'followups', 'publication', 'actions', 'markdown',
  ], 'reflection');
  repositoryParts(reflection.repository);
  stableTag(reflection.tag);
  stableTag(reflection.previous_tag);
  requireValue(reflection.range === `${reflection.previous_tag}...${reflection.tag}`,
    'Reflection range does not match the tags');
  exactKeys(reflection.coverage, [
    'commits_compared', 'commit_pull_lookups', 'pull_requests', 'dependabot_pull_requests',
    'analyzed_pull_requests', 'review_threads', 'resolved_review_threads', 'review_bodies',
    'issue_comments', 'non_final_commits_with_failing_checks',
    'non_final_commits_with_missing_checks', 'non_final_commits_with_incomplete_checks',
  ], 'coverage');
  requireValue(Object.entries(reflection.coverage).every(([key, value]) =>
    key === 'non_final_commits_with_failing_checks' && value === null ||
    Number.isSafeInteger(value) && value >= 0), 'Invalid coverage count');
  const checkEvidenceUnavailable =
    reflection.coverage.non_final_commits_with_missing_checks > 0 ||
    reflection.coverage.non_final_commits_with_incomplete_checks > 0;
  requireValue((reflection.coverage.non_final_commits_with_failing_checks === null) ===
    checkEvidenceUnavailable, 'Coverage check evidence availability is inconsistent');
  requireValue(Array.isArray(reflection.patterns), 'Invalid reflection patterns');
  const patternIDs = new Set();
  for (const pattern of reflection.patterns) {
    exactKeys(pattern, [
      'id', 'title', 'owner', 'check', 'count', 'pull_requests', 'examples', 'recurring', 'needs_check',
    ], 'pattern');
    requireValue(/^[a-z0-9-]+$/.test(pattern.id) &&
      typeof pattern.title === 'string' && typeof pattern.owner === 'string' &&
      (pattern.check === null || typeof pattern.check === 'string') &&
      Number.isSafeInteger(pattern.count) && pattern.count >= 0 &&
      Array.isArray(pattern.pull_requests) && pattern.pull_requests.every((pr) =>
        Number.isSafeInteger(pr) && pr > 0) &&
      Array.isArray(pattern.examples) && typeof pattern.recurring === 'boolean' &&
      typeof pattern.needs_check === 'boolean', `Invalid pattern output: ${pattern.id}`);
    requireValue(pattern.recurring === (pattern.pull_requests.length >= 3) &&
      pattern.needs_check === (pattern.recurring && pattern.check === null),
    `Pattern flags disagree with output: ${pattern.id}`);
    requireValue(!patternIDs.has(pattern.id), `Duplicate pattern output: ${pattern.id}`);
    patternIDs.add(pattern.id);
  }
  exactKeys(reflection.unclassified, ['count', 'examples'], 'unclassified');
  requireValue(Number.isSafeInteger(reflection.unclassified.count) &&
    reflection.unclassified.count >= 0 && Array.isArray(reflection.unclassified.examples),
  'Invalid unclassified output');
  const boundedExamples = (examples) => examples.length <= 3 && examples.every((example) =>
    object(example) && Number.isSafeInteger(example.pr) && example.pr > 0 &&
    typeof example.url === 'string' && safeURL(example.url, reflection.repository) === example.url &&
    typeof example.excerpt === 'string' && example.excerpt.length <= MAX_EXCERPT);
  requireValue(boundedExamples(reflection.unclassified.examples) &&
    reflection.patterns.every((pattern) => boundedExamples(pattern.examples)),
  'Invalid bounded feedback excerpt');
  requireValue(Array.isArray(reflection.followups) && reflection.followups.length <= MAX_FOLLOWUPS,
    'Invalid follow-up inventory');
  const expectedFollowups = reflection.patterns
    .filter((pattern) => pattern.needs_check)
    .sort((left, right) => right.pull_requests.length - left.pull_requests.length ||
      left.id.localeCompare(right.id))
    .slice(0, MAX_FOLLOWUPS);
  requireValue(reflection.followups.length === expectedFollowups.length &&
    reflection.followups.every((followup, index) => followup.pattern_id === expectedFollowups[index].id),
  'Follow-ups are incomplete, duplicated, or incorrectly sorted');
  const patternByID = new Map(reflection.patterns.map((pattern) => [pattern.id, pattern]));
  for (const followup of reflection.followups) {
    exactKeys(followup, [
      'fingerprint', 'pattern_id', 'title', 'owner', 'release', 'pull_requests', 'evidence_urls', 'ask',
    ], 'follow-up');
    const pattern = patternByID.get(followup.pattern_id);
    const expectedURLs = [...new Set(pattern?.examples.map((example) => example.url).filter(Boolean) || [])].slice(0, 3);
    requireValue(pattern?.needs_check === true &&
      followup.release === reflection.tag &&
      followup.title === pattern.title && followup.owner === pattern.owner &&
      JSON.stringify(followup.pull_requests) === JSON.stringify(pattern.pull_requests) &&
      JSON.stringify(followup.evidence_urls) === JSON.stringify(expectedURLs) &&
      followup.ask === FOLLOWUP_ASK &&
      followup.fingerprint === fingerprint(reflection.repository, followup.pattern_id) &&
      /^[a-z0-9-]+$/.test(followup.pattern_id) && Array.isArray(followup.pull_requests) &&
      Array.isArray(followup.evidence_urls) && followup.evidence_urls.length <= 3 &&
      followup.evidence_urls.every((url) => safeURL(url, reflection.repository) === url),
    `Invalid follow-up: ${followup.pattern_id}`);
  }
  exactKeys(reflection.publication, ['requested', 'tracker', 'comment', 'issues'], 'publication');
  requireValue(typeof reflection.publication.requested === 'boolean' &&
    Array.isArray(reflection.publication.issues) && Array.isArray(reflection.actions),
  'Invalid publication output');
  requireValue(typeof reflection.markdown === 'string' &&
    reflection.markdown === renderMarkdown(reflection), 'Reflection markdown differs from the exact schema rendering');
  return reflection;
}

function issueNumber(value) {
  if (value === undefined || value === '') return null;
  requireValue(/^[1-9]\d*$/.test(String(value)), `Invalid tracker issue number: ${value}`);
  return Number(value);
}

function verifyLabels(io, repository, labels) {
  const unique = [...new Set(labels)];
  for (const label of unique) {
    const observed = ghJSON(io, `repos/${repository}/labels/${encodeURIComponent(label)}`);
    requireValue(observed?.name === label, `Required label is unavailable or differs: ${label}`);
  }
  return unique;
}

function findIssue(io, repository, tag, explicit) {
  const number = issueNumber(explicit);
  if (number !== null) {
    const issue = ghJSON(io, `repos/${repository}/issues/${number}`);
    requireValue(object(issue) && !issue.pull_request && Number(issue.number) === number, 'Explicit tracker is not an issue in the target repository');
    return issue;
  }
  // Release members share the release:<tag> label; only agent:tracking issues are trackers.
  const encoded = encodeURIComponent(`release:${tag},agent:tracking`);
  const issues = restList(io,
    `repos/${repository}/issues?state=all&labels=${encoded}&per_page=100`)
    .filter((issue) => !issue.pull_request);
  requireValue(issues.length <= 1,
    `Multiple release trackers match release:${tag}; rerun with an explicit tracker`);
  return issues[0] || null;
}

function automationAuthority(repository, environment = process.env) {
  requireValue(environment.GITHUB_ACTIONS === 'true',
    'Tracker comment publication requires a GitHub Actions runner');
  requireValue(environment.GITHUB_REPOSITORY === repository,
    'GitHub runner repository differs from the reflection repository');
  requireValue(typeof environment.GITHUB_WORKFLOW_REF === 'string' &&
    environment.GITHUB_WORKFLOW_REF.startsWith(
      `${repository}/${AUTOMATION_WORKFLOW}@`,
    ),
  'GitHub runner workflow source is not the reflection workflow');
  return { login: AUTOMATION_LOGIN, source: AUTOMATION_SOURCE };
}

function automationOwnsComment(comment, authority) {
  return comment.user?.login === authority.login &&
    comment.performed_via_github_app?.slug === authority.source;
}

function publish(options, io = { execFileSync }, environment = process.env) {
  const reflection = validateReflection(parseJSON(fs.readFileSync(options.reflection, 'utf8'), 'reflection JSON'));
  requireValue(options.repository === reflection.repository, 'Repository differs from reflection');
  const tracker = findIssue(io, options.repository, reflection.tag, options.tracker);
  reflection.publication.requested = options.postComment || options.openIssues;
  reflection.publication.tracker = tracker ? {
    number: tracker.number,
    url: safeURL(tracker.html_url, options.repository),
  } : null;
  reflection.publication.comment = null;
  reflection.publication.issues = [];
  reflection.actions = [];

  if (options.postComment) {
    if (!tracker) {
      reflection.actions.push({ type: 'comment', status: 'skipped', reason: 'tracker-not-found' });
    } else {
      const marker = commentMarker(reflection.tag);
      const authority = automationAuthority(options.repository, environment);
      const comments = restList(io,
        `repos/${options.repository}/issues/${tracker.number}/comments?per_page=100`);
      const existing = comments.filter((comment) =>
        typeof comment.body === 'string' && comment.body.startsWith(marker));
      requireValue(existing.length <= 1, 'Multiple exact-marker reflection comments exist; no write was attempted');
      let result;
      let status;
      if (existing.length === 1) {
        if (!automationOwnsComment(existing[0], authority)) {
          result = existing[0];
          status = 'skipped';
        } else if (existing[0].body === reflection.markdown) {
          result = existing[0];
          status = 'unchanged';
        } else {
          result = ghJSON(io,
            `repos/${options.repository}/issues/comments/${existing[0].id}`, 'PATCH',
            { body: reflection.markdown });
          status = 'updated';
        }
      } else {
        result = ghJSON(io,
          `repos/${options.repository}/issues/${tracker.number}/comments`, 'POST',
          { body: reflection.markdown });
        status = 'created';
      }
      const detail = {
        status,
        id: result.id,
        url: safeURL(result.html_url, options.repository),
      };
      if (status === 'skipped') {
        detail.reason = 'exact-marker-comment-not-owned-by-automation';
      }
      reflection.publication.comment = detail;
      reflection.actions.push({ type: 'comment', tracker: tracker.number, ...detail });
    }
  }

  if (options.openIssues) {
    const allIssues = restList(io,
      `repos/${options.repository}/issues?state=open&sort=created&direction=desc&per_page=100`)
      .filter((issue) => !issue.pull_request);
    for (const followup of reflection.followups) {
      const marker = followupMarker(followup.fingerprint);
      const matching = allIssues.filter((issue) =>
        typeof issue.body === 'string' && issue.body.includes(marker));
      // A rare cross-release race can leave duplicates; reuse the oldest rather than failing publication.
      const existing = matching.sort((left, right) => left.number - right.number)[0];
      if (existing) {
        const detail = {
          fingerprint: followup.fingerprint,
          pattern_id: followup.pattern_id,
          status: 'unchanged',
          number: existing.number,
          url: safeURL(existing.html_url, options.repository),
        };
        reflection.publication.issues.push(detail);
        reflection.actions.push({ type: 'issue', ...detail });
        continue;
      }
      const labels = verifyLabels(io, options.repository, [
        'feedback', `squad:${followup.owner}`, 'type:infrastructure',
      ]);
      const evidence = followup.evidence_urls.map((url) => `- ${url}`).join('\n') || '- No bounded URL was available.';
      const body = [
        marker,
        `Release: \`${followup.release}\``,
        `Pattern: \`${followup.pattern_id}\``,
        `Repository: \`${options.repository}\``,
        `Observed in PRs: ${followup.pull_requests.map((pr) => `#${pr}`).join(', ')}`,
        '',
        '## Evidence',
        evidence,
        '',
        '## Ask',
        followup.ask,
        '',
        'This issue was selected because the pattern recurred in at least three pull requests and has no recorded executable check.',
      ].join('\n');
      const created = ghJSON(io, `repos/${options.repository}/issues`, 'POST', {
        title: `[release feedback] Add a check for ${followup.pattern_id}`,
        body,
        labels,
      });
      requireValue(Number.isSafeInteger(created.number) && typeof created.html_url === 'string',
        'Issue creation response is incomplete');
      const detail = {
        fingerprint: followup.fingerprint,
        pattern_id: followup.pattern_id,
        status: 'created',
        number: created.number,
        url: safeURL(created.html_url, options.repository),
      };
      reflection.publication.issues.push(detail);
      reflection.actions.push({ type: 'issue', ...detail });
      allIssues.unshift(created);
    }
  }

  fs.writeFileSync(options.reflection, `${JSON.stringify(reflection, null, 2)}\n`, { flag: 'w' });
  return reflection;
}

function parseAnalyzeArgs(args) {
  const parsed = {};
  for (let index = 0; index < args.length; index += 1) {
    const key = args[index];
    if (!['--repo', '--tag', '--previous-tag', '--taxonomy', '--out'].includes(key) ||
      index + 1 >= args.length) throw new Error(`Invalid analyze argument: ${key}`);
    const value = args[++index];
    const name = { '--repo': 'repository', '--tag': 'tag', '--previous-tag': 'previousTag',
      '--taxonomy': 'taxonomy', '--out': 'out' }[key];
    if (Object.hasOwn(parsed, name)) throw new Error(`Duplicate analyze argument: ${key}`);
    parsed[name] = value;
  }
  for (const key of ['repository', 'tag', 'taxonomy', 'out']) {
    requireValue(typeof parsed[key] === 'string' && parsed[key].length > 0, `Missing ${key}`);
  }
  return parsed;
}

function parsePublishArgs(args) {
  const parsed = { postComment: false, openIssues: false };
  for (let index = 0; index < args.length; index += 1) {
    const key = args[index];
    if (key === '--post-comment') parsed.postComment = true;
    else if (key === '--open-issues') parsed.openIssues = true;
    else {
      if (!['--reflection', '--repo', '--tracker'].includes(key) || index + 1 >= args.length) {
        throw new Error(`Invalid publish argument: ${key}`);
      }
      const value = args[++index];
      const name = { '--reflection': 'reflection', '--repo': 'repository', '--tracker': 'tracker' }[key];
      if (Object.hasOwn(parsed, name)) throw new Error(`Duplicate publish argument: ${key}`);
      parsed[name] = value;
    }
  }
  requireValue(typeof parsed.reflection === 'string' && parsed.reflection.length > 0, 'Missing reflection');
  requireValue(typeof parsed.repository === 'string' && parsed.repository.length > 0, 'Missing repository');
  return parsed;
}

function usage() {
  return [
    'Usage:',
    '  pr-feedback-reflection.cjs analyze --repo OWNER/REPO --tag vX.Y.Z [--previous-tag vX.Y.Z] --taxonomy FILE --out FILE',
    '  pr-feedback-reflection.cjs publish --reflection FILE --repo OWNER/REPO [--tracker NUMBER] [--post-comment] [--open-issues]',
  ].join('\n');
}

async function main(args, io = { execFileSync }, environment = process.env) {
  if (args[0] === 'analyze') return analyze(parseAnalyzeArgs(args.slice(1)), io);
  if (args[0] === 'publish') return publish(parsePublishArgs(args.slice(1)), io, environment);
  throw new Error(usage());
}

if (require.main === module) {
  main(process.argv.slice(2)).then((result) => {
    process.stdout.write(`${JSON.stringify(result)}\n`);
  }).catch((error) => {
    process.stderr.write(`PR feedback reflection: ${error.message}\n`);
    process.exitCode = 1;
  });
}

module.exports = {
  SCHEMA,
  analyze,
  automationAuthority,
  automationOwnsComment,
  buildReflection,
  classify,
  commitCheckEvidence,
  commentMarker,
  compareSemver,
  fetchPullRequest,
  fingerprint,
  findIssue,
  followupMarker,
  ghJSON,
  loadTaxonomy,
  main,
  parseAnalyzeArgs,
  parsePublishArgs,
  publish,
  renderMarkdown,
  restList,
  safeURL,
  sanitizeExcerpt,
  selectPreviousTag,
  squashPull,
  stableTag,
  textRecords,
  validateReflection,
};
