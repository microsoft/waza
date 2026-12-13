import assert from 'node:assert/strict';

export function assertRegistryGuidance(read) {
  const registry = JSON.parse(read('registry.json'));
  const extension = registry.extensions.find(({ id }) => id === 'microsoft.azd.waza');
  assert.ok(extension, 'waza extension must exist in the registry');
  const versions = extension.versions.map(({ version }) => version);
  assert.ok(versions.length > 0, 'waza registry must contain published versions');
  const latest = versions.toSorted((a, b) => a.localeCompare(b, 'en', { numeric: true })).at(-1);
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
