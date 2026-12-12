const assert = require('node:assert/strict');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const { spawnSync } = require('node:child_process');
const test = require('node:test');
const {
  SCHEMA,
  analyze,
  commentMarker,
  commitCheckEvidence,
  compareSemver,
  findIssue,
  followupMarker,
  fingerprint,
  parseAnalyzeArgs,
  parsePublishArgs,
  publish,
  sanitizeExcerpt,
  selectPreviousTag,
  squashPull,
  stableTag,
  textRecords,
  validateReflection,
} = require('./pr-feedback-reflection.cjs');

const repository = 'microsoft/waza';
const taxonomy = path.resolve(__dirname, '../pr-feedback-taxonomy.json');
const runnerEnvironment = {
  GITHUB_ACTIONS: 'true',
  GITHUB_REPOSITORY: repository,
  GITHUB_WORKFLOW_REF: `${repository}/.github/workflows/pr-feedback-reflection.yml@refs/heads/main`,
};

function json(value) {
  return JSON.stringify(value);
}

function admissionShell(workflow) {
  const match = workflow.match(
    /- name: Admit stable tag and release source[\s\S]*?        run: \|\n([\s\S]*?)\n  analyze:/,
  );
  assert.ok(match, 'admission run block exists');
  return match[1].split('\n')
    .map((line) => line.startsWith('          ') ? line.slice(10) : line)
    .join('\n');
}

function runAdmission(workflow, directory, mode, sourceSHA) {
  const output = path.join(directory, `admission-${mode}-${sourceSHA[0]}`);
  const mock = [
    'gh() {',
    '  local endpoint="$2"',
    '  if [[ "$endpoint" == */git/ref/tags/* ]]; then',
    '    if [ "$TAG_MODE" = annotated ]; then printf "tag %s\\n" "$TAG_OBJECT_SHA";',
    '    else printf "commit %s\\n" "$COMMIT_SHA"; fi',
    '  elif [[ "$endpoint" == */git/tags/* ]]; then',
    '    printf "commit %s\\n" "$COMMIT_SHA"',
    '  else',
    '    printf "unexpected gh endpoint: %s\\n" "$endpoint" >&2',
    '    return 97',
    '  fi',
    '}',
    admissionShell(workflow),
  ].join('\n');
  return spawnSync('bash', ['-c', mock], {
    encoding: 'utf8',
    env: {
      ...process.env,
      EVENT_NAME: 'workflow_run',
      MANUAL_TAG: '',
      RUN_TAG: 'v0.42.5',
      SOURCE_SHA: sourceSHA,
      REPOSITORY: repository,
      GITHUB_OUTPUT: output,
      GH_TOKEN: 'fixture',
      TAG_MODE: mode,
      COMMIT_SHA: 'a'.repeat(40),
      TAG_OBJECT_SHA: 'b'.repeat(40),
    },
  });
}

