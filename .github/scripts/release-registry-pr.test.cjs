'use strict';

const { test } = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const { main } = require('./release-registry-pr.cjs');

async function fixture(t, version = '1.2.3') {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'registry-pr-'));
  t.after(() => fs.rmSync(dir, { recursive: true, force: true }));
  const env = {
    GITHUB_REPOSITORY: 'microsoft/waza', GITHUB_SERVER_URL: 'https://github.com',
    RELEASE_SOURCE_SHA: 'a'.repeat(40), GITHUB_RUN_ID: '123', GITHUB_RUN_ATTEMPT: '2',
    // A recovery dispatch runs from a workflow commit other than the release source.
    GITHUB_SHA: 'c'.repeat(40),
    REGISTRY_HANDOFF_RUN_ATTEMPT: '2', VERSION: version,
    RUNNER_TEMP: dir, GITHUB_STEP_SUMMARY: path.join(dir, 'summary'), GITHUB_OUTPUT: path.join(dir, 'output'),
  };
  const bodyFile = path.join(dir, 'body');
  fs.writeFileSync(bodyFile, '## Summary\r\n\r\nRegistry URLs/digests require review.\r\n');
  const logs = [];
  await main(['prepare', 'b'.repeat(40), bodyFile], env, { log: (line) => logs.push(line) });
  const handoff = path.join(dir, 'registry-sync-handoff');
  const request = JSON.parse(fs.readFileSync(path.join(handoff, 'request.json')));
  const pr = { number: 42, state: 'open', merged: false, draft: false,
    html_url: 'https://github.com/microsoft/waza/pull/42', title: request.title, body: request.body,
    head: { ref: request.head, sha: request.sync_sha, repo: { full_name: env.GITHUB_REPOSITORY } },
    base: { ref: 'main', repo: { full_name: env.GITHUB_REPOSITORY } } };
  const state = { exists: false, creates: 0, polls: 0, reads: 0, clock: 0, calls: [],
    policy: true, createError: false, request, pr };
  const dependencies = {
    log: (line) => logs.push(line), now: () => state.clock,
    sleep: async (ms) => { state.clock += ms; },
    gh: (args) => {
      state.calls.push(args);
      if (args[0] === 'pr') {
        assert.deepEqual(args.slice(0, 9), ['pr', 'create', '--repo', 'github.com/microsoft/waza',
          '--base', 'main', '--head', request.head, '--title']);
        assert.equal(args[9], request.title);
        assert.equal(args[10], '--body-file');
        assert.equal(fs.readFileSync(args[11], 'utf8').trimEnd(), request.body);
        state.creates++;
        if (state.createError) return { status: 1, stderr: 'network error; creation uncertain', stdout: '' };
        if (state.policy) return { status: 1,
          stderr: 'GraphQL: GitHub Actions is not permitted to create or approve pull requests (createPullRequest)',
          stdout: '' };
        state.exists = true;
        return { status: 0, stdout: pr.html_url, stderr: '' };
      }
      assert.deepEqual(args.slice(0, 5), ['api', '--hostname', 'github.com', '--method', 'GET']);
      const resource = args.at(-1);
      let payload;
      if (resource.includes('/git/ref/')) {
        state.reads++;
        payload = { ref: `refs/heads/${request.head}`, object: { type: 'commit', sha: request.sync_sha } };
      } else if (resource.includes('/pulls?')) {
        assert.deepEqual(args.slice(5, 7), ['--paginate', '--slurp']);
        assert.equal(resource, `repos/microsoft/waza/pulls?state=all&base=main&head=${encodeURIComponent('microsoft:' + request.head)}&per_page=100`);
        state.polls++;
        payload = state.exists ? [[{ number: 42 }]] : [[]];
      } else {
        assert.equal(resource, 'repos/microsoft/waza/pulls/42');
        payload = state.pr;
      }
      return { status: 0, stdout: JSON.stringify(payload), stderr: '' };
    },
  };
  return { env, handoff, request, state, dependencies, logs };
}

function assertNoSuccess(f) {
  assert.equal(fs.existsSync(path.join(f.handoff, 'receipt.json')), false);
  assert.equal(fs.existsSync(f.env.GITHUB_OUTPUT), false);
  assert.equal(f.logs.some((s) => s.startsWith('\nVerified registry-sync PR:')), false);
}

