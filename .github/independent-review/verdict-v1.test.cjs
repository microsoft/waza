'use strict';
const assert = require('node:assert/strict');
const { test } = require('node:test');
const { review } = require('./review.cjs');
const { candidates, confirmationSha256, confirmers, reviewSha256, validatePassingVerdict, validateSource, validateVerdict } = require('./verdict-v1.cjs');

const diff = `+${'new feature'.repeat(7 * 1024)}\n`;
const source = { event: 'pull_request', repository: 'microsoft/waza', pr: 123,
  head: 'a'.repeat(40), base: 'b'.repeat(40), target: 'c'.repeat(40), run: '456', attempt: '2', reviewSha256: reviewSha256(diff) };
const authors = [{ pr: source.pr, head: source.head, model: 'gpt-6.2-sol', attestation: 789 }];
const snapshot = { source, authors, diff };
const context = '{}';
const withContext = findings => ({ ...source, reviewSha256: confirmationSha256(diff, findings, context) });
const event = (type, data, status = 0) => ({ status, stdout: JSON.stringify({ type, data }) });
const success = (model, result = { verdict: 'pass' }, extra = {}) =>
  event('assistant.message', { model, content: JSON.stringify(result), messageId: 'native-response', ...extra });
const unavailableFor = model => event('session.error', { message: `Execution failed: Model "${model}" is not available.` }, 1);
const unavailable = unavailableFor('hydrafusion');
const invoke = (model, diff) => {
  assert.equal(diff, snapshot.diff);
  return model === 'hydrafusion' ? unavailable : success(model);
};
const admit = bytes => validatePassingVerdict(bytes, source, authors);

test('uses runtime model, records the permitted fallback and rejects stale or malformed evidence', () => {
  const bytes = review(snapshot, invoke);
  assert.deepEqual(admit(bytes).attempts, [
    { requested: 'hydrafusion', outcome: 'unavailable' },
    { requested: 'mai-code-2', model: 'mai-code-2', family: 'mai', responseId: 'native-response' },
  ]);
  for (const [key, value] of Object.entries({ pr: 124, head: 'd'.repeat(40), base: 'd'.repeat(40), target: 'd'.repeat(40), run: '455', attempt: '1', reviewSha256: 'f'.repeat(64) })) {
    assert.throws(() => validatePassingVerdict(bytes, { ...source, [key]: value }, authors), /mismatched review source/, key);
  }
  assert.throws(() => validatePassingVerdict(bytes, source, [{ ...authors[0], attestation: 790 }]), /Mismatched authors/);
  const { reviewSha256: _digest, ...unbound } = source;
  assert.throws(() => validatePassingVerdict(bytes, unbound, authors), /Malformed review source/);
  assert.throws(() => review({ ...snapshot, diff: `${diff}+swapped\n` }, invoke), /does not match its source digest/);
  for (const malformed of [undefined, Buffer.from([255]), Buffer.from(bytes.toString().replace('"version":1', '"version":0,"version":1'))]) {
    assert.throws(() => admit(malformed));
  }
  assert.equal(admit(review(snapshot, () => success('claude-opus-5.5'))).attempts.length, 1);
});

test('preserves bounded findings and distinguishes incomplete from findings', () => {
  const findings = [{ severity: 'medium', path: 'example.cjs', line: 12, message: 'Respect explicit zero.' }];
  const run = result => review(snapshot, () => success('claude-opus-5.5', result), () => context);
  const bytes = run({ verdict: 'findings', findings });
  assert.deepEqual(validateVerdict(bytes, withContext(findings), authors).findings, [{ ...findings[0], disposition: 'unverified' }]);
  assert.throws(() => validatePassingVerdict(bytes, withContext(findings), authors), /Nonpassing review: findings/);
  assert.equal(validateVerdict(run({ verdict: 'incomplete' }), source, authors).findings, undefined);
  assert.throws(() => admit(run({ verdict: 'incomplete' })), /Nonpassing review: incomplete/);
  assert.throws(() => run({ verdict: 'findings', findings: [] }), /No independent reviewer returned a valid review response/);
  for (const verdict of ['pass', 'incomplete'])
    assert.throws(() => run({ verdict, findings }), /No independent reviewer returned a valid review response/);
});

