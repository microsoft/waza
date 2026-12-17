'use strict';
const { TextDecoder } = require('node:util');
const utf8 = new TextDecoder('utf-8', { fatal: true, ignoreBOM: true });
const sha = value => typeof value === 'string' && /^[a-f0-9]{40}$/.test(value) && value.length === 40;
const decimal = value => typeof value === 'string' && /^[1-9][0-9]{0,19}$/.test(value);
const positiveInt = value => Number.isSafeInteger(value) && value > 0;
const record = (value, keys) => value !== null && typeof value === 'object' &&
  !Array.isArray(value) && Object.keys(value).length === keys.length &&
  keys.every(key => Object.hasOwn(value, key));

const requireValue = (condition, message) => { if (!condition) throw new Error(message); };
function validateSource(source) {
  const keys = ['event', 'repository', 'base', 'target', 'run', 'attempt'];
  if (source?.event === 'pull_request') keys.push('pr', 'head');
  else requireValue(source?.event === 'merge_group', 'Unsupported review event');
  requireValue(record(source, keys) && source.repository === 'microsoft/waza' &&
    sha(source.base) && sha(source.target) && source.base !== source.target &&
    decimal(source.run) && decimal(source.attempt), 'Malformed review source');
  if (source.event === 'pull_request') requireValue(positiveInt(source.pr) && sha(source.head) &&
    source.head !== source.target, 'Malformed pull request source');
  return keys;
}
function modelFamily(model) {
  if (typeof model !== 'string' || !/^[a-z0-9][a-z0-9.-]{0,63}$/.test(model)) return;
  if (['human', 'dependabot'].includes(model)) return model;
  return /^hydrafusion(?:-max)?$/.test(model) ? 'fusion' :
    /^(gpt|claude|gemini|grok|mai|deepseek|mistral)-[a-z0-9]/.exec(model)?.[1];
}

function candidates(authors) {
  requireValue(Array.isArray(authors) && authors.length > 0 && authors.every(author =>
    record(author, ['pr', 'head', 'model', 'attestation']) && positiveInt(author.pr) && sha(author.head) &&
    modelFamily(author.model) && positiveInt(author.attestation)) &&
    new Set(authors.map(author => author.pr)).size === authors.length, 'Unknown or duplicate author evidence');
  const families = new Set(authors.map(author => modelFamily(author.model)).filter(f => !['human', 'dependabot'].includes(f)));
  // Fusion may route to any family, including MAI, so no reviewer is confirmed independent of a routed author.
  if (families.has('fusion')) return [];
  if (families.has('mai')) return families.size === 1 ? ['gpt-6.1-sol'] : [];
  return ['hydrafusion', 'mai-code-2'];
}
function decode(bytes) {
  requireValue(Buffer.isBuffer(bytes) && bytes.length > 0 && bytes.length <= 64 * 1024,
    'Missing or oversized verdict');
  const text = utf8.decode(bytes);
  const value = JSON.parse(text);
  // The producer writes one compact JSON line. Round-trip equality also rejects duplicate keys.
  requireValue(`${JSON.stringify(value)}\n` === text, 'Noncanonical verdict encoding');
  return value;
}

function validateVerdict(bytes, expectedSource, expectedAuthors) {
  const verdict = decode(bytes);
  const fields = ['version', 'source', 'authors', 'attempts', 'verdict'];
  if (verdict?.verdict === 'findings') fields.push('findings');
  requireValue(record(verdict, fields) &&
    verdict.version === 1 && ['pass', 'findings', 'incomplete'].includes(verdict.verdict), 'Invalid v1 verdict');
  const oneLine = (text, max) => typeof text === 'string' && text.trim().length > 0 &&
    text.length <= max && !/[\u0000-\u001f\u007f]/u.test(text);
  if (verdict.verdict === 'findings') requireValue(Array.isArray(verdict.findings) &&
    verdict.findings.length > 0 && verdict.findings.length <= 10 && verdict.findings.every(finding =>
      record(finding, ['severity', 'path', 'line', 'message']) && ['high', 'medium'].includes(finding.severity) &&
      oneLine(finding.path, 300) && positiveInt(finding.line) && oneLine(finding.message, 500)), 'Invalid review findings');
  const keys = validateSource(expectedSource);
  validateSource(verdict.source);
  requireValue(keys.every(key => verdict.source[key] === expectedSource[key]), 'Stale or mismatched review source');
  const preferred = candidates(expectedAuthors);
  candidates(verdict.authors);
  const authorFamilies = new Set(expectedAuthors.map(author => modelFamily(author.model)));
  requireValue(verdict.authors.length === expectedAuthors.length && expectedAuthors.every(expected =>
    verdict.authors.some(author => Object.keys(expected).every(key => author[key] === expected[key]))) &&
    (expectedSource.event !== 'pull_request' || (expectedAuthors.length === 1 &&
      expectedAuthors[0].pr === expectedSource.pr && expectedAuthors[0].head === expectedSource.head)), 'Mismatched authors');
  requireValue(Array.isArray(verdict.attempts) && verdict.attempts.length > 0 &&
    verdict.attempts.length <= preferred.length, 'Missing or invalid reviewer attempts');
  for (const [index, attempt] of verdict.attempts.entries()) {
    if (index < verdict.attempts.length - 1) {
      requireValue(record(attempt, ['requested', 'outcome']) && attempt.requested === preferred[index] &&
        ['unavailable', 'unconfirmed'].includes(attempt.outcome), 'Invalid reviewer fallback');
      continue;
    }
    const family = modelFamily(attempt?.model);
    requireValue(record(attempt, ['requested', 'model', 'family', 'responseId']) &&
      attempt.requested === preferred[index] &&
      (attempt.requested === 'hydrafusion' || attempt.model === attempt.requested) &&
      family && family === attempt.family && !['fusion', 'human', 'dependabot'].includes(family) && !authorFamilies.has(family) &&
      typeof attempt.responseId === 'string' && /^[a-zA-Z0-9_-]{1,128}$/.test(attempt.responseId),
    'Missing or unconfirmed effective reviewer');
  }
  return verdict;
}
function validatePassingVerdict(...args) {
  const verdict = validateVerdict(...args);
  requireValue(verdict.verdict === 'pass', `Nonpassing review: ${verdict.verdict}`);
  return verdict;
}
module.exports = { candidates, modelFamily, validatePassingVerdict, validateSource, validateVerdict };
