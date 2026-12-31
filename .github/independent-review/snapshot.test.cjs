'use strict';
const assert = require('node:assert/strict');
const { mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } = require('node:fs');
const { tmpdir } = require('node:os');
const { createHash } = require('node:crypto');
const { join } = require('node:path');
const { test } = require('node:test');
const { crc32, deflateRawSync, deflateSync } = require('node:zlib');
const { citedContext } = require('./cited-context.cjs');
const { review: runReview } = require('./review.cjs');
const { confirmationSha256, reviewSha256, validateVerdict } = require('./verdict-v1.cjs');
const { authorProof, captureSnapshot, failure, localGit, main, reviewInput, sourceFromEvent } = require('./snapshot.cjs');
const operator = { login: 'operator', id: 7, type: 'User' };
const stranger = { login: 'stranger', id: 9, type: 'User' };
const chunk = (type, data) => {
  const bytes = Buffer.concat([Buffer.alloc(4), Buffer.from(type, 'latin1'), data, Buffer.alloc(4)]);
  bytes.writeUInt32BE(data.length);
  bytes.writeUInt32BE(crc32(bytes.subarray(4, 8 + data.length)), 8 + data.length);
  return bytes;
};
// Minimal real images: a 1x1 grayscale PNG whose IDAT inflates to one filtered scanline, and Pillow-encoded 1x1 images.
const png = (seed, image = chunk('IDAT', deflateSync(Buffer.from([0, 0])))) => Buffer.concat([Buffer.from('89504e470d0a1a0a', 'hex'),
  chunk('IHDR', Buffer.from([0, 0, 0, 1, 0, 0, 0, 1, 8, 0, 0, 0, 0])), chunk('tEXt', Buffer.from(`seed\0${seed}`)), image, chunk('IEND', Buffer.alloc(0))]);
const jpeg = Buffer.from(`ffd8ffe000104a46494600010100000100010000ffdb004300${'ff'.repeat(64)}ffc0000b080001000101011100` +
  'ffc40014000100000000000000000000000000000003ffc40014100100000000000000000000000000000000ffda0008010100003f0037ffd9', 'hex');
const gif = Buffer.from('474946383761010001008000000000000000002c000000000100010000080400010404003b', 'hex');
const vp8l = Buffer.from('2f00000000071011fd0f4444ff03', 'hex');
const riff = (...chunks) => {
  const body = Buffer.concat([Buffer.from('WEBP'), ...chunks.map(([type, data]) => {
    const size = Buffer.alloc(4);
    size.writeUInt32LE(data.length);
    return Buffer.concat([Buffer.from(type, 'latin1'), size, data, Buffer.alloc(data.length & 1)]);
  })]);
  const size = Buffer.alloc(4);
  size.writeUInt32LE(body.length);
  return Buffer.concat([Buffer.from('RIFF'), size, body]);
};
const webp = riff(['VP8L', vp8l]);
const lossy = riff(['VP8 ', Buffer.from('3001009d012a010001000cc0ce25a400037000feec670000', 'hex')]);
const animated = (frame = riff(['VP8L', vp8l]).subarray(12)) => riff(['VP8X', Buffer.from('02000000000000000000', 'hex')],
  ['ANIM', Buffer.alloc(6)], ['ANMF', Buffer.concat([Buffer.from('00000000000000000000000064000000', 'hex'), frame])]);

test('captures immutable test-merge diffs without checking out the review target', async t => {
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
  git('switch', '-c', 'feature');
  const text = 'new feature'.repeat(7 * 1024);
  const head = commit('feature.txt', `${text}\n`), feature = o('rev-parse', 'HEAD^{tree}');
  const merge = (tree, ...parents) => o('-c', 'user.name=Fixture', '-c', 'user.email=test@example.invalid',
    'commit-tree', tree, ...parents.flatMap(parent => ['-p', parent]), '-m', 'merge');
  const target = merge(feature, base, head);
  git('switch', 'main');
  const advanced = commit('main.txt', 'advanced main\n');
  const main = commit('later.txt', 'later main\n');
  const regenerated = merge(o('merge-tree', '--write-tree', advanced, head), advanced, head);
  const repository = 'microsoft/waza';
  const live = { number: 42, state: 'open', draft: false, mergeable: true, head: { sha: head }, base: { ref: 'main', sha: base, repo: { full_name: repository } }, merge_commit_sha: target };
  const event = { number: 42, action: 'ready_for_review', pull_request: live };
  const env = { GITHUB_EVENT_NAME: 'pull_request_target', GITHUB_REF: 'refs/heads/main', GITHUB_REPOSITORY: repository, GITHUB_RUN_ID: '12', GITHUB_RUN_ATTEMPT: '3' };
  const source = await sourceFromEvent(event, env, () => live);
  const attestation = { id: 11, user: operator, body: `waza-review-author-v1 ${head} human` };
  const ref = { ref: 'refs/heads/main', object: { type: 'commit', sha: main } };
  const comparison = mergeBase => ({ status: 'behind', base_commit: { sha: main }, merge_base_commit: { sha: mergeBase } });
  const mainRefRoute = 'repos/microsoft/waza/git/ref/heads/main';
  const compareRoute = parent => `repos/microsoft/waza/compare/${main}...${parent}?per_page=1`;
  const attested = url => {
    if (url === mainRefRoute) return ref;
    if (url === compareRoute(base)) return comparison(base);
    if (url === compareRoute(advanced)) return comparison(advanced);
    if (url.includes('/comments')) return [[attestation]];
    if (url.includes('/pulls/')) return live;
    assert.equal(url, 'repos/microsoft/waza/collaborators/operator/permission');
    return { user: operator, permission: 'write' };
  };
  const fetches = [], fetching = (...args) => args[0] === 'fetch' ? fetches.push(args) : git(...args);
  const input = await reviewInput(event, env, attested, fetching);
  assert.deepEqual([input.source, input.authors, fetches.length], [{ ...source, reviewSha256: reviewSha256(input.diff) }, [{ pr: 42, head, model: 'human', attestation: 11 }], 1]);
  assert.ok(input.diff.includes(`+${text}\n`));
  const capturePull = (update = {}, routes = {}) => reviewInput(event, env, url =>
    Object.hasOwn(routes, url) ? routes[url] : url.includes('/pulls/') ? { ...live, ...update } : attested(url), fetching, () => {});
  await t.test('records the actual merge base and excludes main-only changes when the PR API base lags', async () => {
    const result = await capturePull({ merge_commit_sha: regenerated });
    assert.notEqual(advanced, live.base.sha);
    assert.deepEqual(result.source, { ...source, base: advanced, target: regenerated, reviewSha256: reviewSha256(input.diff) });
    assert.equal(fetches.at(-1).at(-1), regenerated);
    assert.equal(result.diff, input.diff);
  });
  await t.test('accepts a merge whose first parent is the exact main tip', async () => {
    const tip = merge(o('merge-tree', '--write-tree', main, head), main, head);
    const result = await capturePull({ merge_commit_sha: tip }, {
      [compareRoute(main)]: { status: 'identical', base_commit: { sha: main }, merge_base_commit: { sha: main } },
    });
    assert.equal(result.source.base, main);
    assert.equal(result.diff, input.diff);
  });
  await t.test('rejects a non-head second parent and non-two-parent commits', async () => {
    for (const parents of [[advanced, base], [advanced], [advanced, head, base]]) {
      await assert.rejects(capturePull({ merge_commit_sha: merge(feature, ...parents) }), /Test-merge parents/);
    }
  });
  await t.test('rejects a first parent off main and malformed ancestry evidence', async () => {
    const offMain = merge(feature, base), offMainTarget = merge(feature, offMain, head);
    await assert.rejects(capturePull({ merge_commit_sha: offMainTarget }, {
      [compareRoute(offMain)]: { ...comparison(base), status: 'diverged' },
    }), /base is not on main/);
    for (const compare of [{ ...comparison(advanced), status: 'ahead' },
      { ...comparison(advanced), base_commit: { sha: base } }, { ...comparison(advanced), merge_base_commit: { sha: base } }]) {
      await assert.rejects(capturePull({ merge_commit_sha: regenerated }, {
        [compareRoute(advanced)]: compare,
      }), /base is not on main/);
    }
    for (const invalidRef of [{ ...ref, ref: 'refs/tags/main' }, { ...ref, object: { ...ref.object, type: 'tag' } },
      { ...ref, object: { ...ref.object, sha: `${main}\n` } }]) {
      await assert.rejects(capturePull({}, { [mainRefRoute]: invalidRef }), /Invalid main ref/);
    }
  });
  await assert.rejects(capturePull({ merge_commit_sha: null }), /still pending/);
  await assert.rejects(capturePull({ base: { ...live.base, ref: 'other' } }), /no longer matches/);
  await assert.rejects(capturePull({ base: { ...live.base, repo: { full_name: 'other/waza' } } }), /no longer matches/);
  await assert.rejects(capturePull({ base: { ...live.base, sha: advanced } }), /no longer matches/);
  let commentReads = 0;
  const racing = url => url.includes('/comments') && commentReads++ ? [[attestation, { ...attestation, id: 12 }]] : attested(url);
  await assert.rejects(reviewInput(event, env, racing, fetching), /conflicting/);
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
  const dispatch = (permission, expected = head) => sourceFromEvent({ inputs: { pr: '42', head: expected }, sender: operator },
    { ...env, GITHUB_EVENT_NAME: 'workflow_dispatch' }, url => url.includes('/pulls/') ? live : { user: operator, permission });
  assert.deepEqual(await dispatch('write'), source);
  await assert.rejects(dispatch('read'), /Invalid review trigger/);
  await assert.rejects(dispatch('write', target), /no longer matches/);
  let reads = 0;
  const moved = url => !url.includes('/pulls/') ? { user: operator, permission: 'write' } :
    reads++ ? { ...live, head: { sha: base } } : { ...live, mergeable: null };
  await assert.rejects(sourceFromEvent({ inputs: { pr: '42', head }, sender: operator },
    { ...env, GITHUB_EVENT_NAME: 'workflow_dispatch' }, moved, () => {}), /no longer matches/);
  assert.ok(captureSnapshot(source, git).includes(`+${text}\n`));
  assert.throws(() => captureSnapshot({ ...source, head: 'a'.repeat(40) }, git), /Test-merge parents/);
  assert.equal(captureSnapshot({ ...source, base: advanced, target: regenerated }, git), input.diff);
  assert.throws(() => captureSnapshot({ ...source, target: regenerated }, git), /Test-merge parents/);
  await assert.rejects(sourceFromEvent(event, env, () => ({ ...live, draft: true })), /no longer matches/);
  let proofs = 0;
  const revoked = url => url.includes('/comments') ? (proofs++ ? [[]] : [[attestation]]) : attested(url);
  await assert.rejects(reviewInput(event, env, revoked, fetching), /PR 42 needs one authorized author attestation/);
  const queueRef = `refs/heads/gh-readonly-queue/main/pr-42-${base}`;
  const queued = { action: 'checks_requested', merge_group: { head_sha: head, base_sha: base, base_ref: 'refs/heads/main', head_ref: queueRef } };
  const queueEnv = { ...env, GITHUB_EVENT_NAME: 'merge_group', GITHUB_SHA: head, GITHUB_REF: queueRef };
  await assert.rejects(sourceFromEvent(queued, queueEnv, attested), /Invalid review trigger/);
  const pointer = hash => `version https://git-lfs.github.com/spec/v1\noid sha256:${hash.repeat(64)}\nsize 12\n`;
  const lfsBase = commit('runtime.bin', pointer('a'));
  const lfsHead = commit('runtime.bin', pointer('b'));
  const lfsTarget = merge(o('rev-parse', `${lfsHead}^{tree}`), lfsBase, lfsHead);
  assert.throws(() => captureSnapshot({ ...source, base: lfsBase, head: lfsHead, target: lfsTarget }, git), /LFS object changes/);
});

