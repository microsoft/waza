'use strict';
const assert = require('node:assert/strict');
const { test } = require('node:test');
const { review } = require('./review.cjs');
const { candidates, reviewSha256, validatePassingVerdict, validateSource, validateVerdict } = require('./verdict-v1.cjs');

const diff = `+${'new feature'.repeat(7 * 1024)}\n`;
const source = { event: 'pull_request', repository: 'microsoft/waza', pr: 123,
  head: 'a'.repeat(40), base: 'b'.repeat(40), target: 'c'.repeat(40), run: '456', attempt: '2', reviewSha256: reviewSha256(diff) };
const authors = [{ pr: source.pr, head: source.head, model: 'gpt-6.2-sol', attestation: 789 }];
const snapshot = { source, authors, diff };
const event = (type, data, status = 0) => ({ status, stdout: JSON.stringify({ type, data }) });
const success = (model, result = { verdict: 'pass' }, extra = {}) =>
  event('assistant.message', { model, content: JSON.stringify(result), messageId: 'native-response', ...extra });
const unavailable = event('session.error', { message: 'Execution failed: Model "hydrafusion" is not available.' }, 1);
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
  const run = result => review(snapshot, () => success('claude-opus-5.5', result));
  for (const result of [{ verdict: 'findings', findings }, { verdict: 'incomplete' }]) {
    const bytes = run(result);
    assert.deepEqual(validateVerdict(bytes, source, authors).findings, result.findings);
    assert.throws(() => admit(bytes), new RegExp(`Nonpassing review: ${result.verdict}`));
  }
  assert.throws(() => run({ verdict: 'findings', findings: [] }), /Invalid review findings/);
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
