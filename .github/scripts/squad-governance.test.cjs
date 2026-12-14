const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const test = require('node:test');

const root = fs.realpathSync(path.resolve(__dirname, '../..'));
const readRaw = (file) => fs.readFileSync(path.join(root, file));
const read = (file) => fs.readFileSync(path.join(root, file), 'utf8').replace(/\r\n/g, '\n');
const prose = (text) => text.replace(/\s+/g, ' ');
const charterFiles = [
  '.squad/agents/rai/charter.md',
  '.squad/templates/Rai-charter.md',
  '.squad/agents/fact-checker/charter.md',
  '.squad/templates/fact-checker-charter.md',
];
const policyFiles = [
  '.squad/rai/policy.md',
  '.squad/templates/rai-policy.md',
  '.squad/templates/fact-checker-policy.md',
];
const callerFiles = [
  '.squad/governance.md',
  '.github/skills/coordinator-init-mode/SKILL.md',
  '.github/skills/reviewer-protocol/SKILL.md',
  '.github/skills/agent-collaboration/SKILL.md',
];
const coordinatorFiles = [
  '.github/agents/squad.agent.md',
  '.squad/templates/squad.agent.md.template',
];
const budgets = {
  coordinator: 56000,
  decisionsPreamble: 2000,
  routing: 12000,
  governance: 5000,
  modelPolicy: 8000,
  sessionInit: 8000,
  spawn: 10000,
  worktree: 8000,
  responseMode: 6000,
  config: 1000,
  team: 5000,
  castingRegistry: 5000,
  ceremonies: 3000,
  coldStartInstructions: 107000,
  requiredDefaultDispatch: 117000,
  optionalReferences: {
    '.squad/templates/coordinator-session-reference.md': 12000,
    '.squad/templates/history-reference.md': 2000,
    '.squad/templates/casting-lifecycle-reference.md': 10000,
    '.squad/templates/specialist-gates-reference.md': 11000,
    '.squad/templates/model-selection-reference.md': 22000,
    '.squad/templates/ceremony-reference.md': 4500,
    '.squad/templates/after-agent-reference.md': 7000,
  },
};
const decisionsArchive = '.squad/decisions/archive/2026-12-13-decisions.md';
const decisionsArchiveHash =
  '7d4a2afc7b4d0dd0b705d98b6e033b2d14a5f6ffab467528b9597be6afeb3b32';
const acceptedDecisionsHeading = '## Accepted decisions';
const capabilitiesHash =
  '854bb1aa44d1e9b3b193e6801648ab50e70a1f75cc8f2afc5f863660689618f2';
const lfBytes = (file) => Buffer.from(readRaw(file).toString('utf8').replace(/\r\n/g, '\n'));
const coldStartInstructionFiles = [
  coordinatorFiles[0],
  '.squad/routing.md',
  '.squad/governance.md',
  '.squad/model-policy.md',
  '.squad/templates/session-init-reference.md',
  '.squad/templates/spawn-reference.md',
  '.squad/templates/worktree-reference.md',
  '.github/skills/coordinator-response-mode/SKILL.md',
];
const fixedStartupDataFiles = [
  '.squad/config.json',
  '.squad/team.md',
  '.squad/casting/registry.json',
  '.squad/ceremonies.md',
];

