const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const { createRequire } = require('node:module');
const test = require('node:test');

const root = fs.realpathSync(path.resolve(__dirname, '../..'));
const workflow = fs.readFileSync(path.join(root, '.github/workflows/squad-triage.yml'), 'utf8')
  .replace(/\r\n/g, '\n');
const script = workflow.match(/          script: \|\n([\s\S]+)/)[1]
  .split('\n').map((line) => line.replace(/^ {12}/, '')).join('\n');
const AsyncFunction = Object.getPrototypeOf(async function () {}).constructor;
const runWorkflow = new AsyncFunction('require', 'github', 'context', 'core', script);

const STALE_CODING_AGENT = `## Coding Agent

<!-- copilot-auto-assign: true -->

| Name | Role | Charter | Status |
|------|------|---------|--------|
| @copilot | Coding Agent | — | 🤖 Coding Agent |

### Capabilities

**🟢 Good fit — auto-route when enabled:**
- Bug fixes with clear reproduction steps
- Test coverage (adding missing tests, fixing flaky tests)

**🟡 Needs review — route to @copilot but flag for squad member PR review:**
- Medium features with clear specs and acceptance criteria

**🔴 Not suitable — route to squad member instead:**
- Security-critical changes (auth, encryption, access control)
`;

async function invoke(t, title, options = {}) {
  const scratch = fs.mkdtempSync(path.join(root, '.squad-triage-test-'));
  t.after(() => fs.rmSync(scratch, { recursive: true, force: true }));
  const directory = options.legacy ? '.ai-team' : '.squad';
  const copies = [
    '.github/scripts/squad-triage.cjs',
    '.squad/templates/ralph-triage.js',
  ];
  for (const file of copies) {
    const destination = path.join(scratch, file);
    fs.mkdirSync(path.dirname(destination), { recursive: true });
    fs.copyFileSync(path.join(root, file), destination);
  }
  fs.mkdirSync(path.join(scratch, directory), { recursive: true });
  let team = fs.readFileSync(path.join(root, '.squad/team.md'), 'utf8');
  if (options.coordinatorLead) team = team.replace('| Rusty | Lead / Architect |', '| Rusty | Coordinator |');
  if (options.onlyCoordinator) team = team.replace(/Documentation Lead \/ Information Architecture/g, 'Documentation Specialist');
  if (options.noLead) team = team.replace(/lead|architect|coordinator/gi, 'specialist');
  if (options.staleCodingAgent) {
    team = team.replace(/\r\n/g, '\n')
      .replace('| Virgil | Release & Developer Infrastructure |',
        '| @copilot | Coding Agent | — | — | 🤖 Coding Agent |\n| Virgil | Release & Developer Infrastructure |')
      .replace('## Key Decisions', STALE_CODING_AGENT + '\n## Key Decisions');
  }
  if (options.crlf) team = team.replace(/\r?\n/g, '\r\n');
  if (!options.missingTeam) fs.writeFileSync(path.join(scratch, directory, 'team.md'), team);
  if (!options.missingRouting) fs.copyFileSync(path.join(root, '.squad/routing.md'),
    path.join(scratch, directory, 'routing.md'));
  const context = {
    eventName: options.eventName ?? 'issues',
    repo: { owner: 'example', repo: 'fixture' },
    payload: {
      action: options.action ?? 'labeled',
      label: { name: options.label ?? 'squad' },
      issue: { number: 42, title, body: '', state: 'open', labels: ['squad'], assignees: [],
        ...options.issue },
    },
  };
  const calls = [];
  const warnings = [];
  const github = { rest: { issues: Object.fromEntries(
    ['addLabels', 'addAssignees', 'createComment'].map((method) =>
      [method, async (params) => {
        calls.push({ method, params });
        if (options.apiFailure === method) throw new Error('fixture API rejection');
      }]),
  ) } };
  const core = { warning: (message) => warnings.push(message), info: () => {} };
  const previous = process.cwd();
  try {
    process.chdir(scratch);
    await runWorkflow(createRequire(path.join(scratch, 'workflow-entry.cjs')), github, context, core);
  } finally {
    process.chdir(previous);
  }
  return { calls, warnings };
}

