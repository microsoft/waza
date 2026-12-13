#!/usr/bin/env node
'use strict';

const crypto = require('node:crypto');
const fs = require('node:fs');
const path = require('node:path');
const { spawnSync } = require('node:child_process');

const EVIDENCE_KIND = 'waza.pr-feedback-evidence';
const LEDGER_KIND = 'waza.pr-feedback-ledger';
const SAMPLING_FRAME_KIND = 'waza.pr-feedback-sampling-frame';
const SAMPLING_FRAME_VERSION = 1;
const SCHEMA = 1;
const PAGE_SIZE = 100;
const MAX_GRAPHQL_PAGES = 10000;
const SHA40 = /^[0-9a-f]{40}$/;
const SOURCE_ID = /^[A-Za-z0-9._:/+=-]+$/;
const SAFE_SLUG = /^[A-Za-z0-9][A-Za-z0-9._-]*$/;
const OWNER_BASES = new Set(['explicit_squad_label', 'linked_issue', 'path_charter_inference', 'conflict', 'unknown']);
const SOURCE_ROLES = new Set(['evidence', 'reply', 'duplicate', 'context']);
const FIX_DISPOSITIONS = new Set(['verified-fix', 'non-reproduced', 'deferred', 'disputed', 'unknown']);
const OCCURRENCE_ROLES = new Set(['evidence', 'duplicate']);
const COLLECTION_AUTH_MODES = new Set(['user', 'github-actions-installation']);
const OPAQUE_SERIALIZED_BODY = /^System\.[A-Za-z.]+(?:\d+)?(?:\[.*\])?$/;

const PR_QUERY = `
query FeedbackPullRequest($owner: String!, $name: String!, $number: Int!) {
  repository(owner: $owner, name: $name) {
    pullRequest(number: $number) {
      number url title state isDraft createdAt updatedAt mergedAt
      mergeCommit { oid }
      headRefOid baseRefOid
      author { login __typename }
      baseRepository { nameWithOwner }
      headRepository { nameWithOwner }
      milestone { number title url }
    }
  }
}`;

const CONNECTION_QUERIES = {
  labels: `
query FeedbackLabels($owner: String!, $name: String!, $number: Int!, $after: String) {
  repository(owner: $owner, name: $name) {
    pullRequest(number: $number) {
      labels(first: 100, after: $after) {
        totalCount
        pageInfo { hasNextPage endCursor }
        nodes { name color }
      }
    }
  }
}`,
  files: `
query FeedbackFiles($owner: String!, $name: String!, $number: Int!, $after: String) {
  repository(owner: $owner, name: $name) {
    pullRequest(number: $number) {
      files(first: 100, after: $after) {
        totalCount
        pageInfo { hasNextPage endCursor }
        nodes { path additions deletions changeType }
      }
    }
  }
}`,
  commits: `
query FeedbackCommits($owner: String!, $name: String!, $number: Int!, $after: String) {
  repository(owner: $owner, name: $name) {
    pullRequest(number: $number) {
      commits(first: 100, after: $after) {
        totalCount
        pageInfo { hasNextPage endCursor }
        nodes {
          commit {
            oid messageHeadline committedDate authoredDate url
            author { name email user { login __typename } }
          }
        }
      }
    }
  }
}`,
  reviews: `
query FeedbackReviews($owner: String!, $name: String!, $number: Int!, $after: String) {
  repository(owner: $owner, name: $name) {
    pullRequest(number: $number) {
      reviews(first: 100, after: $after) {
        totalCount
        pageInfo { hasNextPage endCursor }
        nodes {
          id databaseId state body submittedAt updatedAt url
          author { login __typename }
        }
      }
    }
  }
}`,
  comments: `
query FeedbackConversationComments($owner: String!, $name: String!, $number: Int!, $after: String) {
  repository(owner: $owner, name: $name) {
    pullRequest(number: $number) {
      comments(first: 100, after: $after) {
        totalCount
        pageInfo { hasNextPage endCursor }
        nodes {
          id databaseId body createdAt updatedAt url
          author { login __typename }
        }
      }
    }
  }
}`,
  reviewThreads: `
query FeedbackReviewThreads($owner: String!, $name: String!, $number: Int!, $after: String) {
  repository(owner: $owner, name: $name) {
    pullRequest(number: $number) {
      reviewThreads(first: 100, after: $after) {
        totalCount
        pageInfo { hasNextPage endCursor }
        nodes {
          id isResolved isOutdated isCollapsed path originalLine line diffSide
          comments(first: 100) {
            totalCount
            pageInfo { hasNextPage endCursor }
            nodes {
              id databaseId body createdAt updatedAt url
              author { login __typename }
            }
          }
        }
      }
    }
  }
}`,
};

const THREAD_COMMENTS_QUERY = `
query FeedbackThreadComments($thread: ID!, $after: String) {
  node(id: $thread) {
    ... on PullRequestReviewThread {
      comments(first: 100, after: $after) {
        totalCount
        pageInfo { hasNextPage endCursor }
        nodes {
          id databaseId body createdAt updatedAt url
          author { login __typename }
        }
      }
    }
  }
}`;

const LEDGER_CONTRACT = Object.freeze({
  schema: 1,
  implementation: 'Collection is deterministic extraction and validation; semantic interpretation belongs to the agent/human ledger.',
  evidence_binding: 'Every source_ref binds source_id, source sha256, repository, PR number, URL, role, and a literal anchor.',
  classification: 'Every source in unclassified must appear in findings.source_refs or non_findings.source_ref.',
  findings: 'One entry is one distinct finding. A primary category is counted once; secondary_tags never add counts.',
  duplicates: 'Replies and duplicate evidence are source refs on the original finding, never extra findings. Identical source_id+anchor links are invalid.',
  multi_finding: 'One source may support multiple findings only through distinct literal anchors.',
  owners: 'Owner basis must be explicit_squad_label, linked_issue, path_charter_inference, conflict, or unknown; inference never masquerades as observed ownership.',
  fixes: 'A resolved thread is not fix evidence. Use an explicit disposition and source/PR/repository-linked evidence.',
  opaque: 'Exact System.* serialization-shaped bodies are opaque-serialized and require separate incomplete-semantic reporting; they are never findings or non-findings.',
});

const SAMPLING_FRAME_SCHEMA = Object.freeze({
  kind: SAMPLING_FRAME_KIND,
  version: SAMPLING_FRAME_VERSION,
  evidence: [
    '{ repository, sha256, selector } for each bound capture',
  ],
  strata: [
    '{ id, repository, population_count: N_s, sampled_count, population_source_ids, sampled_source_ids }',
  ],
  validation: 'Evidence selectors/hashes bind exactly; population IDs partition all sources; sampled IDs belong to one stratum; sampled sources need explicit semantic classifications.',
  estimate: 'Source-level finding occurrences per category: sum_s N_s * (evidence/duplicate links from sampled sources in stratum s to distinct findings / sampled_count_s). Not a distinct-finding count.',
});

class ReflectionError extends Error {}

class CollectionError extends ReflectionError {
  constructor(message, evidence) {
    super(message);
    this.evidence = evidence;
  }
}

function requireValue(condition, message) {
  if (!condition) throw new ReflectionError(message);
}

function record(value) {
  return value !== null && typeof value === 'object' && !Array.isArray(value);
}

function canonical(value) {
  if (Array.isArray(value)) return `[${value.map(canonical).join(',')}]`;
  if (record(value)) {
    return `{${Object.keys(value).sort().map((key) => `${JSON.stringify(key)}:${canonical(value[key])}`).join(',')}}`;
  }
  return JSON.stringify(value);
}

function digest(value) {
  return crypto.createHash('sha256').update(canonical(value)).digest('hex');
}

function repositoryParts(repository) {
  requireValue(typeof repository === 'string' &&
    /^[A-Za-z0-9](?:[A-Za-z0-9-]{0,38})\/[A-Za-z0-9._-]+$/.test(repository), 'Invalid --repo; expected owner/name');
  const [owner, name] = repository.split('/');
  return { owner, name };
}

function exactText(value, label) {
  requireValue(typeof value === 'string' && value.length > 0 && !/[\0\r\n]/.test(value), label);
  return value;
}

function exactURL(value, label) {
  exactText(value, label);
  let url;
  try {
    url = new URL(value);
  } catch {
    throw new ReflectionError(label);
  }
  requireValue(url.protocol === 'https:' && url.hostname === 'github.com' && !url.username && !url.password &&
    url.search === '', label);
  return value;
}

function prURL(repository, number) {
  return `https://github.com/${repository}/pull/${number}`;
}

function safeFlagValue(args, index, flag) {
  const value = args[index + 1];
  requireValue(value !== undefined && !value.startsWith('--') && value.length > 0, `Missing value for ${flag}`);
  return value;
}

function optionsFrom(args, allowed, repeatable = new Set()) {
  const result = {};
  for (let index = 0; index < args.length; index += 1) {
    const token = args[index];
    requireValue(token.startsWith('--') && allowed.has(token), `Unknown argument ${JSON.stringify(token)}`);
    const value = safeFlagValue(args, index, token);
    index += 1;
    const key = token.slice(2);
    if (repeatable.has(token)) {
      result[key] ??= [];
      result[key].push(value);
    } else {
      requireValue(!Object.hasOwn(result, key), `Duplicate ${token}`);
      result[key] = value;
    }
  }
  return result;
}

function parseTimestamp(value, flag) {
  const match = typeof value === 'string' ?
    /^(\d{4})-(\d{2})-(\d{2})T(\d{2}):(\d{2}):(\d{2})(?:\.\d{1,3})?(Z|[+-](\d{2}):(\d{2}))$/.exec(value) : null;
  requireValue(match,
  `Invalid ${flag} timestamp; expected RFC 3339 with seconds`);
  const [, yearText, monthText, dayText, hourText, minuteText, secondText, zone, zoneHourText, zoneMinuteText] = match;
  const year = Number(yearText);
  const month = Number(monthText);
  const day = Number(dayText);
  const hour = Number(hourText);
  const minute = Number(minuteText);
  const second = Number(secondText);
  const zoneHour = zone === 'Z' ? 0 : Number(zoneHourText);
  const zoneMinute = zone === 'Z' ? 0 : Number(zoneMinuteText);
  const daysInMonth = new Date(Date.UTC(year, month, 0)).getUTCDate();
  requireValue(month >= 1 && month <= 12 && day >= 1 && day <= daysInMonth &&
    hour <= 23 && minute <= 59 && second <= 59 && zoneHour <= 14 && zoneMinute <= 59 &&
    (zoneHour < 14 || zoneMinute === 0), `Invalid ${flag} timestamp`);
  const milliseconds = Date.parse(value);
  requireValue(Number.isFinite(milliseconds), `Invalid ${flag} timestamp`);
  return milliseconds;
}

