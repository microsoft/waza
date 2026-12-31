'use strict';
const { createHash } = require('node:crypto');
const { TextDecoder } = require('node:util');
const utf8 = new TextDecoder('utf-8', { fatal: true, ignoreBOM: true });
const sha = value => typeof value === 'string' && /^[a-f0-9]{40}$/.test(value) && value.length === 40;
const decimal = value => typeof value === 'string' && /^[1-9][0-9]{0,19}$/.test(value);
const positiveInt = value => Number.isSafeInteger(value) && value > 0;
const record = (value, keys) => value !== null && typeof value === 'object' &&
  !Array.isArray(value) && Object.keys(value).length === keys.length &&
  keys.every(key => Object.hasOwn(value, key));
const reviewSha256 = text => createHash('sha256').update(text, 'utf8').digest('hex');
const findingsText = findings => JSON.stringify(findings.map(({ severity, path, line, message }) => ({ severity, path, line, message })));
const confirmationSha256 = (diff, findings, context) => reviewSha256(JSON.stringify([diff, findingsText(findings), context]));

const requireValue = (condition, message) => { if (!condition) throw new Error(message); };
// A reviewed source binds the diff and, for findings, the ordered claims and cited context.
function validateSource(source, reviewed = false) {
  const keys = ['event', 'repository', 'base', 'target', 'run', 'attempt', 'pr', 'head', ...reviewed ? ['reviewSha256'] : []];
  requireValue(source?.event === 'pull_request', 'Unsupported review event');
  requireValue(record(source, keys) && source.repository === 'microsoft/waza' &&
    sha(source.base) && sha(source.target) && source.base !== source.target &&
    decimal(source.run) && decimal(source.attempt), 'Malformed review source');
  requireValue(positiveInt(source.pr) && sha(source.head) && source.head !== source.target, 'Malformed pull request source');
  requireValue(!reviewed || /^[a-f0-9]{64}$/.test(source.reviewSha256), 'Malformed reviewed text digest');
  return keys;
}
function modelFamily(model) {
  if (typeof model !== 'string' || !/^[a-z0-9][a-z0-9.-]{0,63}$/.test(model)) return;
  if (['human', 'dependabot'].includes(model)) return model;
  return /^hydrafusion(?:-max)?$/.test(model) ? 'fusion' :
    /^(gpt|claude|gemini|grok|mai|deepseek|mistral)-[a-z0-9]/.exec(model)?.[1];
}

function candidates(authors) {
  const [author] = Array.isArray(authors) && authors.length === 1 ? authors : [];
  requireValue(record(author, ['pr', 'head', 'model', 'attestation']) && positiveInt(author.pr) && sha(author.head) &&
    modelFamily(author.model) && positiveInt(author.attestation), 'Expected exactly one valid author attestation');
  const family = modelFamily(author.model);
  // Fusion may route to any family, including MAI, so no reviewer is confirmed independent of a routed author.
  if (family === 'fusion') return [];
  return family === 'mai' ? ['gpt-6.1-sol'] : ['hydrafusion', 'mai-code-2'];
}
// A finding blocks only when a family independent of both the author and the deciding reviewer confirms it.
function confirmers(authors, reviewerFamily) {
  const excluded = new Set([modelFamily(authors[0].model), reviewerFamily]);
  // Pinned to models Actions probe runs 51604402263 and 52887542391 (#1830) proved callable. claude-sonnet-5.5 is left out:
  // it refuted findings that were later fixed, and a wrong refutation passes the PR while no valid reply blocks it.
  return ['gpt-6.1-sol', 'claude-haiku-5.5', 'mai-code-2'].filter(model => !excluded.has(modelFamily(model)));
}
const oneLine = (text, max) => typeof text === 'string' && text.trim().length > 0 &&
  text.length <= max && !/[\u0000-\u001f\u007f]/u.test(text);
