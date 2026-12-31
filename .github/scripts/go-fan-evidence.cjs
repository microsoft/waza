// Copyright (c) Microsoft Corporation. All rights reserved.
// Licensed under the MIT License. See LICENSE in the project root for license information.

const { mkdirSync, readFileSync, writeFileSync } = require('node:fs');
const outputDir = '/tmp/gh-aw/agent';
const stableVersion = /^v(0|[1-9]\d*)\.(0|[1-9]\d*)\.(0|[1-9]\d*)$/;
const gitPseudoVersion = /^v(0|[1-9]\d*)\.(0|[1-9]\d*)\.(0|[1-9]\d*)-((?:([0-9A-Za-z-]+(?:\.[0-9A-Za-z-]+)*)\.)?0\.)?(\d{4})(\d{2})(\d{2})(\d{2})(\d{2})(\d{2})-[a-f0-9]{12}(\+incompatible)?$/;

function isGitPseudoVersion(version, allowsIncompatible) {
  const match = version.match(gitPseudoVersion);
  if (!match) return false;
  const [, major, minor, patch, base, prerelease, year, month, day, hour, minute, second, incompatible] = match;
  if (incompatible && (!allowsIncompatible || major === '0' || major === '1')) return false;
  if (!base && (minor !== '0' || patch !== '0')) return false;
  if (base && prerelease === undefined && patch === '0') return false;
  if (prerelease?.split('.').some(part => /^0\d+$/.test(part))) return false;
  const timestamp = `${year}-${month}-${day}T${hour}:${minute}:${second}.000Z`;
  const date = new Date(timestamp);
  return !Number.isNaN(date.getTime()) && date.toISOString() === timestamp;
}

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
    // Go allows +incompatible only for repository-root modules without a path major.
    const allowsIncompatible = !suffix && !module.startsWith('gopkg.in/');
    modules.push({ module, version, repository, prefix, major, allowsIncompatible });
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

async function peelTag(repository, tag, object, get) {
  const seen = new Set();
  for (;;) {
    const { type, sha } = object ?? {};
    if (typeof sha !== 'string' || !/^[0-9a-f]{40}$/.test(sha)) break;
    if (type === 'commit') return sha;
    if (type !== 'tag' || seen.has(sha)) break;
    seen.add(sha);
    object = (await get(`repos/${repository}/git/tags/${sha}`))?.object;
  }
  throw new Error(`Invalid exact tag target for ${repository} ${tag}`);
}

async function exactTagEvidence(repository, tag, refs, get) {
  const ref = refs.find(entry => entry.ref === `refs/tags/${tag}`);
  if (!ref) return { current_tag_commit: null, current_release: null };
  const commit = await peelTag(repository, tag, ref.object, get);
  const release = await get(`repos/${repository}/releases/tags/${encodeURIComponent(tag)}`, { allowNotFound: true });
  if (release === undefined) return { current_tag_commit: commit, current_release: null };
  const { tag_name, html_url, published_at } = release ?? {};
  if (tag_name !== tag || typeof html_url !== 'string' || !html_url || typeof published_at !== 'string' || !published_at) {
    throw new Error(`Invalid exact-tag release for ${repository} ${tag}`);
  }
  return { current_tag_commit: commit, current_release: { tag_name, html_url, published_at } };
}

async function collectEvidence(manifest, get) {
  const repositories = new Map();
  const tags = new Map();
  const candidates = [];
  const skipped = [];
  for (const { module, version, repository, prefix, major, allowsIncompatible } of directModules(manifest)) {
    if (isGitPseudoVersion(version, allowsIncompatible)) {
      skipped.push({ module, version, reason: 'pseudo-version' });
      continue;
    }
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
      const refs = await get(endpoint, { paginated: true });
      if (!Array.isArray(refs) || refs.some(entry => typeof entry?.ref !== 'string')) throw new Error(`Invalid tag response for ${endpoint}`);
      tags.set(key, refs);
    }
    const refs = tags.get(key);
    const currentTag = `${prefix}${version}`;
    candidates.push({
      module, version, repository, pushed_at: repositories.get(repoKey),
      current_tag: currentTag, latest_tag: latestTag(refs, prefix, major) ?? null,
      ...await exactTagEvidence(repository, currentTag, refs, get),
    });
  }
  candidates.sort((a, b) => b.pushed_at.localeCompare(a.pushed_at) || (a.module < b.module ? -1 : Number(a.module > b.module)));
  return { candidates, skipped };
}

function createGet(apiURL, token, request = fetch) {
  if (apiURL !== 'https://localhost:18443/api/v3' || !token) throw new Error('Go Fan requires the authenticated DIFC proxy');
  return async (endpoint, { paginated = false, allowNotFound = false } = {}) => {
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
      if (allowNotFound && response.status === 404) return undefined;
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
    const { candidates, skipped } = await collectEvidence(readFileSync('go.mod', 'utf8'), get);
    snapshot = `{"candidates":[\n${candidates.map(row => JSON.stringify(row)).join(',\n')}\n],"skipped":[\n${skipped.map(row => JSON.stringify(row)).join(',\n')}\n]}\n`;
  } catch (error) {
    console.error(`Go Fan evidence unavailable: ${error.message}`);
    snapshot = JSON.stringify({ error: error.message });
  }
  mkdirSync(outputDir, { recursive: true });
  writeFileSync(`${outputDir}/go-fan-evidence.json`, snapshot, { flag: 'wx' });
}
if (require.main === module) void main();
module.exports = { collectEvidence, createGet };
