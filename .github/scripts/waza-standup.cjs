'use strict';

const fs = require('node:fs');
const { BOT, REPO, createRequestBudget, paginateWithCap, request, safeOutputItems, sha256, writesEnabled } = require('./waza-automation-report.cjs');
const ISSUE = 963;
const PATH = '.github/workflows/waza-standup.lock.yml';
const FILE = '/tmp/gh-aw/standup.json';
const TITLE = 'Waza daily standup (living report)';
const URL = 'https://github.com/microsoft/waza';
const DAY = 86_400_000;
const PR_LIMIT = 12, ISSUE_LIMIT = 8, CI_DAYS = 7, RUN_LIST_LIMIT = 1000;
const ISO = '\\d{4}-\\d\\d-\\d\\dT\\d\\d:\\d\\d:\\d\\dZ', time = new RegExp(`^${ISO}$`);
const iso = ms => new Date(ms).toISOString().replace('.000', '');
const checkpoint = new RegExp(`^<!-- waza-standup:v1 run=(\\d+) attempt=(\\d+) cutoff=(${ISO}) report=([a-f0-9]{64}) since=(${ISO}) previous=(\\d+)/(\\d+) -->\\r?$`, 'm');
const issueRoute = 'GET /repos/{owner}/{repo}/issues/{issue_number}';
const commentsRoute = `${issueRoute}/comments`;
const runRoute = 'GET /repos/{owner}/{repo}/actions/runs/{run_id}/attempts/{attempt_number}';
const prRoute = 'GET /repos/{owner}/{repo}/pulls';
const login = value => /^[a-z\d-]+(?:\[bot\])?$/i.test(value ?? '') ? value.replace('[bot]', ' (bot)') : 'unassigned';
const labels = item => item.labels.map(label => label.name);
const unique = items => {
  if (new Set(items.map(item => item.number)).size !== items.length) throw new Error('Duplicate inventory rows; rerun with a stable inventory.');
  return items;
};
async function reportComment(get, list) {
  const params = { issue_number: ISSUE };
  const issue = await get(issueRoute, params);
  if (issue.number !== ISSUE || issue.title !== TITLE || issue.state !== 'open' || issue.pull_request) throw new Error(`Unexpected standup target #${ISSUE}.`);
  const reports = (await list(commentsRoute, params)).filter(comment => comment.user?.login === BOT && comment.body?.includes('<!-- waza-standup:v1'));
  if (reports.length > 1) throw new Error('Multiple bot-owned standup comments; no update.');
  return reports[0] ?? null;
}

async function windowFor(get, context, comment) {
  const attempt = Number(process.env.GITHUB_RUN_ATTEMPT);
  const lookup = async (id, attempt) => {
    const run = await get(runRoute, { run_id: id, attempt_number: attempt });
    if (run.id !== id || run.path !== PATH || run.head_branch !== 'main' || run.run_attempt !== attempt || !time.test(run.run_started_at)) throw new Error('Standup run provenance unavailable.');
    return run;
  };
  const run = await lookup(context.runId, attempt);
  const cutoff = run.run_started_at;
  const markers = comment?.body.match(/<!-- waza-standup:v1\b/g) ?? [];
  const baseline = date => iso(Date.parse(date) - DAY);
  if (!markers.length) return { cutoff, since: baseline(cutoff), attempt, previous: '0/0' };
  const prior = comment.body.match(checkpoint);
  if (markers.length !== 1 || !prior || prior[5] >= prior[3] || prior[3] >= cutoff) throw new Error('Ambiguous or non-earlier standup checkpoint.');
  const completed = await lookup(Number(prior[1]), Number(prior[2]));
  if (completed.run_started_at !== prior[3] || completed.status !== 'completed') throw new Error('Previous standup attempt is not settled.');
  if (completed.conclusion === 'success') return { cutoff, since: prior[3], attempt, previous: `${prior[1]}/${prior[2]}` };
  const previous = `${prior[6]}/${prior[7]}`;
  const valid = previous === '0/0' ? prior[5] <= baseline(prior[3]) : await lookup(Number(prior[6]), Number(prior[7])).then(run =>
    run.run_started_at === prior[5] && run.status === 'completed' && run.conclusion === 'success');
  if (!valid) throw new Error('No verified recovery boundary for failed standup write.');
  return { cutoff, since: prior[5], attempt, previous };
}

