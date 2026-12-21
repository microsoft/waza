'use strict';
const { test } = require('node:test');
const assert = require('node:assert/strict');
const { readFileSync } = require('node:fs');
const { join } = require('node:path');
const { repo } = require('./run-source.cjs');
const { planQueue, publishQueueCheck, verifyQueueRun } = require('./publish-queue.cjs');
const hex = letter => letter.repeat(40);
const [main, reviewed, q1, q2, h1, h2] = [...'abcdef'].map(hex);
const workflow = '.github/workflows/independent-review-queue.yml';
const started = Date.UTC(2026, 11, 17);
const checksRoute = sha => `commits/${sha}/check-runs?check_name=independent-review&app_id=6234645&filter=all&per_page=100`;
function fixture() {
  const repository = { id: 42, full_name: 'microsoft/waza' }, branch = `gh-readonly-queue/main/pr-11-${q1}`;
  const run = { id: 70, run_attempt: 1, run_number: 5, workflow_id: 9, path: workflow, event: 'merge_group',
    status: 'completed', head_branch: branch, head_sha: q2, display_title: `waza-queue-v1 ${q2}`, repository,
    head_repository: repository };
  const entries = { pageInfo: { hasNextPage: false }, nodes: [
    { headCommit: null, baseCommit: null, pullRequest: { number: 12, headRefOid: hex('9') } },
    { headCommit: { oid: q2 }, baseCommit: { oid: q1 }, pullRequest: { number: 11, headRefOid: h2 } },
    { headCommit: { oid: q1 }, baseCommit: { oid: main }, pullRequest: { number: 10, headRefOid: h1 } }] };
  const pulls = {}, receipts = {};
  for (const [pr, head] of [[10, h1], [11, h2]]) {
    pulls[pr] = { number: pr, state: 'open', draft: false, head: { sha: head }, base: { ref: 'main', repo: repository } };
    receipts[pr] = { id: pr, app: { id: 6234645 }, name: 'independent-review', head_sha: head, status: 'completed',
      conclusion: 'success', external_id: JSON.stringify({ v: 1, pr, ref: 'main', base: reviewed, head, run: 3, attempt: 1, sequence: started }) };
  }
  const compare = { status: 'behind', base_commit: { sha: main }, merge_base_commit: { sha: reviewed } };
  const groupChecks = { total_count: 0, check_runs: [] };
  const routes = {
    'actions/runs/70': { ...run }, 'actions/runs/70/attempts/1': run,
    'actions/workflows/independent-review-queue.yml': { id: 9, path: workflow },
    'git/ref/heads/main': { object: { sha: main } },
    [`git/commits/${q2}`]: { sha: q2, parents: [{ sha: q1 }] }, [`git/commits/${q1}`]: { sha: q1, parents: [{ sha: main }] },
    'pulls/10': pulls[10], 'pulls/11': pulls[11],
    [checksRoute(h1)]: [{ total_count: 1, check_runs: [receipts[10]] }],
    [checksRoute(h2)]: [{ total_count: 1, check_runs: [receipts[11]] }],
    [checksRoute(q2)]: [groupChecks],
    [`compare/${main}...${reviewed}?per_page=1`]: compare,
  };
  const f = {};
  const get = path => path === 'graphql' ? { data: { repository: { mergeQueue: { entries } } }, errors: f.graphqlErrors } :
    (assert.ok(path.startsWith(`${repo}/`)), routes[path.slice(repo.length + 1)] ?? assert.fail(path));
  return Object.assign(f, { get, run, routes, entries, pulls, receipts, compare, groupChecks, identity: () => verifyQueueRun(get, 70, 1) });
}
const plan = async f => (await planQueue(f.get, await f.identity())).check;

