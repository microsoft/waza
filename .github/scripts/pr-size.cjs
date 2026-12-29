'use strict';

// Default PR size: changed lines (additions + deletions) above this need a stack layer or a justification.
const LIMIT = 400;
const GITHUB_FILE_LIST_CAP = 3000;
const MIN_JUSTIFICATION = 10;
const LOCKFILES = new Set(['package-lock.json', 'npm-shrinkwrap.json', 'yarn.lock', 'pnpm-lock.yaml', 'go.sum', 'go.work.sum']);
const FIXTURE_SEGMENTS = new Set(['testdata', 'fixtures', 'golden']);
// Helper code in a fixture directory is reviewable source, so it still counts.
const CODE_EXTENSION = /\.(?:go|[cm]?[jt]sx?|sh|py|ps1|cs|html?|css|sql|rs|java|rb)$/;

// Excluded: gh-aw lock files, dependency lockfiles, built dashboard assets, and golden/fixture data.
function excludedPath(file) {
  const parts = String(file).split('/');
  const name = parts.at(-1);
  if (name.endsWith('.lock.yml') || LOCKFILES.has(name) || name.endsWith('.golden')) return true;
  if (file.startsWith('web/dist/')) return true;
  return !CODE_EXTENSION.test(name) && parts.slice(0, -1).some(segment => FIXTURE_SEGMENTS.has(segment));
}

// A rename is excluded only when both sides are, so moving code into testdata/ cannot hide it.
function excluded(file) {
  return excludedPath(file.filename) && (!file.previous_filename || excludedPath(file.previous_filename));
}

function countChangedLines(files) {
  let counted = 0;
  let skipped = 0;
  for (const file of files) {
    const lines = (file.additions ?? 0) + (file.deletions ?? 0);
    if (excluded(file)) skipped += lines;
    else counted += lines;
  }
  return { counted, skipped };
}

// A marker is a whole line outside fenced code blocks and outside HTML comments that begin a line
// (such as the PR template's examples). Inline code and mid-line comments are not parsed, so a
// comment opened mid-line does not hide later lines (accepted limitation; see AGENTS.md).
function visibleLines(body) {
  let fence = null;
  let comment = false;
  const visible = [];
  for (const line of String(body ?? '').replace(/\r\n?/g, '\n').split('\n')) {
    if (comment) {
      comment = !line.includes('-->');
      continue;
    }
    const opener = /^ {0,3}(`{3,}|~{3,})(.*)$/.exec(line);
    if (fence) {
      if (opener && opener[1][0] === fence[0] && opener[1].length >= fence.length && !opener[2].trim()) fence = null;
      continue;
    }
    // A backtick fence's info string cannot contain backticks; such a line is inline code instead.
    if (opener && !(opener[1][0] === '`' && opener[2].includes('`'))) {
      fence = opener[1];
      continue;
    }
    const start = /^ {0,3}<!--/.exec(line);
    if (start) {
      comment = !line.slice(start[0].length).includes('-->');
      continue;
    }
    visible.push(line);
  }
  return visible;
}

function bodyMarker(body) {
  const text = visibleLines(body).join('\n');
  // Up to three leading spaces, as in Markdown; deeper indentation is an indented code block.
  for (const [, n, m] of text.matchAll(/^ {0,3}stack:[ \t]*(\d+)[ \t]*\/[ \t]*(\d+)[ \t]*$/gim)) {
    const [layer, total] = [Number(n), Number(m)];
    if (layer >= 1 && total >= 2 && layer <= total) return { kind: 'stack', layer, total };
  }
  for (const [, reason] of text.matchAll(/^ {0,3}size:large\b[ \t]*[:\-\u2013\u2014]?[ \t]*(.*)$/gim)) {
    if (reason.trim().length >= MIN_JUSTIFICATION) return { kind: 'size:large', reason: reason.trim() };
  }
  return null;
}

function evaluate({ files, body, expectedFiles }) {
  if (Number.isSafeInteger(expectedFiles) && files.length !== expectedFiles) {
    return { ok: false, message: `Could not size this PR: GitHub listed ${files.length} of ${expectedFiles} changed files ` +
      `(the file API stops at ${GITHUB_FILE_LIST_CAP}). Split the PR into stack layers.` };
  }
  const { counted, skipped } = countChangedLines(files);
  const marker = bodyMarker(body);
  const counts = `${counted} changed lines counted (${skipped} excluded as generated, lockfile or fixture data); default limit ${LIMIT}.`;
  if (counted <= LIMIT) {
    const declared = marker ? ` Marker: ${marker.kind === 'stack' ? `stack ${marker.layer}/${marker.total}` : 'size:large'}.` : '';
    return { ok: true, counted, skipped, marker, message: `Within the default PR size: ${counts}${declared}` };
  }
  if (marker?.kind === 'stack') {
    return { ok: true, counted, skipped, marker, message: `Stack layer ${marker.layer}/${marker.total} declared: ${counts} ` +
      'Each layer should still stay within the limit where possible.' };
  }
  if (marker) return { ok: true, counted, skipped, marker, message: `size:large justified ("${marker.reason}"): ${counts}` };
  return { ok: false, counted, skipped, marker, message: `PR exceeds the default size: ${counts} Split it into stack layers ` +
    '(branch layer N from layer N-1, target that branch, land bottom-up) and add a `stack: N/M` line to the PR body, ' +
    `or add a \`size:large: <reason>\` line (at least ${MIN_JUSTIFICATION} characters) explaining why it cannot be split. ` +
    'See AGENTS.md "PR size and stacking".' };
}

async function check({ github, context, core }) {
  const pr = context.payload.pull_request;
  if (!pr) throw new Error('PR size check requires a pull_request event.');
  let body = pr.body;
  let expectedFiles = pr.changed_files;
  let fallbackWarning = null;
  if (typeof github?.rest?.pulls?.get === 'function') {
    try {
      const response = await github.rest.pulls.get({
        owner: context.repo.owner, repo: context.repo.repo, pull_number: pr.number,
      });
      if (response?.data) {
        body = response.data.body;
        if (response.data.changed_files !== undefined) expectedFiles = response.data.changed_files;
      }
    } catch (err) {
      const detail = err instanceof Error ? err.message : String(err);
      fallbackWarning = `Failed to fetch live PR #${pr.number} metadata (${detail}); evaluating event payload data instead.`;
      if (typeof core.warning === 'function') core.warning(fallbackWarning);
    }
  }
  const files = await github.paginate(github.rest.pulls.listFiles, {
    owner: context.repo.owner, repo: context.repo.repo, pull_number: pr.number, per_page: 100,
  });
  const result = evaluate({ files, body, expectedFiles });
  const summaryMessage = fallbackWarning ? `${result.message}\n\nWarning: ${fallbackWarning}` : result.message;
  await core.summary.addHeading('PR size', 2).addRaw(summaryMessage, true).write();
  if (result.ok) core.notice(result.message);
  else core.setFailed(result.message);
  return result;
}

module.exports = { LIMIT, bodyMarker, check, countChangedLines, evaluate, excludedPath, visibleLines };