async function closedWindow(raw, since, cutoff) {
  const rows = [];
  for (let page = 1; page <= 30; page += 1) {
    const { data: items, headers } = await raw(prRoute, { state: 'closed', sort: 'updated', direction: 'desc', per_page: 100, page });
    if (!Array.isArray(items) || items.some(item => !time.test(item.updated_at))) throw new Error('Incomplete closed PR window.');
    rows.push(...items.filter(item => item.updated_at > since));
    if (!items.length || items.at(-1).updated_at <= since || !/rel="next"/.test(headers?.link ?? '')) {
      return unique(rows).filter(item => item.merged_at > since && item.merged_at <= cutoff);
    }
  }
  throw new Error('Closed PR inventory exceeded 30 pages before reaching the boundary.');
}

function classify(files) {
  if (!files.length || files.length >= 3000 || files.some(file => !file.filename)) return 'Unknown';
  const paths = files.flatMap(file => [file.filename, file.previous_filename].filter(Boolean));
  const tests = /(?:_test\.go$|\.(?:test|spec)\.[^/]+$|(?:^|\/)(?:testdata|tests?|fixtures|e2e|__tests__)(?:\/|$))/;
  if (paths.some(path => !tests.test(path) && !/^docs\/(?:CI-CD-GUIDE|RELEASE|COMPATIBILITY)\.md$/.test(path) &&
      /^(?:(?:cmd|internal)\/.*\.go$|(?:web\/src|site\/src|docs|examples|samples|schemas|templates)\/|README\.md$|CHANGELOG\.md$)/.test(path))) return 'Product';
  return paths.every(path => tests.test(path) || /^(?:\.github\/|\.squad\/|(?:build|scripts)\/|AGENTS\.md$|Makefile$|docs\/(?:CI-CD-GUIDE|RELEASE|COMPATIBILITY)\.md$)/.test(path))
    ? 'Non-product' : 'Unknown';
}
const detailQuery = `query ($number:Int!) { repository(owner:"microsoft", name:"waza") {
  pullRequest(number:$number) { headRefOid mergeable reviewDecision
    reviewThreads(first:100) { pageInfo { hasNextPage } nodes { isResolved } }
  }
} }`;
async function prEvidence(github, budget, get, list, pr, branch) {
  const rules = await get('GET /repos/{owner}/{repo}/rules/branches/{branch}', { branch: pr.base.ref });
  const required = rules.filter(rule => rule.type === 'required_status_checks').flatMap(rule => rule.parameters.required_status_checks);
  budget.consume('GraphQL PR review and thread evidence');
  const detail = (await github.graphql(detailQuery, { number: pr.number })).repository?.pullRequest;
  if (detail?.headRefOid !== pr.head.sha) return { readiness: 'Unknown (head changed)', approvals: null, decision: 'unknown' };
  const params = { ref: pr.head.sha };
  const checks = await list('GET /repos/{owner}/{repo}/commits/{ref}/check-runs', params, res => res.data.check_runs);
  const statuses = await list('GET /repos/{owner}/{repo}/commits/{ref}/status', params, res => res.data.statuses);
  const reviews = await list(`${prRoute}/{pull_number}/reviews`, { pull_number: pr.number });
  const latest = new Map(reviews.filter(review => review.user && ['APPROVED', 'DISMISSED', 'CHANGES_REQUESTED'].includes(review.state))
    .sort((a, b) => a.id - b.id).map(review => [review.user.login, review]));
  const approvals = [...latest.values()].filter(review => review.state === 'APPROVED' && review.commit_id === pr.head.sha).length;
  const missing = required.filter(({ context, integration_id }) => {
    const states = checks.filter(check => check.name === context && (!integration_id || check.app?.id === integration_id)).map(check => check.conclusion);
    if (!integration_id) states.push(...statuses.filter(status => status.context === context).map(status => status.state));
    return !states.length || states.some(state => state !== 'success');
  }).length;
  const threads = detail.reviewThreads;
  let readiness = 'Checks-ready';
  if (pr.draft) readiness = 'Draft';
  else if (detail.mergeable === 'CONFLICTING' || detail.reviewDecision === 'CHANGES_REQUESTED' || threads.nodes.some(thread => !thread.isResolved)) readiness = 'Blocked (conflict or review)';
  else if (detail.mergeable !== 'MERGEABLE' || threads.pageInfo.hasNextPage || !required.length || pr.base.ref !== branch) readiness = 'Unknown (rules, conflicts or threads)';
  else if (missing) readiness = `Not ready (${missing} required contexts not proven successful)`;
  return { readiness, approvals, decision: detail.reviewDecision ?? 'unknown' };
}

