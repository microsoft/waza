#!/usr/bin/env node
'use strict';

const fs = require('node:fs');

const scenario = JSON.parse(fs.readFileSync(process.env.FAKE_GH_SCENARIO, 'utf8'));
const fault = process.env.FAKE_GH_FAULT || '';
const args = process.argv.slice(2);
if (process.env.FAKE_GH_LOG) {
  fs.appendFileSync(process.env.FAKE_GH_LOG, `${JSON.stringify(args)}\n`);
}

function fail(message, code = 1) {
  process.stderr.write(`${message}\n`);
  process.exit(code);
}

function variables() {
  const result = {};
  for (let index = 0; index < args.length - 1; index += 1) {
    if (args[index] !== '-f' && args[index] !== '-F') continue;
    const assignment = args[index + 1];
    const equal = assignment.indexOf('=');
    if (equal < 0) continue;
    const key = assignment.slice(0, equal);
    const raw = assignment.slice(equal + 1);
    result[key] = key === 'number' ? Number(raw) : raw;
    index += 1;
  }
  return result;
}

function sha(number, prefix = '') {
  return `${prefix}${Number(number).toString(16).padStart(40 - prefix.length, '0')}`;
}

function pageInfo(index, length) {
  return { hasNextPage: index + 100 < length, endCursor: index + 100 < length ? String(index + 100) : null };
}

function connection(nodes, after, total = nodes.length) {
  const offset = after ? Number(after) : 0;
  const selected = nodes.slice(offset, offset + 100);
  return { totalCount: total, pageInfo: pageInfo(offset, total), nodes: selected };
}

function graphqlAuthor(index) {
  return { login: index % 2 === 0 ? 'copilot[bot]' : 'human-reviewer', __typename: index % 2 === 0 ? 'Bot' : 'User' };
}

function time(index = 0) {
  return new Date(Date.UTC(2026, 8, 12, 12, index % 60, index % 60)).toISOString();
}

function labels(pr) {
  const count = pr.pagination ? 101 : (pr.labels || []).length;
  const generated = Array.from({ length: count }, (_, index) => ({
    name: pr.labels?.[index] || `topic-${index}`,
    color: '123456',
  }));
  if (fault === 'label-duplicate' && Number(pr.number) === 101) {
    generated.push({ name: 'squad:duplicate', color: '123456' }, { name: 'squad:duplicate', color: '123456' });
  }
  return generated;
}

function files(pr) {
  const count = pr.pagination ? 101 : (pr.paths || ['cmd/waza/main.go']).length;
  return Array.from({ length: count }, (_, index) => ({
    path: pr.paths?.[index] || `internal/feedback/file-${index}.go`,
    additions: index,
    deletions: 0,
    changeType: 'MODIFIED',
  }));
}

function commits(pr) {
  const count = pr.pagination ? 101 : (pr.commits || [pr.head]).length;
  return Array.from({ length: count }, (_, index) => ({
    commit: {
      oid: pr.commits?.[index] || (index === count - 1 ? pr.head : sha(index + Number(pr.number) * 1000, 'b')),
      messageHeadline: index === 0 ? 'fix: feedback-specific change' : `commit ${index}`,
      committedDate: time(index),
      authoredDate: time(index),
      url: `https://github.com/${scenario.repository}/commit/${pr.commits?.[index] || sha(index + 1, 'b')}`,
      author: {
        name: 'Fixture',
        email: 'fixture@example.invalid',
        user: { login: 'human-author', __typename: 'User' },
      },
    },
  }));
}

function reviews(pr) {
  const count = pr.pagination ? 101 : (pr.reviews ?? 1);
  return Array.from({ length: count }, (_, index) => ({
    id: fault === 'legacy-node-id' && index === 0 ? `MDE3OlB1bGxSZXF1ZXN0UmV2aWV3${pr.number}+Ab=` : `review:${pr.number}:${index}`,
    databaseId: Number(pr.number) * 1000 + index + 1,
    state: index === 0 ? 'CHANGES_REQUESTED' : 'COMMENTED',
    body: index === 0 ? pr.reviewBody || 'Alpha issue. Beta issue. <script>|unsafe</script>' : `review ${index}`,
    submittedAt: time(index),
    updatedAt: time(index + 1),
    url: `https://github.com/${scenario.repository}/pull/${pr.number}#pullrequestreview-${Number(pr.number) * 1000 + index + 1}`,
    author: graphqlAuthor(index),
  }));
}