test('production triage workflow preserves its event and permission gates', () => {
  assert.match(workflow, /issues:\n\s+types: \[labeled\]/);
  assert.match(workflow, /if: github\.event\.label\.name == 'squad'/);
  assert.match(workflow, /issues: write\n\s+contents: read/);
  assert.match(workflow, /timeout-minutes: 5/);
  assert.match(script, /triageLabeledIssue/);
});

for (const [title, owner] of [
  ['Build Docker image', 'virgil'],
  ['Rebuild Docker image', 'virgil'],
  ['Fix frontend React navigation', 'yen'],
  ['web/src/components/RunDetail.tsx keyboard navigation', 'yen'],
  ['internal/faultfixture/adapters.go source admission', 'linus'],
  ['Fix Go allocation contention', 'turk'],
  ['Improve navigation', 'saul'],
  ['frontend allocation', 'rusty'],
  ['Unclassified request', 'rusty'],
  ['Prepare release media for v0.40.0', 'tess'],
  ['Capture dashboard screen recordings', 'tess'],
  ['Export short-form video', 'tess'],
  ['Draft demo narratives', 'danny'],
]) {
  test(`actual labeled handler routes "${title}" to ${owner}`, async (t) => {
    const { calls } = await invoke(t, title);
    assert.deepEqual(calls[0], { method: 'addLabels', params: {
      owner: 'example', repo: 'fixture', issue_number: 42, labels: [`squad:${owner}`],
    } });
    assert.deepEqual(calls[1].params.labels, ['go:needs-research']);
    assert.equal(calls.at(-1).method, 'createComment');
    assert.equal(calls.filter((call) => call.method === 'addAssignees').length, 0);
  });
}
for (const [name, options] of [
  ['other event', { eventName: 'pull_request' }],
  ['other action', { action: 'opened' }],
  ['other label', { label: 'bug' }],
  ['closed issue', { issue: { state: 'closed' } }],
  ['pull request', { issue: { pull_request: {} } }],
  ['existing object owner label', { issue: { labels: [{ name: 'squad:linus' }] } }],
  ['existing string owner label', { issue: { labels: ['squad:virgil'] } }],
  ['release-media owner awaiting readiness', { issue: {
    title: 'Prepare release media for v0.40.0',
    body: 'Capture deferred until verified release readiness.',
    labels: ['squad:tess'],
  } }],
]) {
  test(`actual handler does not mutate ${name}`, async (t) => {
    assert.deepEqual((await invoke(t, 'Build Docker image', options)).calls, []);
  });
}
for (const [name, options] of [
  ['missing roster', { missingTeam: true }],
  ['missing lead', { noLead: true }],
]) {
  test(`actual handler fails closed with ${name}`, async (t) => {
    const result = await invoke(t, 'Build Docker image', options);
    assert.deepEqual(result.calls, []);
    assert.equal(result.warnings.length, 1);
  });
}
test('legacy team path still routes via shared rules', async (t) => {
  const result = await invoke(t, 'Build Docker image', { legacy: true });
  assert.deepEqual(result.calls[0].params.labels, ['squad:virgil']);
});
test('missing routing falls back to lead rather than substring UI matching', async (t) => {
  const result = await invoke(t, 'Build Docker image', { missingRouting: true });
  assert.deepEqual(result.calls[0].params.labels, ['squad:rusty']);
});
test('label failures propagate instead of claiming successful triage', async (t) => {
  await assert.rejects(invoke(t, 'Build Docker image', { apiFailure: 'addLabels' }),
    /fixture API rejection/);
});

