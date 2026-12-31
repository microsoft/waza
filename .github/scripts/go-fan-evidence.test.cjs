// Copyright (c) Microsoft Corporation. All rights reserved.
// Licensed under the MIT License. See LICENSE in the project root for license information.

const assert = require('node:assert/strict');
const test = require('node:test');
const { collectEvidence, createGet } = require('./go-fan-evidence.cjs');

test('prepares separate monorepo candidates and compares only stable matching tags', async () => {
  const manifest = `module github.com/example/project
require (
  github.com/example/mono/sdk/a v0.4.0
  github.com/example/mono/sdk/b/v2 v2.0.0
  github.com/example/mono/sdk/c v1.0.0 // indirect
)
require go.opentelemetry.io/otel/sdk v1.47.0
`;
  const requests = [];
  const { candidates, skipped } = await collectEvidence(manifest, endpoint => {
    requests.push(endpoint);
    switch (endpoint) {
      case 'repos/example/mono': return { private: false };
      case 'repos/open-telemetry/opentelemetry-go': return { private: false, pushed_at: '2026-12-21T00:00:00Z' };
      case 'repos/open-telemetry/opentelemetry-go/git/matching-refs/tags/sdk/v': return [{ ref: 'refs/tags/sdk/v1.48.0' }];
      case 'repos/example/mono/git/matching-refs/tags/sdk/a/v':
        return ['sdk/a/v1.10.0', 'sdk/a/v1.9.0', 'sdk/a/v1.99.0-rc.1', 'sdk/a/v2.0.0', 'sdk/ab/v1.40.0']
          .map(tag => ({ ref: `refs/tags/${tag}` }));
      case 'repos/example/mono/git/matching-refs/tags/sdk/b/v2.': return [{ ref: 'refs/tags/sdk/b/v2.4.1' }];
      default: assert.fail(`Unexpected request: ${endpoint}`);
    }
  });
  assert.equal(requests.filter(endpoint => endpoint === 'repos/example/mono').length, 1);
  assert.deepEqual(skipped, []);
  assert.deepEqual(candidates.map(({ module, current_tag, latest_tag }) => [module, current_tag, latest_tag]), [
    ['go.opentelemetry.io/otel/sdk', 'sdk/v1.47.0', 'sdk/v1.48.0'],
    ['github.com/example/mono/sdk/a', 'sdk/a/v0.4.0', 'sdk/a/v1.10.0'],
    ['github.com/example/mono/sdk/b/v2', 'sdk/b/v2.0.0', 'sdk/b/v2.4.1'],
  ]);
});

test('skips the commit pin without upstream requests and preserves eligible candidates', async () => {
  const pin = 'v0.5.3-0.20261112181914-a84bc5ff572a';
  const manifest = `require (
  github.com/example/old v1.0.0
  github.com/sigstore/protobuf-specs ${pin}
  github.com/example/new v1.2.3-rc.20261112181914-a84bc5ff572a
)`;
  const requests = [];
  const snapshot = await collectEvidence(manifest, (endpoint, { paginated } = {}) => {
    requests.push(endpoint);
    if (paginated) return [];
    return { private: false, pushed_at: endpoint.endsWith('/new') ? '2026-12-21T00:00:00Z' : '' };
  });
  assert.deepEqual(requests, [
    'repos/example/old', 'repos/example/old/git/matching-refs/tags/v',
    'repos/example/new', 'repos/example/new/git/matching-refs/tags/v',
  ]);
  assert.deepEqual(snapshot.skipped, [
    { module: 'github.com/sigstore/protobuf-specs', version: pin, reason: 'pseudo-version' },
  ]);
  assert.deepEqual(snapshot.candidates.map(({ module, version, current_tag }) => [module, version, current_tag]), [
    ['github.com/example/new', 'v1.2.3-rc.20261112181914-a84bc5ff572a', 'v1.2.3-rc.20261112181914-a84bc5ff572a'],
    ['github.com/example/old', 'v1.0.0', 'v1.0.0'],
  ]);
});