function comments(pr) {
  const count = pr.pagination ? 101 : (pr.comments || (pr.number === 103 ? 1 : 0));
  return Array.from({ length: count }, (_, index) => ({
    id: `issue-comment:${pr.number}:${index}`,
    databaseId: Number(pr.number) * 10000 + index + 1,
    body: index === 0 ? (pr.commentBody || 'Conversation <tag>& duplicate | text') :
      index === 1 && pr.opaqueCommentBody ? pr.opaqueCommentBody : `conversation ${index}`,
    createdAt: time(index),
    updatedAt: time(index + 1),
    url: `https://github.com/${scenario.repository}/pull/${pr.number}#issuecomment-${Number(pr.number) * 10000 + index + 1}`,
    author: graphqlAuthor(index + 1),
  }));
}

function threadComment(pr, threadIndex, commentIndex) {
  return {
    id: `thread-comment:${pr.number}:${threadIndex}:${commentIndex}`,
    databaseId: Number(pr.number) * 100000 + threadIndex * 1000 + commentIndex + 1,
    body: commentIndex === 0 ? `Thread ${threadIndex} duplicate reply` : `nested reply ${commentIndex}`,
    createdAt: time(commentIndex),
    updatedAt: time(commentIndex + 1),
    url: `https://github.com/${scenario.repository}/pull/${pr.number}#discussion_r${Number(pr.number) * 100000 + threadIndex * 1000 + commentIndex + 1}`,
    author: graphqlAuthor(threadIndex + commentIndex),
  };
}

function thread(pr, index) {
  const commentCount = pr.pagination && index === 0 ? 101 : 1;
  return {
    id: `thread:${pr.number}:${index}`,
    isResolved: index === 0,
    isOutdated: index === 0,
    isCollapsed: false,
    path: `internal/feedback/file-${index}.go`,
    originalLine: index + 1,
    line: index + 1,
    diffSide: 'RIGHT',
    comments: connection(Array.from({ length: commentCount }, (_, commentIndex) =>
      threadComment(pr, index, commentIndex)), null, commentCount),
  };
}

function threads(pr) {
  const count = pr.pagination ? 101 : (pr.threads || 0);
  return Array.from({ length: count }, (_, index) => thread(pr, index));
}

function prObject(pr) {
  return {
    number: pr.number,
    url: `https://github.com/${scenario.repository}/pull/${pr.number}`,
    title: pr.title || `PR ${pr.number}`,
    state: pr.mergedAt ? 'MERGED' : 'CLOSED',
    isDraft: false,
    createdAt: pr.createdAt || '2026-09-01T00:00:00.000Z',
    updatedAt: pr.mergedAt || '2026-09-01T00:00:00.000Z',
    mergedAt: pr.mergedAt,
    mergeCommit: { oid: pr.merge },
    headRefOid: pr.head,
    baseRefOid: pr.base,
    author: { login: `author-${pr.number}`, __typename: 'User' },
    baseRepository: { nameWithOwner: scenario.repository },
    headRepository: fault === 'fork-deleted' && Number(pr.number) === 101 ? null :
      { nameWithOwner: pr.headRepository || scenario.repository },
    milestone: pr.milestone === null ? null : {
      number: 7,
      title: scenario.milestone,
      url: `https://github.com/${scenario.repository}/milestone/7`,
    },
  };
}

function graphPull(vars) {
  const pr = scenario.prs[String(vars.number)];
  if (!pr) fail(`missing fixture PR ${vars.number}`);
  return pr;
}

function emit(value) {
  process.stdout.write(`${JSON.stringify(value)}\n`);
}

function endpoint() {
  const direct = args.find((value) => /^(repos\/|search\/issues|user$)/.test(value));
  return direct || '';
}

if (args[0] !== 'api') fail(`unexpected executable invocation: ${JSON.stringify(args)}`);

if (endpoint() === 'user') {
  process.stdout.write(`${fault === 'wrong-account' ? 'someone-else' : 'spboyer'}\n`);
  process.exit(0);
}

