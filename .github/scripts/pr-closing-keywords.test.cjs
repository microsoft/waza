'use strict';

const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const test = require('node:test');
const { check, undeclaredClosures } = require('./pr-closing-keywords.cjs');

const repository = 'microsoft/waza';
const scan = (body, commits = []) => undeclaredClosures({ body, commits, repository });
const commit = (sha, message) => ({ sha, commit: { message } });

test('PR #1820 handoff prose would close the issue it only references', () => {
  const body = '## Related issue\n\nRefs #661\n\n## Agent handoff\n\n' +
    '- Follow-ups or known gaps: layer 4 (independent human review of labels/evidence, ' +
    'executable-bound replay, versioned calibration) closes #661. The review fixture is synthetic.';
  assert.deepEqual(scan(body), [{ issue: '661', source: 'PR body', match: 'closes #661' }]);
});

test('a whole-line declaration covers body and commit references to the same issue', () => {
  for (const declaration of ['Fixes #661', '  - Fixes #661', '\t* Fixes #661', ' > - Fixes #661']) {
    const body = `Refs #661\r\n${declaration}\r\nThe last layer closes microsoft/waza#661.`;
    assert.deepEqual(scan(body, [commit('head', 'Resolves: https://github.com/microsoft/waza/issues/661')]), []);
  }
});

test('near-miss declarations still leave references undeclared', () => {
  for (const body of [
    'Fixes #12 and #13', '- Fixes #12 later', '* Fixes #12 #13', 'Fixes: #12', '> Fixes #12',
    '- Fixes microsoft/waza#12', 'Fixes https://github.com/microsoft/waza/issues/12',
    '`Fixes #12`', '```\nFixes #12\n```', '    Fixes #12',
    '> ```\n> - Fixes #12\n> ```', '- ```\n  * Fixes #12\n  ```',
  ]) {
    assert.equal(scan(body)[0]?.issue, '12', body);
  }
});

test('literal HTML comment markers in code do not hide closing references', () => {
  const body = '`<!--` closes #12\n```\n<!-- closes #13 -->\n```\n<!-- closes #14 -->\n\n' +
    '`example\n<!-- closes #15 -->\nFixes #15\nend` <!-- closes #16 -->';
  assert.deepEqual(scan(body).map(({ issue }) => issue), ['12', '13', '15', '15']);
});

test('an indented-code comment opener does not hide later prose', () => {
  assert.deepEqual(scan('Example:\n\n    <!--\n\nThe next layer closes #661.'),
    [{ issue: '661', source: 'PR body', match: 'closes #661' }]);
  assert.deepEqual(scan('Intro\n\n\t<!-- closes #7 -->\n\n<!-- closes #8 -->'), [
    { issue: '7', source: 'PR body', match: 'closes #7' },
  ]);
  assert.deepEqual(scan('Intro\n\n>     <!-- closes #12 -->').map(({ issue }) => issue), ['12']);
  assert.deepEqual(scan('Intro\n>     <!-- closes #13 -->').map(({ issue }) => issue), ['13']);
});

test('indented code cannot supply a declaration, but a + bullet can', () => {
  assert.equal(scan('Intro\n\n    - Fixes #12\n\nCloses #12')[0]?.issue, '12');
  assert.equal(scan('Intro\n\n>     - Fixes #12\n\nCloses #12')[0]?.issue, '12');
  assert.deepEqual(scan('+ Fixes #12\nThe final layer closes #12.'), []);
});

test('an unclosed comment opener does not swallow the rest of the body', () => {
  assert.deepEqual(scan('<!-- a closed note --> ok\n<!-- forgot to close\n\nThe next layer closes #661.')
    .map(({ issue }) => issue), ['661']);
});

test('exclude actual template comments and inline/multiline comments, not code spans or commit text', () => {
  const template = fs.readFileSync(path.join(__dirname, '..', 'PULL_REQUEST_TEMPLATE.md'), 'utf8');
  assert.match(template, /Fixes #123/);
  assert.deepEqual(scan(template), []);
  const body = 'An inline <!-- fixes #11\ncloses #12 --> comment before `closes #13`.';
  assert.deepEqual(scan(body, [commit('head', 'Title\n\n<!-- Closes #14 -->')]), [
    { issue: '13', source: 'PR body', match: 'closes #13' },
    { issue: '14', source: 'commit head', match: 'Closes #14' },
  ]);
});

test('scan all nine keywords and three supported reference forms', () => {
  const body = 'Close #1, closes: #2, closed microsoft/waza#3, Fix #4, ' +
    'fixes: Microsoft/Waza#5, fixed https://github.com/microsoft/waza/issues/6, ' +
    'resolve #7, resolves: https://github.com/microsoft/waza/issues/8, resolved #9. ' +
    'Also Refs #10, auto-close #11, prefixfix #12, closes fork/waza#13, ' +
    'closes https://github.com/microsoft/waza/pull/14, and resolves #15suffix.';
  assert.deepEqual(scan(body).map(({ issue }) => issue), ['1', '2', '3', '4', '5', '6', '7', '8', '9']);
});

function fixture(options = {}) {
  const params = { owner: 'microsoft', repo: 'waza', pull_number: 1820 };
  const live = { body: 'Refs #5', head: { sha: 'head' }, base: { sha: 'base' }, commits: 101 };
  const commits = [...Array.from({ length: 100 }, (_, i) => commit(`commit${i}`, 'Ordinary subject')),
    commit('head', 'Subject\n\nCloses #5')];
  const messages = [];
  const listCommits = () => assert.fail('Use the paginated endpoint');
  let reads = 0;
  const args = {
    context: { repo: { owner: params.owner, repo: params.repo },
      payload: { pull_request: { number: params.pull_number, body: 'Fixes #5' } } },
    core: { setFailed: message => messages.push(message), notice: () => {} },
    github: {
      rest: { pulls: { listCommits, get: async actual => {
        assert.deepEqual(actual, params);
        reads += 1;
        if (options.getError) throw new Error('live read failed');
        return { data: reads === 1 ? live : { ...live, ...options.latest } };
      } } },
      paginate: async (endpoint, actual) => {
        assert.equal(endpoint, listCommits);
        assert.deepEqual(actual, { ...params, per_page: 100 });
        if (options.listError) throw new Error('commit read failed');
        return options.incomplete ? commits.slice(0, -1) : commits;
      },
    },
  };
  return { args, messages, reads: () => reads };
}

test('live body overrides stale event body and a later commit reports text and source', async () => {
  const { args, messages, reads } = fixture();
  await check(args);
  assert.equal(reads(), 2);
  assert.equal(messages.length, 1);
  assert.match(messages[0], /Undeclared issue #5 in commit head: "Closes #5"/);
});

test('fail closed on unavailable or incomplete evidence and changed snapshots', async () => {
  for (const [options, message] of [
    [{ getError: true }, /live read failed/],
    [{ listError: true }, /commit read failed/],
    [{ incomplete: true }, /complete commit list/],
    [{ latest: { body: 'Fixes #5' } }, /changed during/],
    [{ latest: { head: { sha: 'different' } } }, /changed during/],
    [{ latest: { base: { sha: 'different' } } }, /changed during/],
  ]) {
    await assert.rejects(check(fixture(options).args), message);
  }
});

test('fail closed with a clear reason above the commit listing cap', async () => {
  const { args } = fixture();
  const get = args.github.rest.pulls.get;
  args.github.rest.pulls.get = async params => {
    const { data } = await get(params);
    return { data: { ...data, commits: 251 } };
  };
  await assert.rejects(check(args), /251 commits; GitHub lists at most 250/);
});