function parseCollect(args) {
  const options = optionsFrom(args, new Set([
    '--repo', '--from-tag', '--to-tag', '--milestone', '--since', '--until', '--output', '--expected-login',
    '--auth-mode',
  ]));
  requireValue(options.repo, 'collect requires --repo');
  if (Object.hasOwn(options, 'expected-login')) exactText(options['expected-login'], 'Invalid --expected-login');
  const authMode = options['auth-mode'] ?? 'user';
  requireValue(COLLECTION_AUTH_MODES.has(authMode), 'Invalid --auth-mode');
  requireValue(authMode === 'user' || !Object.hasOwn(options, 'expected-login'),
    '--expected-login cannot be used with the GitHub Actions installation-token mode');
  options.authMode = authMode;
  repositoryParts(options.repo);
  requireValue(options.output, 'collect requires --output');
  const tagFlags = Number(Object.hasOwn(options, 'from-tag')) + Number(Object.hasOwn(options, 'to-tag'));
  const milestoneFlags = Number(Object.hasOwn(options, 'milestone'));
  const windowFlags = Number(Object.hasOwn(options, 'since')) + Number(Object.hasOwn(options, 'until'));
  requireValue(tagFlags === 0 || tagFlags === 2, '--from-tag and --to-tag must be supplied together');
  requireValue((tagFlags === 2) + milestoneFlags + (windowFlags === 2) === 1,
    'collect requires exactly one selector family: tag pair, --milestone, or --since/--until');
  requireValue(windowFlags === 0 || windowFlags === 2, '--since and --until must be supplied together');
  if (tagFlags) {
    exactText(options['from-tag'], 'Invalid --from-tag');
    exactText(options['to-tag'], 'Invalid --to-tag');
    requireValue(options['from-tag'] !== options['to-tag'], '--from-tag and --to-tag must differ');
    return { ...options, selector: { kind: 'tag-range', from_tag: options['from-tag'], to_tag: options['to-tag'] } };
  }
  if (milestoneFlags) {
    exactText(options.milestone, 'Invalid --milestone');
    return { ...options, selector: { kind: 'milestone', title: options.milestone } };
  }
  const since = parseTimestamp(options.since, '--since');
  const until = parseTimestamp(options.until, '--until');
  requireValue(since < until, '--since must be earlier than --until');
  return { ...options, selector: { kind: 'window', since: options.since, until: options.until, half_open: '[since, until)' } };
}

function parseReport(args) {
  const options = optionsFrom(args, new Set(['--input', '--ledger', '--frame', '--output']), new Set(['--input']));
  requireValue(options.input?.length > 0, 'report requires --input');
  requireValue(options.ledger, 'report requires --ledger');
  requireValue(options.output, 'report requires --output');
  return options;
}

function jsonFile(filename, label) {
  let source;
  try {
    source = fs.readFileSync(filename, 'utf8');
  } catch (error) {
    throw new ReflectionError(`Cannot read ${label} ${JSON.stringify(filename)}: ${error.message}`);
  }
  try {
    return JSON.parse(source);
  } catch (error) {
    throw new ReflectionError(`Invalid JSON in ${label} ${JSON.stringify(filename)}: ${error.message}`);
  }
}

function writeAtomic(filename, text) {
  const absolute = path.resolve(filename);
  const directory = path.dirname(absolute);
  fs.mkdirSync(directory, { recursive: true });
  const temporary = path.join(directory, `.${path.basename(filename)}.${process.pid}.tmp`);
  fs.writeFileSync(temporary, text, { flag: 'wx' });
  fs.renameSync(temporary, absolute);
}

function addConnection(coverage, connection) {
  coverage.connections.push(connection);
}

function runGh(state, args, operation) {
  const executable = process.env.WAZA_GH_EXECUTABLE || 'gh';
  const invocation = process.env.WAZA_GH_SCRIPT ? [process.env.WAZA_GH_SCRIPT, ...args] : args;
  const result = spawnSync(executable, invocation, {
    encoding: 'utf8',
    shell: false,
    timeout: 120 * 1000,
    maxBuffer: 64 * 1024 * 1024,
    env: { ...process.env, GH_PROMPT_DISABLED: '1' },
  });
  addConnection(state.coverage, {
    kind: 'gh',
    operation,
    complete: result.status === 0 && !result.error,
    exit_status: result.status,
    output_bytes: Buffer.byteLength(result.stdout || ''),
    error_bytes: Buffer.byteLength(result.stderr || ''),
  });
  if (result.error) throw new CollectionError(`gh ${operation} could not execute: ${result.error.message}`, state.evidence);
  if (result.status !== 0) {
    const detail = String(result.stderr || result.stdout || '').trim().slice(0, 4000);
    throw new CollectionError(`gh ${operation} failed with exit ${result.status}${detail ? `: ${detail}` : ''}`, state.evidence);
  }
  return result.stdout;
}

function parseGhJson(state, args, operation) {
  const stdout = runGh(state, args, operation);
  try {
    return JSON.parse(stdout);
  } catch (error) {
    throw new CollectionError(`gh ${operation} returned invalid JSON: ${error.message}`, state.evidence);
  }
}

function runRestObject(state, endpoint, operation) {
  return parseGhJson(state, ['api', '--method', 'GET', endpoint], operation);
}

function runRestPages(state, endpoint, operation) {
  const separator = endpoint.includes('?') ? '&' : '?';
  const output = parseGhJson(state,
    ['api', '--method', 'GET', '--paginate', '--slurp', `${endpoint}${separator}per_page=${PAGE_SIZE}`],
    operation);
  requireValue(Array.isArray(output), `gh ${operation} did not return a slurped page array`);
  requireValue(output.every(Array.isArray), `gh ${operation} returned a non-array page`);
  const counts = output.map((page) => page.length);
  const invalidPage = counts.findIndex((count) => count > PAGE_SIZE);
  requireValue(invalidPage < 0, `gh ${operation} returned ${counts[invalidPage]} items on one page`);
  for (let index = 0; index < counts.length - 1; index += 1) {
    requireValue(counts[index] > 0, `gh ${operation} returned an empty intermediate page`);
    requireValue(counts[index] === PAGE_SIZE, `gh ${operation} returned a truncated intermediate page`);
  }
  addConnection(state.coverage, {
    kind: 'rest-pages',
    operation,
    endpoint,
    pages: output.length,
    counts,
    items: counts.reduce((sum, count) => sum + count, 0),
    complete: true,
  });
  return output.flat();
}

function runGraphql(state, query, variables, operation) {
  const args = ['api', 'graphql', '-f', `query=${query}`];
  for (const [key, value] of Object.entries(variables)) {
    if (value === null || value === undefined) continue;
    args.push(key === 'number' ? '-F' : '-f', `${key}=${value}`);
  }
  const body = parseGhJson(state, args, operation);
  requireValue(record(body), `GraphQL ${operation} returned a non-object`);
  if (Array.isArray(body.errors) && body.errors.length > 0) {
    const messages = body.errors.map((error) => error?.message || JSON.stringify(error)).join('; ');
    throw new CollectionError(`GraphQL ${operation} errors despite HTTP success: ${messages}`, state.evidence);
  }
  requireValue(!Object.hasOwn(body, 'errors'), `GraphQL ${operation} returned an invalid errors field`);
  requireValue(record(body.data), `GraphQL ${operation} lacks data`);
  return body.data;
}

function graphRepository(data, operation) {
  requireValue(record(data.repository), `GraphQL ${operation} lacks repository`);
  requireValue(record(data.repository.pullRequest), `GraphQL ${operation} lacks pull request`);
  return data.repository.pullRequest;
}

function graphVariables(repository, number, after = null) {
  const { owner, name } = repositoryParts(repository);
  return { owner, name, number, ...(after === null ? {} : { after }) };
}

function validatePageInfo(connection, label) {
  requireValue(record(connection), `${label} is missing`);
  requireValue(record(connection.pageInfo), `${label} pageInfo is missing`);
  requireValue(typeof connection.pageInfo.hasNextPage === 'boolean', `${label} pageInfo lacks hasNextPage`);
  requireValue(Array.isArray(connection.nodes), `${label} nodes are missing`);
  if (connection.pageInfo.hasNextPage) {
    requireValue(typeof connection.pageInfo.endCursor === 'string' &&
      connection.pageInfo.endCursor.length > 0, `${label} hasNextPage without endCursor`);
  }
}

function paginateGraphConnection(state, { repository, number, name, select, operation }) {
  const items = [];
  const counts = [];
  let expectedTotal;
  let cursor = null;
  const seenCursors = new Set();
  for (let page = 0; page < MAX_GRAPHQL_PAGES; page += 1) {
    const data = runGraphql(state, CONNECTION_QUERIES[name], graphVariables(repository, number, cursor),
      `${operation}:page:${page + 1}`);
    const connection = select(graphRepository(data, operation));
    validatePageInfo(connection, operation);
    requireValue(Number.isSafeInteger(connection.totalCount) && connection.totalCount >= 0,
      `${operation} totalCount is missing or invalid`);
    if (expectedTotal === undefined) expectedTotal = connection.totalCount;
    requireValue(connection.totalCount === expectedTotal, `${operation} totalCount changed during pagination`);
    requireValue(connection.nodes.length <= PAGE_SIZE, `${operation} exceeded page size`);
    if (connection.pageInfo.hasNextPage) {
      requireValue(connection.nodes.length === PAGE_SIZE, `${operation} has a short/truncated page`);
    }
    items.push(...connection.nodes);
    counts.push(connection.nodes.length);
    if (!connection.pageInfo.hasNextPage) break;
    requireValue(!seenCursors.has(connection.pageInfo.endCursor), `${operation} repeated a pagination cursor`);
    seenCursors.add(connection.pageInfo.endCursor);
    cursor = connection.pageInfo.endCursor;
    if (items.length >= expectedTotal) throw new CollectionError(
      `${operation} declared another page after reaching totalCount`,
      state.evidence);
  }
  if (items.length !== expectedTotal) throw new CollectionError(
    `${operation} page/count mismatch: collected ${items.length}, expected ${expectedTotal}`,
    state.evidence);
  addConnection(state.coverage, {
    kind: 'graphql-pages',
    operation,
    pages: counts.length,
    counts,
    items: items.length,
    expected: expectedTotal,
    complete: true,
  });
  return items;
}

function author(value, label) {
  requireValue(record(value) && typeof value.login === 'string' && value.login.length > 0 &&
    typeof value.__typename === 'string' && value.__typename.length > 0, `${label} author is null or incomplete`);
  return { login: value.login, type: value.__typename };
}

function nativeId(node, label) {
  requireValue(record(node) && typeof node.id === 'string' && node.id.length > 0, `${label} immutable node id is missing`);
  return node.id;
}

function githubTime(value, label, allowNull = false) {
  if (allowNull && value === null) return null;
  requireValue(typeof value === 'string' && Number.isFinite(Date.parse(value)), `${label} is missing or invalid`);
  return value;
}

function makeSource(repository, number, kind, node, extra) {
  const id = `github:${repository}:pr:${number}:${kind}:${nativeId(node, kind)}`;
  requireValue(SOURCE_ID.test(id), `Generated source id is invalid for ${kind}`);
  const text = typeof node.body === 'string' ? node.body : (() => {
    throw new ReflectionError(`${kind} body is missing`);
  })();
  const source = {
    id,
    kind,
    repository,
    pr_number: number,
    url: exactURL(node.url, `${kind} URL`),
    author: author(node.author, kind),
    created_at: githubTime(node.createdAt || node.submittedAt, `${kind} created/submitted time`),
    updated_at: githubTime(node.updatedAt || node.submittedAt || node.createdAt, `${kind} updated time`),
    text,
    semantic_status: isOpaqueSerializedBody(text) ? 'opaque-serialized' : 'unclassified',
    metadata: extra,
    raw: {
      github_node_id: node.id,
      database_id: Number.isSafeInteger(node.databaseId) && node.databaseId > 0 ? node.databaseId : null,
    },
  };
  source.sha256 = digest(source);
  return source;
}

