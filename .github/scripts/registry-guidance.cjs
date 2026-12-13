#!/usr/bin/env node
'use strict';

const fs = require('node:fs');
const path = require('node:path');

const semverPattern = /^\d+\.\d+\.\d+(?:-[A-Za-z0-9]+(?:\.[A-Za-z0-9]+)*)?$/;
const releaseBase = 'https://github.com/microsoft/waza/releases/tag/azd-ext-microsoft-azd-waza_';
const files = {
  readme: 'README.md',
  gettingStarted: 'site/src/content/docs/getting-started.mdx',
  releases: 'site/src/content/docs/reference/releases.mdx',
};

function parseSemver(version) {
  if (typeof version !== 'string' || !semverPattern.test(version)) {
    throw new Error(`Invalid semantic version: ${version}`);
  }
  const [core, prerelease] = version.split('-', 2);
  return { core: core.split('.'), prerelease: prerelease?.split('.') ?? null };
}

function compareNumericIdentifiers(left, right) {
  const normalizedLeft = left.replace(/^0+(?=\d)/, '');
  const normalizedRight = right.replace(/^0+(?=\d)/, '');
  if (normalizedLeft.length !== normalizedRight.length) {
    return normalizedLeft.length < normalizedRight.length ? -1 : 1;
  }
  if (normalizedLeft === normalizedRight) return 0;
  return normalizedLeft < normalizedRight ? -1 : 1;
}

function compareSemver(left, right) {
  const a = parseSemver(left);
  const b = parseSemver(right);
  for (let index = 0; index < 3; index++) {
    const comparison = compareNumericIdentifiers(a.core[index], b.core[index]);
    if (comparison !== 0) return comparison;
  }
  if (a.prerelease === null || b.prerelease === null) {
    if (a.prerelease === b.prerelease) return 0;
    return a.prerelease === null ? 1 : -1;
  }
  const length = Math.max(a.prerelease.length, b.prerelease.length);
  for (let index = 0; index < length; index++) {
    const leftIdentifier = a.prerelease[index];
    const rightIdentifier = b.prerelease[index];
    if (leftIdentifier === undefined || rightIdentifier === undefined) {
      if (leftIdentifier === rightIdentifier) return 0;
      return leftIdentifier === undefined ? -1 : 1;
    }
    if (leftIdentifier === rightIdentifier) continue;
    const leftNumeric = /^\d+$/.test(leftIdentifier);
    const rightNumeric = /^\d+$/.test(rightIdentifier);
    if (leftNumeric && rightNumeric) {
      return compareNumericIdentifiers(leftIdentifier, rightIdentifier);
    }
    if (leftNumeric !== rightNumeric) return leftNumeric ? -1 : 1;
    return leftIdentifier < rightIdentifier ? -1 : 1;
  }
  return 0;
}

function countMatches(text, pattern) {
  const global = new RegExp(pattern.source, pattern.flags.includes('g') ? pattern.flags : `${pattern.flags}g`);
  return [...text.matchAll(global)].length;
}

function requireSingle(text, pattern, description) {
  const count = countMatches(text, pattern);
  if (count !== 1) throw new Error(`${description} must match exactly once; found ${count}`);
}

function replaceSingle(text, pattern, replacement, description) {
  requireSingle(text, pattern, description);
  return text.replace(pattern, replacement);
}

function versionAnchor(version, label) {
  const escaped = escapeRegex(version);
  return new RegExp(`(${label})${escaped}`);
}

function escapeRegex(text) {
  return text.replace(/[.*+?^${}()|[\]\\]/g, '\\$&');
}

function replaceVersionAnchor(text, label, oldVersion, newVersion, description) {
  return replaceSingle(text, versionAnchor(oldVersion, label), `$1${newVersion}`, description);
}

function validateRunUrl(runUrl) {
  if (typeof runUrl !== 'string') throw new Error('Missing release run URL');
  const parsed = new URL(runUrl);
  if (parsed.protocol !== 'https:' || parsed.origin + parsed.pathname !== runUrl ||
      !/^\/[^/]+\/[^/]+\/actions\/runs\/[1-9]\d*$/.test(parsed.pathname)) {
    throw new Error('Invalid release run URL');
  }
}