test('the reviewer receives whole changed functions, or the 3-line-context patch over the cap', t => {
  const cwd = mkdtempSync(join(tmpdir(), 'waza-review-'));
  t.after(() => rmSync(cwd, { force: true, recursive: true }));
  const git = localGit(cwd), o = (...args) => git(...args).toString().trim();
  const author = ['-c', 'user.name=Fixture', '-c', 'user.email=test@example.invalid'];
  git('init', '-q', '--initial-branch=main');
  git('config', 'core.autocrlf', 'false');
  const commit = (file, text) => {
    writeFileSync(join(cwd, file), text);
    git('add', '--', file);
    git(...author, 'commit', '-q', '--no-gpg-sign', '-m', file);
    return o('rev-parse', 'HEAD');
  };
  const review = (base, head) => ({ event: 'pull_request', repository: 'microsoft/waza', pr: 42, head, base,
    target: o(...author, 'commit-tree', `${head}^{tree}`, '-p', base, '-p', head, '-m', 'merge'), run: '12', attempt: '3' });
  const lines = (count, line) => Array.from({ length: count }, (_, i) => line(i));
  const shutdown = value => ['func shutdown(keepWorkspace bool) error {', '\tif keepWorkspace {', `\t\tcleanupErr := retain(${value})`,
    ...lines(8, i => `\t\tlog(${i})`), '\t\treturn cleanupErr', '\t}', ...lines(8, i => `\tstep(${i})`), `\treturn retry(${value})`, '}'];
  const source = value => ['package execution', '', ...shutdown(value), ''].join('\n');
  const before = shutdown('a'), after = shutdown('b');
  const base = commit('mock.go', source('a')), head = commit('mock.go', source('b'));
  const diff = captureSnapshot(review(base, head), git);
  const whole = before.flatMap((line, i) => line === after[i] ? [` ${line}`] : [`-${line}`, `+${after[i]}`]).join('\n');
  assert.equal(diff.match(/^@@ /gm).length, 1);
  assert.ok(diff.includes(`\n${whole}\n`));

  const notices = t.mock.method(console, 'error', () => {});
  const large = value => ['func large() {', ...lines(10_000, i => `\tkeep(${i})`), `\treturn ${value}`, '}', ''].join('\n');
  const wide = commit('large.go', large('a')), changed = review(wide, commit('large.go', large('b')));
  const plain = git('diff', '--no-ext-diff', '--no-textconv', '--no-renames', '--no-color', wide, changed.target, '--');
  assert.equal(captureSnapshot(changed, git), plain.toString());
  assert.ok(plain.length < 1024);
  assert.throws(() => captureSnapshot(review(changed.head, commit('notes.txt', `${'x'.repeat(100 * 1024)}\n`)), git),
    { oversize: true, message: /exceeds the cap, over the 96 KiB review cap\. Route: split this PR into a stack/ });
  const notice = '::notice title=Independent review::Whole-function patch exceeds 96 KiB; reviewing the 3-line-context patch';
  assert.deepEqual(notices.mock.calls.map(call => call.arguments), [[notice], [notice]]);
});

