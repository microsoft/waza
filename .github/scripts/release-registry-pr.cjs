#!/usr/bin/env node
'use strict';

const fs = require('node:fs');
const path = require('node:path');
const { spawnSync } = require('node:child_process');

const waitMilliseconds = 30 * 60 * 1000;
const pollMilliseconds = 15 * 1000;
const normalize = (text) => text.replace(/\r\n/g, '\n').trimEnd();

function gh(args) {
  const result = spawnSync('gh', args, {
    encoding: 'utf8',
    timeout: 20 * 1000,
    env: { ...process.env, GH_PROMPT_DISABLED: '1' },
  });
  if (result.error) throw result.error;
  return { status: result.status, stdout: result.stdout, stderr: result.stderr };
}

async function main(args, env = process.env, dependencies = {}) {
  const run = dependencies.gh || gh;
  const now = dependencies.now || Date.now;
  const sleep = dependencies.sleep || ((ms) => new Promise((resolve) => setTimeout(resolve, ms)));
  const log = dependencies.log || console.log;
  const [mode, syncSHA, bodyFile] = args;
  if (!['prepare', 'wait'].includes(mode)) throw new Error('Expected prepare or wait');
  if (mode === 'wait' && !env.GITHUB_OUTPUT) throw new Error('Missing GITHUB_OUTPUT');
  for (const key of ['GITHUB_REPOSITORY', 'GITHUB_SERVER_URL', 'RELEASE_SOURCE_SHA', 'GITHUB_RUN_ID',
    'GITHUB_RUN_ATTEMPT', 'VERSION', 'RUNNER_TEMP', 'GITHUB_STEP_SUMMARY']) {
    if (!env[key]) throw new Error(`Missing ${key}`);
  }
  if (!/^[\w.-]+\/[\w.-]+$/.test(env.GITHUB_REPOSITORY) ||
      !/^[0-9a-f]{40}$/.test(env.RELEASE_SOURCE_SHA) ||
      !/^[1-9]\d*$/.test(env.GITHUB_RUN_ID) || !/^[1-9]\d*$/.test(env.GITHUB_RUN_ATTEMPT) ||
      !/^\d+\.\d+\.\d+(?:-[A-Za-z0-9]+(?:\.[A-Za-z0-9]+)*)?$/.test(env.VERSION)) {
    throw new Error('Invalid release identity');
  }
  const server = new URL(env.GITHUB_SERVER_URL);
  if (server.protocol !== 'https:' || server.origin !== env.GITHUB_SERVER_URL) {
    throw new Error('Expected canonical HTTPS GitHub server URL');
  }
  const identity = {
    repository: env.GITHUB_REPOSITORY,
    server_url: server.origin,
    source_sha: env.RELEASE_SOURCE_SHA,
    run_id: env.GITHUB_RUN_ID,
    run_attempt: mode === 'wait' ? env.REGISTRY_HANDOFF_RUN_ATTEMPT : env.GITHUB_RUN_ATTEMPT,
    version: env.VERSION,
    base: 'main',
    head: `release/v${env.VERSION}`,
  };
  const directory = path.join(env.RUNNER_TEMP, 'registry-sync-handoff');
  const requestFile = path.join(directory, 'request.json');
  const preparedBody = path.join(directory, 'pr-body.md');
  const artifact = `registry-sync-${identity.run_id}-${identity.run_attempt}`;
  if (mode === 'prepare') {
    if (!/^[0-9a-f]{40}$/.test(syncSHA || '') || !bodyFile) throw new Error('Missing exact sync SHA or body');
    const body = normalize(fs.readFileSync(bodyFile, 'utf8'));
    fs.mkdirSync(directory);
    const assessment = `<!-- copilot-assessment:v1 -->
### Agent assessment

Self-reported assessment, not an independent review.

Assessed revision: \`${syncSHA}\`

| Dimension | Assessment | Rationale |
|---|---|---|
| Change confidence | Unknown | ↓ Generated registry changes require independent review and current-head CI. |
<!-- /copilot-assessment -->

`;
    const request = { ...identity, sync_sha: syncSHA,
      title: `chore: Release v${identity.version} - registry and version sync`,
      body: assessment + body };
    fs.writeFileSync(preparedBody, request.body + '\n', { flag: 'wx' });
    fs.writeFileSync(requestFile, JSON.stringify(request, null, 2) + '\n', { flag: 'wx' });
    const instructions = `## Registry-sync PR handoff

Packages are already published. Do not retry publication, change permissions, or replace refs.
Waiting up to 30 minutes for an **open** PR with head \`${identity.head}\` at \`${syncSHA}\`,
base \`main\`, in \`${identity.repository}\`. Do not merge or delete the branch during this handoff.
An authorized operator must inspect the request, verify the remote head and its single parent
\`${identity.source_sha}\`, and review the registry URLs/digests before creating the PR.
Download artifact \`${artifact}\` from this run into a new local directory:

\`\`\`bash
gh run download ${identity.run_id} --repo ${server.host}/${identity.repository} --name ${artifact} --dir registry-sync-${identity.run_id}-${identity.run_attempt}
gh api --hostname ${server.host} repos/${identity.repository}/git/ref/heads/${identity.head}
gh api --hostname ${server.host} repos/${identity.repository}/git/commits/${syncSHA}
gh pr create --repo ${server.host}/${identity.repository} --base main --head ${identity.head} --title '${request.title}' --body-file registry-sync-${identity.run_id}-${identity.run_attempt}/pr-body.md
\`\`\`

Use your own authorized account; never put its credentials in Actions. Preserve the supplied body.
Workflow success requires API verification of the actual PR, not this request or the create command's output.
Normal independent review and current-head CI still apply after PR creation.
`;
    fs.writeFileSync(path.join(directory, 'README.md'), instructions, { flag: 'wx' });
    fs.appendFileSync(env.GITHUB_STEP_SUMMARY, instructions);
    log(instructions);
    return;
  }

  if (!/^[1-9]\d*$/.test(identity.run_attempt || '')) throw new Error('Missing producer handoff attempt');
  const request = JSON.parse(fs.readFileSync(requestFile, 'utf8'));
  for (const [key, value] of Object.entries(identity)) {
    if (request[key] !== value) throw new Error(`Stale or mismatched handoff: ${key}`);
  }
  if (!/^[0-9a-f]{40}$/.test(request.sync_sha) || typeof request.title !== 'string' ||
      typeof request.body !== 'string' || normalize(fs.readFileSync(preparedBody, 'utf8')) !== request.body) {
    throw new Error('Invalid handoff content');
  }
  const deadline = now() + waitMilliseconds;
  const endpoint = `repos/${identity.repository}`;
  function api(resource, paginate = false) {
    const options = ['api', '--hostname', server.host, '--method', 'GET'];
    if (paginate) options.push('--paginate', '--slurp');
    const result = run([...options, `${endpoint}/${resource}`]);
    if (result.status !== 0) throw new Error(`Registry-sync API lookup failed: ${result.stderr}`);
    return JSON.parse(result.stdout);
  }
  function requireHead() {
    const ref = api(`git/ref/heads/${identity.head}`);
    if (ref.ref !== `refs/heads/${identity.head}` || ref.object?.type !== 'commit' ||
        ref.object.sha !== request.sync_sha) throw new Error('Registry-sync ref changed; it was not replaced');
  }
  function findPR() {
    requireHead();
    const pages = api(`pulls?state=all&base=main&head=${encodeURIComponent(identity.repository.split('/')[0] + ':' + identity.head)}&per_page=100`, true);
    if (!Array.isArray(pages) || pages.length === 0 || !pages.every(Array.isArray)) {
      throw new Error('Invalid paginated PR inventory');
    }
    const pulls = pages.flat();
    if (pulls.length > 1) throw new Error('Ambiguous registry-sync PR inventory');
    if (pulls.length === 0) return null;
    if (!Number.isSafeInteger(pulls[0].number) || pulls[0].number <= 0) throw new Error('Invalid PR number');
    const pr = api(`pulls/${pulls[0].number}`);
    if (pr.number !== pulls[0].number || pr.state !== 'open' || pr.merged !== false ||
        pr.head?.ref !== identity.head || pr.head?.sha !== request.sync_sha ||
        pr.head?.repo?.full_name !== identity.repository || pr.base?.ref !== 'main' ||
        pr.base?.repo?.full_name !== identity.repository ||
        pr.html_url !== `${server.origin}/${identity.repository}/pull/${pr.number}` ||
        pr.title !== request.title || typeof pr.body !== 'string' || normalize(pr.body) !== request.body) {
      throw new Error('Registry-sync PR does not match the open exact-source handoff');
    }
    requireHead();
    return pr;
  }
  let pr = findPR();
  if (!pr) {
    const creation = run(['pr', 'create', '--repo', `${server.host}/${identity.repository}`,
      '--base', 'main', '--head', identity.head, '--title', request.title, '--body-file', preparedBody]);
    if (creation.status !== 0) {
      if (!`${creation.stderr}\n${creation.stdout}`.includes('GitHub Actions is not permitted to create or approve pull requests')) {
        throw new Error(`Registry-sync PR creation failed (not retried): ${creation.stderr}\n${creation.stdout}`);
      }
      log(`Actions policy denied PR creation. Authorized operator handoff: ${artifact}. ` +
        'Waiting up to 30 minutes; packages are already published. Do not retry publication.');
    }
    while (!pr) {
      if (now() >= deadline) throw new Error(`Timed out waiting for actual registry-sync PR (${artifact}); publication must not be retried`);
      pr = findPR();
      if (!pr) await sleep(Math.min(pollMilliseconds, Math.max(0, deadline - now())));
    }
  }
  if (now() >= deadline) throw new Error('Registry-sync PR verification exceeded its deadline');
  const receipt = { ...identity, verification_attempt: env.GITHUB_RUN_ATTEMPT, sync_sha: request.sync_sha, pr_number: pr.number,
    pr_url: pr.html_url, verified_at: new Date(now()).toISOString() };
  fs.writeFileSync(path.join(directory, 'receipt.json'), JSON.stringify(receipt, null, 2) + '\n', { flag: 'wx' });
  fs.appendFileSync(env.GITHUB_OUTPUT, `pr_number=${pr.number}\npr_url=${pr.html_url}\nsync_sha=${request.sync_sha}\n`);
  const summary = `\nVerified registry-sync PR: ${pr.html_url} at \`${request.sync_sha}\`.\n` +
    'PR creation is complete; independent review and current-head CI remain required.\n';
  fs.appendFileSync(env.GITHUB_STEP_SUMMARY, summary);
  log(summary);
}

if (require.main === module) {
  main(process.argv.slice(2)).catch((error) => { console.error(error.message); process.exitCode = 1; });
}
module.exports = { main };