function latestRegistryVersion(registry) {
  if (!Array.isArray(registry?.extensions)) throw new Error('registry.json is missing extensions');
  const extension = registry.extensions.find(({ id }) => id === 'microsoft.azd.waza');
  if (!extension || !Array.isArray(extension.versions) || extension.versions.length === 0) {
    throw new Error('registry.json is missing microsoft.azd.waza versions');
  }
  const versions = extension.versions.map(({ version }) => version);
  for (const version of versions) parseSemver(version);
  return versions.reduce((latest, candidate) =>
    compareSemver(candidate, latest) > 0 ? candidate : latest);
}

function readGuidance(root) {
  return Object.fromEntries(Object.entries(files).map(([key, relative]) => [
    key,
    fs.readFileSync(path.join(root, relative), 'utf8'),
  ]));
}

function validateCurrentAnchors(guidance, version) {
  const escaped = escapeRegex(version);
  const escapedReleaseBase = escapeRegex(releaseBase);
  const readmeLists = new RegExp(`registry currently lists\\s+through \`${escaped}\``, 'g');
  const registryLists = new RegExp(`registry lists through \`${escaped}\``, 'g');
  const guideList = new RegExp(`The registry lists through \`${escaped}\``, 'g');
  requireSingle(guidance.readme, readmeLists, 'README current registry version');
  requireSingle(guidance.readme,
    new RegExp(`separately published v${escaped} extension\\]\\(${escapedReleaseBase}${escaped}\\)`, 'g'),
    'README published extension release');
  requireSingle(guidance.gettingStarted, guideList, 'getting-started current registry version');
  requireSingle(guidance.gettingStarted,
    new RegExp(`published extension release\\]\\(${escapedReleaseBase}${escaped}\\)`, 'g'),
    'getting-started published extension release');
  requireSingle(guidance.gettingStarted,
    new RegExp(`before it selects v${escaped}\\.`, 'g'),
    'getting-started selected version');
  if (countMatches(guidance.releases, registryLists) !== 2) {
    throw new Error(`releases current registry version must match exactly twice; found ${countMatches(guidance.releases, registryLists)}`);
  }
  requireSingle(guidance.releases,
    new RegExp(`published extension release\\]\\(${escapedReleaseBase}${escaped}\\)`, 'g'),
    'releases published extension release');
  requireSingle(guidance.releases, new RegExp(`is \`${escaped}\``, 'g'),
    'releases published extension version');
}