test('only the confirmer sees unchanged cited code from the test merge', t => {
  const cwd = mkdtempSync(join(tmpdir(), 'waza-review-'));
  t.after(() => rmSync(cwd, { force: true, recursive: true }));
  const git = localGit(cwd), o = (...args) => git(...args).toString().trim();
  const author = ['-c', 'user.name=Fixture', '-c', 'user.email=test@example.invalid'];
  git('init', '-q', '--initial-branch=main');
  git('config', 'core.autocrlf', 'false');
  const commit = (name, text) => {
    writeFileSync(join(cwd, name), text);
    git('add', '--', name);
    git(...author, 'commit', '--no-gpg-sign', '-qm', name);
    return o('rev-parse', 'HEAD');
  };
  const guard = 'func trim() {', sorted = '\tsortByTime()';
  const small = value => ['package spool', '', guard, sorted, '}', '', 'func merge() {',
    `\tappendBatch(${value})`, '\ttrim()', '}', ''].join('\n');
  const large = ['package spool', '', guard, sorted, '}', '', 'func huge() {',
    ...Array.from({ length: 1000 }, (_, i) => `\twork(${i})`), '}', ''].join('\n');
  commit('large.go', large);
  commit('spool.go', small(1));
  commit('long.go', 'x'.repeat(1024 * 1024));
  git('switch', '-qc', 'feature');
  const head = commit('spool.go', small(2));
  git('switch', '-q', 'main');
  const upstream = '// main-only line\u2028@@ -1 +1,9 @@\n';
  commit('large.go', (upstream + large).replace(sorted, '\tkeepAppendOrder()'));
  const base = commit('drift.go', 'func check() { return }\n');
  const target = o(...author, 'commit-tree', '--no-gpg-sign', o('merge-tree', '--write-tree', base, head),
    '-p', base, '-p', head, '-m', 'merge');
  writeFileSync(join(cwd, 'spool.go'), 'not the reviewed file\n');
  const source = { event: 'pull_request', repository: 'microsoft/waza', pr: 42, head, base, target, run: '12', attempt: '3' };
  const diff = captureSnapshot(source, git);
  const authors = [{ pr: 42, head, model: 'human', attestation: 11 }];
  const findings = [{ severity: 'medium', path: 'spool.go', line: 8, message: 'Trimming keeps append order.' },
    { severity: 'medium', path: 'large.go', line: 4, message: 'The merged trim has no sorting guard.' },
    { severity: 'medium', path: 'large.go', line: 9, message: 'An oversized function is not evidence.' },
    { severity: 'medium', path: 'long.go', line: 1, message: 'An oversized line is not evidence.' },
    { severity: 'medium', path: 'drift.go', line: 1, message: 'A file introduced on main can be cited.' }];
  let checkedContext;
  const verdict = runReview({ source: { ...source, reviewSha256: reviewSha256(diff) }, authors, diff }, (model, text, kind) => {
    if (kind === 'review') {
      assert.equal(text, diff);
      assert.ok(text.includes('+\tappendBatch(2)'));
      assert.ok(!text.includes(sorted));
    } else {
      checkedContext = text.split('\n')[3];
      const { target: merge, files } = JSON.parse(checkedContext);
      assert.equal(merge, target);
      assert.equal(files[0].kind, 'whole');
      assert.equal(files[0].excerpts[0].text, small(2));
      const shifted = files[1];
      assert.notEqual(o('rev-parse', `${head}:large.go`), o('rev-parse', `${target}:large.go`));
      assert.equal(shifted.blob, o('rev-parse', `${target}:large.go`));
      assert.equal(shifted.kind, 'functions');
      assert.equal(shifted.excerpts.length, 1);
      const [{ startLine, text: excerpt }] = shifted.excerpts;
      assert.equal(excerpt.split('\n')[findings[1].line - startLine], guard);
      assert.equal(excerpt.split('\n')[findings[1].line + 1 - startLine], '\tkeepAppendOrder()');
      assert.ok(!excerpt.includes(sorted));
      assert.deepEqual(shifted.omitted, [9]);
      assert.equal(files[2].kind, 'unavailable');
      assert.equal(files[3].kind, 'whole');
      assert.ok(files.every(file => Buffer.byteLength(JSON.stringify(file)) <= 8 * 1024));
    }
    return { status: 0, stdout: JSON.stringify({ type: 'assistant.message', data: {
      model: kind === 'review' ? 'mai-code-2' : model, messageId: 'fixture',
      content: JSON.stringify(kind === 'review' ? { verdict: 'findings', findings } :
        { dispositions: findings.map((_, i) => i === 1 ? 'confirmed' : 'refuted') }),
    } }) };
  }, (subject, claims) => citedContext(subject, claims, git));
  const reviewed = { ...source, reviewSha256: confirmationSha256(diff, findings, checkedContext) };
  const { findings: results } = validateVerdict(verdict, reviewed, authors);
  assert.deepEqual(results.slice(0, 2).map(finding => finding.disposition), ['refuted', 'confirmed']);
});