test('policy denial waits for an authorized exact PR and retains run-bound receipt', async (t) => {
  const f = await fixture(t);
  f.dependencies.sleep = async (ms) => {
    assert.equal(ms, 15000);
    f.state.clock += ms;
    if (f.state.clock === 30000) f.state.exists = true;
  };
  await main(['wait'], f.env, f.dependencies);
  assert.equal(f.state.creates, 1);
  assert.equal(f.state.clock, 30000);
  assert.equal(f.state.polls, 4);
  const receipt = JSON.parse(fs.readFileSync(path.join(f.handoff, 'receipt.json')));
  assert.equal(receipt.pr_number, 42);
  assert.equal(receipt.source_sha, f.env.RELEASE_SOURCE_SHA);
  assert.equal(receipt.sync_sha, f.request.sync_sha);
  assert.equal(receipt.run_id, '123');
  assert.equal(receipt.run_attempt, '2');
  assert.match(fs.readFileSync(f.env.GITHUB_OUTPUT, 'utf8'), /^pr_number=42\npr_url=https:\/\/github.com\/microsoft\/waza\/pull\/42\nsync_sha=b{40}\n$/);
  assert(f.logs.some((s) => s.includes('Actions policy denied')));
  const instructions = fs.readFileSync(path.join(f.handoff, 'README.md'), 'utf8');
  assert.match(instructions, /registry-sync-123-2/);
  assert.match(instructions, /Do not retry publication/);
  assert.match(instructions, /single parent/);
});

test('prepare requires the explicit release source instead of the workflow commit', async (t) => {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'registry-pr-'));
  t.after(() => fs.rmSync(dir, { recursive: true, force: true }));
  const bodyFile = path.join(dir, 'body');
  fs.writeFileSync(bodyFile, '## Summary\n');
  const env = { GITHUB_REPOSITORY: 'microsoft/waza', GITHUB_SERVER_URL: 'https://github.com',
    GITHUB_SHA: 'a'.repeat(40), GITHUB_RUN_ID: '123', GITHUB_RUN_ATTEMPT: '2', VERSION: '1.2.3',
    RUNNER_TEMP: dir, GITHUB_STEP_SUMMARY: path.join(dir, 'summary') };
  await assert.rejects(main(['prepare', 'b'.repeat(40), bodyFile], env, { log() {} }), /Missing RELEASE_SOURCE_SHA/);
  assert.equal(fs.existsSync(path.join(dir, 'registry-sync-handoff')), false);
});

for (const state of ['existing', 'created', 'later-page', 'crlf-body', 'verifier-rerun']) {
  test(`verified alternative: ${state}`, async (t) => {
    const f = await fixture(t);
    f.state.exists = state !== 'created';
    f.state.policy = false;
    if (state === 'verifier-rerun') f.env.GITHUB_RUN_ATTEMPT = '3';
    if (state === 'crlf-body') f.state.pr.body = f.request.body.replace(/\n/g, '\r\n') + '\r\n';
    const gh = f.dependencies.gh;
    if (state === 'later-page') f.dependencies.gh = (args) => {
      const result = gh(args);
      if (args.at(-1).includes('/pulls?')) result.stdout = JSON.stringify([[], [{ number: 42 }]]);
      return result;
    };
    await main(['wait'], f.env, f.dependencies);
    assert.equal(f.state.creates, state === 'created' ? 1 : 0);
    assert(fs.existsSync(path.join(f.handoff, 'receipt.json')));
    const receipt = JSON.parse(fs.readFileSync(path.join(f.handoff, 'receipt.json')));
    assert.equal(receipt.verification_attempt, state === 'verifier-rerun' ? '3' : '2');
    assert.equal(receipt.run_attempt, '2');
  });
}

test('preserves admitted prerelease and uint64 version strings', async (t) => {
  const f = await fixture(t, '18446744073709551615.0.1-rc.2');
  f.state.policy = false;
  await main(['wait'], f.env, f.dependencies);
  assert.equal(f.state.creates, 1);
  assert.equal(JSON.parse(fs.readFileSync(path.join(f.handoff, 'receipt.json'))).version, f.env.VERSION);
});

