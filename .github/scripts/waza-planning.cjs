'use strict';

const fs = require('node:fs');
const { closingPullFields, commitOnMain, mergedToMain } = require('./release-scope-guard.cjs');

const REPO = { owner: 'microsoft', repo: 'waza' };
const TYPES = ['bug', 'feature', 'enhancement', 'docs', 'chore', 'spike', 'infrastructure'].map(s => `type:${s}`);
const AREAS = ['area:cli', 'web', 'dashboard', 'graders', 'mcp', 'observability', 'security', 'ci-cd', 'developer-experience', 'documentation'];
const FLAGS = ['needs-author-feedback', 'agent:needs-decision'];
const VERSION = /^v(?:0|[1-9]\d*)\.(?:0|[1-9]\d*)\.(?:0|[1-9]\d*)$/;
const BRIEF = /<!-- decision-brief:v1 id=([1-9]\d*-[a-z0-9-]+) rev=([1-9]\d*) blocks=(#[1-9]\d*(?:,#[1-9]\d*)*)? -->/;
const FEEDBACK = '<!-- waza-author-feedback:v1 -->';
const PLAN_TITLE = 'Release plan (maintained by release planner)';
const SWEEP_LIMIT = 8;
const RELEASE_PRIORITY_LIMIT = 6;
const SWEEP_CURSOR = '<!-- waza-planner-cursor:v1 ';
const GATING_HEADING = '### Workflow gating issues';
const GATING_MARKER = /gh-aw-workflow-id:\s*([a-z0-9][a-z0-9-]*)/gi;
// Default PR size in changed lines (AGENTS.md "PR size and stacking"); larger work is planned as a stack.
const PR_SIZE_LIMIT = 400;
const MAX_STACK_LAYERS = 8;
const STACK_PLAN = '<!-- waza-stack-plan:v1 -->';
const STACK_DEFERRED = '<!-- waza-stack-deferred:v1 -->';
const MENTION = /(?:^|\W)@[a-z\d]/i;

// Review workflows that skip while an issue carrying their marker is open, read from their skip-if-match.
function gatingWorkflowIds(dir = require('node:path').join(__dirname, '..', 'workflows')) {
  const ids = new Set();
  for (const name of fs.readdirSync(dir).filter(file => file.endsWith('.md'))) {
    const match = /^\s*skip-if-match:.*gh-aw-workflow-id:\s*([a-z0-9][a-z0-9-]*)/im.exec(fs.readFileSync(require('node:path').join(dir, name), 'utf8'));
    if (match) ids.add(match[1]);
  }
  return ids;
}

function gatingWorkflow(issue, ids) {
  if (!trustedAuthor(issue)) return null;
  return [...(issue.body ?? '').matchAll(GATING_MARKER)].map(match => match[1]).find(id => ids.has(id)) ?? null;
}

const versionOrder = (a, b) => {
  const [x, y] = [a, b].map(v => v.slice(1).split('.').map(Number));
  return x[0] - y[0] || x[1] - y[1] || x[2] - y[2];
};
const labels = issue => issue.labels.map(label => label.name);
const positive = n => Number.isSafeInteger(n) && n > 0;
const editable = issue => issue.state === 'open' && !issue.pull_request && !labels(issue).includes('agent:tracking') && !labels(issue).includes('type:roadmap');
const trusted = comment => ['spboyer', 'github-actions[bot]'].includes(comment.user?.login);

function sweepSelection(open, snapshot) {
  const trackers = open.filter(issue => issue.title === PLAN_TITLE && labels(issue).includes('agent:tracking'));
  if (trackers.length > 1) throw new Error(`Duplicate tracker: ${PLAN_TITLE}`);
  const tracker = trackers[0];
  const markers = (tracker?.body ?? '').split(/\r?\n/).filter(line => line.startsWith(SWEEP_CURSOR));
  const match = markers.length ? /^<!-- waza-planner-cursor:v1 (\d+)(?: (\d+)(?: (\d+))?)? -->$/.exec(markers[0]) : null;
  const candidates = [...new Map(open.filter(issue => editable(issue) && !(Date.parse(issue.created_at) > Date.parse(snapshot)))
    .map(issue => [issue.number, issue])).values()].sort((a, b) => a.number - b.number);
  const top = Math.max(0, ...candidates.map(i => i.number));
  const cursor = markers.length ? Number(match?.[1]) : 0;
  // A cycle ends at the highest issue present when it began, so new intake cannot starve wrapped issues.
  const ceiling = match?.[2] === undefined ? top : Number(match[2]);
  const intakeCursor = Number(match?.[3] ?? 0);
  if (markers.length > 1 || ![cursor, ceiling, intakeCursor].every(Number.isSafeInteger) || cursor < 0 || cursor > ceiling) throw new Error('Invalid planner sweep cursor.');
  // Open-release members without a current verification go first, leaving rotation slots so the backlog still advances.
  const verified = new Set(open.filter(issue => labels(issue).includes('agent:tracking') && /^Release v/.test(issue.title))
    .flatMap(issue => /<!-- waza-release-verified:(\S*) -->/.exec(issue.body ?? '')?.[1]?.split(',') ?? []));
  const priority = candidates.filter(i => i.milestone?.state === 'open' && VERSION.test(i.milestone.title ?? '') &&
    !verified.has(`${i.number}@${i.updated_at}`)).slice(0, RELEASE_PRIORITY_LIMIT);
  const rest = candidates.filter(i => !priority.includes(i));
  const slots = SWEEP_LIMIT - priority.length;
  // Unlabeled issues above the ceiling would wait a whole cycle; their own cursor advances so each is taken once, leaving the walk a slot.
  const intake = rest.filter(i => i.number > Math.max(ceiling, intakeCursor) &&
    !labels(i).some(label => label.startsWith('release:'))).slice(0, slots - 1);
  const walk = rest.filter(i => !intake.includes(i));
  const current = walk.filter(i => i.number > cursor && i.number <= ceiling);
  const rotation = [...current, ...walk.filter(i => !current.includes(i))].slice(0, slots - intake.length);
  const cohort = [...priority, ...intake, ...rotation].map(i => i.number);
  const walkNext = rotation.length > current.length ? `${rotation.at(-1).number} ${top}` :
    current.length > rotation.length ? `${rotation.at(-1).number} ${ceiling}` : `0 ${top}`;
  // A raised ceiling brings earlier intake into the walk, so intake restarts above it.
  const nextIntake = Number(walkNext.split(' ')[1]) !== ceiling ? 0 : intake.at(-1)?.number ?? intakeCursor;
  const next = nextIntake ? `${walkNext} ${nextIntake}` : walkNext;
  return { snapshot, tracker: tracker?.number ?? null, cursor, ceiling, intake: intakeCursor, cohort, next };
}

function scope(context) {
  if (context.repo.owner !== REPO.owner || context.repo.repo !== REPO.repo) throw new Error('Expected microsoft/waza.');
}

function focusNumber(input) {
  if (input === undefined || input === '') return null;
  if ((typeof input === 'string' && /^[1-9]\d*$/.test(input) || typeof input === 'number') && positive(Number(input))) {
    return Number(input);
  }
  throw new Error('Invalid planner issue number.');
}

function currentBrief(comments, issue) {
  const found = comments.flatMap(comment => {
    const match = trusted(comment) && BRIEF.exec(comment.body ?? '');
    return match && match[1].startsWith(`${issue}-`) && !comment.body.startsWith('Superseded by ') ?
      [{ comment, id: match[1], rev: Number(match[2]), blocks: (match[3]?.match(/\d+/g) ?? []).map(Number) }] : [];
  }).sort((a, b) => b.rev - a.rev);
  if (found[0] && found[0].rev === found[1]?.rev) throw new Error(`Ambiguous current decision brief on #${issue}.`);
  return found[0];
}

function decisionRecord(brief) {
  return `<!-- waza-decision-record:v1 id=${brief.id} rev=${brief.rev} -->`;
}

// The choice is read only from the canonical record the recorder appends at the end of the brief.
function recordedChoice(brief) {
  if (brief?.comment.user?.login !== 'github-actions[bot]') return null;
  const record = /\r?\n\r?\n\*\*Decision record:\*\* ([ABC]|(?:needs-info|reject): [^\r\n]+)\r?\n\r?\nSource: Human-attested \[command\]\(https:\/\/github\.com\/microsoft\/waza\/issues\/\d+#issuecomment-\d+\) at \S+ \(UTC\)\.\r?\n\r?\n(<!-- waza-decision-record:v1 id=\S+ rev=\d+ -->)$/
    .exec(brief.comment.body ?? '');
  return record && record[2] === decisionRecord(brief) ? record[1] : null;
}

function recordedDecision(brief) {
  return recordedChoice(brief) !== null;
}

function letterRecorded(brief) {
  return /^[ABC]$/.test(recordedChoice(brief) ?? '');
}

function briefContent(brief) {
  return `**Decision needed:** ${brief.question}\n\n**Options:**\n${brief.options.map((o, i) => `${'ABC'[i]}. ${o}`).join('\n')}\n\n**Recommendation:** ${brief.recommendation}`;
}

function briefBlocks(brief) {
  return [...new Set(brief.blocks)].sort((a, b) => a - b);
}

function unchangedBrief(prior, brief) {
  return Boolean(prior?.comment.body.includes(briefContent(brief)) &&
    BRIEF.exec(prior.comment.body)?.[3] === (briefBlocks(brief).map(n => `#${n}`).join(',') || undefined));
}

// Only a line that opens with an affirmative declaration counts; passing mentions and negations do not.
const HELD_HEADING = '### Blocked patch candidates (kept out of scope)';
const RELEASE_PREREQUISITE = /^[ \t]*(?:>[ \t]*)*(?:this\s+is\s+a\s+release\s+prerequisite\b|release\s+prerequisite\s*:)/im;

function releasePrerequisite(issue) {
  return trustedAuthor(issue) && RELEASE_PREREQUISITE.test(issue.body ?? '');
}

async function pendingDecision(github, number, issueLabels) {
  const history = await commentsFor(github, number);
  const local = currentBrief(history, number);
  if (local && !letterRecorded(local)) return true;
  if (!local && issueLabels.includes('agent:needs-decision')) return true;
  if (!issueLabels.includes('agent:blocked')) return false;
  const pointers = history.filter(c => c.user?.login === 'github-actions[bot]')
    .map(c => /<!-- decision-pointer:v1 brief=([1-9]\d*)-[a-z0-9-]+ -->/.exec(c.body ?? '')?.[1]).filter(Boolean).map(Number);
  for (const owner of new Set(pointers)) {
    const linked = currentBrief(await commentsFor(github, owner), owner);
    if (linked?.blocks.includes(number) && !letterRecorded(linked)) return true;
  }
  return false;
}

async function gatingScopeHeld(github, number, issueLabels) {
  return issueLabels.includes('agent:needs-decision') || issueLabels.includes('agent:blocked') ||
    pendingDecision(github, number, issueLabels);
}

function bodyText(text, max) {
  if (typeof text !== 'string' || !text.trim() || text.length > max || MENTION.test(text) || /<!--|<\s*\/?\s*[a-z]/i.test(text)) {
    throw new Error('Invalid generated text (empty, oversized, mention, or HTML).');
  }
  return text.trim();
}

const planningRunURL = context => `https://github.com/microsoft/waza/actions/runs/${context.runId}`;
const notes = context => `\n\nGenerated by [Waza planning](${planningRunURL(context)}).`;

async function commentsFor(github, issue_number) {
  return github.paginate(github.rest.issues.listComments, { ...REPO, issue_number, per_page: 100 });
}

async function dispatchPlanner(github, issue_number, ref) {
  await github.rest.actions.createWorkflowDispatch({
    ...REPO, workflow_id: 'waza-planner.lock.yml', ref, inputs: { issue_number: String(issue_number) },
  });
}

async function triage(github, context, proposal, enabled) {
  scope(context);
  const issue_number = context.eventName === 'issues' ? context.payload.issue?.number : Number(context.payload.inputs?.issue_number);
  if (!positive(issue_number) || proposal.issue !== issue_number) throw new Error('Triage must target its triggering issue.');
  const { data: issue } = await github.rest.issues.get({ ...REPO, issue_number });
  const workflow = editable(issue) ? gatingWorkflow(issue, gatingWorkflowIds()) : null;
  if (!editable(issue) || (!workflow && /^\[(go-fan|typist|functional-pragmatist|repository-quality)\]/i.test(issue.title))) return 'Issue is outside live intake scope.';
  if (!Array.isArray(proposal.labels) || proposal.labels.length > 5 ||
      proposal.labels.some(label => ![...TYPES, ...AREAS, ...FLAGS].includes(label)) ||
      proposal.labels.filter(label => TYPES.includes(label)).length > 1) {
    throw new Error('Triage proposed labels outside its ownership or limits.');
  }
  const existing = labels(issue);
  const additions = [...new Set(proposal.labels)].filter(label => !existing.includes(label) &&
    !(label.startsWith('type:') && existing.some(value => value.startsWith('type:'))));
  const canAdvance = workflow && !(await gatingScopeHeld(github, issue_number, [...existing, ...additions]));
  if (canAdvance && !existing.some(label => ['priority:p0', 'priority:p1'].includes(label))) {
    additions.push('priority:p1');
  }
  const removals = canAdvance ? existing.filter(label => label === 'release:backlog' || label === 'priority:p2') : [];
  const question = proposal.question ? bodyText(proposal.question, 500) : '';
  if (question && !proposal.labels.includes('needs-author-feedback')) throw new Error('Questions require needs-author-feedback.');
  const history = question ? await commentsFor(github, issue_number) : [];
  const ask = question && !existing.includes('needs-author-feedback') &&
    !history.some(comment => comment.body?.includes(question));
  if (!enabled) return `Cutover disabled: would triage #${issue_number} with ${additions.join(', ') || 'no new labels'}` +
    `${workflow ? ` as a ${workflow} gating issue` : ''} and dispatch planner.`;
  if (additions.length) {
    const repoLabels = await github.paginate(github.rest.issues.listLabelsForRepo, { ...REPO, per_page: 100 });
    if (additions.some(label => !repoLabels.some(item => item.name === label))) throw new Error('Triage cannot create labels.');
  }
  if (ask) {
    await github.rest.issues.createComment({ ...REPO, issue_number, body: `${question}\n\n${FEEDBACK}${notes(context)}` });
  }
  if (additions.length) {
    await github.rest.issues.addLabels({ ...REPO, issue_number, labels: additions });
  }
  for (const name of removals) await github.rest.issues.removeLabel({ ...REPO, issue_number, name });
  if (!ask && !additions.length && !workflow) return 'No intake changes; the scheduled planner covers unchanged issues.';
  await dispatchPlanner(github, issue_number, 'main');
  return `Triaged #${issue_number}${workflow ? ` as a ${workflow} gating issue` : ''}; planner dispatch accepted.`;
}

// Relayed receipts from the local producer; any attribute order or spacing still marks a relay, never a direct command.
const RELAYED = /<!--[^>]*?\b(?:squad|human)-decision:v1\b/i;

// Both events resolve to the same exact issue and comment. Comment intake is limited to issue comments by spboyer.
function decisionTarget(context) {
  scope(context);
  if (context.actor !== 'spboyer' || (process.env.GITHUB_RUN_ATTEMPT ?? '1') !== '1') throw new Error('Invalid decision attestation run.');
  if (context.eventName === 'workflow_dispatch') {
    const target = { issue_number: Number(context.payload.inputs?.issue_number), commentID: Number(context.payload.inputs?.comment_id) };
    if (positive(target.issue_number) && positive(target.commentID)) return target;
  } else if (context.eventName === 'issue_comment' && context.payload.action === 'created' &&
      !context.payload.issue?.pull_request && context.payload.comment?.user?.login === 'spboyer') {
    const target = { issue_number: Number(context.payload.issue?.number), commentID: Number(context.payload.comment?.id) };
    if (positive(target.issue_number) && positive(target.commentID)) return target;
  }
  throw new Error('Invalid decision attestation event.');
}

// Reads live state and returns the exact command, brief revision and a hash binding both, without writing.
async function decisionSnapshot(github, context) {
  const { issue_number, commentID } = decisionTarget(context);
  const { data: issue } = await github.rest.issues.get({ ...REPO, issue_number });
  if (!editable(issue) || !labels(issue).some(label => ['agent:blocked', 'agent:needs-decision'].includes(label))) {
    throw new Error('Issue does not have a pending decision.');
  }
  const history = await commentsFor(github, issue_number);
  const brief = currentBrief(history, issue_number);
  if (!brief) throw new Error('No current decision brief.');
  const comment = history.find(entry => entry.id === commentID);
  if (comment?.user?.login !== 'spboyer' || comment.created_at !== comment.updated_at ||
      Date.parse(comment.created_at) <= Date.parse(brief.comment.created_at)) {
    throw new Error('Missing, stale, edited or withdrawn command.');
  }
  const parse = entry => /^\/decide (?:([ABC])|(needs-info|reject): (\S.*))$/.exec(entry.body?.split(/\r?\n/, 1)[0] ?? '');
  const offered = (body, letter) => new RegExp(`^\\s*(?:[-*]\\s+)?(?:\\*\\*)?${letter}[.):*]`, 'm').test(body);
  const parsed = parse(comment);
  if (!parsed || (parsed[1] && !offered(brief.comment.body, parsed[1]))) throw new Error('Command is not valid for this brief.');
  if (history.some(entry => {
    if (entry.user?.login !== 'spboyer' || entry.id >= comment.id || entry.created_at !== entry.updated_at ||
        Date.parse(entry.created_at) <= Date.parse(brief.comment.created_at)) return false;
    const candidate = parse(entry);
    return candidate && (!candidate[1] || offered(brief.comment.body, candidate[1]));
  })) throw new Error('An earlier eligible command needs to be resolved first.');
  if (RELAYED.test(comment.body ?? '')) throw new Error('Relayed decision receipts are not direct commands; the trusted producer must record them.');
  const hash = require('node:crypto').createHash('sha256').update(JSON.stringify([issue_number, comment.id, comment.body,
    comment.created_at, brief.id, brief.rev, brief.comment.id, brief.comment.body])).digest('hex');
  return { issue, brief, comment, parsed, hash };
}

const commandKind = parsed => parsed[1] || parsed[2];

// Read-only: reports what an approved run would bind to. Raw reasons and comment text stay out of the summary.
async function decisionPreflight(github, context) {
  const { issue, brief, comment, parsed, hash } = await decisionSnapshot(github, context);
  const state = recordedDecision(brief) ? 'already recorded' :
    brief.comment.user?.login !== 'github-actions[bot]' ? 'legacy human-owned brief (not recordable here)' : 'pending approval';
  return { hash, summary: `Decision preflight for #${issue.number}: comment ${comment.id}, brief ${brief.id} revision ${brief.rev}, ` +
    `command ${commandKind(parsed)}, snapshot sha256 ${hash}, ${state}.` };
}

async function decide(github, context, enabled, expectedHash) {
  const approvals = await github.request('GET /repos/{owner}/{repo}/actions/runs/{run_id}/approvals',
    { ...REPO, run_id: context.runId });
  if (!approvals.data.some(review => review.state.toLowerCase() === 'approved' && review.user?.login === 'spboyer' &&
      review.environments.some(environment => environment.name === 'waza-decision-attestation'))) {
    throw new Error('No independent human approval for this run.');
  }
  const { issue, brief, comment, parsed, hash } = await decisionSnapshot(github, context);
  if (!/^[0-9a-f]{64}$/.test(expectedHash ?? '') || hash !== expectedHash) {
    throw new Error('Command or brief changed after preflight; the approval does not cover this state.');
  }
  const marker = decisionRecord(brief);
  if (recordedDecision(brief)) return 'Decision already recorded for this revision.';
  if (brief.comment.user?.login !== 'github-actions[bot]') throw new Error('The Actions token cannot append to a legacy human-owned brief.');
  if (!enabled) return `Cutover disabled: would record ${commandKind(parsed)} for ${brief.id} revision ${brief.rev}.`;
  const choice = parsed[1] || `${parsed[2]}: ${bodyText(parsed[3], 500)}`;
  const original = brief.comment.body;
  const recorded = `${original}\n\n**Decision record:** ${choice}\n\nSource: Human-attested [command](${comment.html_url}) at ${comment.created_at} (UTC).\n\n${marker}`;
  await github.rest.issues.updateComment({ ...REPO, comment_id: brief.comment.id, body: recorded });
  // GitHub has no conditional comment write, so verify the exact final state before any side effect.
  const after = await commentsFor(github, issue.number);
  const still = after.find(entry => entry.id === comment.id);
  const final = currentBrief(after, issue.number);
  if (still?.body !== comment.body || still.updated_at !== comment.created_at ||
      final?.comment.id !== brief.comment.id || final.rev !== brief.rev || final.comment.body !== recorded) {
    // Withdraw only the record this run wrote, re-read immediately so a newer edit is not overwritten.
    const latest = (await commentsFor(github, issue.number)).find(entry => entry.id === brief.comment.id)?.body;
    const ours = latest === recorded;
    if (ours) await github.rest.issues.updateComment({ ...REPO, comment_id: brief.comment.id, body: original });
    throw new Error(`Command or brief changed during recording; ${ours ? 'the record was withdrawn' :
      'the brief was edited concurrently and needs manual review'}. Labels and planner were left untouched.`);
  }
  if (parsed[1]) await clearDecisionLabels(github, issue, brief);
  await dispatchPlanner(github, issue.number, 'main');
  return `Decision recorded for ${brief.id} revision ${brief.rev}; planner dispatch accepted.`;
}

async function clearDecisionLabels(github, issue, brief) {
  const api = github.rest.issues;
  for (const number of [issue.number, ...brief.blocks]) {
    const { data: target } = await api.get({ ...REPO, issue_number: number });
    if (!editable(target)) continue;
    const history = await commentsFor(github, number);
    const events = await github.paginate(api.listEvents, { ...REPO, issue_number: number, per_page: 100 });
    for (const name of ['agent:needs-decision', 'agent:blocked']) {
      if (!labels(target).includes(name)) continue;
      const last = events.filter(event => ['labeled', 'unlabeled'].includes(event.event) && event.label?.name === name)
        .sort((a, b) => b.id - a.id)[0];
      if (!last || last.event !== 'labeled') continue;
      // Only a trusted, explicit attribution to the current label event allows clearing.
      const marker = `<!-- waza-decision-label:v1 id=${brief.id} rev=${brief.rev} label=${name} event=${last.id} -->`;
      if (!history.some(comment => comment.user?.login === 'github-actions[bot]' && comment.body?.split(/\r?\n/).includes(marker))) continue;
      await api.removeLabel({ ...REPO, issue_number: number, name });
      const { data: updated } = await api.get({ ...REPO, issue_number: number });
      if (labels(updated).includes(name)) throw new Error(`Decision label still present on #${number} after clearing.`);
    }
  }
}

function issueProblem(item, seen) {
  if (!positive(item.number)) return 'number must be a positive integer';
  if (seen.has(item.number)) return 'duplicate issue';
  if (!(item.release === null || (typeof item.release === 'string' && (item.release === 'backlog' || VERSION.test(item.release))))) {
    return 'release must be null, backlog or vX.Y.Z';
  }
  if (!(item.priority === null || (typeof item.priority === 'string' && /^p[012]$/.test(item.priority)))) {
    return 'priority must be null, p0, p1 or p2';
  }
  if (!['keep', 'ready', 'not-ready'].includes(item.readiness)) return 'readiness must be keep, ready or not-ready';
  if (item.author_response !== undefined && !positive(item.author_response)) return 'author_response must be a comment ID';
  if (item.dependencies !== undefined && (!Array.isArray(item.dependencies) || item.dependencies.length > 12 ||
      item.dependencies.some(n => !positive(n) || n === item.number))) return 'dependencies must list up to 12 other issues';
  if (item.blocked_on !== undefined && (!Array.isArray(item.blocked_on) || item.blocked_on.length > 12 ||
      item.blocked_on.some(n => !positive(n) || n === item.number))) return 'blocked_on must list up to 12 other issues';
  if (item.size?.deferred === true && item.readiness !== 'not-ready') return 'only not-ready proposals may defer a stack plan';
  return sizeProblem(item.size, item.readiness === 'ready');
}

// Work is sized at design time: a change over the default PR size is planned as ordered stack layers.
function sizeProblem(size, ready) {
  if (size === undefined) return ready ? 'ready proposals need a size estimate' : null;
  if (!size || typeof size !== 'object' || !positive(size.lines)) return 'size.lines must be a positive integer';
  const { layers } = size;
  if (size.deferred !== undefined) {
    if (size.deferred !== true || ready || layers !== undefined || size.lines <= PR_SIZE_LIMIT) {
      return 'only oversized not-ready work may defer its stack plan';
    }
    return null;
  }
  if (size.lines <= PR_SIZE_LIMIT) return layers === undefined ? null : `size.layers is only for changes over ${PR_SIZE_LIMIT} lines`;
  if (!Array.isArray(layers) || layers.length < 2 || layers.length > MAX_STACK_LAYERS) {
    return `changes over ${PR_SIZE_LIMIT} lines need 2 to ${MAX_STACK_LAYERS} stack layers`;
  }
  if (layers.some(layer => typeof layer?.title !== 'string' || /[\r\n\u2028\u2029]/.test(layer.title) || MENTION.test(layer.title) ||
      !positive(layer.lines) || layer.lines > PR_SIZE_LIMIT)) {
    return `each stack layer needs a one-line title without mentions and at most ${PR_SIZE_LIMIT} lines`;
  }
  if (layers.reduce((sum, layer) => sum + layer.lines, 0) < size.lines) return 'stack layers must cover the size estimate';
  return null;
}

// An omitted release or priority means keep, the same as null; explicit values are still validated.
// `keep` lists unchanged, reviewed issues by number so a full sweep fits the 10,240-byte safe-job input cap.
function normalizePlan(plan, focused) {
  if (!Array.isArray(plan?.issues)) return plan;
  if (plan.keep !== undefined && (!Array.isArray(plan.keep) || plan.keep.some(n => !positive(n)))) {
    throw new Error('Invalid planning batch: keep must list issue numbers.');
  }
  const kept = (plan.keep ?? []).map(number => ({ number, release: null, priority: null, readiness: 'keep', verified: true }));
  // A closure candidate is reviewed but left unchanged for a human, so it counts as kept when not listed elsewhere.
  const listed = new Set([...plan.issues.map(item => item?.number), ...(plan.keep ?? [])]);
  for (const closure of Array.isArray(plan.closures) ? plan.closures : []) {
    if (positive(closure?.number) && !listed.has(closure.number)) {
      kept.push({ number: closure.number, release: null, priority: null, readiness: 'keep', verified: true });
      listed.add(closure.number);
    }
  }
  // An omitted empty list defaults to []; a present null or malformed value still fails validation.
  return { briefs: [], closures: [], ...(focused ? { releases: [] } : {}), ...plan, issues: [...plan.issues.map(item => item && typeof item === 'object' ? {
    ...item,
    release: Object.hasOwn(item, 'release') ? item.release : null,
    priority: Object.hasOwn(item, 'priority') ? item.priority : null,
  } : item), ...kept] };
}

// Returns the well-formed proposals whose scope or priority change lacks verified evidence; planRelease drops those changes.
function validatePlan(plan, focused) {
  if (!Array.isArray(plan?.issues) || plan.issues.length > 200 ||
      !Array.isArray(plan.releases) || plan.releases.length > 12 ||
      !Array.isArray(plan.briefs) || plan.briefs.length > 15) throw new Error('Invalid or over-limit planning batch.');
  const unique = new Set();
  const unverified = [];
  for (const item of plan.issues) {
    const problem = item && typeof item === 'object' ? issueProblem(item, unique) : 'not an object';
    if (problem) throw new Error(`Invalid issue proposal #${item?.number ?? '?'}: ${problem}.`);
    if (item.readiness !== 'keep') bodyText(item.evidence, 1500);
    if (item.release !== null || item.priority !== null) bodyText(item.evidence, 1500);
    if (item.readiness === 'ready' && !Array.isArray(item.dependencies)) throw new Error('Missing dependency inventory.');
    if (item.readiness === 'ready') bodyText(item.acceptance, 1500);
    item.size?.layers?.forEach(layer => bodyText(layer.title, 60));
    if ((item.release !== null || item.priority !== null) && item.verified !== true) {
      if (item.verified !== false) throw new Error(`Invalid issue proposal #${item.number}: verified must be a boolean.`);
      unverified.push(item);
    }
    unique.add(item.number);
  }
  const versions = new Set();
  for (const release of plan.releases) {
    if (typeof release?.version !== 'string' || !VERSION.test(release.version) || versions.has(release.version)) {
      throw new Error('Invalid or duplicate release version.');
    }
    bodyText(release.summary, 3000);
    versions.add(release.version);
  }
  // A focused pass may reuse an existing tracker's summary; planRelease checks that tracker once releases are loaded.
  if (!focused && plan.issues.some(item => VERSION.test(item.release) && !versions.has(item.release))) {
    throw new Error('Release mapping is missing its release summary.');
  }
  const briefIssues = new Set();
  for (const brief of plan.briefs) {
    const problem = !positive(brief?.number) ? 'number must be a positive integer' :
      briefIssues.has(brief.number) ? 'duplicate brief' :
      !Array.isArray(brief.blocks) || brief.blocks.length > 10 || brief.blocks.some(n => !positive(n)) ? 'blocks must list up to 10 issue numbers' :
      brief.blocks.includes(brief.number) ? 'blocks must not include the deciding issue' :
      !Array.isArray(brief.options) || brief.options.length < 2 || brief.options.length > 3 ? 'options must have two or three entries' :
      !['A', 'B', 'C'].slice(0, brief.options.length).includes(brief.recommendation) ? 'recommendation must name an offered letter' : null;
    if (problem) throw new Error(`Invalid decision brief #${brief?.number ?? '?'}: ${problem}.`);
    bodyText(brief.question, 500);
    brief.options.forEach(option => bodyText(option, 500));
    briefIssues.add(brief.number);
  }
  const closures = new Set();
  if (!Array.isArray(plan.closures) || plan.closures.length > 30) throw new Error('Invalid closure candidates.');
  for (const closure of plan.closures) {
    if (!positive(closure?.number) || closures.has(closure.number) ||
        (closure.gating_disposition !== undefined && !['disputed', 'obsolete'].includes(closure.gating_disposition))) {
      throw new Error('Invalid closure candidates.');
    }
    bodyText(closure.evidence, 1000);
    closures.add(closure.number);
  }
  if (typeof plan.snapshot !== 'string' || Number.isNaN(Date.parse(plan.snapshot))) throw new Error('Missing digest snapshot time.');
  bodyText(plan.summary, 5000);
  return unverified;
}

function focusPlan(plan, proposal, focus) {
  const skipped = [
    ['Issue proposal', proposal.issues.map(item => item.number)],
    ['Keep entry', proposal.keep ?? []],
    ['Decision brief', (proposal.briefs ?? []).map(item => item.number)],
    ['Closure candidate', (proposal.closures ?? []).map(item => item.number)],
  ].flatMap(([kind, numbers]) => numbers.filter(number => number !== focus).map(number => `- ${kind} #${number}`));
  const droppedVersions = new Set(plan.issues.filter(item => item.number !== focus && VERSION.test(item.release))
    .map(item => item.release));
  plan.issues = plan.issues.filter(item => item.number === focus);
  plan.briefs = plan.briefs.filter(item => item.number === focus);
  plan.closures = plan.closures.filter(item => item.number === focus);
  return { droppedVersions, skipped };
}

// A fix is not shipped until its release milestone is closed after publication.
function unreleasedScope(issue, releases) {
  if (issue.milestone && issue.milestone.state !== 'closed') return issue.milestone.title;
  return labels(issue).map(label => /^release:(v\d+\.\d+\.\d+)$/.exec(label)?.[1])
    .find(version => version && releases.get(version)?.state !== 'closed');
}

function stackPlanBody(number, size) {
  if (size.deferred) {
    return `**Stack plan superseded** for #${number}: about ${size.lines} changed lines. The issue is not ready; ` +
      `split its scope into independently reviewable work before planning PR layers.\n\n${STACK_PLAN}\n${STACK_DEFERRED}`;
  }
  if (!size.layers) {
    return `**Stack plan superseded** for #${number}: now about ${size.lines} changed lines, within the ${PR_SIZE_LIMIT}-line default PR size, ` +
      `so it ships as one PR.\n\n${STACK_PLAN}`;
  }
  const layers = size.layers.map((layer, i) => `${i + 1}. ${layer.title.trim()} (about ${layer.lines} lines)`).join('\n');
  return `**Planned stack** for #${number}: about ${size.lines} changed lines, over the ${PR_SIZE_LIMIT}-line default PR size.\n\n${layers}\n\n` +
    'Open one PR per layer in this order: branch layer N from layer N-1\'s pushed branch, target that branch, add `stack: N/M` ' +
    'to each PR body, and land bottom-up. See [PR size and stacking](https://github.com/microsoft/waza/blob/main/AGENTS.md#pr-size-and-stacking).' +
    `\n\n${STACK_PLAN}`;
}

// One bot comment per issue records the stack order; it is edited in place and only when its content changes.
async function recordStackPlan(github, context, number, size) {
  const existing = (await commentsFor(github, number))
    .filter(c => c.user?.login === 'github-actions[bot]' && c.body?.includes(STACK_PLAN)).at(-1);
  if (!size.layers && !size.deferred && !existing) return;
  const body = stackPlanBody(number, size);
  if (existing?.body.split('\n\nGenerated by [Waza planning]')[0] === body) return;
  const write = existing ? github.rest.issues.updateComment({ ...REPO, comment_id: existing.id, body: body + notes(context) }) :
    github.rest.issues.createComment({ ...REPO, issue_number: number, body: body + notes(context) });
  return (await write).data;
}

const stackLines = plan => plan.issues.filter(item => item.size?.layers)
  .map(item => `- #${item.number}: ${item.size.layers.length} layers (about ${item.size.lines} lines)`);
const stackSection = plan => stackLines(plan).length ? `\n\n### Planned stacks\n${stackLines(plan).join('\n')}` : '';

const UNAPPLIED_HEADING = '\n\n### Unapplied planning proposals\n';
const UNAPPLIED_SECTION = `${UNAPPLIED_HEADING}<!-- waza-planner-unapplied:v1 -->\n`;
const unappliedSection = (lines, tracker = false) => lines.length ?
  (tracker ? UNAPPLIED_SECTION : UNAPPLIED_HEADING) + lines.join('\n') : '';
const canPostBrief = issue => labels(issue).some(label => ['agent:needs-decision', 'agent:blocked'].includes(label));

async function lookupPlanningIssue(api, number) {
  try {
    const { data } = await api.get({ ...REPO, issue_number: number });
    return { data };
  } catch (error) {
    if (error.status !== 404 && error.status !== 410) throw error;
    return { status: error.status };
  }
}

function maintainerPermission(github) {
  const permissions = new Map();
  return async ({ id, login }) => {
    const key = `${id}:${login}`;
    if (permissions.has(key)) return permissions.get(key);
    try {
      const { data, status } = await github.rest.repos.getCollaboratorPermissionLevel({ ...REPO, username: login });
      if (status < 200 || status >= 300) return `collaborator permission lookup failed (HTTP ${status})`;
      const canWrite = ['write', 'admin'].includes(data?.permission);
      if (typeof data?.permission !== 'string' || (canWrite && data.user?.id !== id)) {
        return 'collaborator permission response did not verify the actor';
      }
      const problem = canWrite ? null : 'actor lacks repository write access';
      permissions.set(key, problem);
      return problem;
    } catch (error) {
      return `collaborator permission lookup failed${Number.isInteger(error.status) ? ` (HTTP ${error.status})` : ''}`;
    }
  };
}

async function verifyWithheldMember(github, issue, milestone, checkPermission) {
  const releaseLabel = `release:${milestone.title}`;
  const placedAndReady = current => current?.milestone?.number === milestone.number &&
    current.milestone.title === milestone.title &&
    [releaseLabel, 'agent:ready'].every(label => labels(current).includes(label));
  if (!placedAndReady(issue)) return null;
  const { issues: api } = github.rest;
  const issue_number = issue.number;
  const unverified = reason => {
    console.warn(`Withheld release member #${issue_number} was not verified: ${reason}.`);
    return { reason };
  };
  try {
    const events = () => github.paginate(api.listEvents, { ...REPO, issue_number, per_page: 100 });
    const milestoneEvent = event => ['milestoned', 'demilestoned'].includes(event.event);
    const labelEvent = event => ['labeled', 'unlabeled'].includes(event.event);
    const relevant = event => milestoneEvent(event) || event.event === 'renamed' ||
      (labelEvent(event) && [undefined, releaseLabel, 'agent:ready'].includes(event.label?.name));
    const history = (await events()).filter(relevant);
    if (history.some(event => !positive(event.id) || !Number.isFinite(Date.parse(event.created_at)) ||
        (labelEvent(event) && !event.label?.name))) return unverified('invalid placement or edit history');
    history.sort((a, b) => Date.parse(a.created_at) - Date.parse(b.created_at) || a.id - b.id);
    const placed = history.findLast(milestoneEvent);
    const tagged = history.findLast(event => labelEvent(event) && event.label?.name === releaseLabel);
    const approved = history.findLast(event => labelEvent(event) && event.label?.name === 'agent:ready');
    if (placed?.event !== 'milestoned' || placed.milestone?.title !== milestone.title ||
        tagged?.event !== 'labeled' || approved?.event !== 'labeled' ||
        [placed, tagged].some(event => history.indexOf(event) >= history.indexOf(approved))) {
      return unverified('current maintainer readiness must follow both placement events');
    }
    for (const { actor, performed_via_github_app } of [placed, tagged, approved]) {
      if (performed_via_github_app || actor?.type !== 'User' || !positive(actor.id) ||
          !/^[a-zA-Z0-9-]{1,39}$/.test(actor.login ?? '')) return unverified('placement and approval require human actors');
      const problem = await checkPermission(actor);
      if (problem) return unverified(problem);
    }
    const approvalTime = Date.parse(approved.created_at);
    const renamed = history.findLast(event => event.event === 'renamed');
    const { repository } = await github.graphql(`query($owner: String!, $repo: String!, $number: Int!) {
      repository(owner: $owner, name: $repo) { issue(number: $number) { lastEditedAt } }
    }`, { ...REPO, number: issue_number });
    const edited = repository?.issue?.lastEditedAt;
    if ((edited !== null && !(typeof edited === 'string' && Date.parse(edited) < approvalTime)) ||
        (renamed && Date.parse(renamed.created_at) >= approvalTime)) return unverified('content changed after or during approval, or its edit time is unavailable');
    // Event IDs detect same-second changes that the issue timestamp alone cannot distinguish.
    const confirmed = (await events()).filter(relevant).map(event => event.id).sort();
    if (confirmed.join() !== history.map(event => event.id).sort().join()) return unverified('issue history changed while collecting evidence');
    const { data: live } = await api.get({ ...REPO, issue_number });
    if (!live || !editable(live) || live.state !== 'open' || !placedAndReady(live) || typeof issue.title !== 'string' ||
        !(issue.body === null || typeof issue.body === 'string') || live.title !== issue.title || live.body !== issue.body ||
        !Number.isFinite(Date.parse(live.updated_at)) || live.updated_at !== issue.updated_at) {
      return unverified('issue changed while collecting evidence');
    }
    return { live };
  } catch (error) {
    return unverified(`issue evidence lookup failed${Number.isInteger(error.status) ? ` (HTTP ${error.status})` : ''}`);
  }
}

async function planRelease(github, context, proposal, enabled, receipt) {
  scope(context);
  const focus = focusNumber(context.payload.inputs?.issue_number);
  const plan = normalizePlan(proposal, focus !== null);
  const unverified = validatePlan(plan, focus !== null);
  // Every proposed mapping, including one later skipped as out of focus, needs a summary or an existing tracker.
  const mapped = plan.issues.map(item => item.release);
  const summarized = new Set(plan.releases.map(({ version }) => version));
  if (plan.complete !== true) throw new Error('Incomplete planning batch: nothing was applied.');
  const unapplied = [];
  const report = (kind, number, reason) => unapplied.push({ number, line: `- ${kind} #${number}: ${reason}.` });
  const reportReady = (number, reason) => report('Ready proposal', number, reason);
  const reportBrief = (number, reason) => report('Decision brief', number, reason);
  const api = github.rest.issues;
  const inventory = () => github.paginate(api.listForRepo, { ...REPO, state: 'open', per_page: 100 });
  const open = await inventory();
  // The agent never saw a withheld issue's text, so its claim to have verified a change there does not count.
  const withheld = new Set(open.filter(issue => !trustedAuthor(issue)).map(issue => issue.number));
  const withheldProposal = number => (focus === null || number === focus) && withheld.has(number);
  const dropped = plan.issues.filter(item => unverified.includes(item) ||
    (withheldProposal(item.number) && (item.release !== null || item.priority !== null)));
  // A dropped change is checked as submitted above, then not applied; out-of-focus entries are already listed as skipped.
  const droppedReleases = new Set(dropped.map(item => item.release));
  for (const item of dropped) {
    const changes = [item.release !== null && `release ${item.release}`, item.priority !== null && `priority ${item.priority}`];
    if (focus === null || item.number === focus) {
      report('Scope or priority change', item.number, `${changes.filter(Boolean).join(' and ')} not applied ` +
        (withheld.has(item.number) ? 'because the issue text is withheld' : 'without verified evidence'));
    }
    Object.assign(item, { release: null, priority: null });
  }
  for (const item of plan.issues.filter(item => withheldProposal(item.number))) {
    if (item.readiness !== 'keep') reportReady(item.number, `${item.readiness} not applied because the issue text is withheld`);
    Object.assign(item, { readiness: 'keep', verified: false });
    delete item.size;
    delete item.author_response;
  }
  // Gating reconciliation may rewrite readiness later, so keep the submitted trusted rejections for verification.
  const rejected = new Set(plan.issues.filter(item => item.readiness === 'not-ready' && (focus === null || item.number === focus))
    .map(item => item.number));
  if (focus) {
    for (const item of plan.issues.filter(item => item.number !== focus && item.readiness === 'ready')) {
      reportReady(item.number, `outside focused issue #${focus}`);
    }
    for (const brief of plan.briefs.filter(brief => brief.number !== focus)) {
      reportBrief(brief.number, `outside focused issue #${focus}`);
    }
  }
  const { droppedVersions, skipped } = focus ? focusPlan(plan, proposal, focus) : { skipped: [] };
  const byIssue = new Map(open.filter(editable).map(issue => [issue.number, issue]));
  if (plan.issues.some(item => !byIssue.has(item.number)) || plan.briefs.some(item => !byIssue.has(item.number))) {
    throw new Error('Planning target is no longer an open implementation issue.');
  }
  const covered = new Set(plan.issues.map(item => item.number));
  // The digest is written inside this run, so an earlier snapshot cannot come from it.
  const { data: run } = await github.rest.actions.getWorkflowRun({ ...REPO, run_id: context.runId });
  if (!(Date.parse(plan.snapshot) >= Date.parse(run.run_started_at))) {
    throw new Error('Digest snapshot predates this planning run.');
  }
  // An issue changed after this run started may have changed after its review, so its verification is not current.
  const changedDuringRun = issue => Date.parse(issue?.updated_at) > Date.parse(run.run_started_at);
  const fresh = issue => Date.parse(issue?.updated_at) <= Date.parse(run.run_started_at);
  const sweep = focus ? null : sweepSelection(open.filter(i => !i.pull_request), plan.snapshot);
  if (receipt && (receipt.snapshot !== sweep?.snapshot || receipt.tracker !== sweep.tracker ||
      receipt.cursor !== sweep.cursor || receipt.ceiling !== sweep.ceiling || (receipt.intake ?? 0) !== sweep.intake || JSON.stringify(receipt.cohort) !== JSON.stringify(sweep.cohort))) {
    throw new Error('Planner sweep evidence does not match the live cohort or proposal snapshot.');
  }
  const cohort = new Set(sweep?.cohort ?? [focus]);
  const omitted = [...cohort].filter(n => !covered.has(n));
  if (omitted.length) throw new Error(`Complete planning batch omits open issues: ${omitted.map(n => `#${n}`).join(', ')}.`);
  if ([...covered, ...plan.briefs.map(item => item.number)].some(n => !cohort.has(n))) {
    throw new Error('Planning batch includes issues outside the selected cohort.');
  }
  const deferredEvidence = new Set(receipt?.deferred ?? []);
  const proposedReady = new Set(plan.issues.filter(item => item.readiness === 'ready').map(item => item.number));
  for (const number of proposedReady) if (deferredEvidence.has(number)) reportReady(number, 'digest evidence was deferred');
  for (const brief of plan.briefs) if (deferredEvidence.has(brief.number)) reportBrief(brief.number, 'digest evidence was deferred');
  plan.issues = plan.issues.map(item => deferredEvidence.has(item.number) ?
    { number: item.number, release: null, priority: null, readiness: 'keep', verified: false } : item);
  for (const key of ['briefs', 'closures']) plan[key] = plan[key].filter(item => !deferredEvidence.has(item.number));
  if (droppedVersions?.size) {
    // A discarded assignment must not seed a release or steer the automatic gating destination.
    const currentVersion = byIssue.get(focus).milestone?.title;
    const kept = ({ version }) => !droppedVersions.has(version) || version === currentVersion || plan.issues.some(item => item.release === version);
    skipped.push(...plan.releases.filter(release => !kept(release)).map(({ version }) => `- Release summary ${version}`));
    plan.releases = plan.releases.filter(kept);
  }
  const repoLabels = await github.paginate(api.listLabelsForRepo, { ...REPO, per_page: 100 });
  const known = new Set(repoLabels.map(label => label.name));
  const milestones = await github.paginate(api.listMilestones, { ...REPO, state: 'all', per_page: 100 });
  const releases = new Map(milestones.map(m => [m.title, m]));
  // As with a discarded out-of-focus assignment, a dropped change must not seed a new release or steer gating intake.
  plan.releases = plan.releases.filter(({ version }) => !droppedReleases.has(version) || releases.get(version)?.state === 'open' ||
    plan.issues.some(item => item.release === version));
  const changedScope = new Set();
  const proposedRelease = new Map(plan.issues.filter(item => item.release !== null).map(item => [item.number, item.release]));
  const readinessFailed = new Set();
  const trackerFor = (issues, title) => {
    const matches = issues.filter(issue => !issue.pull_request && issue.title === title && labels(issue).includes('agent:tracking'));
    if (matches.length > 1) throw new Error(`Duplicate tracker: ${title}`);
    return matches[0];
  };
  const oldPlan = trackerFor(open, PLAN_TITLE);
  const assertOpenReleases = () => plan.releases.forEach(({ version }) => {
    trackerFor(open, `Release ${version}`);
    if (releases.get(version)?.state === 'closed') throw new Error(`Cannot plan work into closed milestone ${version}.`);
  });
  // A focused pass checks only the releases it keeps, after unrelated summaries are skipped below.
  if (!focus) assertOpenReleases();
  // An open review-workflow issue blocks that workflow's next run, so it is scheduled now and never backlogged.
  const gatingIds = gatingWorkflowIds();
  const gating = new Map([...byIssue.values()].map(issue => [issue.number, gatingWorkflow(issue, gatingIds)]).filter(([, id]) => id));
  let carriedClosures = [];
  if (sweep) {
    // Closure candidates outside this cohort stay listed, and keep gating intake off, until a later review drops them.
    const prior = ((oldPlan?.body ?? '').replaceAll('\r\n', '\n').split('\n\n### Closure candidates (human review)\n')[1] ?? '').split('\n\n')[0];
    carriedClosures = prior.split('\n').map(line => /^- #(\d+): (.+)$/.exec(line))
      .filter(m => m && byIssue.has(Number(m[1])) && !cohort.has(Number(m[1])))
      .map(m => ({ number: Number(m[1]), evidence: m[2], ...(gating.has(Number(m[1])) ? { gating_disposition: 'carried' } : {}) }));
  }
  const closureScopes = new Map();
  for (const { number, gating_disposition } of [...plan.closures, ...carriedClosures]) {
    const target = byIssue.get(number);
    if (!target || (gating.has(number) && gating_disposition !== undefined)) continue;
    const proposed = proposedRelease.get(number);
    const version = unreleasedScope(target, releases) ??
      (VERSION.test(proposed) && releases.get(proposed)?.state !== 'closed' ? proposed : null);
    if (version) closureScopes.set(number, version);
  }
  const verifiedClosures = await landedIssues(github, [...closureScopes.keys()], true, true);
  plan.closures.push(...carriedClosures.filter(c => !closureScopes.has(c.number) || verifiedClosures.has(c.number)));
  const closing = new Set(plan.closures.map(closure => closure.number));
  // A milestone left open after its release was published is not a scheduling target.
  const published = new Set((await github.paginate(github.rest.repos.listReleases, { ...REPO, per_page: 100 }))
    .filter(release => !release.draft).map(release => release.tag_name));
  const planned = new Set(plan.releases.map(({ version }) => version).filter(version => releases.get(version)?.state !== 'closed'));
  const firstUnpublished = titles => titles.filter(title => VERSION.test(title) && !published.has(title)).sort(versionOrder)[0] ?? null;
  const openTitles = [...releases.values()].filter(m => m.state === 'open').map(m => m.title);
  // A focused pass does not re-plan cadence: a submitted summary is a gating destination only when no open release exists.
  const earliest = focus ? firstUnpublished(openTitles) ?? firstUnpublished([...planned]) :
    firstUnpublished([...new Set([...openTitles, ...planned])]);
  // Issues whose gating schedule is enforced here; readiness is derived from this set, never from proposal fields.
  const enforced = new Set();
  const deferredGating = new Set();
  if (sweep) {
    for (const number of gating.keys()) {
      if (!cohort.has(number)) plan.issues.push({ number, release: null, priority: null, readiness: 'keep', verified: false });
    }
  }
  for (const item of plan.issues) {
    const workflow = gating.get(item.number);
    if (!workflow) continue;
    if (item.release === 'backlog') {
      throw new Error(`Workflow gating issue #${item.number} (${workflow}) cannot be moved to backlog; schedule it or propose closure.`);
    }
    if (closing.has(item.number)) continue;
    const issue = byIssue.get(item.number);
    // An unresolved decision keeps its scope and priority; the brief and the rest of the batch still proceed.
    if (plan.briefs.some(brief => brief.number === item.number || brief.blocks?.includes(item.number)) ||
        await gatingScopeHeld(github, item.number, labels(issue))) continue;
    if (!earliest) throw new Error(`Workflow gating issue #${item.number} (${workflow}) has no unpublished open release to schedule into.`);
    if (!planned.has(earliest) && (!known.has(`release:${earliest}`) || !trackerFor(open, `Release ${earliest}`))) {
      throw new Error(`Workflow gating issue #${item.number} (${workflow}) targets ${earliest}, which lacks its release label or tracker.`);
    }
    const priority = labels(issue).find(label => /^priority:p[012]$/.test(label))?.slice('priority:'.length);
    item.release = earliest;
    proposedRelease.set(item.number, earliest);
    if (!['p0', 'p1'].includes(item.priority ?? priority)) item.priority = 'p1';
    if (!cohort.has(item.number) || deferredEvidence.has(item.number)) continue;
    const recorded = item.size === undefined && (await commentsFor(github, item.number))
      .filter(c => c.user?.login === 'github-actions[bot]' && c.body?.includes(STACK_PLAN)).at(-1);
    const deferred = item.size?.deferred || recorded?.body?.includes(STACK_DEFERRED);
    if (deferred) deferredGating.add(item.number);
    Object.assign(item, { readiness: deferred ? 'not-ready' : 'ready', verified: true, dependencies: item.dependencies ?? [],
      evidence: item.evidence ?? `Workflow gating issue: blocks ${workflow} while open.` });
    if (!deferred) enforced.add(item.number);
  }
  // Checked after gating assignment, so a focused pass may plan the gating issue's automatic destination.
  if (focus) {
    const related = ({ version }) => byIssue.get(focus)?.milestone?.title === version || plan.issues.some(item => item.release === version);
    skipped.push(...plan.releases.filter(release => !related(release)).map(({ version }) => `- Release summary ${version}`));
    plan.releases = plan.releases.filter(related);
    assertOpenReleases();
  }
  // Gating intake may still need an open milestone's summary, so only now drop one that would seed a tracker for a dropped change alone.
  plan.releases = plan.releases.filter(({ version }) => !droppedReleases.has(version) || trackerFor(open, `Release ${version}`) ||
    [...byIssue.values()].some(issue => issue.milestone?.title === version) || plan.issues.some(item => item.release === version));
  if ([...mapped, ...plan.issues.map(item => item.release)].some(release => VERSION.test(release ?? '') && !summarized.has(release) &&
      (releases.get(release)?.state !== 'open' || !known.has(`release:${release}`) || !trackerFor(open, `Release ${release}`)))) {
    throw new Error('Release mapping is missing its release summary.');
  }
  const skippedSection = skipped.length ? `\n\n### Skipped out-of-focus entries\n${skipped.join('\n')}` : '';
  const gatingLines = numbers => numbers.map(n => `- #${n} (${gating.get(n)})`);
  const gatingSection = numbers => numbers.length ? `\n\n${GATING_HEADING}\n${gatingLines(numbers).join('\n')}` : '';
  // Release lesson L21: a patch never waits on blocked work, so an agent:blocked issue keeps its scope
  // until every named blocker has closed; with no named blocker it is held as well.
  const held = [];
  const cleared = new Set();
  // The release scope an issue had when its move was held; a different scope later means it moved.
  const scopeOf = issue => labels(issue).find(l => /^release:(v\d+\.\d+\.\d+|backlog)$/.test(l))?.slice('release:'.length) ?? 'unscoped';
  for (const item of plan.issues) {
    const issue = byIssue.get(item.number);
    if (!VERSION.test(item.release ?? '') || issue.milestone?.title === item.release || !labels(issue).includes('agent:blocked')) continue;
    const blockers = item.blocked_on ?? [];
    const pending = [];
    for (const n of blockers) {
      const { data: blocker } = await api.get({ ...REPO, issue_number: n });
      if (blocker.state !== 'closed') pending.push(n);
    }
    if (blockers.length && !pending.length) {
      cleared.add(item.number);
      continue;
    }
    held.push({ number: item.number, version: item.release, pending, from: scopeOf(issue) });
    proposedRelease.delete(item.number);
    item.release = null;
  }
  const heldLine = h => `- #${h.number} for ${h.version}: patch candidate, blocked on ${h.pending.map(n => `#${n}`).join(', ') || 'an unnamed blocker'} (scope ${h.from})`;
  const heldSection = list => list.length ? `\n\n${HELD_HEADING}\n${list.join('\n')}` : '';
  // A held entry persists across passes, including keep/backlog sweeps and focused passes on other issues,
  // until its issue is moved (blockers cleared), closed, or no longer agent:blocked.
  const HELD_LINE = /^- #(\d+) for (v\d+\.\d+\.\d+): patch candidate, blocked on .* \(scope ([a-z0-9.]+)\)$/;
  const trackerText = body => (body ?? '').replaceAll('\r\n', '\n');
  const heldLines = body => trackerText(body).split(`${HELD_HEADING}\n`)[1]?.split('\n\n')[0].split('\n')
    .filter(line => HELD_LINE.test(line)) ?? [];
  const heldFor = (body, inventory, version) => {
    const current = held.filter(h => version === undefined || h.version === version);
    const carried = heldLines(body).filter(line => {
      const [, n, v, from] = HELD_LINE.exec(line);
      if (focus && Number(n) !== focus) return true;
      const issue = inventory.find(i => i.number === Number(n));
      return (version === undefined || v === version) && !cleared.has(Number(n)) && !held.some(h => h.number === Number(n)) &&
        issue?.state === 'open' && labels(issue).includes('agent:blocked') && scopeOf(issue) === from && releases.get(v)?.state === 'open';
    });
    return [...carried, ...current.map(heldLine)];
  };
  const setLabels = async (issue, next) => {
    const existing = labels(issue);
    const additions = [...new Set(next)].filter(label => !existing.includes(label));
    if (additions.some(label => !known.has(label))) throw new Error(`Unregistered label in update to #${issue.number}.`);
    for (const name of existing.filter(label => !next.includes(label))) {
      await api.removeLabel({ ...REPO, issue_number: issue.number, name });
    }
    if (additions.length) await api.addLabels({ ...REPO, issue_number: issue.number, labels: additions });
  };
  const sample = repoLabels.find(label => label.name.startsWith('release:') && VERSION.test(label.name.slice('release:'.length)));
  const required = ['type:roadmap', 'agent:tracking', 'agent:ready', 'release:ready',
    ...plan.issues.flatMap(item => [item.priority === null ? [] : `priority:${item.priority}`, item.release === 'backlog' ? 'release:backlog' : []].flat())];
  const missing = [...new Set(required)].filter(label => !known.has(label));
  if (missing.length) throw new Error(`Unregistered planning labels: ${missing.join(', ')}.`);
  if (!sample && plan.releases.some(({ version }) => !known.has(`release:${version}`))) {
    throw new Error('Cannot infer release label color without an existing version label.');
  }
  const proposedBriefs = [];
  const unflaggedBriefs = new Set();
  for (const brief of plan.briefs) {
    const target = byIssue.get(brief.number);
    if (!canPostBrief(target)) {
      unflaggedBriefs.add(brief.number);
      continue;
    }
    const prior = currentBrief(await commentsFor(github, brief.number), brief.number);
    if (!(unchangedBrief(prior, brief) && letterRecorded(prior))) proposedBriefs.push(brief);
  }
  for (const item of plan.issues) {
    if ((item.release !== null || item.priority !== null) &&
        (proposedBriefs.some(brief => brief.number === item.number || brief.blocks.includes(item.number)) ||
         await pendingDecision(github, item.number, labels(byIssue.get(item.number))))) {
      throw new Error(`No verified decision authorizes the scope change for #${item.number}.`);
    }
  }
  for (const closure of plan.closures) {
    if (!byIssue.has(closure.number)) throw new Error(`Closure candidate #${closure.number} is not an open implementation issue.`);
    const unreleased = closureScopes.get(closure.number);
    if (unreleased && !verifiedClosures.has(closure.number)) {
      throw new Error(`#${closure.number} is scoped to unpublished ${unreleased} without a verified closing PR on main.`);
    }
  }
  if (!enabled) {
    for (const item of plan.issues) {
      if (item.readiness === 'ready' || (proposedReady.has(item.number) && !deferredEvidence.has(item.number))) {
        reportReady(item.number, 'planner writes are disabled');
      }
    }
    for (const brief of plan.briefs) reportBrief(brief.number, 'planner writes are disabled');
    return `Cutover disabled: preflight passed for ${plan.issues.length} issue proposals, ${plan.releases.length} release proposals, ` +
      `${plan.briefs.length} briefs and ${plan.closures.length} closure candidates.\n\n${plan.summary}${heldSection(held.map(heldLine))}${gatingSection([...gating.keys()])}${stackSection(plan)}${skippedSection}${unappliedSection(unapplied.map(({ line }) => line))}\n\n### Closure candidates (human review)\n` +
      `${plan.closures.map(closure => `- #${closure.number}: ${closure.evidence}`).join('\n') || 'None.'}`;
  }
  for (const { version } of plan.releases) {
    const tag = `release:${version}`;
    if (!known.has(tag)) {
      await api.createLabel({ ...REPO, name: tag, color: sample.color, description: `Planned for ${version}` });
      known.add(tag);
    }
    if (!releases.has(version)) {
      const { data } = await api.createMilestone({ ...REPO, title: version, description: `Waza release ${version}` });
      releases.set(version, data);
      changedScope.add(version);
    }
  }
  // agent:ready requests implementation, so work already merged to main must never receive it.
  const landedReady = await landedIssues(github, plan.issues.filter(item => item.readiness === 'ready').map(item => item.number));
  const prioritized = issue => enforced.has(issue.number) || labels(issue).some(l => /^priority:p[012]$/.test(l));
  // A release tracker's recorded verification stays current while its member's updated_at is unchanged.
  const recordedVerification = new Set(open.filter(issue => issue.title.startsWith('Release v') && labels(issue).includes('agent:tracking'))
    .flatMap(issue => /<!-- waza-release-verified:(\S*) -->/.exec(issue.body ?? '')?.[1]?.split(',') ?? []));
  // Priority orders implementation work, so a current, verified member whose fix merged to main needs none.
  const settledKeep = await landedIssues(github, plan.issues.filter(({ number, readiness, verified, priority }) => readiness === 'keep' &&
    ((verified === true && fresh(byIssue.get(number))) || recordedVerification.has(`${number}@${byIssue.get(number).updated_at}`)) &&
    priority === null && !prioritized(byIssue.get(number)) &&
    VERSION.test(byIssue.get(number).milestone?.title ?? '')).map(item => item.number), true);
  // The post-write updated_at of each reviewed issue whose live state matches exactly this pass's writes.
  const validated = new Map();
  for (const item of plan.issues) {
    if (!cohort.has(item.number) && item.release === null) continue;
    const { data: issue } = await api.get({ ...REPO, issue_number: item.number });
    if (!editable(issue)) throw new Error(`Issue #${item.number} changed during planning.`);
    if (!withheld.has(item.number) && !trustedAuthor(issue)) {
      reportReady(item.number, 'author trust changed during planning');
      continue;
    }
    if (item.release !== null && VERSION.test(item.release) && issue.milestone?.title !== item.release &&
        labels(issue).includes('agent:blocked') && !cleared.has(item.number)) {
      throw new Error(`Issue #${item.number} became agent:blocked during planning; rerun the planner.`);
    }
    if (cleared.has(item.number)) {
      for (const n of item.blocked_on) {
        const { data: blocker } = await api.get({ ...REPO, issue_number: n });
        if (blocker.state !== 'closed') throw new Error(`Blocker #${n} of #${item.number} reopened during planning; rerun the planner.`);
      }
    }
    let next = labels(issue);
    if (item.author_response && next.includes('needs-author-feedback')) {
      const history = await commentsFor(github, item.number);
      const question = history.filter(c => c.user?.login === 'github-actions[bot]' && c.body?.includes(FEEDBACK)).at(-1);
      const reply = history.find(c => c.id === item.author_response && c.user?.login === issue.user?.login);
      if (question && reply && reply.id > question.id && reply.body?.trim()) {
        next = next.filter(label => label !== 'needs-author-feedback');
      }
    }
    const oldRelease = issue.milestone?.title;
    const version = item.release === null ? oldRelease : item.release;
    if ((item.release !== null || item.priority !== null) && await pendingDecision(github, item.number, next)) {
      throw new Error(`No verified decision authorizes the scope change for #${item.number}.`);
    }
    if (item.release !== null) {
      next = next.filter(label => !label.startsWith('release:')).concat(`release:${item.release}`);
      if (oldRelease !== version && (oldRelease || version !== 'backlog')) {
        await api.update({ ...REPO, issue_number: item.number, milestone: releases.get(version)?.number ?? null });
        changedScope.add(oldRelease);
        changedScope.add(version);
      }
    } else if (item.verified === true && fresh(issue) && VERSION.test(oldRelease ?? '') && releases.get(oldRelease)?.state === 'open' &&
        !next.some(label => label.startsWith('release:')) && known.has(`release:${oldRelease}`)) {
      // A reviewed member of an open release milestone gets that release's missing label; this is not a scope change.
      next.push(`release:${oldRelease}`);
    }
    if (item.priority !== null) next = next.filter(label => !label.startsWith('priority:')).concat(`priority:${item.priority}`);
    const started = (issue.assignees?.length ?? 0) > 0 || item.linked_pr !== false;
    const readinessProblems = item.readiness === 'ready' ? (await Promise.all(item.dependencies.map(async n => {
      const { data: dependency, status } = await lookupPlanningIssue(api, n);
      if (status) return `dependency #${n} is unavailable (HTTP ${status})`;
      if (dependency.pull_request) return `dependency #${n} is a pull request; use an issue number`;
      if (dependency.state === 'closed') {
        return dependency.state_reason === 'completed' ? null : `dependency #${n} was closed without completion`;
      }
      const title = proposedRelease.has(n) ? proposedRelease.get(n) : dependency.milestone?.title;
      if (VERSION.test(title) && VERSION.test(version)) {
        const a = title.slice(1).split('.').map(Number);
        const b = version.slice(1).split('.').map(Number);
        const first = a.findIndex((value, i) => value !== b[i]);
        if (first >= 0 && a[first] < b[first]) return null;
      }
      return `open dependency #${n} is not planned for an earlier release`;
    }))).filter(Boolean) : [];
    const blockers = next.filter(l => [...FLAGS, 'agent:blocked', 'release:backlog'].includes(l));
    const missing = [];
    if (!VERSION.test(version) || releases.get(version)?.state !== 'open') missing.push('no open release milestone');
    else if (!next.includes(`release:${version}`)) missing.push(`missing release:${version} label`);
    if (!next.some(l => /^priority:p[012]$/.test(l)) &&
        !(settledKeep.has(item.number) && issue.updated_at === byIssue.get(item.number).updated_at)) missing.push('missing priority label');
    if (!next.some(l => l.startsWith('type:'))) missing.push('missing type label');
    if (!next.some(l => AREAS.includes(l) || l.startsWith('epic:'))) missing.push('missing area or epic label');
    const prerequisites = !blockers.length && !missing.length;
    if (item.verified !== true) readinessProblems.push('verification is missing');
    if (landedReady.has(item.number)) readinessProblems.push('a closing pull request already merged to main');
    if (blockers.length) readinessProblems.push(`blocked by ${blockers.join(', ')}`);
    if (!enforced.has(item.number)) readinessProblems.push(...missing);
    const ready = item.readiness === 'ready' && !readinessProblems.length;
    if (item.readiness === 'ready' && !ready) reportReady(item.number, readinessProblems.join('; '));
    else if (deferredGating.has(item.number) && proposedReady.has(item.number)) {
      reportReady(item.number, 'stack size deferral remains in effect');
    }
    if (ready) next.push('agent:ready');
    else if (!prerequisites || (!withheld.has(item.number) && (item.readiness !== 'keep' || changedScope.has(version)))) {
      readinessFailed.add(item.number);
      if (!started || item.size?.deferred || deferredGating.has(item.number)) next = next.filter(l => l !== 'agent:ready');
    }
    // Only a new agent:ready waits for the recorded layer order; every other label change is applied first.
    const promotes = next.includes('agent:ready') && !labels(issue).includes('agent:ready');
    const reviewed = item.verified === true && !rejected.has(item.number) && !changedDuringRun(issue);
    const baseline = reviewed ? await commentsFor(github, item.number) : [];
    const before = new Map(baseline.map(c => [c.id, c.updated_at]));
    await setLabels(issue, promotes ? next.filter(label => label !== 'agent:ready') : next);
    const written = item.size ? await recordStackPlan(github, context, item.number, item.size) : undefined;
    if (promotes) await api.addLabels({ ...REPO, issue_number: item.number, labels: ['agent:ready'] });
    if (reviewed) {
      // A review stays current only if the issue now holds exactly this pass's writes and nothing else.
      const { data: after } = await api.get({ ...REPO, issue_number: item.number });
      const expected = new Set(next);
      const milestone = item.release === null ? issue.milestone?.number : releases.get(version)?.number;
      // Only this pass's own stack-plan write may change; any comment revised after the run started was not reviewed.
      const ours = c => written && c.id === written.id && c.updated_at === written.updated_at && c.body === written.body;
      const comments = await commentsFor(github, item.number);
      const sameComments = baseline.every(c => !changedDuringRun(c)) &&
        comments.length === before.size + (written && !before.has(written.id) ? 1 : 0) &&
        comments.every(c => ours(c) || (before.has(c.id) && before.get(c.id) === c.updated_at));
      const noWrites = !item.size && (milestone ?? null) === (issue.milestone?.number ?? null) &&
        expected.size === labels(issue).length && labels(issue).every(label => expected.has(label));
      if (['title', 'body', 'state'].every(key => after[key] === issue[key]) && sameComments &&
          (!noWrites || after.updated_at === issue.updated_at) &&
          (after.milestone?.number ?? null) === (milestone ?? null) && labels(after).length === expected.size &&
          labels(after).every(label => expected.has(label)) &&
          JSON.stringify((after.assignees ?? []).map(a => a.login)) === JSON.stringify((issue.assignees ?? []).map(a => a.login))) {
        validated.set(item.number, after.updated_at);
      }
    }
  }
  const briefPreviews = [];
  for (const brief of plan.briefs) {
    const { data: issue, status } = await lookupPlanningIssue(api, brief.number);
    if (status || !editable(issue)) {
      reportBrief(brief.number, status ? `target is unavailable (HTTP ${status})` : 'target is no longer an open implementation issue');
      continue;
    }
    if (unflaggedBriefs.has(brief.number) || !canPostBrief(issue)) {
      reportBrief(brief.number, `target lacked agent:needs-decision or agent:blocked during apply; see [brief for maintainer triage](${planningRunURL(context)})`);
      briefPreviews.push(`#### #${brief.number}: brief for maintainer triage\n\n${briefContent(brief)}`);
      continue;
    }
    const history = await commentsFor(github, brief.number);
    const prior = currentBrief(history, brief.number);
    const content = briefContent(brief);
    const id = prior?.id ?? `${brief.number}-planning`;
    const blocks = briefBlocks(brief);
    const same = unchangedBrief(prior, brief);
    if (same && letterRecorded(prior)) {
      reportBrief(brief.number, 'unchanged brief already has a recorded decision');
      continue;
    }
    const revision = (prior?.rev ?? 0) + 1;
    const current = same ? prior.comment : (await api.createComment({ ...REPO, issue_number: brief.number,
      body: `${content}\n\n**To sign off:** Reply with \`/decide A\`, another listed letter, \`/decide needs-info: <question>\`, or \`/decide reject: <reason>\`.\n\n<!-- decision-brief:v1 id=${id} rev=${revision} blocks=${blocks.map(n => `#${n}`).join(',')} -->${notes(context)}` })).data;
    for (const number of blocks) {
      if (!byIssue.has(number) || (focus && number !== focus)) continue;
      const marker = `<!-- decision-pointer:v1 brief=${id} -->`;
      const existing = (await commentsFor(github, number)).find(c => c.user?.login === 'github-actions[bot]' && c.body?.includes(marker));
      const body = `Blocked on decision: ${current.html_url}\n\n${marker}`;
      if (existing && !existing.body.includes(current.html_url)) {
        await api.updateComment({ ...REPO, comment_id: existing.id, body: body + notes(context) });
      } else if (!existing) {
        await api.createComment({ ...REPO, issue_number: number, body: body + notes(context) });
      }
    }
  }
  const refreshed = await inventory();
  const priorUnappliedLines = body => (trackerText(body).split(UNAPPLIED_SECTION)[1] ?? '').split('\n\n', 1)[0].split('\n');
  const unappliedNumber = line => Number(/^- (?:Ready proposal|Decision brief|Scope or priority change) #(\d+): /.exec(line)?.[1]);
  const trackerUnapplied = (body, includes) => {
    const current = unapplied.filter(({ number }) => includes(number));
    const carried = priorUnappliedLines(body).filter(line => {
      const number = unappliedNumber(line);
      return positive(number) && !cohort.has(number) && includes(number) && !current.some(entry => entry.number === number);
    });
    return unappliedSection([...carried, ...current.map(({ line }) => line)], true);
  };
  const decisions = [];
  for (const issue of refreshed.filter(issue => (!focus || issue.number === focus) && editable(issue) &&
    canPostBrief(issue))) {
    const history = await commentsFor(github, issue.number);
    const brief = currentBrief(history, issue.number);
    if (brief && !letterRecorded(brief)) {
      const question = /^\*\*Decision needed:\*\*\s+(.+)$/m.exec(brief.comment.body)?.[1];
      const recommendation = /^\*\*Recommendation:\*\*\s+(.+)$/m.exec(brief.comment.body)?.[1];
      decisions.push({ issue, url: brief.comment.html_url, question, recommendation, blocks: brief.blocks });
    }
  }
  const decisionHeading = '\n\n### Decisions needed\n';
  const priorDecisionLines = body => {
    const text = trackerText(body);
    const heading = text.lastIndexOf(decisionHeading);
    return heading === -1 ? [] : text.slice(heading + decisionHeading.length).split('\n\n', 1)[0].split('\n')
      .filter(line => /^- \[#\d+ decision\]\(/.test(line));
  };
  const isFocusDecision = line => line.startsWith(`- [#${focus} decision](`);
  const decisionLines = (entries, old) => {
    const carried = focus ? priorDecisionLines(old?.body).filter(line => !isFocusDecision(line)) : [];
    return [...carried, ...entries.map(({ issue, url, question, recommendation }) =>
      `- [#${issue.number} decision](${url})${question ? `: ${question}` : ''}${recommendation ? ` (Recommendation: ${recommendation})` : ''}`)]
      .join('\n') || 'None found.';
  };
  const updateTracker = async (old, title, body, names, milestone) => {
    if (names.some(label => !known.has(label))) throw new Error(`Unregistered tracker label for ${title}.`);
    if (!old) return (await api.create({ ...REPO, title, body: body + notes(context), labels: names, milestone })).data;
    const next = [...labels(old).filter(l => l !== 'release:ready'), ...names];
    // release:ready approves the markers it was granted on: remove it before they change, and grant it only after.
    const markers = text => (text ?? '').match(/<!-- waza-release-(?:scope|verified):\S* -->/g)?.join() ?? '';
    const remarked = markers(old.body) !== markers(body);
    const rebind = labels(old).includes('release:ready') && (!next.includes('release:ready') || remarked);
    const cleared = next.filter(l => l !== 'release:ready');
    if (title === PLAN_TITLE || rebind) await setLabels(old, title === PLAN_TITLE ? next : cleared);
    if (old.body?.split('\n\nGenerated by [Waza planning]')[0] !== body || (old.milestone?.number ?? null) !== (milestone ?? null)) {
      await api.update({ ...REPO, issue_number: old.number, body: body + notes(context), milestone: milestone ?? null });
    }
    if (title !== PLAN_TITLE) {
      // A grant another actor made before the markers changed does not approve them.
      if ((rebind || remarked) && labels((await api.get({ ...REPO, issue_number: old.number })).data).includes('release:ready')) {
        await api.removeLabel({ ...REPO, issue_number: old.number, name: 'release:ready' });
      }
      await setLabels(rebind ? { ...old, labels: cleared.map(name => ({ name })) } : old, next);
    }
    return old;
  };
  const decisionMilestones = new Set();
  const priorFocusTrackers = new Set();
  if (focus) {
    const decisionIssues = new Set(decisions.flatMap(({ issue, blocks }) => [issue.number, ...blocks]));
    for (const issue of refreshed) {
      if (decisionIssues.has(issue.number) && issue.milestone && editable(issue)) {
        decisionMilestones.add(issue.milestone.number);
      }
      if (issue.title.startsWith('Release ') && !issue.pull_request && labels(issue).includes('agent:tracking') &&
          (heldLines(issue.body).some(line => HELD_LINE.exec(line)[1] === String(focus)) ||
           priorDecisionLines(issue.body).some(isFocusDecision) ||
           priorUnappliedLines(issue.body).some(line => unappliedNumber(line) === focus))) {
        priorFocusTrackers.add(issue.title);
      }
    }
  }
  const summaries = [];
  const verificationNote = lines => lines.length ? `\n\n### Withheld member verification\n${lines.join('\n')}` : '';
  const verificationProblems = [];
  const checkPermission = maintainerPermission(github);
  for (const milestone of releases.values()) {
    const version = milestone.title;
    if (milestone.state !== 'open' || !VERSION.test(version)) continue;
    const release = plan.releases.find(item => item.version === version);
    const title = `Release ${version}`;
    const unrelated = focus && !release && !changedScope.has(version) && byIssue.get(focus)?.milestone?.title !== version &&
        !decisionMilestones.has(milestone.number) && !priorFocusTrackers.has(title);
    const old = trackerFor(refreshed, title);
    if ((!release && !old) || (unrelated && !labels(old).includes('release:ready'))) continue;
    const members = refreshed.filter(issue => editable(issue) && issue.milestone?.number === milestone.number);
    const manual = new Set();
    const problems = [];
    for (const [index, issue] of members.entries()) {
      if (!withheld.has(issue.number) && trustedAuthor(issue)) continue;
      const { live, reason } = await verifyWithheldMember(github, issue, milestone, checkPermission) ?? {};
      if (reason) problems.push(`- #${issue.number}: ${reason}.`);
      if (!live) continue;
      members[index] = live;
      manual.add(issue.number);
    }
    verificationProblems.push(...problems);
    if (unrelated) {
      if (members.some(issue => (withheld.has(issue.number) || !trustedAuthor(issue)) && !manual.has(issue.number))) {
        await api.removeLabel({ ...REPO, issue_number: old.number, name: 'release:ready' });
      }
      continue;
    }
    // An unselected member is not re-checked in the issue loop, so use its live labels.
    const labelled = issue => enforced.has(issue.number) || (labels(issue).includes(`release:${version}`) &&
      labels(issue).some(l => l.startsWith('type:')) && labels(issue).some(l => AREAS.includes(l) || l.startsWith('epic:')));
    const candidates = members.filter(issue => !readinessFailed.has(issue.number) &&
      !labels(issue).some(l => [...FLAGS, 'agent:blocked', 'release:backlog'].includes(l)) && labelled(issue));
    // Release lesson L20: an open release prerequisite blocks release:ready until it lands, even when agent:ready.
    const prerequisites = members.filter(releasePrerequisite);
    // Verification survives rotation only while the member is unchanged since its review.
    const priorVerified = new Set(/<!-- waza-release-verified:(\S*) -->/.exec(old?.body ?? '')?.[1]?.split(',') ?? []);
    // Verification is current when recorded at the live updated_at, or reviewed this pass with only its own writes since.
    // An explicit not-ready review withdraws any recorded verification until a later positive review.
    const notReady = issue => rejected.has(issue.number);
    const verified = members.filter(issue => manual.has(issue.number) ||
      (!withheld.has(issue.number) && trustedAuthor(issue) && !notReady(issue) &&
        (priorVerified.has(`${issue.number}@${issue.updated_at}`) ||
         (validated.has(issue.number) && validated.get(issue.number) === issue.updated_at))));
    const allReviewed = verified.length === members.length;
    const current = new Set(verified.map(issue => issue.number));
    const implementable = issue => labels(issue).includes('agent:ready') && prioritized(issue);
    const landed = await landedIssues(github, candidates
      .filter(issue => !implementable(issue) && current.has(issue.number)).map(issue => issue.number), true);
    const eligible = candidates.filter(issue => implementable(issue) || landed.has(issue.number));
    // A member that left by closing as completed in this milestone is finished work, not a scope change.
    const priorScope = /<!-- waza-release-scope:([\d,]*) -->/.exec(old?.body ?? '')?.[1]?.split(',').filter(Boolean).map(Number);
    const lastScope = members.length === 0 && priorScope?.length === 0
      ? (/<!-- waza-release-completed:([\d,]+) -->/.exec(old?.body ?? '')?.[1]?.split(',').map(Number) ?? [])
      : priorScope;
    const completed = [];
    let sameScope = Boolean(priorScope) && members.every(issue => priorScope.includes(issue.number));
    for (const n of sameScope ? lastScope.filter(n => !members.some(issue => issue.number === n)) : []) {
      let left;
      try {
        ({ data: left } = await api.get({ ...REPO, issue_number: n }));
      } catch (error) {
        if (error.status !== 404 && error.status !== 410) throw error;
      }
      if (left?.state === 'closed' && left.state_reason === 'completed' && left.milestone?.number === milestone.number) {
        completed.push(n);
      } else {
        sameScope = false;
      }
    }
    const fullyCompleted = members.length === 0 && sameScope && completed.length > 0;
    // Preserve completed departures on the transition to empty, even when a scope change withholds readiness.
    const saveCompleted = members.length === 0 && completed.length > 0 && (sameScope || priorScope.length > 0);
    // Tag admission uses the open scope as an allowlist. Completed IDs must not let a reopened issue slip through.
    const scopeMarker = `<!-- waza-release-scope:${members.map(i => i.number).sort((a,b) => a-b).join(',')} -->\n` +
      `<!-- waza-release-verified:${verified.map(i => `${i.number}@${i.updated_at}`).join(',')} -->` +
      (saveCompleted ? `\n<!-- waza-release-completed:${completed.join(',')} -->` : '');
    const hasWork = members.length > 0 || fullyCompleted;
    const ready = allReviewed && !focus && hasWork && eligible.length === members.length &&
      !changedScope.has(version) && sameScope && prerequisites.length === 0;
    const prerequisiteLines = prerequisites.length ?
      `\n\n### Open release prerequisites\n${prerequisites.map(i => `- #${i.number}`).join('\n')}` : '';
    const releaseHeld = heldFor(old?.body, refreshed, version);
    const tracked = new Set([...members.map(i => i.number), ...releaseHeld.map(line => Number(HELD_LINE.exec(line)[1]))]);
    // A focused pass never replaces an existing tracker's summary; its releases entry only seeds a new tracker.
    const summary = release && !(focus && old) ? release.summary : trackerText(old.body).split('\n\n### Implementation')[0];
    const body = `${summary}\n\n### Implementation (${eligible.length}/${members.length} ready)\n${members.map(i => `- #${i.number}`).join('\n')}${prerequisiteLines}${gatingSection(members.filter(i => gating.has(i.number)).map(i => i.number))}${heldSection(releaseHeld)}${decisionHeading}${decisionLines(decisions.filter(d => d.issue.milestone?.number === milestone.number ||
      d.blocks.some(number => members.some(member => member.number === number))), old)}${trackerUnapplied(old?.body, number => tracked.has(number))}${verificationNote(problems)}\n\n${scopeMarker}`;
    const keepReady = allReviewed && focus && old && labels(old).includes('release:ready') && !changedScope.has(version) && sameScope &&
      hasWork && eligible.length === members.length && prerequisites.length === 0;
    const tracker = await updateTracker(old, title, body,
      ['type:roadmap', 'agent:tracking', `release:${version}`, ...(ready || keepReady ? ['release:ready'] : [])], milestone.number);
    summaries.push(`- ${version}: #${tracker.number} (${eligible.length}/${members.length} ready)`);
  }
  const closureLines = plan.closures.map(closure => `- #${closure.number}: ${closure.evidence}`).join('\n') || 'None.';
  const gatingSummary = gatingSection(refreshed.filter(issue => gating.has(issue.number)).map(issue => issue.number));
  const overallUnapplied = trackerUnapplied(oldPlan?.body, number => unapplied.some(entry => entry.number === number) ||
    refreshed.some(issue => issue.number === number && editable(issue)));
  if (!focus) {
    const unreviewed = byIssue.size - cohort.size;
    await updateTracker(oldPlan, PLAN_TITLE, `${plan.summary}${gatingSummary}${heldSection(heldFor(oldPlan?.body, refreshed))}\n\n### Release trackers\n${summaries.join('\n') || 'None.'}${decisionHeading}${decisionLines(decisions)}${overallUnapplied}\n\n### Closure candidates (human review)\n${closureLines}\n\nSweep: ${cohort.size} reviewed; ${unreviewed} not reviewed.\n\n${SWEEP_CURSOR}${sweep.next} -->`,
      ['agent:tracking'], undefined);
  } else if (oldPlan) {
    // A focused pass only updates held and unapplied entries in the overall plan.
    const plan0 = trackerFor(refreshed, PLAN_TITLE) ?? oldPlan;
    const text = trackerText(plan0.body).split('\n\nGenerated by [Waza planning]')[0];
    const stripped = text.replace(/\n\n### Blocked patch candidates \(kept out of scope\)\n(?:- [^\n]*(?:\n|$))*/, '\n\n')
      .replace(/\n\n### Unapplied planning proposals\n<!-- waza-planner-unapplied:v1 -->\n(?:- [^\n]*(?:\n|$))*/, '\n\n');
    const [head, ...rest] = stripped.replace(/\n\n\n+/g, '\n\n').split('\n\n### Release trackers');
    const body = `${head.replace(/\n+$/, '')}${heldSection(heldFor(text, refreshed))}${rest.length ? `\n\n### Release trackers${rest.join('\n\n### Release trackers')}` : ''}${overallUnapplied}`;
    if (body !== text) await updateTracker(plan0, PLAN_TITLE, body, labels(plan0), undefined);
  } else if (overallUnapplied) {
    await updateTracker(null, PLAN_TITLE, `Focused planner findings; the next sweep will reconcile the full plan.${overallUnapplied}`,
      ['agent:tracking'], undefined);
  }
  const previews = briefPreviews.length ? `\n\n### Unposted brief previews (maintainer triage only)\n\n${briefPreviews.join('\n\n')}` : '';
  return `Applied Waza planning batch for ${plan.issues.length} issues.${gatingSummary}${stackSection(plan)}${skippedSection}${unappliedSection(unapplied.map(({ line }) => line))}${verificationNote(verificationProblems)}${previews}\n\n### Closure candidates (human review)\n${closureLines}`;
}

const DIGEST_TRUSTED = ['OWNER', 'MEMBER', 'COLLABORATOR'];
// Only this workflow's own writer and the platform bot the integrity policy names are trusted.
const DIGEST_TRUSTED_BOTS = ['github-actions[bot]', 'dependabot[bot]'];
const DIGEST_MARKERS = /decision-brief:v1|decision-pointer:v1|waza-decision-record:v1|waza-decision-label:v1|waza-author-feedback:v1/;
const DIGEST_CHUNK_BYTES = 20000;
const SWEEP_ISSUE_BYTES = 8000;
const SWEEP_PULL_LIMIT = 40;
const FOCUSED_CONTEXT_LIMIT = 20;

function compact(text, max) {
  const value = (text ?? '').replace(/\s+/g, ' ').trim();
  return { text: value.slice(0, max), length: value.length, truncated: value.length > max };
}

async function pages(github, route, params) {
  const items = [];
  for (let page = 1; ; page++) {
    const { data } = await github.request(route, { ...REPO, ...params, per_page: 100, page });
    if (!Array.isArray(data)) throw new Error(`Unexpected page shape for ${route}.`);
    if (data.length === 0) return items;
    items.push(...data);
    if (page > 50) throw new Error(`Refusing to read more than 50 pages of ${route}.`);
  }
}

// Untrusted authors' text is withheld, matching the agent's approved-integrity GitHub reads.
function trustedAuthor(item) {
  return DIGEST_TRUSTED.includes(item.author_association) ||
    (item.user?.type === 'Bot' && DIGEST_TRUSTED_BOTS.includes(item.user.login));
}

function markerMetadata(comment) {
  const body = comment.body ?? '';
  const brief = BRIEF.exec(body);
  const pointer = /<!-- decision-pointer:v1 brief=(\S+) -->/.exec(body);
  const label = /<!-- waza-decision-label:v1 id=(\S+) rev=(\d+) label=(\S+) event=(\d+) -->/.exec(body);
  const parsedBrief = brief ? { comment, id: brief[1], rev: Number(brief[2]) } : null;
  const isStack = comment.user?.login === 'github-actions[bot]' && body.includes(STACK_PLAN);
  let stackPlan = null;
  if (isStack) {
    const estimate = /about (\d+) changed lines/.exec(body);
    const layers = [...body.matchAll(/^(\d+)\. (.+) \(about (\d+) lines\)\r?$/gm)];
    if ([...body.matchAll(/^[ \t]*\d+\..*\r?$/gm)].length !== layers.length) {
      throw new Error(`Invalid layer lines on comment ${comment.id}.`);
    }
    stackPlan = estimate ? { lines: Number(estimate[1]),
      ...(body.includes(STACK_DEFERRED) ? { deferred: true } :
        layers.length ? { layers: layers.map((match, index) => {
          if (Number(match[1]) !== index + 1) throw new Error(`Invalid layer order on comment ${comment.id}.`);
          return { title: bodyText(match[2], 60), lines: Number(match[3]) };
        }) } : {}) } : null;
    const problem = sizeProblem(stackPlan, false);
    if (problem) throw new Error(`Invalid recorded stack plan on comment ${comment.id}: ${problem}.`);
  }
  return {
    brief: brief ? { id: brief[1], rev: Number(brief[2]), blocks: (brief[3]?.match(/\d+/g) ?? []).map(Number) } : null,
    recorded_choice: parsedBrief ? recordedChoice(parsedBrief) : null,
    pointer: pointer ? pointer[1] : null,
    label: label ? { id: label[1], rev: Number(label[2]), label: label[3], event: Number(label[4]) } : null,
    author_feedback: body.includes(FEEDBACK),
    stack_plan: stackPlan,
  };
}

function closingPulls(node, verifyOnMain) {
  const refs = node.closedByPullRequestsReferences;
  if (refs.totalCount !== refs.nodes.length) throw new Error(`Incomplete linked pull request evidence for #${node.number}.`);
  const repository = `${REPO.owner}/${REPO.repo}`;
  return refs.nodes.map(pr => ({ number: pr.number, state: pr.state,
    merged_to_main: mergedToMain(pr, repository),
    ...(verifyOnMain ? { oid: pr.mergeCommit?.oid } : {}) }));
}

// `settled` also requires no open closing PR, so unfinished follow-up work does not count as landed.
async function landedIssues(github, numbers, settled = false, verifyOnMain = false) {
  const landed = new Set();
  for (let offset = 0; offset < numbers.length; offset += SWEEP_LIMIT) {
    for (const [number, pulls] of await linkedPullRequests(github, numbers.slice(offset, offset + SWEEP_LIMIT), verifyOnMain)) {
      if (settled && pulls.some(pr => pr.state === 'OPEN')) continue;
      for (const pull of pulls) {
        if (pull.merged_to_main && (!verifyOnMain || await commitOnMain(github, REPO, pull.oid))) {
          landed.add(number);
          break;
        }
      }
    }
  }
  return landed;
}

async function linkedPullRequests(github, numbers, verifyOnMain = false) {
  if (!numbers.length) return new Map();
  if (!numbers.every(positive)) throw new Error('Invalid issue number in planner inventory.');
  const fields = numbers.map(n => `i${n}: issue(number: ${n}) { number ${closingPullFields} }`);
  const result = await github.graphql(`query($owner: String!, $repo: String!) {
    repository(owner: $owner, name: $repo) { ${fields.join('\n')} } }`, REPO);
  return new Map(numbers.map(number => {
    const node = result.repository[`i${number}`];
    if (node?.number !== number) throw new Error(`Missing linked pull request evidence for #${number}.`);
    return [number, closingPulls(node, verifyOnMain)];
  }));
}

async function buildDigest(github, now = new Date(), input) {
  const focus = focusNumber(input);
  const snapshot = now.toISOString();
  const since = new Date(now.getTime() - 14 * 24 * 3600 * 1000).toISOString();
  const open = (await pages(github, 'GET /repos/{owner}/{repo}/issues', { state: 'open' })).filter(issue => !issue.pull_request);
  const target = focus === null ? null : open.find(issue => issue.number === focus && editable(issue));
  if (focus !== null && !target) throw new Error(`Focused planner target #${focus} is not an open implementation issue.`);
  const sweep = target ? null : sweepSelection(open, snapshot);
  const selected = new Set(sweep?.cohort ?? [focus]);
  const linked = await linkedPullRequests(github, [...selected]);
  const gatingIds = gatingWorkflowIds();
  const issues = [];
  const references = new Set();
  for (const issue of open.filter(i => selected.has(i.number))) {
    const trusted = trustedAuthor(issue);
    const workflow = editable(issue) ? gatingWorkflow(issue, gatingIds) : null;
    const comments = issue.comments ? await pages(github, 'GET /repos/{owner}/{repo}/issues/{issue_number}/comments',
      { issue_number: issue.number }) : [];
    const markers = comments.filter(c => trustedAuthor(c) && (DIGEST_MARKERS.test(c.body ?? '') ||
      (c.user?.login === 'github-actions[bot]' && c.body?.includes(STACK_PLAN))));
    const recent = comments.filter(c => trustedAuthor(c) && !markers.includes(c)).slice(-2);
    const authorReplies = comments.filter(c => c.user?.login === issue.user?.login && !markers.includes(c) && !recent.includes(c));
    const body = compact(issue.body, 1500);
    if (target) {
      for (const source of [issue, ...comments].filter(trustedAuthor)) {
        for (const match of `${source.title ?? ''}\n${source.body ?? ''}`.matchAll(/#([1-9]\d*)\b/g)) references.add(Number(match[1]));
      }
    }
    issues.push({
      number: issue.number, title: trusted ? issue.title : null, title_withheld: !trusted,
      author: issue.user?.login, association: issue.author_association,
      created_at: issue.created_at, updated_at: issue.updated_at,
      labels: labels(issue), milestone: issue.milestone ? { title: issue.milestone.title, state: issue.milestone.state } : null,
      assignees: (issue.assignees ?? []).map(a => a.login), linked_prs: linked.get(issue.number) ?? null,
      ...(workflow ? { gating_workflow: workflow } : {}),
      body: trusted ? body.text : null, body_length: body.length, body_truncated: trusted && body.truncated,
      body_withheld: !trusted, comment_count: comments.length,
      comments: [...markers, ...recent, ...authorReplies.slice(-1)].map(c => {
        const marker = markers.includes(c);
        const text = compact(c.body, marker ? 600 : 300);
        return { id: c.id, author: c.user?.login, association: c.author_association, created_at: c.created_at,
          updated_at: c.updated_at, marker, ...(marker ? { metadata: markerMetadata(c) } : {}),
          text: trustedAuthor(c) ? text.text : null, text_truncated: trustedAuthor(c) && text.truncated, withheld: !trustedAuthor(c) };
      }),
    });
    if (sweep && Buffer.byteLength(JSON.stringify(issues.at(-1))) > SWEEP_ISSUE_BYTES) {
      // Trimmed evidence cannot verify a change, so the issue keeps its state and the rotation still advances.
      Object.assign(issues.at(-1), { comments: [], evidence_deferred: true });
      sweep.deferred = [...(sweep.deferred ?? []), issue.number];
    }
    if (sweep && Buffer.byteLength(JSON.stringify(issues.at(-1))) > SWEEP_ISSUE_BYTES) {
      throw new Error(`Detailed sweep evidence exceeds ${SWEEP_ISSUE_BYTES} bytes on #${issue.number}.`);
    }
  }
  const pulls = await pages(github, 'GET /repos/{owner}/{repo}/pulls', { state: 'open' });
  const closed = (await pages(github, 'GET /repos/{owner}/{repo}/issues', { state: 'closed', since }))
    .filter(item => !item.pull_request && item.closed_at >= since);
  const milestones = await pages(github, 'GET /repos/{owner}/{repo}/milestones', { state: 'all' });
  const releases = (await github.request('GET /repos/{owner}/{repo}/releases', { ...REPO, per_page: 30 })).data;
  const tags = await pages(github, 'GET /repos/{owner}/{repo}/tags', {});
  const commits = (await github.request('GET /repos/{owner}/{repo}/commits', { ...REPO, sha: 'main', per_page: 60 })).data;
  const tagNames = new Set(tags.map(tag => tag.name));
  const contextIssue = i => ({ number: i.number, title: trustedAuthor(i) ? compact(i.title, 120).text : null,
    milestone: i.milestone?.title ?? null, labels: labels(i) });
  const contextRank = i => references.has(i.number) ? 2 :
    target?.milestone && i.milestone?.title === target.milestone.title ? 1 : 0;
  const focusedContext = candidates => candidates.filter(i => i.number !== focus)
    .sort((a, b) => contextRank(b) - contextRank(a) || b.number - a.number).slice(0, FOCUSED_CONTEXT_LIMIT);
  const relatedPulls = pulls.map(p => ({ number: p.number, title: trustedAuthor(p) ? p.title : null, draft: p.draft,
    head: trustedAuthor(p) ? p.head?.ref : null, author: p.user?.login, withheld: !trustedAuthor(p),
    references: trustedAuthor(p) ? [...new Set(`${p.title ?? ''}\n${p.body ?? ''}`.match(/#\d+/g) ?? [])]
      .filter(ref => selected.has(Number(ref.slice(1)))) : [] }))
    .filter(pr => pr.references.length || [...linked.values()].some(links => links.some(link => link.number === pr.number)));
  const summary = {
    snapshot, since, open_issues: open.length,
    ...(target ? { focus, open_context: focusedContext(open).map(contextIssue) } : {}),
    ...(sweep ? { cohort: sweep.cohort, inventory: open.map(i => ({ ...contextIssue(i),
      review: !editable(i) ? 'not-implementation' : selected.has(i.number) ? 'selected' : 'unreviewed',
      gating_workflow: editable(i) ? gatingWorkflow(i, gatingIds) : null,
    })) } : {}),
    milestones: milestones.map(m => ({ number: m.number, title: m.title, state: m.state, open_issues: m.open_issues,
      closed_issues: m.closed_issues, tag_published: tagNames.has(m.title) })),
    pulls: sweep ? relatedPulls.slice(0, SWEEP_PULL_LIMIT) : relatedPulls,
    ...(sweep ? { pulls_truncated: relatedPulls.length > SWEEP_PULL_LIMIT } : {}),
    closed: focusedContext(closed).map(i => ({ ...contextIssue(i), state_reason: i.state_reason, closed_at: i.closed_at })),
    releases: releases.map(r => ({ tag: r.tag_name, published_at: r.published_at, prerelease: r.prerelease, draft: r.draft })),
    tags: tags.map(t => t.name),
    commits: commits.map(c => ({ sha: c.sha.slice(0, 12), date: c.commit.author?.date, subject: c.commit.message.split('\n')[0].slice(0, 120) })),
  };
  const chunks = [];
  let current = [];
  for (const issue of issues) {
    const next = [...current, issue];
    if (current.length && Buffer.byteLength(next.map(item => JSON.stringify(item)).join('\n')) > DIGEST_CHUNK_BYTES) {
      chunks.push(current);
      current = [issue];
    } else {
      current = next;
    }
  }
  if (current.length) chunks.push(current);
  summary.issue_files = chunks.map((chunk, index) => ({ file: `issues-${String(index + 1).padStart(2, '0')}.jsonl`,
    issues: chunk.map(item => item.number) }));
  return { summary, chunks, sweep };
}

async function writeDigest(github, directory, input, receiptPath, now = new Date()) {
  const path = require('node:path');
  const { summary, chunks, sweep } = await buildDigest(github, now, input);
  fs.mkdirSync(directory, { recursive: true });
  for (const [index, chunk] of chunks.entries()) {
    fs.writeFileSync(path.join(directory, summary.issue_files[index].file), chunk.map(item => JSON.stringify(item)).join('\n') + '\n');
  }
  fs.writeFileSync(path.join(directory, 'summary.json'), JSON.stringify(summary));
  if (sweep) fs.writeFileSync(receiptPath, JSON.stringify(sweep));
  return `Planning digest: ${summary.open_issues} open issues${summary.focus ? `, focused on #${summary.focus}` : ''} in ${chunks.length} files at ${summary.snapshot}.`;
}

const isPlainObject = value => value !== null && typeof value === 'object' && !Array.isArray(value);

function parseProposal(text, encoding) {
  try {
    return JSON.parse(text);
  } catch {
    throw new Error(`Planner proposal is not valid ${encoding} JSON.`);
  }
}

function requireProposalObject(value) {
  if (!isPlainObject(value)) throw new Error('Planner proposal is not a JSON object.');
  return value;
}

// Safe-job inputs are strings, so an agent can add one escaping layer; undo at most one and never more.
function decodeProposal(text) {
  let first;
  try {
    first = JSON.parse(text);
  } catch {
    if (!text.trim().startsWith('{\\"')) throw new Error('Planner proposal is not valid JSON.');
    const inner = parseProposal(`"${text}"`, 'escaped');
    console.log('::notice::Planner proposal was over-escaped; undid one escaping layer.');
    return requireProposalObject(parseProposal(inner, 'escaped'));
  }
  if (typeof first !== 'string') return requireProposalObject(first);
  console.log('::notice::Planner proposal was a quoted JSON string; undid one quoting layer.');
  return requireProposalObject(parseProposal(first, 'quoted'));
}

async function apply(type, github, context) {
  if (type !== 'apply_triage' && type !== 'apply_release_plan') throw new Error('Unsupported structured planning request type.');
  const { items } = JSON.parse(fs.readFileSync(process.env.GH_AW_AGENT_OUTPUT, 'utf8'));
  const selected = items.filter(item => item.type === type);
  if (selected.length !== 1 || typeof selected[0].proposal !== 'string') throw new Error('Exactly one structured planning request is required.');
  const staged = process.env.GH_AW_SAFE_OUTPUTS_STAGED === 'true';
  const enabled = process.env.WAZA_PLANNING_WRITES === 'true' && !staged;
  const proposal = decodeProposal(selected[0].proposal);
  if (type === 'apply_triage') return triage(github, context, proposal, enabled);
  const focus = focusNumber(context.payload.inputs?.issue_number);
  const receipt = focus ? undefined :
    JSON.parse(fs.readFileSync(require('node:path').join(process.env.RUNNER_TEMP, 'waza-planner-sweep.json'), 'utf8'));
  if (!focus && !receipt) throw new Error('Missing planner sweep evidence.');
  return planRelease(github, context, proposal, enabled, receipt);
}

const TRIAGE_LABELS = Object.freeze({ types: Object.freeze([...TYPES]), areas: Object.freeze([...AREAS]), flags: Object.freeze([...FLAGS]) });

module.exports = { apply, buildDigest, decide, decisionPreflight, gatingWorkflowIds, planRelease, sweepSelection, triage, TRIAGE_LABELS, writeDigest };
