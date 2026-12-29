'use strict';

// Advisory intake rules for outside-contributor fork PRs (#1768). Documented in CONTRIBUTING.md.
const { LIMIT, evaluate: evaluateSize, visibleLines } = require('./pr-size.cjs');
const { scanFiles, treeHosts } = require('./fork-intake-scan.cjs');

const ACCEPTED_LABEL = 'contributor:accepted';
const SIZE_APPROVED_LABEL = 'contributor:size-approved';
const MISSING_ISSUE_LABEL = 'contributor:needs-accepted-issue';
const OPEN_PR_CAP = 3;
const MAX_REFERENCES = 10;
// author_association values GitHub assigns to people with repository access; their PRs are exempt.
const TRUSTED_ASSOCIATIONS = new Set(['OWNER', 'MEMBER', 'COLLABORATOR']);

const escapeRegExp = text => text.replace(/[.*+?^${}()|[\]\\]/g, '\\$&');
const labelNames = labels => (labels ?? []).map(label => (typeof label === 'string' ? label : label?.name)).filter(Boolean);
const pass = message => ({ ok: true, message });
const fail = message => ({ ok: false, message });

// A deleted fork has no head repository and still counts as a fork.
function isOutsideFork(pr, repository) {
  if (TRUSTED_ASSOCIATIONS.has(pr?.author_association)) return false;
  return String(pr?.head?.repo?.full_name ?? '').toLowerCase() !== repository.toLowerCase();
}

// Standalone `Fixes #N` / `Refs #N` lines (and same-repository long forms) outside code fences and comments.
function issueReferences(body, repository) {
  const repo = escapeRegExp(repository);
  const pattern = new RegExp('^ {0,3}(fix(?:e[sd])?|close[sd]?|resolve[sd]?|refs?)[ \\t]*:?[ \\t]+' +
    `(?:#|${repo}#|https://github\\.com/${repo}/issues/)(\\d+)[ \\t]*\\.?[ \\t]*$`, 'i');
  const references = new Map();
  for (const line of visibleLines(body)) {
    const match = pattern.exec(line);
    if (!match) continue;
    const number = Number(match[2]);
    if (Number.isSafeInteger(number) && number > 0 && !references.has(number)) {
      references.set(number, /^refs?$/i.test(match[1]) ? 'refs' : 'fixes');
    }
  }
  return [...references].map(([number, kind]) => ({ number, kind }));
}

function evaluateIssue(references, issues) {
  if (references.length === 0) {
    return fail('No linked issue. Add a standalone `Fixes #N` line (full fix) or `Refs #N` line (partial work) naming an ' +
      `open issue labeled \`${ACCEPTED_LABEL}\`. If none exists, open an issue first and wait for a maintainer to accept it.`);
  }
  if (references.length > MAX_REFERENCES) return fail(`Link at most ${MAX_REFERENCES} issues; this PR links ${references.length}.`);
  const accepted = issues.filter(issue => !issue.pull_request && issue.state === 'open' &&
    labelNames(issue.labels).includes(ACCEPTED_LABEL));
  if (accepted.length) return pass(`Linked accepted issue: #${accepted.map(issue => issue.number).join(', #')}.`);
  return fail(`None of the linked issues (#${references.map(ref => ref.number).join(', #')}) is an open issue labeled ` +
    `\`${ACCEPTED_LABEL}\`. Ask on the issue for a maintainer to accept it; the check re-runs when you edit or push this PR.`);
}

// The oldest OPEN_PR_CAP open PRs per author (by account ID, creation time, then number) are reviewed.
function evaluateCap(openPulls, pr, repository) {
  const mine = openPulls.filter(pull => pull.user?.id === pr.user?.id && isOutsideFork(pull, repository));
  if (!mine.some(pull => pull.number === pr.number)) mine.push(pr);
  mine.sort((a, b) => Date.parse(a.created_at) - Date.parse(b.created_at) || a.number - b.number);
  const rank = mine.findIndex(pull => pull.number === pr.number) + 1;
  if (rank <= OPEN_PR_CAP) return pass(`Open PRs from this author: ${mine.length} (cap ${OPEN_PR_CAP}).`);
  return fail(`This author has ${mine.length} open PRs, drafts included; only the ${OPEN_PR_CAP} oldest are reviewed. ` +
    'Close or finish an older PR, then push to or edit this one to re-run the check.');
}

