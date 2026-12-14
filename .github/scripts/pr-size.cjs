'use strict';

// Default PR size: changed lines (additions + deletions) above this need a stack layer or a justification.
const LIMIT = 400;
const GITHUB_FILE_LIST_CAP = 3000;
const MIN_JUSTIFICATION = 10;
const LOCKFILES = new Set(['package-lock.json', 'npm-shrinkwrap.json', 'yarn.lock', 'pnpm-lock.yaml', 'go.sum', 'go.work.sum']);
const FIXTURE_SEGMENTS = new Set(['testdata', 'fixtures', 'golden']);

// Excluded: gh-aw lock files, dependency lockfiles, built dashboard assets, and golden/fixture data.
function excludedPath(file) {
  const parts = String(file).split('/');
  const name = parts.at(-1);
  if (name.endsWith('.lock.yml') || LOCKFILES.has(name) || name.endsWith('.golden')) return true;
  if (file.startsWith('web/dist/')) return true;
  return parts.slice(0, -1).some(segment => FIXTURE_SEGMENTS.has(segment));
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

// Markers inside HTML comments or fenced code (such as the PR template's examples) do not count.
function visibleBody(body) {
  const text = String(body ?? '').replace(/\r\n?/g, '\n').replace(/<!--[\s\S]*?(?:-->|$)/g, '');
  let fence = null;
  const visible = [];
  for (const line of text.split('\n')) {
    const opener = /^[ \t]*(`{3,}|~{3,})/.exec(line)?.[1];
    if (fence) {
      if (opener && opener[0] === fence[0] && opener.length >= fence.length && !line.trim().slice(opener.length)) fence = null;
    } else if (opener) {
      fence = opener;
    } else {
      visible.push(line);
    }
  }
  return visible.join('\n');
}

function bodyMarker(body) {
  const text = visibleBody(body);
  const stack = /^[ \t]*stack:[ \t]*(\d+)[ \t]*\/[ \t]*(\d+)[ \t]*$/im.exec(text);
  if (stack) {
    const [layer, total] = [Number(stack[1]), Number(stack[2])];
    if (layer >= 1 && total >= 2 && layer <= total) return { kind: 'stack', layer, total };
  }
  const large = /^[ \t]*size:large\b[ \t]*[:\-\u2013\u2014]?[ \t]*(.*)$/im.exec(text);
  if (large && large[1].trim().length >= MIN_JUSTIFICATION) return { kind: 'size:large', reason: large[1].trim() };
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
  if (counted <= LIMIT) return { ok: true, counted, skipped, marker, message: `Within the default PR size: ${counts}` };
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
  const files = await github.paginate(github.rest.pulls.listFiles, {
    owner: context.repo.owner, repo: context.repo.repo, pull_number: pr.number, per_page: 100,
  });
  const result = evaluate({ files, body: pr.body, expectedFiles: pr.changed_files });
  await core.summary.addHeading('PR size', 2).addRaw(result.message, true).write();
  if (result.ok) core.notice(result.message);
  else core.setFailed(result.message);
  return result;
}

module.exports = { LIMIT, bodyMarker, check, countChangedLines, evaluate, excludedPath };
