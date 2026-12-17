'use strict';
const assert = require('node:assert/strict');
const { test } = require('node:test');
const { review } = require('./review.cjs');
const { validatePassingVerdict } = require('./verdict-v1.cjs');

const source = { event: 'pull_request', repository: 'microsoft/waza', pr: 123,
  head: 'a'.repeat(40), base: 'b'.repeat(40), target: 'c'.repeat(40), run: '456', attempt: '2' };
const authors = [{ pr: source.pr, head: source.head, model: 'gpt-6.2-sol', attestation: 789 }];
const snapshot = { source, authors, diff: `+${'new feature'.repeat(7 * 1024)}\n` };
const event = (type, data, status = 0) => ({ status, stdout: JSON.stringify({ type, data }) });
const success = (model, content = 'PASS') => event('assistant.message', { model, content, messageId: 'native-response' });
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
  for (const [key, value] of Object.entries({ pr: 124, head: 'd'.repeat(40), base: 'd'.repeat(40), target: 'd'.repeat(40), run: '455', attempt: '1' })) {
    assert.throws(() => validatePassingVerdict(bytes, { ...source, [key]: value }, authors), /mismatched review source/, key);
  }
  assert.throws(() => validatePassingVerdict(bytes, source, [{ ...authors[0], attestation: 790 }]), /Mismatched authors/);
  for (const malformed of [undefined, Buffer.from([255]), Buffer.from(bytes.toString().replace('"version":1', '"version":0,"version":1'))]) {
    assert.throws(() => admit(malformed));
  }
  assert.equal(admit(review(snapshot, () => success('claude-opus-5.5'))).attempts.length, 1);
});

test('blocks findings, unknown runtime models, and retries of unrelated failures', () => {
  assert.throws(() => admit(review(snapshot, () => success('claude-opus-5.5', 'BLOCK'))), /blocking findings/);
  assert.throws(() => review(snapshot, () => success('auto')), /No independent reviewer/);
  assert.throws(() => review(snapshot, () => success(authors[0].model)), /effective reviewer/);
  let calls = 0;
  assert.throws(() => review(snapshot, () => {
    calls += 1;
    return event('session.error', { message: 'authentication failed' }, 1);
  }), /inference failed/);
  assert.equal(calls, 1);
});