function isOpaqueSerializedBody(value) {
  if (typeof value !== 'string') return false;
  const match = OPAQUE_SERIALIZED_BODY.exec(value);
  return match !== null && match[0] === value;
}

function threadComments(state, repository, number, thread) {
  requireValue(record(thread.comments), `Review thread ${thread.id} comments are missing`);
  validatePageInfo(thread.comments, `Review thread ${thread.id} comments`);
  const comments = [...thread.comments.nodes];
  let expectedTotal = thread.comments.totalCount;
  requireValue(Number.isSafeInteger(expectedTotal) && expectedTotal >= 0 &&
    comments.length <= PAGE_SIZE, `Review thread ${thread.id} comment count is invalid`);
  const counts = [comments.length];
  let cursor = thread.comments.pageInfo.hasNextPage ? thread.comments.pageInfo.endCursor : null;
  const seen = new Set();
  let continuedPages = 0;
  while (cursor !== null) {
    continuedPages += 1;
    requireValue(continuedPages < MAX_GRAPHQL_PAGES, `Review thread ${thread.id} comment pagination exceeded the cap`);
    requireValue(!seen.has(cursor), `Review thread ${thread.id} repeated a comment cursor`);
    seen.add(cursor);
    requireValue(comments.length < expectedTotal, `Review thread ${thread.id} has another page after totalCount`);
    const data = runGraphql(state, THREAD_COMMENTS_QUERY, { thread: thread.id, after: cursor },
      `PR ${number} review thread ${thread.id} comments:page:${counts.length + 1}`);
    const connection = data.node?.comments;
    validatePageInfo(connection, `Review thread ${thread.id} comments`);
    requireValue(connection.totalCount === expectedTotal, `Review thread ${thread.id} comment total changed`);
    requireValue(connection.nodes.length <= PAGE_SIZE, `Review thread ${thread.id} comment page is oversized`);
    if (connection.pageInfo.hasNextPage) {
      requireValue(connection.nodes.length === PAGE_SIZE, `Review thread ${thread.id} comment page is truncated`);
    }
    comments.push(...connection.nodes);
    counts.push(connection.nodes.length);
    cursor = connection.pageInfo.hasNextPage ? connection.pageInfo.endCursor : null;
  }
  requireValue(comments.length === expectedTotal,
    `Review thread ${thread.id} comment page/count mismatch: ${comments.length} != ${expectedTotal}`);
  addConnection(state.coverage, {
    kind: 'graphql-nested-pages',
    operation: `PR ${number} review thread ${thread.id} comments`,
    pages: counts.length,
    counts,
    items: comments.length,
    expected: expectedTotal,
    complete: true,
  });
  return comments;
}

function collectPR(state, repository, number) {
  const variables = graphVariables(repository, number);
  const data = runGraphql(state, PR_QUERY, variables, `PR ${number} details`);
  const details = graphRepository(data, `PR ${number} details`);
  requireValue(details.number === number, `PR ${number} detail number mismatch`);
  requireValue(details.baseRepository?.nameWithOwner === repository, `PR ${number} base repository mismatch`);
  // A deleted fork leaves headRepository null; the base repository retains the immutable SHAs used here.
  requireValue(details.state === 'MERGED', `PR ${number} is not a merged PR`);
  requireValue(details.mergedAt !== null && details.mergeCommit?.oid && SHA40.test(details.mergeCommit.oid),
    `PR ${number} merged identity is incomplete`);
  requireValue(SHA40.test(details.headRefOid || '') && SHA40.test(details.baseRefOid || ''),
    `PR ${number} head/base SHA is incomplete`);
  exactURL(details.url, `PR ${number} URL`);
  requireValue(details.url === prURL(repository, number), `PR ${number} URL is not canonical`);
  author(details.author, `PR ${number}`);
  githubTime(details.mergedAt, `PR ${number} mergedAt`);

  const labels = paginateGraphConnection(state, {
    repository, number, name: 'labels', operation: `PR ${number} labels`,
    select: (pull) => pull.labels,
  });
  const files = paginateGraphConnection(state, {
    repository, number, name: 'files', operation: `PR ${number} files`,
    select: (pull) => pull.files,
  });
  const commits = paginateGraphConnection(state, {
    repository, number, name: 'commits', operation: `PR ${number} commits`,
    select: (pull) => pull.commits,
  });
  const reviews = paginateGraphConnection(state, {
    repository, number, name: 'reviews', operation: `PR ${number} reviews`,
    select: (pull) => pull.reviews,
  });
  const comments = paginateGraphConnection(state, {
    repository, number, name: 'comments', operation: `PR ${number} comments`,
    select: (pull) => pull.comments,
  });
  const threads = paginateGraphConnection(state, {
    repository, number, name: 'reviewThreads', operation: `PR ${number} review threads`,
    select: (pull) => pull.reviewThreads,
  });

  for (const label of labels) {
    requireValue(record(label) && typeof label.name === 'string' && label.name.length > 0,
      `PR ${number} label is incomplete`);
  }
  requireValue(new Set(labels.map((label) => label.name)).size === labels.length,
    `PR ${number} label inventory contains duplicate names`);
  for (const file of files) requireValue(record(file) && typeof file.path === 'string' && file.path.length > 0,
    `PR ${number} changed path is incomplete`);
  for (const entry of commits) {
    requireValue(record(entry?.commit) && SHA40.test(entry.commit.oid || '') &&
      typeof entry.commit.messageHeadline === 'string' && exactURL(entry.commit.url, 'Commit URL'),
    `PR ${number} commit is incomplete`);
  }

  const sources = [];
  for (const review of reviews) {
    sources.push(makeSource(repository, number, 'review', review, {
      state: exactText(review.state, `PR ${number} review state`),
    }));
  }
  for (const comment of comments) {
    sources.push(makeSource(repository, number, 'conversation_comment', comment, {}));
  }
  const seenThreads = new Set();
  for (const thread of threads) {
    nativeId(thread, `PR ${number} review thread`);
    requireValue(!seenThreads.has(thread.id), `PR ${number} repeats review thread ${thread.id}`);
    seenThreads.add(thread.id);
    requireValue(typeof thread.isResolved === 'boolean' && typeof thread.isOutdated === 'boolean' &&
      typeof thread.path === 'string' && thread.path.length > 0,
    `PR ${number} review thread ${thread.id} is incomplete`);
    for (const comment of threadComments(state, repository, number, thread)) {
      sources.push(makeSource(repository, number, 'review_thread_comment', comment, {
        thread_id: thread.id,
        resolved: thread.isResolved,
        outdated: thread.isOutdated,
        path: thread.path,
        line: Number.isSafeInteger(thread.line) && thread.line > 0 ? thread.line : null,
        original_line: Number.isSafeInteger(thread.originalLine) && thread.originalLine > 0 ? thread.originalLine : null,
        diff_side: typeof thread.diffSide === 'string' ? thread.diffSide : null,
      }));
    }
  }

  const sourceIDs = sources.map((source) => source.id).sort();
  const pr = {
    repository,
    number,
    url: details.url,
    title: typeof details.title === 'string' ? details.title : '',
    merged_at: details.mergedAt,
    created_at: githubTime(details.createdAt, `PR ${number} createdAt`),
    merge_sha: details.mergeCommit.oid,
    head_sha: details.headRefOid,
    base_sha: details.baseRefOid,
    author: author(details.author, `PR ${number}`),
    labels: labels.map((label) => label.name).sort(),
    milestone: details.milestone === null ? null : {
      number: details.milestone.number,
      title: details.milestone.title,
      url: exactURL(details.milestone.url, `PR ${number} milestone URL`),
    },
    changed_paths: [...new Set(files.map((file) => file.path))].sort(),
    commits: commits.map((entry) => ({
      sha: entry.commit.oid,
      message: entry.commit.messageHeadline,
      committed_at: githubTime(entry.commit.committedDate, `PR ${number} commit time`),
      url: entry.commit.url,
    })).sort((a, b) => a.sha.localeCompare(b.sha)),
    source_ids: sourceIDs,
    no_feedback: sourceIDs.length === 0,
  };
  const uniquePaths = new Set(files.map((file) => file.path));
  requireValue(uniquePaths.size === files.length, `PR ${number} changed-path page contains duplicates`);
  const uniqueCommits = new Set(commits.map((entry) => entry.commit.oid));
  requireValue(uniqueCommits.size === commits.length, `PR ${number} commit connection contains duplicates`);
  requireValue(new Set(sources.map((source) => source.id)).size === sources.length,
    `PR ${number} source IDs collide`);
  return { pr, sources };
}

function createEvidence(repository, selector, expectedAccount, authenticationMode) {
  return {
    kind: EVIDENCE_KIND,
    schema: SCHEMA,
    captured_at: new Date().toISOString(),
    repository,
    selector,
    coverage: {
      complete: false,
      api: {
        complete: false,
        prs: 0,
        feedback_sources: 0,
        no_feedback_prs: 0,
      },
      semantic: {
        complete: false,
        classified_sources: 0,
        unclassified_sources: 0,
        opaque_serialized_sources: 0,
      },
      authentication_mode: authenticationMode,
      expected_account: expectedAccount ?? null,
      authenticated_account: null,
      connections: [],
      errors: [],
      truncation: [],
      unresolved_mappings: [],
      counts: { prs: 0, feedback_sources: 0, no_feedback_prs: 0 },
    },
    prs: [],
    sources: [],
    unclassified: [],
    opaque_serialized: [],
    ledger_contract: LEDGER_CONTRACT,
  };
}

function opaqueSerializedEntry(source) {
  return {
    status: 'opaque-serialized',
    source_id: source.id,
    source_sha256: source.sha256,
    kind: source.kind,
    repository: source.repository,
    pr_number: source.pr_number,
    pr_url: prURL(source.repository, source.pr_number),
    source_url: source.url,
    author: source.author,
    created_at: source.created_at,
    updated_at: source.updated_at,
    text: source.text,
    metadata: source.metadata,
    raw: source.raw,
  };
}

function evidenceCoverage(evidence) {
  const opaque = evidence.sources.filter((source) =>
    source.semantic_status === 'opaque-serialized');
  const counts = {
    prs: evidence.prs.length,
    feedback_sources: evidence.sources.length,
    no_feedback_prs: evidence.prs.filter((pr) => pr.source_ids.length === 0).length,
  };
  return {
    opaque: opaque.map(opaqueSerializedEntry),
    counts,
    api: {
      complete: evidence.coverage.errors.length === 0 &&
        evidence.coverage.truncation.length === 0 &&
        evidence.coverage.unresolved_mappings.length === 0 &&
        evidence.coverage.connections.every((connection) => connection.complete === true),
      ...counts,
    },
    semantic: {
      complete: evidence.sources.length === 0,
      classified_sources: 0,
      unclassified_sources: evidence.sources.length,
      opaque_serialized_sources: opaque.length,
    },
  };
}