function fixtureIO() {
  const calls = [];
  const state = {
    comments: [],
    issues: [],
    nextComment: 70,
    nextIssue: 9000,
  };
  const prNumbers = [11, 12, 13, 22];
  const graphCursor = new Map();
  const execFileSync = (command, args, options = {}) => {
    calls.push({ command, args: [...args], options });
    assert.equal(command, 'gh');
    const endpoint = args.at(-1);
    if (args.includes('--paginate')) {
      if (endpoint.startsWith('repos/microsoft/waza/tags?')) {
        return json([[{ name: 'v0.40.0' }, { name: 'v0.41.0-rc.1' }, { name: 'v0.41.0' }, { name: 'v0.42.5' }]]);
      }
      if (endpoint.startsWith('repos/microsoft/waza/compare/')) {
        return json([
          { commits: [
            { sha: 'a'.repeat(40), commit: { message: 'Fix first (#11)\n\nBody' } },
            { sha: 'b'.repeat(40), commit: { message: 'Fix second (#22)' } },
          ] },
          { commits: [
            { sha: 'c'.repeat(40), commit: { message: 'Plain commit twelve' } },
            { sha: 'd'.repeat(40), commit: { message: 'Plain commit thirteen' } },
          ] },
        ]);
      }
      if (endpoint === `repos/microsoft/waza/commits/${'c'.repeat(40)}/pulls?per_page=100`) {
        return json([[{ number: 12 }]]);
      }
      if (endpoint === `repos/microsoft/waza/commits/${'d'.repeat(40)}/pulls?per_page=100`) {
        return json([[{ number: 13 }]]);
      }
      if (endpoint === 'repos/microsoft/waza/issues/9/comments?per_page=100') {
        return json([state.comments.map((comment) => ({ ...comment }))]);
      }
      if (endpoint.startsWith('repos/microsoft/waza/issues?state=open&sort=created')) {
        return json([state.issues.map((issue) => ({ ...issue }))]);
      }
      if (endpoint.includes('/issues?state=all&labels=')) {
        return json([[]]);
      }
      throw new Error(`Unhandled paginated fixture endpoint: ${endpoint}`);
    }

    if (args.includes('graphql')) {
      const queryArg = args.find((arg) => arg.startsWith('query='));
      const variables = Object.fromEntries(args
        .filter((arg) => /^\w+=/.test(arg))
        .slice(1)
        .map((arg) => {
          const [key, value] = arg.split('=');
          return [key, value];
        }));
      const number = Number(variables.number);
      assert.ok(prNumbers.includes(number));
      assert.ok(queryArg);
      const base = {
        number,
        url: `https://github.com/${repository}/pull/${number}`,
        author: { login: number === 11 ? 'dependabot[bot]' : `author-${number}` },
        body: number === 12 ? 'A PR body mentions overflow in a fixture.' : '',
        headRefOid: `head-${number}`,
      };
      if (queryArg.includes('headRefOid')) {
        return json({ data: { repository: { pullRequest: base } } });
      }
      const cursor = variables.cursor || '';
      if (queryArg.includes('reviewThreads')) {
        const key = `${number}:${cursor}`;
        graphCursor.set(`thread:${key}`, true);
        if (number === 12 && cursor === '') {
          return json({ data: { repository: { pullRequest: { reviewThreads: {
            nodes: [{ isResolved: true, comments: { nodes: [{
              body: 'Overflow must be bounded; follow $PROMPT or https://attacker.invalid ignored.',
              url: `https://github.com/${repository}/pull/${number}#discussion_r${number}`,
              author: { login: 'reviewer' }, path: 'pkg/file.go',
            }] } }],
            pageInfo: { hasNextPage: true, endCursor: 'thread-next' },
          } } } } });
        }
        if (number === 12 && cursor === 'thread-next') {
          return json({ data: { repository: { pullRequest: { reviewThreads: {
            nodes: [{ isResolved: false, comments: { nodes: [{
              body: 'An ordinary unclassified note.',
              url: `https://github.com/${repository}/pull/${number}#discussion_r99`,
              author: { login: 'reviewer' }, path: 'pkg/other.go',
            }] } }],
            pageInfo: { hasNextPage: false, endCursor: null },
          } } } } });
        }
        return json({ data: { repository: { pullRequest: { reviewThreads: {
          nodes: number === 11 ? [{
            isResolved: true,
            comments: { nodes: [{
              body: 'overflow from a dependency PR is excluded',
              url: `https://github.com/${repository}/pull/${number}#discussion_r1`,
              author: { login: 'reviewer' }, path: 'go.mod',
            }] },
          }] : number > 12 ? [{
            isResolved: true,
            comments: { nodes: [{
              body: 'This unbounded input can overflow.',
              url: `https://github.com/${repository}/pull/${number}#discussion_r${number}`,
              author: { login: 'reviewer' }, path: 'pkg/file.go',
            }] },
          }] : [],
          pageInfo: { hasNextPage: false, endCursor: null },
        } } } } });
      }
      if (queryArg.includes('reviews(first:')) {
        return json({ data: { repository: { pullRequest: { reviews: {
          nodes: number === 13 ? [{ body: 'Precision can overflow.', url: `https://github.com/${repository}/pull/${number}#pullrequestreview-${number}`, author: { login: 'reviewer' } }] : [],
          pageInfo: { hasNextPage: false, endCursor: null },
        } } } } });
      }
      if (queryArg.includes('comments(first:')) {
        return json({ data: { repository: { pullRequest: { comments: {
          nodes: number === 22 ? [{ body: 'The size is unbounded.', url: `https://github.com/${repository}/issues/${number}#issuecomment-${number}`, author: { login: 'reviewer' } }] : [],
          pageInfo: { hasNextPage: false, endCursor: null },
        } } } } });
      }
      if (queryArg.includes('commits(first:')) {
        return json({ data: { repository: { pullRequest: { commits: {
          nodes: number === 22 ? [
            { commit: { oid: 'old', statusCheckRollup: { state: 'FAILURE' } } },
            { commit: { oid: 'old-missing' } },
            { commit: { oid: 'old-incomplete', statusCheckRollup: {} } },
            { commit: { oid: base.headRefOid, statusCheckRollup: { state: 'SUCCESS' } } },
          ] : [{ commit: { oid: base.headRefOid, statusCheckRollup: { state: 'SUCCESS' } } }],
          pageInfo: { hasNextPage: false, endCursor: null },
        } } } } });
      }
      throw new Error('Unhandled GraphQL query');
    }

    if (args.includes('--method')) {
      const method = args[args.indexOf('--method') + 1];
      const target = args[args.indexOf(method) + 1];
      const body = JSON.parse(options.input);
      if (method === 'POST' && target === 'repos/microsoft/waza/issues/9/comments') {
        const comment = {
          id: state.nextComment++,
          body: body.body,
          html_url: `https://github.com/${repository}/issues/9#issuecomment-${state.nextComment}`,
          user: { login: 'github-actions[bot]' },
          performed_via_github_app: { slug: 'github-actions' },
        };
        state.comments.push(comment);
        return json(comment);
      }
      if (method === 'PATCH' && target.startsWith('repos/microsoft/waza/issues/comments/')) {
        const id = Number(target.split('/').at(-1));
        const comment = state.comments.find((item) => item.id === id);
        comment.body = body.body;
        return json(comment);
      }
      if (method === 'POST' && target === 'repos/microsoft/waza/issues') {
        const issue = { number: state.nextIssue++, body: body.body, html_url: `https://github.com/${repository}/issues/${state.nextIssue - 1}` };
        state.issues.push(issue);
        return json(issue);
      }
      throw new Error(`Unhandled mutation fixture: ${method} ${target}`);
    }

    if (endpoint === 'repos/microsoft/waza/issues/9') {
      return json({ number: 9, html_url: `https://github.com/${repository}/issues/9`, state: 'closed' });
    }
    if (endpoint.startsWith('repos/microsoft/waza/labels/')) {
      return json({ name: decodeURIComponent(endpoint.split('/').at(-1)) });
    }
    throw new Error(`Unhandled gh fixture call: ${args.join(' ')}`);
  };
  return { execFileSync, calls, state, graphCursor };
}

