'use strict';

const { test } = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const { pathToFileURL } = require('node:url');
const { compareSemver, updateRegistryGuidance } = require('./registry-guidance.cjs');

const root = path.resolve(__dirname, '../..');
const guidancePaths = [
  'README.md',
  'site/src/content/docs/getting-started.mdx',
  'site/src/content/docs/reference/releases.mdx',
  'registry.json',
];
const fixtureVersion = '999.0.0';
const runUrl = 'https://github.com/microsoft/waza/actions/runs/123456789';

function scratch(t) {
  const directory = fs.mkdtempSync(path.join(os.tmpdir(), 'waza-registry-guidance-'));
  t.after(() => fs.rmSync(directory, { recursive: true, force: true }));
  for (const relative of guidancePaths) {
    const target = path.join(directory, relative);
    fs.mkdirSync(path.dirname(target), { recursive: true });
    fs.copyFileSync(path.join(root, relative), target);
  }
  return directory;
}

function snapshot(directory) {
  return Object.fromEntries(guidancePaths.map((relative) =>
    [relative, fs.readFileSync(path.join(directory, relative), 'utf8')]));
}

function guidanceVersion(directory) {
  const readme = fs.readFileSync(path.join(directory, 'README.md'), 'utf8');
  const version = readme.match(/registry currently lists\s+through `([^`]+)`/)?.[1];
  assert.ok(version, 'README must name the current registry version');
  return version;
}

function bumpRegistry(directory, version) {
  const registryPath = path.join(directory, 'registry.json');
  const registry = JSON.parse(fs.readFileSync(registryPath, 'utf8'));
  const extension = registry.extensions.find(({ id }) => id === 'microsoft.azd.waza');
  const latest = structuredClone(extension.versions.at(-1));
  latest.version = version;
  extension.versions.push(latest);
  fs.writeFileSync(registryPath, JSON.stringify(registry, null, 2) + '\n');
}

test('generated guidance matches documentation assertions and is idempotent', async (t) => {
  const directory = scratch(t);
  bumpRegistry(directory, fixtureVersion);
  const module = await import(pathToFileURL(path.join(root,
    'site/tests/registry-guidance-assertions.mjs')).href);
  const read = (relative) => fs.readFileSync(path.join(directory, relative), 'utf8');

  assert.throws(() => module.assertRegistryGuidance(read));
  assert.equal(updateRegistryGuidance({ root: directory, version: fixtureVersion, runUrl }), true);
  assert.doesNotThrow(() => module.assertRegistryGuidance(read));
  for (const relative of guidancePaths.slice(0, 3)) {
    assert.match(read(relative), /[Tt]he Release run\]\(https:\/\/github\.com\/microsoft\/waza\/actions\/runs\/123456789\)/);
  }
  assert.match(read('site/src/content/docs/reference/releases.mdx'),
    /the matching guidance was committed with the registry entry/);
  const generated = snapshot(directory);
  assert.equal(updateRegistryGuidance({ root: directory, version: fixtureVersion, runUrl }), false);
  assert.deepEqual(snapshot(directory), generated);
});

test('missing anchor fails before writing any guidance file', (t) => {
  const directory = scratch(t);
  bumpRegistry(directory, fixtureVersion);
  const target = path.join(directory, 'site/src/content/docs/reference/releases.mdx');
  const content = fs.readFileSync(target, 'utf8');
  const anchor = '[published extension release](https://github.com/microsoft/waza/releases/tag/' +
    `azd-ext-microsoft-azd-waza_${guidanceVersion(directory)})`;
  assert.ok(content.includes(anchor), 'fixture must contain the anchor it removes');
  fs.writeFileSync(target, content.replace(anchor, '[extension release](https://example.invalid)'));
  const before = snapshot(directory);
  assert.throws(
    () => updateRegistryGuidance({ root: directory, version: fixtureVersion, runUrl }),
    /releases published extension release must match exactly once/,
  );
  assert.deepEqual(snapshot(directory), before);
});

test('registry latest must equal VERSION', (t) => {
  const directory = scratch(t);
  const before = snapshot(directory);
  assert.throws(
    () => updateRegistryGuidance({ root: directory, version: fixtureVersion, runUrl }),
    /registry\.json latest version .* does not equal VERSION 999\.0\.0/,
  );
  assert.deepEqual(snapshot(directory), before);
});

test('downgrade fails without writes', (t) => {
  const directory = scratch(t);
  const registryPath = path.join(directory, 'registry.json');
  const registry = JSON.parse(fs.readFileSync(registryPath, 'utf8'));
  const extension = registry.extensions.find(({ id }) => id === 'microsoft.azd.waza');
  const current = guidanceVersion(directory);
  extension.versions = extension.versions.filter(({ version }) => compareSemver(version, current) < 0);
  const older = extension.versions.map(({ version }) => version)
    .reduce((latest, version) => (compareSemver(version, latest) > 0 ? version : latest));
  fs.writeFileSync(registryPath, JSON.stringify(registry, null, 2) + '\n');
  const before = snapshot(directory);
  assert.throws(
    () => updateRegistryGuidance({ root: directory, version: older, runUrl }),
    new RegExp(`Registry guidance version ${current.replaceAll('.', '\\.')} is newer than VERSION `),
  );
  assert.deepEqual(snapshot(directory), before);
});

test('current repository and registry version is a no-op', () => {
  const before = snapshot(root);
  const registry = JSON.parse(fs.readFileSync(path.join(root, 'registry.json'), 'utf8'));
  const extension = registry.extensions.find(({ id }) => id === 'microsoft.azd.waza');
  const version = extension.versions.toSorted((left, right) => compareSemver(left.version, right.version)).at(-1).version;
  assert.equal(updateRegistryGuidance({ root, version, runUrl }), false);
  assert.deepEqual(snapshot(root), before);
});

test('numeric semver comparison is strict and prerelease-aware', () => {
  assert.equal(compareSemver('0.100.0', '0.99.0'), 1);
  assert.equal(compareSemver('1.0.0-rc.10', '1.0.0-rc.2'), 1);
  assert.equal(compareSemver('1.0.0', '1.0.0-rc.2'), 1);
  assert.equal(compareSemver('1.0.0-alpha', '1.0.0-1'), 1);
  assert.equal(compareSemver('18446744073709551616.0.0', '9999999999999999999.0.0'), 1);
  assert.throws(() => compareSemver('1.0', '1.0.0'), /Invalid semantic version/);
});