function finishEvidence(evidence) {
  evidence.prs.sort((a, b) => a.repository.localeCompare(b.repository) || a.number - b.number);
  evidence.sources.sort((a, b) => a.id.localeCompare(b.id));
  evidence.unclassified = evidence.sources.map((source) => source.id);
  const derived = evidenceCoverage(evidence);
  evidence.opaque_serialized = derived.opaque;
  evidence.coverage.counts = derived.counts;
  evidence.coverage.api = derived.api;
  evidence.coverage.semantic = derived.semantic;
  evidence.coverage.complete = derived.api.complete;
  const body = { ...evidence };
  delete body.integrity;
  evidence.integrity = { sha256: digest(body), algorithm: 'sha256-canonical-json-v1' };
  return evidence;
}

function resolveTag(state, repository, tag) {
  let ref = runRestObject(state,
    `repos/${repository}/git/ref/tags/${encodeURIComponent(tag)}`,
    `resolve tag ${tag}`);
  const traversed = new Set();
  for (let depth = 0; depth < 20; depth += 1) {
    requireValue((record(ref) && ref.ref === `refs/tags/${tag}`) || record(ref?.object),
      `Tag ${tag} ref is incomplete`);
    requireValue(record(ref.object), `Tag ${tag} object is missing`);
    const { sha, type } = ref.object;
    requireValue(SHA40.test(sha || ''), `Tag ${tag} object SHA is invalid`);
    requireValue(!traversed.has(sha), `Tag ${tag} has a cyclic annotated-tag chain`);
    traversed.add(sha);
    if (type === 'commit') return sha;
    requireValue(type === 'tag', `Tag ${tag} resolves to unsupported object type ${JSON.stringify(type)}`);
    ref = runRestObject(state, `repos/${repository}/git/tags/${sha}`, `dereference tag ${tag}`);
    // Nested annotated tags carry their own embedded names; only the outermost must match the ref.
    requireValue(record(ref) && ref.object?.sha && (depth > 0 || ref.tag === tag),
      `Annotated tag ${tag} metadata is inconsistent`);
  }
  throw new CollectionError(`Tag ${tag} exceeded annotated-tag dereference limit`, state.evidence);
}

function verifyAccount(state) {
  const authenticationMode = state.evidence.coverage.authentication_mode;
  if (authenticationMode === 'github-actions-installation') {
    requireValue(process.env.GITHUB_ACTIONS === 'true' &&
      typeof process.env.GH_TOKEN === 'string' && process.env.GH_TOKEN.length > 0,
    'GitHub Actions installation-token mode requires GITHUB_ACTIONS and GH_TOKEN');
    return;
  }
  const output = runGh(state, ['api', '--method', 'GET', 'user', '--jq', '.login'], 'verify authenticated account').trim();
  exactText(output, 'Authenticated account response is invalid');
  const expected = state.evidence.coverage.expected_account;
  requireValue(expected === null || output === expected,
    `Authenticated gh account is ${JSON.stringify(output)}; expected ${expected}. No account switching was attempted.`);
  state.evidence.coverage.authenticated_account = output;
}

function compareStableTags(left, right) {
  const leftParts = /^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$/.exec(left);
  const rightParts = /^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$/.exec(right);
  if (!leftParts || !rightParts) throw new Error('stable tags must use vX.Y.Z');
  for (let index = 1; index <= 3; index += 1) {
    const leftValue = BigInt(leftParts[index]);
    const rightValue = BigInt(rightParts[index]);
    if (leftValue !== rightValue) return leftValue < rightValue ? -1 : 1;
  }
  return 0;
}

function precedingSuccessfulReleaseTag(toTag, stableTags, successfulReleaseTags) {
  const successful = new Set(successfulReleaseTags);
  return stableTags
    .filter((tag) => successful.has(tag) && compareStableTags(tag, toTag) < 0)
    .sort(compareStableTags)
    .at(-1) || '';
}

function selectTagRange(state, repository, selector) {
  const from = resolveTag(state, repository, selector.from_tag);
  const to = resolveTag(state, repository, selector.to_tag);
  selector.from_sha = from;
  selector.to_sha = to;
  const endpoint = `repos/${repository}/compare/${from}...${to}`;
  const pages = parseGhJson(state,
    ['api', '--method', 'GET', '--paginate', '--slurp', `${endpoint}?per_page=${PAGE_SIZE}`],
    'tag range compare');
  requireValue(Array.isArray(pages) && pages.length > 0 && pages.every(record),
    'Tag range compare did not return slurped object pages');
  let total;
  let status;
  const commits = [];
  for (const [index, page] of pages.entries()) {
    requireValue(Array.isArray(page.commits), `Tag range compare page ${index + 1} lacks commits`);
    requireValue(Number.isSafeInteger(page.total_commits) && page.total_commits >= 0,
      `Tag range compare page ${index + 1} lacks total_commits`);
    if (total === undefined) total = page.total_commits;
    if (status === undefined) status = page.status;
    requireValue(page.total_commits === total && page.status === status,
      'Tag range compare metadata changed during pagination');
    requireValue(page.commits.length <= PAGE_SIZE, 'Tag range compare returned an oversized page');
    if (index < pages.length - 1) requireValue(page.commits.length === PAGE_SIZE,
      'Tag range compare returned a truncated intermediate page');
    commits.push(...page.commits);
  }
  requireValue(commits.length === total,
    `Tag range compare page/count mismatch: collected ${commits.length}, expected ${total}`);
  const uniqueCommits = new Set(commits.map((commit) => commit?.sha)).size;
  requireValue(uniqueCommits === total,
    `Tag range compare identity mismatch: ${uniqueCommits} unique commits, expected ${total}`);
  requireValue(status === 'ahead' || status === 'identical',
    `Tag range is not a reachable upper-minus-lower range (status ${JSON.stringify(status)})`);
  addConnection(state.coverage, {
    kind: 'compare-pages',
    operation: 'tag range compare',
    pages: pages.length,
    counts: pages.map((page) => page.commits.length),
    items: commits.length,
    expected: total,
    complete: true,
  });
  const selected = new Map();
  const unmatchedMerges = [];
  for (const commit of commits) {
    requireValue(record(commit) && SHA40.test(commit.sha || '') && Array.isArray(commit.parents),
      'Tag range compare commit is incomplete');
    const pagesForCommit = runRestPages(
      state,
      `repos/${repository}/commits/${commit.sha}/pulls`,
      `associate commit ${commit.sha} with PR`);
    const exact = [];
    const mergedCandidates = [];
    for (const pr of pagesForCommit) {
      requireValue(record(pr) && Number.isSafeInteger(pr.number) && pr.number > 0 &&
        (pr.merged_at === null || typeof pr.merged_at === 'string'),
      `Commit ${commit.sha} association is incomplete`);
      // The association endpoint can also return open or unmerged PRs; only merged candidates can match.
      if (pr.merged_at === null) continue;
      requireValue(SHA40.test(pr.merge_commit_sha || ''),
        `Commit ${commit.sha} merged PR #${pr.number} lacks a merge commit SHA`);
      mergedCandidates.push(pr.number);
      if (pr.merge_commit_sha === commit.sha) exact.push(pr);
    }
    if (exact.length > 1) {
      const candidates = [...new Set(exact.map((pr) => pr.number))].sort((a, b) => a - b);
      state.evidence.coverage.unresolved_mappings.push({
        commit_sha: commit.sha,
        reason: 'ambiguous associated merged PRs',
        pr_numbers: candidates,
      });
    } else if (exact.length === 1) {
      selected.set(exact[0].number, exact[0]);
    } else if (commit.parents.length > 1) {
      unmatchedMerges.push({ sha: commit.sha, candidates: mergedCandidates });
    }
  }
  // A merge made inside a feature branch is associated with its PR, whose merge_commit_sha is the
  // final PR merge. It is accounted for only when that final merge is itself in the range.
  for (const merge of unmatchedMerges) {
    if (merge.candidates.some((number) => selected.has(number))) continue;
    state.evidence.coverage.unresolved_mappings.push({
      commit_sha: merge.sha,
      reason: 'merge commit has no exact associated merged PR',
      pr_numbers: [...new Set(merge.candidates)].sort((a, b) => a - b),
    });
  }
  return [...selected.keys()].sort((a, b) => a - b);
}

function selectMilestone(state, repository, selector) {
  const milestones = runRestPages(state, `repos/${repository}/milestones?state=all`, 'list milestones');
  const matches = milestones.filter((milestone) => milestone?.title === selector.title);
  requireValue(matches.length === 1,
    `Milestone ${JSON.stringify(selector.title)} resolved to ${matches.length} exact matches`);
  const milestone = matches[0];
  requireValue(Number.isSafeInteger(milestone.number) && milestone.number > 0,
    'Selected milestone number is missing');
  selector.number = milestone.number;
  const issues = runRestPages(
    state,
    `repos/${repository}/issues?state=closed&milestone=${milestone.number}`,
    `list issues for milestone ${selector.title}`);
  requireValue(Number.isSafeInteger(milestone.closed_issues) && issues.length === milestone.closed_issues,
    `Milestone issue inventory count mismatch: collected ${issues.length}, expected ${milestone.closed_issues}`);
  requireValue(new Set(issues.map((issue) => issue?.number)).size === issues.length,
    'Milestone issue inventory contains duplicate identities');
  const numbers = [];
  for (const issue of issues) {
    requireValue(record(issue) && Number.isSafeInteger(issue.number) && issue.number > 0,
      'Milestone issue inventory is incomplete');
    if (!record(issue.pull_request)) continue;
    const pr = runRestObject(state, `repos/${repository}/pulls/${issue.number}`,
      `verify milestone PR ${issue.number}`);
    requireValue(record(pr) && pr.number === issue.number && pr.base?.repo?.full_name === repository,
      `Milestone PR ${issue.number} identity is incomplete`);
    requireValue(pr.milestone?.number === milestone.number && pr.milestone?.title === selector.title,
      `Milestone PR ${issue.number} no longer belongs to the exact milestone`);
    if (pr.merged_at !== null) numbers.push(pr.number);
  }
  return [...new Set(numbers)].sort((a, b) => a - b);
}

function searchSecond(value, round) {
  const milliseconds = parseTimestamp(value, 'window bound');
  return new Date(round(milliseconds / 1000) * 1000).toISOString().replace('.000Z', 'Z');
}