for (const state of ['timeout', 'create-success-no-pr', 'unrelated-create-error', 'api-error', 'api-output-error',
  'malformed-json', 'invalid-inventory', 'duplicate', 'closed', 'merged', 'fork', 'wrong-base-repo',
  'wrong-base', 'wrong-head', 'wrong-sha', 'wrong-title', 'wrong-body', 'wrong-url', 'wrong-number',
  'ref-drift', 'ref-drift-after-pr', 'stale-attempt', 'stale-source', 'local-body-edit', 'lookup-after-create-error',
  'process-timeout', 'deadline-during-verification']) {
  test(`fails closed: ${state}`, async (t) => {
    const f = await fixture(t);
    f.state.exists = !['timeout', 'create-success-no-pr', 'unrelated-create-error', 'lookup-after-create-error'].includes(state);
    if (state === 'unrelated-create-error') f.state.createError = true;
    if (state === 'stale-attempt') f.env.REGISTRY_HANDOFF_RUN_ATTEMPT = '3';
    if (state === 'stale-source') f.env.RELEASE_SOURCE_SHA = 'c'.repeat(40);
    if (state === 'local-body-edit') fs.appendFileSync(path.join(f.handoff, 'pr-body.md'), 'changed');
    const gh = f.dependencies.gh;
    f.dependencies.gh = (args) => {
      if (state === 'process-timeout') throw new Error('spawnSync gh ETIMEDOUT');
      const result = gh(args);
      const resource = args.at(-1);
      if (state === 'create-success-no-pr' && args[0] === 'pr') {
        return { status: 0, stdout: f.state.pr.html_url, stderr: '' };
      }
      if (args[0] !== 'api') return result;
      if (state === 'api-error' || state === 'api-output-error' ||
          state === 'lookup-after-create-error' && f.state.creates > 0) {
        return { status: 1, stdout: state === 'api-output-error' ? result.stdout : '', stderr: 'HTTP 403 forbidden' };
      }
      if (state === 'malformed-json') return { ...result, stdout: 'not json' };
      if (resource.includes('/pulls?')) {
        if (state === 'duplicate') return { ...result, stdout: '[[{"number":42}],[{"number":43}]]' };
        if (state === 'invalid-inventory') return { ...result, stdout: '{"message":"error"}' };
      }
      if (resource.includes('/git/ref/') &&
          (state === 'ref-drift' || state === 'ref-drift-after-pr' && f.state.reads === 2)) {
        return { ...result, stdout: JSON.stringify({ ref: 'refs/heads/release/v1.2.3',
          object: { type: 'commit', sha: 'c'.repeat(40) } }) };
      }
      if (state === 'deadline-during-verification' && f.state.reads === 2) {
        f.state.clock = 30 * 60 * 1000;
      }
      if (resource.endsWith('/pulls/42')) {
        const pr = structuredClone(f.state.pr);
        switch (state) {
          case 'closed': pr.state = 'closed'; break;
          case 'merged': pr.state = 'closed'; pr.merged = true; break;
          case 'fork': pr.head.repo.full_name = 'someone/waza'; break;
          case 'wrong-base-repo': pr.base.repo.full_name = 'someone/waza'; break;
          case 'wrong-base': pr.base.ref = 'develop'; break;
          case 'wrong-head': pr.head.ref = 'release/v1.2.30'; break;
          case 'wrong-sha': pr.head.sha = 'c'.repeat(40); break;
          case 'wrong-title': pr.title += ' changed'; break;
          case 'wrong-body': pr.body += '\nUnverified changes'; break;
          case 'wrong-url': pr.html_url = 'https://example.invalid/pull/42'; break;
          case 'wrong-number': pr.number = 43; break;
        }
        return { ...result, stdout: JSON.stringify(pr) };
      }
      return result;
    };
    await assert.rejects(main(['wait'], f.env, f.dependencies));
    assertNoSuccess(f);
    assert(f.state.creates <= 1, 'must never retry PR creation or any publication');
    if (['timeout', 'create-success-no-pr'].includes(state)) {
      assert.equal(f.state.clock, 30 * 60 * 1000);
      assert.equal(f.state.creates, 1);
    }
    if (['stale-attempt', 'stale-source', 'local-body-edit'].includes(state)) assert.equal(f.state.calls.length, 0);
  });
}