test('an oversize lockfile rollup is reviewed through a lossless JSON summary with supply-chain flags', t => {
  const cwd = mkdtempSync(join(tmpdir(), 'waza-review-'));
  t.after(() => rmSync(cwd, { force: true, recursive: true }));
  const git = localGit(cwd), o = (...args) => git(...args).toString().trim();
  const author = ['-c', 'user.name=Fixture', '-c', 'user.email=test@example.invalid'];
  git('init', '-q', '--initial-branch=main');
  git('config', 'core.autocrlf', 'false');
  mkdirSync(join(cwd, 'docs', 'images'), { recursive: true });
  const commit = files => {
    for (const [file, text] of Object.entries(files)) {
      writeFileSync(join(cwd, file), text);
      git('add', '--', file);
    }
    git(...author, 'commit', '-q', '--no-gpg-sign', '-m', 'change');
    return o('rev-parse', 'HEAD');
  };
  const review = (base, head) => ({ event: 'pull_request', repository: 'microsoft/waza', pr: 42, head, base,
    target: o(...author, 'commit-tree', `${head}^{tree}`, '-p', base, '-p', head, '-m', 'merge'), run: '12', attempt: '3' });
  const tarball = (name, version, host = 'registry.npmjs.org') => `https://${host}/${name}/-/${name}-${version}.tgz`;
  const integrity = (name, version) => `sha512-${createHash('sha512').update(`${name}@${version}`).digest('base64')}`;
  const entry = (name, version, extra = {}) => ({ version, resolved: tarball(name, version), integrity: integrity(name, version), ...extra });
  const lock = packages => `${JSON.stringify({ name: 'site', lockfileVersion: 3, packages }, null, 2)}\n`;
  const filler = version => Object.fromEntries(Array.from({ length: 300 }, (_, i) => [`node_modules/filler-${i}`, entry(`filler-${i}`, version)]));
  const before = { '': { dependencies: { moved: '^1.0.0' } }, 'node_modules/moved': entry('moved', '1.0.0'),
    'node_modules/rehosted': entry('rehosted', '1.0.0'), 'node_modules/resigned': entry('resigned', '1.0.0'),
    'node_modules/gone': entry('gone', '2.0.0'), 'node_modules/linked': { resolved: 'packages/linked', link: true },
    'node_modules/queried': entry('queried', '1.0.0'), 'node_modules/gained': { version: '1.0.0', integrity: integrity('gained', '1.0.0') },
    ...filler('1.0.0') };
  const after = { '': { dependencies: { moved: '^1.1.0' } }, 'node_modules/moved': entry('moved', '1.1.0', { dependencies: { left: '^3.0.0' } }),
    'node_modules/rehosted': { ...entry('rehosted', '1.0.0'), resolved: tarball('rehosted', '1.0.0', 'evil.example') },
    'node_modules/resigned': { ...entry('resigned', '1.0.0'), integrity: 'sha512-forged' },
    'node_modules/swapped': { ...entry('swapped', '1.0.0'), resolved: tarball('other', '9.9.9'), hasInstallScript: true },
    'node_modules/queried': { ...entry('queried', '1.0.0'), resolved: `${tarball('queried', '1.0.0')}?token=x` },
    'node_modules/gained': entry('gained', '1.0.0', { resolved: tarball('gained', '1.0.0', 'unseen.example') }),
    'node_modules/bare': { version: '1.0.0' }, 'node_modules/packed': { version: '1.0.0', inBundle: true },
    'node_modules/evil\n! ["forged"]': { ...entry('evil', '1.0.0'), resolved: tarball('evil', '1.0.0', 'cdn.example') }, ...filler('1.0.1') };
  const sum = lines => `${lines.join('\n')}\n`;
  const base = commit({ 'docs/images/shot.png': png('a'), 'package.json': '{"dependencies":{"moved":"^1.0.0"}}\n', 'package-lock.json': lock(before),
    'go.sum': sum(['example.com/a v1.0.0 h1:old=', 'example.com/b v1.0.0 h1:same=']) });
  const magic = ':(glob)weird/package-lock.json';
  writeFileSync(join(cwd, 'magic.json'), lock({ 'node_modules/hidden': entry('hidden', '6.6.6') }));
  // Windows Git refuses NTFS-invalid names by default; the reviewer runs on Linux where this name is legal.
  git('-c', 'core.protectNTFS=false', 'update-index', '--add', '--cacheinfo', `100644,${o('hash-object', '-w', 'magic.json')},${magic}`);
  const head = commit({ 'docs/images/shot.png': png('b'), 'package.json': '{"dependencies":{"moved":"^1.1.0"}}\n', 'package-lock.json': lock(after),
    'go.sum': sum(['example.com/a v1.1.0 h1:new=', 'example.com/b v1.0.0 h1:moved=']) });
  const notices = t.mock.method(console, 'error', () => {});
  const raw = git('diff', '--no-color', base, head, '--');
  assert.ok(raw.length > 96 * 1024);
  const short = (name, version) => `${integrity(name, version).slice(0, 24)}…`;
  const diff = captureSnapshot(review(base, head), git), lines = diff.split('\n');
  assert.ok(Buffer.byteLength(diff) <= 96 * 1024);
  assert.match(diff, /^diff --git a\/package\.json b\/package\.json\n[^]*^\+\{"dependencies":\{"moved":"\^1\.1\.0"\}\}$/m);
  assert.doesNotMatch(diff, /^diff --git a\/(?:package-lock\.json|go\.sum|:\(glob\))/m);
  for (const record of [
    `== ${JSON.stringify(magic)}`, `["+","node_modules/hidden",{"version":"6.6.6","resolved":"conventional tarball on registry.npmjs.org","integrity":"${short('hidden', '6.6.6')}"}]`,
    '== "go.sum"', '! ["hash changed for the same version","example.com/b","v1.0.0"]', '["example.com/a",["v1.0.0 h1:old="],["v1.1.0 h1:new="]]', '["+","node_modules/packed",{"version":"1.0.0","inBundle":true}]',
    '== "package-lock.json"', '! ["resolved host changed","node_modules/rehosted","registry.npmjs.org","evil.example"]',
    '! ["new resolved host","node_modules/evil\\n! [\\"forged\\"]","cdn.example"]',
    '! ["integrity changed without a version or URL change","node_modules/resigned"]',
    `! ["nonconventional resolved URL","node_modules/swapped","${tarball('other', '9.9.9')}"]`,
    '! ["install script","node_modules/swapped","1.0.0"]', `["-","node_modules/gone",{"version":"2.0.0","resolved":"conventional tarball on registry.npmjs.org","integrity":"${short('gone', '2.0.0')}"}]`,
    '["-","node_modules/linked",{"resolved":"packages/linked","link":true}]',
    `! ["nonconventional resolved URL","node_modules/queried","${tarball('queried', '1.0.0')}?token=x"]`,
    '! ["new resolved host","node_modules/gained","unseen.example"]', '! ["no integrity","node_modules/bare"]',
    '["~","",[[["dependencies","moved"],"~","^1.0.0","^1.1.0"]]]',
    `["~","node_modules/moved",[[["dependencies"],"+",{"left":"^3.0.0"}],[["integrity"],"~","${short('moved', '1.0.0')}","${short('moved', '1.1.0')}"],[["version"],"~","1.0.0","1.1.0"]]]`,
    `["~","node_modules/filler-0",[[["integrity"],"~","${short('filler-0', '1.0.0')}","${short('filler-0', '1.0.1')}"],[["version"],"~","1.0.0","1.0.1"]]]`,
    `["+","node_modules/evil\\n! [\\"forged\\"]",{"version":"1.0.0","resolved":"${tarball('evil', '1.0.0', 'cdn.example')}","integrity":"${short('evil', '1.0.0')}"}]`,
  ]) assert.ok(lines.includes(record), record);
  assert.ok(!lines.some(line => line.startsWith('! ["forged"]') || line.includes('["no integrity","node_modules/packed"]')));
  // Binary records are JSON objects after their own header, so no lockfile record line can be read as one.
  const manifestAt = lines.findIndex(line => line.startsWith('waza-binary-summary-v1: '));
  assert.ok(manifestAt > lines.findIndex(line => line.startsWith('waza-lockfile-summary-v1: ')));
  assert.deepEqual(lines.slice(manifestAt + 1).map(line => line && JSON.parse(line).path), ['docs/images/shot.png', '']);
  assert.ok(lines.slice(0, manifestAt).every(line => !line.startsWith('{')));
  const invalid = commit({ 'go.sum': Buffer.concat([Buffer.from(sum(Array.from({ length: 3000 }, (_, i) => `example.com/m${i} v1.0.0 h1:abc=`))), Buffer.from([0xff, 0x0a])]) });
  assert.throws(() => captureSnapshot(review(head, invalid), git), { oversize: true, message: /cannot be summarized/ });
  assert.equal(captureSnapshot(review(base, head), git), diff);
  const v1 = commit({ 'package-lock.json': `${JSON.stringify({ lockfileVersion: 1, dependencies: filler('1.0.2') }, null, 2)}\n` });
  assert.throws(() => captureSnapshot(review(invalid, v1), git),
    { oversize: true, message: /lockfiles cannot be summarized \(lockfile has no packages map\)/ });
  assert.ok(notices.mock.calls.some(call => /summarizing 3 lockfile\(s\)/.test(call.arguments[0])));
});

