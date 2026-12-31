import assert from 'node:assert/strict';

// SemVer 2.0.0 precedence; numeric collation would rank 1.0.0-rc.1 above 1.0.0.
export function compareVersions(left, right) {
  const parse = (version) => {
    const match = /^(\d+)\.(\d+)\.(\d+)(?:-([0-9A-Za-z.-]+))?$/.exec(version);
    assert.ok(match, `invalid registry version ${version}`);
    return { core: match.slice(1, 4).map(BigInt), pre: match[4]?.split('.') ?? [] };
  };
  const a = parse(left);
  const b = parse(right);
  for (let index = 0; index < 3; index++) {
    if (a.core[index] !== b.core[index]) return a.core[index] < b.core[index] ? -1 : 1;
  }
  if (!a.pre.length || !b.pre.length) return b.pre.length - a.pre.length;
  for (let index = 0; index < Math.max(a.pre.length, b.pre.length); index++) {
    const x = a.pre[index];
    const y = b.pre[index];
    if (x === undefined || y === undefined) return x === undefined ? -1 : 1;
    if (x === y) continue;
    const xNumeric = /^\d+$/.test(x);
    const yNumeric = /^\d+$/.test(y);
    if (xNumeric && yNumeric) return BigInt(x) < BigInt(y) ? -1 : 1;
    if (xNumeric !== yNumeric) return xNumeric ? -1 : 1;
    return x < y ? -1 : 1;
  }
  return 0;
}

export function latestExtensionVersion(registry) {
  const extension = registry.extensions.find(({ id }) => id === 'microsoft.azd.waza');
  assert.ok(extension, 'waza extension must exist in the registry');
  const versions = extension.versions.map(({ version }) => version);
  assert.ok(versions.length > 0, 'waza registry must contain published versions');
  return versions.toSorted(compareVersions).at(-1);
}

export function assertRegistryGuidance(read) {
  const latest = latestExtensionVersion(JSON.parse(read('registry.json')));
  const guide = read('site/src/content/docs/getting-started.mdx');
  const section = guide.match(/^### 3\. Azure Developer CLI Extension\r?\n([\s\S]*?)(?=^## )/m)?.[1];
  assert.ok(section, 'extension installation section must exist');
  assert.equal(section.match(/The registry\s+lists through `([^`]+)`/)?.[1], latest);
  assert.ok(section.includes(`releases/tag/azd-ext-microsoft-azd-waza_${latest})`));
  assert.match(section, /azd waza --version/);
  assert.match(section, /azd waza <command> --help/);
  assert.doesNotMatch(section, /published `0\.38\.10` is a separate extension artifact/);
  assert.ok(section.replace(/\s+/g, ' ').includes(
    `existing source or installation may need updating before it selects v${latest}.`));
  const release = read('site/src/content/docs/reference/releases.mdx');
  assert.match(release, /commit `00c037e76ec1797b53722c01f2a8cab3c2cf86aa`/);
  assert.match(release, /exactly six platform URLs, entrypoints and SHA-256 values matching the\s+published archives/);
  assert.match(release, /does not establish execution on all six platforms or prove that an existing\s+installation has updated to v0\.42\.0/);
  assert.equal(release.match(/repository registry lists through `([^`]+)`/)?.[1], latest);
  assert.ok(release.replace(/\s+/g, ' ').includes(
    `does not establish execution on all six platforms or prove that an existing installation has updated to v${latest}.`));
  assert.doesNotMatch(section + release, /not yet merged to main|merge to main\s+remains pending|registry still lists through `0\.39\.1`/);
  for (const text of [read('README.md'), section, release]) {
    assert.match(text, /source (?:URL above|below) follows `main`/);
    assert.ok(text.includes(`releases/tag/azd-ext-microsoft-azd-waza_${latest})`));
    assert.ok(text.includes('[release-sync PR #1280](https://github.com/microsoft/waza/pull/1280)'));
    assert.ok(text.includes('[release-sync PR #1262](https://github.com/microsoft/waza/pull/1262)'));
    assert.ok(text.includes('[release-sync PR #1249](https://github.com/microsoft/waza/pull/1249)'));
    assert.ok(text.includes('[release-sync PR #1172](https://github.com/microsoft/waza/pull/1172)'));
    assert.ok(text.includes('[release-sync PR #1137](https://github.com/microsoft/waza/pull/1137)'));
    assert.ok(text.includes('[release-sync PR #1104](https://github.com/microsoft/waza/pull/1104)'));
    assert.doesNotMatch(text, /before (?:the\s+)?(?:\[release-sync PR #1104\][^\n]*|merge)|after the merge it includes/i);
  }
  assert.equal(
    read('README.md').replace(/\s+/g, ' ')
      .match(/registry currently lists through `([^`]+)`/)?.[1],
    latest,
  );
}
