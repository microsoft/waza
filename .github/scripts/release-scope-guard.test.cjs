'use strict';

const assert = require('node:assert/strict');
const { test } = require('node:test');
const { decide, guard } = require('./release-scope-guard.cjs');

const tag = 'v0.43.0';
const repository = 'microsoft/waza';
const closedAt = '2026-12-22T15:44:44Z';
const marker = '<!-- release-scope-guard:closure_1 -->';
const published = { tag_name: tag, draft: false, prerelease: false, published_at: closedAt };
const sha = '0123456789abcdef0123456789abcdef01234567';
const otherSha = '1'.repeat(40);
const pull = {
  __typename: 'PullRequest', number: 1610, state: 'MERGED', mergeCommit: { oid: sha },
  baseRefName: 'main', baseRepository: { nameWithOwner: repository },
};
const commit = { __typename: 'Commit', oid: sha };

function closed(closer = null, id = 'closure_1', createdAt = closedAt, links = []) {
  return {
    state: 'CLOSED', stateReason: 'COMPLETED', closedAt, milestone: { title: tag },
    closedByPullRequestsReferences: { totalCount: links.length, nodes: links },
    timelineItems: { nodes: [{ __typename: 'ClosedEvent', id, createdAt, closer }] },
  };
}

test('explains unsupported closures with the exact closer and release', () => {
  const suffix = ` No linked fix was verified on main before publication.\n\n${marker}`;
  for (const [closer, reason] of [
    [{ ...pull, baseRefName: 'other' }, `closed by microsoft/waza#1610 before ${tag} was published`],
    [commit, `closed by commit ${sha} before ${tag} was published`],
    [null, `this issue was closed before ${tag} was published`],
    [{ __typename: 'ProjectV2' }, `this issue was closed before ${tag} was published`],
  ]) {
    assert.equal(decide(closed(closer), null, [], repository).comment, `Reopened: ${reason}.${suffix}`);
  }
});

test('ignores scope drops, already open issues and milestones outside the exact version format', () => {
  for (const stateReason of ['NOT_PLANNED', 'DUPLICATE', null]) {
    assert.equal(decide({ ...closed(), stateReason }, null, [], repository), null);
  }
  assert.equal(decide({ ...closed(), state: 'OPEN' }, null, [], repository), null);
  for (const title of [null, 'Backlog', 'V0.43.0', 'v00.43.0', 'v0.43.0-rc.1', `${tag}\n`]) {
    assert.equal(decide({ ...closed(), milestone: title && { title } }, null, [], repository), null, title);
  }
});

test('published releases and published prereleases allow closeout; drafts do not', () => {
  for (const prerelease of [false, true]) {
    assert.equal(decide(closed(), { ...published, prerelease }, [], repository), null);
  }
  assert.ok(decide(closed(), { ...published, draft: true, published_at: null }, [], repository).comment);
  assert.throws(() => decide(closed(), { ...published, tag_name: 'v0.43.1' }, [], repository),
    /Unexpected GitHub release response/);
});