async function collect(github, context) {
  const budget = createRequestBudget();
  const raw = (route, params = {}) => request(github, budget, route, { ...REPO, ...params });
  const get = async (route, params) => (await raw(route, params)).data;
  const list = (route, params = {}, transform, cap = 1000) => paginateWithCap(github, budget, route, { ...REPO, ...params }, cap, transform);
  const repo = await get('GET /repos/{owner}/{repo}');
  if (repo.id !== 1168847385 || repo.full_name !== 'microsoft/waza' || repo.default_branch !== 'main') throw new Error('Unexpected standup repository or default branch.');
  const target = await reportComment(get, list);
  const window = await windowFor(get, context, target);
  const { since, cutoff } = window;
  const branch = repo.default_branch;
  const issues = unique((await list('GET /repos/{owner}/{repo}/issues', { state: 'open' })).filter(issue => !issue.pull_request));
  const pulls = unique(await list(prRoute, { state: 'open', sort: 'updated', direction: 'asc' }));
  const merged = await closedWindow(raw, since, cutoff);
  unique([...pulls, ...merged]);
  const releases = (await get('GET /repos/{owner}/{repo}/releases', { per_page: 100 })).filter(release =>
    !release.draft && time.test(release.published_at) && release.published_at <= cutoff && /^(?:azd-ext-microsoft-azd-waza_)?v?\d+\.\d+\.\d+(?:-[a-z0-9.-]+)?$/i.test(release.tag_name))
    .sort((a, b) => b.published_at.localeCompare(a.published_at)).slice(0, 5)
    .map(release => ({ tag: release.tag_name, preview: release.prerelease }));
  const milestones = (await list('GET /repos/{owner}/{repo}/milestones', { state: 'open' })).filter(item => /^v\d+\.\d+\.\d+$/.test(item.title));
  const ci = {};
  const ciIncomplete = [];
  const ciSince = iso(Math.max(Date.parse(since), Date.parse(cutoff) - CI_DAYS * DAY));
  const runs = new Map();
  const runsRoute = 'GET /repos/{owner}/{repo}/actions/runs';
  for (let end = Date.parse(cutoff); end > Date.parse(ciSince); end -= DAY) {
    const created = `${iso(Math.max(end - DAY, Date.parse(ciSince)))}..${iso(end)}`;
    // GitHub lists at most 1,000 runs per query, so an over-limit range is reported unavailable rather than partially counted.
    const total = (await get(runsRoute, { branch, event: 'push', created, per_page: 1 })).total_count;
    if (!Number.isSafeInteger(total) || total < 0) throw new Error(`Invalid CI run total for ${created}.`);
    if (total >= RUN_LIST_LIMIT) { ciIncomplete.push([created, total]); continue; }
    const page = await list(runsRoute, { branch, event: 'push', created }, res => res.data.workflow_runs);
    for (const run of page) runs.set(run.id, run);
  }
  for (const run of [...runs.values()].filter(run => run.created_at > ciSince && run.created_at <= cutoff)) {
    const key = /^\.github\/workflows\/[\w.-]+\.ya?ml$/.test(run.path) ? run.path.split('/').at(-1) : 'other';
    const counts = ci[key] ??= [0, 0, 0];
    counts[0] += Number(run.status === 'completed' && run.conclusion === 'success');
    counts[1] += 1;
    counts[2] += Number(run.run_attempt > 1);
  }
  const isRelease = item => item.milestone?.state === 'open' && /^v\d+\.\d+\.\d+$/.test(item.milestone.title);
  const facts = item => ({ milestone: item.milestone ? `${item.milestone.title}${item.milestone.state === 'open' ? '' : ' (closed)'}` : null,
    release: isRelease(item), priority: labels(item).find(label => /^priority:p[0-3]$/.test(label)) ?? 'untriaged', created: item.created_at.slice(0, 10) });
  const pick = (row, type, ...keys) => Object.fromEntries([['type', type], ...['number', 'milestone', 'release', 'priority', 'created', ...keys].map(key => [key, row[key]])]);
  const rank = item => (isRelease(item) ? 0 : 8) + (labels(item).includes('priority:p0') ? 0 : labels(item).includes('priority:p1') ? 1 : 2);
  const ordered = issues.filter(issue => issue.number !== ISSUE).sort((a, b) => rank(a) - rank(b) || a.updated_at.localeCompare(b.updated_at));
  const counts = Object.fromEntries(['Product', 'Non-product', 'Unknown'].map(name => [name, [0, 0, 0, 0]]));
  const open = [];
  for (const pr of [...pulls, ...merged]) {
    const kind = classify(await list(`${prRoute}/{pull_number}/files`, { pull_number: pr.number }, undefined, 3001));
    if (pr.merged_at) { counts[kind][0] += 1; continue; }
    const detail = open.length < PR_LIMIT ? await prEvidence(github, budget, get, list, pr, branch) : { readiness: 'Unknown (deferred)', approvals: null, decision: 'unknown' };
    const row = { number: pr.number, kind, draft: pr.draft, head: pr.head.sha, owner: login(pr.user?.login), ...facts(pr), ...detail };
    counts[kind][1] += Number(row.readiness === 'Checks-ready');
    counts[kind][2] += Number(row.readiness.startsWith('Unknown'));
    counts[kind][3] += 1;
    open.push(row);
  }
  const issueRows = ordered.slice(0, ISSUE_LIMIT).map(issue => ({
    number: issue.number, owner: login(issue.assignee?.login), ...facts(issue),
    blocked: labels(issue).some(label => ['agent:blocked', 'agent:needs-decision', 'go:needs-research'].includes(label)),
    ready: labels(issue).includes('agent:ready'),
  }));
  const candidates = [...open.filter(pr => !pr.draft && !pr.readiness.startsWith('Unknown') && !pr.readiness.startsWith('Blocked'))
    .map(row => pick(row, 'pr', 'readiness', 'approvals')), ...issueRows.filter(issue => issue.ready && !issue.blocked).map(row => pick(row, 'issue'))];
  const data = { releases, milestones: milestones.map(({ title, open_issues, closed_issues }) => [title, open_issues, closed_issues]),
    merged: merged.map(pr => [pr.number, login(pr.user?.login)]), open, issueRows, issueCount: issues.length, counts, ci, ciSince, ciIncomplete, candidates,
    deferred: ordered.slice(issueRows.length).map(issue => issue.number) };
  const revision = comment => comment && [comment.id, comment.updated_at, comment.body];
  return { data, ...window, target, evidence: sha256(JSON.stringify([cutoff, candidates])),
    reread: async () => JSON.stringify(revision(await reportComment(get, list))) === JSON.stringify(revision(target)) };
}

