'use strict';

const assert = require('node:assert/strict');
const { test } = require('node:test');
const { decide, guard } = require('./release-scope-guard.cjs');

const tag = 'v0.43.0';
const repository = 'microsoft/waza';
const closedAt = '2026-12-22T15:44:44Z';
const marker = '<!-- release-scope-guard:closure_1 -->';
const published = { tag_name: tag, draft: false, prerelease: false, published_at: closedAt };
const pull = {
  __typename: 'PullRequest', number: 1610, mergedAt: closedAt,
  baseRefName: 'main', repository: { nameWithOwner: repository },
};

function closed(closer = pull, id = 'closure_1', createdAt = closedAt) {
  return {
    state: 'CLOSED', stateReason: 'COMPLETED', closedAt, milestone: { title: tag },
    timelineItems: { nodes: [{ __typename: 'ClosedEvent', id, createdAt, closer }] },
  };
}

test('names the exact PR closer, or uses the full commit SHA or a neutral note', () => {
  const sha = '0123456789abcdef0123456789abcdef01234567';
  const suffix = ` Issues in the ${tag} milestone stay open until ${tag} publishes.\n\n${marker}`;
  for (const [closer, reason] of [
    [pull, 'fixed on main in #1610'],
    [{ ...pull, baseRefName: 'other' }, `closed by microsoft/waza#1610 before ${tag} was published`],
    [{ __typename: 'Commit', oid: sha }, `closed by commit ${sha} before ${tag} was published`],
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
  const controls = {
    setIssue: (value) => { live = value; },
    setRelease: (value) => { currentRelease = value; },
  };
  const github = {
    graphql: async (query, variables) => {
      assert.match(query, /timelineItems\(last: 1, itemTypes: \[CLOSED_EVENT, REOPENED_EVENT\]\)/);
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
      repos: { getReleaseByTag: async (params) => {
        assert.equal(params.tag, tag);
        if (currentRelease instanceof Error) throw currentRelease;
        if (!currentRelease) throw Object.assign(new Error('Not found'), { status: 404 });
        return { data: currentRelease };
      } },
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
  return { run: () => guard({ github, context }), writes, ...controls };
}

test('a duplicate delivery is a no-op, while a new closure gets its own note', async () => {
  const { run, writes, setIssue } = fixture();
  await run();
  await run();
  assert.deepEqual(writes.map(([action]) => action), ['comment', 'reopen']);
  assert.match(writes[0][1], /^Reopened: fixed on main in #1610\./);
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
  const publishedAfterNote = fixture({ onComment: ({ setRelease }) => setRelease(published) });
  await publishedAfterNote.run();
  assert.deepEqual(publishedAfterNote.writes.map(([action]) => action), ['comment']);
});

test('reopens unpublished milestone issues with small closure timestamp differences', async () => {
  for (const createdAt of [
    '2026-12-22T15:44:43Z', '2026-12-22T15:44:45Z',
    '2026-12-22T15:44:42Z', '2026-12-22T15:44:46Z',
  ]) {
    const { run, writes } = fixture({ issue: closed(pull, 'closure_1', createdAt) });
    await run();
    assert.deepEqual(writes.map(([action]) => action), ['comment', 'reopen'], createdAt);
    assert.ok(writes[0][1].endsWith(marker), createdAt);
  }
});

test('rejects a stale ClosedEvent or a timestamp outside the skew window without writing', async () => {
  for (const createdAt of ['2026-12-22T15:44:41Z', '2026-12-22T15:44:47Z']) {
    const { run, writes } = fixture({ issue: closed(pull, 'closure_1', createdAt) });
    await assert.rejects(run(), /does not match its live closure/, createdAt);
    assert.deepEqual(writes, [], createdAt);
  }
});

test('rejects malformed closure timestamps even when the raw values match', async () => {
  const issue = { ...closed(pull, 'closure_1', 'invalid'), closedAt: 'invalid' };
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