function searchWindow(state, repository, selector) {
  // Repeated merged: qualifiers do not intersect in GitHub search, so use one inclusive range at
  // whole-second precision that covers [since, until); exact half-open filtering happens below.
  const query = `repo:${repository} is:pr is:merged merged:${searchSecond(selector.since, Math.floor)}..` +
    `${searchSecond(selector.until, Math.ceil)}`;
  const output = parseGhJson(state,
    ['api', '--method', 'GET', '--paginate', '--slurp',
      `search/issues?per_page=${PAGE_SIZE}&q=${encodeURIComponent(query)}`],
    'window search PR inventory');
  requireValue(Array.isArray(output) && output.length > 0 && output.every(record),
    'Window search did not return slurped object pages');
  let total;
  const items = [];
  for (const [index, page] of output.entries()) {
    requireValue(page.incomplete_results === false, 'Window search reported incomplete_results');
    requireValue(Number.isSafeInteger(page.total_count) && Array.isArray(page.items),
      'Window search result is incomplete');
    if (total === undefined) total = page.total_count;
    requireValue(page.total_count === total, 'Window search total_count changed during pagination');
    requireValue(page.items.length <= PAGE_SIZE, 'Window search returned an oversized page');
    if (index < output.length - 1) requireValue(page.items.length === PAGE_SIZE,
      'Window search returned a truncated intermediate page');
    items.push(...page.items);
  }
  requireValue(total <= 1000, `Window search exceeded the 1000-result cap (${total})`);
  requireValue(items.length === total,
    `Window search page/count mismatch: collected ${items.length}, expected ${total}`);
  const uniqueNumbers = new Set(items.map((item) => item?.number));
  requireValue(uniqueNumbers.size === total,
    `Window search returned duplicate PR identities: ${uniqueNumbers.size} unique of ${total}`);
  addConnection(state.coverage, {
    kind: 'search-pages',
    operation: 'window search PR inventory',
    pages: output.length,
    counts: output.map((page) => page.items.length),
    items: items.length,
    expected: total,
    search_incomplete_results: false,
    complete: true,
  });
  const since = parseTimestamp(selector.since, '--since');
  const until = parseTimestamp(selector.until, '--until');
  const selected = [];
  for (const item of items) {
    requireValue(record(item?.pull_request) && Number.isSafeInteger(item.number) && item.number > 0 &&
      typeof item.html_url === 'string',
    'Window search PR inventory item is incomplete');
    requireValue(item.html_url === prURL(repository, item.number),
      `Window search returned an item outside exact repository ${repository}`);
    const pr = runRestObject(state, `repos/${repository}/pulls/${item.number}`,
      `verify window PR ${item.number}`);
    requireValue(record(pr) && pr.number === item.number && pr.base?.repo?.full_name === repository &&
      typeof pr.merged_at === 'string',
    `Window PR ${item.number} merged identity is incomplete`);
    const merged = Date.parse(pr.merged_at);
    requireValue(Number.isFinite(merged), `Window PR ${item.number} merged_at is invalid`);
    if (merged >= since && merged < until) selected.push(item.number);
  }
  return [...new Set(selected)].sort((a, b) => a - b);
}

function validateCompleteEvidence(evidence) {
  requireValue(record(evidence) && evidence.kind === EVIDENCE_KIND && evidence.schema === SCHEMA,
    `Evidence is not ${EVIDENCE_KIND} schema ${SCHEMA}`);
  repositoryParts(evidence.repository);
  githubTime(evidence.captured_at, 'Evidence captured_at');
  requireValue(record(evidence.selector), 'Evidence selector is missing');
  switch (evidence.selector.kind) {
    case 'tag-range':
      exactText(evidence.selector.from_tag, 'Evidence from_tag is invalid');
      exactText(evidence.selector.to_tag, 'Evidence to_tag is invalid');
      requireValue(SHA40.test(evidence.selector.from_sha || '') &&
        SHA40.test(evidence.selector.to_sha || ''),
      'Evidence tag selector lacks immutable endpoint SHAs');
      break;
    case 'milestone':
      exactText(evidence.selector.title, 'Evidence milestone title is invalid');
      requireValue(Number.isSafeInteger(evidence.selector.number) && evidence.selector.number > 0,
        'Evidence milestone number is invalid');
      break;
    case 'window':
      requireValue(parseTimestamp(evidence.selector.since, 'evidence since') <
        parseTimestamp(evidence.selector.until, 'evidence until') &&
        evidence.selector.half_open === '[since, until)',
      'Evidence window selector is invalid');
      break;
    default:
      throw new ReflectionError('Evidence selector kind is invalid');
  }
  requireValue(record(evidence.ledger_contract) && evidence.ledger_contract.schema === SCHEMA,
    'Evidence ledger contract is missing or invalid');
  requireValue(record(evidence.coverage) && evidence.coverage.complete === true,
    'Evidence collection is incomplete; report cannot continue');
  requireValue(Array.isArray(evidence.coverage.connections) &&
    evidence.coverage.connections.every((connection) => record(connection) && connection.complete === true),
  'Evidence coverage connection manifest is incomplete');
  const authenticationMode = evidence.coverage.authentication_mode ?? 'user';
  requireValue(COLLECTION_AUTH_MODES.has(authenticationMode), 'Evidence authentication mode is invalid');
  if (authenticationMode === 'user') {
    requireValue(typeof evidence.coverage.authenticated_account === 'string' &&
      evidence.coverage.authenticated_account.length > 0,
    'Evidence does not record the authenticated account');
    requireValue(evidence.coverage.expected_account === null ||
      evidence.coverage.authenticated_account === evidence.coverage.expected_account,
    'Evidence was collected by an account other than its recorded --expected-login');
  } else {
    requireValue(evidence.coverage.expected_account === null &&
      evidence.coverage.authenticated_account === null,
    'Installation-token evidence must not claim a user account');
  }
  requireValue(Array.isArray(evidence.coverage.errors) && evidence.coverage.errors.length === 0,
    'Evidence contains collection errors');
  requireValue(Array.isArray(evidence.coverage.truncation) && evidence.coverage.truncation.length === 0,
    'Evidence contains truncation gaps');
  requireValue(Array.isArray(evidence.coverage.unresolved_mappings) &&
    evidence.coverage.unresolved_mappings.length === 0,
  'Evidence contains unresolved or ambiguous commit mappings');
  const body = { ...evidence };
  delete body.integrity;
  requireValue(record(evidence.integrity) && evidence.integrity.algorithm === 'sha256-canonical-json-v1' &&
    evidence.integrity.sha256 === digest(body),
  'Evidence integrity hash mismatch');
  requireValue(Array.isArray(evidence.prs) && Array.isArray(evidence.sources) &&
    Array.isArray(evidence.unclassified), 'Evidence PR/source inventories are missing');
  const prIDs = new Set();
  const sourceByID = new Map();
  for (const pr of evidence.prs) {
    requireValue(record(pr) && pr.repository === evidence.repository &&
      Number.isSafeInteger(pr.number) && pr.number > 0 && pr.url === prURL(pr.repository, pr.number),
    'Evidence PR identity is invalid');
    const id = `${pr.repository}#${pr.number}`;
    requireValue(!prIDs.has(id), `Evidence repeats PR ${id}`);
    prIDs.add(id);
    requireValue(Array.isArray(pr.source_ids), `Evidence PR ${id} lacks source inventory`);
    requireValue(Array.isArray(pr.changed_paths) && pr.changed_paths.every((file) =>
      typeof file === 'string' && file.length > 0) &&
      Array.isArray(pr.commits) && Array.isArray(pr.labels),
    `Evidence PR ${id} lacks complete path/commit/label inventories`);
    requireValue(SHA40.test(pr.merge_sha || '') && SHA40.test(pr.head_sha || '') &&
      SHA40.test(pr.base_sha || '') && githubTime(pr.merged_at, `${id} merged_at`),
    `Evidence PR ${id} lacks immutable merge/head/base identity`);
    requireValue(new Set(pr.source_ids).size === pr.source_ids.length, `Evidence PR ${id} repeats source IDs`);
    requireValue(pr.no_feedback === (pr.source_ids.length === 0),
      `Evidence PR ${id} no-feedback marker disagrees with sources`);
  }
  for (const source of evidence.sources) {
    requireValue(record(source) && typeof source.id === 'string' && SOURCE_ID.test(source.id),
      'Evidence source id is invalid');
    requireValue(!sourceByID.has(source.id), `Evidence repeats source ${source.id}`);
    requireValue(source.repository === evidence.repository && prIDs.has(`${source.repository}#${source.pr_number}`),
      `Evidence source ${source.id} has no exact PR`);
    requireValue(source.url === exactURL(source.url, `Evidence source ${source.id} URL`),
      `Evidence source ${source.id} URL is invalid`);
    requireValue(record(source.author) && typeof source.text === 'string' && record(source.metadata) &&
      record(source.raw), `Evidence source ${source.id} is incomplete`);
    requireValue(typeof source.raw.github_node_id === 'string' && source.raw.github_node_id.length > 0 &&
      (source.raw.database_id === null || Number.isSafeInteger(source.raw.database_id)),
    `Evidence source ${source.id} raw identity is incomplete`);
    const expectedSemanticStatus = isOpaqueSerializedBody(source.text) ?
      'opaque-serialized' : 'unclassified';
    requireValue(source.semantic_status === expectedSemanticStatus,
      `Evidence source ${source.id} semantic status mismatch`);
    githubTime(source.created_at, `Evidence source ${source.id} created_at`);
    githubTime(source.updated_at, `Evidence source ${source.id} updated_at`);
    const unhashed = { ...source };
    delete unhashed.sha256;
    requireValue(source.sha256 === digest(unhashed), `Evidence source ${source.id} hash mismatch`);
    sourceByID.set(source.id, source);
  }
  const sortedSourceIDs = evidence.sources.map((source) => source.id).sort((a, b) => a.localeCompare(b));
  requireValue(evidence.unclassified.length === evidence.sources.length &&
    evidence.unclassified.every((id, index) => id === sortedSourceIDs[index]),
  'Evidence unclassified inventory is incomplete or unordered');
  for (const pr of evidence.prs) {
    const actual = evidence.sources.filter((source) => source.pr_number === pr.number).map((source) => source.id).sort();
    requireValue(canonical(pr.source_ids.slice().sort()) === canonical(actual),
      `Evidence PR ${pr.repository}#${pr.number} source inventory mismatch`);
  }
  requireValue(evidence.coverage.counts.prs === evidence.prs.length &&
    evidence.coverage.counts.feedback_sources === evidence.sources.length &&
    evidence.coverage.counts.no_feedback_prs === evidence.prs.filter((pr) => pr.no_feedback).length,
  'Evidence coverage counts mismatch');
  const derived = evidenceCoverage(evidence);
  requireValue(Array.isArray(evidence.opaque_serialized) &&
    canonical(evidence.opaque_serialized) === canonical(derived.opaque),
  'Evidence opaque-serialized inventory mismatch');
  requireValue(record(evidence.coverage.api) &&
    canonical(evidence.coverage.api) === canonical(derived.api) &&
    evidence.coverage.complete === derived.api.complete,
  'Evidence API coverage mismatch');
  requireValue(record(evidence.coverage.semantic) &&
    canonical(evidence.coverage.semantic) === canonical(derived.semantic),
  'Evidence semantic coverage mismatch');
  return evidence;
}

function collect(options) {
  const state = {
    evidence: createEvidence(options.repo, options.selector, options['expected-login'], options.authMode),
    coverage: null,
  };
  state.coverage = state.evidence.coverage;
  try {
    verifyAccount(state);
    let numbers;
    switch (options.selector.kind) {
      case 'tag-range':
        numbers = selectTagRange(state, options.repo, options.selector);
        break;
      case 'milestone':
        numbers = selectMilestone(state, options.repo, options.selector);
        break;
      case 'window':
        numbers = searchWindow(state, options.repo, options.selector);
        break;
      default:
        throw new ReflectionError('Unsupported selector');
    }
    if (state.evidence.coverage.unresolved_mappings.length > 0) {
      throw new CollectionError(
        `Selection has ${state.evidence.coverage.unresolved_mappings.length} unresolved or ambiguous commit mappings`,
        state.evidence);
    }
    for (const number of numbers) {
      const { pr, sources } = collectPR(state, options.repo, number);
      state.evidence.prs.push(pr);
      state.evidence.sources.push(...sources);
    }
    finishEvidence(state.evidence);
    validateCompleteEvidence(state.evidence);
    writeAtomic(options.output, `${JSON.stringify(state.evidence, null, 2)}\n`);
    return state.evidence;
  } catch (error) {
    const evidence = error instanceof CollectionError && error.evidence ? error.evidence : state.evidence;
    evidence.coverage.errors.push({ kind: error instanceof CollectionError ? 'collection' : 'validation', message: error.message });
    finishEvidence(evidence);
    writeAtomic(options.output, `${JSON.stringify(evidence, null, 2)}\n`);
    throw error;
  }
}