function render({ releases, milestones, merged, open, issueRows, issueCount, counts, ci, ciSince, ciIncomplete, deferred }, numbers) {
  const links = rows => rows.map(number => `#${number}`).join(', ') || 'none';
  const table = (...lines) => lines.join('\n');
  const pullRows = draft => open.filter(row => row.draft === draft).map(row =>
    `| #${row.number} | ${row.kind} | \`${row.head}\` | ${row.owner} | ${row.readiness} | ${row.decision} / ${row.approvals ?? 'unknown'} |`);
  const heading = '| PR | Class | Head | Author | Check/review evidence | Review decision / exact-head approvals |\n|---|---|---|---|---|---|';
  return [
    '### Coverage and definitions', `${issueCount} open issues, ${open.length} open PRs; ${merged.length} merged PRs (all authors). Open metadata is observed during collection; at most ${PR_LIMIT} PRs and ${ISSUE_LIMIT} issues receive review or planning detail.`,
    '### Releases and acceptance gaps', ...(releases.length ? releases.map(row => `- [${row.tag}](${URL}/releases/tag/${row.tag}): ${row.preview ? 'preview' : 'published'}`) : ['No publication evidenced in the recent release listing.']),
    ...milestones.map(([title, pending, closed]) => `- ${title} milestone: ${pending} open, ${closed} closed; milestone counts do not establish release acceptance or a commitment.`),
    '### PR classification', table('| Class | Merged | Open checks-ready | Open readiness unknown | Total open |\n|---|---:|---:|---:|---:|',
      ...Object.entries(counts).map(([kind, values]) => `| ${kind} | ${values.join(' | ')} |`)),
    'Checks-ready requires a nondraft, conflict-free PR, successful active base ruleset checks and no unresolved review threads or outstanding change request. File classification uses changed paths; ambiguous paths are unknown.',
    '### Open PRs and exact-head approval queue', table(heading, ...pullRows(false)), '### Draft PRs', table(heading, ...pullRows(true)),
    'Independent verifier history is unavailable; no PR is called merge-eligible. Unproven or missing checks are not passes.',
    '### Issue rows', table('| Issue | Owner | Milestone | Priority | Next action |\n|---|---|---|---|---|',
      ...issueRows.map(row => `| #${row.number} | ${row.owner} | ${row.milestone ?? 'none'} | ${row.priority} | ${row.blocked ? 'Resolve owner or research gate' : row.ready ? 'Confirm next action and reviewer' : 'Review readiness'} |`)),
    '### CI health', `Default-branch push runs created in (${ciSince}, cutoff], at most ${CI_DAYS} days; one latest observed attempt per run, not an all-attempt denominator. Pending, cancelled and skipped are not passes.`,
    ...Object.entries(ci).sort().map(([workflow, [pass, total, rerun]]) => `- \`${workflow}\`: ${pass}/${total} successful; ${rerun} latest attempts were reruns.`),
    ...ciIncomplete.map(([range, total]) => `- Unavailable for ${range}: ${total} runs exceed the ${RUN_LIST_LIMIT}-run API listing limit and are excluded from the totals above.`),
    '### Evidenced worker activity', `Merged PRs by observed author: ${merged.map(([number, owner]) => `#${number} (${owner})`).join(', ') || 'none'}. App worker claims, automation attribution and seven-day outcome measures are unavailable.`,
    '### Owner decisions and proposed next tasks', 'Unreviewed recommendations, not assignments or commitments. Review capacity and dependencies require owner confirmation.',
    ...numbers.map(number => open.some(row => row.number === number)
      ? `- #${number}: current author to verify missing checks or exact-head review; acceptance requires current-head CI and review evidence.`
      : `- #${number}: existing owner (or unassigned) to confirm acceptance evidence, dependencies and review capacity before admission.`),
    '### Deferred continuation', `Issues not detailed: ${links(deferred.slice(0, 20))} (${deferred.length} total; [open issues](${URL}/issues)). Reobserve on next run. No metadata changes applied.`,
  ].join('\n\n');
}

