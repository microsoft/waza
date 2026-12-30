'use strict';

const maxClosureSkewMs = 2_000;
const pullFields = 'number state baseRefName baseRepository { nameWithOwner } mergeCommit { oid }';
const closingPullFields = `closedByPullRequestsReferences(first: 20, includeClosedPrs: true) { totalCount nodes { ${pullFields} } }`;

const latestClosure = `
  query($owner: String!, $repo: String!, $number: Int!) {
    repository(owner: $owner, name: $repo) {
      issue(number: $number) {
        state
        stateReason
        closedAt
        milestone { title }
        ${closingPullFields}
        timelineItems(last: 1, itemTypes: [CLOSED_EVENT, REOPENED_EVENT]) {
          nodes {
            __typename
            ... on ClosedEvent {
              id
              createdAt
              closer {
                __typename
                ... on PullRequest { ${pullFields} }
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

function mergedToMain(pull, repository) {
  return pull.state === 'MERGED' && pull.baseRefName === 'main' &&
    pull.baseRepository?.nameWithOwner?.toLowerCase() === repository.toLowerCase();
}

async function commitOnMain(github, repo, oid) {
  if (!/^[0-9a-f]{40}$/.test(oid ?? '')) throw new Error('Missing or invalid closing commit OID');
  const { data } = await github.rest.repos.compareCommitsWithBasehead({
    ...repo, basehead: `${oid}...main`, per_page: 1,
  });
  if (data?.base_commit?.sha !== oid || !/^[0-9a-f]{40}$/.test(data.merge_base_commit?.sha ?? '') ||
      !['ahead', 'identical', 'behind', 'diverged'].includes(data.status) ||
      ['ahead', 'identical'].includes(data.status) !== (data.merge_base_commit.sha === oid)) {
    throw new Error(`Unexpected GitHub comparison for ${oid}...main`);
  }
  return data.merge_base_commit.sha === oid;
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
  let commits = [];
  if (closer?.__typename === 'PullRequest') {
    reason = `closed by ${closer.baseRepository?.nameWithOwner ?? 'pull request '}#${closer.number} before ${tag} was published`;
    if (mergedToMain(closer, repository)) commits = [closer.mergeCommit?.oid];
  } else if (closer?.__typename === 'Commit') {
    reason = `closed by commit ${closer.oid} before ${tag} was published`;
    commits = [closer.oid];
  } else if (closer === null) {
    // A manual backfill has no timeline closer. Only a native closing PR link is evidence.
    const refs = issue.closedByPullRequestsReferences;
    if (!Array.isArray(refs?.nodes) || refs.totalCount !== refs.nodes.length) {
      throw new Error('Incomplete issue closing pull request references');
    }
    if (!refs.nodes.some(pull => pull.state === 'OPEN')) {
      commits = refs.nodes.filter(pull => mergedToMain(pull, repository)).map(pull => pull.mergeCommit?.oid);
    }
  }
  return {
    closureId: event.id,
    tag,
    commits,
    comment: noted ? null : `Reopened: ${reason}. No linked fix was verified on main before publication.\n\n${marker}`,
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
    const decision = decide(result.issue, release, comments, repository);
    for (const oid of decision?.commits ?? []) {
      if (await commitOnMain(github, { owner, repo }, oid)) return null;
    }
    return decision;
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

module.exports = { closingPullFields, commitOnMain, decide, guard, mergedToMain };