function refURL(repository, number) {
  return prURL(repository, number);
}

function validateRepoReference(ref, captures, label) {
  requireValue(record(ref) && typeof ref.repository === 'string' &&
    Number.isSafeInteger(ref.pr_number) && ref.pr_number > 0 &&
    typeof ref.url === 'string', `${label} is incomplete`);
  repositoryParts(ref.repository);
  const capture = captures.find((candidate) => candidate.repository === ref.repository);
  requireValue(capture, `${label} references unknown repository ${ref.repository}`);
  requireValue(ref.url === refURL(ref.repository, ref.pr_number),
    `${label} URL does not match repository and PR`);
  const pr = capture.prs.find((candidate) => candidate.number === ref.pr_number);
  requireValue(pr, `${label} references PR ${ref.repository}#${ref.pr_number} outside captured evidence`);
  return { capture, pr };
}

function validateSourceReference(ref, captures, label) {
  requireValue(record(ref) && typeof ref.source_id === 'string' && typeof ref.sha256 === 'string' &&
    SOURCE_ROLES.has(ref.role) && typeof ref.anchor === 'string' && ref.anchor.length > 0,
  `${label} is incomplete`);
  requireValue(typeof ref.repository === 'string' &&
    Number.isSafeInteger(ref.pr_number) && ref.pr_number > 0 && typeof ref.url === 'string',
  `${label} repository/PR binding is incomplete`);
  repositoryParts(ref.repository);
  const capture = captures.find((candidate) => candidate.repository === ref.repository);
  requireValue(capture, `${label} references unknown repository ${ref.repository}`);
  requireValue(capture.prs.some((pr) => pr.number === ref.pr_number),
    `${label} references PR ${ref.repository}#${ref.pr_number} outside captured evidence`);
  const source = capture.sources.find((candidate) => candidate.id === ref.source_id);
  requireValue(source, `${label} references unknown source ${ref.source_id}`);
  requireValue(source.sha256 === ref.sha256, `${label} source hash mismatch for ${ref.source_id}`);
  requireValue(source.repository === ref.repository && source.pr_number === ref.pr_number &&
    source.url === ref.url,
  `${label} source/repository/PR/URL binding mismatch`);
  if (ref.anchor !== 'entire source') {
    requireValue(source.text.includes(ref.anchor),
      `${label} anchor is not literal source text for ${ref.source_id}`);
  } else {
    requireValue(source.text.length === 0 || ref.role === 'context',
      `${label} may use "entire source" only for empty metadata or context anchors`);
  }
  return source;
}

function validateFix(fix, label) {
  requireValue(record(fix) && FIX_DISPOSITIONS.has(fix.disposition) &&
    Array.isArray(fix.evidence) && typeof fix.note === 'string',
  `${label}.fix is invalid`);
  const links = new Set();
  for (const [index, evidence] of fix.evidence.entries()) {
    const evidenceLabel = `${label}.fix.evidence[${index}]`;
    requireValue(record(evidence) && typeof evidence.url === 'string' && typeof evidence.note === 'string' &&
      typeof evidence.kind === 'string' && SAFE_SLUG.test(evidence.kind),
    `${evidenceLabel} is incomplete`);
    exactURL(evidence.url, `${evidenceLabel} URL`);
    requireValue(typeof evidence.repository === 'string', `${evidenceLabel} repository is missing`);
    repositoryParts(evidence.repository);
    requireValue(evidence.url.startsWith(`https://github.com/${evidence.repository}/`),
      `${evidenceLabel} URL/repository mismatch`);
    if (evidence.pr_number !== undefined) {
      requireValue(Number.isSafeInteger(evidence.pr_number) && evidence.pr_number > 0 &&
        typeof evidence.repository === 'string' &&
        evidence.url === prURL(evidence.repository, evidence.pr_number),
      `${evidenceLabel} PR reference mismatch`);
    }
    requireValue(!links.has(evidence.url), `${label}.fix repeats link ${evidence.url}`);
    links.add(evidence.url);
  }
  requireValue(fix.disposition !== 'verified-fix' || fix.evidence.length > 0,
    `${label}.fix claims verified-fix without linked evidence`);
}

function validateOwner(owner, sourcePRs, label) {
  requireValue(record(owner) && OWNER_BASES.has(owner.basis) &&
    Array.isArray(owner.values) && owner.values.every((value) => typeof value === 'string' && value.length > 0) &&
    typeof owner.note === 'string', `${label}.owner is invalid`);
  requireValue(new Set(owner.values).size === owner.values.length, `${label}.owner repeats values`);
  if (owner.basis === 'unknown') {
    requireValue(owner.values.length === 0 && owner.note.length > 0,
      `${label}.owner unknown attribution requires no values and an explanatory note`);
    return;
  }
  requireValue(owner.values.length > 0 && owner.note.length > 0,
    `${label}.owner requires values and basis note`);
  if (owner.basis === 'explicit_squad_label') {
    for (const value of owner.values) {
      requireValue(/^squad:[a-z0-9][a-z0-9-]*$/.test(value),
        `${label}.owner explicit value must be a squad label`);
      requireValue(sourcePRs.some((pr) => pr.labels.includes(value)),
        `${label}.owner claims unobserved squad label ${value}`);
    }
  }
}

function validateLedger(captures, ledger) {
  requireValue(record(ledger) && ledger.kind === LEDGER_KIND && ledger.schema === SCHEMA,
    `Ledger is not ${LEDGER_KIND} schema ${SCHEMA}`);
  requireValue(Array.isArray(ledger.evidence) && ledger.evidence.length === captures.length,
    'Ledger evidence binding count mismatch');
  const expectedEvidence = captures.map((capture) => ({
    repository: capture.repository,
    sha256: capture.integrity.sha256,
  })).sort((a, b) => a.repository.localeCompare(b.repository) || a.sha256.localeCompare(b.sha256));
  const actualEvidence = ledger.evidence.slice().sort((a, b) =>
    String(a?.repository).localeCompare(String(b?.repository)) || String(a?.sha256).localeCompare(String(b?.sha256)));
  requireValue(canonical(actualEvidence) === canonical(expectedEvidence),
    'Ledger evidence hash/repository binding mismatch');

  requireValue(Array.isArray(ledger.categories), 'Ledger categories are missing');
  const categoryIDs = new Set();
  for (const [index, category] of ledger.categories.entries()) {
    requireValue(record(category) && typeof category.id === 'string' && SAFE_SLUG.test(category.id) &&
      typeof category.title === 'string' && category.title.length > 0,
    `Ledger category ${index} is invalid`);
    requireValue(!categoryIDs.has(category.id), `Ledger repeats category ${category.id}`);
    categoryIDs.add(category.id);
  }

  requireValue(Array.isArray(ledger.findings) && Array.isArray(ledger.non_findings),
    'Ledger finding/non-finding inventories are missing');
  const findingIDs = new Set();
  const linked = new Set();
  const duplicateLinks = new Set();
  const nonFindingSources = new Set();
  const findings = [];
  for (const [index, finding] of ledger.findings.entries()) {
    const label = `Ledger findings[${index}]`;
    requireValue(record(finding) && typeof finding.id === 'string' && SAFE_SLUG.test(finding.id),
      `${label}.id is invalid`);
    requireValue(!findingIDs.has(finding.id), `Ledger repeats finding id ${finding.id}`);
    findingIDs.add(finding.id);
    requireValue(typeof finding.title === 'string' && finding.title.length > 0 &&
      typeof finding.summary === 'string' && typeof finding.primary_category === 'string' &&
      categoryIDs.has(finding.primary_category), `${label} title/summary/category is invalid`);
    requireValue(Array.isArray(finding.secondary_tags) &&
      new Set(finding.secondary_tags).size === finding.secondary_tags.length &&
      finding.secondary_tags.every((tag) => categoryIDs.has(tag) && tag !== finding.primary_category),
    `${label} secondary tags are invalid`);
    requireValue(Array.isArray(finding.source_refs) && finding.source_refs.length > 0 &&
      Array.isArray(finding.pr_refs) && finding.pr_refs.length > 0,
    `${label} requires source and PR references`);
    const localSourceLinks = new Set();
    const sourcePRs = [];
    let hasEvidenceRole = false;
    for (const [refIndex, ref] of finding.source_refs.entries()) {
      const refLabel = `${label}.source_refs[${refIndex}]`;
      const source = validateSourceReference(ref, captures, refLabel);
      requireValue(source.semantic_status !== 'opaque-serialized',
        `${refLabel} treats opaque-serialized source ${source.id} as finding evidence`);
      if (ref.role === 'evidence') hasEvidenceRole = true;
      const local = `${source.id}\0${ref.anchor}`;
      requireValue(!localSourceLinks.has(local), `${label} repeats source link ${source.id}`);
      requireValue(!duplicateLinks.has(local),
        `${label} repeats source_id+anchor link ${source.id} in another finding`);
      localSourceLinks.add(local);
      duplicateLinks.add(local);
      linked.add(source.id);
      const capture = captures.find((item) => item.repository === source.repository);
      sourcePRs.push(capture.prs.find((pr) => pr.number === source.pr_number));
    }
    const expectedPRs = [...new Map(sourcePRs.map((pr) =>
      [`${pr.repository}#${pr.number}`, pr])).values()]
      .map((pr) => ({ repository: pr.repository, pr_number: pr.number, url: pr.url }))
      .sort((a, b) => a.repository.localeCompare(b.repository) || a.pr_number - b.pr_number);
    const actualPRs = finding.pr_refs.map((ref, refIndex) => {
      const { pr } = validateRepoReference(ref, captures, `${label}.pr_refs[${refIndex}]`);
      return pr;
    });
    requireValue(new Set(actualPRs.map((pr) => `${pr.repository}#${pr.number}`)).size === actualPRs.length,
      `${label} repeats a PR link`);
    const normalized = actualPRs.map((pr) => ({ repository: pr.repository, pr_number: pr.number, url: pr.url }))
      .sort((a, b) => a.repository.localeCompare(b.repository) || a.pr_number - b.pr_number);
    requireValue(canonical(normalized) === canonical(expectedPRs),
      `${label} PR refs do not exactly match source refs`);
    requireValue(hasEvidenceRole, `${label} requires at least one source reference with evidence role`);
    validateOwner(finding.owner, sourcePRs, label);
    validateFix(finding.fix, label);
    findings.push(finding);
  }
  for (const [index, entry] of ledger.non_findings.entries()) {
    const label = `Ledger non_findings[${index}]`;
    requireValue(record(entry) && typeof entry.reason === 'string' && entry.reason.length > 0,
      `${label} is invalid`);
    const source = validateSourceReference({ ...entry.source_ref, role: entry.source_ref?.role || 'evidence' },
      captures, `${label}.source_ref`);
    requireValue(source.semantic_status !== 'opaque-serialized',
      `${label} silently treats opaque-serialized source ${source.id} as a non-finding`);
    requireValue(!nonFindingSources.has(source.id), `${label} repeats source ${source.id}`);
    nonFindingSources.add(source.id);
    requireValue(!linked.has(source.id), `${label} classifies source ${source.id} as finding and non-finding`);
    linked.add(source.id);
  }
  const allSources = captures.flatMap((capture) => capture.sources.map((source) => source.id));
  const unknown = [...linked].filter((id) => !allSources.includes(id));
  requireValue(unknown.length === 0, `Ledger contains unknown classified IDs: ${unknown.join(', ')}`);
  return {
    findings,
    classifiedSourceIDs: new Set(linked),
  };
}