function decisionsPreamble(text) {
  const normalized = text.toString('utf8').replace(/\r\n/g, '\n');
  const matches = [...normalized.matchAll(/^## Accepted decisions$/gm)];
  assert.equal(matches.length, 1,
    'decisions.md must contain exactly one anchored Accepted decisions boundary');
  return normalized.slice(0, matches[0].index);
}

function assertClearance(text) {
  const source = prose(text);
  assert.match(source,
    /After successful focused rereview.*independently corrected revision.*may issue approval\/PASS/);
  assert.match(source, /not native repository approval, merge or publishing authority/);
  assert.doesNotMatch(source, /(?:or |not )approve the immediate revision/);
}

function assertPersistence(text) {
  const source = prose(text);
  assert.match(source, /Charter output\/persistence restrictions take precedence/);
  assert.match(source, /[Rr]eturn findings in the current review response/);
  assert.match(source,
    /[Oo]nly an authorized coordinator or Scribe handles required persistence under the current state contract/);
  assert.doesNotMatch(source,
    /findings .*are logged|Decisions that affect other agents go to|Justification logged to|Each agent's `history.md` starts/);
}

function assertCharter(text) {
  const source = prose(text);
  assertClearance(text);
  for (const pattern of [
    /no automatic/, /selected.*gate/,
    /does not implement, advise, or pair on the immediate revision/,
    /different qualified revision owner, neither the locked-out author nor the rejecting gate/,
    /original author remains locked out throughout that revision cycle/,
    /[Rr]eturn findings and review verdicts in the current review response/,
    /Do not create histories, audit trails, verification logs, proposals, or decision-inbox entries/,
    /Only an authorized coordinator or Scribe handles required persistence under the current state contract/,
  ]) assert.match(source, pattern);
}

function assertPolicy(text) {
  const source = prose(text);
  assertClearance(text);
  assertPersistence(text);
  for (const pattern of [
    /on request|on-demand/, /selected.*gate/,
    /different qualified revision owner/, /locked-out author/, /rejecting gate/,
    /does not implement, pair on, or advise the immediate revision/,
    /concrete counter-evidence/, /violated requirement/, /affected scope/,
  ]) assert.match(source, pattern);
  assert.doesNotMatch(source, /spawned automatically|runs in background by default|blocking by default/);
}

function assertStateOwnership(text) {
  assertPersistence(text);
  const row = (file) => text.split('\n').find((line) => line.startsWith(`| \`${file}\` |`));
  for (const member of ['rai', 'fact-checker']) {
    for (const file of ['policy.md', 'audit-trail.md']) {
      const cells = row(`.squad/${member}/${file}`).split('|');
      assert.match(cells[3], /Coordinator/);
      assert.doesNotMatch(cells[3], /append only|propose updates via decisions inbox/);
      if (file === 'audit-trail.md') {
        assert.match(cells[2], /no routine reviewer logging/);
        assert.match(cells[3], /Scribe.*only when the current state contract requires persistence/);
      }
    }
  }
  assert.match(row('.squad/agents/{name}/history.md').split('|')[3], /only where charter permits/);
}

function assertRejectionPolicy(text) {
  const policy = prose(text.split('## Integration with Reviewer Rejection Protocol')[1] || '');
  for (const pattern of [
    /Squad only/, /ordinary Copilot work/,
    /concrete counter-evidence/, /violated requirement/, /affected scope/,
    /minimum condition for approval/, /different qualified revision owner/,
    /not the locked-out author or the rejecting gate/,
    /does not implement, pair on, or advise the immediate revision/,
    /Focused rereview/, /blockers, delta, and regressions/,
  ]) assert.match(policy, pattern);
  assert.doesNotMatch(policy, /usually the agent that produced|Pair mode|revise with grounding/i);
}

function assertDirectiveContract(core, reference) {
  const coordinator = prose(core);
  assert.match(coordinator, /Directive trigger.*always evaluate before routing/i);
  assert.match(coordinator, /from now on/i);
  assert.match(coordinator, /directive-only messages and mixed directive-plus-work messages/i);
  assert.match(coordinator, /Ordinary work requests, factual questions.*route normally/i);
  assert.match(coordinator,
    /\.squad\/templates\/coordinator-session-reference\.md.*follow `### Directive Capture` before routing/i);
  assert.match(reference, /^### Directive Capture$/m);
  assert.match(reference, /\*\*When you detect a directive:\*\*/);
  assert.match(reference, /If the message ALSO contains a work request, route that work normally after capturing/);
  assert.match(reference, /directive-only and requires no repository change, no agent spawn is needed/);
  assert.match(reference, /governed runtime memory tools/);
  assert.match(reference, /Never create a local or gitignored Markdown proposal/);
  assert.match(reference, /without pretending it was persisted/);
}

function assertPreferenceContract(core, reference, spawn) {
  const trigger = prose(core);
  assert.match(trigger, /Reasoning\/context dispatch check/i);
  assert.match(trigger, /Before every ordinary spawn/i);
  assert.match(trigger, /persistent `\.squad\/config\.json` overrides\/defaults/i);
  assert.match(trigger, /current session directive/i);
  assert.match(trigger, /selected charter `## Model` metadata/i);
  assert.match(trigger,
    /If any reasoning\/context value applies, load .*model-selection-reference\.md.* before spawning/i);
  assert.match(trigger, /Explicit set, clear, or query loads it before answering or spawning/i);
  assert.match(trigger, /even in a fresh session/i);
  assert.match(trigger, /A saved preference never waits for the user to repeat it/i);
  assert.match(trigger, /supported spawn params, preserving the model exactly/i);
  assert.match(trigger, /if no source applies, skip the full on-demand read/i);
  assert.match(trigger, /inventing no keys/i);
  for (const [heading, fields] of [
    ['## Per-Agent Reasoning Effort', [
      'agentReasoningEffortOverrides.{agentName}',
      'defaultReasoningEffort',
      'reasoning_effort',
    ]],
    ['## Per-Agent Context Tier', [
      'agentContextTierOverrides.{agentName}',
      'defaultContextTier',
      'context_tier',
    ]],
  ]) {
    assert.match(reference, new RegExp(`^${heading.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')}$`, 'm'));
    const section = prose(reference.split(heading)[1].split(/\n## /)[0]);
    for (const field of fields) assert.ok(section.includes(field), `${heading}: ${field}`);
    assert.match(section, /same selected model/i);
    assert.match(section, /A query asks for the effective preference and provenance only/);
    assert.match(section, /per-agent value/);
    assert.match(section, /remove the saved default and agent-specific/i);
    assert.match(section, /ordinary dispatch/i);
    assert.match(section, /without requiring the user to repeat a saved preference/i);
    assert.match(section, /supported CLI `task` parameter/i);
    assert.match(section, /prompt text does not pretend to enforce a host parameter/i);
  }
  assert.match(spawn, /reasoning_effort: "\{resolved_reasoning_effort\}".*if set/);
  assert.match(spawn, /context_tier: "\{resolved_context_tier\}".*if set/);
}

function assertReviewDispatchContract(core, policy) {
  const source = prose(core);
  policy = prose(policy).replaceAll('**', '');
  assert.match(source, /Read `\.squad\/model-policy\.md` before selecting a model/);
  assert.match(policy, /Code review:.*MAI-family/i);
  assert.match(policy, /Non-code review: Saul's bounded editorial review uses `mai-code-2`/);
  assert.match(policy, /Rai and Fact Checker use `mai-code-2`/);
  assert.match(policy, /MAI-author exception above.*applies to all three/i);
  assert.match(source, /For independent code review, MAI authors require an available `gpt-6\*` reviewer/);
  assert.match(source,
    /every other author uses `hydrafusion-max`, then `hydrafusion`, then `mai-code-2`/);
  assert.match(source,
    /For bounded non-code review, Saul, Rai, and Fact Checker use `mai-code-2` for non-MAI authors/);
  assert.match(source, /the MAI-author exception requires `gpt-6\*` for all three/);
  assert.match(source, /Never substitute the author's exact model or identity/);
}

function assertResponseDispatchContract(response) {
  const source = prose(response);
  assert.match(source,
    /Before every actual spawn, including Lightweight read-only `explore`, read `\.squad\/model-policy\.md` before selecting a model/);
  assert.match(source,
    /Inspect the selected charter's `## Model` metadata \(not its full contents unless the task needs more\)/);
  assert.match(source,
    /`\.squad\/config\.json` overrides\/defaults, and current session directives/);
  assert.match(source, /on demand for each spawn; a saved preference still applies in a fresh session/);
  assert.match(source,
    /When reasoning\/context values apply, load .*model-selection-reference\.md/);
  assert.match(source, /keeping the selected model exact/);
  assert.match(source,
    /On CLI `task`, forward only supported parameters: `model`.*`reasoning_effort`.*`context_tier`/);
  assert.match(source,
    /another host, forward only parameters.*report unsupported.*prompt text enforces them/);
  assert.match(source, /Standard and Lightweight use this same mechanism/);
  assert.match(source, /Do not omit the `## Model` metadata inspection above/);
  const lightweight = response.split('## Lightweight Spawn Template')[1];
  for (const parameter of ['model', 'reasoning_effort', 'context_tier']) {
    assert.match(lightweight, new RegExp(`^${parameter}: "`, 'm'), parameter);
  }
  assert.match(lightweight, /^  WORKTREE_PATH: \{worktree_path\}$/m);
  assert.match(lightweight, /^  WORKTREE_MODE: \{true\|false\}$/m);
  assert.match(lightweight, /^  STATE_BACKEND: \{state_backend\}$/m);
  const worktreeBlock = lightweight.match(
    /  \{% if WORKTREE_MODE %\}([\s\S]*?)  \{% endif %\}/);
  assert.ok(worktreeBlock, 'Lightweight worktree protection must be conditional');
  assert.match(worktreeBlock[1], /Dedicated worktree at `\{WORKTREE_PATH\}`/);
  assert.match(worktreeBlock[1], /do not switch branches/);
  assert.doesNotMatch(lightweight.replace(worktreeBlock[0], ''), /do not switch branches/i);
  assert.match(lightweight, /read-only queries.*agent_type: "explore".*same resolved/s);
}

test('installed Squad help distinguishes coordinator and host-dependent menu invocation', () => {
  const validate = (text) => {
    assert.match(text, /Squad coordinator agent and the separate squad menu skill/);
    assert.match(text, /host-dependent/);
    assert.match(text, /\.github\/skills\/squad\/SKILL\.md/);
    assert.doesNotMatch(text,
      /squad-commands|\.copilot\/skills|Squad is not a skill|slash command also does not exist/);
  };
  const help = read('.github/skills/squad-help/SKILL.md');
  validate(help);
  assert.throws(() => validate(`${help}\nSquad is not a skill.`), assert.AssertionError);
  assert.throws(() => validate(help.replaceAll('host-dependent', 'universally unsupported')),
    assert.AssertionError);
  assert.throws(() => validate(help.replaceAll('/squad/SKILL.md', '/squad-commands/SKILL.md')),
    assert.AssertionError);
  const menu = read('.github/skills/squad/SKILL.md');
  assert.match(menu, /^name: squad$/m);
  assert.match(menu, /^user-invocable: true$/m);
  assert.match(menu, /Host-dependent invocation/);
  for (const file of ['.github/agents/squad.agent.md', '.squad/templates/squad.agent.md.template']) {
    assert.match(prose(read(file)),
      /Where the host exposes user-invocable skills as commands, use `\/squad`; otherwise use the natural-language menu triggers/);
  }
});

test('delegated Scribe merges preserve Coordinator acceptance and decision-only output', () => {
  const authority = (text) => {
    const source = prose(text).replaceAll('**', '');
    assert.match(source, /Coordinator alone accepts decisions/);
    assert.match(source,
      /only the Coordinator or a coordinator-delegated Scribe may record already-accepted decisions/);
    assert.doesNotMatch(source, /Only Squad \(Coordinator\).*records accepted decisions/);
  };
  const prompt = (text) => {
    const source = prose(text);
    assert.match(source, /ACCEPTED_DECISIONS: \{inbox IDs already accepted by the Coordinator\}/);
    assert.match(source, /Coordinator alone accepts decisions/);
    assert.match(source, /Without explicit delegation and accepted inbox IDs, stop without writes/);
    assert.match(source, /Merge only ACCEPTED_DECISIONS/);
    assert.match(source, /Return the merge result to the Coordinator/);
    assert.match(source, /do not create logs or update specialist histories/i);
    assert.doesNotMatch(source,
      /ORCHESTRATION LOG:|SESSION LOG:|CROSS-AGENT:|HISTORY SUMMARIZATION|DECISIONS ARCHIVE|Write `(?:orchestration-log|log)\/|Append .*history\.md/i);
  };
  const skill = read('.github/skills/coordinator-source-of-truth/SKILL.md');
  authority(skill);
  const ledger = (text) => {
    const row = text.split('\n').find((line) => line.startsWith('| `.squad/decisions.md` |'));
    assert.match(row.split('|')[3], /Coordinator or coordinator-delegated Scribe/);
    assert.match(row.split('|')[3], /already-accepted decisions only, append only/);
  };
  ledger(skill);
  const row = skill.split('\n').find((line) => line.startsWith('| `.squad/decisions.md` |'));
  const noDelegate = row.replace('Coordinator or coordinator-delegated Scribe', 'Coordinator only');
  assert.throws(() => ledger(skill.replace(row, noDelegate)), assert.AssertionError);
  assert.throws(() => authority(skill.replace('coordinator-delegated Scribe may record',
    'Coordinator alone may record')), assert.AssertionError);
  for (const file of ['.github/agents/squad.agent.md', '.squad/templates/squad.agent.md.template']) {
    const source = read(file);
    const hierarchy = source.split('## Source of Truth Hierarchy')[1]
      .split('## Casting & Persistent Naming')[0];
    authority(hierarchy);
    assert.throws(() => authority(hierarchy.replace('coordinator-delegated Scribe may record',
      'Coordinator alone may record')), assert.AssertionError);
    assert.match(source, /\.squad\/templates\/after-agent-reference\.md/);
    assert.match(source, /Scribe only to merge explicit coordinator-accepted decision IDs/);
  }
  for (const file of ['.squad/agents/scribe/charter.md', '.squad/templates/scribe-charter.md']) {
    const source = prose(read(file));
    assert.match(source, /Coordinator alone accepts decisions/);
    assert.match(source, /without them, stop without writes and leave proposals untouched/i);
  }
  const reference = read('.squad/templates/after-agent-reference.md');
  assert.match(prose(reference),
    /only for an explicit Coordinator delegation of already-accepted durable decisions/);
  assert.doesNotMatch(reference, /Only if agents ran or inbox has files|model: "claude-/);
  const spawn = reference.split('prompt: |')[1].split('```')[0];
  prompt(spawn);
  for (const [before, after] of [
    ['Merge only ACCEPTED_DECISIONS', 'Merge every inbox proposal'],
    ['Without explicit delegation and accepted', 'Without checking delegation or accepted'],
    ['Return the merge result to the Coordinator', 'Write a durable health report'],
  ]) {
    assert.ok(spawn.includes(before));
    assert.throws(() => prompt(spawn.replace(before, after)), assert.AssertionError);
  }
  for (const forbidden of [
    'ORCHESTRATION LOG: Write `orchestration-log/session.md`.',
    'SESSION LOG: Write `log/session.md`.',
    'CROSS-AGENT: Append specialist history.md.',
    'HISTORY SUMMARIZATION [HARD GATE].',
    'DECISIONS ARCHIVE [HARD GATE].',
  ]) assert.throws(() => prompt(`${spawn}\n${forbidden}`), assert.AssertionError);
  const archive = prose(reference.split('### Coordinator-only archival reference')[1] || '');
  assert.match(archive,
    /For non-local storage, checkout tracking is not a persistence requirement: do not run this Git gate/);
  assert.match(archive,
    /require a successful persistence acknowledgement, and re-read the destination through that backend before removing any source entries/);
});

test('delegated merge requirements resolve active rules and current-head evidence', () => {
  assert.match(read('.squad/governance.md'),
    /Repository merge requirements remain in `\.github\/PR_REQUIREMENTS\.md`/);
  assert.match(read('AGENTS.md'), /^## CI\/CD$/m);
  assert.match(read('AGENTS.md'), /gh api repos\/microsoft\/waza\/rules\/branches\/main/);
  const good = read('.github/PR_REQUIREMENTS.md');
  const validate = (text) => {
    const source = prose(text);
    assert.match(source, /AGENTS\.md#cicd/);
    assert.match(source, /gh api repos\/microsoft\/waza\/rules\/branches\/main/);
    assert.match(source, /status contexts and enforced integration IDs to actual check runs/);
    assert.match(source, /passing applicable checks on the current PR head/);
    assert.match(source, /After any source or base update, refresh the head, checks, and review evidence/);
    assert.match(source, /approval override never waives failing checks or unresolved work/);
    assert.doesNotMatch(source, /Build and Test Go Implementation|Lint Go Code/);
  };
  validate(good);
  for (const [before, after] of [
    ['gh api repos/microsoft/waza/rules/branches/main', 'use the copied workflow names'],
    ['current PR head', 'an earlier PR head'],
    ['approval override never waives failing', 'approval override waives failing'],
  ]) {
    assert.ok(good.includes(before));
    assert.throws(() => validate(good.replace(before, after)), assert.AssertionError);
  }
  assert.throws(() => validate(`${good}\nRequire Build and Test Go Implementation.`),
    assert.AssertionError);
});

test('actual Init Mode seeds governance-aligned Fact Checker charter and review policies', (t) => {
  const init = read('.github/skills/coordinator-init-mode/SKILL.md');
  const seeds = [...init.matchAll(/`([^`]+)` is seeded from `([^`]+)`/g)]
    .map((match) => ({ destination: match[1], template: match[2] }));
  assert.deepEqual(seeds, [
    { destination: '.squad/agents/rai/charter.md', template: 'Rai-charter.md' },
    { destination: '.squad/rai/policy.md', template: 'rai-policy.md' },
    { destination: '.squad/agents/fact-checker/charter.md', template: 'fact-checker-charter.md' },
    { destination: '.squad/fact-checker/policy.md', template: 'fact-checker-policy.md' },
  ]);
  assert.match(prose(init), /Waza reviewer seeding override \(Squad only\)/);
  assert.match(init, /not pristine upstream replacements/);
  assert.match(init, /Ordinary Copilot work does/);
  const scratch = fs.mkdtempSync(path.join(root, '.squad-governance-test-'));
  t.after(() => fs.rmSync(scratch, { recursive: true, force: true }));
  for (const { destination, template } of seeds) {
    assert.ok(fs.readdirSync(path.join(root, '.squad/templates')).includes(template),
      `case-exact tracked template: ${template}`);
    const source = path.join(root, '.squad/templates', template);
    const target = path.join(scratch, destination);
    fs.mkdirSync(path.dirname(target), { recursive: true });
    fs.copyFileSync(source, target);
    assert.deepEqual(fs.readFileSync(target), fs.readFileSync(source));
  }
  const seededPolicy = fs.readFileSync(path.join(scratch, '.squad/fact-checker/policy.md'), 'utf8');
  assertRejectionPolicy(seededPolicy.replace(/\r\n/g, '\n'));
  const activeCharter = read('.squad/agents/fact-checker/charter.md');
  const seededCharter = fs.readFileSync(path.join(scratch, '.squad/agents/fact-checker/charter.md'), 'utf8');
  const activation = (text) => prose(text.split('## Activation')[1].split('## Output')[0]).trim();
  assert.equal(activation(seededCharter), activation(activeCharter));
  for (const member of ['rai', 'fact-checker']) {
    const seeded = fs.readFileSync(path.join(scratch, `.squad/agents/${member}/charter.md`), 'utf8');
    const active = read(`.squad/agents/${member}/charter.md`);
    assertCharter(seeded);
    assertCharter(active);
    const output = (text) => prose(text.split('## Output')[1].split('## Boundaries')[0]).trim();
    assert.equal(output(seeded), output(active));
    assert.equal(activation(seeded), activation(active));
    const policy = fs.readFileSync(path.join(scratch, `.squad/${member}/policy.md`), 'utf8');
    assertPolicy(policy);
  }
  assert.match(prose(read('.squad/governance.md')),
    /different qualified revision owner.*does not implement, pair on, or advise.*focused rereview/);
  assert.match(prose(fs.readFileSync(path.join(scratch, '.squad/rai/policy.md'), 'utf8')),
    /different qualified revision owner.*not the locked-out author or rejecting gate.*concrete counter-evidence.*does not implement, pair on, or advise.*focused rereview/);
});

test('reviewer consistency matrix covers active and seeded roles, policies, gates, outputs and callers', (t) => {
  for (const file of charterFiles) assertCharter(read(file));
  for (const file of policyFiles) assertPolicy(read(file));
  for (const file of [...policyFiles, ...callerFiles]) {
    const text = read(file);
    assertClearance(text);
    assertPersistence(text);
    assert.match(prose(text), /different qualified revision owner/, file);
    assert.match(prose(text), /ordinary Copilot work|ordinary Copilot workflow/i, file);
  }
  for (const file of ['.github/agents/squad.agent.md', '.squad/templates/squad.agent.md.template']) {
    const source = read(file);
    const role = source.split('## Bounded Rai and Fact Checker Gates')[1]
      .split('## PRD Mode')[0];
    assertClearance(role);
    assertPersistence(role);
    assert.match(prose(role), /Activate only on explicit request or as a deliberately selected bounded gate/);
    assert.doesNotMatch(role, /spawned automatically|runs in background by default|auto-trigger|audit-trail\.md|history\.md|inbox\/fact-checker-/);
    assert.match(prose(role), /ordinary Copilot work/);
    t.diagnostic(`${file}: bounded gate and output ownership are retained in core`);
  }
  const specialist = read('.squad/templates/specialist-gates-reference.md');
  for (const [start, end] of [
    ['## Rai — RAI Reviewer', '## Fact Checker —'],
    ['## Fact Checker —', '---'],
  ]) {
    const role = specialist.split(start)[1].split(end)[0];
    assertClearance(role);
    assertPersistence(role);
    assert.match(prose(role), /on request or selection as a bounded gate, never automatic review/);
  }
  const protocol = prose(read('.github/skills/reviewer-protocol/SKILL.md'));
  assert.match(protocol, /locked-out author may NOT contribute.*not as a co-author, advisor, or pair/);
  assert.match(protocol, /Quality Engineer reviews v2 → approves/);
  assertStateOwnership(read('.github/skills/coordinator-source-of-truth/SKILL.md'));
  t.diagnostic(`Consistency matrix: ${charterFiles.length} active/template charters, ${policyFiles.length} policies, ${callerFiles.length} callers, explicit state ownership and both coordinator role sections`);
});

test('reviewer contracts reject permanent gate lockout, self-revision, authoring and forbidden persistence', () => {
  for (const file of charterFiles) {
    const good = read(file);
    for (const [before, after] of [
      ['may issue approval/PASS', 'must never approve the immediate revision'],
      ['does not implement, advise, or pair on', 'implements, advises, and pairs on'],
      ['neither the locked-out author\nnor the rejecting gate', 'including the locked-out author or rejecting gate'],
      ['original author remains locked out', 'original author may self-revise'],
      ['Do not create histories,\naudit trails, verification logs, proposals, or decision-inbox entries.',
        'Create histories, audit trails and decision-inbox entries.'],
      ['not native repository approval, merge or publishing authority', 'native repository approval and merge authority'],
    ]) {
      assert.ok(good.includes(before), `${file}: negative control source`);
      assert.throws(() => assertCharter(good.replace(before, after)), assert.AssertionError);
    }
  }
  for (const file of policyFiles) {
    const good = read(file);
    assertPolicy(good);
    for (const [before, after] of [
      ['Charter output/persistence restrictions take precedence', 'Policy overrides charter output restrictions'],
      ['Only an authorized coordinator or Scribe handles required persistence', 'Reviewer must write audit trails and decision-inbox entries'],
    ]) {
      assert.ok(good.includes(before), file);
      assert.throws(() => assertPersistence(good.replace(before, after)), assert.AssertionError);
    }
    assert.throws(() => assertPersistence(`${good}\nAll findings are logged by Fact Checker.`),
      assert.AssertionError);
    assert.throws(() => assertPolicy(`${good}\nReviewer runs in background by default.`),
      assert.AssertionError);
  }
  const ownership = read('.github/skills/coordinator-source-of-truth/SKILL.md');
  assertStateOwnership(ownership);
  for (const member of ['rai', 'fact-checker']) {
    for (const file of ['policy.md', 'audit-trail.md']) {
      const row = ownership.split('\n').find((line) => line.startsWith(`| \`.squad/${member}/${file}\` |`));
      const cells = row.split('|');
      const bad = row.replace(cells[3], ` ${member} (append only) `);
      assert.throws(() => assertStateOwnership(ownership.replace(row, bad)), assert.AssertionError);
    }
  }
  assert.throws(() => assertStateOwnership(ownership.replace('only where charter permits', 'always')),
    assert.AssertionError);
});

test('source contract rejects re-admitted authors, reviewer pairing and missing rejection evidence', () => {
  const good = read('.squad/templates/fact-checker-policy.md');
  assertRejectionPolicy(good);
  for (const [before, after] of [
    ['different qualified revision owner', 'original author'],
    ['does not implement, pair on, or advise', 'pairs on and implements'],
    ['concrete counter-evidence', 'unsupported assertions'],
  ]) {
    assert.ok(good.includes(before));
    assert.throws(() => assertRejectionPolicy(good.replace(before, after)), assert.AssertionError);
  }
});

test('active and delivered rejection callers preserve independent ownership and focused rereview', () => {
  for (const file of [
    '.github/agents/squad.agent.md',
    '.squad/templates/squad.agent.md.template',
    '.github/skills/reviewer-protocol/SKILL.md',
    '.github/skills/agent-collaboration/SKILL.md',
    '.squad/templates/rai-policy.md',
    '.squad/templates/workflow-wiring-guide.md',
    '.squad/templates/workflow-wiring-appendix-a-code-reviewer.md',
    '.squad/templates/issue-lifecycle.md',
  ]) {
    const text = prose(read(file));
    assert.match(text, /different qualified revision owner/, file);
    assert.match(text, /concrete counter-evidence/, file);
    assert.match(text, /focused rereview/i, file);
    assert.doesNotMatch(text,
      /original author addresses feedback|\{Author\} revises|Pair mode|pair-mode guidance|enters pair mode/i, file);
  }
});

test('closed v0.40.0 media task is history while per-release readiness gates remain', () => {
  const media = prose(read('docs/RELEASE-MEDIA.md'));
  const tess = prose(read('.squad/agents/tess/charter.md'));
  assert.match(media, /\[issue #783\]\(https:\/\/github\.com\/microsoft\/waza\/issues\/783\), was closed as not planned/);
  assert.match(media, /no v0\.40\.0 media deliverable exists or is pending/);
  assert.match(media, /Every later release still uses the per-release task and readiness gates/);
  assert.match(media, /## Readiness handoff/);
  for (const text of [media, tess]) {
    assert.doesNotMatch(text, /planning target is v0\.40\.0|currently unassigned|capture explicitly deferred|v0\.40\.0 capture remains deferred/);
  }
  assert.match(tess, /claim any release ready while its scoped work is incomplete/);
  assert.match(tess, /\(#783\) was closed as not planned; it is history, not pending work/);
});

test('streamlined coordinator keeps the complete default dispatch closure bounded', (t) => {
  const validate = (core, index) => {
    assert.ok(Buffer.byteLength(core) <= budgets.coordinator,
      `coordinator exceeds ${budgets.coordinator} bytes`);
    const preamble = decisionsPreamble(index);
    assert.ok(Buffer.byteLength(preamble) <= budgets.decisionsPreamble,
      `decisions preamble exceeds ${budgets.decisionsPreamble} bytes`);
    for (const token of [
      'SQUAD_COORDINATOR_CANARY_HEAD_b7d2',
      'SQUAD_COORDINATOR_CANARY_a8f3',
      'state-backend handshake',
      '.squad/casting-transactions.md',
      'concrete counter-evidence',
      'max-3-cycle status',
    ]) assert.ok(core.includes(token), `missing safety hook: ${token}`);
    for (const reference of [
      '.squad/templates/coordinator-session-reference.md',
      '.squad/templates/history-reference.md',
      '.squad/templates/casting-lifecycle-reference.md',
      '.squad/templates/specialist-gates-reference.md',
    ]) assert.ok(core.includes(reference), `missing concrete reference: ${reference}`);
    assert.match(preamble, /historical ledger/);
    assert.match(preamble, /governance.*model policy.*routing/s);
    assert.ok(preamble.includes(decisionsArchiveHash.toUpperCase()));
  };
  const active = readRaw(coordinatorFiles[0]);
  const template = readRaw(coordinatorFiles[1]);
  const index = read('.squad/decisions.md');
  validate(active, index);
  validate(template, index);
  assert.throws(() => validate(Buffer.concat([active,
    Buffer.from('x'.repeat(budgets.coordinator))]), index), assert.AssertionError);
  assert.throws(() => validate(active.toString('utf8').replace(
    '.squad/templates/history-reference.md',
    '.squad/templates/missing-reference.md'), index), assert.AssertionError);
  const acceptedEntry = `### 2026-12-13: Preserve ordinary Scribe appends

**By:** Coordinator

**Decision:** ${'Detailed accepted decision body. '.repeat(80)}
`;
  const populatedIndex = `${index}\n${acceptedEntry}`;
  assert.ok(Buffer.byteLength(populatedIndex) > budgets.decisionsPreamble);
  validate(active, populatedIndex);
  assert.throws(() => validate(active, index.replace(
    acceptedDecisionsHeading,
    `${'x'.repeat(budgets.decisionsPreamble)}\n${acceptedDecisionsHeading}`)),
  { name: 'AssertionError', message: new RegExp(
    `decisions preamble exceeds ${budgets.decisionsPreamble} bytes`) });
  assert.throws(() => validate(active, index.replace(acceptedDecisionsHeading, '')),
    { name: 'AssertionError', message: /exactly one anchored Accepted decisions boundary/ });
  assert.throws(() => validate(active,
    `${index}\n${acceptedDecisionsHeading}\n`),
  { name: 'AssertionError', message: /exactly one anchored Accepted decisions boundary/ });

  const fixedCaps = [
    [coordinatorFiles[0], budgets.coordinator],
    ['.squad/routing.md', budgets.routing],
    ['.squad/governance.md', budgets.governance],
    ['.squad/model-policy.md', budgets.modelPolicy],
    ['.squad/templates/session-init-reference.md', budgets.sessionInit],
    ['.squad/templates/spawn-reference.md', budgets.spawn],
    ['.squad/templates/worktree-reference.md', budgets.worktree],
    ['.github/skills/coordinator-response-mode/SKILL.md', budgets.responseMode],
    ['.squad/config.json', budgets.config],
    ['.squad/team.md', budgets.team],
    ['.squad/casting/registry.json', budgets.castingRegistry],
    ['.squad/ceremonies.md', budgets.ceremonies],
  ];
  for (const [file, cap] of fixedCaps) {
    assert.ok(lfBytes(file).byteLength <= cap, `${file} exceeds ${cap} LF bytes`);
  }
  const coldStartLf = coldStartInstructionFiles
    .reduce((sum, file) => sum + lfBytes(file).byteLength, 0);
  const dispatchBytes = (fixedFiles, overrides = new Map()) => {
    assert.ok(fixedFiles.includes('.squad/ceremonies.md'),
      'fixed default dispatch inventory omits .squad/ceremonies.md');
    const fixed = fixedFiles.reduce((sum, file) => {
      const contents = overrides.has(file) ? overrides.get(file) : readRaw(file);
      const normalized = contents.toString('utf8').replace(/\r\n/g, '\n');
      return sum + Buffer.byteLength(normalized);
    }, 0);
    const overall = coldStartLf + fixed;
    assert.ok(overall <= budgets.requiredDefaultDispatch,
      `required default dispatch closure exceeds ${budgets.requiredDefaultDispatch} LF bytes`);
    return { fixed, overall };
  };
  const measuredDispatch = dispatchBytes(fixedStartupDataFiles);
  const fixedStartupLf = measuredDispatch.fixed;
  const defaultDispatchLf = measuredDispatch.overall;
  assert.throws(() => dispatchBytes(
    fixedStartupDataFiles.filter((file) => file !== '.squad/ceremonies.md')),
  /omits \.squad\/ceremonies\.md/);
  const ceremonyGrowth = budgets.requiredDefaultDispatch - defaultDispatchLf + 1;
  assert.throws(() => dispatchBytes(fixedStartupDataFiles, new Map([[
    '.squad/ceremonies.md',
    `${read('.squad/ceremonies.md')}${'x'.repeat(ceremonyGrowth)}`,
  ]])), /required default dispatch closure exceeds 117000 LF bytes/);
  const conditionalModelReferenceLf =
    lfBytes('.squad/templates/model-selection-reference.md').byteLength;
  assert.ok(coldStartLf <= budgets.coldStartInstructions,
    `cold-start instruction closure exceeds ${budgets.coldStartInstructions} LF bytes`);
  assert.ok(coldStartInstructionFiles.includes(
    '.github/skills/coordinator-response-mode/SKILL.md'),
  'default dispatch closure omits the core-required response-mode skill');
  assert.ok(!coldStartInstructionFiles.includes('.squad/decisions.md'),
    'task-relevant decisions index must remain outside the fixed default closure');
  assert.ok(!coldStartInstructionFiles.includes(
    '.squad/templates/model-selection-reference.md'),
  'conditional model-selection reference must remain outside the fixed default closure');
  assert.match(read(coordinatorFiles[0]),
    /Load `coordinator-response-mode` for the full trigger table and templates\./);
  assert.match(prose(read(coordinatorFiles[0])),
    /Agents read `\.squad\/decisions\.md` only when a concrete task-relevant decision is identified; they do not load the full ledger as routine spawn context\./);
  for (const [file, cap] of Object.entries(budgets.optionalReferences)) {
    assert.ok(lfBytes(file).byteLength <= cap, `${file} exceeds optional ${cap}-byte cap`);
  }
  t.diagnostic(`Cold-start instructions: ${coldStartLf} LF bytes; fixed data adds ${fixedStartupLf}; required default dispatch closure: ${defaultDispatchLf} LF bytes; conditional model reference: ${conditionalModelReferenceLf} LF bytes`);

  const capabilities = (bytes) => {
    const start = bytes.indexOf('<!-- SQUAD:TEAM-CAPABILITIES:BEGIN -->');
    const end = bytes.indexOf('<!-- SQUAD:TEAM-CAPABILITIES:END -->');
    return bytes.subarray(start, end + '<!-- SQUAD:TEAM-CAPABILITIES:END -->'.length);
  };
  const digest = require('node:crypto').createHash('sha256');
  const activeCapabilities = capabilities(readRaw(coordinatorFiles[0]));
  const templateCapabilities = capabilities(readRaw(coordinatorFiles[1]));
  digest.update(activeCapabilities);
  assert.equal(digest.digest('hex'), capabilitiesHash);
  assert.deepEqual(activeCapabilities, templateCapabilities);
  t.diagnostic(`Decisions static preamble: ${Buffer.byteLength(decisionsPreamble(index))} LF bytes; populated ledger: ${Buffer.byteLength(populatedIndex)} LF bytes`);
});

test('decisions archive preserves the original Git-LF bytes and extracted details', () => {
  const archive = fs.readFileSync(path.join(root, decisionsArchive));
  assert.equal(archive.byteLength, 28350);
  assert.equal(require('node:crypto').createHash('sha256').update(archive).digest('hex'),
    decisionsArchiveHash);
  for (const [file, markers] of [
    ['.squad/templates/coordinator-session-reference.md',
      ['### Ceremonies', '### Directive Capture', '### Acknowledge Immediately']],
    ['.squad/templates/history-reference.md', ['### Skill Confidence Lifecycle']],
    ['.squad/templates/casting-lifecycle-reference.md',
      ['### Adding Team Members', '## Casting & Persistent Naming']],
    ['.squad/templates/specialist-gates-reference.md',
      ['## Rai — RAI Reviewer', '## Fact Checker — Verification']],
  ]) {
    const text = read(file);
    for (const marker of markers) assert.ok(text.includes(marker), `${file}: ${marker}`);
    assert.throws(() => {
      const missing = text.replace(markers[0], '## Removed');
      for (const marker of markers) assert.ok(missing.includes(marker));
    }, assert.AssertionError);
  }
  const tampered = Buffer.concat([archive, Buffer.from('x')]);
  assert.notEqual(require('node:crypto').createHash('sha256').update(tampered).digest('hex'),
    decisionsArchiveHash);
});

test('directive and preference procedures are always reachable with negative controls', () => {
  const reference = read('.squad/templates/coordinator-session-reference.md');
  const preferenceReference = read('.squad/templates/model-selection-reference.md');
  const spawnReference = read('.squad/templates/spawn-reference.md');
  for (const file of coordinatorFiles) {
    const core = read(file);
    assertDirectiveContract(core, reference);
    assertPreferenceContract(core, preferenceReference, spawnReference);

    const noDirectiveTrigger = core.replace(
      /\*\*Directive trigger — always evaluate before routing:\*\*[\s\S]*?\n\n### Routing/,
      '### Routing');
    assert.throws(() => assertDirectiveContract(noDirectiveTrigger, reference),
      assert.AssertionError, `${file}: missing core trigger`);
    const noDirectiveProcedure = reference.replace(
      /### Directive Capture[\s\S]*?\n### Memory Governance Tools/,
      '### Memory Governance Tools');
    assert.throws(() => assertDirectiveContract(core, noDirectiveProcedure),
      assert.AssertionError, `${file}: heading-only directive control`);

    const explicitOnlyPreferenceTrigger = core.replace(
      /\*\*Reasoning\/context dispatch check:\*\*[\s\S]*?\n\n### Client Compatibility/,
      `**Reasoning/context trigger:** On an explicit set, clear, or query, load
\`.squad/templates/model-selection-reference.md\` before spawning.

### Client Compatibility`);
    assert.throws(() => assertPreferenceContract(
      explicitOnlyPreferenceTrigger, preferenceReference, spawnReference),
    assert.AssertionError, `${file}: explicit-only preference trigger`);
    for (const omittedSource of [
      /persistent `\.squad\/config\.json` overrides\/defaults, /,
      /the current\nsession directive, and /,
      /and selected charter `## Model` metadata\. /,
    ]) {
      const sourceOmitted = core.replace(omittedSource, '');
      assert.notEqual(sourceOmitted, core, `${file}: source mutation did not apply`);
      assert.throws(() => assertPreferenceContract(
        sourceOmitted, preferenceReference, spawnReference),
      assert.AssertionError, `${file}: omitted preference source`);
    }
    const noPreferenceProcedure = preferenceReference.replace(
      /## Per-Agent Reasoning Effort[\s\S]*?## Appendix A/,
      '## Appendix A');
    assert.throws(() => assertPreferenceContract(core, noPreferenceProcedure, spawnReference),
      assert.AssertionError, `${file}: missing preference procedures`);
    assert.throws(() => assertPreferenceContract(
      core, preferenceReference, spawnReference.replace(
        /context_tier: "\{resolved_context_tier\}".*?\n/, '')),
    assert.AssertionError, `${file}: omitted spawn parameter`);
  }
});

test('review dispatch keeps code-only Fusion ordering and Waza non-code exceptions', () => {
  const policy = prose(read('.squad/model-policy.md'));
  for (const file of coordinatorFiles) {
    const core = read(file);
    assertReviewDispatchContract(core, policy);
    assert.throws(() => assertReviewDispatchContract(core.replace(
      'Read `.squad/model-policy.md` before selecting a model.',
      '`.squad/model-policy.md` is mentioned as authoritative before model selection.'), policy),
    assert.AssertionError, `${file}: mention-only canonical policy control`);
    assert.throws(() => assertReviewDispatchContract(core.replace(
      /\*\*Waza policy hook \(always enforced\):\*\*[\s\S]*?\n\n(?=Model availability)/,
      ''), policy),
    assert.AssertionError, `${file}: policy hook removed`);
    assert.throws(() => assertReviewDispatchContract(
      core.replace('For independent code review', 'For independent review'), policy),
    assert.AssertionError, `${file}: Fusion ordering broadened to all review`);
    assert.throws(() => assertReviewDispatchContract(
      core.replace('the MAI-author exception requires `gpt-6*` for all three',
        'the non-code roles always use `mai-code-2`'), policy),
    assert.AssertionError, `${file}: MAI-author exception removed`);
  }
});

test('lightweight response mode resolves and forwards spawn controls without full-charter drift', () => {
  const response = read('.github/skills/coordinator-response-mode/SKILL.md');
  const spawn = prose(read('.squad/templates/spawn-reference.md'));
  const compatibility = prose(read('.squad/templates/client-compatibility-reference.md'));
  const worktreeReference = read('.squad/templates/worktree-reference.md');
  assertResponseDispatchContract(response);
  const disabled = worktreeReference.split('**3. If worktrees disabled:**')[1];
  assert.match(disabled, /Set `WORKTREE_PATH` to `"n\/a"`/);
  assert.match(disabled, /Set `WORKTREE_MODE` to `false`/);
  assert.match(disabled, /Use existing `git checkout -b` flow \(no changes to current behavior\)/);
  for (const file of coordinatorFiles) {
    assert.match(prose(read(file)),
      /drop unsupported params.*reasoning_effort.*context_tier.*report their lack of native control/);
  }
  assert.match(spawn,
    /Drop CLI-only `agent_type`, `mode`, `model`, `reasoning_effort`, `context_tier`.*report the host's missing native preference control/);
  assert.match(spawn,
    /Forward reasoning\/context values only when the App schema exposes supported kickoff parameters; otherwise report the host limitation/);
  assert.match(compatibility,
    /Per-spawn model, reasoning, and context controls are unsupported; report that limitation instead of putting enforcement claims in prompt text/);
  assert.match(compatibility,
    /selected response mode for charter detail; Lightweight needs only `## Model` metadata/);
  assert.throws(() => assertResponseDispatchContract(response.replace(
    'Do not omit the `## Model` metadata inspection above.',
    'Skip charter inspection for Lightweight work.')),
  assert.AssertionError, 'lightweight skip-charter regression');
  for (const parameter of ['model', 'reasoning_effort', 'context_tier']) {
    const omitted = response.replace(
      new RegExp(`^${parameter}: .*\\n`, 'm'), '');
    assert.notEqual(omitted, response, `${parameter}: mutation did not apply`);
    assert.throws(() => assertResponseDispatchContract(omitted),
      assert.AssertionError, `lightweight omitted ${parameter}`);
  }
  for (const [field, pattern] of [
    ['WORKTREE_PATH', /^  WORKTREE_PATH: .*$/m],
    ['WORKTREE_MODE', /^  WORKTREE_MODE: .*$/m],
    ['STATE_BACKEND', /^  STATE_BACKEND: .*$/m],
  ]) {
    const omitted = response.replace(pattern, '');
    assert.notEqual(omitted, response, `${field}: mutation did not apply`);
    assert.throws(() => assertResponseDispatchContract(omitted),
      assert.AssertionError, `lightweight omitted ${field}`);
  }
  const unconditionalNoSwitch = response.replace(
    /  \{% if WORKTREE_MODE %\}\n([\s\S]*?)  \{% endif %\}\n/,
    '$1');
  assert.notEqual(unconditionalNoSwitch, response, 'worktree guard mutation did not apply');
  assert.throws(() => assertResponseDispatchContract(unconditionalNoSwitch),
    assert.AssertionError, 'lightweight unconditional no-switch regression');
  assert.throws(() => assertResponseDispatchContract(response.replace(
    'Standard and Lightweight use this same mechanism.',
    'Standard resolves controls separately from Lightweight.')),
  assert.AssertionError, 'standard/lightweight dispatch drift');
  const promptEnforced = response.replace(
    /report unsupported model\/reasoning\/context controls\s+rather than pretending prompt text enforces them\./,
    'silently encode unsupported controls in prompt text.');
  assert.notEqual(promptEnforced, response, 'alternate-host mutation did not apply');
  assert.throws(() => assertResponseDispatchContract(promptEnforced),
    assert.AssertionError, 'unsupported alternate-host controls silently enforced');
});

test('ordinary reviews stay independent while structured ceremonies remain optional', () => {
  const governance = prose(read('.squad/governance.md'));
  const ceremonies = read('.squad/ceremonies.md');
  const reference = prose(read('.squad/templates/ceremony-reference.md'));
  assert.match(governance, /Ordinary implementation work gets one independent, qualified review gate/);
  const codeReview = ceremonies.split('## Code Review')[1].split(/\n---/)[0];
  assert.match(codeReview, /\*\*Trigger\*\* \| manual/);
  assert.doesNotMatch(codeReview, /code author \+ Rusty/);
  assert.match(codeReview, /selected independent reviewer only/);
  assert.match(codeReview, /never replaces the mandatory selected independent review\s+gate/);
  assert.match(codeReview, /never pairs a rejecting gate with a locked-out author/);
  assert.match(reference, /manual code-review ceremony cannot make that gate optional or replace it/);
  assert.match(reference, /never pairs the code author or a rejecting reviewer/);
  assert.throws(() => assert.doesNotMatch(
    `${codeReview}\n| **Trigger** | auto |`, /Trigger\*\* \| auto/), assert.AssertionError);
});

test('dispatch, model and deadlock policy reject stale fan-out, Scribe and lock bypasses', () => {
  const response = prose(read('.github/skills/coordinator-response-mode/SKILL.md'));
  assert.match(response, /smallest sufficient response mode/);
  assert.match(response, /one accountable owner/);
  assert.match(response, /Scribe\/logging\/fan-out is never an upgrade default/);
  assert.match(response, /not every rejection or failed test/);
  assert.doesNotMatch(response, /Scribe included|full ceremony.*default|bias toward upgrading/i);
  assert.throws(() => assert.doesNotMatch(`${response} Scribe included by default.`,
    /Scribe included|full ceremony.*default|bias toward upgrading/i), assert.AssertionError);

  const cacheContractFiles = [
    '.squad/model-policy.md',
    '.github/agents/squad.agent.md',
    '.squad/templates/squad.agent.md.template',
  ];
  const directWorkRule = prose(
    'Implement work directly: do not invoke the Squad agent or role-play Squad\n'
    + 'charters. Use at most one general-purpose subagent, with a stated goal, success\n'
    + 'criteria, exact files, and a 30-minute budget (45 minutes maximum); if it has not\n'
    + 'handed off by 45 minutes, take over and never reuse it. Every PR gets exactly one\n'
    + 'independent agent-run code review from a different model family than the author,\n'
    + 'in addition to any reviews the repository ruleset requires (Copilot pull request\n'
    + 'review does not count as that review): a MAI-authored PR gets a `gpt-6*`\n'
    + 'reviewer, a Fusion-authored PR gets `mai-code-2`, and any other author gets\n'
    + 'Fusion (`hydrafusion`), then `mai-code-2`. Never use the author\'s model,\n'
    + 'and record the author and reviewer models in the PR.');
  const assertDirectWorkRule = (text, file) => {
    const source = prose(text);
    assert.ok(source.includes(directWorkRule), `${file}: missing direct-work and single-review rule`);
    assert.doesNotMatch(source, /--agent squad|For Squad delegation|availability probe/i, file);
  };
  for (const file of ['AGENTS.md', '.github/copilot-instructions.md'])
    assertDirectWorkRule(read(file), file);
  assert.throws(() => assertDirectWorkRule(
    read('AGENTS.md').replace('Every PR gets exactly one', 'Every PR gets at least one'),
    'AGENTS.md'), assert.AssertionError);
  assert.throws(() => assertDirectWorkRule(
    `${read('AGENTS.md')}\nUse \`--agent squad --model hydrafusion\` for Squad delegation.`,
    'AGENTS.md'), assert.AssertionError);
  const assertHydraCacheContract = (text) => {
    const source = prose(text);
    assert.doesNotMatch(source,
      /session\/host[^.]*retry[^.]*`?hydrafusion`?[^.]*before[^.]*`?mai-code-2`?/i,
      'confirmed-unavailable fallback must not probe hydrafusion again before MAI fallback');
    assert.match(source, /one explicit `?hydrafusion`?.*probe|at most one explicit `hydrafusion` probe/i);
    assert.match(source, /session\/host/);
    assert.match(source, /cache only.*confirmed.*rejection.*exact.*(?:model ID|ID)/i);
    assert.match(source,
      /(?:after that rejection,[^.]*later[^.]*session\/host goes directly to explicit `mai-code-2`|after such a rejection,[^.]*later[^.]*session\/host goes directly to explicit `mai-code-2`|if it is confirmed unavailable, use explicit `mai-code-2` for later[^.]*same session\/host|cache only confirmed rejection[^.]*then use explicit `mai-code-2` for later delegation[^.]*session\/host)/i);
    assert.match(source, /(?:do not|never).*probe.*hydrafusion.*again|later.*hydrafusion.*cache/i);
    assert.match(source, /clear.*(?:session\/host|session.*host)/i);
    assert.doesNotMatch(source,
      /later same-session delegations must retry hydrafusion after rejection/i);
    const retryClause = source.match(
      /(?:do not retry|never retry|retry only)[^.;]*errors?\s*[,.;]/i)?.[0];
    assert.ok(retryClause, 'missing bounded retry error clause');
    assert.match(retryClause, /confirmed|arbitrary|unrelated/i);
    for (const term of ['task', 'permission', 'tool', 'test', 'execution'])
      assert.match(retryClause, new RegExp(term, 'i'));
  };
  for (const file of cacheContractFiles) {
    const text = prose(read(file));
    assertHydraCacheContract(text);
    assert.doesNotMatch(text,
      /later same-session delegations must retry hydrafusion after rejection/i, file);
  }
  const policy = read(cacheContractFiles[0]);
  const actualFallback =
    'If the host rejects `hydrafusion`, retry with explicit\n   `mai-code-2`';
  assert.ok(policy.includes(actualFallback),
    'model policy: missing actual one-probe fallback source sentence');
  const retriedHydraBeforeMai = policy.replace(
    actualFallback,
    'The session/host must retry `hydrafusion` before using `mai-code-2`');
  assert.notEqual(retriedHydraBeforeMai, policy,
    'retry-hydrafusion negative mutation did not apply');
  assert.match(retriedHydraBeforeMai,
    /session\/host must retry `hydrafusion` before using `mai-code-2`/);
  assert.throws(
    () => assertHydraCacheContract(retriedHydraBeforeMai),
    (error) => error instanceof assert.AssertionError
      && error.message.includes(
        'confirmed-unavailable fallback must not probe hydrafusion again before MAI fallback'),
  );
  assert.throws(() => assertHydraCacheContract(read(cacheContractFiles[0]).replace(
    /confirmed model-availability rejection of that exact ID/i,
    'any task, permission, tool, test, or execution error')),
  assert.AssertionError);
  assert.throws(() => assertHydraCacheContract(policy.replaceAll('session/host', 'global scope')),
    assert.AssertionError);
  assert.throws(() => assertHydraCacheContract(policy.replace(
    /Clear the knowledge on\s+session\/host change\./,
    'Keep the knowledge permanently.')),
  assert.AssertionError);

  const deadlock = (text) => {
    const source = prose(text);
    assert.match(source, /artifact/);
    assert.match(source, /unresolved blocker.*counter-evidence/);
    assert.match(source, /attempted independent owners.*exact models.*lockouts/);
    assert.match(source, /max-3-cycle status/);
    assert.match(source, /exact decision needed/);
    assert.match(source, /never.*invent.*identity|never invent an identity/i);
    assert.match(source, /(?:another|alternate) coordinator.*evade.*lock/i);
  };
  for (const file of [
    '.github/agents/squad.agent.md',
    '.squad/templates/squad.agent.md.template',
    '.github/skills/reviewer-protocol/SKILL.md',
  ]) deadlock(read(file));
  assert.throws(() => deadlock(read('.github/skills/reviewer-protocol/SKILL.md')
    .replaceAll('artifact', 'vague report')), assert.AssertionError);
});