if (args[1] === 'graphql') {
  if (fault === 'graphql-http') fail('fixture GraphQL transport failed');
  const vars = variables();
  const query = vars.query;
  if (fault === 'graphql-errors') {
    emit({ data: null, errors: [{ message: 'fixture GraphQL error despite HTTP 200' }] });
    process.exit(0);
  }
  const pr = vars.number !== undefined ? graphPull(vars) : null;
  if (query.includes('query FeedbackPullRequest')) {
    emit({ data: { repository: { pullRequest: prObject(pr) } } });
  } else if (query.includes('query FeedbackLabels')) {
    const nodes = labels(pr);
    emit({ data: { repository: { pullRequest: { labels: connection(nodes, vars.after, nodes.length) } } } });
  } else if (query.includes('query FeedbackFiles')) {
    const nodes = files(pr);
    emit({ data: { repository: { pullRequest: { files: connection(nodes, vars.after, nodes.length) } } } });
  } else if (query.includes('query FeedbackCommits')) {
    const nodes = commits(pr);
    emit({ data: { repository: { pullRequest: { commits: connection(nodes, vars.after, nodes.length) } } } });
  } else if (query.includes('query FeedbackReviews')) {
    const nodes = reviews(pr);
    if (fault === 'graphql-null-author' && nodes.length > 0) nodes[0].author = null;
    if (fault === 'graphql-count-mismatch' && !vars.after) {
      emit({ data: { repository: { pullRequest: { reviews: {
        totalCount: nodes.length + 1, nodes: nodes.slice(0, 100), pageInfo: { hasNextPage: false, endCursor: null },
      } } } } });
    } else if (fault === 'graphql-truncation' && !vars.after && nodes.length > 100) {
      emit({ data: { repository: { pullRequest: { reviews: {
        totalCount: nodes.length, nodes: nodes.slice(0, 1), pageInfo: { hasNextPage: true, endCursor: '1' },
      } } } } });
    } else {
      emit({ data: { repository: { pullRequest: { reviews: connection(nodes, vars.after, nodes.length) } } } });
    }
  } else if (query.includes('query FeedbackConversationComments')) {
    const nodes = comments(pr);
    emit({ data: { repository: { pullRequest: { comments: connection(nodes, vars.after, nodes.length) } } } });
  } else if (query.includes('query FeedbackReviewThreads')) {
    const nodes = threads(pr);
    emit({ data: { repository: { pullRequest: { reviewThreads: connection(nodes, vars.after, nodes.length) } } } });
  } else if (query.includes('query FeedbackThreadComments')) {
    const match = /^thread:(\d+):(\d+)$/.exec(vars.thread);
    if (!match) fail('invalid thread variable');
    const threadPR = scenario.prs[match[1]];
    const threadIndex = Number(match[2]);
    const count = threadPR.pagination && threadIndex === 0 ? 101 : 1;
    const nodes = Array.from({ length: count }, (_, index) => threadComment(threadPR, threadIndex, index));
    emit({ data: { node: { comments: connection(nodes, vars.after, nodes.length) } } });
  } else {
    fail(`unknown GraphQL query: ${query}`);
  }
  process.exit(0);
}

const path = endpoint();
if (fault === 'rest-error' && !path.startsWith('repos/microsoft/waza/git/ref/tags/')) fail('fixture REST failure');

const tagRef = /^repos\/microsoft\/waza\/git\/ref\/tags\/([^?]+)/.exec(path);
if (tagRef) {
  const tag = decodeURIComponent(tagRef[1]);
  if (!scenario.tags[tag]) fail(`unknown tag ${tag}`);
  if (fault === 'nested-tag' && tag === 'v10') {
    emit({ ref: `refs/tags/${tag}`, object: { type: 'tag', sha: sha(801) } });
    process.exit(0);
  }
  emit({ ref: `refs/tags/${tag}`, object: { type: 'commit', sha: scenario.tags[tag] } });
  process.exit(0);
}

const annotated = /^repos\/microsoft\/waza\/git\/tags\/([0-9a-f]+)/.exec(path);
if (annotated) {
  if (fault === 'nested-tag' && annotated[1] === sha(801)) {
    emit({ tag: 'v10', object: { type: 'tag', sha: sha(802) } });
  } else if (fault === 'nested-tag' && annotated[1] === sha(802)) {
    emit({ tag: 'inner-embedded-name', object: { type: 'commit', sha: scenario.tags.v10 } });
  } else {
    emit({ tag: 'unused', object: { type: 'commit', sha: scenario.tags.to } });
  }
  process.exit(0);
}