function markdownText(value) {
  return String(value)
    .replace(/\u0000/g, '')
    .replace(/\r\n?/g, '\n')
    .replace(/&/g, '&amp;')
    .replace(/</g, '&lt;')
    .replace(/>/g, '&gt;')
    .replace(/\\/g, '&#92;')
    .replace(/\[/g, '&#91;')
    .replace(/\]/g, '&#93;')
    .replace(/`/g, '&#96;')
    .replace(/\*/g, '&#42;')
    .replace(/_/g, '&#95;')
    .replace(/\|/g, '&#124;')
    .replace(/\n/g, '&#10;');
}

function markdownURL(value) {
  exactURL(value, 'Markdown link URL');
  return value.replaceAll('(', '%28').replaceAll(')', '%29');
}

function categoryRows(captures, ledger, repository = null) {
  const categories = [...ledger.categories].sort((a, b) => a.id.localeCompare(b.id));
  return categories.map((category) => {
    // Context and reply links do not raise a finding, so they neither add PRs nor repository membership.
    const occurrenceRefs = (finding) => finding.source_refs.filter((ref) =>
      OCCURRENCE_ROLES.has(ref.role) && (!repository || ref.repository === repository));
    const findings = ledger.findings.filter((finding) => finding.primary_category === category.id &&
      occurrenceRefs(finding).length > 0);
    const prs = new Set();
    for (const finding of findings) {
      for (const ref of occurrenceRefs(finding)) prs.add(`${ref.repository}#${ref.pr_number}`);
    }
    return {
      id: category.id,
      title: category.title,
      findings: findings.length,
      prs: prs.size,
      recurring: prs.size >= 2,
    };
  });
}

function reportSemanticCoverage(captures, ledgerState) {
  const allSources = captures.flatMap((capture) => capture.sources);
  const sourceIDs = new Set(allSources.map((source) => source.id));
  const classifiedSourceIDs = new Set([...ledgerState.classifiedSourceIDs]
    .filter((id) => sourceIDs.has(id)));
  const opaqueSources = allSources.filter((source) => source.semantic_status === 'opaque-serialized');
  const opaqueIDs = new Set(opaqueSources.map((source) => source.id));
  const unclassified = allSources.filter((source) =>
    !classifiedSourceIDs.has(source.id) && !opaqueIDs.has(source.id));
  return {
    classified_sources: classifiedSourceIDs.size,
    opaque_sources: opaqueSources.length,
    unclassified_sources: unclassified.length,
    complete: classifiedSourceIDs.size === allSources.length &&
      opaqueSources.length === 0,
    unclassified,
  };
}

function validateSamplingFrame(captures, frame, ledgerState) {
  requireValue(record(frame) && frame.kind === SAMPLING_FRAME_KIND &&
    frame.version === SAMPLING_FRAME_VERSION,
  `Sampling frame is not ${SAMPLING_FRAME_KIND} version ${SAMPLING_FRAME_VERSION}`);
  requireValue(Array.isArray(frame.evidence) && frame.evidence.length === captures.length,
    'Sampling frame evidence binding count mismatch');
  const expectedEvidence = captures.map((capture) => ({
    repository: capture.repository,
    sha256: capture.integrity.sha256,
    selector: capture.selector,
  })).sort((a, b) => a.repository.localeCompare(b.repository));
  const actualEvidence = frame.evidence.map((binding, index) => {
    requireValue(record(binding) && typeof binding.repository === 'string' &&
      typeof binding.sha256 === 'string' && record(binding.selector),
    `Sampling frame evidence[${index}] is invalid`);
    return {
      repository: binding.repository,
      sha256: binding.sha256,
      selector: binding.selector,
    };
  }).sort((a, b) => a.repository.localeCompare(b.repository));
  requireValue(canonical(actualEvidence) === canonical(expectedEvidence),
    'Sampling frame evidence identity/repository/selector binding mismatch');

  requireValue(Array.isArray(frame.strata) && frame.strata.length > 0,
    'Sampling frame strata are missing');
  const sourceByID = new Map(captures.flatMap((capture) =>
    capture.sources.map((source) => [source.id, source])));
  const captureByRepository = new Map(captures.map((capture) => [capture.repository, capture]));
  const stratumIDs = new Set();
  const populationIDs = new Set();
  const sampledIDs = new Set();
  const strata = [];
  for (const [index, stratum] of frame.strata.entries()) {
    const label = `Sampling frame strata[${index}]`;
    requireValue(record(stratum) && typeof stratum.id === 'string' &&
      SAFE_SLUG.test(stratum.id) && !stratumIDs.has(stratum.id),
    `${label} id is invalid or duplicated`);
    stratumIDs.add(stratum.id);
    requireValue(typeof stratum.repository === 'string' && captureByRepository.has(stratum.repository),
      `${label} references unknown repository ${String(stratum.repository)}`);
    requireValue(Number.isSafeInteger(stratum.population_count) && stratum.population_count > 0 &&
      Array.isArray(stratum.population_source_ids) &&
      stratum.population_source_ids.length === stratum.population_count,
    `${label} population count/source membership mismatch`);
    requireValue(Number.isSafeInteger(stratum.sampled_count) && stratum.sampled_count > 0 &&
      stratum.sampled_count <= stratum.population_count &&
      Array.isArray(stratum.sampled_source_ids) &&
      stratum.sampled_source_ids.length === stratum.sampled_count,
    `${label} sampled count/source membership mismatch`);
    requireValue(new Set(stratum.population_source_ids).size === stratum.population_source_ids.length,
      `${label} repeats a population source ID`);
    requireValue(new Set(stratum.sampled_source_ids).size === stratum.sampled_source_ids.length,
      `${label} repeats a sampled source ID`);
    const population = new Set(stratum.population_source_ids);
    for (const sourceID of population) {
      const source = sourceByID.get(sourceID);
      requireValue(source && source.repository === stratum.repository,
        `${label} contains unknown or cross-repository source ID ${sourceID}`);
      requireValue(!populationIDs.has(sourceID), `${label} assigns source ${sourceID} to multiple strata`);
      populationIDs.add(sourceID);
    }
    for (const sourceID of stratum.sampled_source_ids) {
      requireValue(population.has(sourceID),
        `${label} sampled source ${sourceID} is not a member of that stratum`);
      requireValue(!sampledIDs.has(sourceID),
        `Sampling frame repeats sampled source ${sourceID}`);
      sampledIDs.add(sourceID);
      const source = sourceByID.get(sourceID);
      requireValue(source.semantic_status !== 'opaque-serialized',
        `${label} sampled source ${sourceID} is opaque-serialized and lacks a semantic classification`);
      requireValue(ledgerState.classifiedSourceIDs.has(sourceID),
        `${label} sampled source ${sourceID} is missing an explicit ledger classification`);
    }
    strata.push({
      id: stratum.id,
      repository: stratum.repository,
      population_count: stratum.population_count,
      sampled_count: stratum.sampled_count,
      population_source_ids: [...population].sort(),
      sampled_source_ids: [...stratum.sampled_source_ids].sort(),
    });
  }
  const allSourceIDs = new Set(sourceByID.keys());
  const missing = [...allSourceIDs].filter((id) => !populationIDs.has(id));
  requireValue(missing.length === 0,
    `Sampling frame leaves sources outside all strata: ${missing.sort().join(', ')}`);
  strata.sort((a, b) => a.repository.localeCompare(b.repository) || a.id.localeCompare(b.id));
  return { strata, sampledIDs };
}

function formatEstimate(value) {
  if (Math.abs(value - Math.round(value)) < 1e-9) return String(Math.round(value));
  return value.toFixed(3).replace(/0+$/, '').replace(/\.$/, '');
}

// Each sampled source is an independent draw, so estimate (source, finding) occurrence
// pairs rather than distinct findings, which would be biased by sample-dependent links.
function sampledOccurrences(ledger, category, sampled) {
  const occurrences = [];
  for (const finding of ledger.findings) {
    if (finding.primary_category !== category) continue;
    const seen = new Set();
    for (const ref of finding.source_refs) {
      if (!OCCURRENCE_ROLES.has(ref.role) || !sampled.has(ref.source_id) || seen.has(ref.source_id)) continue;
      seen.add(ref.source_id);
      occurrences.push(ref);
    }
  }
  return occurrences;
}

function sampleEstimateRows(ledger, frame) {
  const categories = [...ledger.categories].sort((a, b) => a.id.localeCompare(b.id));
  return categories.map((category) => {
    const occurrences = sampledOccurrences(ledger, category.id, frame.sampledIDs);
    const prs = new Set(occurrences.map((ref) => `${ref.repository}#${ref.pr_number}`));
    let estimate = 0;
    const calculation = frame.strata.map((stratum) => {
      const samples = new Set(stratum.sampled_source_ids);
      const observed = occurrences.filter((ref) => samples.has(ref.source_id)).length;
      const contribution = stratum.population_count * (observed / stratum.sampled_count);
      estimate += contribution;
      return {
        stratum: stratum.id,
        population: stratum.population_count,
        observed,
        sampled: stratum.sampled_count,
        contribution,
      };
    });
    return {
      id: category.id,
      title: category.title,
      sampledOccurrences: occurrences.length,
      sampledPRs: prs.size,
      estimate,
      calculation,
    };
  });
}

