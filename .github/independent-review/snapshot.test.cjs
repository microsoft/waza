'use strict';
const assert = require('node:assert/strict');
const { mkdtempSync, rmSync, writeFileSync } = require('node:fs');
const { tmpdir } = require('node:os');
const { join } = require('node:path');
const { test } = require('node:test');
const { authorProof, captureSnapshot, localGit, reviewedPulls, sourceFromEvent } = require('./snapshot.cjs');
const operator = { login: 'operator', id: 7, type: 'User' };

test('captures immutable test-merge and queue diffs without checking out the review target', async t => {
  const cwd = mkdtempSync(join(tmpdir(), 'waza-review-'));
  t.after(() => rmSync(cwd, { force: true, recursive: true }));
  const git = localGit(cwd);
  const o = (...args) => git(...args).toString().trim();
  git('init', '-q', '--initial-branch=main');
  git('config', 'core.autocrlf', 'false');
  const commit = (file, text) => {
    writeFileSync(join(cwd, file), text);
    git('add', '--', file);
    git('-c', 'user.name=Fixture', '-c', 'user.email=test@example.invalid', 'commit', '-q', '--no-gpg-sign', '-m', file);
    return o('rev-parse', 'HEAD');
  };
  const base = commit('base.txt', 'base\n');
  const text = 'new feature'.repeat(7 * 1024);
  const head = commit('feature.txt', `${text}\n`), feature = o('rev-parse', 'HEAD^{tree}');
  const target = o('-c', 'user.name=Fixture', '-c', 'user.email=test@example.invalid', 'commit-tree', feature, '-p', base, '-p', head, '-m', 'merge');
  const repository = 'microsoft/waza';
  const live = { number: 42, state: 'open', draft: false, mergeable: true, head: { sha: head }, base: { ref: 'main', sha: base, repo: { full_name: repository } }, merge_commit_sha: target };
  const event = { number: 42, action: 'ready_for_review', pull_request: live };
  const env = { GITHUB_EVENT_NAME: 'pull_request_target', GITHUB_REF: 'refs/heads/main', GITHUB_REPOSITORY: repository, GITHUB_RUN_ID: '12', GITHUB_RUN_ATTEMPT: '3' };
  const source = await sourceFromEvent(event, env, () => live);
  const pending = { ...live, mergeable: null, merge_commit_sha: base };
  let waited = 0;
  assert.deepEqual(await sourceFromEvent(event, env, () => waited ? live : pending, () => { waited++; }), source);
  assert.equal(waited, 1);
  await assert.rejects(sourceFromEvent(event, env, () => pending, () => {}), /still pending/);
  await assert.rejects(sourceFromEvent(event, env, () => ({ ...live, mergeable: false })), /merge conflicts/);
  const comment = { id: 11, user: operator, body: `waza-review-author-v1 ${head} human` };
  const commentEvent = { action: 'created', issue: { number: 42, pull_request: {} }, comment };
  const onComment = (event, permission = 'write') => sourceFromEvent(event, { ...env, GITHUB_EVENT_NAME: 'issue_comment' },
    url => url.includes('/pulls/') ? live : { user: operator, permission });
  assert.deepEqual(await onComment(commentEvent), source);
  await assert.rejects(onComment(commentEvent, 'read'), /Invalid review trigger/);
  await assert.rejects(onComment({ ...commentEvent, comment: { ...comment, body: comment.body.replace(head, base) } }), /no longer matches/);
  const dispatch = (permission, expected = target) => sourceFromEvent({ inputs: { pr: '42', target: expected }, sender: operator },
    { ...env, GITHUB_EVENT_NAME: 'workflow_dispatch' }, url => url.includes('/pulls/') ? live : { user: operator, permission });
  assert.deepEqual(await dispatch('write'), source);
  await assert.rejects(dispatch('read'), /Invalid review trigger/);
  await assert.rejects(dispatch('write', head), /no longer matches/);
  assert.ok(captureSnapshot(source, git).includes(`+${text}\n`));
  assert.throws(() => captureSnapshot({ ...source, head: 'a'.repeat(40) }, git), /Test-merge parents/);
  await assert.rejects(sourceFromEvent(event, env, () => ({ ...live, draft: true })), /no longer matches/);
  const { pr: _pr, head: _head, ...binding } = source;
  const group = { ...binding, event: 'merge_group', target: head };
  assert.ok(captureSnapshot(group, git).includes(`+${text}\n`));
  const entry = { headCommit: { oid: head }, baseCommit: { oid: base }, pullRequest: { number: 42, headRefOid: head } };
  const entries = { pageInfo: { hasNextPage: false }, nodes: [entry] };
  const get = () => ({ data: { repository: { mergeQueue: { entries } } } });
  assert.deepEqual(await reviewedPulls(group, git, get), [{ pr: 42, head }]);
  entries.nodes.push(entry);
  await assert.rejects(reviewedPulls(group, git, get), /not bound/);
  assert.throws(() => captureSnapshot({ ...group, base: target }, git));
  const pointer = hash => `version https://git-lfs.github.com/spec/v1\noid sha256:${hash.repeat(64)}\nsize 12\n`;
  const lfsBase = commit('runtime.bin', pointer('a'));
  const lfsHead = commit('runtime.bin', pointer('b'));
  assert.throws(() => captureSnapshot({ ...group, base: lfsBase, target: lfsHead }, git), /LFS object changes/);
});

test('author evidence requires a live writer and this exact head', async () => {
  const head = 'a'.repeat(40), pull = { pr: 42, head };
  const comment = { id: 11, user: operator, body: `waza-review-author-v1 ${head} human` };
  const get = (permission, comments = [comment], id = 8) => endpoint => endpoint.includes('comments') ?
    [comments] : endpoint.includes('/pulls/') ? { head: { sha: head }, user: { id } } : { user: operator, permission };
  assert.deepEqual(await authorProof(pull, get('write')), { ...pull, model: 'human', attestation: 11 });
  assert.deepEqual(await authorProof({ ...pull, commentId: 11 }, get('write')), { ...pull, model: 'human', attestation: 11 });
  await assert.rejects(authorProof({ ...pull, commentId: 12 }, get('write')), /not the verified author attestation/);
  await assert.rejects(authorProof(pull, get('read')));
  await assert.rejects(authorProof({ ...pull, head: 'b'.repeat(40) }, get('write')));
  await assert.rejects(authorProof(pull, get('write', [comment, { ...comment, id: 12 }])));
  await assert.rejects(authorProof(pull, get('write', [{ ...comment, body: comment.body.replace('human', 'hydrafusion') }])), /needs one authorized/);
  const bot = { ...comment, body: comment.body.replace('human', 'dependabot') };
  assert.deepEqual(await authorProof(pull, get('write', [bot], 49699333)), { ...pull, model: 'dependabot', attestation: 11 });
  await assert.rejects(authorProof(pull, get('write', [bot])), /did not match the live GitHub PR/);
  await assert.rejects(authorProof(pull, get('write', [comment], 49699333)), /did not match the live GitHub PR/);
});