if (path.startsWith(`repos/${scenario.repository}/compare/`)) {
  const commits = scenario.compare.commits.map((item) => ({
    sha: item.sha,
    parents: Array.from({ length: item.parents || 1 }, (_, index) => ({ sha: sha(index + 900) })),
  }));
  if (fault === 'internal-merge' || fault === 'internal-merge-unselected') {
    commits.push({ sha: 'e'.repeat(40), parents: [{ sha: sha(910) }, { sha: sha(911) }] });
  }
  const pages = [{ status: 'ahead', total_commits: commits.length, commits }];
  if (fault === 'compare-duplicate') commits[1] = commits[0];
  if (fault === 'compare-cap' || fault === 'compare-count-mismatch') {
    pages[0].total_commits = commits.length + 1;
  }
  emit(pages);
  process.exit(0);
}

const associated = /^repos\/microsoft\/waza\/commits\/([0-9a-f]+)\/pulls/.exec(path);
if (associated) {
  const item = scenario.compare.commits.find((commit) => commit.sha === associated[1]);
  let pulls = item?.prs?.map((number) => ({
    number,
    merged_at: scenario.prs[String(number)]?.mergedAt || null,
    merge_commit_sha: scenario.prs[String(number)]?.merge || associated[1],
  })) || [];
  if (fault === 'unresolved-merge' && associated[1] === scenario.compare.commits[0].sha) pulls = [];
  if (fault === 'ambiguous' && associated[1] === scenario.compare.commits[0].sha) {
    pulls = [101, 103].map((number) => ({
      number,
      merged_at: scenario.prs[String(number)].mergedAt,
      merge_commit_sha: associated[1],
    }));
  }
  if (associated[1] === 'e'.repeat(40)) {
    pulls = fault === 'internal-merge' ?
      [{ number: 101, merged_at: scenario.prs['101'].mergedAt, merge_commit_sha: scenario.prs['101'].merge }] :
      [{ number: 999, merged_at: '2026-01-01T00:00:00.000Z', merge_commit_sha: 'f'.repeat(40) }];
  }
  if (fault === 'open-association' && associated[1] === scenario.compare.commits[0].sha) {
    pulls.unshift({ number: 999, state: 'open', merged_at: null, merge_commit_sha: null });
  }
  emit([pulls]);
  process.exit(0);
}

if (path === `repos/${scenario.repository}/milestones?state=all&per_page=${100}` ||
    path.startsWith(`repos/${scenario.repository}/milestones?`)) {
  emit([[
    {
      number: 7,
      title: scenario.milestone,
      url: `https://github.com/${scenario.repository}/milestone/7`,
      closed_issues: 4,
    },
  ]]);
  process.exit(0);
}

if (path.startsWith(`repos/${scenario.repository}/issues?`)) {
  const numbers = fault === 'milestone-duplicate' ? [101, 102, 103, 101] : [101, 102, 103, 104];
  emit([numbers.map((number) => ({
    number,
    pull_request: {},
  }))]);
  process.exit(0);
}

if (path.startsWith(`repos/${scenario.repository}/pulls/`)) {
  const match = /^repos\/microsoft\/waza\/pulls\/(\d+)/.exec(path);
  const pr = scenario.prs[match?.[1]];
  if (!pr) fail(`unknown REST PR ${path}`);
  emit({
    number: pr.number,
    merged_at: pr.mergedAt,
    merge_commit_sha: pr.merge,
    milestone: pr.milestone === null ? null : { number: 7, title: scenario.milestone },
    base: { repo: { full_name: scenario.repository } },
  });
  process.exit(0);
}

if (path.startsWith('search/issues')) {
  const items = [101, 102, 103].map((number) => ({
    number,
    html_url: `https://github.com/${scenario.repository}/pull/${number}`,
    pull_request: { merged_at: scenario.prs[String(number)].mergedAt },
  }));
  const pages = [{ total_count: items.length, incomplete_results: false, items }];
  if (fault === 'search-incomplete') pages[0].incomplete_results = true;
  if (fault === 'search-cap') pages[0].total_count = 1001;
  if (fault === 'search-count-mismatch') pages[0].total_count += 1;
  if (fault === 'search-truncation') pages.push(pages[0]);
  if (fault === 'search-duplicate') items[2] = items[0];
  emit(pages);
  process.exit(0);
}

fail(`unexpected gh args: ${JSON.stringify(args)}`);