test('a group passes only when every live member has a head receipt reviewed against main ancestry', async () => {
  const f = fixture();
  const first = await planQueue(f.get, await f.identity()), { check } = first;
  assert.equal(check.conclusion, 'success', check.output.summary);
  assert.equal(check.head_sha, q2);
  assert.deepEqual(JSON.parse(check.external_id), { v: 1, queue: true, base: main, prs: [10, 11], run: 70, attempt: 1, sequence: 5 });
  assert.equal(await publishQueueCheck(f.get, (route, method, body) => {
    assert.deepEqual([route, method, body.head_sha], [`${repo}/check-runs`, 'POST', q2]);
    return { ...body, id: 77, app: { id: 6234645 } };
  }, await f.identity(), first), 77);
  for (const pr of [10, 11]) f.receipts[pr].external_id = f.receipts[pr].external_id.replace(reviewed, main);
  f.routes[`compare/${main}...${main}?per_page=1`] = { status: 'identical', base_commit: { sha: main }, merge_base_commit: { sha: main } };
  assert.equal((await plan(f)).conclusion, 'success', 'a receipt reviewed on live main passes');
});

test('stale membership, chains, heads and receipts fail closed', async () => {
  const cases = [
    [f => { f.pulls[11].head.sha = hex('1'); }, /#11 changed after enqueue/],
    [f => { f.pulls[10].draft = true; }, /#10 changed/],
    [f => { f.compare.status = 'diverged'; }, /base not on main/],
    [f => { f.receipts[10].conclusion = 'failure'; }, /#10 has no passing receipt/],
    [f => { f.routes[checksRoute(h1)] = [{ total_count: 0, check_runs: [] }]; }, /#10 has no bound receipt/],
    [f => { f.receipts[10].external_id = f.receipts[10].external_id.replace('"pr":10', '"pr":11'); }, /#10 has no bound receipt/],
    [f => { f.routes['git/ref/heads/main'].object.sha = hex('2'); }, /not bound to the group head/],
    [f => { f.routes[`git/commits/${q2}`].parents = [{ sha: q1 }, { sha: h2 }]; }, /chain does not match/],
    [f => { f.entries.nodes.push(structuredClone(f.entries.nodes[1])); }, /not bound to the group head/],
    [f => { f.entries.nodes[1].pullRequest.number = 10; }, /not bound to the group head/],
    [f => { f.entries.pageInfo.hasNextPage = true; }, /Incomplete queue entries/],
    [f => { f.graphqlErrors = [{ type: 'FORBIDDEN' }]; }, /Incomplete queue entries/],
  ];
  for (const [mutate, reason] of cases) {
    const f = fixture();
    mutate(f);
    const check = await plan(f);
    assert.equal(check.conclusion, 'failure', String(reason));
    assert.match(check.output.summary, reason);
  }
});

test('the newest receipt on a member head decides, so a later failure revokes an earlier pass', async () => {
  const receipt = (f, conclusion, change) => ({ ...f.receipts[10], id: 30, conclusion,
    external_id: JSON.stringify({ ...JSON.parse(f.receipts[10].external_id), ...change }) });
  const withChecks = (f, extra) => { f.routes[checksRoute(h1)] = [{ total_count: 2, check_runs: [f.receipts[10], extra] }]; return plan(f); };
  let f = fixture();
  f.receipts[10].conclusion = 'failure';
  assert.equal((await withChecks(f, receipt(f, 'success', { sequence: started + 1 }))).conclusion, 'success');
  f = fixture();
  assert.match((await withChecks(f, receipt(f, 'failure', { sequence: started + 1 }))).output.summary, /#10 has no passing receipt/);
  f = fixture();
  assert.match((await withChecks(f, receipt(f, 'failure', { run: 4 }))).output.summary, /#10 has no passing receipt/);
  f = fixture();
  assert.match((await withChecks(f, receipt(f, 'success', {}))).output.summary, /#10 has no passing receipt/, 'ambiguous order');
  f = fixture();
  assert.match((await withChecks(f, receipt(f, 'success', { sequence: 2 }))).output.summary, /#10 has no bound receipt/);
});

test('only the current attempt of the queue workflow on a main queue ref is trusted', async () => {
  const mutations = [
    run => { run.event = 'workflow_dispatch'; },
    run => { run.path = '.github/workflows/other.yml'; },
    run => { run.head_branch = `gh-readonly-queue/feature/pr-11-${q1}`; },
    run => { run.display_title = 'waza-queue-v1 spoof'; },
    run => { run.run_attempt = 2; },
  ];
  for (const mutate of mutations) {
    const f = fixture();
    mutate(f.run);
    await assert.rejects(f.identity(), /pinned workflow|Invalid run/);
  }
});

test('publication rechecks live state and never overwrites a newer attempt', async () => {
  const f = fixture(), identity = await f.identity(), first = await planQueue(f.get, identity), { check } = first;
  f.pulls[10].head.sha = hex('3');
  assert.equal(await publishQueueCheck(f.get, (route, method, body) => {
    assert.deepEqual([route, method, body.conclusion], [`${repo}/check-runs`, 'POST', 'failure']);
    assert.match(body.output.summary, /changed during publication/);
    return { ...body, id: 79, app: { id: 6234645 } };
  }, identity, first), 79, 'a changed group never keeps an earlier success');
  f.pulls[10].head.sha = h1;
  const newer = { id: 80, app: { id: 6234645 }, name: 'independent-review', head_sha: q2,
    external_id: JSON.stringify({ ...JSON.parse(check.external_id), sequence: 6 }) };
  Object.assign(f.groupChecks, { total_count: 1, check_runs: [newer] });
  assert.equal(await publishQueueCheck(f.get, () => assert.fail('superseded write'), identity, first), undefined);
  newer.external_id = JSON.stringify({ ...JSON.parse(check.external_id), sequence: 4 });
  assert.equal(await publishQueueCheck(f.get, (route, method, body) => {
    assert.deepEqual([route, method], [`${repo}/check-runs/80`, 'PATCH']);
    return { ...newer, ...body };
  }, identity, first), 80);
  let listings = 0;
  const late = { ...newer, external_id: JSON.stringify({ ...JSON.parse(check.external_id), attempt: 2 }) };
  const get = path => path.endsWith(checksRoute(q2)) && ++listings === 2 ? [{ total_count: 1, check_runs: [late] }] : f.get(path);
  assert.equal(await publishQueueCheck(get, () => assert.fail('superseded during re-plan'), identity, first), undefined);
  assert.equal(listings, 2);
});

test('publication tolerates a group shrinking only because earlier members merged into main', async () => {
  const merge = f => {
    f.routes['git/ref/heads/main'].object.sha = q1;
    f.entries.nodes.pop();
    Object.assign(f.pulls[10], { state: 'closed', merged: true, merge_commit_sha: q1 });
    for (const [live, commit, status] of [[q1, reviewed, 'behind'], [q1, main, 'behind'], [q1, q1, 'identical']])
      f.routes[`compare/${live}...${commit}?per_page=1`] = { status, base_commit: { sha: live }, merge_base_commit: { sha: commit } };
  };
  const publish = async mutate => {
    const f = fixture(), identity = await f.identity(), first = await planQueue(f.get, identity);
    assert.equal(first.check.conclusion, 'success');
    mutate(f);
    let sent;
    await publishQueueCheck(f.get, (route, method, body) => (sent = body, { ...body, id: 81, app: { id: 6234645 } }), identity, first);
    return sent;
  };
  const merged = await publish(merge);
  assert.equal(merged.conclusion, 'success', merged.output.summary);
  assert.deepEqual(JSON.parse(merged.external_id), { v: 1, queue: true, base: q1, prs: [11], run: 70, attempt: 1, sequence: 5 });
  const cases = [
    [f => { merge(f); f.pulls[10].merged = false; }, 'removed without merging'],
    [f => { merge(f); f.routes[`compare/${q1}...${q1}?per_page=1`].status = 'diverged'; }, 'merge commit not on main'],
    [f => { merge(f); f.routes[`compare/${q1}...${main}?per_page=1`].status = 'diverged'; }, 'first base left main'],
    [f => { merge(f); f.pulls[10].head.sha = hex('4'); }, 'a different head merged'],
    [f => { merge(f); f.receipts[11].conclusion = 'failure'; }, 'remaining receipt failed'],
    [f => {
      f.entries.nodes[2].pullRequest = { number: 13, headRefOid: h1 };
      f.routes['pulls/13'] = { ...f.pulls[10], number: 13 };
      f.receipts[10].external_id = f.receipts[10].external_id.replace('"pr":10', '"pr":13');
      Object.assign(f.pulls[10], { state: 'closed', merged: true, merge_commit_sha: main });
      f.routes[`compare/${main}...${main}?per_page=1`] = { status: 'identical', base_commit: { sha: main }, merge_base_commit: { sha: main } };
    }, 'a PR outside the first group joined the chain'],
    [f => {
      const head = hex('5');
      Object.assign(f.entries.nodes[1].pullRequest, { headRefOid: head });
      f.pulls[11].head.sha = head;
      f.routes[checksRoute(head)] = [{ total_count: 1, check_runs: [{ ...f.receipts[11], id: 31, head_sha: head,
        external_id: f.receipts[11].external_id.replace(h2, head) }] }];
    }, 'a member moved to another passing head'],
    [f => {
      const newer = { ...f.receipts[10], id: 32, external_id: f.receipts[10].external_id.replace(`"sequence":${started}`, `"sequence":${started + 1}`) };
      f.routes[checksRoute(h1)] = [{ total_count: 2, check_runs: [f.receipts[10], newer] }];
    }, 'another passing receipt replaced the reviewed one'],
    [f => {
      f.receipts[10].external_id = f.receipts[10].external_id.replace(`"sequence":${started}`, `"sequence":${started + 1}`);
    }, 'a passing receipt was replaced in place on the same check'],
  ];
  for (const [mutate, why] of cases) {
    const sent = await publish(mutate);
    assert.equal(sent.conclusion, 'failure', why);
    assert.match(sent.output.summary, /changed during publication/, why);
  }
  const f = fixture(), identity = await f.identity();
  let merging = true;
  const get = path => (path.endsWith('/pulls/10') && merging && (merging = false, merge(f)), f.get(path));
  const midway = await planQueue(get, identity);
  assert.equal(merging, false, 'the member merged after membership was read');
  assert.equal(midway.check.conclusion, 'success', midway.check.output.summary);
  assert.deepEqual(JSON.parse(midway.check.external_id).prs, [11]);
  const g = fixture();
  merging = true;
  const closed = path => (path.endsWith('/pulls/10') && merging && (merging = false, merge(g), g.pulls[10].merged = false), g.get(path));
  assert.equal((await planQueue(closed, identity)).check.conclusion, 'failure', 'a member closed unmerged mid-evaluation');
  const h = fixture();
  h.receipts[11].conclusion = 'failure';
  const failed = await planQueue(h.get, identity);
  merge(h);
  h.receipts[11].conclusion = 'success';
  let sent;
  await publishQueueCheck(h.get, (route, method, body) => (sent = body, { ...body, id: 82, app: { id: 6234645 } }), identity, failed);
  assert.equal(sent.conclusion, 'failure', 'a failed first plan is never upgraded by a later shrink');
});

test('planning retries at most three times while main keeps moving', async () => {
  const f = fixture(), identity = await f.identity();
  f.pulls[10].draft = true;
  let reads = 0;
  const get = path => path.endsWith('/git/ref/heads/main') ? { object: { sha: hex(String(++reads % 10)) } } : f.get(path);
  assert.equal((await planQueue(get, identity)).check.conclusion, 'failure');
  assert.equal(reads, 5);
});

test('a retried plan must prove every member dropped since the earliest membership merged', async () => {
  const [q0, h0] = [hex('7'), hex('8')];
  const run = async merged9 => {
    const f = fixture(), identity = await f.identity();
    f.entries.nodes[2].baseCommit.oid = q0;
    f.entries.nodes.push({ headCommit: { oid: q0 }, baseCommit: { oid: main }, pullRequest: { number: 9, headRefOid: h0 } });
    f.routes[`git/commits/${q1}`].parents = [{ sha: q0 }];
    f.routes[`git/commits/${q0}`] = { sha: q0, parents: [{ sha: main }] };
    f.routes['pulls/9'] = { ...f.pulls[10], number: 9, head: { sha: h0 } };
    f.routes[checksRoute(h0)] = [{ total_count: 1, check_runs: [{ ...f.receipts[10], id: 9, head_sha: h0,
      external_id: f.receipts[10].external_id.replace('"pr":10', '"pr":9').replace(h1, h0) }] }];
    const behind = (live, commit) => { f.routes[`compare/${live}...${commit}?per_page=1`] = { status: live === commit ? 'identical' : 'behind',
      base_commit: { sha: live }, merge_base_commit: { sha: commit } }; };
    const merges = {
      9: () => {
        f.routes['git/ref/heads/main'].object.sha = q0;
        f.entries.nodes.pop();
        Object.assign(f.routes['pulls/9'], { state: 'closed', merged: merged9, merge_commit_sha: q0 });
        for (const commit of [reviewed, main, q0]) behind(q0, commit);
      },
      10: () => {
        f.routes['git/ref/heads/main'].object.sha = q1;
        f.entries.nodes.pop();
        Object.assign(f.pulls[10], { state: 'closed', merged: true, merge_commit_sha: q1 });
        for (const commit of [reviewed, main, q0, q1]) behind(q1, commit);
      },
    };
    const get = path => {
      const pr = /\/pulls\/(9|10)$/.exec(path)?.[1];
      if (merges[pr]) { merges[pr](); delete merges[pr]; }
      return f.get(path);
    };
    return (await planQueue(get, identity)).check;
  };
  const proven = await run(true);
  assert.equal(proven.conclusion, 'success', proven.output.summary);
  assert.deepEqual(JSON.parse(proven.external_id).prs, [11]);
  assert.equal((await run(false)).conclusion, 'failure', 'the first dropped member closed without merging');
});

function triggerOnly(text) {
  const lines = text.replace(/\r\n/g, '\n').split('\n').filter(line => !/^\s*(#|$)/.test(line));
  const at = line => lines.indexOf(line);
  const jobs = lines.slice(at('jobs:') + 1);
  return JSON.stringify(lines.filter(line => /^\S/.test(line))) === JSON.stringify(['name: Independent review queue',
    'run-name: waza-queue-v1 ${{ github.event.merge_group.head_sha }}', 'on:', 'permissions: {}', 'jobs:']) &&
    lines.slice(at('on:') + 1, at('permissions: {}')).join('\n') === '  merge_group:\n    types: [checks_requested]' &&
    jobs.filter(line => /^ {2}\S/.test(line)).length === 1 && jobs.filter(line => /^ {6}- /.test(line)).length === 1 &&
    jobs.every(line => /^ {2}[a-z-]+:$|^ {4}(if|runs-on|timeout-minutes|steps):|^ {6}- run: echo "[^"$`]*"$/.test(line));
}

test('the merge-group run only triggers the publisher and spends no model call', () => {
  const queue = readFileSync(join(__dirname, '..', 'workflows', 'independent-review-queue.yml'), 'utf8');
  assert.ok(triggerOnly(queue));
  assert.ok(triggerOnly(queue.replace(/\r?\n/g, '\r\n')));
  for (const [from, to] of [
    ['types: [checks_requested]', 'types: [destroyed]'], ['permissions: {}', 'permissions: write-all'],
    ['    steps:', '    uses: ./.github/workflows/independent-review-evidence.yml\n    steps:'],
    ['    steps:', '    permissions:\n      copilot-requests: write\n    steps:'],
    ['      - run: echo', '      - uses: actions/checkout@v7\n      - run: echo'],
    ['      - run: echo "', '      - run: echo "$(gh api user)'],
  ]) {
    const mutated = queue.replace(/\r\n/g, '\n').replace(from, to);
    assert.notEqual(mutated, queue.replace(/\r\n/g, '\n'), from);
    assert.equal(triggerOnly(mutated), false, to);
  }
  assert.equal(triggerOnly(`${queue}\n  second:\n    runs-on: ubuntu-latest\n`), false);
});
