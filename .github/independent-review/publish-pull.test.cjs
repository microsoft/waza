'use strict';
const { test } = require('node:test');
const assert = require('node:assert/strict');
const { artifactId, repo, verifyRun } = require('./run-source.cjs');
const { planCheck: plan, publish } = require('./publish-pull.cjs');
const { confirmationSha256, reviewSha256 } = require('./verdict-v1.cjs');
const hex = letter => letter.repeat(40);
const [base, head, target, executed, trusted, root, updated] = [...'abcdef0'].map(hex);
const dispatcher = '.github/workflows/independent-review-dispatch.yml';
const producer = '.github/workflows/independent-review-evidence.yml';
const source = { event: 'pull_request', repository: 'microsoft/waza', pr: 42, base, head, target, run: '56', attempt: '2',
  reviewSha256: reviewSha256('reviewed\n') };
const { reviewSha256: _digest, ...commits } = source;
const planCheck = (get, identity, readVerdict, diff = 'reviewed\n', context) => plan(get, identity, readVerdict, reviewed => {
  assert.deepEqual(reviewed, commits);
  return { diff, context };
});
const author = { pr: 42, head, model: 'human', attestation: 9 };
const user = { login: 'operator', id: 8, type: 'User' };
const verdict = { version: 1, source, authors: [author],
  attempts: [{ requested: 'hydrafusion', model: 'gpt-6.2-sol', family: 'gpt', responseId: 'message' }], verdict: 'pass' };
