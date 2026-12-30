'use strict';

const repository = 'microsoft/waza';
const tool = 'publish_typist_finding';
const fields = new Set(['type', 'output_id', 'surface', 'fingerprint', 'body']);
const surfacePattern = /^[a-z0-9]+(?:-[a-z0-9]+)*$/;
const fingerprintPattern = /^typist\/([a-z0-9-]+)(?:\/[A-Za-z0-9][A-Za-z0-9._-]*){3}$/;

function finding(output) {
  const { items, errors } = JSON.parse(output) ?? {};
  if (!Array.isArray(items) || items.length !== 1 || !Array.isArray(errors) || errors.length !== 0) {
    return null;
  }
  const item = items[0];
  if (item?.type !== tool || Object.keys(item).some(key => !fields.has(key))) return null;
  const { surface, fingerprint, body } = item;
  if (typeof surface !== 'string' || surface.length > 64 || !surfacePattern.test(surface)) return null;
  if (typeof fingerprint !== 'string' || fingerprint.length > 160 || fingerprint !== fingerprint.trim() ||
      fingerprint.match(fingerprintPattern)?.[1] !== surface) return null;
  if (typeof body !== 'string' || !body.trim() || Array.from(body).length > 10_000 ||
      /[\p{Cc}]/u.test(body.replace(/[\t\r\n]/g, '')) || /\btypist\//i.test(body)) return null;
  return { surface, fingerprint, body };
}

async function historyStatus(github, kind, term, field) {
  let response;
  try {
    response = await github.rest.search.issuesAndPullRequests({
      q: `repo:${repository} is:${kind} "${term}" in:${field}`,
      per_page: 1,
    });
  } catch (error) {
    return `search failed (${Number.isInteger(error?.status) ? `HTTP ${error.status}` : 'no HTTP status'})`;
  }
  const { status, data, headers } = response ?? {};
  if (status !== 200 || data?.incomplete_results !== false ||
      !Number.isSafeInteger(data.total_count) || data.total_count < 0 ||
      !Array.isArray(data.items) || data.items.length !== Math.min(data.total_count, 1)) {
    return 'search returned incomplete or malformed evidence';
  }
  if (data.total_count !== 0) return 'a possible duplicate was found';
  if (headers?.link) return 'search returned unexpected pagination';
  return null;
}

async function publish({ github, core, createIssue, sanitizeContent }, output) {
  let proposal;
  try {
    proposal = finding(output);
  } catch (error) {
    if (!(error instanceof SyntaxError)) throw error;
  }
  if (!proposal) {
    core.warning('Typist wrote no issue: expected one valid finding and no safe-output errors.');
    return;
  }
  const { surface, fingerprint, body } = proposal;
  const summary = surface.replaceAll('-', ' ');
  const sanitized = sanitizeContent(body, { maxBotMentions: 1 }).trim();
  if (!sanitized) {
    core.warning('Typist wrote no issue: sanitized finding body is empty.');
    return;
  }

  for (const kind of ['issue', 'pr']) {
    for (const [term, field] of [[summary, 'title'], [fingerprint, 'body']]) {
      const reason = await historyStatus(github, kind, term, field);
      if (reason) {
        core.warning(`Typist wrote no issue: ${kind} ${field} ${reason}.`);
        return;
      }
    }
  }

  const result = await createIssue({
    owner: 'microsoft',
    repo: 'waza',
    title: `[typist] Type contract review: ${summary}`,
    body: `${sanitized}\n\n### Fingerprint\n\n\`${fingerprint}\``,
    labels: ['type:bug', 'type:infrastructure', 'web'],
  });
  core.info(result.staged ? 'Typist preview: complete negative duplicate checks; no issue written.'
    : `Typist created ${result.issue.html_url}`);
}

module.exports = { publish };