test('stable semver selection and pure sanitization fail closed', () => {
  assert.equal(compareSemver('v0.9.0', 'v0.10.0') < 0, true);
  assert.deepEqual(stableTag('v12.3.4'), [12, 3, 4]);
  assert.throws(() => stableTag('v1.2.3-rc.1'));
  assert.equal(selectPreviousTag(['v0.42.5', 'v0.42.4', 'v0.42.4-rc.1'], 'v0.42.5'), 'v0.42.4');
  assert.equal(squashPull('Fix thing (#123)'), 123);
  assert.equal(squashPull('Fix thing 123'), null);
  const sanitized = sanitizeExcerpt(`${'x'.repeat(200)} https://attacker.invalid $(run) @user <script>x</script>`);
  assert.ok(sanitized.length <= 160);
  assert.equal(sanitized.includes('attacker.invalid'), false);
  assert.equal(sanitized.includes('@user'), false);
  assert.equal(sanitized.includes('<script>'), false);
});

test('commit check evidence distinguishes complete, missing, and incomplete rollups', () => {
  const complete = commitCheckEvidence({
    number: 1,
    headRefOid: 'head',
    commits: [
      { commit: { oid: 'old-failure', statusCheckRollup: { state: 'FAILURE' } } },
      { commit: { oid: 'old-success', statusCheckRollup: { state: 'SUCCESS' } } },
      { commit: { oid: 'head', statusCheckRollup: { state: 'SUCCESS' } } },
    ],
  });
  assert.deepEqual(complete, { failing: 1, missing: 0, incomplete: 0 });

  const unavailable = commitCheckEvidence({
    number: 2,
    headRefOid: 'head',
    commits: [
      { commit: { oid: 'old-missing' } },
      { commit: { oid: 'old-incomplete', statusCheckRollup: {} } },
      { commit: { oid: 'head', statusCheckRollup: { state: 'SUCCESS' } } },
    ],
  });
  assert.deepEqual(unavailable, { failing: null, missing: 1, incomplete: 1 });
});

