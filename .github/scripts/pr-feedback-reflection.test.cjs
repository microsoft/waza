'use strict';

const assert = require('node:assert/strict');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const { spawnSync } = require('node:child_process');
const test = require('node:test');

const cli = path.join(__dirname, 'pr-feedback-reflection.cjs');
const workflowFile = path.join(__dirname, '..', 'workflows', 'pr-feedback-reflection.yml');
const fixture = path.join(__dirname, 'fixtures', 'pr-feedback-reflection', 'complete.json');
const opaqueFixture = path.join(__dirname, 'fixtures', 'pr-feedback-reflection', 'opaque.json');
const fakeGh = path.join(__dirname, 'fixtures', 'pr-feedback-reflection', 'fake-gh.cjs');
const SINCE = '2026-09-12T20:48:52.912Z';
const UNTIL = '2026-12-11T20:48:52.912Z';
const reflection = require(cli);

test('release workflow uses the public collector and uploads its evidence contract', () => {
  const workflow = fs.readFileSync(workflowFile, 'utf8').replace(/\r\n/g, '\n');
  const admission = workflow.slice(workflow.indexOf('  admission:'), workflow.indexOf('\n  collect:'));
  assert.match(workflow, /workflows: \[Release\]/);
  assert.match(admission, /permissions:\s+contents: read\n/);
  assert.doesNotMatch(workflow, /conclusion|actions\/workflows\/release\.yml\/runs/);
  assert.match(admission, /release_published\.sh "\$to_tag"/);
  assert.match(admission, /preceding_published_release\.sh "\$to_tag" "\$tag_file"/);
  assert.match(workflow, /needs: \[admission\]\n    if: needs\.admission\.outputs\.published == 'true'/);
  assert.match(workflow, /node \.github\/scripts\/pr-feedback-reflection\.cjs collect/);
  assert.match(workflow, /--from-tag "\$FROM_TAG"/);
  assert.match(workflow, /--to-tag "\$TO_TAG"/);
  assert.match(workflow, /--auth-mode github-actions-installation/);
  assert.match(workflow, /taxonomy\.json/);
  assert.match(workflow, /path: \$\{\{ runner\.temp \}\}\/reflection\//);
  assert.match(workflow, /retention-days: 90/);
  assert.match(workflow, /issues: read/);
  assert.doesNotMatch(workflow, /issues: write|--taxonomy|pr-feedback-reflection\.cjs analyze/);
});

const requiredAssets = fs.readFileSync(path.join(__dirname, '..', 'release-published-assets.txt'), 'utf8')
  .split(/\r?\n/).filter((line) => line && !line.startsWith('#'));

function releaseFixture(t, releases) {
  const directory = scratch(t, 'release-published-');
  const bin = path.join(directory, 'bin');
  fs.mkdirSync(bin);
  fs.copyFileSync(path.join(__dirname, 'fixtures', 'release-published', 'gh'), path.join(bin, 'gh'));
  fs.chmodSync(path.join(bin, 'gh'), 0o755);
  for (const [tag, release] of Object.entries(releases)) {
    fs.writeFileSync(path.join(directory, release === 'error' ? `${tag}.error` : `${tag}.json`),
      release === 'error' ? '' : JSON.stringify(release));
  }
  const run = (script, ...args) => spawnSync('bash', [path.join(__dirname, script), ...args], {
    encoding: 'utf8',
    env: { ...process.env, PATH: `${bin}${path.delimiter}${process.env.PATH}`, FAKE_GH_DIR: directory,
      GITHUB_REPOSITORY: 'microsoft/waza' },
  });
  return { directory, run };
}

const published = (tag, assets = requiredAssets) => ({ tag_name: tag, draft: false, prerelease: false,
  assets: [...assets, 'assurance.json'].map((name) => ({ name, state: 'uploaded' })) });

test('release predicate admits only public releases with every installer asset', (t) => {
  const tag = 'v0.42.7';
  const cases = [
    ['published with all assets', published(tag), 0, /^v0\.42\.7 is published$/],
    ['draft', { ...published(tag), draft: true }, 1, /is a draft/],
    ['prerelease', { ...published(tag), prerelease: true }, 1, /is a prerelease/],
    ['missing binary', published(tag, requiredAssets.filter((name) => name !== 'waza-linux-arm64')), 1,
      /missing assets: waza-linux-arm64$/],
    ['missing checksums.txt', published(tag, requiredAssets.filter((name) => name !== 'checksums.txt')), 1,
      /missing assets: checksums\.txt$/],
    ['asset still uploading', { ...published(tag), assets: published(tag).assets
      .map((asset) => asset.name === 'checksums.txt' ? { ...asset, state: 'open' } : asset) }, 1, /checksums\.txt/],
    ['asset state omitted', { ...published(tag), assets: published(tag).assets
      .map(({ name }) => ({ name })) }, 1, /missing assets: waza-linux-amd64,/],
    ['another tag', published('v0.42.6'), 1, /release tag is v0\.42\.6/],
    ['unknown tag', undefined, 1, /no GitHub release/],
    ['API error', 'error', 2, /lookup failed: gh: Server Error \(HTTP 500\)/],
  ];
  assert.ok(requiredAssets.includes('checksums.txt') && requiredAssets.length === 7);
  for (const [name, release, status, reason] of cases) {
    const { directory, run } = releaseFixture(t, release === undefined ? {} : { [tag]: release });
    const result = run('release_published.sh', tag);
    assert.equal(result.status, status, `${name}: ${result.stdout}${result.stderr}`);
    assert.match((status === 2 ? result.stderr : result.stdout).trim(), reason, name);
    assert.equal(fs.readFileSync(path.join(directory, 'calls'), 'utf8'),
      `api repos/microsoft/waza/releases/tags/${tag}\n`, name);
  }
  for (const args of [['v0.42.7-rc.1'], [], [tag, 'extra']]) {
    assert.equal(releaseFixture(t, { [tag]: published(tag) }).run('release_published.sh', ...args).status, 2, args.join(' '));
  }
});

test('default reflection range starts at the newest earlier published release', (t) => {
  const tags = ['v0.42.5', 'v0.42.6', 'v0.42.7', 'v0.42.8'];
  const preceding = (releases) => {
    const { directory, run } = releaseFixture(t, releases);
    fs.writeFileSync(path.join(directory, 'tags.txt'), `${tags.join('\r\n')}\r\n`);
    return run('preceding_published_release.sh', 'v0.42.7', path.join(directory, 'tags.txt'));
  };
  const all = Object.fromEntries(tags.map((tag) => [tag, published(tag)]));
  assert.equal(preceding(all).stdout, 'v0.42.6\n');
  assert.equal(preceding({ ...all, 'v0.42.6': { ...all['v0.42.6'], draft: true } }).stdout, 'v0.42.5\n');
  const none = preceding({ 'v0.42.7': all['v0.42.7'] });
  assert.equal(none.status, 1);
  assert.equal(none.stdout, '');
  const failed = preceding({ ...all, 'v0.42.6': 'error' });
  assert.equal(failed.status, 2);
  assert.equal(failed.stdout, '');
});

function scratch(t, name = 'pr-feedback-reflection-') {
  const directory = fs.mkdtempSync(path.join(os.tmpdir(), name));
  t.after(() => fs.rmSync(directory, { recursive: true, force: true }));
  return directory;
}

function fakeEnvironment(directory, scenario = fixture) {
  const bin = path.join(directory, 'bin');
  fs.mkdirSync(bin, { recursive: true });
  if (process.platform === 'win32') {
    return {
      ...process.env,
      WAZA_GH_EXECUTABLE: process.execPath,
      WAZA_GH_SCRIPT: fakeGh,
      FAKE_GH_SCENARIO: scenario,
      FAKE_GH_LOG: path.join(directory, 'gh-calls.jsonl'),
    };
  } else {
    fs.copyFileSync(fakeGh, path.join(bin, 'gh'));
    fs.chmodSync(path.join(bin, 'gh'), 0o755);
  }
  return {
    ...process.env,
    PATH: `${bin}${path.delimiter}${process.env.PATH || ''}`,
    WAZA_GH_EXECUTABLE: path.join(bin, 'gh'),
    FAKE_GH_SCENARIO: scenario,
    FAKE_GH_LOG: path.join(directory, 'gh-calls.jsonl'),
  };
}

function runCLI(directory, args, fault = '', scenario = fixture, environment = {}) {
  const env = fakeEnvironment(directory, scenario);
  if (fault) env.FAKE_GH_FAULT = fault;
  Object.assign(env, environment);
  return spawnSync(process.execPath, [cli, ...args], {
    cwd: path.resolve(__dirname, '../..'),
    env,
    encoding: 'utf8',
    shell: false,
    maxBuffer: 64 * 1024 * 1024,
  });
}

function collectArgs(output, selector = 'tags', expectedLogin = 'spboyer', authMode = 'user') {
  const args = ['collect', '--repo', 'microsoft/waza'];
  if (selector === 'tags') args.push('--from-tag', 'v9', '--to-tag', 'v10');
  if (selector === 'milestone') args.push('--milestone', 'Reflection fixture');
  if (selector === 'window') args.push('--since', SINCE, '--until', UNTIL);
  if (expectedLogin) args.push('--expected-login', expectedLogin);
  if (authMode !== 'user') args.push('--auth-mode', authMode);
  args.push('--output', output);
  return args;
}

function calls(directory) {
  const log = path.join(directory, 'gh-calls.jsonl');
  if (!fs.existsSync(log)) return [];
  return fs.readFileSync(log, 'utf8').trim().split(/\r?\n/).filter(Boolean).map(JSON.parse);
}

function completeEvidence(t, selector = 'tags', scenario = fixture) {
  const directory = scratch(t);
  const output = path.join(directory, 'evidence.json');
  const result = runCLI(directory, collectArgs(output, selector), '', scenario);
  assert.equal(result.status, 0, `${result.stderr}\n${result.stdout}`);
  return { directory, output, evidence: JSON.parse(fs.readFileSync(output, 'utf8')) };
}

function sourceRef(source, anchor, role = 'evidence') {
  return {
    source_id: source.id,
    sha256: source.sha256,
    repository: source.repository,
    pr_number: source.pr_number,
    url: source.url,
    anchor,
    role,
  };
}

function ledgerFixture(evidence) {
  const byID = new Map(evidence.sources.map((source) => [source.id, source]));
  const alphaReview = evidence.sources.find((source) =>
    source.kind === 'review' && source.pr_number === 101 && source.text.includes('Alpha issue.'));
  const conversation = evidence.sources.find((source) =>
    source.kind === 'conversation_comment' && source.pr_number === 101);
  const recurring = evidence.sources.find((source) =>
    source.kind === 'conversation_comment' && source.pr_number === 103);
  assert(alphaReview && conversation && recurring);
  const first = {
    id: 'finding-alpha',
    title: 'Recurring alpha feedback',
    summary: 'Distinct alpha finding linked across two PRs.',
    primary_category: 'missing-tests',
    secondary_tags: ['error-handling'],
    source_refs: [
      sourceRef(alphaReview, 'Alpha issue.'),
      sourceRef(conversation, 'Alpha issue.', 'duplicate'),
      sourceRef(recurring, 'Alpha issue.', 'evidence'),
    ],
    pr_refs: [
      { repository: 'microsoft/waza', pr_number: 101, url: 'https://github.com/microsoft/waza/pull/101' },
      { repository: 'microsoft/waza', pr_number: 103, url: 'https://github.com/microsoft/waza/pull/103' },
    ],
    owner: {
      basis: 'explicit_squad_label',
      values: ['squad:virgil'],
      note: 'Observed on both captured PRs.',
    },
    fix: {
      disposition: 'verified-fix',
      evidence: [{
        kind: 'commit',
        url: 'https://github.com/microsoft/waza/commit/dddddddddddddddddddddddddddddddddddddddd',
        repository: 'microsoft/waza',
        note: 'Fixture regression evidence.',
      }],
      note: 'Resolved thread state was not used as proof.',
    },
  };
  const second = {
    id: 'finding-beta',
    title: 'Beta <script>| issue',
    summary: 'A second claim in the same review body, with markdown-hostile literal text.',
    primary_category: 'error-handling',
    secondary_tags: [],
    source_refs: [sourceRef(alphaReview, '<script>|unsafe</script>')],
    pr_refs: [
      { repository: 'microsoft/waza', pr_number: 101, url: 'https://github.com/microsoft/waza/pull/101' },
    ],
    owner: {
      basis: 'unknown',
      values: [],
      note: 'No owner attribution was established.',
    },
    fix: { disposition: 'unknown', evidence: [], note: 'No independent fix evidence supplied.' },
  };
  const used = new Set([
    ...first.source_refs.map((ref) => ref.source_id),
    ...second.source_refs.map((ref) => ref.source_id),
  ]);
  const nonFindings = evidence.sources
    .filter((source) => !used.has(source.id) && source.semantic_status !== 'opaque-serialized')
    .map((source) => ({
      source_ref: sourceRef(source, source.text.length > 0 ? source.text.slice(0, Math.min(12, source.text.length)) : 'entire source'),
      reason: 'Fixture source is semantically not a distinct defect finding.',
    }));
  for (const entry of nonFindings) {
    const source = byID.get(entry.source_ref.source_id);
    if (source.text.length === 0) entry.source_ref.role = 'context';
  }
  return {
    kind: 'waza.pr-feedback-ledger',
    schema: 1,
    evidence: [{ repository: evidence.repository, sha256: evidence.integrity.sha256 }],
    categories: [
      { id: 'missing-tests', title: 'Missing tests' },
      { id: 'error-handling', title: 'Error handling' },
      { id: 'empty', title: 'Empty category' },
    ],
    findings: [first, second],
    non_findings: nonFindings,
  };
}

function frameFixture(evidence, sampleForPR = null) {
  const grouped = new Map();
  for (const source of evidence.sources) {
    grouped.set(source.pr_number, [...(grouped.get(source.pr_number) || []), source]);
  }
  const strata = [...grouped.entries()].sort(([a], [b]) => a - b).map(([prNumber, members]) => {
    const sorted = members.slice().sort((a, b) => a.id.localeCompare(b.id));
    const sample = sampleForPR?.get(prNumber) || [sorted[0].id];
    return {
      id: `pr-${prNumber}`,
      repository: evidence.repository,
      population_count: sorted.length,
      sampled_count: sample.length,
      population_source_ids: sorted.map((source) => source.id),
      sampled_source_ids: sample,
    };
  });
  return {
    kind: reflection.SAMPLING_FRAME_KIND,
    version: reflection.SAMPLING_FRAME_VERSION,
    evidence: [{
      repository: evidence.repository,
      sha256: evidence.integrity.sha256,
      selector: structuredClone(evidence.selector),
    }],
    strata,
  };
}

test('public CLI rejects malformed, missing, exclusive, duplicate and unknown flags', (t) => {
  const directory = scratch(t);
  const output = path.join(directory, 'evidence.json');
  const cases = [
    [],
    ['collect', '--repo', 'microsoft/waza', '--output', output],
    ['collect', '--repo', 'microsoft/waza', '--from-tag', 'v9', '--output', output],
    ['collect', '--repo', 'microsoft/waza', '--from-tag', 'v9', '--to-tag', 'v10',
      '--milestone', 'x', '--output', output],
    ['collect', '--repo', 'microsoft/waza', '--since', SINCE, '--until', 'not-a-time', '--output', output],
    ['collect', '--repo', 'microsoft/waza', '--since', '2026-02-30T00:00:00Z',
      '--until', '2026-12-11T00:00:00Z', '--output', output],
    ['collect', '--repo', 'microsoft/waza', '--since', '2026-12-12T00:00:00Z',
      '--until', '2026-12-11T00:00:00Z', '--output', output],
    ['collect', '--repo', 'bad repo', '--milestone', 'x', '--output', output],
    ['collect', '--repo', 'microsoft/waza', '--milestone', 'x', '--output', output, '--unknown', 'x'],
    ['collect', '--repo', 'microsoft/waza', '--milestone', 'x', '--milestone', 'y', '--output', output],
    ['report', '--input', output, '--ledger', output],
    ['report', '--input', output, '--input', output, '--ledger', output, '--output', output, '--extra', 'x'],
    ['report', '--input', output, '--ledger', output, '--frame', output, '--frame', output, '--output', output],
  ];
  for (const args of cases) {
    const result = runCLI(directory, args);
    assert.notEqual(result.status, 0, args.join(' '));
    assert.match(result.stderr, /pr-feedback-reflection:/);
  }
});

test('tag collection resolves immutable SHAs and paginates every outer and nested connection', (t) => {
  const { directory, evidence } = completeEvidence(t);
  assert.equal(evidence.coverage.complete, true);
  assert.equal(evidence.coverage.authenticated_account, 'spboyer');
  assert.equal(evidence.coverage.expected_account, 'spboyer');
  assert.equal(calls(directory).some((args) => args.includes('auth')), false);
});

test('collection without --expected-login records whichever account is authenticated', (t) => {
  const directory = scratch(t);
  const output = path.join(directory, 'evidence.json');
  const result = runCLI(directory, collectArgs(output, 'tags', null), 'wrong-account');
  assert.equal(result.status, 0, `${result.stderr}\n${result.stdout}`);
  const evidence = JSON.parse(fs.readFileSync(output, 'utf8'));
  assert.equal(evidence.coverage.expected_account, null);
  assert.equal(evidence.coverage.authenticated_account, 'someone-else');
});

test('GitHub Actions installation-token collection records no user identity or /user lookup', (t) => {
  const directory = scratch(t);
  const output = path.join(directory, 'evidence.json');
  const result = runCLI(directory,
    collectArgs(output, 'tags', null, 'github-actions-installation'), '', fixture,
    { GITHUB_ACTIONS: 'true', GH_TOKEN: 'installation-token' });
  assert.equal(result.status, 0, `${result.stderr}\n${result.stdout}`);
  const evidence = JSON.parse(fs.readFileSync(output, 'utf8'));
  assert.equal(evidence.coverage.authentication_mode, 'github-actions-installation');
  assert.equal(evidence.coverage.expected_account, null);
  assert.equal(evidence.coverage.authenticated_account, null);
  assert.equal(calls(directory).some((args) => args.includes('user')), false);
  const ledgerPath = path.join(directory, 'ledger.json');
  const reportPath = path.join(directory, 'report.md');
  fs.writeFileSync(ledgerPath, `${JSON.stringify(ledgerFixture(evidence), null, 2)}\n`);
  const report = runCLI(directory, [
    'report', '--input', output, '--ledger', ledgerPath, '--output', reportPath,
  ]);
  assert.equal(report.status, 0, report.stderr);
});

test('GitHub Actions installation-token collection is rejected outside Actions', (t) => {
  const directory = scratch(t);
  const output = path.join(directory, 'evidence.json');
  const result = runCLI(directory,
    collectArgs(output, 'tags', null, 'github-actions-installation'), '', fixture,
    { GITHUB_ACTIONS: '', GH_TOKEN: '' });
  assert.notEqual(result.status, 0);
  assert.match(result.stderr, /requires GITHUB_ACTIONS and GH_TOKEN/);
});

test('tag collection follows nested annotated tags whose embedded names differ', (t) => {
  const directory = scratch(t);
  const output = path.join(directory, 'evidence.json');
  const result = runCLI(directory, collectArgs(output), 'nested-tag');
  assert.equal(result.status, 0, `${result.stderr}\n${result.stdout}`);
  const evidence = JSON.parse(fs.readFileSync(output, 'utf8'));
  assert.equal(evidence.coverage.complete, true);
  assert.equal(evidence.selector.to_sha, 'c'.repeat(40));
  assert(calls(directory).some((args) => args.some((arg) => String(arg).includes('git/tags/'))),
    'nested tag chain must actually be dereferenced');
});

test('collection accepts legacy Base64 GitHub node IDs in source keys', (t) => {
  const directory = scratch(t);
  const output = path.join(directory, 'evidence.json');
  const result = runCLI(directory, collectArgs(output), 'legacy-node-id');
  assert.equal(result.status, 0, `${result.stderr}\n${result.stdout}`);
  const evidence = JSON.parse(fs.readFileSync(output, 'utf8'));
  assert.equal(evidence.coverage.complete, true);
  assert(evidence.sources.some((source) => source.id.endsWith(':MDE3OlB1bGxSZXF1ZXN0UmV2aWV3101+Ab=')),
    'legacy node ID must be preserved verbatim in the source key');
});

for (const [fault, check] of [
  ['fork-deleted', (evidence) => assert(evidence.prs.some((pr) => pr.number === 101))],
  ['open-association', (evidence) => assert.deepEqual(evidence.prs.map((pr) => pr.number), [101, 102, 103])],
  ['internal-merge', (evidence) => assert.deepEqual(evidence.prs.map((pr) => pr.number), [101, 102, 103])],
]) {
  test(`tag collection tolerates valid ${fault} history`, (t) => {
    const directory = scratch(t);
    const output = path.join(directory, 'evidence.json');
    const result = runCLI(directory, collectArgs(output), fault);
    assert.equal(result.status, 0, `${result.stderr}\n${result.stdout}`);
    const evidence = JSON.parse(fs.readFileSync(output, 'utf8'));
    assert.equal(evidence.coverage.complete, true);
    assert.equal(evidence.coverage.unresolved_mappings.length, 0);
    check(evidence);
  });
}

test('tag collection paginates every outer and nested connection', (t) => {
  const { directory, evidence } = completeEvidence(t);
  assert.deepEqual([evidence.selector.from_sha, evidence.selector.to_sha], [
    'a'.repeat(40), 'c'.repeat(40),
  ]);
  assert.deepEqual(evidence.prs.map((pr) => pr.number), [101, 102, 103]);
  assert.equal(evidence.prs.find((pr) => pr.number === 102).no_feedback, true);
  assert.equal(evidence.sources.some((source) =>
    source.metadata.state === 'CHANGES_REQUESTED'), true);
  assert.equal(evidence.sources.some((source) => source.author.type === 'Bot'), true);
  assert.equal(evidence.sources.some((source) => source.author.type === 'User'), true);
  assert.equal(evidence.sources.some((source) =>
    source.kind === 'review_thread_comment' && source.metadata.resolved &&
      source.metadata.outdated), true);
  const outer = ['labels', 'files', 'commits', 'reviews', 'comments', 'review threads']
    .map((name) => evidence.coverage.connections.find((entry) =>
      entry.kind === 'graphql-pages' && entry.operation.includes(`PR 101 ${name}`) && entry.pages === 2));
  assert.equal(outer.every(Boolean), true);
  const nested = evidence.coverage.connections.find((entry) =>
    entry.kind === 'graphql-nested-pages' && entry.operation.includes('thread:101:0') && entry.pages === 2);
  assert(nested);
  assert.equal(evidence.unclassified.length, evidence.sources.length);
  assert.equal(new Set(evidence.sources.map((source) => source.id)).size, evidence.sources.length);
  const invocation = calls(directory);
  assert(invocation.length > 0);
  assert(invocation.every(Array.isArray), 'fake gh records argument arrays, not shell strings');
  assert(invocation.some((args) => args[0] === 'api' && args[1] === 'graphql'));
});

test('opaque serialization detection is exact and does not ban Hashtable discussion', () => {
  for (const body of [
    'System.Collections.Hashtable',
    'System.Collections.Hashtable12',
    'System.Collections.Hashtable[PRRT_x]',
    'System.Text.Encoding42[item.value]',
  ]) {
    assert.equal(reflection.isOpaqueSerializedBody(body), true, body);
  }
  for (const body of [
    'System.Collections.Hashtable discussion',
    'Discuss System.Collections.Hashtable',
    'System.Collections.Hashtable [PRRT_x]',
    'System.Collections.Hashtable[PRRT_x] is a serialized value',
    'System_Collections.Hashtable',
    'System.Collections.Hashtable\n',
    '',
  ]) {
    assert.equal(reflection.isOpaqueSerializedBody(body), false, body);
  }
});

test('opaque evidence stays separate and makes semantic reporting prominently incomplete', (t) => {
  const { directory, output: evidencePath, evidence } =
    completeEvidence(t, 'tags', opaqueFixture);
  const opaque = evidence.sources.find((source) =>
    source.text === 'System.Collections.Hashtable[PRRT_x]');
  assert(opaque);
  assert.equal(opaque.semantic_status, 'opaque-serialized');
  assert.equal(evidence.coverage.api.complete, true);
  assert.equal(evidence.coverage.complete, true);
  assert.equal(evidence.coverage.semantic.complete, false);
  assert.equal(evidence.coverage.semantic.opaque_serialized_sources, 1);
  assert.equal(evidence.opaque_serialized.length, 1);
  const listed = evidence.opaque_serialized[0];
  assert.equal(listed.source_id, opaque.id);
  assert.deepEqual(listed.author, opaque.author);
  assert.equal(listed.pr_number, opaque.pr_number);
  assert.equal(listed.created_at, opaque.created_at);
  assert.equal(listed.status, 'opaque-serialized');
  assert.equal(listed.metadata && Object.getPrototypeOf(listed.metadata), Object.prototype);

  const ledger = ledgerFixture(evidence);
  const missing = ledger.non_findings.pop();
  const ledgerPath = path.join(directory, 'opaque-ledger.json');
  const reportPath = path.join(directory, 'opaque-report.md');
  fs.writeFileSync(ledgerPath, `${JSON.stringify(ledger, null, 2)}\n`);
  const result = runCLI(directory, [
    'report', '--input', evidencePath, '--ledger', ledgerPath, '--output', reportPath,
  ]);
  assert.equal(result.status, 0, result.stderr);
  const report = fs.readFileSync(reportPath, 'utf8');
  assert.match(report, /> \*\*INCOMPLETE SEMANTIC COVERAGE\.\*\*/);
  assert.match(report, /API feedback inventory: complete/);
  assert.match(report, /Opaque-serialized sources: 1/);
  assert.match(report, /## Opaque-serialized sources/);
  assert.match(report, /System\.Collections\.Hashtable&#91;PRRT&#95;x&#93;/);
  assert.match(report, new RegExp(missing.source_ref.source_id.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')));

  ledger.non_findings.push({
    source_ref: sourceRef(opaque, opaque.text),
    reason: 'Must not silently downgrade opaque serialized data.',
  });
  fs.writeFileSync(ledgerPath, `${JSON.stringify(ledger, null, 2)}\n`);
  const invalid = runCLI(directory, [
    'report', '--input', evidencePath, '--ledger', ledgerPath,
    '--output', path.join(directory, 'opaque-invalid.md'),
  ]);
  assert.notEqual(invalid.status, 0);
  assert.match(invalid.stderr, /opaque-serialized.*non-finding/);

  const frame = frameFixture(evidence, new Map([
    [101, [evidence.sources.find((source) =>
      source.pr_number === 101 && source.kind === 'review' && source.text.startsWith('Alpha issue.')).id]],
    [103, [opaque.id]],
  ]));
  const framePath = path.join(directory, 'opaque-frame.json');
  fs.writeFileSync(framePath, `${JSON.stringify(frame, null, 2)}\n`);
  fs.writeFileSync(ledgerPath, `${JSON.stringify(ledgerFixture(evidence), null, 2)}\n`);
  const sampled = runCLI(directory, [
    'report', '--input', evidencePath, '--ledger', ledgerPath, '--frame', framePath,
    '--output', path.join(directory, 'opaque-sample.md'),
  ]);
  assert.notEqual(sampled.status, 0);
  assert.match(sampled.stderr, /sampled source.*opaque-serialized/);
});

test('milestone collection uses exact milestone and merged PRs only', (t) => {
  const { evidence } = completeEvidence(t, 'milestone');
  assert.equal(evidence.coverage.complete, true);
  assert.equal(evidence.selector.number, 7);
  assert.deepEqual(evidence.prs.map((pr) => pr.number), [101, 102, 103]);
  assert.equal(evidence.prs.some((pr) => pr.number === 104), false);
  assert(evidence.prs.every((pr) => pr.milestone?.title === 'Reflection fixture'));
});

test('window collection is exact half-open and excludes the until boundary', (t) => {
  const { directory, evidence } = completeEvidence(t, 'window');
  assert.equal(evidence.coverage.complete, true);
  assert.deepEqual(evidence.prs.map((pr) => pr.number), [101, 103]);
  const searches = calls(directory).flat().filter((arg) => String(arg).startsWith('search/issues?'));
  assert.equal(searches.length, 1);
  // Repeated merged: qualifiers broaden GitHub search; one whole-second range must cover the window.
  assert.equal(new URL(`https://api.invalid/${searches[0]}`).searchParams.get('q'),
    'repo:microsoft/waza is:pr is:merged merged:2026-09-12T20:48:52Z..2026-12-11T20:48:53Z');
  assert.equal(evidence.prs.some((pr) => pr.merged_at === UNTIL), false);
  assert.equal(evidence.prs.some((pr) => pr.merged_at === SINCE), true);
});

for (const [fault, selector, reason] of [
  ['wrong-account', 'tags'],
  ['rest-error', 'tags'],
  ['graphql-http', 'tags'],
  ['graphql-errors', 'tags'],
  ['graphql-count-mismatch', 'tags'],
  ['graphql-truncation', 'tags'],
  ['graphql-null-author', 'tags'],
  ['unresolved-merge', 'tags'],
  ['ambiguous', 'tags'],
  ['compare-count-mismatch', 'tags'],
  ['compare-duplicate', 'tags', /Tag range compare identity mismatch: 3 unique commits, expected 4/],
  ['label-duplicate', 'tags', /PR 101 label inventory contains duplicate names/],
  ['internal-merge-unselected', 'tags'],
  ['search-incomplete', 'window'],
  ['search-cap', 'window'],
  ['search-count-mismatch', 'window'],
  ['search-truncation', 'window'],
  ['search-duplicate', 'window', /duplicate PR identities: 2 unique of 3/],
  ['milestone-duplicate', 'milestone', /Milestone issue inventory contains duplicate identities/],
]) {
  test(`collection fails closed for ${fault}`, (t) => {
    const directory = scratch(t);
    const output = path.join(directory, 'evidence.json');
    const result = runCLI(directory, collectArgs(output, selector), fault);
    assert.notEqual(result.status, 0, result.stdout);
    assert.match(result.stderr, /pr-feedback-reflection:/);
    if (reason) assert.match(result.stderr, reason);
    assert.equal(fs.existsSync(output), true);
    const evidence = JSON.parse(fs.readFileSync(output, 'utf8'));
    assert.equal(evidence.coverage.complete, false);
    assert(evidence.coverage.errors.length > 0 || evidence.coverage.unresolved_mappings.length > 0 ||
      evidence.coverage.truncation.length > 0);
  });
}

test('report validates the public ledger and produces stable recurring/per-repository counts', (t) => {
  const { directory, output: evidencePath, evidence } = completeEvidence(t);
  const ledgerPath = path.join(directory, 'ledger.json');
  const reportPath = path.join(directory, 'report.md');
  const secondPath = path.join(directory, 'report-2.md');
  const ledger = ledgerFixture(evidence);
  fs.writeFileSync(ledgerPath, `${JSON.stringify(ledger, null, 2)}\n`);
  const first = runCLI(directory, [
    'report', '--input', evidencePath, '--ledger', ledgerPath, '--output', reportPath,
  ]);
  assert.equal(first.status, 0, first.stderr);
  ledger.categories.reverse();
  ledger.findings.reverse();
  ledger.non_findings.reverse();
  fs.writeFileSync(ledgerPath, `${JSON.stringify(ledger, null, 2)}\n`);
  const second = runCLI(directory, [
    'report', '--input', evidencePath, '--ledger', ledgerPath, '--output', secondPath,
  ]);
  assert.equal(second.status, 0, second.stderr);
  assert.equal(fs.readFileSync(secondPath, 'utf8'), fs.readFileSync(reportPath, 'utf8'));
  const report = fs.readFileSync(reportPath, 'utf8');
  assert.match(report, /\| Missing tests \(`missing-tests`\) \| 1 \| 2 \| yes \|/);
  assert.match(report, /\| Error handling \(`error-handling`\) \| 1 \| 1 \| no \|/);
  assert.match(report, /\| Empty category \(`empty`\) \| 0 \| 0 \| no \|/);
  assert.match(report, /API no-feedback PR inventory: complete \(1\)/);
  assert.match(report, /Semantic census complete: yes/);
  assert.doesNotMatch(report, /Estimated population finding occurrences/);
  assert.match(report, /Owner basis: `unknown`/);
  assert.match(report, /&lt;script&gt;&#124;unsafe&lt;\/script&gt;/);
  assert.equal(report.includes('<script>'), false);
});

test('census counts ignore PRs linked only by context or reply roles', (t) => {
  const { directory, output: evidencePath, evidence } = completeEvidence(t);
  const ledger = ledgerFixture(evidence);
  const recurring = evidence.sources.find((source) =>
    source.pr_number === 103 && source.kind === 'conversation_comment');
  assert(recurring && recurring.text.length > 5);
  const beta = ledger.findings.find((finding) => finding.id === 'finding-beta');
  beta.source_refs.push(sourceRef(recurring, recurring.text.slice(0, 5), 'context'));
  beta.pr_refs.push({ repository: 'microsoft/waza', pr_number: 103, url: 'https://github.com/microsoft/waza/pull/103' });
  const ledgerPath = path.join(directory, 'context-ledger.json');
  const reportPath = path.join(directory, 'context.md');
  fs.writeFileSync(ledgerPath, `${JSON.stringify(ledger, null, 2)}\n`);
  const result = runCLI(directory, ['report', '--input', evidencePath, '--ledger', ledgerPath, '--output', reportPath]);
  assert.equal(result.status, 0, result.stderr);
  const lines = fs.readFileSync(reportPath, 'utf8').split(/\r?\n/);
  assert(lines.includes('| Error handling (`error-handling`) | 1 | 1 | no |'), lines.join('\n'));
  assert(!lines.includes('| Error handling (`error-handling`) | 1 | 2 | yes |'));
});

test('report preserves census counts and emits labeled stratified population estimates', (t) => {
  const { directory, output: evidencePath, evidence } = completeEvidence(t);
  const ledger = ledgerFixture(evidence);
  const ledgerPath = path.join(directory, 'sampling-ledger.json');
  const censusPath = path.join(directory, 'census.md');
  fs.writeFileSync(ledgerPath, `${JSON.stringify(ledger, null, 2)}\n`);
  const census = runCLI(directory, [
    'report', '--input', evidencePath, '--ledger', ledgerPath, '--output', censusPath,
  ]);
  assert.equal(census.status, 0, census.stderr);
  const censusReport = fs.readFileSync(censusPath, 'utf8');
  assert.match(censusReport, /Report mode: census classifications/);
  assert.doesNotMatch(censusReport, /Estimated population finding occurrences/);
  assert.doesNotMatch(censusReport, /Population method: sum over strata/);

  const alpha = evidence.sources.find((source) =>
    source.pr_number === 101 && source.kind === 'review' &&
    source.text.startsWith('Alpha issue.'));
  const recurring = evidence.sources.find((source) =>
    source.pr_number === 103 && source.kind === 'conversation_comment');
  assert(alpha && recurring);
  const frame = frameFixture(evidence, new Map([
    [101, [alpha.id]],
    [103, [recurring.id]],
  ]));
  const framePath = path.join(directory, 'sampling-frame.json');
  const sampledPath = path.join(directory, 'sampled.md');
  fs.writeFileSync(framePath, `${JSON.stringify(frame, null, 2)}\n`);
  const sampled = runCLI(directory, [
    'report', '--input', evidencePath, '--ledger', ledgerPath,
    '--frame', framePath, '--output', sampledPath,
  ]);
  assert.equal(sampled.status, 0, sampled.stderr);
  const report = fs.readFileSync(sampledPath, 'utf8');
  const population101 = evidence.sources.filter((source) => source.pr_number === 101).length;
  const population103 = evidence.sources.filter((source) => source.pr_number === 103).length;
  assert(population103 > 0);
  assert.match(report, /STRATIFIED SAMPLE ESTIMATE — not a population semantic census/);
  assert.match(report, /Population method: sum over strata N_s × mean_s/);
  assert.match(report, /Sampled distinct PRs \(not estimated\)/);
  assert.match(report, /Sampled distinct PRs: 1|Sampled distinct PRs/);
  const lines = report.split(/\r?\n/);
  for (const row of [
    // One finding linked as evidence from two sampled sources is two source-level occurrences.
    `| Missing tests (\`missing-tests\`) | 2 | 2 | ${population101 + population103} |`,
    `| Error handling (\`error-handling\`) | 1 | 1 | ${population101} |`,
  ]) {
    assert(lines.includes(row), `missing exact estimate row ${row}\n${report}`);
  }
  for (const wrong of [
    `| Missing tests (\`missing-tests\`) | 1 | 2 | ${population101} |`,
    `| Missing tests (\`missing-tests\`) | 2 | 2 | ${population101 + population103 + 1} |`,
  ]) {
    assert(!lines.includes(wrong), `estimate rows must reject ${wrong}`);
  }
  assert.match(report, /Estimated population finding occurrences/);
  assert.match(report, /pr-101.*\(/);
});

test('report rejects invalid sampling bindings, membership and sampled classifications', (t) => {
  const { directory, output: evidencePath, evidence } = completeEvidence(t);
  const ledger = ledgerFixture(evidence);
  const ledgerPath = path.join(directory, 'invalid-frame-ledger.json');
  const framePath = path.join(directory, 'invalid-frame.json');
  const output = path.join(directory, 'invalid-frame-report.md');
  const baseline = frameFixture(evidence);

  const mutations = [
    ['binding', (frame) => { frame.evidence[0].sha256 = 'f'.repeat(64); }],
    ['selector binding', (frame) => { frame.evidence[0].selector.from_sha = 'f'.repeat(40); }],
    ['duplicate population', (frame) => {
      frame.strata[0].population_source_ids.push(frame.strata[0].population_source_ids[0]);
      frame.strata[0].population_count += 1;
    }],
    ['unknown source', (frame) => { frame.strata[0].population_source_ids[0] = 'unknown-source'; }],
    ['sample count', (frame) => { frame.strata[0].sampled_count += 1; }],
    ['sample membership', (frame) => {
      frame.strata[0].sampled_source_ids[0] = frame.strata[1].population_source_ids[0];
    }],
    ['missing population member', (frame) => {
      frame.strata[0].population_source_ids.pop();
      frame.strata[0].population_count -= 1;
    }],
  ];
  for (const [name, mutate] of mutations) {
    const frame = structuredClone(baseline);
    mutate(frame);
    fs.writeFileSync(ledgerPath, `${JSON.stringify(ledger, null, 2)}\n`);
    fs.writeFileSync(framePath, `${JSON.stringify(frame, null, 2)}\n`);
    const result = runCLI(directory, [
      'report', '--input', evidencePath, '--ledger', ledgerPath,
      '--frame', framePath, '--output', output,
    ]);
    assert.notEqual(result.status, 0, name);
    assert.match(result.stderr, /pr-feedback-reflection:/, name);
  }

  const incompleteLedger = ledgerFixture(evidence);
  const removed = incompleteLedger.non_findings.shift();
  const missingSource = evidence.sources.find((source) =>
    source.id === removed.source_ref.source_id);
  const otherStratumSample = evidence.sources.find((source) =>
    source.pr_number !== missingSource.pr_number);
  const samples = new Map([[missingSource.pr_number, [missingSource.id]]]);
  samples.set(otherStratumSample.pr_number, [otherStratumSample.id]);
  const frame = frameFixture(evidence, samples);
  fs.writeFileSync(ledgerPath, `${JSON.stringify(incompleteLedger, null, 2)}\n`);
  fs.writeFileSync(framePath, `${JSON.stringify(frame, null, 2)}\n`);
  const result = runCLI(directory, [
    'report', '--input', evidencePath, '--ledger', ledgerPath,
    '--frame', framePath, '--output', output,
  ]);
  assert.notEqual(result.status, 0);
  assert.match(result.stderr, /sampled source.*missing an explicit ledger classification/);
});

test('report rejects source binding, duplicates, and unknown categories/owners', (t) => {
  const { directory, output: evidencePath, evidence } = completeEvidence(t);
  const ledgerPath = path.join(directory, 'invalid-ledger.json');
  const reportPath = path.join(directory, 'invalid-report.md');
  const mutations = [
    ['source mismatch', (ledger) => { ledger.findings[0].source_refs[0].sha256 = '0'.repeat(64); }],
    ['duplicate link', (ledger) => {
      ledger.findings[0].source_refs.push(structuredClone(ledger.findings[0].source_refs[0]));
    }],
    ['duplicate ID', (ledger) => { ledger.findings[1].id = ledger.findings[0].id; }],
    ['unknown category', (ledger) => { ledger.findings[0].primary_category = 'invented'; }],
    ['unknown owner basis', (ledger) => { ledger.findings[0].owner.basis = 'invented'; }],
    ['non-finding conflict', (ledger) => {
      ledger.non_findings.push({
        source_ref: structuredClone(ledger.findings[0].source_refs[0]),
        reason: 'Ambiguous duplicate classification.',
      });
    }],
    ['unbound evidence', (ledger) => { ledger.evidence[0].sha256 = 'f'.repeat(64); }],
  ];
  for (const [name, mutate] of mutations) {
    const ledger = ledgerFixture(evidence);
    mutate(ledger);
    fs.writeFileSync(ledgerPath, `${JSON.stringify(ledger, null, 2)}\n`);
    const result = runCLI(directory, [
      'report', '--input', evidencePath, '--ledger', ledgerPath, '--output', reportPath,
    ]);
    assert.notEqual(result.status, 0, name);
    assert.match(result.stderr, /pr-feedback-reflection:/, name);
  }
});

test('report rejects edited evidence even when the JSON shape is still readable', (t) => {
  const { directory, output: evidencePath, evidence } = completeEvidence(t);
  const edited = structuredClone(evidence);
  edited.prs[0].title = 'edited after capture';
  fs.writeFileSync(evidencePath, `${JSON.stringify(edited, null, 2)}\n`);
  const ledgerPath = path.join(directory, 'ledger.json');
  fs.writeFileSync(ledgerPath, `${JSON.stringify(ledgerFixture(evidence), null, 2)}\n`);
  const result = runCLI(directory, [
    'report', '--input', evidencePath, '--ledger', ledgerPath, '--output', path.join(directory, 'report.md'),
  ]);
  assert.notEqual(result.status, 0);
  assert.match(result.stderr, /integrity hash mismatch/);
});

test('report permits repeated --input only for distinct repository captures', (t) => {
  const { directory, output } = completeEvidence(t);
  const result = runCLI(directory, [
    'report', '--input', output, '--input', output,
    '--ledger', output, '--output', path.join(directory, 'report.md'),
  ]);
  assert.notEqual(result.status, 0);
  assert.match(result.stderr, /at most one evidence capture per repository/);
});