function fixture() {
  const repository = { id: 42, full_name: 'microsoft/waza' };
  const run = { id: 56, run_attempt: 2, run_started_at: '2026-12-17T22:00:00Z', workflow_id: 7, path: dispatcher, status: 'completed',
    conclusion: 'success', event: 'workflow_dispatch', head_branch: 'main', head_sha: executed,
    display_title: `waza-review-v1 42 ${head}`, repository, head_repository: repository,
    referenced_workflows: [{ path: `microsoft/waza/${producer}@${executed}`, ref: 'refs/heads/main', sha: executed }] };
  const latest = { ...run }, live = { number: 42, state: 'open', draft: false, merge_commit_sha: target,
    head: { sha: head }, base: { sha: base, ref: 'main', repo: repository }, user };
  const blobs = [dispatcher, producer, ...['snapshot', 'review', 'verdict-v1', 'cited-context'].map(n => `.github/independent-review/${n}.cjs`)]
    .map(path => ({ path, mode: '100644', type: 'blob', sha: base }));
  const name = 'independent-review-v1-56-2';
  const artifact = { id: 234, name, size_in_bytes: 300, expired: false,
    workflow_run: { id: 56, head_sha: executed, repository_id: 42, head_repository_id: 42 } };
  const checks = { total_count: 0, check_runs: [] }, role = { user, permission: 'write' };
  const routes = {
    'actions/runs/56': latest, 'actions/runs/56/attempts/2': run,
    'actions/workflows/independent-review-dispatch.yml': { id: 7, path: dispatcher },
    [`actions/runs/56/artifacts?name=${name}&per_page=2`]: { total_count: 1, artifacts: [artifact] },
    [`git/commits/${executed}`]: { sha: executed, tree: { sha: root } },
    [`git/commits/${trusted}`]: { sha: trusted, tree: { sha: updated } },
    [`git/trees/${root}?recursive=1`]: { sha: root, truncated: false, tree: structuredClone(blobs) },
    [`git/trees/${updated}?recursive=1`]: { sha: updated, truncated: false, tree: blobs },
    'pulls/42': live,
    'issues/42/comments?per_page=100': [[{ id: 9, user, body: `waza-review-author-v1 ${head} human` }]],
    'collaborators/operator/permission': role,
    [`commits/${head}/check-runs?check_name=independent-review&app_id=6234645&filter=all&per_page=100`]: [checks],
  };
  const get = (path, flag, filter) => {
    if (path.includes('/git/trees/')) {
      assert.equal(flag, '--jq');
      for (const { path: file } of blobs) assert.ok(filter.includes(JSON.stringify(file)));
    }
    return routes[path.slice(repo.length + 1)] ?? assert.fail(path);
  };
  return { get, run, latest, live, blobs, checks, artifact, role, verify: () => verifyRun(get, 56, 2, trusted) };
}
const bytes = value => () => Buffer.from(`${JSON.stringify(value)}\n`);
test('only the current bound main attempt and its exact artifact can pass', async () => {
  const f = fixture(), identity = await f.verify();
  assert.equal(await artifactId(f.get, identity), 234);
  f.live.base.sha = root;
  f.live.merge_commit_sha = updated;
  const check = await planCheck(f.get, identity, bytes(verdict));
  assert.equal(check.output.text, undefined);
  const refuted = { ...verdict, findings: [{ severity: 'medium', path: 'a.go', line: 4, message: 'Unknown key.', disposition: 'refuted' }],
    confirmer: [{ requested: 'claude-sonnet-5.5', model: 'claude-sonnet-5.5', family: 'claude', responseId: 'confirm' }] };
  const context = '{"target":"ccc","files":[{"path":"a.go","kind":"whole","excerpts":[{"startLine":1,"text":"safe"}]}]}';
  assert.equal((await planCheck(f.get, identity, bytes(refuted), 'reviewed\n', context)).conclusion, 'failure');
  refuted.source = { ...source, reviewSha256: confirmationSha256('reviewed\n', refuted.findings, context) };
  const advisory = await planCheck(f.get, identity, bytes(refuted), 'reviewed\n', context);
  assert.equal(advisory.conclusion, 'success');
  assert.equal((await planCheck(f.get, identity, bytes(refuted), 'reviewed\n', context.replace('safe', 'unsafe'))).conclusion, 'failure');
  assert.equal((await planCheck(f.get, identity, bytes({
    ...refuted, findings: [{ ...refuted.findings[0], line: 5 }],
  }), 'reviewed\n', context)).conclusion, 'failure');
  assert.match(advisory.output.summary, /claude-sonnet-5\.5 refuted 1 advisory finding/);
  assert.equal(advisory.output.text, '- Advisory (medium) `a.go:4`: Unknown key.');
  assert.equal(await publish(f.get, (route, method, body) => {
    assert.deepEqual([route, method, body.conclusion, body.head_sha], [`${repo}/check-runs`, 'POST', 'success', head]);
    assert.deepEqual(JSON.parse(body.external_id), { v: 1, pr: 42, ref: 'main', base, head, run: 56, attempt: 2,
      sequence: Date.parse(f.run.run_started_at) });
    return { ...body, id: 19, app: { id: 6234645 } };
  }, identity, check), 19);
  f.artifact.workflow_run.id++;
  assert.equal(await artifactId(f.get, identity), undefined);
  f.role.permission = 'read';
  assert.equal((await planCheck(f.get, identity, bytes(verdict))).conclusion, 'failure');
  f.latest.run_attempt++;
  await assert.rejects(f.verify(), /no longer current/);
  await assert.rejects(publish(f.get, () => assert.fail('obsolete write'), identity, check), /changed before publication/);
  f.latest.run_attempt--;
  f.run.event = f.latest.event = 'issue_comment';
  await assert.rejects(f.verify(), /Not a completed main dispatch/);
});
test('untrusted source, malformed verdict and a newer PR head cannot pass', async () => {
  const f = fixture(), identity = await f.verify();
  for (const data of [() => Buffer.from('{'), bytes({ ...verdict, source: { ...source, head: base } }), bytes({ ...verdict, source: commits })]) {
    assert.equal((await planCheck(f.get, identity, data)).conclusion, 'failure');
  }
  assert.equal((await planCheck(f.get, identity, bytes(verdict))).conclusion, 'success');
  assert.equal((await planCheck(f.get, identity, bytes(verdict), 'reviewed\n{"path":"docs/images/swapped.png"}\n')).conclusion, 'failure');
  for (const [obj, key, bad] of [[f.blobs[2], 'sha', head],
    [f.run.referenced_workflows[0], 'ref', 'refs/heads/feature'], [f.blobs[0], 'sha', head]]) {
    const pinned = obj[key];
    obj[key] = bad;
    assert.equal((await planCheck(f.get, await f.verify(), bytes(verdict))).conclusion, 'failure');
    obj[key] = pinned;
  }
  f.live.head.sha = target;
  await assert.rejects(planCheck(f.get, identity, bytes(verdict)), /no longer matches/);
});
test('artifactless rerun on a draft supersedes an older pass from a later dispatch', async () => {
  const f = fixture(), identity = await f.verify();
  f.live.draft = true;
  const check = await planCheck(f.get, identity, null);
  assert.equal((await planCheck(f.get, identity, bytes(verdict))).conclusion, 'failure');
  const old = { ...check, id: 19, app: { id: 6234645 }, conclusion: 'success' };
  const prior = JSON.parse(old.external_id);
  Object.assign(f.checks, { total_count: 1, check_runs: [old] });
  old.external_id = JSON.stringify({ ...prior, run: 57, sequence: prior.sequence - 1000 });
  assert.equal(await publish(f.get, (route, method, body) => {
    assert.deepEqual([route, method, body.conclusion], [`${repo}/check-runs/19`, 'PATCH', 'failure']);
    return { ...old, ...body };
  }, identity, check), 19);
  old.external_id = JSON.stringify({ ...prior, sequence: prior.sequence + 1000 });
  assert.equal(await publish(f.get, () => assert.fail('superseded write'), identity, check), undefined);
  old.external_id = JSON.stringify({ ...prior, sequence: undefined });
  f.checks.check_runs.push({ ...old, id: 20 });
  f.checks.total_count++;
  const patched = [];
  await publish(f.get, (route, method, body) => {
    const previous = f.checks.check_runs.find(item => route === `${repo}/check-runs/${item.id}`);
    assert.deepEqual([method, body.conclusion], ['PATCH', 'failure']);
    patched.push(previous.id);
    return { ...previous, ...body };
  }, identity, { ...check, conclusion: 'success' });
  assert.deepEqual(patched, [19, 20]);
});