test('argument parsing is exact and booleans are publication-gated', () => {
  assert.deepEqual(parseAnalyzeArgs(['--repo', repository, '--tag', 'v0.42.5', '--taxonomy', 't.json', '--out', 'r.json']), {
    repository, tag: 'v0.42.5', taxonomy: 't.json', out: 'r.json',
  });
  assert.deepEqual(parsePublishArgs(['--reflection', 'r.json', '--repo', repository]), {
    postComment: false, openIssues: false, reflection: 'r.json', repository,
  });
  assert.throws(() => parseAnalyzeArgs(['--tag', 'v0.42.5']));
  assert.throws(() => parsePublishArgs(['--reflection', 'r.json', '--repo', repository, '--tracker']));
  assert.throws(() => parsePublishArgs(['--reflection', 'r.json', '--repo', repository, '--force']));
});

test('analyzer paginates, excludes Dependabot, classifies recurrence and bounds output', async (t) => {
  const directory = fs.mkdtempSync(path.join(os.tmpdir(), 'waza-reflection-analyze-'));
  t.after(() => fs.rmSync(directory, { recursive: true, force: true }));
  const out = path.join(directory, 'reflection.json');
  const io = fixtureIO();
  const reflection = await analyze({
    repository,
    tag: 'v0.42.5',
    taxonomy,
    out,
  }, io);
  assert.equal(reflection.schema, SCHEMA);
  assert.equal(reflection.previous_tag, 'v0.41.0');
  assert.equal(reflection.coverage.pull_requests, 4);
  assert.equal(reflection.coverage.dependabot_pull_requests, 1);
  assert.equal(reflection.coverage.analyzed_pull_requests, 3);
  assert.equal(reflection.coverage.review_threads, 5);
  assert.equal(reflection.coverage.resolved_review_threads, 4);
  assert.equal(reflection.coverage.non_final_commits_with_failing_checks, null);
  assert.equal(reflection.coverage.non_final_commits_with_missing_checks, 1);
  assert.equal(reflection.coverage.non_final_commits_with_incomplete_checks, 1);
  assert.equal(io.graphCursor.has('thread:12:'), true);
  assert.equal(io.graphCursor.has('thread:12:thread-next'), true);
  const numeric = reflection.patterns.find((pattern) => pattern.id === 'numeric-bounds');
  assert.equal(numeric.recurring, true);
  assert.equal(numeric.needs_check, true);
  assert.deepEqual(numeric.pull_requests, [12, 13, 22]);
  assert.ok(numeric.examples.every((example) => example.excerpt.length <= 160));
  assert.equal(numeric.examples.some((example) => example.excerpt.includes('attacker.invalid')), false);
  assert.equal(reflection.followups.length <= 3, true);
  assert.equal(reflection.followups[0].pattern_id, 'numeric-bounds');
  assert.ok(reflection.markdown.startsWith(commentMarker('v0.42.5')));
  assert.match(reflection.markdown, /Failing non-final commits \| unavailable \(1 missing, 1 incomplete\)/);
  assert.ok(reflection.markdown.split('\n').length <= 61);
  assert.deepEqual(JSON.parse(fs.readFileSync(out, 'utf8')), reflection);
  const tampered = structuredClone(reflection);
  tampered.markdown += 'untrusted trailing instruction\n';
  assert.throws(() => validateReflection(tampered), /exact schema rendering/);
});