// Stack and size:large body markers do not exempt fork PRs; only a maintainer-applied label does.
// Missing counts or file totals are incomplete data, which must not pass.
function evaluateForkSize(files, expectedFiles, labels) {
  const counted = file => Number.isSafeInteger(file.additions) && Number.isSafeInteger(file.deletions);
  if (!Number.isSafeInteger(expectedFiles) || !files.every(counted)) {
    return fail('Could not size this PR: GitHub returned incomplete file counts. Push again to re-run the check.');
  }
  const result = evaluateSize({ files, body: '', expectedFiles });
  if (result.ok) return pass(result.message);
  if (result.counted === undefined) return fail(result.message);
  if (labelNames(labels).includes(SIZE_APPROVED_LABEL)) {
    return pass(`${result.counted} changed lines counted; a maintainer approved the size with \`${SIZE_APPROVED_LABEL}\`.`);
  }
  return fail(`${result.counted} changed lines counted (${result.skipped} excluded as generated, lockfile or fixture data); ` +
    `outside contributions are limited to ${LIMIT}. Split the change into smaller PRs, each linked to its accepted ` +
    `issue, or ask a maintainer on the issue for the \`${SIZE_APPROVED_LABEL}\` label.`);
}

function boundedFindings(findings) {
  const limit = 20;
  return findings.length <= limit ? findings : [...findings.slice(0, limit), `${findings.length - limit} more findings omitted.`];
}

function evaluateIntake({ pr, repository, references, issues, openPulls, files, scan }) {
  const results = [
    { rule: 'Accepted issue', ...evaluateIssue(references, issues) },
    { rule: 'Open PR cap', ...evaluateCap(openPulls, pr, repository) },
    { rule: 'Size', ...evaluateForkSize(files, pr.changed_files, pr.labels) },
  ];
  if (scan) {
    const message = [];
    if (scan.blocking.length) message.push(...boundedFindings(scan.blocking),
      'Remove sensitive values and revoke or rotate any real exposed credentials; removal does not erase commit history.');
    if (scan.incomplete) message.push(`Scan incomplete for ${scan.incomplete} file(s); maintainer review is needed.`);
    results.push({ rule: 'Personal data and secrets', ok: message.length === 0,
      message: message.join(' ') || 'No personal data or secret patterns found in added lines.' });
  }
  return { ok: results.every(result => result.ok), results, review: boundedFindings(scan?.review ?? []) };
}

async function fetchIssues(github, owner, repo, repositoryUrl, references) {
  if (!repositoryUrl) throw new Error('Contributor intake requires the event repository API URL.');
  const issues = [];
  for (const { number } of references.slice(0, MAX_REFERENCES)) {
    try {
      const { data } = await github.rest.issues.get({ owner, repo, issue_number: number });
      if (data.number === number && data.repository_url === repositoryUrl) issues.push(data);
    } catch (err) {
      // A missing or deleted issue is simply not accepted; any other API failure must not pass.
      if (err?.status !== 404 && err?.status !== 410) throw err;
    }
  }
  return issues;
}