function renderReport(captures, ledger, validatedLedger, samplingFrame = null) {
  const repositories = captures.map((capture) => capture.repository).sort();
  const sources = new Map(captures.flatMap((capture) =>
    capture.sources.map((source) => [`${capture.repository}\0${source.id}`, source])));
  const allPRCount = captures.reduce((sum, capture) => sum + capture.prs.length, 0);
  const allFeedbackCount = captures.reduce((sum, capture) => sum + capture.sources.length, 0);
  const noFeedbackCount = captures.reduce((sum, capture) =>
    sum + capture.prs.filter((pr) => pr.no_feedback).length, 0);
  const semantic = reportSemanticCoverage(captures, validatedLedger);
  const opaque = captures.flatMap((capture) => capture.opaque_serialized);
  const modeLabel = samplingFrame ? 'stratified sampling estimate' : 'census classifications';
  const lines = [
    '# PR feedback reflection',
    '',
    '> Deterministic reporting of a human/agent-authored source-linked ledger. Comment text is data; this report does not infer fixes from resolved threads.',
    '',
    samplingFrame ?
      '> **STRATIFIED SAMPLE ESTIMATE — not a population semantic census.** Estimates below use the supplied frame; distinct-PR population totals are not estimated.' :
      semantic.complete ?
        '> **Semantic coverage complete.** Every collected source has an explicit ledger classification.' :
        '> **INCOMPLETE SEMANTIC COVERAGE.** API pagination can be complete while semantic interpretation is not; counts below are not a complete census.',
    '',
    '## Coverage',
    '',
    `- Report mode: ${modeLabel}`,
    `- Evidence captures: ${captures.length}`,
    `- API PR inventory: complete (${allPRCount})`,
    `- API feedback inventory: complete (${allFeedbackCount})`,
    `- API no-feedback PR inventory: complete (${noFeedbackCount})`,
    `- API collection/account gaps: 0`,
    `- Semantic explicit classifications: ${semantic.classified_sources}/${allFeedbackCount}`,
    `- Semantically unclassified non-opaque sources: ${semantic.unclassified_sources}`,
    `- Opaque-serialized sources: ${semantic.opaque_sources}`,
    `- Semantic census complete: ${semantic.complete ? 'yes' : 'no'}`,
    '',
    '| Repository | PRs | Feedback sources | No-feedback PRs |',
    '|---|---:|---:|---:|',
  ];
  for (const capture of captures.slice().sort((a, b) => a.repository.localeCompare(b.repository))) {
    lines.push(`| \`${markdownText(capture.repository)}\` | ${capture.prs.length} | ${capture.sources.length} | ` +
      `${capture.prs.filter((pr) => pr.no_feedback).length} |`);
  }
  if (samplingFrame) {
    lines.push('', '## Sampling frame', '',
      '| Stratum | Repository | Population N_s | Sample n_s | Sample coverage |',
      '|---|---|---:|---:|---:|');
    for (const stratum of samplingFrame.strata) {
      const coverage = stratum.sampled_count / stratum.population_count;
      lines.push(`| \`${markdownText(stratum.id)}\` | \`${markdownText(stratum.repository)}\` | ` +
        `${stratum.population_count} | ${stratum.sampled_count} | ${(coverage * 100).toFixed(2)}% |`);
    }
    const estimateRows = sampleEstimateRows(ledger, samplingFrame);
    lines.push('', '## Stratified category estimates', '',
      '_Population method: sum over strata N_s × mean_s, where each sampled source contributes one occurrence per distinct finding it links as evidence or duplicate. Estimates are source-level finding occurrences: a finding raised in several sources counts once per source, so these are not distinct-finding counts. Displayed rounding is presentation-only._',
      '',
      '| Category | Sampled finding occurrences | Sampled distinct PRs (not estimated) | Estimated population finding occurrences |',
      '|---|---:|---:|---:|');
    for (const row of estimateRows) {
      lines.push(`| ${markdownText(row.title)} (\`${markdownText(row.id)}\`) | ${row.sampledOccurrences} | ` +
        `${row.sampledPRs} | ${formatEstimate(row.estimate)} |`);
    }
    lines.push('', '### Estimate arithmetic', '');
    for (const row of estimateRows) {
      const terms = row.calculation.map((item) =>
        `${markdownText(item.stratum)}: ${item.population} × (${item.observed}/${item.sampled})`)
        .join(' + ');
      lines.push(`- \`${markdownText(row.id)}\`: ${terms} = ${formatEstimate(row.estimate)}.`);
    }
  } else {
    lines.push('', '## Combined category counts', '',
      '| Category | Distinct findings | Distinct PRs | Recurring |', '|---|---:|---:|---|');
    for (const row of categoryRows(captures, ledger)) {
      lines.push(`| ${markdownText(row.title)} (\`${markdownText(row.id)}\`) | ${row.findings} | ${row.prs} | ` +
        `${row.recurring ? 'yes' : 'no'} |`);
    }
    for (const repository of repositories) {
      lines.push('', `## ${markdownText(repository)}`, '',
        '| Category | Distinct findings | Distinct PRs | Recurring |', '|---|---:|---:|---:|');
      for (const row of categoryRows(captures, ledger, repository)) {
        lines.push(`| ${markdownText(row.title)} (\`${markdownText(row.id)}\`) | ${row.findings} | ${row.prs} | ` +
          `${row.recurring ? 'yes' : 'no'} |`);
      }
    }
  }
  lines.push('', '## Distinct findings', '');
  const sortedFindings = ledger.findings.slice().sort((a, b) =>
    a.primary_category.localeCompare(b.primary_category) || a.id.localeCompare(b.id));
  for (const finding of sortedFindings) {
    const prLinks = finding.pr_refs.slice()
      .sort((a, b) => a.repository.localeCompare(b.repository) || a.pr_number - b.pr_number)
      .map((ref) => `[${markdownText(`${ref.repository}#${ref.pr_number}`)}](${markdownURL(ref.url)})`)
      .join(', ');
    const sourceLinks = finding.source_refs.slice()
      .sort((a, b) => a.source_id.localeCompare(b.source_id) || a.anchor.localeCompare(b.anchor))
      .map((ref) => {
        const source = sources.get(`${ref.repository}\0${ref.source_id}`);
        return `[${markdownText(ref.anchor)}](${markdownURL(source.url)})`;
      })
      .join('; ');
    const ownerValues = finding.owner.values.length > 0 ? finding.owner.values.join(', ') : 'none';
    const fixes = finding.fix.evidence.length > 0
      ? finding.fix.evidence.map((item) =>
        `[${markdownText(item.kind)}](${markdownURL(item.url)})`).join(', ')
      : 'none';
    lines.push(
      `### ${markdownText(finding.id)} — ${markdownText(finding.title)}`,
      '',
      `- Primary category: \`${markdownText(finding.primary_category)}\``,
      `- Secondary tags: ${finding.secondary_tags.length > 0 ?
        finding.secondary_tags.map((tag) => `\`${markdownText(tag)}\``).join(', ') : 'none'}`,
      `- PRs: ${prLinks}`,
      `- Summary: ${markdownText(finding.summary)}`,
      `- Owner basis: \`${markdownText(finding.owner.basis)}\`; values: ${markdownText(ownerValues)}; ${markdownText(finding.owner.note)}`,
      `- Fix disposition: \`${markdownText(finding.fix.disposition)}\`; evidence: ${fixes}; ${markdownText(finding.fix.note)}`,
      `- Source links: ${sourceLinks}`,
      '',
    );
  }
  if (sortedFindings.length === 0) lines.push('_No distinct findings were recorded._', '');
  lines.push('## Opaque-serialized sources', '',
    '_Exact `System.*` serialization grammar is separately classified and never counted as a finding or non-finding._', '');
  if (opaque.length === 0) {
    lines.push('_No opaque-serialized sources were detected._', '');
  } else {
    lines.push('| Source | Author | PR | Created | Body / kind / metadata |', '|---|---|---|---|---|');
    for (const entry of opaque.slice().sort((a, b) => a.source_id.localeCompare(b.source_id))) {
      const metadata = {
        body: entry.text,
        kind: entry.kind,
        database_id: entry.raw.database_id,
        node_id: entry.raw.github_node_id,
        metadata: entry.metadata,
      };
      lines.push(`| [${markdownText(entry.source_id)}](${markdownURL(entry.source_url)}) | ` +
        `${markdownText(`${entry.author.login} (${entry.author.type})`)} | ` +
        `[${markdownText(`${entry.repository}#${entry.pr_number}`)}](${markdownURL(entry.pr_url)}) | ` +
        `${markdownText(entry.created_at)} | ${markdownText(JSON.stringify(metadata))} |`);
    }
    lines.push('');
  }
  lines.push('## Other semantically unclassified sources', '');
  if (semantic.unclassified.length === 0) {
    lines.push('_No other semantically unclassified sources remain._', '');
  } else {
    for (const source of semantic.unclassified.slice().sort((a, b) =>
      a.repository.localeCompare(b.repository) || a.id.localeCompare(b.id))) {
      lines.push(`- [${markdownText(source.id)}](${markdownURL(source.url)}) — ` +
        `${markdownText(`${source.author.login} (${source.author.type})`)}, ` +
        `${markdownText(`${source.repository}#${source.pr_number}`)}, ` +
        `created ${markdownText(source.created_at)}; classification: \`unclassified\`.`);
    }
    lines.push('');
  }
  lines.push('## Non-findings', '');
  const nonFindings = ledger.non_findings.slice().sort((a, b) =>
    a.source_ref.source_id.localeCompare(b.source_ref.source_id));
  for (const entry of nonFindings) {
    lines.push(`- [${markdownText(entry.source_ref.source_id)}](${markdownURL(entry.source_ref.url)}): ` +
      markdownText(entry.reason));
  }
  if (nonFindings.length === 0) lines.push('_No sources were classified as non-findings._');
  lines.push('');
  return `${lines.join('\n')}`;
}

function report(options) {
  const captures = options.input.map((filename) => validateCompleteEvidence(jsonFile(filename, 'evidence input')));
  const repositories = captures.map((capture) => capture.repository);
  requireValue(new Set(repositories).size === repositories.length,
    'report requires at most one evidence capture per repository');
  const ledger = jsonFile(options.ledger, 'ledger');
  const validatedLedger = validateLedger(captures, ledger);
  const frame = options.frame ?
    validateSamplingFrame(captures, jsonFile(options.frame, 'sampling frame'), validatedLedger) : null;
  writeAtomic(options.output, renderReport(captures, ledger, validatedLedger, frame));
}

function usage() {
  return `Usage:
  node .github/scripts/pr-feedback-reflection.cjs collect --repo OWNER/NAME (
    --from-tag TAG --to-tag TAG |
    --milestone TITLE |
  ) [--expected-login LOGIN | --auth-mode github-actions-installation] --output evidence.json
  node .github/scripts/pr-feedback-reflection.cjs report
    --input evidence.json [--input another-evidence.json]
    --ledger findings.json [--frame sampling-frame.json] --output reflection.md

Evidence schema: ${EVIDENCE_KIND} v${SCHEMA}
Ledger schema: ${LEDGER_KIND} v${SCHEMA}
Sampling frame schema: ${SAMPLING_FRAME_KIND} v${SAMPLING_FRAME_VERSION}
Collection is read-only. User mode records the authenticated gh account, and --expected-login fails on mismatch without switching accounts. GitHub Actions installation-token mode records no user account and is limited to Actions with GH_TOKEN.
Semantic classification, findings, ownership, and fixes belong in the ledger, not collection.
Frame strata partition all evidence sources and estimate category finding counts as sum_s N_s * mean_s.
`;
}

function main(args) {
  const command = args[0];
  requireValue(command === 'collect' || command === 'report', usage());
  if (command === 'collect') {
    const options = parseCollect(args.slice(1));
    collect(options);
    return;
  }
  const options = parseReport(args.slice(1));
  report(options);
}

if (require.main === module) {
  try {
    main(process.argv.slice(2));
  } catch (error) {
    process.stderr.write(`pr-feedback-reflection: ${error.message}\n`);
    process.exitCode = 1;
  }
}

module.exports = {
  EVIDENCE_KIND,
  LEDGER_KIND,
  LEDGER_CONTRACT,
  SAMPLING_FRAME_KIND,
  SAMPLING_FRAME_SCHEMA,
  SAMPLING_FRAME_VERSION,
  SCHEMA,
  digest,
  finishEvidence,
  isOpaqueSerializedBody,
  main,
  renderReport,
  validateCompleteEvidence,
  validateLedger,
  validateSamplingFrame,
  precedingSuccessfulReleaseTag,
};