function fixture(options = {}) {
  const { issue = closed(), release = null, onList, onComment } = options;
  let live = issue;
  let currentRelease = release;
  const comments = [...(options.comments ?? [])];
  const writes = [];
  const comparisons = [];
  const controls = {
    setIssue: (value) => { live = value; },
    setRelease: (value) => { currentRelease = value; },
  };
  const github = {
    graphql: async (query, variables) => {
      assert.match(query, /timelineItems\(last: 1, itemTypes: \[CLOSED_EVENT, REOPENED_EVENT\]\)/);
      assert.match(query, /closedByPullRequestsReferences\(first: 20, includeClosedPrs: true\)/);
      assert.deepEqual(variables, { owner: 'microsoft', repo: 'waza', number: 1518 });
      return { repository: { issue: live } };
    },
    paginate: async (method, params) => {
      assert.equal(method, github.rest.issues.listComments);
      assert.equal(params.issue_number, 1518);
      onList?.(controls);
      return comments;
    },
    rest: {
      repos: {
        getReleaseByTag: async (params) => {
          assert.equal(params.tag, tag);
          if (currentRelease instanceof Error) throw currentRelease;
          if (!currentRelease) throw Object.assign(new Error('Not found'), { status: 404 });
          return { data: currentRelease };
        },
        compareCommitsWithBasehead: async (params) => {
          assert.deepEqual(params, { owner: 'microsoft', repo: 'waza', basehead: `${sha}...main`, per_page: 1 });
          comparisons.push(params.basehead);
          if (options.comparison instanceof Error) throw options.comparison;
          return { data: options.comparison };
        },
      },
      issues: {
        listComments: () => assert.fail('Use the paginated comment API'),
        createComment: async (params) => {
          assert.equal(params.issue_number, 1518);
          writes.push(['comment', params.body]);
          comments.push({ user: { login: 'github-actions[bot]' }, body: params.body });
          onComment?.(controls);
        },
        update: async (params) => {
          assert.deepEqual(params, { owner: 'microsoft', repo: 'waza', issue_number: 1518, state: 'open' });
          writes.push(['reopen']);
          live = { ...live, state: 'OPEN' };
        },
      },
    },
  };
  const context = { repo: { owner: 'microsoft', repo: 'waza' }, payload: { issue: { number: 1518 } } };
  return { run: () => guard({ github, context }), writes, comparisons, ...controls };
}

function compared(status, mergeBase = sha) {
  return { status, base_commit: { sha }, merge_base_commit: { sha: mergeBase } };
}

test('keeps native main PR and commit closures and verified historical manual closures closed', async () => {
  for (const [issue, status] of [[closed(pull), 'ahead'], [closed(commit), 'identical'],
    [closed(null, 'closure_1', closedAt, [pull]), 'ahead']]) {
    const { run, writes, comparisons } = fixture({ issue, comparison: compared(status) });
    await run();
    assert.deepEqual(comparisons, [`${sha}...main`]);
    assert.deepEqual(writes, []);
  }
});

test('reopens unsupported completions even when a comment claims a fix or a PR links other work', async () => {
  const branchPull = { ...pull, baseRefName: 'develop' };
  for (const issue of [
    closed(), closed(branchPull),
    closed({ ...pull, baseRepository: { nameWithOwner: 'someone/waza' } }),
    closed(null, 'closure_1', closedAt, [branchPull]),
    closed(null, 'closure_1', closedAt, [pull, { ...pull, state: 'OPEN' }]),
  ]) {
    const { run, writes, comparisons } = fixture({ issue,
      comments: [{ user: { login: 'github-actions[bot]' }, body: 'Fixed on main in #1610.' }] });
    await run();
    assert.deepEqual(comparisons, []);
    assert.deepEqual(writes.map(([action]) => action), ['comment', 'reopen']);
  }
  for (const issue of [closed(pull), closed(commit)]) {
    const { run, writes, comparisons } = fixture({ issue, comparison: compared('diverged', otherSha) });
    await run();
    assert.equal(comparisons.length, 3);
    assert.deepEqual(writes.map(([action]) => action), ['comment', 'reopen']);
  }
});

test('uncertain or incomplete main ancestry evidence never reopens an issue', async () => {
  const issue = closed(null, 'closure_1', closedAt, [pull]);
  for (const comparison of [Object.assign(new Error('Not found'), { status: 404 }), compared('ahead', otherSha)]) {
    const { run, writes } = fixture({ issue, comparison });
    await assert.rejects(run(), /Not found|Unexpected GitHub comparison/);
    assert.deepEqual(writes, []);
  }
  issue.closedByPullRequestsReferences.totalCount++;
  const { run, writes } = fixture({ issue });
  await assert.rejects(run(), /Incomplete issue closing pull request references/);
  assert.deepEqual(writes, []);
});