test('allowlisted raster images are reviewed through an exact blob manifest beside the unchanged text patch', t => {
  const cwd = mkdtempSync(join(tmpdir(), 'waza-review-'));
  t.after(() => rmSync(cwd, { force: true, recursive: true }));
  const git = localGit(cwd), o = (...args) => git(...args).toString().trim();
  const author = ['-c', 'user.name=Fixture', '-c', 'user.email=test@example.invalid'];
  git('init', '-q', '--initial-branch=main');
  git('config', 'core.autocrlf', 'false');
  git('config', 'core.protectNTFS', 'false');
  const id = bytes => {
    writeFileSync(join(cwd, 'blob.tmp'), bytes);
    return o('hash-object', '-w', 'blob.tmp');
  };
  // Index entries carry modes and names a Windows checkout cannot hold, such as quotes, newlines and symlinks.
  const tree = (entries, from) => {
    if (from) git('read-tree', from);
    for (const [path, entry] of Object.entries(entries)) {
      if (!entry) git('update-index', '--force-remove', '--', path);
      else git('update-index', '--add', '--cacheinfo', `${entry[0]},${id(entry[1])},${path}`);
    }
    git(...author, 'commit', '-q', '--no-gpg-sign', '-m', 'change');
    return o('rev-parse', 'HEAD');
  };
  const review = (base, head) => ({ event: 'pull_request', repository: 'microsoft/waza', pr: 42, head, base,
    target: o(...author, 'commit-tree', `${head}^{tree}`, '-p', base, '-p', head, '-m', 'merge'), run: '12', attempt: '3' });
  const file = bytes => ['100644', bytes], odd = 'docs/images/q"u\note.webp';
  const base = tree({ 'notes.txt': file('before\n'), 'docs/images/shot.png': file(png('a')), 'web/public/old.gif': file(gif) });
  const head = tree({ 'notes.txt': file('after\n'), 'docs/images/shot.png': file(png('b')), 'web/public/old.gif': null,
    'site/public/images/photo.jpg': file(jpeg), [odd]: file(webp), 'web/public/anim.webp': file(animated()),
    'web/public/lossy.webp': file(lossy) });
  const subject = review(base, head), diff = captureSnapshot(subject, git);
  const [text, manifest] = diff.split(/^(?=waza-binary-summary-v1: )/m);
  assert.equal(text, git('diff', '--no-color', '--function-context', base, subject.target, '--', 'notes.txt').toString());
  const record = (path, before, after) => JSON.stringify({ path, oldBlob: before && id(before), newBlob: after && id(after),
    oldSize: before?.length ?? null, newSize: after?.length ?? null });
  assert.deepEqual(manifest.split('\n').slice(1), [record(odd, null, webp), record('docs/images/shot.png', png('a'), png('b')),
    record('site/public/images/photo.jpg', null, jpeg), record('web/public/anim.webp', null, animated()),
    record('web/public/lossy.webp', null, lossy), record('web/public/old.gif', gif, null), '']);
  assert.ok(!diff.includes('\0') && !/^Binary files /m.test(diff) && !diff.includes('IHDR'));

  const rejected = [['assets/shot.png', file(png('c'))], ['xdocs/images/shot.png', file(png('c'))],
    ['web/publicity/shot.png', file(png('c'))], ['docs/images/icon.svg', file(Buffer.from('<svg>\0</svg>'))],
    ['docs/images/run.png', ['100755', png('c')]], ['docs/images/link.png', ['120000', png('c')]],
    ['docs/images/poly.png', file(Buffer.concat([png('c'), Buffer.from('PK\x03\x04\0')]))],
    ['docs/images/cut.jpg', file(jpeg.subarray(0, -2))], ['docs/images/fake.gif', file(png('c'))],
    ['docs/images/short.webp', file(webp.subarray(0, -1))], ['docs/images/crc.png', file(Buffer.concat([png('c').subarray(0, -1), Buffer.from([0])]))],
    ['docs/images/blank.png', file(png('c', Buffer.alloc(0)))], ['docs/images/bare.jpg', file(Buffer.from('ffd8fffe000300ffd9', 'hex'))],
    ['docs/images/blank.gif', file(Buffer.concat([gif.subarray(0, 13), Buffer.from([0x3b])]))],
    ['docs/images/bogus.webp', file(riff(['VP8L', Buffer.concat([Buffer.from([0x2e]), vp8l.subarray(1)])]))],
    ['docs/images/empty-idat.png', file(png('c', chunk('IDAT', Buffer.alloc(0))))],
    ['docs/images/empty-headers.jpg', file(Buffer.from('ffd8ffc00002ffda0002ffd9', 'hex'))],
    ['docs/images/empty-scan.jpg', file(Buffer.from(jpeg.toString('hex').replace('3f0037ffd9', '3f00ffd9'), 'hex'))],
    ['docs/images/empty-data.gif', file(Buffer.from(gif.toString('hex').replace('08040001040400', '0800'), 'hex'))],
    ['docs/images/empty-anmf.webp', file(riff(['VP8X', Buffer.alloc(10)], ['ANMF', Buffer.alloc(0)]))],
    ['docs/images/empty-second.gif', file(Buffer.from(gif.toString('hex').replace('003b', `00${'2c000000000100010000080000'}3b`), 'hex'))],
    ['docs/images/bad-second.webp', file(riff(['VP8L', vp8l], ['VP8L', Buffer.alloc(5)]))],
    ['docs/images/empty-second.jpg', file(Buffer.from(jpeg.toString('hex').replace('ffd9', 'ffda0008010100003f00ffd9'), 'hex'))],
    ['docs/images/header-anmf.webp', file(animated(Buffer.alloc(0)))], ['docs/images/empty-vp8l.webp', file(riff(['VP8L', Buffer.alloc(0)]))]];
  for (const [path, entry] of rejected) {
    assert.throws(() => captureSnapshot(review(head, tree({ 'notes.txt': file(`${path}\n`), [path]: entry }, head)), git),
      /is not an allowlisted raster image/, path);
  }
  assert.throws(() => captureSnapshot(review(head, tree({ 'docs/images/shot.png': file(png('c')) }, head)), git),
    /Empty or binary diff/);
  const near = file(`${'x'.repeat(96 * 1024 - 300)}\n`);
  t.mock.method(console, 'error', () => {});
  assert.ok(captureSnapshot(review(head, tree({ 'notes.txt': near }, head)), git));
  assert.throws(() => captureSnapshot(review(head, tree({ 'notes.txt': near, 'docs/images/shot.png': file(png('c')) }, head)), git),
    { oversize: true });
});

// Writes the zip layout python-pptx produces; flags are copied into every local and central header.
const zip = (files, flags = 0) => {
  const records = [], directory = [];
  let offset = 0;
  for (const [name, content] of Object.entries(files)) {
    const data = Buffer.from(content), packed = deflateRawSync(data), path = Buffer.from(name), shared = Buffer.alloc(24), tail = Buffer.alloc(14);
    shared.writeUInt16LE(flags);
    shared.writeUInt16LE(8, 2);
    shared.writeUInt32LE(crc32(data), 8);
    shared.writeUInt32LE(packed.length, 12);
    shared.writeUInt32LE(data.length, 16);
    shared.writeUInt16LE(path.length, 20);
    tail.writeUInt32LE(offset, 10);
    records.push(Buffer.from('504b03041400', 'hex'), shared, path, packed);
    directory.push(Buffer.from('504b010214001400', 'hex'), shared, tail, path);
    offset += 30 + path.length + packed.length;
  }
  const central = Buffer.concat(directory), end = Buffer.alloc(22), entries = Object.keys(files).length;
  end.writeUInt32LE(0x06054b50);
  end.writeUInt16LE(entries, 8);
  end.writeUInt16LE(entries, 10);
  end.writeUInt32LE(central.length, 12);
  end.writeUInt32LE(offset, 16);
  return Buffer.concat([...records, central, end]);
};
const namespaces = ['a="http://schemas.openxmlformats.org/drawingml/2006/main"', 'p="http://schemas.openxmlformats.org/presentationml/2006/main"',
  'r="http://schemas.openxmlformats.org/officeDocument/2006/relationships"'].map(binding => `xmlns:${binding}`).join(' ');
const relationships = (...targets) => '<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">' + targets.map(([id, type, target, mode]) =>
  `<Relationship Id="${id}" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/${type}" Target="${target}"${mode ? ` TargetMode="${mode}"` : ''}/>`).join('') + '</Relationships>';
// A line is its text, or [paragraph properties, text] for a paragraph with a bullet or level.
const text = lines => lines.map(line => {
  const [props, words] = Array.isArray(line) ? line : ['', line];
  return `<a:p>${props ? `<a:pPr>${props}</a:pPr>` : '<a:pPr/>'}<a:r><a:t>${words}</a:t></a:r></a:p>`;
}).join('');
// Presentation slide i is stored as slide(n - i), so file-name order is the reverse of presentation order.
const deckFiles = (slides, extra = {}) => ({
  'ppt/presentation.xml': `<p:presentation ${namespaces}><p:sldIdLst>${slides.map((_, i) => `<p:sldId id="${256 + i}" r:id="rId${i}"/>`).join('')}</p:sldIdLst></p:presentation>`,
  'ppt/_rels/presentation.xml.rels': relationships(...slides.map((_, i) => [`rId${i}`, 'slide', `slides/slide${slides.length - i}.xml`])),
  ...Object.fromEntries(slides.flatMap(([lines, notes, shape = ''], i) => [
    [`ppt/slides/slide${slides.length - i}.xml`, `<p:sld ${namespaces}><p:cSld><p:spTree><p:sp>${shape}<p:txBody>${text(lines)}</p:txBody></p:sp></p:spTree></p:cSld></p:sld>`],
    [`ppt/slides/_rels/slide${slides.length - i}.xml.rels`, relationships(['rId1', 'notesSlide', `../notesSlides/notesSlide${slides.length - i}.xml`])],
    [`ppt/notesSlides/notesSlide${slides.length - i}.xml`, `<p:notes ${namespaces}>${text([notes])}</p:notes>`]])),
  ...extra,
});
const pptx = (slides, extra) => zip(deckFiles(slides, extra));
const jsonLines = list => list.map(record => JSON.stringify(record));

