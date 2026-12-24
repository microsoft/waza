'use strict';

const maxClosureSkewMs = 2_000;

const latestClosure = `
  query($owner: String!, $repo: String!, $number: Int!) {
    repository(owner: $owner, name: $repo) {
      issue(number: $number) {
        state
        stateReason
        closedAt
        milestone { title }
        timelineItems(last: 1, itemTypes: [CLOSED_EVENT, REOPENED_EVENT]) {
          nodes {
            __typename
            ... on ClosedEvent {
              id
              createdAt
              closer {
                __typename
                ... on PullRequest { number mergedAt baseRefName repository { nameWithOwner } }
                ... on Commit { oid }
              }
            }
          }
        }
      }
    }
  }`;

function releaseMilestone(issue) {
  const tag = issue.milestone?.title;
  return issue.state === 'CLOSED' && issue.stateReason === 'COMPLETED' &&
    /^v(0|[1-9]\d*)\.(0|[1-9]\d*)\.(0|[1-9]\d*)$/.test(tag) ? tag : null;
}

function matchesClosureTime(eventTime, issueTime) {
  return typeof eventTime === 'string' && typeof issueTime === 'string' &&
    Math.abs(Date.parse(eventTime) - Date.parse(issueTime)) <= maxClosureSkewMs;
}

function decide(issue, release, comments, repository) {
  const tag = releaseMilestone(issue);
  if (!tag) return null;
  if (release !== null) {
    if (release.tag_name !== tag || typeof release.draft !== 'boolean' ||
        (release.published_at !== null && !Number.isFinite(Date.parse(release.published_at)))) {
      throw new Error(`Unexpected GitHub release response for ${tag}`);
    }
    if (!release.draft && release.published_at !== null) return null;
  }

  const event = issue.timelineItems?.nodes?.[0];
  if (event?.__typename !== 'ClosedEvent' || !matchesClosureTime(event.createdAt, issue.closedAt) ||
      !/^[A-Za-z0-9_-]+$/.test(event.id ?? '')) {
    throw new Error('Latest issue transition does not match its live closure');
  }
  const marker = `<!-- release-scope-guard:${event.id} -->`;
  const noted = comments.some(({ user, body }) =>
    user?.login === 'github-actions[bot]' && body?.endsWith(`\n\n${marker}`));

  const closer = event.closer;
  let reason = `this issue was closed before ${tag} was published`;
  if (closer?.__typename === 'PullRequest') {
    const source = closer.repository.nameWithOwner;
    reason = source === repository && closer.mergedAt && closer.baseRefName === 'main'
      ? `fixed on main in #${closer.number}`
      : `closed by ${source}#${closer.number} before ${tag} was published`;
  } else if (closer?.__typename === 'Commit') {
    reason = `closed by commit ${closer.oid} before ${tag} was published`;
  }
  return {
    closureId: event.id,
    tag,
    comment: noted ? null : `Reopened: ${reason}. Issues in the ${tag} milestone stay open until ${tag} publishes.\n\n${marker}`,
  };
}

async function guard({ github, context }) {
  const { owner, repo } = context.repo;
  const number = context.payload.issue.number;
  const issueParams = { owner, repo, issue_number: number };
  const repository = `${owner}/${repo}`;

  async function readDecision(comments = []) {
    // Use the latest live closure, not an event snapshot that may be queued or rerun.
    const { repository: result } = await github.graphql(latestClosure, { owner, repo, number });
    if (!result?.issue) throw new Error(`Could not read issue #${number}`);
    const tag = releaseMilestone(result.issue);
    if (!tag) return null;

    let release;
    try {
      ({ data: release } = await github.rest.repos.getReleaseByTag({ owner, repo, tag }));
    } catch (error) {
      if (error.status !== 404) throw error;
      release = null;
    }
    return decide(result.issue, release, comments, repository);
  }

  const initial = await readDecision();
  if (!initial) return;
  const comments = await github.paginate(github.rest.issues.listComments, { ...issueParams, per_page: 100 });
  const current = await readDecision(comments);
  if (current?.closureId !== initial.closureId || current.tag !== initial.tag) return;

  if (current.comment) {
    // A rerun after a failed reopen can use this note without writing it again.
    await github.rest.issues.createComment({ ...issueParams, body: current.comment });
    const beforeReopen = await readDecision();
    if (beforeReopen?.closureId !== current.closureId || beforeReopen.tag !== current.tag) return;
  }
  await github.rest.issues.update({ ...issueParams, state: 'open' });
}

module.exports = { decide, guard };