test('a duplicate delivery is a no-op, while a new closure gets its own note', async () => {
  const { run, writes, setIssue } = fixture();
  await run();
  await run();
  assert.deepEqual(writes.map(([action]) => action), ['comment', 'reopen']);
  assert.match(writes[0][1], /^Reopened: this issue was closed before v0\.43\.0 was published\./);
  setIssue(closed(null, 'closure_2'));
  await run();
  assert.deepEqual(writes.map(([action]) => action), ['comment', 'reopen', 'comment', 'reopen']);
  assert.ok(writes[2][1].endsWith('<!-- release-scope-guard:closure_2 -->'));
});

test('recovers from a lost comment response without duplicating the note', async () => {
  const { run, writes } = fixture({ onComment: () => { throw new Error('Lost response'); } });
  await assert.rejects(run(), /Lost response/);
  await run();
  assert.deepEqual(writes.map(([action]) => action), ['comment', 'reopen']);
});

test('a user comment containing the marker cannot impersonate the guard', async () => {
  const { run, writes } = fixture({ comments: [{ user: { login: 'someone' }, body: `text\n\n${marker}` }] });
  await run();
  assert.deepEqual(writes.map(([action]) => action), ['comment', 'reopen']);
});

test('rechecks live closure and publication before writing or reopening', async () => {
  const replaced = fixture({ onList: ({ setIssue }) => setIssue(closed(null, 'closure_2')) });
  await replaced.run();
  assert.deepEqual(replaced.writes, []);
  const nowPublished = fixture({ onList: ({ setRelease }) => setRelease(published) });
  await nowPublished.run();
  assert.deepEqual(nowPublished.writes, []);
  const linkArrives = fixture({ comparison: compared('ahead'),
    onList: ({ setIssue }) => setIssue(closed(null, 'closure_1', closedAt, [pull])) });
  await linkArrives.run();
  assert.deepEqual(linkArrives.writes, []);
  const publishedAfterNote = fixture({ onComment: ({ setRelease }) => setRelease(published) });
  await publishedAfterNote.run();
  assert.deepEqual(publishedAfterNote.writes.map(([action]) => action), ['comment']);
});

test('reopens unpublished milestone issues with small closure timestamp differences', async () => {
  for (const createdAt of [
    '2026-12-22T15:44:43Z', '2026-12-22T15:44:45Z',
    '2026-12-22T15:44:42Z', '2026-12-22T15:44:46Z',
  ]) {
    const { run, writes } = fixture({ issue: closed(null, 'closure_1', createdAt) });
    await run();
    assert.deepEqual(writes.map(([action]) => action), ['comment', 'reopen'], createdAt);
    assert.ok(writes[0][1].endsWith(marker), createdAt);
  }
});

test('rejects a stale ClosedEvent or a timestamp outside the skew window without writing', async () => {
  for (const createdAt of ['2026-12-22T15:44:41Z', '2026-12-22T15:44:47Z']) {
    const { run, writes } = fixture({ issue: closed(null, 'closure_1', createdAt) });
    await assert.rejects(run(), /does not match its live closure/, createdAt);
    assert.deepEqual(writes, [], createdAt);
  }
});

test('rejects malformed closure timestamps even when the raw values match', async () => {
  const issue = { ...closed(null, 'closure_1', 'invalid'), closedAt: 'invalid' };
  const { run, writes } = fixture({ issue });
  await assert.rejects(run(), /does not match its live closure/);
  assert.deepEqual(writes, []);
});

test('does not reopen after a published release or uncertain API reads', async () => {
  const released = fixture({ release: published });
  await released.run();
  assert.deepEqual(released.writes, []);
  const forbidden = fixture({ release: Object.assign(new Error('Forbidden'), { status: 403 }) });
  await assert.rejects(forbidden.run(), /Forbidden/);
  assert.deepEqual(forbidden.writes, []);
});