test('a finding blocks only when an independent second family confirms it', () => {
  const findings = [{ severity: 'high', path: 'a.go', line: 3, message: 'Deadlock.' },
    { severity: 'medium', path: 'b.go', line: 9, message: 'Unknown key.' }];
  const reviewed = withContext(findings);
  const scenario = (confirmer, requested = []) => review(snapshot, (model, text, kind) => {
    requested.push(`${kind}:${model}`);
    if (kind === 'review') return model === 'hydrafusion' ? unavailable : success(model, { verdict: 'findings', findings });
    assert.ok(text.startsWith(`waza-findings-v1\n${JSON.stringify(findings)}\nwaza-cited-context-v1\n${context}\n\n`) && text.endsWith(diff));
    return confirmer(model);
  }, () => context);
  const dispositions = list => model => model === 'claude-sonnet-5.5' ? success(model, { dispositions: list }) : unavailableFor(model);
  const requested = [];
  const refuted = validatePassingVerdict(scenario(dispositions(['refuted', 'refuted']), requested), reviewed, authors);
  assert.deepEqual(requested, ['review:hydrafusion', 'review:mai-code-2', 'confirm:claude-sonnet-5.5']);
  assert.deepEqual(refuted.findings.map(finding => finding.disposition), ['refuted', 'refuted']);
  assert.deepEqual(refuted.confirmer, [{ requested: 'claude-sonnet-5.5', model: 'claude-sonnet-5.5', family: 'claude', responseId: 'native-response' }]);
  for (const [list, expected] of [[['confirmed', 'refuted'], ['confirmed', 'refuted']], [['confirmed', 'confirmed'], ['confirmed', 'confirmed']]]) {
    const bytes = scenario(dispositions(list));
    assert.deepEqual(validateVerdict(bytes, reviewed, authors).findings.map(finding => finding.disposition), expected);
    assert.throws(() => validatePassingVerdict(bytes, reviewed, authors), /Nonpassing review: findings/);
  }
  for (const confirmer of [unavailableFor, () => success(authors[0].model)]) {
    const bytes = scenario(confirmer), verdict = validateVerdict(bytes, reviewed, authors);
    assert.equal(verdict.verdict, 'findings');
    assert.deepEqual(verdict.findings.map(finding => finding.disposition), ['unverified', 'unverified']);
    assert.equal(verdict.confirmer.length, 1);
    assert.throws(() => validatePassingVerdict(bytes, reviewed, authors), /Nonpassing review: findings/);
  }
  for (const list of [['refuted'], ['refuted', 'maybe'], undefined]) {
    const verdict = validateVerdict(scenario(dispositions(list)), reviewed, authors);
    assert.deepEqual(verdict.findings.map(finding => finding.disposition), ['unverified', 'unverified']);
    assert.deepEqual(verdict.confirmer, [{ requested: 'claude-sonnet-5.5', outcome: 'invalid' }]);
  }
  assert.equal(validateVerdict(scenario(model => success(model, { dispositions: ['refuted', 'refuted'], note: 'x' })),
    reviewed, authors).verdict, 'findings');
  const forged = (edit) => { const value = JSON.parse(scenario(dispositions(['confirmed', 'refuted']))); edit(value);
    return Buffer.from(`${JSON.stringify(value)}\n`); };
  for (const [edit, error] of [[value => { value.verdict = 'pass'; }, /disagrees/],
    [value => { value.confirmer = []; }, /confirmer attempts/], [value => { delete value.confirmer; }, /Invalid v1 verdict/],
    [value => { value.confirmer[0].model = 'mai-code-2'; }, /confirmer attempts/],
    [value => { value.findings[1].disposition = 'unverified'; }, /dispositions/]])
    assert.throws(() => validateVerdict(forged(edit), reviewed, authors), error);
  assert.deepEqual(confirmers(authors, 'mai'), ['claude-sonnet-5.5']);
  assert.deepEqual(confirmers([{ ...authors[0], model: 'claude-opus-5.5' }], 'mai'), ['gpt-6.1-sol']);
});

test('withholds every reviewer from routed Fusion authors, including MAI', () => {
  const fusion = [{ ...authors[0], model: 'hydrafusion-max' }], requested = [];
  assert.throws(() => review({ ...snapshot, authors: fusion }, model => { requested.push(model); return success(model); }),
    /No independent reviewer/);
  assert.deepEqual(requested, []);
  const forge = attempts => Buffer.from(`${JSON.stringify({ version: 1, source, authors: fusion, attempts, verdict: 'pass' })}\n`);
  const mai = { requested: 'mai-code-2', model: 'mai-code-2', family: 'mai', responseId: 'native-response' };
  for (const attempts of [[mai], [{ requested: 'hydrafusion', model: 'claude-opus-5.5', family: 'claude', responseId: 'native-response' }]])
    assert.throws(() => validatePassingVerdict(forge(attempts), source, fusion), /reviewer attempts/);
  const author = model => ({ ...authors[0], model });
  for (const model of ['hydrafusion', 'hydrafusion-max']) assert.deepEqual(candidates([author(model)]), []);
  assert.deepEqual(candidates([author('mai-code-2')]), ['gpt-6.1-sol']);
  for (const extra of [[], [null], [author('mai-code-2'), { ...author('claude-opus-5.5'), pr: 124 }]])
    assert.throws(() => candidates(extra), /^Error: Expected exactly one valid author attestation$/);
});