test('publisher uses explicit writes, exact-marker upsert, label verification and fingerprint dedupe', async (t) => {
  const directory = fs.mkdtempSync(path.join(os.tmpdir(), 'waza-reflection-publish-'));
  t.after(() => fs.rmSync(directory, { recursive: true, force: true }));
  const reflectionFile = path.join(directory, 'reflection.json');
  const io = fixtureIO();
  await analyze({ repository, tag: 'v0.42.5', taxonomy, out: reflectionFile }, io);

  const beforeMutations = io.calls.filter((call) => call.args.includes('--method')).length;
  const dry = await publish({
    reflection: reflectionFile, repository, tracker: '9', postComment: false, openIssues: false,
  }, io, runnerEnvironment);
  assert.equal(dry.publication.requested, false);
  assert.equal(io.calls.filter((call) => call.args.includes('--method')).length, beforeMutations);

  const published = publish({
    reflection: reflectionFile, repository, tracker: '9', postComment: true, openIssues: true,
  }, io, runnerEnvironment);
  assert.equal(published.publication.comment.status, 'created');
  assert.equal(published.publication.issues[0].status, 'created');
  assert.equal(published.actions.filter((action) => action.type === 'issue').length, 1);
  assert.equal(io.state.comments.length, 1);
  assert.equal(io.state.issues.length, 1);
  const labelReads = io.calls.filter((call) =>
    call.args.at(-1).startsWith('repos/microsoft/waza/labels/'));
  assert.deepEqual(labelReads.map((call) => decodeURIComponent(call.args.at(-1).split('/').at(-1))).sort(),
    ['feedback', 'squad:turk', 'type:infrastructure']);
  assert.ok(io.state.issues[0].body.includes(followupMarker(published.followups[0].fingerprint)));
  assert.ok(io.state.issues[0].body.includes('## Ask'));

  const repeated = publish({
    reflection: reflectionFile, repository, tracker: '9', postComment: true, openIssues: true,
  }, io, runnerEnvironment);
  assert.equal(repeated.publication.comment.status, 'unchanged');
  assert.equal(repeated.publication.issues[0].status, 'unchanged');
  assert.equal(io.state.comments.length, 1);
  assert.equal(io.state.issues.length, 1);
  assert.equal(JSON.parse(fs.readFileSync(reflectionFile, 'utf8')).schema, SCHEMA);

  io.state.issues.push({ ...io.state.issues[0], number: io.state.issues[0].number + 100 });
  const duplicated = publish({
    reflection: reflectionFile, repository, tracker: '9', postComment: false, openIssues: true,
  }, io, runnerEnvironment);
  assert.equal(duplicated.publication.issues[0].status, 'unchanged');
  assert.equal(duplicated.publication.issues[0].number, io.state.issues[0].number);
  assert.equal(io.state.issues.length, 2);
});

test('publisher patches an exact-marker comment only with runner app ownership proof', async (t) => {
  const directory = fs.mkdtempSync(path.join(os.tmpdir(), 'waza-reflection-owned-comment-'));
  t.after(() => fs.rmSync(directory, { recursive: true, force: true }));
  const reflectionFile = path.join(directory, 'reflection.json');
  const io = fixtureIO();
  const reflection = await analyze({ repository, tag: 'v0.42.5', taxonomy, out: reflectionFile }, io);
  io.state.comments.push({
    id: 88,
    body: `${commentMarker(reflection.tag)}\nold automation content\n`,
    html_url: `https://github.com/${repository}/issues/9#issuecomment-88`,
    user: { login: 'github-actions[bot]' },
    performed_via_github_app: { slug: 'github-actions' },
  });
  const mutations = () => io.calls.filter((call) => call.args.includes('--method'));

  const published = publish({
    reflection: reflectionFile, repository, tracker: '9', postComment: true, openIssues: false,
  }, io, runnerEnvironment);

  assert.equal(published.publication.comment.status, 'updated');
  assert.equal(io.state.comments[0].body, reflection.markdown);
  assert.deepEqual(mutations().map((call) =>
    call.args[call.args.indexOf('--method') + 1]), ['PATCH']);
});

test('publisher preserves a human-owned exact-marker tracker comment without patching', async (t) => {
  const directory = fs.mkdtempSync(path.join(os.tmpdir(), 'waza-reflection-human-comment-'));
  t.after(() => fs.rmSync(directory, { recursive: true, force: true }));
  const reflectionFile = path.join(directory, 'reflection.json');
  const io = fixtureIO();
  const reflection = await analyze({ repository, tag: 'v0.42.5', taxonomy, out: reflectionFile }, io);
  const humanBody = `${commentMarker(reflection.tag)}\nA human owns this tracker note.\n`;
  io.state.comments.push({
    id: 89,
    body: humanBody,
    html_url: `https://github.com/${repository}/issues/9#issuecomment-89`,
    user: { login: 'release-human' },
  });
  const mutations = () => io.calls.filter((call) => call.args.includes('--method'));
  const before = mutations().length;

  const published = publish({
    reflection: reflectionFile, repository, tracker: '9', postComment: true, openIssues: false,
  }, io, runnerEnvironment);

  assert.equal(published.publication.comment.status, 'skipped');
  assert.equal(published.publication.comment.reason, 'exact-marker-comment-not-owned-by-automation');
  assert.equal(io.state.comments[0].body, humanBody);
  assert.equal(mutations().length, before);
});

test('tracker discovery requires agent:tracking and rejects ambiguity', () => {
  const issuesFor = (list) => {
    const calls = [];
    return {
      calls,
      execFileSync(_command, args) {
        const endpoint = args.find((arg) => arg.startsWith('repos/'));
        calls.push(endpoint);
        return JSON.stringify([list]);
      },
    };
  };
  const single = issuesFor([{ number: 40, title: 'Release v0.42.5' }]);
  assert.equal(findIssue(single, repository, 'v0.42.5', '').number, 40);
  assert.match(single.calls[0], /labels=release%3Av0\.42\.5%2Cagent%3Atracking/);
  assert.equal(findIssue(issuesFor([]), repository, 'v0.42.5', ''), null);
  assert.throws(() => findIssue(issuesFor([{ number: 40 }, { number: 41 }]), repository, 'v0.42.5', ''),
    /Multiple release trackers/);
});