function validFindings(findings, dispositions) {
  return Array.isArray(findings) && findings.length > 0 && findings.length <= 10 && findings.every(finding =>
    record(finding, ['severity', 'path', 'line', 'message', ...dispositions ? ['disposition'] : []]) &&
    ['high', 'medium'].includes(finding.severity) && oneLine(finding.path, 300) && positiveInt(finding.line) &&
    oneLine(finding.message, 500) && (!dispositions || dispositions.includes(finding.disposition)));
}
const effectiveAttempt = attempt => record(attempt, ['requested', 'model', 'family', 'responseId']) &&
  modelFamily(attempt.model) === attempt.family && typeof attempt.responseId === 'string' &&
  /^[a-zA-Z0-9_-]{1,128}$/.test(attempt.responseId);
const fallbackAttempt = (attempt, requested) => record(attempt, ['requested', 'outcome']) &&
  attempt.requested === requested && ['unavailable', 'unconfirmed', 'invalid'].includes(attempt.outcome);
function validateConfirmation(verdict, authors) {
  const pool = confirmers(authors, verdict.attempts.at(-1).family), chain = verdict.confirmer;
  requireValue(Array.isArray(chain) && chain.length <= pool.length, 'Invalid confirmer attempts');
  const effective = chain.length > 0 && Object.hasOwn(Object(chain.at(-1)), 'model');
  requireValue(chain.every((attempt, index) => effective && index === chain.length - 1 ?
    effectiveAttempt(attempt) && attempt.requested === pool[index] && attempt.model === attempt.requested :
    fallbackAttempt(attempt, pool[index])) && (effective || chain.length === pool.length), 'Invalid confirmer attempts');
  requireValue(validFindings(verdict.findings, effective ? ['confirmed', 'refuted'] : ['unverified']),
    'Invalid finding dispositions');
  requireValue((verdict.verdict === 'pass') === verdict.findings.every(finding => finding.disposition === 'refuted'),
    'Verdict disagrees with its confirmation');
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
  const confirmed = verdict !== null && typeof verdict === 'object' && Object.hasOwn(verdict, 'findings');
  if (confirmed) fields.push('findings', 'confirmer');
  requireValue(record(verdict, fields) &&
    verdict.version === 1 && ['pass', 'findings', 'incomplete'].includes(verdict.verdict), 'Invalid v1 verdict');
  requireValue(confirmed ? verdict.verdict !== 'incomplete' : verdict.verdict !== 'findings', 'Invalid review findings');
  const keys = validateSource(expectedSource, true);
  validateSource(verdict.source, true);
  requireValue(keys.every(key => verdict.source[key] === expectedSource[key]), 'Stale or mismatched review source');
  const preferred = candidates(expectedAuthors);
  candidates(verdict.authors);
  const authorFamilies = new Set(expectedAuthors.map(author => modelFamily(author.model)));
  requireValue(verdict.authors.length === expectedAuthors.length && expectedAuthors.every(expected =>
    verdict.authors.some(author => Object.keys(expected).every(key => author[key] === expected[key]))) &&
    expectedAuthors[0].pr === expectedSource.pr && expectedAuthors[0].head === expectedSource.head, 'Mismatched authors');
  requireValue(Array.isArray(verdict.attempts) && verdict.attempts.length > 0 &&
    verdict.attempts.length <= preferred.length, 'Missing or invalid reviewer attempts');
  for (const [index, attempt] of verdict.attempts.entries()) {
    if (index < verdict.attempts.length - 1) {
      requireValue(fallbackAttempt(attempt, preferred[index]), 'Invalid reviewer fallback');
      continue;
    }
    requireValue(effectiveAttempt(attempt) && attempt.requested === preferred[index] &&
      (attempt.requested === 'hydrafusion' || attempt.model === attempt.requested) &&
      !['fusion', 'human', 'dependabot'].includes(attempt.family) && !authorFamilies.has(attempt.family),
    'Missing or unconfirmed effective reviewer');
  }
  if (confirmed) validateConfirmation(verdict, expectedAuthors);
  return verdict;
}
function validatePassingVerdict(...args) {
  const verdict = validateVerdict(...args);
  requireValue(verdict.verdict === 'pass', `Nonpassing review: ${verdict.verdict}`);
  return verdict;
}
module.exports = { candidates, confirmationSha256, confirmers, findingsText, modelFamily, reviewSha256, validatePassingVerdict, validateSource, validateVerdict, validFindings };