async function writeDigest(github, context) {
  const { data, evidence } = await collect(github, context);
  fs.writeFileSync(FILE, JSON.stringify({ evidence, candidates: data.candidates }));
}

async function publish(github, context, items = safeOutputItems(), enabled = writesEnabled('WAZA_STANDUP_WRITES') && process.env.GH_AW_SAFE_OUTPUTS_STAGED !== 'true') {
  const snapshot = await collect(github, context);
  const { target, data, evidence, since, cutoff, attempt, previous } = snapshot;
  const output = items.filter(item => item.type === 'publish_standup_report');
  if (output.length !== 1 || typeof output[0].selection !== 'string' || output[0].selection.length > 512) throw new Error('Expected one bounded standup selection.');
  const { evidence: selectedEvidence, numbers } = JSON.parse(output[0].selection);
  if (!/^[a-f0-9]{64}$/.test(selectedEvidence ?? '') || !Array.isArray(numbers) || numbers.length > 3 || new Set(numbers).size !== numbers.length ||
      numbers.some(number => !Number.isSafeInteger(number) || number < 1)) throw new Error('Standup selection is invalid; no update.');
  const fresh = selectedEvidence === evidence;
  const selected = fresh ? numbers.filter(number => data.candidates.some(candidate => candidate.number === number)) : [];
  const note = !fresh ? 'Ranking withheld: candidate evidence changed after the agent ranked it.'
    : selected.length < numbers.length ? 'Candidate selections not supported by refreshed evidence were omitted.' : '';
  const report = render(data, selected) + (note && `\n\n${note}`);
  const digest = sha256(report);
  const eastern = new Date(cutoff).toLocaleString('en-US', { timeZone: 'America/New_York', timeZoneName: 'short' });
  const content = `## Automation-owned standup\n\nLast updated (cutoff): ${cutoff} UTC / ${eastern}. Window: (${since}, ${cutoff}] (${previous === '0/0' ? 'from initial 24-hour baseline' : 'prior verified cutoff'}).\n\n${report}`;
  if (!enabled) return `## Standup preview (writes disabled)\n\n${content}`;
  if (!await snapshot.reread()) throw new Error('Standup comment changed during collection; no update.');
  const body = `${content}\n\n<!-- waza-standup:v1 run=${context.runId} attempt=${attempt} cutoff=${cutoff} report=${digest} since=${since} previous=${previous} -->`;
  if (body.length > 65_536) throw new Error('Standup comment exceeds GitHub limit.');
  const issues = github.rest.issues;
  const { data: written } = target ? await issues.updateComment({ ...REPO, comment_id: target.id, body })
    : await issues.createComment({ ...REPO, issue_number: ISSUE, body });
  const { data: saved } = await issues.getComment({ ...REPO, comment_id: written.id });
  if (saved.body !== body || saved.user?.login !== BOT) throw new Error('Standup readback did not match; inspect comment before retrying.');
  return `Published and verified [standup comment](${URL}/issues/${ISSUE}#issuecomment-${saved.id}) at ${cutoff}.`;
}

module.exports = { collect, publish, writeDigest };
