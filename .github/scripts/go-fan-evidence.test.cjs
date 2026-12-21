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
  const result = await collectEvidence(manifest, endpoint => {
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
  assert.deepEqual(result.map(({ module, current_tag, latest_tag }) => [module, current_tag, latest_tag]), [
    ['go.opentelemetry.io/otel/sdk', 'sdk/v1.47.0', 'sdk/v1.48.0'],
    ['github.com/example/mono/sdk/a', 'sdk/a/v0.4.0', 'sdk/a/v1.10.0'],
    ['github.com/example/mono/sdk/b/v2', 'sdk/b/v2.0.0', 'sdk/b/v2.4.1'],
  ]);
});

test('rejects missing public metadata and malformed tag responses', async () => {
  const manifest = 'require github.com/example/project v1.0.0';
  await assert.rejects(collectEvidence(manifest, () => ({ private: true })), /Missing public repository metadata/);
  await assert.rejects(collectEvidence(manifest, (_, paginated) => paginated ? [{}] : { private: false }), /Invalid tag response/);
});

test('retains current vanity-path modules as separate review candidates', async () => {
  const modules = [['golang.org/x/sync', 'golang/sync'], ['golang.org/x/sys', 'golang/sys'],
    ['golang.org/x/term', 'golang/term'], ['golang.org/x/text', 'golang/text'],
    ['google.golang.org/protobuf', 'protocolbuffers/protobuf-go'], ['gopkg.in/yaml.v3', 'yaml/go-yaml']];
  const manifest = modules.map(([name]) => `require ${name} v1.0.0`).join('\r\n');
  const rows = await collectEvidence(manifest, (_, paginated) => paginated ? [] : { private: false });
  assert.deepEqual(rows.map(row => [row.module, row.repository]), modules);
});

test('follows tag pages exclusively through the DIFC proxy and reports transport errors', async () => {
  const endpoint = 'repos/example/project/git/matching-refs/tags/v';
  const proxy = 'https://localhost:18443/api/v3';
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
  assert.deepEqual(await get(endpoint, true), [{ ref: 'refs/tags/v1.9.0' }, { ref: 'refs/tags/v1.10.0' }]);
  assert.deepEqual(requests, [`${proxy}/${endpoint}`, `${proxy}/${endpoint}?page=2`]);
  await assert.rejects(createGet(proxy, 'fake', () => new Response('', { status: 403 }))(endpoint), /HTTP 403/);
  await assert.rejects(createGet(proxy, 'fake', () => new Response('not JSON'))(endpoint), /invalid JSON/);
  assert.throws(() => createGet('https://api.github.com', 'fake'), /requires the authenticated DIFC proxy/);
});