test('distinguishes an all-skipped snapshot from a manifest without recognized modules', async () => {
  const pins = [
    ['github.com/example/zero', 'v0.0.0-20240229181914-a84bc5ff572a'],
    ['github.com/example/stable', 'v2.5.3-0.20261112181914-a84bc5ff572a+incompatible'],
    ['github.com/example/prerelease/v2', 'v2.5.3-rc.1.0.20261112181914-a84bc5ff572a'],
  ];
  const manifest = pins.map(([name, pin]) => `require ${name} ${pin}`).join('\n');
  const unexpectedRequest = endpoint => assert.fail(`Unexpected request: ${endpoint}`);
  assert.deepEqual(await collectEvidence(manifest, unexpectedRequest), {
    candidates: [], skipped: pins.map(([module, version]) => ({ module, version, reason: 'pseudo-version' })),
  });
  await assert.rejects(collectEvidence('require example.org/pkg v1.0.0', unexpectedRequest), /No direct GitHub modules/);
});

test('does not skip malformed pseudo-version lookalikes', async () => {
  const versions = [
    'v1.2.3-0.20260229181914-a84bc5ff572a',
    'v1.2.0-0.20261112181914-a84bc5ff572a',
    'v1.2.3-rc.01.0.20261112181914-a84bc5ff572a',
    'v1.2.3-0.20261112181914-a84bc5ff572ab',
    'v1.2.3-0.20261112181914-a84bc5ff572a+incompatible',
  ];
  const subdirPin = 'v2.3.1-0.20261112181914-a84bc5ff572a+incompatible';
  const manifest = [
    ...versions.map((version, index) => `require github.com/example/repo${index} ${version}`),
    `require github.com/example/zzz/sdk ${subdirPin}`,
  ].join('\n');
  const { candidates, skipped } = await collectEvidence(manifest, (_, { paginated } = {}) => paginated ? [] : { private: false });
  assert.deepEqual(skipped, []);
  assert.deepEqual(candidates.map(({ current_tag }) => current_tag), [...versions, `sdk/${subdirPin}`]);
});

test('rejects missing public metadata and malformed tag responses', async () => {
  const manifest = 'require github.com/example/project v1.0.0';
  await assert.rejects(collectEvidence(manifest, () => ({ private: true })), /Missing public repository metadata/);
  await assert.rejects(collectEvidence(manifest, (_, { paginated } = {}) => paginated ? [{}] : { private: false }), /Invalid tag response/);
});

test('retains current vanity-path modules as separate review candidates', async () => {
  const modules = [['golang.org/x/sync', 'golang/sync'], ['golang.org/x/sys', 'golang/sys'],
    ['golang.org/x/term', 'golang/term'], ['golang.org/x/text', 'golang/text'],
    ['google.golang.org/protobuf', 'protocolbuffers/protobuf-go'], ['gopkg.in/yaml.v3', 'yaml/go-yaml']];
  const manifest = modules.map(([name]) => `require ${name} v1.0.0`).join('\r\n');
  const { candidates } = await collectEvidence(manifest, (_, { paginated } = {}) => paginated ? [] : { private: false });
  assert.deepEqual(candidates.map(row => [row.module, row.repository]), modules);
});

const proxy = 'https://localhost:18443/api/v3';
const manifest = 'require github.com/example/project/sdk v1.0.0';
const repo = '/api/v3/repos/example/project';
const tag = 'sdk/v1.0.0';
const releasePath = `${repo}/releases/tags/sdk%2Fv1.0.0`;
const commit = 'a'.repeat(40);
const annotation = 'b'.repeat(40);
const release = { tag_name: tag, html_url: 'https://github.com/example/project/releases/tag/sdk/v1.0.0', published_at: '2026-12-21T00:00:00Z' };

