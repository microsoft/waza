'use strict';
const assert = require('node:assert/strict');
const { test } = require('node:test');
const { review } = require('./review.cjs');
const { confirmationSha256, reviewSha256, validatePassingVerdict, validateVerdict } = require('./verdict-v1.cjs');

const diff = '+const x = 1;\n';
const source = { event: 'pull_request', repository: 'microsoft/waza', pr: 123,
  head: 'a'.repeat(40), base: 'b'.repeat(40), target: 'c'.repeat(40), run: '456', attempt: '2', reviewSha256: reviewSha256(diff) };
const authors = [{ pr: source.pr, head: source.head, model: 'gpt-6.2-sol', attestation: 789 }];
const snapshot = { source, authors, diff };
const reply = (model, content) => ({ status: 0,
  stdout: JSON.stringify({ type: 'assistant.message', data: { model, content, messageId: 'native-response' } }) });
const json = (model, value) => reply(model, JSON.stringify(value));
const prose = 'The diff substantiates the finding. ::error::injected';
const findings = [{ severity: 'high', path: 'a.go', line: 3, message: 'Deadlock.' },
  { severity: 'medium', path: 'b.go', line: 9, message: 'Unknown key.' }];
const context = '{}';
const reviewed = { ...source, reviewSha256: confirmationSha256(diff, findings, context) };
const raised = json('mai-code-2', { verdict: 'findings', findings });
// Author gpt, reviewer mai-code-2 (after a hydrafusion fallback): the confirmer pool is claude-sonnet-5.5 alone.
function run(reviewer, confirmer, calls = [], who = authors) {
  const log = [], write = process.stderr.write;
  process.stderr.write = text => { log.push(String(text)); return true; };
  try {
    const bytes = review({ ...snapshot, authors: who }, (model, _text, kind) => {
      calls.push(`${kind}:${model}`);
      return kind === 'review' ? reviewer(model) : confirmer(model);
    }, () => context);
    return { verdict: validateVerdict(bytes, JSON.parse(bytes).findings ? reviewed : source, who), bytes, log };
  } finally { process.stderr.write = write; }
}

test('a prose reviewer falls through to the next candidate and logs no reply text', () => {
  const calls = [];
  const { bytes, log } = run(model => model === 'hydrafusion' ? reply('claude-opus-5.5', prose) : json(model, { verdict: 'pass' }),
    () => assert.fail('no confirmation for a pass'), calls);
  assert.deepEqual(calls, ['review:hydrafusion', 'review:mai-code-2']);
  assert.deepEqual(validatePassingVerdict(bytes, source, authors).attempts, [
    { requested: 'hydrafusion', outcome: 'invalid' },
    { requested: 'mai-code-2', model: 'mai-code-2', family: 'mai', responseId: 'native-response' },
  ]);
  assert.deepEqual(log, ['independent-review: invalid review response from hydrafusion (runtime claude-opus-5.5): not JSON\n']);
});

test('every reviewer replying invalidly fails with an explicit error', () => {
  for (const content of [prose, '```json\n{"verdict":"pass"}\n```', '{"verdict":"maybe"}', '[]', 'null'])
    assert.throws(() => run(model => reply(model, content)), /^Error: No independent reviewer returned a valid review response$/);
});

test('an invalid confirmer leaves every finding unverified', () => {
  for (const confirmer of [prose, '```json\n{"dispositions":["refuted","refuted"]}\n```', '{"dispositions":["refuted"]}',
    '{"dispositions":["refuted","refuted"],"note":"x"}', '{"dispositions":["refuted","maybe"]}', '"refuted"']) {
    const { verdict, bytes, log } = run(model => model === 'hydrafusion' ? reply('auto', prose) : raised,
      model => reply(model, confirmer));
    assert.equal(verdict.verdict, 'findings');
    assert.deepEqual(verdict.findings.map(finding => finding.disposition), ['unverified', 'unverified']);
    assert.deepEqual(verdict.confirmer, [{ requested: 'claude-sonnet-5.5', outcome: 'invalid' }]);
    assert.throws(() => validatePassingVerdict(bytes, reviewed, authors), /Nonpassing review: findings/);
    assert.equal(log.length, 1);
    assert.match(log[0], /^independent-review: invalid confirm response from claude-sonnet-5\.5 \(runtime claude-sonnet-5\.5\): (not JSON|not the contracted object)\n$/);
  }
});

test('only a valid confirmation that refutes every finding passes after an invalid confirmer', () => {
  // A gemini author leaves two confirmers once the mai reviewer's family is excluded.
  const gemini = [{ ...authors[0], model: 'gemini-3-pro' }], calls = [];
  const { verdict } = run(model => model === 'hydrafusion' ? reply('auto', prose) : raised,
    model => model === 'gpt-6.1-sol' ? reply(model, prose) : json(model, { dispositions: ['refuted', 'refuted'] }), calls, gemini);
  assert.deepEqual(calls, ['review:hydrafusion', 'review:mai-code-2', 'confirm:gpt-6.1-sol', 'confirm:claude-sonnet-5.5']);
  assert.equal(verdict.verdict, 'pass');
  assert.deepEqual(verdict.confirmer, [{ requested: 'gpt-6.1-sol', outcome: 'invalid' },
    { requested: 'claude-sonnet-5.5', model: 'claude-sonnet-5.5', family: 'claude', responseId: 'native-response' }]);
  const confirmedOne = run(model => model === 'hydrafusion' ? reply('auto', prose) : raised,
    model => model === 'gpt-6.1-sol' ? reply(model, prose) : json(model, { dispositions: ['refuted', 'confirmed'] }), [], gemini);
  assert.equal(confirmedOne.verdict.verdict, 'findings');
});

test('unconfirmed provenance takes precedence over invalid content', () => {
  const { verdict } = run(model => model === 'hydrafusion' ? reply('gpt-6.2-sol', prose) : json(model, { verdict: 'pass' }));
  assert.deepEqual(verdict.attempts[0], { requested: 'hydrafusion', outcome: 'unconfirmed' });
});