for (const onlyCoordinator of [false, true]) {
  for (const missingRouting of [false, true]) {
    test(`resolved Coordinator owns fallback with alternate leads=${!onlyCoordinator}, routing=${!missingRouting}`, async (t) => {
      const result = await invoke(t, 'Unclassified request', {
        coordinatorLead: true, onlyCoordinator, missingRouting,
      });
      assert.deepEqual(result.calls[0].params.labels, ['squad:rusty']);
      assert.match(result.calls.at(-1).params.body, /Assigned to:\*\* Rusty \(Coordinator\)/);
      assert.match(result.calls.at(-1).params.body, /resolved team lead/);
    });
  }
}
test('Coordinator fallback does not override a valid module or routing owner', async (t) => {
  for (const [title, label] of [['Build Docker image', 'virgil'],
    ['web/src/components/RunDetail.tsx keyboard navigation', 'yen']]) {
    const result = await invoke(t, title, { coordinatorLead: true, onlyCoordinator: true });
    assert.deepEqual(result.calls[0].params.labels, [`squad:${label}`]);
  }
});

const formerCodingAgentTitles = [
  'bug fix', 'Bug fixes with clear reproduction steps', 'Bug fix: pagination',
  'Test coverage (adding missing tests, fixing flaky tests)', 'Lint/format fixes and code style cleanup',
  'Dependency updates and version bumps', 'Medium features with clear specs and acceptance criteria',
  'Refactoring with existing test coverage', 'mechanical task',
];
for (const crlf of [false, true]) {
  for (const staleCodingAgent of [false, true]) {
    test(`former coding-agent work routes only to specialists (CRLF=${crlf}, stale roster=${staleCodingAgent})`, async (t) => {
      for (const title of formerCodingAgentTitles) {
        const result = await invoke(t, title, { crlf, staleCodingAgent });
        const label = result.calls[0].params.labels[0];
        assert.match(label, /^squad:(?!copilot$)[a-z]+$/, title);
        assert.ok(!result.calls.some((call) => call.method === 'addAssignees'), title);
        const body = result.calls.at(-1).params.body;
        assert.doesNotMatch(body, /copilot|coding agent/i, title);
        assert.match(body, /Team roster:/, title);
        assert.deepEqual(result.warnings, [], title);
      }
    });
  }
}
test('stale coding-agent roster rows do not change specialist routing', async (t) => {
  for (const [title, owner] of [['Build Docker image', 'virgil'], ['Unclassified request', 'rusty']]) {
    const result = await invoke(t, title, { staleCodingAgent: true });
    assert.deepEqual(result.calls[0].params.labels, [`squad:${owner}`]);
  }
});

test('delivered roster and routing no longer define a coding-agent member', () => {
  const team = fs.readFileSync(path.join(root, '.squad/team.md'), 'utf8');
  const routing = fs.readFileSync(path.join(root, '.squad/routing.md'), 'utf8');
  assert.doesNotMatch(team, /## Coding Agent|🤖 Coding Agent|copilot-auto-assign|### Capabilities/);
  assert.doesNotMatch(routing, /\| `squad:copilot` \||\| @copilot 🤖 \||Lead Triage Guidance for @copilot/);
  assert.doesNotMatch(routing, /Review all PRs/);
  assert.match(routing, /\| Code review \| Rusty \| Selected independent code gate \(rule 10\)/);
  assert.doesNotMatch(fs.readFileSync(path.join(root, '.github/scripts/squad-triage.cjs'), 'utf8'),
    /addAssignees|squad:copilot|parseCapabilities/);
});

for (const file of ['squad-heartbeat.yml', 'squad-issue-assign.yml', 'sync-squad-labels.yml', 'squad-triage.yml']) {
  test(`${file} neither creates squad:copilot nor assigns the coding agent`, () => {
    const source = fs.readFileSync(path.join(root, '.github/workflows', file), 'utf8');
    assert.doesNotMatch(source,
      /squad:copilot|COPILOT_ASSIGN_TOKEN|copilot-swe-agent|addAssignees|\/assignees|copilot-auto-assign|🤖 Coding Agent/);
  });
}