test('records invalid replies only as fallbacks, never as the deciding reviewer', () => {
  const mai = { requested: 'mai-code-2', model: 'mai-code-2', family: 'mai', responseId: 'native-response' };
  const forge = attempts => Buffer.from(`${JSON.stringify({ version: 1, source, authors, attempts, verdict: 'pass' })}\n`);
  assert.equal(admit(forge([{ requested: 'hydrafusion', outcome: 'invalid' }, mai])).attempts[0].outcome, 'invalid');
  for (const attempts of [[{ requested: 'hydrafusion', outcome: 'invalid' }],
    [{ requested: 'hydrafusion', outcome: 'unavailable' }, { requested: 'mai-code-2', outcome: 'invalid' }],
    [{ requested: 'hydrafusion', outcome: 'refuted' }, mai]])
    assert.throws(() => admit(forge(attempts)), /reviewer/);
});

test('accepts only pull request review sources', () => {
  const { pr: _pr, head: _head, ...group } = source;
  for (const queued of [{ ...group, event: 'merge_group' }, { ...source, event: 'merge_group' }])
    assert.throws(() => validateSource(queued), /Unsupported review event/);
});

test('rejects unknown runtime models, unknown author models, and unrelated failures', () => {
  assert.throws(() => review(snapshot, () => success('auto')), /No independent reviewer/);
  assert.throws(() => review({ ...snapshot, authors: [{ ...authors[0], model: 'auto' }] }, invoke), /exactly one valid author/);
  let calls = 0;
  assert.throws(() => review(snapshot, () => {
    calls += 1;
    return event('session.error', { message: 'authentication failed' }, 1);
  }), /inference failed/);
  assert.equal(calls, 1);
});

test('accepts commentary chunks only before the final answer of the same response', () => {
  const chunk = (phase, chunkIndex, content) => ({ type: 'assistant.message', data: { model: 'mai-code-2', content,
    messageId: `chunk-${chunkIndex}`, phase, chunkIndex, chunkCount: 3, apiCallId: 'call', requestId: 'request', toolRequests: [],
    serverTools: { provider: 'openai-responses' } } });
  const preamble = 'I will verify the referenced workflow and job.';
  const chunks = [chunk('commentary', 0, preamble), chunk('commentary', 1, preamble), chunk('final_answer', 2, '{"verdict":"pass"}')];
  const run = events => review(snapshot, model => model === 'hydrafusion' ? unavailable :
    { status: 0, stdout: events.map(item => JSON.stringify(item)).join('\n') });
  assert.deepEqual(admit(run(chunks)).attempts[1],
    { requested: 'mai-code-2', model: 'mai-code-2', family: 'mai', responseId: 'chunk-2' });
  const edit = (index, data) => chunks.map((item, i) => i === index ? { ...item, data: { ...item.data, ...data } } : item);
  const ids = ['apiCallId', 'requestId'].flatMap(key => [undefined, '', 1]
    .map(value => chunks.map(item => ({ ...item, data: { ...item.data, [key]: value } }))));
  for (const events of [edit(2, { phase: 'commentary' }), edit(0, { phase: 'final_answer' }), edit(1, { apiCallId: 'other' }),
    edit(1, { requestId: 'other' }), edit(1, { chunkIndex: 2 }), edit(2, { chunkCount: 4 }), edit(0, { toolRequests: [{ name: 'view' }] }),
    edit(0, { toolRequests: { name: 'view' } }), edit(0, { toolRequests: null }),
    edit(0, { serverTools: { items: [{ type: 'web_search_call' }] } }), ...ids, chunks.slice(1), chunks.slice(2)]) {
    assert.throws(() => run(events), /Invalid read-only review response/);
  }
  const lone = { chunkIndex: undefined, chunkCount: undefined };
  for (const phase of ['commentary', 'analysis', 'final_answer ']) {
    assert.throws(() => run(edit(2, { ...lone, phase }).slice(2)), /Invalid read-only review response/);
  }
  assert.throws(() => run(edit(0, { model: authors[0].model })), /No independent reviewer/);
});

test('rejects server capabilities and reconciles usage model observations before falling back', () => {
  const claude = 'claude-opus-5.5';
  const withServerTools = serverTools => () => success(claude, undefined, { serverTools });
  assert.equal(admit(review(snapshot, withServerTools({ provider: 'anthropic', items: [] }))).attempts.length, 1);
  for (const serverTools of [{ items: [{ type: 'web_search_call' }] }, { advisorModel: 'advisor' }]) {
    assert.throws(() => review(snapshot, withServerTools(serverTools)), /Invalid read-only review response/);
  }
  for (const scenario of ['usage conflict', 'same family', 'matching usage']) {
    const bytes = review(snapshot, requested => {
      if (requested === 'mai-code-2') return success(requested);
      if (scenario === 'same family') return success(authors[0].model);
      const observed = scenario === 'usage conflict' ? authors[0].model : claude;
      return { status: 0, stdout: `${success(claude).stdout}\n${event('assistant.usage', { model: observed }).stdout}` };
    });
    const attempts = admit(bytes).attempts;
    if (scenario === 'matching usage') assert.equal(attempts.length, 1);
    else {
      assert.deepEqual(attempts[0], { requested: 'hydrafusion', outcome: 'unconfirmed' });
      assert.equal(attempts[1].model, 'mai-code-2');
    }
  }
});
