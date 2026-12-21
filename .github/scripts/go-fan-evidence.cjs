// Copyright (c) Microsoft Corporation. All rights reserved.
// Licensed under the MIT License. See LICENSE in the project root for license information.

const { mkdirSync, readFileSync, writeFileSync } = require('node:fs');
const { dirname } = require('node:path');

const outputPath = '/tmp/gh-aw/agent/go-fan-evidence.json';
const stableVersion = /^v(0|[1-9]\d*)\.(0|[1-9]\d*)\.(0|[1-9]\d*)$/;

function directModules(manifest) {
  let inRequire = false;
  const modules = [];
  for (const line of manifest.split(/\r?\n/)) {
    const [statement, comment] = line.split('//', 2).map(part => part.trim());
    if (statement === 'require (') inRequire = true;
    if (statement === ')') inRequire = false;
    const match = (inRequire ? statement : statement.replace(/^require\s+/, ''))
      .match(/^([a-z0-9.][a-z0-9_.\/-]*)\s+(v\S+)$/i);
    if (!match || (!inRequire && !/^require\s/.test(statement)) || /^indirect(?:\s|$)/.test(comment ?? '')) continue;
    const [, module, version] = match;
    const githubPath = module.replace(/^go\.opentelemetry\.io\/otel(?=\/|$)/, 'github.com/open-telemetry/opentelemetry-go')
      .replace(/^go\.uber\.org\/mock(?=\/|$)/, 'github.com/uber-go/mock')
      .replace(/^golang\.org\/x\//, 'github.com/golang/')
      .replace(/^google\.golang\.org\/protobuf$/, 'github.com/protocolbuffers/protobuf-go')
      .replace(/^gopkg\.in\/yaml\.v3$/, 'github.com/yaml/go-yaml');
    const upstream = githubPath.match(/^github\.com\/([\w.-]+\/[\w.-]+)((?:\/[\w.-]+)*)$/i);
    if (!upstream) continue;
    const [, repository, suffix] = upstream;
    const segments = suffix.split('/').filter(Boolean);
    if ([...repository.split('/'), ...segments].some(segment => segment === '.' || segment === '..')) throw new Error(`Invalid GitHub module path: ${module}`);
    const majorSuffix = segments.at(-1)?.match(/^v([2-9]|[1-9]\d+)$/);
    if (majorSuffix) segments.pop();
    const prefix = segments.length ? `${segments.join('/')}/` : '';
    const major = majorSuffix?.[1] ?? version.match(/^v([2-9]|[1-9]\d+)\./)?.[1];
    modules.push({ module, version, repository, prefix, major });
  }
  if (!modules.length) throw new Error('No direct GitHub modules found in go.mod');
  return modules;
}

function latestTag(refs, prefix, major) {
  const tagRoot = `refs/tags/${prefix}`;
  let latest;
  for (const { ref } of refs) {
    if (!ref.startsWith(tagRoot)) continue;
    const version = ref.slice(tagRoot.length);
    const parts = version.match(stableVersion)?.slice(1);
    if (!parts || (major ? parts[0] !== major : parts[0] !== '0' && parts[0] !== '1')) continue;
    const numbers = parts.map(BigInt);
    const difference = latest ? numbers.findIndex((part, index) => part !== latest.numbers[index]) : -1;
    if (!latest || (difference !== -1 && numbers[difference] > latest.numbers[difference])) {
      latest = { numbers, tag: `${prefix}${version}` };
    }
  }
  return latest?.tag;
}

async function collectEvidence(manifest, get) {
  const repositories = new Map();
  const tags = new Map();
  const candidates = [];
  for (const { module, version, repository, prefix, major } of directModules(manifest)) {
    const repoKey = repository.toLowerCase();
    if (!repositories.has(repoKey)) {
      const metadata = await get(`repos/${repository}`);
      if (metadata?.private !== false) throw new Error(`Missing public repository metadata for ${repository}`);
      if (metadata.pushed_at != null && typeof metadata.pushed_at !== 'string') throw new Error(`Invalid pushed_at for ${repository}`);
      repositories.set(repoKey, metadata.pushed_at ?? '');
    }
    const endpoint = `repos/${repository}/git/matching-refs/tags/${prefix}v${major ? `${major}.` : ''}`;
    const key = endpoint.replace(repository, repoKey);
    if (!tags.has(key)) {
      const refs = await get(endpoint, true);
      if (!Array.isArray(refs) || refs.some(entry => typeof entry?.ref !== 'string')) throw new Error(`Invalid tag response for ${endpoint}`);
      tags.set(key, refs);
    }
    candidates.push({
      module, version, repository, pushed_at: repositories.get(repoKey),
      current_tag: `${prefix}${version}`, latest_tag: latestTag(tags.get(key), prefix, major) ?? null,
    });
  }
  return candidates.sort((a, b) => b.pushed_at.localeCompare(a.pushed_at) || (a.module < b.module ? -1 : Number(a.module > b.module)));
}

function createGet(apiURL, token, request = fetch) {
  if (apiURL !== 'https://localhost:18443/api/v3' || !token) throw new Error('Go Fan requires the authenticated DIFC proxy');
  return async (endpoint, paginated) => {
    const url = new URL(`${apiURL}/${endpoint}`);
    const refs = [];
    for (let page = 1; page <= 30; page++) {
      if (page > 1) url.searchParams.set('page', String(page));
      let response;
      try {
        const headers = { Accept: 'application/vnd.github+json', Authorization: `Bearer ${token}` };
        response = await request(url, { method: 'GET', headers, signal: AbortSignal.timeout(20_000), redirect: 'error' });
      } catch {
        throw new Error(`DIFC proxy request failed for ${endpoint} (page ${page})`);
      }
      if (!response.ok) throw new Error(`DIFC proxy returned HTTP ${response.status} for ${endpoint} (page ${page})`);
      let data;
      try { data = await response.json(); } catch { throw new Error(`DIFC proxy returned invalid JSON for ${endpoint} (page ${page})`); }
      if (!paginated) return data;
      if (!Array.isArray(data)) throw new Error(`Invalid tag response for ${endpoint} (page ${page})`);
      refs.push(...data);
      if (!/\brel="next"/.test(response.headers.get('link') ?? '')) return refs;
    }
    throw new Error(`Tag page limit exceeded for ${endpoint}`);
  };
}

async function main() {
  let snapshot;
  try {
    const get = createGet(process.env.GO_FAN_PROXY_API_URL, process.env.GH_TOKEN);
    const evidence = await collectEvidence(readFileSync('go.mod', 'utf8'), get);
    snapshot = `{"candidates":[\n${evidence.map(row => JSON.stringify(row)).join(',\n')}\n]}\n`;
  } catch (error) {
    console.error(`Go Fan evidence unavailable: ${error.message}`);
    snapshot = JSON.stringify({ error: error.message });
  }
  mkdirSync(dirname(outputPath), { recursive: true });
  writeFileSync(outputPath, snapshot, { flag: 'wx' });
}

if (require.main === module) void main();
module.exports = { collectEvidence, createGet };