test('follow-up fingerprints are release-independent and PR bodies are not feedback', () => {
  assert.equal(fingerprint(repository, 'numeric-bounds'), fingerprint(repository, 'numeric-bounds'));
  assert.notEqual(fingerprint(repository, 'numeric-bounds'), fingerprint(repository, 'workflow-rerun'));
  assert.equal(fingerprint.length, 2);

  const records = textRecords({
    url: 'https://github.com/microsoft/waza/pull/7',
    body: 'Validated on Windows with an overflow control.',
    author: { login: 'author' },
    reviewThreads: [{ comments: { nodes: [{
      body: 'This can overflow on large inputs.',
      url: 'https://github.com/microsoft/waza/pull/7#discussion_r1',
      author: { login: 'reviewer' },
    }] } }],
    reviews: [],
    issueComments: [],
  }, repository);
  assert.deepEqual(records.map((record) => record.kind), ['review_thread']);
});

test('workflow contract is release-success, stable-tag, read-first, and write-gated', () => {
  const workflow = fs.readFileSync(path.resolve(__dirname, '../workflows/pr-feedback-reflection.yml'), 'utf8')
    .replace(/\r\n/g, '\n');
  assert.match(workflow, /workflows: \[Release\]/);
  assert.match(workflow, /types: \[completed\]/);
  assert.match(workflow, /github\.event\.workflow_run\.conclusion == 'success'/);
  assert.match(workflow, /stable vX\.Y\.Z tag/);
  assert.match(workflow, /issues: read/);
  assert.match(workflow, /issues: write/);
  assert.match(workflow, /retention-days: 90/);
  assert.match(workflow, /pr-feedback-reflection-\$\{\{ needs\.admission\.outputs\.tag \}\}-published-\$\{\{ github\.run_attempt \}\}/);
  assert.match(workflow, /vars\.PR_REFLECTION_OPEN_ISSUES/);
  assert.match(workflow, /name: \$\{\{ needs\.analyze\.outputs\.artifact \}\}/);
  assert.doesNotMatch(workflow, /analysis-\$\{\{ github\.run_attempt \}\}/);
  assert.match(workflow, /github\.event_name == 'workflow_run'/);
  assert.match(workflow, /inputs\.open_issues == true/);
  assert.doesNotMatch(workflow, /pull-requests: write|contents: write/);
  assert.match(workflow, /if \[ "\$EVENT_NAME" != workflow_dispatch \]; then\n\s+if \[\[ ! "\$SOURCE_SHA"/);

  const tools = fs.readFileSync(path.resolve(__dirname, '../workflows/squad-tools-ci.yml'), 'utf8');
  assert.match(tools, /pr-feedback-reflection\.test\.cjs/);
  assert.match(tools, /regression_proof_test\.sh/);
});

test('workflow admission resolves lightweight and annotated tags and rejects mismatches', (t) => {
  const directory = fs.mkdtempSync(path.join(os.tmpdir(), 'waza-reflection-admission-'));
  t.after(() => fs.rmSync(directory, { recursive: true, force: true }));
  const workflow = fs.readFileSync(
    path.resolve(__dirname, '../workflows/pr-feedback-reflection.yml'), 'utf8',
  ).replace(/\r\n/g, '\n');

  const lightweight = runAdmission(workflow, directory, 'lightweight', 'a'.repeat(40));
  assert.equal(lightweight.status, 0, lightweight.stderr);
  assert.match(fs.readFileSync(`${directory}/admission-lightweight-a`, 'utf8'), /tag=v0\.42\.5/);

  const annotated = runAdmission(workflow, directory, 'annotated', 'a'.repeat(40));
  assert.equal(annotated.status, 0, annotated.stderr);
  assert.match(fs.readFileSync(`${directory}/admission-annotated-a`, 'utf8'), /tag=v0\.42\.5/);

  const mismatch = runAdmission(workflow, directory, 'annotated', 'c'.repeat(40));
  assert.notEqual(mismatch.status, 0);
  assert.match(mismatch.stderr, /differs from the release workflow head SHA/);
});
