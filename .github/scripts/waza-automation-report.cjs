'use strict';

const crypto = require('node:crypto');
const fs = require('node:fs');

const REPO = Object.freeze({ owner: 'microsoft', repo: 'waza' });
const BOT = 'github-actions[bot]';
const REQUEST_LIMIT = 800;
// Open automated-analysis issues across all report workflows; reaching it fails closed.
const OPEN_REPORT_CAP = 500;

function createRequestBudget(limit = REQUEST_LIMIT) {
  if (!Number.isSafeInteger(limit) || limit < 1) throw new Error('Invalid request budget.');
  let used = 0;
  return Object.freeze({
    limit,
    get used() { return used; },
    consume(route = 'GitHub request') {
      used += 1;
      if (used > limit) throw new Error(`GitHub request budget exceeded (${limit}) at ${route}.`);
      return used;
    },
  });
}

function sanitizeText(value, limit = 400) {
  let text = typeof value === 'string' ? value : '';
  text = text
    .replace(/!\[([^\]]*)\]\([^)]*\)/g, '$1')
    .replace(/\[([^\]]+)\]\([^)]*\)/g, '$1')
    .replace(/<[^>]*>/g, ' ')
    // GitHub decodes character references before mentions, references and autolinks, so none may survive.
    .replace(/&/g, ' and ')
    // No word boundary: a scheme or www. glued to a preceding character still autolinks.
    .replace(/https?:\/\/\S+/gi, '')
    .replace(/www\.\S+/gi, '')
    .replace(/\/\/\S+/g, '')
    // Brackets could form a link reference definition across list items.
    .replace(/\[/g, '(').replace(/\]/g, ')')
    // Strip host-shaped text, but keep bare decimals, versions and ratios (1.99, v0.30.0, 1.6x); anything with a path is stripped.
    .replace(/\b(?:www\.)?[a-z0-9-]+(?:\.[a-z0-9-]+)+(?::\d+)?(?:\/[^\s]*)?/gi, host => (/^v?\d+(?:\.\d+)+x?$/i.test(host) ? host : ''))
    .replace(/@/g, '')
    .replace(/`/g, "'")
    .replace(/#(?=\d)/g, 'no. ')
    .replace(/\bGH-(?=\d)/gi, 'GH ')
    // A SHA has at least one hex letter; all-digit tokens are run IDs and other evidence.
    .replace(/\b(?=[0-9]*[a-f])[0-9a-f]{7,40}\b/gi, '(sha)')
    .replace(/[\u0000-\u0008\u000b\u000c\u000e-\u001f\u007f\u061c\u200e\u200f\u202a-\u202e\u2066-\u206f]/g, ' ')
    .replace(/\s+/g, ' ')
    .trim();
  return text.slice(0, limit);
}

// Escapes a sanitized value for a Markdown table cell; backslashes first so an escaped pipe cannot be unescaped.
function tableCell(value) {
  return value.replace(/\\/g, '\\\\').replace(/\|/g, '\\|');
}

function sanitizeBranch(value) {
  const branch = typeof value === 'string' ? value : '';
  return /^[A-Za-z0-9](?:[A-Za-z0-9._/-]{0,198})$/.test(branch) ? branch : '';
}

async function request(github, budget, route, params) {
  budget.consume(route);
  return github.request(route, params);
}

// A short page ends the list only when GitHub does not advertise another page.
function hasNextPage(response) {
  const header = response?.headers?.link;
  return typeof header === 'string' && /rel="next"/.test(header);
}

async function paginateWithCap(github, budget, route, params, cap, transform = response => response.data) {
  if (!Number.isSafeInteger(cap) || cap < 1) throw new Error('Invalid pagination cap.');
  const items = [];
  const perPage = 100;
  let declaredTotal = null;
  for (let page = 1; ; page += 1) {
    const response = await request(github, budget, route, { ...params, per_page: perPage, page });
    const current = transform(response);
    if (!Array.isArray(current)) throw new Error(`Unexpected page shape for ${route}.`);
    if (response.data && Object.hasOwn(response.data, 'total_count')) {
      const total = response.data.total_count;
      if (!Number.isSafeInteger(total) || total < 0) throw new Error(`Invalid inventory total for ${route}.`);
      if (declaredTotal !== null && declaredTotal !== total) {
        throw new Error(`Inventory total changed for ${route}: ${declaredTotal} -> ${total}.`);
      }
      declaredTotal = total;
    }
    if (items.length + current.length > cap) throw new Error(`Pagination cap ${cap} exceeded for ${route}.`);
    items.push(...current);
    if (declaredTotal !== null && items.length > declaredTotal) {
      throw new Error(`Incomplete inventory for ${route}: received more items than total_count ${declaredTotal}.`);
    }
    if (items.length === cap) throw new Error(`Pagination cap ${cap} reached for ${route}.`);
    if (current.length === 0 || (current.length < perPage && !hasNextPage(response))) {
      if (declaredTotal !== null && items.length !== declaredTotal) {
        throw new Error(`Incomplete inventory for ${route}: received ${items.length} of ${declaredTotal} items.`);
      }
      return items;
    }
  }
}

function sha256(value) {
  return crypto.createHash('sha256').update(value).digest('hex');
}

function markerRegex(kind) {
  return new RegExp(`<!-- waza-${kind}:v1 workflow=([^\\s]+) run=(\\d+) (?:snapshot=([0-9a-f]{64}) fingerprints=([A-Za-z0-9+/=]+)|week=(\\d{4}-W\\d{2})) -->`, 'g');
}

function parseMarker(body, kind) {
  if (typeof body !== 'string') return null;
  const regex = markerRegex(kind);
  const found = [...body.matchAll(regex)];
  if (found.length !== 1) return null;
  const [, workflow, run, snapshot, encoded, week] = found[0];
  let fingerprints = null;
  if (encoded) {
    try {
      const decoded = JSON.parse(Buffer.from(encoded, 'base64').toString('utf8'));
      if (!Array.isArray(decoded) || decoded.some(item => typeof item !== 'string')) return null;
      fingerprints = decoded;
    } catch {
      return null;
    }
  }
  if (snapshot) {
    const actual = sha256(fingerprints.slice().sort().join('\n'));
    if (snapshot !== actual) return null;
  }
  return { workflow, run_id: Number(run), snapshot: snapshot ?? null, fingerprints, week: week ?? null };
}

async function verifiedMarkers(github, budget, issues, kind, workflowPath, cap = 50) {
  const verified = [];
  for (const issue of issues) {
    if (issue.user?.login !== BOT || typeof issue.body !== 'string') continue;
    const marker = parseMarker(issue.body, kind);
    if (!marker || marker.workflow !== workflowPath || !Number.isSafeInteger(marker.run_id) || marker.run_id < 1) continue;
    let run;
    try {
      ({ data: run } = await request(github, budget, 'GET /repos/{owner}/{repo}/actions/runs/{run_id}',
        { ...REPO, run_id: marker.run_id }));
    } catch (error) {
      // A deleted originating run makes the marker unverifiable, not the whole scan.
      if (error.status === 404) continue;
      throw error;
    }
    if (run?.path !== workflowPath || Number(run.id) !== marker.run_id) continue;
    verified.push({ ...marker, issue_number: issue.number });
    if (verified.length >= cap) break;
  }
  return verified;
}

async function priorReports(github, budget, kind, workflowPath, now, days = 90, cap = 50) {
  const since = new Date(now.getTime() - days * 24 * 3600 * 1000);
  const candidates = [];
  const route = 'GET /repos/{owner}/{repo}/issues';
  const params = {
    ...REPO, state: 'all', labels: 'automated-analysis', since: since.toISOString(),
    sort: 'created', direction: 'desc',
  };
  for (let page = 1; ; page += 1) {
    const response = await request(github, budget, route, { ...params, per_page: 100, page });
    const current = response.data;
    if (!Array.isArray(current)) throw new Error(`Unexpected page shape for ${route}.`);
    for (const issue of current) {
      const createdAt = Date.parse(issue.created_at);
      if (Number.isNaN(createdAt) || createdAt < since.getTime()) continue;
      if (issue.user?.login !== BOT) continue;
      const marker = parseMarker(issue.body, kind);
      if (!marker || marker.workflow !== workflowPath) continue;
      candidates.push(issue);
    }
    if (current.length === 0 || (current.length < 100 && !hasNextPage(response))) break;
  }
  return verifiedMarkers(github, budget, candidates, kind, workflowPath, cap);
}

// Every open verified report for a workflow, newest first, independent of the bounded fingerprint memory.
async function openReports(github, budget, kind, workflowPath, cap = OPEN_REPORT_CAP) {
  const issues = await paginateWithCap(github, budget, 'GET /repos/{owner}/{repo}/issues',
    { ...REPO, state: 'open', labels: 'automated-analysis', sort: 'created', direction: 'desc' }, cap);
  const candidates = issues.filter(issue => issue.state === 'open' && issue.user?.login === BOT &&
    parseMarker(issue.body, kind)?.workflow === workflowPath);
  return verifiedMarkers(github, budget, candidates, kind, workflowPath, cap);
}

function writesEnabled(name) {
  return process.env[name] === 'true';
}

function safeOutputItems() {
  const outputPath = process.env.GH_AW_AGENT_OUTPUT;
  if (typeof outputPath !== 'string' || !outputPath) throw new Error('Safe-output artifact path is unavailable.');
  let parsed;
  try {
    parsed = JSON.parse(fs.readFileSync(outputPath, 'utf8'));
  } catch (error) {
    throw new Error(`Unable to read safe-output artifact ${outputPath}: ${error.message}`);
  }
  if (!Array.isArray(parsed.items)) throw new Error('Invalid safe-output envelope.');
  return parsed.items;
}

async function publishIssue(github, { budget, enabled, title, body, labels, core, reason }) {
  if (!enabled) {
    const markdown = `## Report preview\n\n${sanitizeText(reason, 500)}\n\nWrites are disabled. No issue was created.\n\n${body}`;
    if (core?.summary?.addRaw) await core.summary.addRaw(markdown).write();
    return { created: false, markdown };
  }
  budget.consume('POST /repos/{owner}/{repo}/issues');
  const response = await github.rest.issues.create({ ...REPO, title, body, labels });
  const markdown = `## Report published\n\n${sanitizeText(title, 300)}`;
  if (core?.summary?.addRaw) await core.summary.addRaw(markdown).write();
  return { created: true, number: response?.data?.number ?? null, markdown };
}

module.exports = {
  BOT,
  REPO,
  REQUEST_LIMIT,
  createRequestBudget,
  markerRegex,
  openReports,
  parseMarker,
  paginateWithCap,
  priorReports,
  publishIssue,
  request,
  safeOutputItems,
  sanitizeBranch,
  sanitizeText,
  sha256,
  tableCell,
  verifiedMarkers,
  writesEnabled,
};
