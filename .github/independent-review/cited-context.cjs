'use strict';
const { spawnSync } = require('node:child_process');
const { mkdtempSync, rmSync, writeFileSync } = require('node:fs');
const { tmpdir } = require('node:os');
const { join } = require('node:path');
const fileCap = 8 * 1024, sectionCap = 81 * 1024, blobCap = 1024 * 1024;
const utf8 = new TextDecoder('utf-8', { fatal: true, ignoreBOM: true });
const fits = entry => Buffer.byteLength(JSON.stringify(entry)) <= fileCap;
const isOid = value => typeof value === 'string' && value.length === 40 && /^[0-9a-f]+$/.test(value);
const hunks = patch => [...patch.matchAll(/^@@ -(\d+)(?:,(\d+))? \+(\d+)(?:,(\d+))? @@(?: .*)?\r?$/gm)]
  .map(([, old, oldCount = 1, next, count = 1]) => [Number(old), Number(oldCount), Number(next), Number(count)]);

function blobAt(git, commit, path) {
  if (path.split('/').some(part => !part || part === '.' || part === '..')) return null;
  const record = git('--literal-pathspecs', 'ls-tree', '--full-tree', '-zl', commit, '--', path);
  const tab = record.indexOf(9);
  if (tab < 0 || !record.subarray(tab + 1).equals(Buffer.from(`${path}\0`))) return null;
  const match = /^100(?:644|755) blob ([0-9a-f]{40}) +(\d+)$/.exec(record.subarray(0, tab).toString('ascii'));
  return match ? { blob: match[1], size: Number(match[2]) } : null;
}

function headLine(line, changes) {
  let offset = 0;
  for (const [old, oldCount, next, count] of changes) {
    if (line < next || (!count && line === next)) break;
    if (line < next + count) return null;
    offset += oldCount - count;
  }
  return line + offset;
}

// Perturb just the cited line in scratch so Git can locate its function-context hunk.
function enclosing(lines, line) {
  if (!Number.isSafeInteger(line) || line < 1 || line > lines.length) return null;
  const cwd = mkdtempSync(join(tmpdir(), 'waza-citation-'));
  try {
    const changed = [...lines];
    changed[line - 1] += ' waza-citation';
    writeFileSync(join(cwd, 'before'), lines.join('\n') + '\n');
    writeFileSync(join(cwd, 'after'), changed.join('\n') + '\n');
    const result = spawnSync('git', ['--no-replace-objects', 'diff', '--no-index', '--no-ext-diff', '--no-textconv',
      '--no-color', '--text', '--no-indent-heuristic', '--diff-algorithm=myers', '--unified=0', '--function-context', 'before', 'after'],
    { cwd, encoding: 'utf8', timeout: 15_000, maxBuffer: blobCap * 2 });
    if (result.error) throw result.error;
    if (result.status !== 1) throw new Error('Could not locate cited function with Git');
    const ranges = hunks(result.stdout);
    const [startLine, count, next, nextCount] = ranges[0] ?? [];
    if (ranges.length !== 1 || next !== startLine || nextCount !== count ||
      line < startLine || line >= startLine + count || startLine + count - 1 > lines.length) return null;
    return { startLine, text: lines.slice(startLine - 1, startLine - 1 + count).join('\n') };
  } finally { rmSync(cwd, { recursive: true, force: true }); }
}

function citedFile(git, { head, target }, path, cited) {
  const meta = blobAt(git, head, path);
  const unavailable = reason => ({ path, blob: meta?.blob ?? null, kind: 'unavailable', reason });
  if (!meta) return unavailable('not a regular file at the head');
  if (meta.size > blobCap) return unavailable('blob exceeds the scan limit');
  const bytes = git('cat-file', 'blob', meta.blob);
  if (bytes.length !== meta.size) throw new Error('Cited blob size does not match its tree entry');
  if (bytes.includes(0)) return unavailable('not UTF-8 text');
  let text;
  try { text = utf8.decode(bytes); } catch (error) {
    if (error.code !== 'ERR_ENCODING_INVALID_ENCODED_DATA') throw error;
    return unavailable('not UTF-8 text');
  }
  const { blob } = meta;
  const whole = { path, blob, kind: 'whole', excerpts: [{ startLine: 1, text }] };
  if (fits(whole)) return whole;
  const merged = blobAt(git, target, path);
  if (!merged || merged.size > blobCap) return unavailable('cannot map test-merge lines to the head');
  const changes = merged.blob === blob ? [] : hunks(git('diff', '--no-ext-diff', '--no-textconv', '--no-color',
    '--text', '--no-indent-heuristic', '--diff-algorithm=myers', '--inter-hunk-context=0', '--unified=0', blob, merged.blob, '--').toString());
  if (merged.blob !== blob && !changes.length) throw new Error('Missing line mapping for differing cited blobs');
  const lines = text.replace(/\n$/, '').split('\n');
  let excerpts = [], omitted = [...cited];
  for (const line of cited) {
    const mapped = headLine(line, changes);
    if (mapped === null) continue;
    const excerpt = excerpts.find(item => mapped >= item.startLine && mapped < item.startLine + item.text.split('\n').length)
      ?? enclosing(lines, mapped);
    if (!excerpt) continue;
    const next = excerpts.includes(excerpt) ? excerpts : [...excerpts, excerpt];
    const remaining = omitted.filter(value => value !== line);
    if (!fits({ path, blob, kind: 'functions', excerpts: next, omitted: remaining })) continue;
    excerpts = next;
    omitted = remaining;
  }
  return excerpts.length ? { path, blob, kind: 'functions', excerpts, omitted } : unavailable('no mapped function fits');
}

function citedContext(source, findings, git) {
  if (!isOid(source.head) || !isOid(source.target)) throw new Error('Invalid citation revisions');
  const paths = new Map();
  for (const { path, line } of findings) {
    if (!paths.has(path)) paths.set(path, new Set());
    paths.get(path).add(line);
  }
  const files = [...paths].map(([path, lines]) => citedFile(git, source, path, lines));
  const context = JSON.stringify({ head: source.head, files });
  if (Buffer.byteLength(context) > sectionCap) throw new Error('Cited context exceeds the review cap');
  return context;
}

module.exports = { citedContext };