function updateRegistryGuidance({ root, version, runUrl }) {
  parseSemver(version);
  validateRunUrl(runUrl);
  if (typeof root !== 'string' || root.length === 0) throw new Error('Missing repository root');

  const registry = JSON.parse(fs.readFileSync(path.join(root, 'registry.json'), 'utf8'));
  const latest = latestRegistryVersion(registry);
  if (compareSemver(latest, version) !== 0) {
    throw new Error(`registry.json latest version ${latest} does not equal VERSION ${version}`);
  }

  const rawGuidance = readGuidance(root);
  const lineEndings = Object.fromEntries(Object.entries(rawGuidance).map(([key, text]) =>
    [key, text.includes('\r\n') ? '\r\n' : '\n']));
  const guidance = Object.fromEntries(Object.entries(rawGuidance).map(([key, text]) =>
    [key, text.replace(/\r\n/g, '\n')]));
  const previousMatch = [...guidance.readme.matchAll(/registry currently lists\s+through `([^`]+)`/g)];
  if (previousMatch.length !== 1) {
    throw new Error(`README current registry version must match exactly once; found ${previousMatch.length}`);
  }
  const previous = previousMatch[0][1];
  parseSemver(previous);
  const direction = compareSemver(previous, version);
  if (direction > 0) throw new Error(`Registry guidance version ${previous} is newer than VERSION ${version}`);
  if (direction === 0) {
    validateCurrentAnchors(guidance, version);
    return false;
  }

  const readme = replaceVersionAnchor(guidance.readme,
    'registry currently lists\\s+through `', previous, version,
    'README current registry version');
  requireSingle(guidance.readme,
    new RegExp(`separately published v${escapeRegex(previous)} extension\\]\\(${escapeRegex(releaseBase)}${escapeRegex(previous)}\\)`, 'g'),
    'README published extension release');
  const readmeRelease = replaceSingle(readme,
    new RegExp(`\\[separately published v${escapeRegex(previous)} extension\\]\\(${escapeRegex(releaseBase)}${escapeRegex(previous)}\\)`, 'g'),
    `[separately published v${version} extension](${releaseBase}${version})`,
    'README published extension release');
  const readmeSentence = `The v${previous} registry update is tracked in`;
  guidance.readme = replaceSingle(readmeRelease, new RegExp(escapeRegex(readmeSentence), 'g'),
    `The v${version} registry entry was generated by [the Release run](${runUrl}).\nThe previous v${previous} registry update is tracked in`,
    'README previous registry update');

  let gettingStarted = replaceVersionAnchor(guidance.gettingStarted,
    'The registry lists through `', previous, version,
    'getting-started current registry version');
  gettingStarted = replaceSingle(gettingStarted,
    new RegExp(`\\[published extension release\\]\\(${escapeRegex(releaseBase)}${escapeRegex(previous)}\\)`, 'g'),
    `[published extension release](${releaseBase}${version})`,
    'getting-started published extension release');
  gettingStarted = replaceSingle(gettingStarted,
    new RegExp(`before it selects v${escapeRegex(previous)}\\.`, 'g'),
    `before it selects v${version}.`,
    'getting-started selected version');
  const guideSentence = `The v${previous} registry update is tracked in`;
  guidance.gettingStarted = replaceSingle(gettingStarted, new RegExp(escapeRegex(guideSentence), 'g'),
    `The v${version} registry entry was generated by [the Release run](${runUrl}).\nThe previous v${previous} registry update is tracked in`,
    'getting-started previous registry update');

  const releasesVersionPattern = versionAnchor(previous, 'The repository registry lists through `');
  const releasesVersionCount = countMatches(guidance.releases, releasesVersionPattern);
  if (releasesVersionCount !== 2) {
    throw new Error(`releases current registry versions must match exactly twice; found ${releasesVersionCount}`);
  }
  let releases = guidance.releases.replace(releasesVersionPattern, `$1${version}`)
    .replace(releasesVersionPattern, `$1${version}`);
  releases = replaceSingle(releases,
    new RegExp(`\\[published extension release\\]\\(${escapeRegex(releaseBase)}${escapeRegex(previous)}\\)\\n`, 'g'),
    `[published extension release](${releaseBase}${version})\n`,
    'releases published extension release');
  releases = replaceVersionAnchor(releases, 'is `', previous, version, 'releases published extension version');
  const oldLead = `The installation source below follows \`main\`. The v${previous} registry update is\ntracked in`;
  const newLead = `The installation source below follows \`main\`. The v${version} registry entry was generated by\n` +
    `[the Release run](${runUrl}), which published the extension archives and provenance;\n` +
    `the matching guidance was committed with the registry entry. The registry's six\n` +
    `URLs and SHA-256 values match the published archives; this does not establish\n` +
    `execution on all six platforms or prove that an existing installation has\n` +
    `updated to v${version}.\n\n` +
    `The previous v${previous} registry update is\ntracked in`;
  guidance.releases = replaceSingle(releases, new RegExp(escapeRegex(oldLead), 'g'),
    newLead, 'releases current registry paragraph');

  validateCurrentAnchors(guidance, version);
  for (const [key, relative] of Object.entries(files)) {
    const output = guidance[key].replace(/\n/g, lineEndings[key]);
    fs.writeFileSync(path.join(root, relative), output);
  }
  return true;
}

function main(env = process.env) {
  for (const key of ['VERSION', 'GITHUB_SERVER_URL', 'GITHUB_REPOSITORY', 'GITHUB_RUN_ID']) {
    if (!env[key]) throw new Error(`Missing ${key}`);
  }
  parseSemver(env.VERSION);
  if (!/^[\w.-]+\/[\w.-]+$/.test(env.GITHUB_REPOSITORY) || !/^[1-9]\d*$/.test(env.GITHUB_RUN_ID)) {
    throw new Error('Invalid release identity');
  }
  const server = new URL(env.GITHUB_SERVER_URL);
  if (server.protocol !== 'https:' || server.origin !== env.GITHUB_SERVER_URL) {
    throw new Error('Expected canonical HTTPS GitHub server URL');
  }
  const runUrl = `${server.origin}/${env.GITHUB_REPOSITORY}/actions/runs/${env.GITHUB_RUN_ID}`;
  updateRegistryGuidance({ root: process.cwd(), version: env.VERSION, runUrl });
}

if (require.main === module) {
  try {
    main();
  } catch (error) {
    console.error(error.message);
    process.exitCode = 1;
  }
}

module.exports = { compareSemver, updateRegistryGuidance, main };
