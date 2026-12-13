const assert = require('node:assert/strict');
const { execFileSync } = require('node:child_process');
const { createHash } = require('node:crypto');
const fs = require('node:fs');
const path = require('node:path');
const test = require('node:test');
const { pathToFileURL } = require('node:url');

const root = path.resolve(__dirname, '../..');
const casting = '.squad/casting';
const files = ['registry.json', 'history.json', 'registry-history.commit.json'];
const read = (file) => fs.readFileSync(path.join(root, file), 'utf8');

function assertPair(directory) {
  const manifest = JSON.parse(fs.readFileSync(path.join(directory, files[2]), 'utf8'));
  for (const [file, key] of [['registry.json', 'registry'], ['history.json', 'history']]) {
    const bytes = fs.readFileSync(path.join(directory, file));
    assert.equal(createHash('sha256').update(bytes).digest('hex'), manifest[`${key}_sha256`]);
    const state = JSON.parse(bytes);
    assert.equal(state.transaction_id, manifest.transaction_id);
    assert.equal(state[key === 'registry' ? 'revision' : 'registry_revision'], manifest.registry_revision);
  }
}

test('casting pair matches its committed transaction and byte hashes', () => {
  assertPair(path.join(root, casting));
});

test('all 16 role models agree across config, active charters and roster', () => {
  const config = JSON.parse(read('.squad/config.json'));
  const roster = read('.squad/team.md');
  assert.equal(Object.keys(config.agentModelOverrides).length, 16);
  for (const [member, model] of Object.entries(config.agentModelOverrides)) {
    const charter = `.squad/agents/${member}/charter.md`;
    assert.ok(read(charter).includes(model), `${charter}: missing ${model}`);
    const row = roster.split('\n').find((line) => line.includes(`\`${charter}\``));
    assert.ok(row?.includes(`\`${model}\``), `${member}: roster model mismatch`);
  }
  const policy = read('.squad/model-policy.md');
  assert.match(policy, /Squad delegation:\*\* use `agent_type` `Squad` and explicit model\s+`hydrafusion`\. If the host rejects `hydrafusion`, retry with explicit\s+`mai-code-2`/);
  assert.match(policy, /authors \(`mai-code-2`, `mai-code-2-flash`, and related IDs\), use an available\s+`gpt-6\*` reviewer\. For every other author, prefer `hydrafusion-max`, then\s+`hydrafusion`, when available and not the author's exact model; otherwise use\s+`mai-code-2`/);
  assert.match(policy, /Never review with the author's exact model\./);
  assert.equal(config.defaultModel, 'hydrafusion');
  const allowed = new Set(['hydrafusion', 'hydrafusion-max', 'mai-code-2', 'mai-code-2-flash']);
  for (const [member, model] of Object.entries(config.agentModelOverrides)) {
    assert.ok(allowed.has(model), `${member}: ${model} is outside the Fusion/MAI policy`);
  }
  for (const file of ['.squad/team.md', '.squad/model-policy.md', '.squad/routing.md', '.squad/governance.md',
    '.github/copilot-instructions.md', 'meet-the-squad.md', 'docs/RELEASE-MEDIA.md', 'docs/templates/release-media-task.md',
    ...Object.keys(config.agentModelOverrides).map((member) => `.squad/agents/${member}/charter.md`)]) {
    const text = read(file).replace(/^- \*\*Team and models \(2026-10-15\)\*\*.*$/m, '');
    assert.doesNotMatch(text, /`gpt-[\w.-]+`|Preferred:\*\* gpt-|stop for a review-model decision/, file);
  }
  assert.match(read('.github/agents/squad.agent.md'), /SQUAD_COORDINATOR_CANARY_a8f3/);
});

test('Tess media ownership preserves role routing and generated capabilities', () => {
  const config = JSON.parse(read('.squad/config.json'));
  const registry = JSON.parse(read(`${casting}/registry.json`));
  assert.equal(registry.agents.tess.role, 'Release Media Producer');
  assert.equal(registry.agents.tess.status, 'active');
  assert.equal(config.agentModelOverrides.tess, 'hydrafusion');
  assert.equal(config.agentModelOverrides.danny, 'hydrafusion');
  assert.equal(config.agentModelOverrides.rusty, 'hydrafusion-max');
  assert.equal(config.agentModelOverrides.turk, 'hydrafusion-max');
  assert.equal(config.agentModelOverrides.saul, 'hydrafusion');
  assert.equal(config.agentModelOverrides.scribe, 'mai-code-2-flash');
  assert.equal(config.agentModelOverrides.rai, 'mai-code-2');
  assert.equal(config.taskModelOverrides, undefined);
  for (const file of ['.github/agents/squad.agent.md', '.squad/templates/squad.agent.md.template']) {
    const source = read(file);
    const capabilities = source.split('<!-- SQUAD:TEAM-CAPABILITIES:BEGIN -->')[1]
      .split('<!-- SQUAD:TEAM-CAPABILITIES:END -->')[0];
    assert.match(capabilities, /\| Tess \| Release Media Producer \|/);
    assert.match(capabilities, /\| Release media \/ capture \/ video exports \| Tess \|/);
    assert.match(source, /SQUAD_COORDINATOR_CANARY_a8f3/);
  }
  assert.match(read('.github/agents/squad.agent.md'),
    /Read `\.squad\/model-policy\.md` before selecting a model\.[\s\S]*?It overrides generic catalog guidance and provider boundaries\.[\s\S]*?For independent code review[\s\S]*?For bounded non-code review[\s\S]*?Never substitute the\s+author's exact model or identity\./);
  assert.match(read('.squad/agents/tess/charter.md'),
    /Adding this identity does not clear author\/reviewer lockouts/);
});

test('pinned Squad state tools reject static team files and casting writes', {
  skip: !process.env.SQUAD_SDK_READER && 'Set SQUAD_SDK_READER to the Squad 2.0.0 durable-registry.js',
}, async () => {
  const dist = path.resolve(path.dirname(path.resolve(process.env.SQUAD_SDK_READER)), '..');
  const { isMutableStateKey } = await import(pathToFileURL(path.join(dist, 'tools/index.js')).href);
  for (const key of ['team.md', 'routing.md', 'config.json', 'agents/rusty/charter.md',
    'casting/registry.json', 'casting/history.json', 'casting/registry-history.commit.json',
    'casting/policy.json', 'templates/squad.agent.md.template']) {
    assert.equal(isMutableStateKey(key), false, key);
  }
  for (const key of ['decisions.md', 'decisions/inbox/rusty-example.md', 'agents/rusty/history.md']) {
    assert.equal(isMutableStateKey(key), true, key);
  }
  const transactions = read('.squad/casting-transactions.md');
  assert.match(transactions, /source-branch configuration for every\s+state backend/);
  assert.doesNotMatch(transactions, /backend-supported\s+equivalent atomic paired transaction/);
});

test('CRLF casting files preserve the hash-bound pair', async (t) => {
  // Keep scratch state inside this checkout, including on native Windows runners.
  const scratch = fs.mkdtempSync(path.join(fs.realpathSync(root), '.squad-checkout-test-'));
  t.after(() => fs.rmSync(scratch, { recursive: true, force: true }));
  const source = path.join(scratch, 'source');
  const checkout = path.join(scratch, 'checkout');
  fs.mkdirSync(path.join(source, casting), { recursive: true });
  fs.mkdirSync(checkout);
  fs.copyFileSync(path.join(root, '.gitattributes'), path.join(source, '.gitattributes'));
  fs.writeFileSync(path.join(source, 'conversion-control.txt'), 'first\nsecond\n');
  for (const file of files) {
    fs.copyFileSync(path.join(root, casting, file), path.join(source, casting, file));
  }
  const git = (...args) => execFileSync('git', args, {
    cwd: source,
    encoding: 'utf8',
    stdio: ['ignore', 'pipe', 'pipe'],
  });
  git('init', '--quiet');
  git('-c', 'core.autocrlf=false', 'add', '.');
  git('-c', 'core.autocrlf=true', 'checkout-index', '--all', '--force',
    `--prefix=${checkout.replaceAll('\\', '/')}/`);
  assert.equal(fs.readFileSync(path.join(checkout, 'conversion-control.txt'), 'utf8'),
    'first\r\nsecond\r\n', 'control must prove Git performed CRLF conversion');
  const checkedCasting = path.join(checkout, casting);
  for (const file of files.slice(0, 2)) {
    assert.deepEqual(fs.readFileSync(path.join(checkedCasting, file)),
      fs.readFileSync(path.join(root, casting, file)));
  }
  assertPair(checkedCasting);

  // Emulate CRLF worktree bytes directly; text=auto heuristics vary for JSON.
  for (const file of files.slice(0, 2)) {
    const filePath = path.join(checkedCasting, file);
    const contents = fs.readFileSync(filePath, 'utf8').replace(/\r?\n/g, '\n');
    fs.writeFileSync(filePath, contents.replace(/\n/g, '\r\n'));
  }
  assert.match(fs.readFileSync(path.join(checkedCasting, 'registry.json'), 'utf8'), /\r\n/,
    'fixture must contain CRLF line endings');

  const transactionId = JSON.parse(read(`${casting}/${files[2]}`)).transaction_id;
  await t.test('pinned Squad SDK accepts CRLF files but rejects content corruption', {
    skip: !process.env.SQUAD_SDK_READER && 'Set SQUAD_SDK_READER to the Squad 2.0.0 durable-registry.js',
  }, async (sdkT) => {
    const reader = path.resolve(process.env.SQUAD_SDK_READER);
    const { readCastingRegistryPair } = await import(pathToFileURL(reader).href);
    const pair = readCastingRegistryPair(checkedCasting, 1);
    const { parseAgentProvenanceRegistry } = await import(
      pathToFileURL(path.join(path.dirname(reader), 'agent-provenance.js')).href);
    const provenance = parseAgentProvenanceRegistry(pair.registry);
    assert.equal(provenance.completeness, 'complete');
    assert.deepEqual(provenance.diagnostics, []);
    assert.equal(pair.transactionId, transactionId);

    // Any change beyond line endings still breaks the hash-bound pair.
    const registry = path.join(checkedCasting, 'registry.json');
    fs.writeFileSync(registry, `${fs.readFileSync(registry, 'utf8')} `);
    assert.throws(() => readCastingRegistryPair(checkedCasting, 1),
      /bytes do not match the stable commit manifest/);

    await sdkT.test('Git autocrlf converts casting JSON when attributes allow it', () => {
      // Squad 2.0 treats Git's CRLF worktree conversion as equivalent to canonical LF.
      fs.writeFileSync(path.join(source, '.gitattributes'),
        read('.gitattributes').split('\n').filter((line) =>
          !/^\.squad\/casting\/(?:registry|history|\*)\.json /.test(line)).join('\n'));
      git('-c', 'core.autocrlf=false', 'add', '.gitattributes');
      // Racily clean entries match by content, so --force alone may skip rewriting them.
      fs.rmSync(checkedCasting, { recursive: true, force: true });
      git('-c', 'core.autocrlf=true', 'checkout-index', '--all', '--force',
        `--prefix=${checkout.replaceAll('\\', '/')}/`);
      assert.match(fs.readFileSync(path.join(checkedCasting, 'registry.json'), 'utf8'), /\r\n/,
        'control must prove Git converted casting JSON without the LF rule');
      assert.equal(readCastingRegistryPair(checkedCasting, 1).transactionId, transactionId);
    });
  });
});