async function snapshotWithTag(requests, object, releaseResponse) {
  const get = createGet(proxy, 'fake', url => {
    requests.push(url.pathname);
    switch (url.pathname) {
      case repo: return Response.json({ private: false });
      case `${repo}/git/matching-refs/tags/sdk/v`:
        return Response.json([
          { ref: `refs/tags/${tag}0`, object: { type: 'commit', sha: 'c'.repeat(40) } },
          ...(object ? [{ ref: `refs/tags/${tag}`, object }] : []),
        ]);
      case `${repo}/git/tags/${annotation}`: return Response.json({ object: { type: 'commit', sha: commit } });
      case releasePath: return releaseResponse();
      default: assert.fail(`Unexpected request: ${url.pathname}`);
    }
  });
  const { candidates } = await collectEvidence(manifest, get);
  assert.equal(candidates.length, 1);
  return candidates[0];
}

test('retains the exact tag commit when its release endpoint returns 404', async () => {
  const requests = [];
  const row = await snapshotWithTag(requests, { type: 'commit', sha: commit }, () => new Response('', { status: 404 }));
  assert.equal(row.current_tag_commit, commit);
  assert.equal(row.current_release, null);
  assert.equal(requests.at(-1), releasePath);
});

test('peels annotated tags and projects the exact release fields', async () => {
  const requests = [];
  const row = await snapshotWithTag(requests, { type: 'tag', sha: annotation }, () => Response.json({ ...release, body: 'unused' }));
  assert.equal(row.current_tag_commit, commit);
  assert.deepEqual(row.current_release, release);
  assert.deepEqual(requests.slice(-2), [`${repo}/git/tags/${annotation}`, releasePath]);
});

test('does not request a release without the exact tag', async () => {
  const requests = [];
  const row = await snapshotWithTag(requests);
  assert.equal(row.current_tag_commit, null);
  assert.equal(row.current_release, null);
  assert.deepEqual(requests, [repo, `${repo}/git/matching-refs/tags/sdk/v`]);
});

test('fails closed on release errors and malformed responses', async () => {
  const object = { type: 'commit', sha: commit };
  for (const status of [403, 429, 500]) {
    await assert.rejects(snapshotWithTag([], object, () => new Response('', { status })), new RegExp(`HTTP ${status}`));
  }
  await assert.rejects(snapshotWithTag([], object, () => new Response('not JSON')), /invalid JSON/);
  await assert.rejects(snapshotWithTag([], object, () => Response.json(null)), /Invalid exact-tag release/);
  await assert.rejects(snapshotWithTag([], object, () => Response.json({ ...release, tag_name: `${tag}0` })), /Invalid exact-tag release/);
  await assert.rejects(snapshotWithTag([], object, () => Response.json({ tag_name: tag })), /Invalid exact-tag release/);
});

test('follows tag pages exclusively through the DIFC proxy and reports transport errors', async () => {
  const endpoint = 'repos/example/project/git/matching-refs/tags/v';
  const requests = [];
  const get = createGet(proxy, 'fake', (url, options) => {
    requests.push(url.href);
    assert.deepEqual([options.method, options.redirect, options.headers.Authorization], ['GET', 'error', 'Bearer fake']);
    if (requests.length === 1) {
      return Response.json([{ ref: 'refs/tags/v1.9.0' }], {
        headers: { Link: '<https://api.github.com/repos/example/project/git/matching-refs/tags/v?page=2>; rel="next"' },
      });
    }
    return Response.json([{ ref: 'refs/tags/v1.10.0' }]);
  });
  assert.deepEqual(await get(endpoint, { paginated: true }), [{ ref: 'refs/tags/v1.9.0' }, { ref: 'refs/tags/v1.10.0' }]);
  assert.deepEqual(requests, [`${proxy}/${endpoint}`, `${proxy}/${endpoint}?page=2`]);
  await assert.rejects(createGet(proxy, 'fake', () => new Response('', { status: 403 }))(endpoint), /HTTP 403/);
  await assert.rejects(createGet(proxy, 'fake', () => new Response('not JSON'))(endpoint), /invalid JSON/);
  assert.throws(() => createGet('https://api.github.com', 'fake'), /requires the authenticated DIFC proxy/);
});