test('generated decks under .docs are reviewed through their slide text delta in presentation order', t => {
  const cwd = mkdtempSync(join(tmpdir(), 'waza-review-'));
  t.after(() => rmSync(cwd, { force: true, recursive: true }));
  const git = localGit(cwd), o = (...args) => git(...args).toString().trim();
  const author = ['-c', 'user.name=Fixture', '-c', 'user.email=test@example.invalid'];
  git('init', '-q', '--initial-branch=main');
  git('config', 'core.autocrlf', 'false');
  const id = bytes => {
    writeFileSync(join(cwd, 'blob.tmp'), bytes);
    return o('hash-object', '-w', 'blob.tmp');
  };
  const commit = (files, from) => {
    if (from) git('read-tree', from);
    for (const [path, bytes] of Object.entries(files)) git('update-index', '--add', '--cacheinfo', `100644,${id(bytes)},${path}`);
    git(...author, 'commit', '-q', '--no-gpg-sign', '-m', 'change');
    return o('rev-parse', 'HEAD');
  };
  const capture = (base, files) => {
    const head = commit(files, base), target = o(...author, 'commit-tree', `${head}^{tree}`, '-p', base, '-p', head, '-m', 'merge');
    return captureSnapshot({ event: 'pull_request', repository: 'microsoft/waza', pr: 42, head, base, target, run: '12', attempt: '3' }, git);
  };
  let version = 0;
  const delta = (from, to, pattern = /^\["(?:[-+]",\d|slide")/) => capture(commit({ '.docs/case.pptx': from }, base),
    { 'build_deck.py': `case ${++version}\n`, '.docs/case.pptx': to }).split('\n').filter(line => pattern.test(line));
  const slides = [[['Welcome', 'Matches v1'], 'Intro notes'], [['Run the test', 'waza run'], 'Run notes'], [['Graders'], 'Old notes']];
  const kept = { 'ppt/printerSettings/printerSettings1.bin': '\0\x01', 'ppt/media/image1.png': png('a') }, before = pptx(slides, kept);
  const notes = ['rId1', 'notesSlide', '../notesSlides/notesSlide1.xml'], link = ['rId2', 'hyperlink', 'https://example.invalid/', 'External'];
  const linked = '<p:nvSpPr><p:cNvPr id="2" name="x"><a:hlinkClick r:id="rId2"/></p:cNvPr></p:nvSpPr>';
  const after = pptx([slides[0], [['Run the test', 'waza run --strict &amp; more'], 'Run notes'], [['Graders'], 'New notes', linked]],
    { 'ppt/printerSettings/printerSettings1.bin': '\0\x01', 'ppt/media/image1.png': png('b'), 'ppt/slides/_rels/slide1.xml.rels': relationships(notes, link) });
  const base = commit({ 'build_deck.py': 'v1\n', '.docs/deck.pptx': before });
  const [patch, summary] = capture(base, { 'build_deck.py': 'v2\n', '.docs/deck.pptx': after }).split(/^(?=waza-pptx-summary-v1: )/m);
  assert.match(patch, /^-v1\n\+v2\n$/m);
  const lines = summary.split('\n'), external = 'r:id="hyperlink external https://example.invalid/"';
  assert.deepEqual(lines.slice(1, 3), ['== ".docs/deck.pptx"', JSON.stringify(['blob', id(before), id(after), before.length, after.length])]);
  assert.deepEqual(lines.filter(line => line.startsWith('["part"')).map(line => JSON.parse(line)).map(([, op, name, , , kind]) => [op, name, kind]),
    [['~', 'ppt/media/image1.png', 'png'], ['~', 'ppt/notesSlides/notesSlide1.xml', 'xml'], ['~', 'ppt/slides/_rels/slide1.xml.rels', 'xml'],
      ['~', 'ppt/slides/slide1.xml', 'xml'], ['~', 'ppt/slides/slide2.xml', 'xml']]);
  assert.deepEqual(lines.filter(line => line.startsWith('["rel"')),
    [JSON.stringify(['rel', '+', 'ppt/slides/_rels/slide1.xml.rels', relationships(link).replace(/^<Relationships[^>]*>|<\/Relationships>$/g, '')])]);
  assert.deepEqual(lines.filter(line => /^\["(?:[-+]|slide)"/.test(line)), jsonLines([['slide', 2, 2], ['-', 2, 'body', 'waza run'],
    ['+', 2, 'body', 'waza run --strict & more'], ['slide', 3, 3], ['+', 3, 'element', 'p:cNvPr name="x"'], ['+', 3, 'element', `a:hlinkClick ${external}`],
    ['-', 3, 'notes', 'Old notes'], ['+', 3, 'notes', 'New notes']]));
  assert.throws(() => capture(base, { '.docs/deck.pptx': after }), /Empty or binary diff/);
  const files = deckFiles(slides), override = parts => pptx(slides, parts), unclosed = relationships(notes).replace('</Relationships>', '');
  const rejected = [['deck.pptx', after, /is not an allowlisted raster image/], ['.docs/cut.pptx', after.subarray(0, -1), /not a single-disk zip/],
    ['.docs/slip.pptx', zip({ '../slip.xml': '<x/>' }), /unsafe or duplicate part name "\.\.\/slip\.xml"/],
    ['.docs/root.pptx', zip({ '/root.xml': '<x/>' }), /unsafe or duplicate part name/],
    ['.docs/bomb.pptx', zip({ 'bomb.xml': Buffer.alloc(17 * 1024 * 1024) }), /parts exceed 16 MiB decompressed/],
    ['.docs/locked.pptx', zip({ 'a.xml': '<x/>' }, 1), /unsupported or inconsistent zip entry/],
    ['.docs/payload.pptx', override({ 'ppt/embeddings/payload.bin': 'MZ\0' }), /"ppt\/embeddings\/payload\.bin" is not slide, notes or relationship XML/],
    ['.docs/layout.pptx', override({ 'ppt/slideLayouts/slideLayout1.xml': '<x/>' }), /"ppt\/slideLayouts\/slideLayout1\.xml" is not slide/],
    ['.docs/empty.pptx', zip({}), /missing part "ppt\/presentation\.xml"/],
    // A byte-order mark is part of an entry name, so a part named with one does not stand in for the part it imitates.
    ['.docs/bom.pptx', zip(Object.fromEntries(Object.entries(files).map(([name, bytes]) => [name.replace(/^ppt\/presentation/, '\uFEFF$&'), bytes]))),
      /missing part "ppt\/presentation\.xml"/],
    ['.docs/unread.pptx', override({ 'ppt/slides/slide99.xml': '<not-xml' }), /"ppt\/slides\/slide99\.xml" is not a slide or notes page of the deck/],
    ['.docs/commented.pptx', override({ '_rels/.rels': relationships().replace('</Relationships>', '<!--<Relationship Id="rId9" Type="t" Target="x"/>--></Relationships>') }),
      /_rels\/\.rels has a DTD, comment or CDATA section/],
    ['.docs/twice.pptx', override({ 'ppt/notesSlides/_rels/notesSlide1.xml.rels': relationships(link, link) }), /repeats relationship Id "rId2"/],
    ['.docs/missing.pptx', override({ 'ppt/slides/_rels/slide1.xml.rels': relationships(notes, ['rId2', 'image', '../media/missing.png']) }),
      /targets missing part "ppt\/media\/missing\.png"/],
    ['.docs/nested.pptx', pptx([[['<a:t>nested</a:t>'], '']]), /has markup inside a text run/],
    // Unclosed tags made the old backtracking patterns quadratic; the linear tokenizer rejects them at once.
    ['.docs/stray.pptx', pptx([[['x'], '', '<a:p '.repeat(1 << 18)]]), /has a stray angle bracket/],
    ['.docs/open.pptx', pptx([[['x'], '', '<a:p>'.repeat(1 << 18)]]), /has a nested or unmatched paragraph/],
    ['.docs/hidden.pptx', pptx([[['shown'], '', `<p:nvSpPr><p:cNvPr id="2" name="x" hidden = '1'/></p:nvSpPr>`]]), /has a hidden shape or slide/],
    ['.docs/aliased.pptx', pptx([[['x'], '', '<p:nvSpPr xmlns:x="http://schemas.openxmlformats.org/drawingml/2006/mai&#110;"/>']]),
      /binds a namespace noncanonically/],
    ['.docs/math.pptx', pptx([[['x'], '', '<m:oMath xmlns:m="http://schemas.openxmlformats.org/officeDocument/2006/math"><m:r><m:t>x</m:t></m:r></m:oMath>']]),
      /has text outside a text run/],
    ['.docs/spaced.pptx', pptx([[['x'], '', '<p:nvSpPr>\u00a0</p:nvSpPr>']]), /has text outside a text run/],
    ['.docs/crossed.pptx', override({ 'ppt/slides/slide1.xml': `<p:sld ${namespaces}><p:cSld></p:bad></p:sld>` }), /slide1\.xml has an unmatched closing tag/],
    ['.docs/unbound.pptx', pptx([[['x'], '', '<q:extra/>']]), /slide1\.xml uses the unbound prefix q/],
    ['.docs/unbound-notes.pptx', override({ 'ppt/notesSlides/notesSlide1.xml': `<p:notes ${namespaces}><q:extra/></p:notes>` }),
      /notesSlide1\.xml uses the unbound prefix q/],
    ['.docs/unbound-rels.pptx', override({ 'ppt/notesSlides/_rels/notesSlide1.xml.rels': relationships(link).replace(/<Relationship /, '<pr:Relationship ') }),
      /uses the unbound prefix pr/],
    ['.docs/unclosed.pptx', override({ 'ppt/slides/_rels/slide1.xml.rels': unclosed }), /has no complete root element/],
    ['.docs/foreign.pptx', override({ 'ppt/notesSlides/_rels/notesSlide1.xml.rels': relationships(link).replace('package/2006', 'other') }),
      /is not a package relationships part/],
    ['.docs/forged.pptx', override({ 'ppt/slides/_rels/slide1.xml.rels': relationships(['rId1', 'notesSlide', '../notesSlides/notesSlide1.xml" Type="x']) }), /repeats Type/],
    ['.docs/dangling.pptx', pptx([[['shown'], '', linked]]), /references a missing relationship "rId2"/],
    ['.docs/ghost.pptx', override({ 'ppt/presentation.xml': files['ppt/presentation.xml'].replace('</p:presentation>', '<p:extLst><p:sldId id="300" r:id="rId0"/></p:extLst></p:presentation>') }),
      /has a slide outside p:sldIdLst/]];
  for (const [path, bytes, error] of rejected) {
    assert.throws(() => capture(base, { 'build_deck.py': `${path}\n`, [path]: bytes }), error, path);
  }
  const layout = commit({ '.docs/deck.pptx': pptx(slides, { ...kept, 'ppt/slideLayouts/slideLayout1.xml': '<x/>' }) }, base);
  assert.throws(() => capture(layout, { 'build_deck.py': 'v3\n', '.docs/deck.pptx': before }), /"ppt\/slideLayouts\/slideLayout1\.xml" is not slide/);
  const element = /^\["[-+]",\d+,"element"/;
  // A root-relative target resolves from the package root, so both forms name the existing image they reference.
  const pictured = ref => pptx([[['Pic'], '', `<a:blip r:embed="${ref}"/>`]], { 'ppt/media/image1.png': png('a'), 'ppt/media/image2.png': png('b'),
    'ppt/slides/_rels/slide1.xml.rels': relationships(notes, ['rId2', 'image', '../media/image1.png'], ['rId3', 'image', '/ppt/media/image2.png']) });
  assert.deepEqual(delta(pictured('rId2'), pictured('rId3'), element), jsonLines([['-', 1, 'element', 'a:blip r:embed="image ppt/media/image1.png"'],
    ['+', 1, 'element', 'a:blip r:embed="image ppt/media/image2.png"']]));
  // A link inside a paragraph carries its run's span in code points and alternative text is listed, so moving either is reported.
  const anchored = (runs, alt, markup = 'a:hlinkClick r:id="rId2"') => pptx([[[runs.map(([text, on]) => `</a:t></a:r><a:r>${on ? `<a:rPr><${markup}/></a:rPr>` : ''}<a:t>${text}`)
    .join('')], '', `<p:nvSpPr><p:cNvPr id="2" name="x" descr="${alt}"/></p:nvSpPr>`]], { 'ppt/slides/_rels/slide1.xml.rels': relationships(notes, link) });
  assert.deepEqual(delta(anchored([['😀Before', 1], ['After']], 'Old alt'), anchored([['😀Before'], ['After', 1]], 'New alt'), element), jsonLines([
    ['-', 1, 'element', 'p:cNvPr name="x" descr="Old alt"'], ['-', 1, 'element', `a:hlinkClick ${external} at 0-7`],
    ['+', 1, 'element', 'p:cNvPr name="x" descr="New alt"'], ['+', 1, 'element', `a:hlinkClick ${external} at 7-12`]]));
  // The hyperlink's element and a literal tab versus a tab reference both change what a reader shows, so both are reported.
  assert.deepEqual(delta(anchored([['😀Before'], ['After', 1]], 'a\tb'), anchored([['😀Before'], ['After', 1]], 'a&#x9;b', 'a:hlinkMouseOver r:id="rId2"'), element),
    jsonLines([['-', 1, 'element', 'p:cNvPr name="x" descr="a b"'], ['-', 1, 'element', `a:hlinkClick ${external} at 7-12`],
      ['+', 1, 'element', 'p:cNvPr name="x" descr="a\\tb"'], ['+', 1, 'element', `a:hlinkMouseOver ${external} at 7-12`]]));
  // Extending a hyperlink over the next text changes its span, so it is reported although the paragraph text is unchanged.
  assert.deepEqual(delta(anchored([['A', 1], ['B']], 'x'), anchored([['AB', 1]], 'x'), element),
    jsonLines([['-', 1, 'element', `a:hlinkClick ${external} at 0-1`], ['+', 1, 'element', `a:hlinkClick ${external} at 0-2`]]));
  // An action-only link has no relationship but still sends a reader elsewhere, so it is anchored to its run like any other.
  const action = 'a:hlinkClick r:id="" action="ppaction://hlinkshowjump?jump=nextslide"';
  assert.deepEqual(delta(anchored([['A', 1], ['B']], 'x', action), anchored([['A'], ['B', 1]], 'x', action), element),
    jsonLines([['-', 1, 'element', `${action} at 0-1`], ['+', 1, 'element', `${action} at 1-2`]]));
  // Bullets belong to their paragraph, and visibility is judged from parsed attribute names, so text that reads like one passes.
  const bulleted = symbol => pptx([[[[`<a:buChar char="${symbol}"/>`, 'show = true']], '', '<p:nvSpPr><p:cNvPr id="2" name="x" descr="hidden=1"/></p:nvSpPr>']]);
  assert.deepEqual(delta(bulleted('✗'), bulleted('✓')), jsonLines([['slide', 1, 1], ['-', 1, 'title', 'show = true', 'a:buChar char="✗"'],
    ['+', 1, 'title', 'show = true', 'a:buChar char="✓"']]));
  // Package metadata is listed tag by tag, so an equal-length title change is not hidden behind unchanged part sizes, and the
  // package's own relationships are listed like any other relationship part.
  const titled = (title, extra) => pptx(slides, { 'docProps/core.xml': `<cp:coreProperties><dc:title>${title}</dc:title></cp:coreProperties>`, ...extra });
  const packaged = ['rId1', 'metadata/core-properties', 'docProps/core.xml'];
  const meta = delta(titled('Alpha'), titled('Omega', { '_rels/.rels': relationships(packaged) }), /^\["(?:[-+]","docProps|rel")/);
  assert.deepEqual(meta, jsonLines([['rel', '+', '_rels/.rels', relationships(packaged).replace(/^<Relationships[^>]*>|<\/Relationships>$/g, '')],
    ['-', 'docProps/core.xml', 'xml', '<dc:title>Alpha'], ['+', 'docProps/core.xml', 'xml', '<dc:title>Omega']]));
  // Lines align only inside a slide pair, so a line moving to the next slide is reported on both slides.
  const split = (first, second) => pptx([[['One', ...first], ''], [['Two', ...second], '']]);
  assert.deepEqual(delta(split(['A', 'B'], ['C']), split(['A'], ['B', 'C'])), jsonLines([['slide', 1, 1], ['-', 1, 'body', 'B'], ['slide', 2, 2], ['+', 2, 'body', 'B']]));
  assert.deepEqual(delta(split(['A', 'B', 'C'], ['D']), split([], ['A', 'B', 'C', 'D'])), jsonLines([['slide', 1, 1], ['-', 1, 'body', 'A'], ['-', 1, 'body', 'B'],
    ['-', 1, 'body', 'C'], ['slide', 2, 2], ['+', 2, 'body', 'A'], ['+', 2, 'body', 'B'], ['+', 2, 'body', 'C']]));
  // A line break is the same element whether or not it closes itself.
  assert.deepEqual(delta(pptx([[['T', 'A</a:t></a:r><a:br></a:br><a:r><a:t>B'], '']]), pptx([[['T', 'AB'], '']])),
    jsonLines([['slide', 1, 1], ['-', 1, 'body', 'A\nB'], ['+', 1, 'body', 'AB']]));
  // An inserted slide is listed whole while the slides around it stay paired.
  assert.deepEqual(delta(split(['A'], ['B']), pptx([[['One', 'A'], ''], [['New', 'X'], ''], [['Two', 'B'], '']])),
    jsonLines([['slide', null, 2], ['+', 2, 'title', 'New'], ['+', 2, 'body', 'X']]));
});

test('failure annotations cannot start another workflow command', () => {
  const message = 'Patch 100% bad\r\n::warning::forged';
  assert.equal(failure({ oversize: true, message }), '::error title=Independent review oversize::Patch 100%25 bad%0D%0A::warning::forged');
  assert.equal(failure(new Error(message)), 'Patch 100%25 bad%0D%0A::warning::forged');
});

test('author evidence requires a live writer and this exact head', async () => {
  const head = 'a'.repeat(40), pull = { pr: 42, head };
  const comment = { id: 11, user: operator, body: `waza-review-author-v1 ${head} human` };
  const forged = { ...comment, id: 13, user: stranger };
  const get = (permission, comments = [comment], id = 8) => endpoint => endpoint.includes('comments') ? [comments] :
    endpoint.includes('/pulls/') ? { head: { sha: head }, user: { id } } :
    endpoint.includes('/operator/') ? { user: operator, permission } : { user: stranger, permission: 'read' };
  assert.deepEqual(await authorProof(pull, get('write')), { ...pull, model: 'human', attestation: 11 });
  assert.deepEqual(await authorProof({ ...pull, commentId: 11 }, get('write')), { ...pull, model: 'human', attestation: 11 });
  await assert.rejects(authorProof({ ...pull, commentId: 12 }, get('write')), /not the verified author attestation/);
  await assert.rejects(authorProof(pull, get('read')), /from a non-writer/);
  for (const comments of [[forged], [forged, comment], [comment, forged], [{ ...forged, body: forged.body.toUpperCase() }]])
    await assert.rejects(authorProof(pull, get('write', comments)), /from a non-writer/);
  assert.equal(await authorProof(pull, get('write', [])), null);
  const next = { ...pull, head: 'b'.repeat(40) };
  assert.equal(await authorProof(next, get('write')), null);
  await assert.rejects(authorProof(next, get('write', [comment, forged])), /from a non-writer/);
  await assert.rejects(authorProof({ ...next, commentId: 11 }, get('write')), /not the verified author attestation/);
  await assert.rejects(authorProof(pull, get('write', [comment, { ...comment, id: 12 }])), /conflicting/);
  for (const body of [comment.body.replace('human', 'auto'), `waza-review-author-v1 ${head}`, `${comment.body}\n`, comment.body.toUpperCase()])
    for (const subject of [pull, next]) await assert.rejects(authorProof(subject, get('write', [{ ...comment, body }])), /malformed/);
  for (const model of ['hydrafusion', 'hydrafusion-max']) {
    const fusion = { ...comment, body: comment.body.replace('human', model) };
    assert.deepEqual(await authorProof(pull, get('write', [fusion])), { ...pull, model, attestation: 11 });
  }
  const bot = { ...comment, body: comment.body.replace('human', 'dependabot') };
  assert.deepEqual(await authorProof(pull, get('write', [bot], 49699333)), { ...pull, model: 'dependabot', attestation: 11 });
  await assert.rejects(authorProof(pull, get('write', [bot])), /did not match the live GitHub PR/);
  await assert.rejects(authorProof(pull, get('write', [comment], 49699333)), /did not match the live GitHub PR/);
});

test('an unattested or routed PR head succeeds with a notice before its test merge is ready', async t => {
  const cwd = mkdtempSync(join(tmpdir(), 'waza-review-'));
  t.after(() => rmSync(cwd, { force: true, recursive: true }));
  const head = 'a'.repeat(40), base = 'b'.repeat(40), repository = 'microsoft/waza';
  const live = { number: 42, state: 'open', draft: false, mergeable: true, head: { sha: head },
    base: { ref: 'main', sha: base, repo: { full_name: repository } }, merge_commit_sha: 'c'.repeat(40) };
  const env = { GITHUB_EVENT_NAME: 'pull_request_target', GITHUB_REF: 'refs/heads/main', GITHUB_REPOSITORY: repository,
    GITHUB_RUN_ID: '12', GITHUB_RUN_ATTEMPT: '3', GITHUB_EVENT_PATH: join(cwd, 'event.json'), GITHUB_OUTPUT: join(cwd, 'output') };
  writeFileSync(env.GITHUB_EVENT_PATH, JSON.stringify({ number: 42, action: 'synchronize', pull_request: live }));
  const comments = [{ id: 11, user: operator, body: `waza-review-author-v1 ${base} human` }];
  const get = url => url.includes('/comments') ? [comments] : url.includes('/pulls/') ? live :
    url.includes('/operator/') ? { user: operator, permission: 'write' } : { user: stranger, permission: 'read' };
  const git = () => assert.fail('An awaiting review must not fetch or capture a diff');
  const wait = () => assert.fail('An awaiting review must not wait for the test merge');
  const notices = t.mock.method(console, 'error', () => {});
  for (const mergeable of [true, null, false]) {
    live.mergeable = mergeable;
    await main(env, get, git, wait);
  }
  comments[0].body = `waza-review-author-v1 ${head} hydrafusion`;
  await main(env, get, git, wait);
  assert.equal(readFileSync(env.GITHUB_OUTPUT, 'utf8'), 'awaiting=true\n'.repeat(4));
  const notice = '::notice title=Independent review::PR #42 awaiting';
  assert.deepEqual(notices.mock.calls.map(call => call.arguments), [...Array(3).fill([`${notice} author attestation for ${head}`]),
    [`${notice} an effective author model attestation for ${head}; hydrafusion is routed`]]);
  comments[0].body = `waza-review-author-v1 ${head} human`;
  await assert.rejects(main(env, get, git, wait), /merge conflicts/);
  comments.push({ id: 12, user: stranger, body: `waza-review-author-v1 ${head} human` });
  await assert.rejects(main(env, get, git, wait), /from a non-writer/);
  comments[0].body = `waza-review-author-v1 ${base} human`;
  await assert.rejects(main(env, get, git, wait), /from a non-writer/);
});

test('every evidence step after the snapshot is skipped while the head awaits attestation', () => {
  const workflow = readFileSync(join(__dirname, '..', 'workflows', 'independent-review-evidence.yml'), 'utf8');
  const steps = workflow.split('\n      - '), capture = steps.findIndex(step => /^\s*id: snapshot\r?$/m.test(step));
  assert.deepEqual([capture, steps.length], [3, 7]);
  for (const step of steps.slice(capture + 1)) assert.match(step, /^\s*if: steps\.snapshot\.outputs\.awaiting != 'true'\r?$/m);
});