async function check({ github, context, core, knownHosts }) {
  const event = context.payload.pull_request;
  const number = event?.number;
  if (!number) throw new Error('Fork intake check requires a pull_request event.');
  const { owner, repo } = context.repo;
  const repository = `${owner}/${repo}`;
  const { data: pr } = await github.rest.pulls.get({ owner, repo, pull_number: number });
  if (!isOutsideFork(pr, repository)) {
    core.notice('Not an outside-contributor fork PR; intake rules do not apply.');
    return { ok: true, skipped: true, results: [] };
  }
  const sameRevision = current => Boolean(event.head?.sha && event.base?.sha &&
    current.head?.sha === event.head.sha && current.base?.sha === event.base.sha);
  const stale = () => {
    core.setFailed('The PR head or base changed; run contributor intake again for the current revision.');
    return { ok: false, stale: true, results: [], review: [] };
  };
  if (!sameRevision(pr)) return stale();
  const references = issueReferences(pr.body, repository);
  const issues = await fetchIssues(github, owner, repo, context.payload.repository?.url, references);
  const openPulls = await github.paginate(github.rest.pulls.list, { owner, repo, state: 'open', per_page: 100 });
  const files = await github.paginate(github.rest.pulls.listFiles, { owner, repo, pull_number: number, per_page: 100 });
  const { data: after } = await github.rest.pulls.get({ owner, repo, pull_number: number });
  if (!sameRevision(after)) return stale();
  const scan = scanFiles(files, knownHosts ?? treeHosts());
  const result = evaluateIntake({ pr, repository, references, issues, openPulls, files, scan });
  const lines = result.results.map(item => `- ${item.ok ? 'PASS' : 'FAIL'} **${item.rule}**: ${item.message}`);
  const review = result.review.map(item => `- ${item}`);
  await core.summary.addHeading('Contributor intake', 2)
    .addRaw(`${lines.join('\n')}\n\n${review.length ? `Maintainer review (advisory):\n${review.join('\n')}\n\n` : ''}` +
      'See CONTRIBUTING.md for the outside-contribution rules.', true).write();
  for (const item of result.review) core.warning(`Maintainer review: ${item}`);
  for (const item of result.results) {
    if (item.ok) core.notice(`${item.rule}: ${item.message}`);
    else core.error(`${item.rule}: ${item.message}`);
  }
  if (!result.ok) core.setFailed('Contributor intake rules not met; see the job summary for what to change.');
  return result;
}

// Runs from the base branch under pull_request_target: reads the PR body and linked issues as data,
// never checks out or runs fork code, and only adds or removes MISSING_ISSUE_LABEL.
async function syncLabel({ github, context, core }) {
  const event = context.payload.pull_request;
  if (!event?.number) throw new Error('Contributor intake labeling requires a pull_request_target event.');
  const { owner, repo } = context.repo;
  const repository = `${owner}/${repo}`;
  const args = { owner, repo, pull_number: event.number };
  const labelArgs = { owner, repo, issue_number: event.number };
  let { data: pr } = await github.rest.pulls.get(args);
  // Pending events can arrive out of order. Always reconcile live state and recheck after issue lookup.
  for (let attempt = 0; attempt < 3; attempt++) {
    if (!isOutsideFork(pr, repository) || pr.state !== 'open') return { skipped: true };
    const references = issueReferences(pr.body, repository);
    const issues = await fetchIssues(github, owner, repo, context.payload.repository?.url, references);
    const { data: latest } = await github.rest.pulls.get(args);
    if (!isOutsideFork(latest, repository) || latest.state !== 'open') return { skipped: true };
    if (latest.head?.sha !== pr.head?.sha || latest.base?.sha !== pr.base?.sha || latest.body !== pr.body) {
      pr = latest;
      continue;
    }
    const accepted = evaluateIssue(references, issues).ok;
    const labeled = labelNames(latest.labels).includes(MISSING_ISSUE_LABEL);
    if (!accepted && !labeled) {
      await github.rest.issues.addLabels({ ...labelArgs, labels: [MISSING_ISSUE_LABEL] });
    } else if (accepted && labeled) {
      await github.rest.issues.removeLabel({ ...labelArgs, name: MISSING_ISSUE_LABEL });
    }
    return { accepted, changed: accepted === labeled };
  }
  core.setFailed('The PR kept changing during linked-issue verification; no label change was made.');
  return { skipped: true };
}

module.exports = {
  ACCEPTED_LABEL, MISSING_ISSUE_LABEL, OPEN_PR_CAP, SIZE_APPROVED_LABEL,
  check, evaluateCap, evaluateForkSize, evaluateIntake, evaluateIssue, isOutsideFork, issueReferences, syncLabel,
};
