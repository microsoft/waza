import assert from 'node:assert/strict';
import { readFileSync, readdirSync, existsSync, statSync, mkdtempSync, writeFileSync, rmSync } from 'node:fs';
import { spawnSync } from 'node:child_process';
import { tmpdir } from 'node:os';
import { dirname, resolve, extname } from 'node:path';
import { fileURLToPath } from 'node:url';
import test from 'node:test';
import { assertRegistryGuidance } from './registry-guidance-assertions.mjs';

const root = fileURLToPath(new URL('../../', import.meta.url));
const read = (path) => readFileSync(resolve(root, path), 'utf8');
const serveCommandInput = 'cmd/waza/cmd_serve.go';
const harborCommandInputs = [
  'cmd/waza/cmd_run_harbor.go', 'cmd/waza/cmd_run.go',
  'cmd/waza/cmd_export.go', 'cmd/waza/cmd_results_import.go',
];
const harborSampleInputs = [
  'examples/harbor-run/eval.yaml', 'examples/harbor-run/tasks/report.yaml',
  'examples/harbor-run/solutions/write-report/solve.sh',
  'examples/harbor-export/skills/write-report/SKILL.md',
  'examples/harbor-export/fixtures/input.txt',
];
const catalogInputs = {
  native: 'internal/models/outcome.go',
  schema: 'schemas/eval.schema.json',
  catalogs: ['README.md', 'site/src/content/docs/guides/graders.mdx'],
};
const dashboardMediaInputs = [
  'web/package.json', 'web/playwright.config.ts',
  'web/e2e/screenshots.spec.ts', 'web/e2e/release-screenshots.spec.ts',
  'web/e2e/runner-negotiation.spec.ts', '.github/workflows/web-ci.yml',
];
const releaseLabInputs = [
  serveCommandInput, 'docs/RELEASE-MEDIA.md', 'docs/templates/release-media-task.md',
];
const homepageInputs = [
  'site/src/pages/index.astro', 'site/src/styles/home.css', 'site/src/content/docs/quick-start.mdx',
  'site/src/content/docs/overview.mdx', 'site/e2e/homepage.spec.ts',
];
const postPublicationInputs = [
  'docs/GUIDE.md', 'site/src/content/docs/getting-started.mdx',
  'site/src/content/docs/concepts.mdx', 'site/src/content/docs/reference/cli.mdx',
  'site/astro.config.mjs', 'site/tests/documentation.test.mjs',
  'site/tests/registry-guidance-assertions.mjs',
  'site/e2e/documentation-links.spec.ts', 'site/e2e/external-interoperability.spec.ts',
  'site/e2e/runner-compatibility.spec.ts',
];
const embeddedTargets = ['darwin_amd64', 'darwin_arm64', 'linux_amd64', 'linux_arm64', 'windows_amd64', 'windows_arm64'];
const embeddedFiles = embeddedTargets.flatMap((target) => [
  `internal/embedded/zcopilot_${target}.go`,
  `internal/embedded/zcopilot_inprocess_${target}.go`,
]);
const embeddedAssets = embeddedFiles.flatMap((path) =>
  [...read(path).matchAll(/^\/\/go:embed (\S+)$/gm)]
    .map((match) => `internal/embedded/${match[1]}`));
const releaseInputs = [
  'version.txt', 'extension.yaml', 'registry.json', 'go.mod', 'CHANGELOG.md',
  'internal/models/schema_version.go', ...embeddedFiles, ...embeddedAssets,
];
const hotfixReleaseNotes = [
  'docs/blog/v0.42.1-hotfix.md',
  'site/src/content/docs/releases/v0-42-1.mdx',
];
function publishedReleaseVersion(changelog, reference) {
  const published = reference.match(/^## Current published standalone release: v(\d+\.\d+\.\d+)\s*$/m)?.[1];
  assert.ok(published, 'the download reference must explicitly identify the published release');
  const entry = changelog.split(/^## /m).find((section) => section.startsWith(`[${published}] - `));
  assert.ok(entry, 'the published version must have a dated changelog entry');
  assert.match(entry, /^\[[\d.]+\] - \d{4}-\d{2}-\d{2}\s*$/m);
  assert.doesNotMatch(entry, /^(?:\*\*)?(?:Hotfix|Release) candidate\b/im, 'a candidate is not a publication record');
  return published;
}
const withoutCode = (text) => text.replace(/^(`{3,}|~{3,})[^\n]*\n[\s\S]*?^\1\s*$/gm, '');
const slug = (text) => text.toLowerCase().replace(/<\/?[a-z][a-z0-9]*(?:\s[^>]*)?>/g, '').replace(/[^\p{L}\p{N}_ -]/gu, '').replace(/ /g, '-');

test('Harbor guide preserves executable workflows and evidence boundaries', () => {
  const guide = read('site/src/content/docs/guides/harbor.mdx');
  assert.match(guide, /```mermaid\nflowchart LR/);
  for (const command of ['waza export harbor', 'harbor run --path', 'waza results import harbor',
    'waza run examples/harbor-run/eval.yaml --engine harbor']) {
    assert.ok(guide.includes(command), `missing workflow: ${command}`);
  }
  const runSource = read('cmd/waza/cmd_run_harbor.go');
  const exportSource = read('cmd/waza/cmd_export.go');
  const importSource = read('cmd/waza/cmd_results_import.go');
  for (const [command, source] of [
    ['waza run', runSource + read('cmd/waza/cmd_run.go')],
    ['waza export harbor', exportSource],
    ['waza results import harbor', importSource],
  ]) {
    for (const block of guide.matchAll(/```bash\n([\s\S]*?)```/g)) {
      const example = block[1].replace(/\\\n\s*/g, ' ');
      if (!example.startsWith(command + ' ')) continue;
      for (const [, flag] of example.matchAll(/--([a-z][a-z-]*)/g)) {
        assert.ok(source.includes(`"${flag}"`), `${command} does not register --${flag}`);
      }
    }
  }
  const matrix = guide.split('## Grader support matrix\n')[1].split('## Limits, credentials, and cleanup\n')[0];
  for (const kind of ['file', 'diff', 'text', 'json_schema', 'code', 'program',
    'action_sequence', 'tool_calls', 'tool_constraint', 'behavior', 'skill_invocation', 'prompt', 'trigger']) {
    assert.ok(matrix.includes(`\`${kind}\``), `missing grader: ${kind}`);
  }
  assert.match(matrix, /--filesystem-programs/);
  assert.match(matrix, /--skip-unsupported/);
  assert.match(matrix, /With `--dataset`, a grader assigned to\s+the verifier is unsupported if its reward is missing/);
  assert.match(matrix, /`WAZA_WORKSPACE_DIR` points to a new\s+empty temporary directory, not the agent's workspace/);
  assert.match(guide, /CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -tags copilot_no_inprocess/);
  assert.match(guide, /--skill \.\/examples\/harbor-export\/skills\/write-report/);
  assert.match(guide, /--context-dir examples\/harbor-export\/fixtures/);
  assert.equal(read('examples/harbor-export/fixtures/input.txt').trim(), 'ready');
  assert.ok(existsSync(resolve(root, 'examples/harbor-export/skills/write-report/SKILL.md')));
  assert.match(read('examples/harbor-run/eval.yaml'), /name: report_exists/);
  assert.match(read('examples/harbor-run/tasks/report.yaml'), /id: write-report/);
  assert.match(read('examples/harbor-run/solutions/write-report/solve.sh'), /report\.json/);
  assert.match(read('site/astro.config.mjs'), /slug: 'guides\/harbor'/);
  for (const path of ['README.md', 'site/src/content/docs/reference/cli.mdx']) {
    assert.ok(read(path).includes('/guides/harbor/'), `${path} must link the guide`);
  }
});

test('CI/CD guide preserves readable punctuation and copyable result labels', () => {
  const guide = read('site/src/content/docs/guides/ci-cd.mdx');
  assert.doesNotMatch(guide, /ΓÇö|Γ£à|Γ¥î|ΓåÆ|\uFFFD/);
  assert.match(guide, /^description: Integrate waza into your CI\/CD pipeline — GitHub Actions, Azure DevOps, GitLab CI, and more\.$/m);
  assert.match(guide, /^### Quick Start — Scaffold with waza init$/m);
  assert.match(guide, /^### Multi-Stage Pipeline: PR → Staging → Production$/m);
  assert.ok(guide.includes('✅ **Passed:** ${results.summary.succeeded}\\n❌ **Failed:** ${results.summary.failed}'));
  const nextSteps = guide.split('\n## Next Steps\n')[1];
  assert.equal(nextSteps?.trim(), [
    '- **[Writing Eval Specs](../eval-yaml/)** — Configure your evaluations',
    '- **[CLI Reference](../../reference/cli/)** — All flags and commands',
    '- **[Graders Guide](../graders/)** — Set up scoring rules',
    '- **[Examples](https://github.com/microsoft/waza/tree/main/examples)** — Real eval setups',
  ].join('\n'));
});

test('init and CI documentation states credential and artifact boundaries', () => {
  for (const path of ['docs/GUIDE.md', 'site/src/content/docs/guides/ci-cd.mdx',
    'site/src/content/docs/reference/cli.mdx']) {
    const text = read(path).replace(/\s+/g, ' ');
    for (const warning of [
      'Program graders and other eval code inherit COPILOT_GITHUB_TOKEN.',
      'Their output can appear in results.json and uploaded artifacts retained for 30 days.',
      'Waza does not redact secrets from these outputs or artifacts.',
      'GitHub log masking does not protect artifacts.',
      'Store WAZA_COPILOT_TOKEN only in a protected waza-agent environment.',
      'destination repository, create this environment and select only the default branch for deployment, require reviewers',
      'verify those settings before adding WAZA_COPILOT_TOKEN.',
      'Where independent approval is required, prevent self-review and disable admin bypass where available.',
      'GitHub auto-creates an unknown referenced environment with no protection rules or secrets.',
      "The workflow's if/ref condition is not the protection boundary: a modified branch workflow can remove it.",
      'Do not define a same-named repository or organization secret.',
      'If the environment secret is missing, GitHub can silently use that broader-scoped secret.',
      "Protection availability depends on the repository's visibility and GitHub plan.",
      'Required reviewers are unavailable for private repositories on GitHub Free, Pro, or Team.',
      'Do not enable the credentialed job if the recommended branch restrictions or required reviewers cannot be configured.',
    ]) {
      assert.ok(text.includes(warning), `${path}: missing ${warning}`);
    }
  }
});

const runnerCommands = [
  'node --test examples/runner/container/test.mjs',
  'node --test examples/runner/container/native-test.mjs examples/runner/container/native-lifecycle.test.mjs',
  'node --test examples/runner/container/native-bundle-test.mjs',
];

function assertRunnerContainerWorkflow(workflow) {
  workflow = workflow.replace(/\r\n/g, '\n');
  for (const path of ['examples/runner/unit.json', 'examples/runner/copilot-unit.json', 'examples/runner/container/**',
    '.github/scripts/testdata/runner-runtime/**', '.github/scripts/testdata/native-bundle-probe/**',
    'cmd/**', 'internal/**', 'web/**', 'schemas/**',
    'go.mod', 'go.sum', 'version.txt', 'docs.go', 'docs/graders/**', '.dockerignore',
    '.github/workflows/docker-ci.yml']) {
    assert.ok(workflow.includes(`'${path}'`), `${path} must trigger container verification`);
  }
  assert.doesNotMatch(workflow, /^  pull_request:/m, 'pull requests reach Docker only through the go-ci container caller');
  assert.match(workflow, /^permissions:\n  contents: read/m);
  const lines = workflow.split('\n');
  const start = lines.indexOf('  runner-reference:');
  assert.notEqual(start, -1, 'real container job exists');
  const end = lines.findIndex((line, index) => index > start && /^  [\w-]+:\s*(?:#.*)?$/.test(line));
  const job = lines.slice(start + 1, end === -1 ? undefined : end).join('\n');
  assert.match(job, /timeout-minutes: 30/);
  assert.match(job, /lfs: true/);
  for (const command of runnerCommands) {
    assert.ok(job.split('\n').includes(`        run: ${command}`), `${command} must execute in the ordinary runner job`);
  }
  assert.doesNotMatch(job, /continue-on-error/);
  for (const [line] of job.matchAll(/^\s+if:.*$/gm)) {
    assert.match(line, /pr_completeness_plan != ''|steps\.receipt\.outcome == 'success'/, 'only completeness receipt steps may be conditional');
  }
}

test('local container conformance is selected by its production build inputs', () => {
  assertRunnerContainerWorkflow(read('.github/workflows/docker-ci.yml'));
  assert.ok(existsSync(resolve(root, 'site/e2e/runner-container.spec.ts')));
  assert.doesNotMatch(read('site/playwright.config.ts'), /testIgnore:.*runner/);
});

test('ordinary runner guard admits CRLF and unrelated neighboring jobs', () => {
  const workflow = read('.github/workflows/docker-ci.yml').replace(/\r\n/g, '\n');
  assertRunnerContainerWorkflow(workflow.replace(/\r?\n/g, '\r\n'));
  assertRunnerContainerWorkflow(`${workflow}\n  unrelated-job:\n    if: false\n    continue-on-error: true\n    steps:\n      - run: ignored\n`);
});

test('ordinary runner guard rejects tolerated, conditional or neighboring required proof', () => {
  const workflow = read('.github/workflows/docker-ci.yml').replace(/\r\n/g, '\n');
  const changed = (from, to) => {
    const mutation = workflow.replace(from, to);
    assert.notEqual(mutation, workflow, 'negative control must change the actual workflow');
    assert.throws(() => assertRunnerContainerWorkflow(mutation));
  };
  changed('  runner-reference:\n', "  runner-reference:\n    if: github.event.action != 'edited'\n");
  changed('  workflow_call:\n', '  pull_request:\n    branches: [main]\n  workflow_call:\n');
  changed('  runner-reference:\n', '  runner-reference:\n    continue-on-error: true\n');
  for (const command of runnerCommands) {
    changed(`        run: ${command}`, `        if: success()\n        run: ${command}`);
    changed(`        run: ${command}`, `        continue-on-error: true\n        run: ${command}`);
    changed(`        run: ${command}`, `        run: missing-proof\n\n  neighboring-job:\n    steps:\n      - name: Borrowed proof\n        run: ${command}`);
  }
});

test('release-only runner publication and public acceptance remain independent fail-closed gates', () => {
  const workflow = read('.github/workflows/publish-runner-reference.yml');
  assert.match(workflow, /^on:\n  workflow_call:/m);
  assert.doesNotMatch(workflow, /workflow_dispatch/);
  assert.doesNotMatch(workflow, /^  (push|pull_request|pull_request_target):/m);
  assert.match(workflow, /packages: write/);
  assert.match(workflow, /linux\/amd64/);
  assert.match(workflow, /skopeo copy --preserve-digests/);
  assert.match(workflow, /runner-image\.oci\.tar/);
  assert.doesNotMatch(workflow, /docker\/build-push-action/);
  const qualification = read('.github/workflows/release-qualification.yml');
  assert.match(qualification, /org\.opencontainers\.image\.revision/);
  assert.match(qualification, /subject-digest: \$\{\{ steps\.image\.outputs\.digest \}\}/);
  const maintainers = read('examples/runner/container/MAINTAINERS.md');
  assert.match(maintainers, /release-tag-only GHCR publisher/);
  assert.match(maintainers, /Publication and\s+public-image acceptance are separate gates/);
  assert.match(maintainers, /anonymous-pull\/provenance\/production-caller acceptance passed on Linux AMD64/);
  assert.match(maintainers, /review was waived for this one publication, not performed/);
  assert.match(maintainers, /permissions are declarations,\s+not proof/);
  assert.match(maintainers, /A successful push\/attestation is not public-image acceptance/);
  assert.match(maintainers, /failed, cancelled or incomplete publisher is not accepted/);
  assert.match(maintainers, /creates signed\s+GitHub provenance and CycloneDX SBOM attestations for the manifest digest/);
  assert.doesNotMatch(maintainers, /spboyer-native-container-integration/);
  assert.match(maintainers, /empty Docker configuration/);
  assert.match(maintainers, /manual-only `\.github\/workflows\/verify-runner-reference\.yml` workflow/);

  const verifier = read('.github/workflows/verify-runner-reference.yml');
  assert.match(verifier, /^on:\n  workflow_dispatch:/m);
  assert.doesNotMatch(verifier, /^  (push|pull_request|pull_request_target):/m);
  assert.match(verifier, /attestations: read/);
  assert.doesNotMatch(verifier, /packages: (read|write)/);
  assert.match(verifier, /node --test examples\/runner\/container\/published-image-test\.mjs/);
  assert.match(verifier, /gh attestation verify/);
  assert.doesNotMatch(verifier, /docker login/);
  const publishedTest = read('examples/runner/container/published-image-test.mjs');
  assert.match(publishedTest, /RepoDigests\.includes\(imageReference\)/);
  assert.match(publishedTest, /org\.opencontainers\.image\.revision/);
  assert.match(publishedTest, /runNamedContainer\(command, mockName/);
  assert.match(publishedTest, /runNamedContainer\(command, nativeName/);
});

test('runner identity fixtures trigger consumer validation and publication without skipping new specs', () => {
  const web = read('.github/workflows/web-ci.yml');
  for (const path of ['internal/runnerunit/**', 'internal/runneridentity/**', 'internal/runnerterminal/**', 'examples/runner/**']) {
    assert.equal(web.split(`'${path}'`).length - 1, 2, `${path} must trigger push and PR filtering`);
  }
  const site = read('.github/workflows/site-ci.yml');
  const deploy = read('.github/workflows/pages.yml');
  for (const path of [
    '.github/workflows/release-qualification.yml',
    '.github/workflows/publish-runner-reference.yml',
    '.github/workflows/verify-runner-reference.yml',
  ]) {
    assert.equal(site.split(`'${path}'`).length - 1, 2,
      `${path} must select both push and PR site documentation checks`);
  }
  for (const path of ['internal/runnerunit/testdata/**', 'internal/runneridentity/testdata/**', 'internal/runnerterminal/testdata/**']) {
    assert.ok(site.includes(`'${path}'`), `${path} must select the site build`);
    assert.ok(deploy.includes(`'${path}'`), `${path} must select publication`);
  }
  for (const workflow of [web, site, deploy]) {
    assert.match(workflow, /^permissions:\n/m);
    assert.match(workflow, /timeout-minutes:/);
  }
  assert.match(web, /playwright test --project=chromium --retries=0/);
  assert.match(site, /npm run test:e2e -- --project=chromium --retries=0/);
  const webUpload = web.match(/- name: Upload dashboard test evidence\n([\s\S]*?)(?=^      - name:)/m)?.[1];
  const siteUpload = site.match(/- name: Upload site test evidence\n([\s\S]*?)(?=^      - name:)/m)?.[1];
  assert.ok(webUpload && siteUpload, 'expected browser evidence upload steps');
  assert.match(webUpload, /path: \|\n {12}web\/test-results\/\n {10}include-hidden-files: true\n {10}if-no-files-found: error\n/);
  assert.doesNotMatch(webUpload, /docs\/images|site\/public\/images|web\/dist/);
  assert.match(siteUpload, /path: site\/test-results\//);
  assert.doesNotMatch(siteUpload, /docs\/images|site\/public\/images|site\/dist/);
  assert.equal(JSON.parse(read('web/package.json')).scripts['refresh:docs-media'],
    'WAZA_REFRESH_DOCS_MEDIA=1 playwright test --project=chromium --retries=0');
  assert.equal(JSON.parse(read('site/package.json')).scripts['refresh:docs-media'],
    'WAZA_REFRESH_DOCS_MEDIA=1 playwright test --project=chromium --retries=0');
  assert.equal(JSON.parse(read('web/package.json')).scripts['prerefresh:docs-media'], 'npm run build');
  assert.equal(JSON.parse(read('site/package.json')).scripts['prerefresh:docs-media'], 'npm run build');
  for (const path of ['web/e2e/screenshots.spec.ts', 'web/e2e/release-screenshots.spec.ts',
    'site/e2e/screenshots.spec.ts']) {
    assert.match(read(path), /test\.skip\(process\.env\.WAZA_REFRESH_DOCS_MEDIA !== ['"]1['"]/);
  }
  assert.match(read('site/src/content/docs/guides/dashboard-lab.mdx'),
    /npm run refresh:docs-media -- e2e\/screenshots\.spec\.ts --grep dashboard-lab/);
  const releaseLinks = read('site/e2e/documentation-links.spec.ts');
  assert.equal((releaseLinks.match(/if \(process\.env\.WAZA_REFRESH_DOCS_MEDIA === '1'\) \{\s+await page\.screenshot/g) ?? []).length, 2,
    'mixed release navigation assertions must not write documentation media in routine tests');
  assert.match(read('web/e2e/runner-negotiation.spec.ts'),
    /if \(outcome === "evaluation_failure" && process\.env\.WAZA_REFRESH_DOCS_MEDIA === "1"\)/,
    'mixed terminal export assertions must not write documentation media in routine tests');
  assert.match(read('web/playwright.config.ts'), /testDir: "\.\/e2e"/);
  assert.match(read('site/playwright.config.ts'), /testDir: '\.\/e2e'/);
  assert.ok(existsSync(resolve(root, 'web/e2e/runner-negotiation.spec.ts')));
  assert.ok(existsSync(resolve(root, 'site/e2e/runner-compatibility.spec.ts')));
  assert.ok(existsSync(resolve(root, 'site/e2e/runner-identities.spec.ts')));
  assert.ok(existsSync(resolve(root, 'site/e2e/runner-terminal.spec.ts')));
  assert.doesNotMatch(read('site/playwright.config.ts'), /testIgnore:.*runner/);
});

function assertMediaSelection(web, site) {
  assert.match(web, /testIgnore: \[\s*\.\.\.\(process\.env\.WAZA_REFRESH_DOCS_MEDIA === "1"\s*\? \[\]\s*: \["\*\*\/screenshots\.spec\.ts", "\*\*\/release-screenshots\.spec\.ts"\]\),\s*\.\.\.\(process\.env\.WAZA_RELEASE_MEDIA_DIR \? \[\] : \["\*\*\/release-media\.spec\.ts"\]\),\s*\]/);
  assert.match(site, /testIgnore: process\.env\.WAZA_REFRESH_DOCS_MEDIA === '1' \? \[\] : \['\*\*\/screenshots\.spec\.ts'\]/);
}

function evaluateWebPlaywright(source, env) {
  const executable = source
    .replace(/^import \{ defineConfig \} from "@playwright\/test";\r?\n/, '')
    .replace('export default defineConfig(', 'return defineConfig(');
  assert.notEqual(executable, source, 'expected a testable Playwright default config');
  return Function('defineConfig', 'process', executable)((config) => config, { env });
}

test('routine browser discovery excludes only media-only specs and refresh restores them', () => {
  const web = read('web/playwright.config.ts');
  const site = read('site/playwright.config.ts');
  assertMediaSelection(web, site);
  for (const file of ['screenshots.spec.ts', 'release-screenshots.spec.ts', 'release-media.spec.ts']) {
    assert.throws(() => assertMediaSelection(web.replace(`"**/${file}"`, '"**/*.spec.ts"'), site));
  }
  assert.throws(() => assertMediaSelection(web, site.replace("'**/screenshots.spec.ts'", "'**/*.spec.ts'")));
  assert.throws(() => assertMediaSelection(web.replace('=== "1"', '!== "1"'), site));
  assert.throws(() => assertMediaSelection(web, site.replace("=== '1'", "!== '1'")));
  const local = evaluateWebPlaywright(web, {});
  const localCapture = evaluateWebPlaywright(web, { WAZA_RELEASE_MEDIA_DIR: '/runner-temp/release-media' });
  const ordinaryCI = evaluateWebPlaywright(web, { CI: 'true' });
  const captureCI = evaluateWebPlaywright(web, { CI: 'true', WAZA_RELEASE_MEDIA_DIR: '/runner-temp/release-media' });
  const emptyCapture = evaluateWebPlaywright(web, { WAZA_RELEASE_MEDIA_DIR: '' });
  assert.equal(local.webServer.reuseExistingServer, true, 'ordinary local runs may reuse port 4173');
  assert.equal(ordinaryCI.webServer.reuseExistingServer, false, 'ordinary CI must retain conflict failure');
  assert.equal(localCapture.webServer.reuseExistingServer, false, 'capture must fail on an existing local port');
  assert.equal(captureCI.webServer.reuseExistingServer, false, 'capture must fail on an existing CI port');
  assert.equal(emptyCapture.webServer.reuseExistingServer, true, 'empty capture input remains ordinary local behavior');
  assert.ok(local.testIgnore.includes('**/release-media.spec.ts'));
  assert.ok(ordinaryCI.testIgnore.includes('**/release-media.spec.ts'));
  assert.ok(emptyCapture.testIgnore.includes('**/release-media.spec.ts'));
  assert.ok(!localCapture.testIgnore.includes('**/release-media.spec.ts'));
  assert.ok(!captureCI.testIgnore.includes('**/release-media.spec.ts'));
});

test('hosted dashboard CI explicitly selects the screenshot journey and verifies its execution report', () => {
  const workflow = read('.github/workflows/web-ci.yml').replace(/\r\n?/g, '\n');
  const smoke = workflow.match(/- name: Smoke release-media screenshot journey\n([\s\S]*?)(?=^      - name:)/m)?.[1];
  const discovery = workflow.match(/- name: Discover dashboard tests without execution\n([\s\S]*?)(?=^      - name:)/m)?.[1];
  const ordinary = workflow.match(/- name: Test dashboard\n([\s\S]*?)(?=^      - name:)/m)?.[1];
  assert.ok(smoke && discovery && ordinary, 'ordinary and explicit dashboard browser steps must exist');
  assert.match(smoke, /id: release-media/);
  assert.match(smoke, /WAZA_RELEASE_MEDIA_DIR: \$\{\{ runner\.temp \}\}\/dashboard-release-media/);
  assert.match(smoke, /PLAYWRIGHT_JSON_OUTPUT_NAME: \$\{\{ runner\.temp \}\}\/dashboard-release-media-report\.json/);
  assert.match(smoke, /playwright test e2e\/release-media\.spec\.ts --project=chromium --retries=0 --workers=1/);
  const grep = smoke.match(/--grep '([^']+)'/)?.[1];
  assert.ok(grep, 'release-media smoke must expose its production selector');
  const screenshotTitle = 'screenshots: Lab opt-in boundaries, lineage, lifecycle, checkpoint resume and evidence';
  const combined = (file, title) => ['', 'chromium', file, title].join(' ');
  const selects = (file, title) => new RegExp(grep, 'gi').test(combined(file, title));
  assert.equal(selects('release-media.spec.ts', screenshotTitle), true);
  for (const title of [
    'video: retries, lineage and lifecycle',
    'video: checkpoint resume',
    'video: evidence states in aggregates',
    `${screenshotTitle} extra`,
    `near-miss ${screenshotTitle}`,
    `prefix ${screenshotTitle}`,
  ]) {
    assert.equal(selects('release-media.spec.ts', title), false, title);
  }
  assert.equal(selects('release-media-near-miss.spec.ts', screenshotTitle), false,
    'same title in a near-miss file is rejected');
  const oldGrep = '(^| › )screenshots: Lab opt-in boundaries, lineage, lifecycle, checkpoint resume and evidence$';
  assert.equal(new RegExp(oldGrep, 'gi').test(combined('release-media.spec.ts', screenshotTitle)), false,
    'old separator-based grep must select zero real Playwright inputs');
  assert.match(smoke, /--output="\$\{\{ runner\.temp \}\}\/dashboard-release-media-test-results"/);
  assert.match(smoke, /pr-completeness\.cjs verify-browser dashboard release_media "\$RUNNER_TEMP\/dashboard-release-media-report\.json"/);
  assert.doesNotMatch(smoke, /npm run release:media|docs\/images|site\/public\/images/);
  assert.match(read('web/playwright.config.ts'), /video: "off"/);
  assert.doesNotMatch(discovery, /release-media\.spec\.ts|WAZA_RELEASE_MEDIA_DIR/);
  assert.doesNotMatch(ordinary, /release-media\.spec\.ts|WAZA_RELEASE_MEDIA_DIR/);
  const spec = read('web/e2e/release-media.spec.ts');
  assert.ok(spec.includes('test("screenshots: Lab opt-in boundaries, lineage, lifecycle, checkpoint resume and evidence"'));
  assert.ok(spec.includes('test("video: retries, lineage and lifecycle"'));
  assert.ok(spec.includes('test("video: checkpoint resume"'));
});

function anchors(text) {
  const ids = new Set();
  const counts = new Map();
  for (const [, heading] of withoutCode(text).matchAll(/^#{1,6} (.+?)(?: +#+)?$/gm)) {
    const id = slug(heading);
    const count = counts.get(id) ?? 0;
    ids.add(count ? `${id}-${count}` : id);
    counts.set(id, count + 1);
  }
  for (const [, id] of text.matchAll(/\bid=["']([^"']+)["']/g)) ids.add(id);
  return ids;
}

function markdownFiles(directory) {
  return readdirSync(directory, { withFileTypes: true }).flatMap((entry) => {
    const path = resolve(directory, entry.name);
    return entry.isDirectory() ? markdownFiles(path) : /\.(md|mdx)$/.test(path) ? [path] : [];
  });
}

test('public repository Markdown targets and exact heading anchors resolve', () => {
  const files = [
    resolve(root, 'README.md'),
    ...readdirSync(resolve(root, 'docs')).filter((name) => name.endsWith('.md')).map((name) => resolve(root, 'docs', name)),
    ...markdownFiles(resolve(root, 'docs/graders')),
  ];
  const failures = [];
  for (const file of files) {
    for (const [, target] of withoutCode(readFileSync(file, 'utf8')).matchAll(/!?\[[^\]]*\]\(([^)\s]+)(?:\s+"[^"]*")?\)/g)) {
      if (/^(?:[a-z][a-z\d+.-]*:|\/\/|\/)/i.test(target)) continue;
      const [path, fragment] = target.split('#');
      const destination = path ? resolve(dirname(file), decodeURIComponent(path)) : file;
      if (!existsSync(destination)) failures.push(`${file}: missing ${target}`);
      else if (fragment && ['.md', '.mdx'].includes(extname(destination)) &&
        !anchors(readFileSync(destination, 'utf8')).has(decodeURIComponent(fragment))) {
        failures.push(`${file}: missing anchor ${target}`);
      } else if (!statSync(destination).isFile() && fragment) failures.push(`${file}: directory anchor ${target}`);
    }
  }
  assert.deepEqual(failures, []);
});

test('catalogs enumerate exactly the native enum and schema kinds', () => {
  const native = [...read(catalogInputs.native).matchAll(/GraderKind\s*=\s*"([^"]+)"/g)].map((m) => m[1]).sort();
  assert.equal(native.length, 13);
  const schema = JSON.parse(read(catalogInputs.schema));
  const findEnum = (node) => {
    if (!node || typeof node !== 'object') return [];
    return [...(Array.isArray(node.enum) && node.enum.includes('tool_constraint') ? [node.enum] : []),
      ...Object.values(node).flatMap(findEnum)];
  };
  assert.ok(findEnum(schema).some((kinds) => JSON.stringify([...kinds].sort()) === JSON.stringify(native)));
  for (const path of catalogInputs.catalogs) {
    const kinds = path === 'README.md'
      ? [...read(path).split('### Available Grader Types')[1].split('## Documentation')[0].matchAll(/^\| `([a-z_]+)`/gm)].map((m) => m[1])
      : [...read(path).split('## At a glance')[1].split('\n---')[0].matchAll(/^\|.*?\|\s*`([a-z_]+)`\s*\|/gm)].map((m) => m[1]);
    assert.deepEqual([...kinds].sort(), native, path);
  }
});

const lineEndingVariants = (text) => {
  const lf = text.replace(/\r\n?/g, '\n');
  return [['LF', lf], ['CRLF', lf.replace(/\n/g, '\r\n')]];
};

function replaceWorkflowText(workflow, oldText, replacement, message) {
  const newline = workflow.includes('\r\n') ? '\r\n' : '\n';
  const mutated = workflow.replace(oldText.replace(/\n/g, newline), replacement.replace(/\n/g, newline));
  assert.notEqual(mutated, workflow, message);
  return mutated;
}

function assertSiteDiscovery(workflow, inputs) {
  workflow = workflow.replace(/\r\n?/g, '\n');
  const push = workflow.match(/^  push:\n([\s\S]*?)(?=^  workflow_call:)/m)?.[1];
  const site = workflow.match(/^            site:\n([\s\S]*?)(?=^            examples:)/m)?.[1];
  assert.ok(push && site, 'expected workflow event/filter blocks must exist');
  assert.match(push, /branches: \[main\]/);
  assert.doesNotMatch(workflow, /^  pull_request:/m, 'PR site checks run only through the Go completeness caller');
  const paths = (block) => [...block.matchAll(/^\s+- '([^'\n]+)'$/gm)].map((match) => match[1]);
  const matches = (pattern, path) => pattern.endsWith('/**')
    ? path.startsWith(pattern.slice(0, -2)) : pattern === path;
  for (const input of inputs) {
    assert.ok(paths(site).some((pattern) => matches(pattern, input)), `${input}: PR site filter excludes documentation input`);
    assert.ok(paths(push).some((pattern) => matches(pattern, input)), `${input}: main push gate excludes documentation input`);
  }
  assert.ok(!paths(site).some((pattern) => matches(pattern, 'internal/cache/cache.go')), 'unrelated Go code must not select the PR site build');
  for (const input of ['AGENTS.md', '.docs/README.md', '.docs/build_deck.py']) {
    assert.ok(!paths(site).some((pattern) => matches(pattern, input)), `${input}: unrelated input must not select the PR site build`);
    assert.ok(!paths(push).some((pattern) => matches(pattern, input)), `${input}: unrelated input must not select the main push workflow`);
  }
  const build = workflow.match(/^      - name: Build site\n([\s\S]*?)(?=^      - name:)/m)?.[1];
  assert.ok(build, 'site build step must exist');
  assert.match(build, /if: needs\.changes\.outputs\.site == 'true' \|\| github\.event_name == 'push'/);
  assert.match(build, /run: cd site && npm run build/);
  const scripts = JSON.parse(read('site/package.json')).scripts;
  assert.equal(scripts.prebuild, 'npm run test:docs');
  assert.equal(scripts['test:docs'], 'node --test tests/documentation.test.mjs tests/install-cracktro.test.mjs');
}

test('every catalog, release, homepage, Docker and dashboard media input enables PR site checks and the main push workflow', () => {
  for (const [, workflow] of lineEndingVariants(read('.github/workflows/site-ci.yml'))) {
    assertSiteDiscovery(workflow,
      [...Object.values(catalogInputs).flat(), ...releaseInputs, ...hotfixReleaseNotes,
        'site/src/content/docs/reference/releases.mdx', ...postPublicationInputs, ...homepageInputs, ...dashboardMediaInputs,
        '.github/workflows/docker-ci.yml', ...releaseLabInputs, ...harborCommandInputs, ...harborSampleInputs]);
  }
});

test('release manifest discovery rejects omission from either production selector', () => {
  const input = 'extension.yaml';
  for (const [lineEnding, workflow] of lineEndingVariants(read('.github/workflows/site-ci.yml'))) {
    assertSiteDiscovery(workflow, [input]);
    for (const [selector, line, diagnostic] of [
      ['PR site filter', `              - '${input}'\n`, /PR site filter excludes documentation input/],
      ['main push', `      - '${input}'\n`, /main push gate excludes documentation input/],
    ]) {
      const message = `${lineEnding}: ${selector}`;
      const mutated = replaceWorkflowText(workflow, line, '', `${message} mutation must remove the actual selector`);
      assert.throws(() => assertSiteDiscovery(mutated, [input]), diagnostic, message);
    }
  }
});

test('talk installer changes select their regression suite and selector omissions fail closed', () => {
  const input = 'skills/waza-talk/scripts/install-cracktro.mjs';
  for (const [lineEnding, workflow] of lineEndingVariants(read('.github/workflows/site-ci.yml'))) {
    assertSiteDiscovery(workflow, [input]);
    for (const [selector, line, diagnostic] of [
      ['PR site filter', `              - '${input}'\n`, /PR site filter excludes documentation input/],
      ['main push', `      - '${input}'\n`, /main push gate excludes documentation input/],
    ]) {
      const message = `${lineEnding}: ${selector}`;
      const mutated = replaceWorkflowText(workflow, line, '', `${message} must remove the actual selector`);
      assert.throws(() => assertSiteDiscovery(mutated, [input]), diagnostic, message);
    }
  }
});

test('dashboard media guard discovery rejects removal from either production selector', () => {
  for (const [lineEnding, workflow] of lineEndingVariants(read('.github/workflows/site-ci.yml'))) {
    assertSiteDiscovery(workflow, dashboardMediaInputs);
    const normalized = workflow.replace(/\r\n?/g, '\n');
    const push = normalized.match(/^  push:\n([\s\S]*?)(?=^  workflow_call:)/m)?.[1];
    const site = normalized.match(/^            site:\n([\s\S]*?)(?=^            examples:)/m)?.[1];
    assert.ok(push && site, `${lineEnding}: production site selectors must exist`);
    assert.doesNotMatch(site, /'web\/\*\*'/, 'unrelated dashboard changes must not select Site guards');
    for (const input of dashboardMediaInputs) {
      const pushSelector = input.startsWith('web/') ? 'web/**' : input;
      for (const [selector, line, diagnostic] of [
        ['PR site filter', `              - '${input}'\n`, /PR site filter excludes documentation input/],
        ['main push', `      - '${pushSelector}'\n`,
          /main push gate excludes documentation input/],
      ]) {
        const message = `${lineEnding}: ${input}: ${selector}`;
        const mutated = replaceWorkflowText(workflow, line, '', `${message} mutation must remove the actual selector`);
        const mutatedNormalized = mutated.replace(/\r\n?/g, '\n');
        const mutatedPush = mutatedNormalized.match(/^  push:\n([\s\S]*?)(?=^  workflow_call:)/m)?.[1];
        const mutatedSite = mutatedNormalized.match(/^            site:\n([\s\S]*?)(?=^            examples:)/m)?.[1];
        assert.ok(mutatedPush && mutatedSite, `${message}: selector blocks must remain intact`);
        if (selector === 'PR site filter') {
          assert.match(mutatedPush, new RegExp(`^      - '${pushSelector.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')}'$`, 'm'),
            `${message}: push selector must remain intact`);
          assert.doesNotMatch(mutatedSite, new RegExp(`^\\s+- '${input.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')}'$`, 'm'),
            `${message}: exact PR leaf must be removed`);
        } else {
          assert.match(mutatedSite, new RegExp(`^\\s+- '${input.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')}'$`, 'm'),
            `${message}: exact PR leaf must remain intact`);
          assert.doesNotMatch(mutatedPush, new RegExp(`^      - '${pushSelector.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')}'$`, 'm'),
            `${message}: push selector must be removed`);
        }
        assert.throws(() => assertSiteDiscovery(mutated, [input]), diagnostic, message);
      }
    }
  }
});

test('Lab command and release-media documentation inputs select site checks and selector omissions fail closed', () => {
  for (const [lineEnding, workflow] of lineEndingVariants(read('.github/workflows/site-ci.yml'))) {
    assertSiteDiscovery(workflow, releaseLabInputs);
    const normalized = workflow.replace(/\r\n?/g, '\n');
    const site = normalized.match(/^            site:\n([\s\S]*?)(?=^            examples:)/m)?.[1];
    assert.ok(site, `${lineEnding}: PR site filter must exist`);
    for (const input of [serveCommandInput]) {
      assert.ok(site.includes(`'${input}'`), `${lineEnding}: ${input}: PR site selector must be exact`);
    }
    assert.doesNotMatch(site, /'(?:cmd\/\*\*|cmd\/waza\/\*\*)'/,
      'unrelated commands must not select site checks');
    assert.doesNotMatch(site, /'web\/\*\*'/, 'unrelated dashboard paths must not select the site guard');
    for (const [input, filter, push] of [
      [serveCommandInput, serveCommandInput, 'cmd/waza/**'],
      ['docs/RELEASE-MEDIA.md', 'docs/**', 'docs/**'],
      ['docs/templates/release-media-task.md', 'docs/**', 'docs/**'],
    ]) {
      for (const [selector, line, diagnostic] of [
        ['PR site filter', `              - '${filter}'\n`, /PR site filter excludes documentation input/],
        ['main push', `      - '${push}'\n`, /main push gate excludes documentation input/],
      ]) {
        const message = `${lineEnding}: ${input}: ${selector}`;
        const mutated = replaceWorkflowText(workflow, line, '', `${message} mutation must remove the actual selector`);
        assert.throws(() => assertSiteDiscovery(mutated, [input]), diagnostic, message);
      }
    }
    const exactPush = replaceWorkflowText(
      workflow, "      - 'cmd/waza/**'\n", `      - '${serveCommandInput}'\n`,
      `${lineEnding}: alternative push selector must change the actual workflow`);
    assertSiteDiscovery(exactPush, [serveCommandInput]);
  }
});

test('Harbor documentation dependencies select site checks and omissions fail closed', () => {
  for (const [lineEnding, workflow] of lineEndingVariants(read('.github/workflows/site-ci.yml'))) {
    assertSiteDiscovery(workflow, [...harborCommandInputs, ...harborSampleInputs]);
    for (const input of [...harborCommandInputs, ...harborSampleInputs]) {
      const sampleRoot = input.startsWith('examples/harbor-run/') ? 'examples/harbor-run/**'
        : 'examples/harbor-export/**';
      const filter = input.startsWith('cmd/') ? input : sampleRoot;
      for (const [selector, line, diagnostic] of [
        ['PR site filter', `              - '${filter}'\n`, /PR site filter excludes documentation input/],
        ['main push', `      - '${input.startsWith('cmd/') ? 'cmd/waza/**' : sampleRoot}'\n`,
          /main push gate excludes documentation input/],
      ]) {
        const message = `${lineEnding}: ${input}: ${selector}`;
        const mutated = replaceWorkflowText(
          workflow, line, '', `${message} mutation must remove the actual selector`);
        assert.throws(() => assertSiteDiscovery(mutated, [input]), diagnostic, message);
      }
    }
  }
});

test('Docker guard discovery rejects removal from either production site selector', () => {
  const workflow = read('.github/workflows/site-ci.yml');
  const input = '.github/workflows/docker-ci.yml';
  for (const [selector, line, diagnostic] of [
    ['push', `      - '${input}'\n`, /main push gate excludes documentation input/],
    ['PR site filter', `              - '${input}'\n`, /PR site filter excludes documentation input/],
  ]) {
    const mutated = workflow.replace(line, '');
    assert.notEqual(mutated, workflow, `${selector} mutation must remove the actual selector`);
    assert.throws(() => assertSiteDiscovery(mutated, [input]), diagnostic, selector);
  }
});

function assertInteropExampleDiscovery(workflow) {
  const push = workflow.match(/^  push:\n([\s\S]*?)(?=^  workflow_call:)/m)?.[1];
  const examples = workflow.match(/^            examples:\n([\s\S]*?)(?=^      - name:)/m)?.[1];
  for (const [name, block] of [['main push gate', push], ['PR examples filter', examples]]) {
    assert.ok(block, `${name} must exist`);
    const patterns = [...block.matchAll(/^\s+- '([^'\n]+)'$/gm)].map((match) => match[1]);
    assert.ok(patterns.includes('examples/interop/**'), `${name} must select script-only interop changes`);
  }
  assert.match(workflow, /examples: \$\{\{ steps\.scope\.outputs\.examples \|\| steps\.filter\.outputs\.examples \}\}/);
  assert.match(workflow, /if: needs\.changes\.outputs\.examples == 'true' \|\| github\.event_name == 'push'/);
}

function assertSiteParallelChecks(workflow) {
  const jobs = Object.fromEntries([...workflow.matchAll(/^  (changes|build|examples):\n([\s\S]*?)(?=^  [a-z][a-z-]*:\n|$(?![\s\S]))/gm)]
    .map((match) => [match[1], match[2]]));
  assert.ok(jobs.changes, 'short change detection prerequisite must exist');
  assert.match(jobs.changes, /timeout-minutes: 5/);
  assert.doesNotMatch(jobs.changes, /^\s+needs:/m, 'change detection must run independently');
  assert.match(jobs.changes, /site: \$\{\{ steps\.scope\.outputs\.site \|\| steps\.filter\.outputs\.site \}\}/, 'site output must bind to actual filter');
  assert.match(jobs.changes, /examples: \$\{\{ steps\.scope\.outputs\.examples \|\| steps\.filter\.outputs\.examples \}\}/);
  assert.match(jobs.changes, /uses: dorny\/paths-filter@/);
  const scope = '      - name: Use completeness plan scope\n        id: scope\n        if: inputs.pr_completeness_plan != \'\'\n' +
    '        env:\n          SITE_SELECTED: ${{ inputs.site }}\n          EXAMPLES_SELECTED: ${{ inputs.examples }}\n' +
    '        run: printf \'site=%s\\nexamples=%s\\n\' "$SITE_SELECTED" "$EXAMPLES_SELECTED" >> "$GITHUB_OUTPUT"\n';
  assert.ok(jobs.changes.includes(scope), 'completeness scope must only forward caller-selected applicability');
  assert.doesNotMatch(jobs.changes.replace(scope, ''), /^\s+(?:-\s+)?run:/m, 'change detection must not execute browser or example work');
  for (const [id, name] of [['build', 'Build site'], ['examples', 'Offline documentation examples']]) {
    assert.ok(jobs[id], `${id} job must exist`);
    assert.match(jobs[id], /^\s+needs: \[changes\]$/m, `${id} must depend only on successful change detection`);
    assert.match(jobs[id], new RegExp(`^    name: ${name}$`, 'm'), 'required check names must stay stable');
    assert.doesNotMatch(jobs[id], /^    if:.*always\(\)/m, 'workflow cancellation must not enable validation');
  }
  assert.match(jobs.build, /^    if: \$\{\{ !cancelled\(\) \}\}$/m, 'required Build site check must run after failed detection');
  assert.match(jobs.build, /CHANGES_RESULT: \$\{\{ needs\.changes\.result \}\}/);
  assert.match(jobs.build, /run: test "\$CHANGES_RESULT" = success/, 'required site check must reject failed or skipped change detection');
  assert.match(jobs.build, /if: needs\.changes\.outputs\.site == 'true' \|\| github\.event_name == 'push'/);
  assert.match(jobs.examples, /if: needs\.changes\.outputs\.examples == 'true' \|\| github\.event_name == 'push'/,
    'examples condition must consume short prerequisite output');
}

test('site browser checks and offline examples wait only for short change detection', () => {
  const workflow = read('.github/workflows/site-ci.yml');
  assertSiteParallelChecks(workflow);
  for (const [old, replacement, diagnostic] of [
    ['    needs: [changes]\n    if: needs.changes.outputs.examples',
      '    needs: [build]\n    if: needs.changes.outputs.examples', /examples must depend only/],
    ['    needs: [changes]\n    if: ${{ !cancelled() }}',
      '    needs: [changes, examples]\n    if: ${{ !cancelled() }}', /build must depend only/],
    ['    timeout-minutes: 5', '    timeout-minutes: 15', /timeout-minutes: 5/],
    ['      - name: Detect site changes\n',
      '      - run: npm --prefix site run build\n\n      - name: Detect site changes\n',
      /change detection must not execute/],
    ['site: ${{ steps.scope.outputs.site || steps.filter.outputs.site }}', "site: 'true'", /site output must bind/],
    ["if: needs.changes.outputs.examples == 'true' || github.event_name == 'push'",
      "if: needs.build.outputs.examples == 'true' || github.event_name == 'push'", /examples condition must consume/],
    ['run: test "$CHANGES_RESULT" = success', 'run: echo ignored', /required site check must reject/],
  ]) {
    const mutated = workflow.replace(old, replacement);
    assert.notEqual(mutated, workflow, 'mutation must change actual workflow scheduling or output');
    assert.throws(() => assertSiteParallelChecks(mutated), diagnostic);
  }
});

test('interop script-only changes select executable controls and selector removal fails closed', () => {
  const workflow = read('.github/workflows/site-ci.yml');
  assertInteropExampleDiscovery(workflow);
  for (const [line, diagnostic] of [
    ["      - 'examples/interop/**'\n", /main push gate must select script-only interop changes/],
    ["              - 'examples/interop/**'\n", /PR examples filter must select script-only interop changes/],
  ]) {
    const mutated = workflow.replace(line, '');
    assert.notEqual(mutated, workflow, 'mutation must remove the actual selector');
    assert.throws(() => assertInteropExampleDiscovery(mutated), diagnostic);
  }
});

test('site validation and deployment pin a supported Astro Node runtime', () => {
  const lock = JSON.parse(read('site/package-lock.json'));
  assert.match(lock.packages['node_modules/astro'].engines.node, />=22\.23\.4/);
  for (const path of ['.github/workflows/site-ci.yml', '.github/workflows/pages.yml']) {
    const versions = [...read(path).matchAll(/node-version: '([^']+)'/g)].map((match) => match[1]);
    assert.ok(versions.length > 0, `${path}: expected an explicit Node version`);
    for (const version of versions) {
      assert.equal(version, '24', `${path}: keep site CI and deployment on the supported Node major`);
    }
  }
  assert.match(read('site/README.md'), /Node\.js 22\.23\.4\+ \(22\.x\)/);
  assert.match(read('site/README.md'), /Pages workflows use Node\.js 24/);
});

test('source development prerequisites agree with the locked frontend engines', () => {
  const site = JSON.parse(read('site/package-lock.json')).packages;
  const web = JSON.parse(read('web/package-lock.json')).packages;
  assert.equal(site['node_modules/astro'].engines.node, '>=22.23.4');
  assert.equal(site['node_modules/astro'].engines.npm, '>=9.6.5');
  assert.equal(web['node_modules/eslint'].engines.node, '^20.19.0 || ^22.13.0 || >=24');
  assert.equal(web['node_modules/vite'].engines.node, '^20.19.0 || >=22.12.0');
  for (const path of [
    'README.md', 'docs/GUIDE.md', 'site/src/content/docs/getting-started.mdx',
    'site/src/content/docs/quick-start.mdx', 'site/src/content/docs/about.mdx',
    'site/src/content/docs/reference/releases.mdx', 'site/src/content/docs/guides/ci-cd.mdx',
  ]) {
    const text = read(path);
    assert.match(text, /Node(?:\.js)? 22\.23\.4\+/, `${path}: document the shared Node 22 minimum`);
    assert.match(text, /npm 9\.6\.5\+/, `${path}: document the site npm minimum`);
  }
});

test('onboarding and active grader docs reject obsolete example contracts', () => {
  const paths = ['README.md', 'docs/GETTING-STARTED.md', 'docs/TUTORIAL.md',
    ...markdownFiles(resolve(root, 'docs/graders')),
    ...markdownFiles(resolve(root, 'site/src/content/docs'))];
  for (const path of paths) {
    const text = read(path);
    assert.doesNotMatch(text, /^\s*-?\s*type:\s*(?:llm|script|llm_comparison|regex|keyword|trigger_tests)\s*$/m, path);
  }
  for (const path of ['site/src/pages/index.astro', 'site/src/content/docs/overview.mdx', 'site/src/content/docs/getting-started.mdx', 'docs/GETTING-STARTED.md']) {
    assert.doesNotMatch(read(path), /^\s+pattern:/m, path);
  }
  const registry = JSON.parse(read('registry.json'));
  for (const version of registry.extensions[0].versions) {
    for (const example of version.examples) assert.doesNotMatch(example.usage, /--interactive/);
  }
});

test('source build and safety boundary examples stay explicit', () => {
  for (const path of ['README.md', 'docs/GUIDE.md', 'site/src/content/docs/quick-start.mdx',
    'site/src/content/docs/getting-started.mdx', 'site/src/content/docs/guides/ci-cd.mdx']) {
    const text = read(path);
    assert.match(text, /git lfs install[\s\S]*git lfs pull[\s\S]*make build/, path);
    assert.doesNotMatch(text, /^go build -o waza/m, path);
  }
  for (const path of ['docs/CONTROLLED-COMPARISONS.md', 'site/src/content/docs/guides/controlled-comparisons.mdx']) {
    assert.doesNotMatch(read(path), /do not currently produce|producer integration remains deferred/);
    assert.match(read(path), /Run without snapshot/);
    assert.match(read(path), /Run with `--snapshot`/);
  }
});

test('adversarial command fences separate offline smoke from prerequisite-gated real execution', () => {
  const guide = read('site/src/content/docs/guides/adversarial.mdx');
  const fences = [...guide.matchAll(/^```[^\n]*\n([\s\S]*?)^```/gm)];
  assert.ok(fences.length > 0);
  assert.match(fences[0][1], /waza adversarial --engine mock/);
  assert.doesNotMatch(fences[0][1], /copilot-sdk|cd skills\//, 'first copyable block must remain offline only');
  const prerequisites = ['skill-binding fix', '`v0.38.10`',
    'SDK authentication and usage prerequisites', 'standalone CLI login',
    'model access', 'approved runtime/tool permissions', 'Real runs may incur model costs'];
  let realFences = 0;
  for (const fence of fences) {
    const commands = [...fence[1].matchAll(/^\s*(?:run:\s*)?(waza adversarial [^\n]+)$/gm)].map((match) => match[1]);
    for (const command of commands) {
      assert.equal([...command.matchAll(/--engine (\S+)/g)].length, 1, `explicit, unambiguous engine required: ${command}`);
      assert.match(command, /--engine (?:mock|copilot-sdk)(?:\s|$)/);
    }
    const real = /--engine copilot-sdk|executor:\s*copilot-sdk/.test(fence[1]);
    if (!real) continue;
    realFences++;
    assert.doesNotMatch(fence[1], /--engine mock|executor:\s*mock/, 'one fence must not mix offline and real execution');
    for (const prerequisite of prerequisites) {
      const position = guide.indexOf(prerequisite);
      assert.ok(position >= 0 && position < fence.index, `${prerequisite} must precede every real-engine fence`);
    }
    for (const command of commands) assert.match(command, /--skill my-skill/);
  }
  assert.equal(realFences, 1, 'keep real execution in one separate, prerequisite-gated block');
  assert.match(guide, /harness only, not the changed\nskill's safety/);
  assert.match(guide, /expected negative harness control/);
});

test('executable documentation controls have a maintained real-asset CI entrypoint', () => {
  const workflow = read('.github/workflows/site-ci.yml');
  assert.match(workflow, /name: Offline documentation examples/);
  assert.match(workflow, /lfs: true/);
  assert.match(workflow, /run: make build/);
  assert.match(workflow, /WAZA_BIN="\$GITHUB_WORKSPACE\/waza" npm --prefix site run test:examples/);
  assert.match(workflow, /COPILOT_CLI_PATH: \$\{\{ github.workspace \}\}/);
});

test('adversarial replay example identifies the baseline before its comparison', () => {
  const examples = [...read('site/src/content/docs/guides/adversarial.mdx')
    .matchAll(/`(waza replay [^`\n]+)`/g)].map((match) => match[1]);
  assert.deepEqual(examples, ['waza replay before.json --bisect after.json']);
});

test('concepts distinguish repeated trials from discarded retry outputs', () => {
  const concepts = read('site/src/content/docs/concepts.mdx').replaceAll('**', '').replace(/\s+/g, ' ');
  assert.doesNotMatch(concepts, /final success does not erase earlier failures/i, 'ordinary results do not preserve earlier failed attempts');
  assert.match(concepts, /Independently repeated trials produce separate run results \(`trials_per_task`\)/);
  assert.match(concepts, /final attempt's response, grader verdicts and status/);
  assert.match(concepts, /attempt count \(`attempts`\)/);
  assert.match(concepts, /Earlier attempt outputs and verdicts are not retained in that trial's result/);
  assert.match(concepts, /`prior_attempts: not_preserved`/);
  assert.match(concepts, /reported usage from discarded attempts/);
  assert.match(concepts, /An individual snapshot is not a complete retry history/);
});

test('release articles are linked from Releases and retain their existing screenshot assets', () => {
  for (const slug of ['v0-42-8', 'v0-42-7', 'v0-42-6', 'v0-42-5', 'v0-42-4', 'v0-42-0', 'v0-41-0', 'v0-40-1', 'v0-40-0', 'v0-39-0', 'dashboard-lab']) {
    const article = read(`site/src/content/docs/releases/${slug}.mdx`);
    if (slug !== 'v0-42-4') {
      assert.ok(read('site/astro.config.mjs').includes(`slug: 'releases/${slug}'`));
    }
    assert.ok(read('site/src/content/docs/reference/releases.mdx').includes(`](../../releases/${slug}/)`));
    const screenshots = [...article.matchAll(/<ZoomImage src="([^"]+)" alt="([^"]+)" \/>/g)];
    assert.equal(screenshots.length, /^v0-(?:40|41|42)-/.test(slug) ? 0 : 3, slug);
    for (const [, source] of screenshots) {
      assert.match(source, /^\/images\/.+\.png$/);
      assert.ok(existsSync(resolve(root, `site/public${source}`)), `missing release screenshot: ${source}`);
    }
    assert.doesNotMatch(article, /\]\(\.\.?\/[^)]*CHANGELOG\.md/);
  }
  const article = read('site/src/content/docs/releases/v0-39-0.mdx');
  assert.match(article, /^title: "Waza v0\.39\.0:/m);
  assert.match(article, /Synthetic demo screenshot, not production telemetry/);
  assert.match(article, /Fixture-backed native-profile view/);
});

test('v0.42.6 release metadata preserves the published v0.42.5 download boundary', () => {
  const article = read('site/src/content/docs/releases/v0-42-6.mdx').replace(/\s+/g, ' ');
  const reference = read('site/src/content/docs/reference/releases.mdx');
  const changelog = read('CHANGELOG.md');
  const sidebar = read('site/astro.config.mjs');
  const entry = changelog.replace(/\r\n/g, '\n')
    .split(/^## \[0\.42\.6\] - \d{4}-\d{2}-\d{2}$/m)[1]?.split('\n## [')[0] ?? '';
  const blog = read('docs/blog/v0.42.6-junit-reports.md').replace(/\s+/g, ' ');

  assert.ok(entry, 'CHANGELOG must contain a dated 0.42.6 entry');
  for (const text of [entry, article, blog]) {
    assert.match(text, /c63dc2efcc545063297347a1e1e3052a6f878337/);
    assert.match(text, /19fc8933ba3e5204cf659fa5abdfc17ee0e626b4/);
    assert.match(text, /#1253|issues\/1253/);
    assert.match(text, /#1254|issues\/1254/);
  }
  assert.match(article, /Patch release, December 17, 2026/);
  assert.doesNotMatch(article, /\b(?:candidate|pending)\b/i);
  for (const path of ['README.md', 'docs/GUIDE.md', 'site/src/content/docs/guides/ci-cd.mdx',
    'site/src/content/docs/reference/cli.mdx']) {
    const doc = read(path).replace(/\s+/g, ' ');
    assert.doesNotMatch(doc, /planned for v0\.42\.6|unreleased after v0\.42\.5/, path);
    assert.match(doc, /introduced in v0\.42\.6/, path);
  }
  assert.match(reference, /v0\.42\.6: complete JUnit reports and grading parity/);
  assert.match(reference, /Current published standalone release: v0\.42\.5/);
  assert.match(sidebar, /Waza v0\.42\.6.*releases\/v0-42-6/);
  assert.equal(publishedReleaseVersion(changelog, reference), '0.42.5');
});

test('v0.42.7 release metadata ships the missing azd extension and keeps the download boundary', () => {
  const article = read('site/src/content/docs/releases/v0-42-7.mdx').replace(/\s+/g, ' ');
  const reference = read('site/src/content/docs/reference/releases.mdx');
  const changelog = read('CHANGELOG.md');
  const entry = changelog.replace(/\r\n/g, '\n')
    .split(/^## \[0\.42\.7\] - \d{4}-\d{2}-\d{2}$/m)[1]?.split('\n## [')[0].replace(/\s+/g, ' ') ?? '';

  assert.ok(entry, 'CHANGELOG must contain a dated 0.42.7 entry');
  for (const text of [entry, article]) {
    assert.match(text, /a9df9c4826084270c78eda0a7ba97b22ed38fb16/);
    assert.match(text, /08cf4c148ef450608519ff11d3a1fe2a3638b88c/);
    assert.match(text, /first release with the azd extension since v0\.42\.5/);
    assert.match(text, /#1420|pull\/1420/);
    assert.match(text, /#1419|pull\/1419/);
    for (const pilot of ['1414', '1416', '1417']) {
      assert.match(text, new RegExp(`#${pilot}\\b|pull/${pilot}\\b`));
    }
    assert.match(text, /evidence-only/);
    assert.match(text, /does not gate merges yet/);
  }
  assert.match(entry, /merge-group heads get one `independent-review` check that passes only when every queued PR's newest receipt passes \(#1416\)/);
  assert.match(entry, /ruleset still requires one human approval/);
  assert.match(article, /Patch release, December 18, 2026/);
  assert.doesNotMatch(article, /\b(?:candidate|pending)\b/i);
  assert.match(reference, /v0\.42\.7: publish the azd extension for v0\.42\.6/);
  assert.match(read('site/astro.config.mjs'), /Waza v0\.42\.7.*releases\/v0-42-7/);
  assert.equal(publishedReleaseVersion(changelog, reference), '0.42.5');
});

test('v0.42.8 release metadata describes the extension fix and credits the workspace-root contribution', () => {
  const changelog = read('CHANGELOG.md');
  const sections = changelog.replace(/\r\n/g, '\n').split(/^## \[0\.42\.8\] - 2026-12-18$/m);
  assert.equal(sections.length, 2, 'CHANGELOG must contain one dated 0.42.8 heading');
  const entry = sections[1].split('\n## [')[0];
  const article = read('site/src/content/docs/releases/v0-42-8.mdx');
  for (const text of [entry, article]) {
    assert.match(text, /7f555243d3907d40d6c8500f295b98461ff250c9/);
    assert.match(text, /986b5f3b48b0801e0ea99e2fe0b4a2b9311ee7c5/);
    assert.match(text, /pull\/1439\b/);
    assert.match(text, /pull\/1434\b/);
    assert.match(text, /pull\/1278\b/);
    assert.match(text, /@sandersaares\b/);
    assert.match(text, /`--workspace-root`/);
  }
  assert.equal(publishedReleaseVersion(changelog, read('site/src/content/docs/reference/releases.mdx')), '0.42.5');
});

test('v0.42.5 patch is documented as the published release', () => {
  const article = read('site/src/content/docs/releases/v0-42-5.mdx').replace(/\s+/g, ' ');
  const reference = read('site/src/content/docs/reference/releases.mdx');
  const changelog = read('CHANGELOG.md');
  const sidebar = read('site/astro.config.mjs');
  const entry = changelog.replace(/\r\n/g, '\n')
    .split(/^## \[0\.42\.5\] - \d{4}-\d{2}-\d{2}$/m)[1]?.split('\n## [')[0] ?? '';
  const blog = read('docs/blog/v0.42.5-compatibility-validation.md').replace(/\s+/g, ' ');

  assert.ok(entry, 'CHANGELOG must contain a dated 0.42.5 entry');
  assert.match(entry, /7088089858b072cf6971e87c72bc6ca1ab641d17/);
  assert.match(entry, /e02b37219e4395de2b97dd562132eb083f1a9428/);
  assert.match(entry, /#1252/);
  assert.match(entry, /1-500 decoded, untrimmed Unicode code points/);
  assert.match(article, /Patch release, December 10, 2026/);
  assert.match(article, /7088089858b072cf6971e87c72bc6ca1ab641d17/);
  assert.match(article, /e02b37219e4395de2b97dd562132eb083f1a9428/);
  assert.match(article, /advisory warning/);
  assert.match(article, /readiness/i);
  assert.match(blog, /decoded, untrimmed Unicode code points/);
  assert.match(blog, /v0\.42\.5 is the current published standalone release/);
  assert.doesNotMatch(blog, /downloads remain the v0\.42\.4 assets/);
  assert.doesNotMatch(article, /\b(?:candidate|pending)\b/i);
  assert.match(article, /Waza v0\.42\.5 is the current standalone release/);
  assert.match(article, /Tag `v0\.42\.5` resolves to the release-metadata commit `c63dc2efcc545063297347a1e1e3052a6f878337`/);
  assert.match(article, /\[Release run 48617487472\]\(https:\/\/github\.com\/microsoft\/waza\/actions\/runs\/48617487472\)/);
  assert.match(article, /No authenticated evaluation of the published binaries is recorded/);
  assert.match(reference, /v0\.42\.5: validate spec compatibility strings/);
  assert.match(reference, /Current published standalone release: v0\.42\.5/);
  assert.match(sidebar, /Waza v0\.42\.5.*releases\/v0-42-5/);
  assert.equal(publishedReleaseVersion(changelog, reference), '0.42.5');
});

test('v0.42.4 hotfix remains a historical published release', () => {
  const article = read('site/src/content/docs/releases/v0-42-4.mdx').replace(/\s+/g, ' ');
  const reference = read('site/src/content/docs/reference/releases.mdx');
  const changelog = read('CHANGELOG.md');
  const sidebar = read('site/astro.config.mjs');
  const entry = changelog.split(/^## \[0\.42\.4\] - \d{4}-\d{2}-\d{2}$/m)[1]?.split('\n## [')[0] ?? '';
  const blog = read('docs/blog/v0.42.4-hotfix.md');

  assert.ok(entry, 'CHANGELOG must contain a dated 0.42.4 entry');
  assert.match(entry, /Qualification and publication evidence will be recorded after release/);
  assert.match(entry, /06377349c31c24f57139887308a288158eb309c9/);
  assert.match(entry, /b93c19bda50a830d083c91284d41ff56272b1ff0/);
  assert.match(entry, /No schema version, telemetry counter or usage-accounting contract changed/);
  assert.match(entry, /explicit `--model`/);
  assert.match(entry, /custom\s+provider/i);
  assert.match(article, /Hotfix release, December 8, 2026/);
  assert.match(article, /superseded as the current standalone release by \[v0\.42\.5\]\(\.\.\/v0-42-5\/\)/);
  assert.match(article, /Qualification and publication evidence will be recorded after release/);
  assert.match(article, /PR #1242/);
  assert.match(article, /The cache already fingerprints the eval['’]s effective model/);
  assert.match(blog, /@pcbeingused33/);
  assert.match(blog, /PR #1251/);
  assert.match(blog, /custom providers? remain unset/i);
  assert.match(reference, /v0\.42\.4: restore provider-aware model defaults/);
  assert.match(reference, /^## v0\.42\.4 publication record \(historical\)$/m);
  assert.match(sidebar, /Waza v0\.42\.4.*releases\/v0-42-4/);
  assert.equal(publishedReleaseVersion(changelog, reference), '0.42.5');
});

test('published v0.42.3 patch remains historical and linked from shared navigation', () => {
  const article = read('site/src/content/docs/releases/v0-42-3.mdx');
  const reference = read('site/src/content/docs/reference/releases.mdx');
  const changelog = read('CHANGELOG.md');
  const sidebar = read('site/astro.config.mjs');
  assert.equal(publishedReleaseVersion(changelog, reference), '0.42.5');
  assert.match(article, /^\*\*Published [A-Z][a-z]+ \d{1,2}, \d{4}\.\*\*/m);
  assert.match(article, /qualified\s+and published source frontier is tag commit\s+`[0-9a-f]{40}`/);
  assert.doesNotMatch(article, /Candidate draft|New in this candidate/);
  assert.match(article, /compare\/v0\.42\.2\.\.[0-9a-f]{40}/);
  assert.match(read('site/src/content/docs/releases/v0-42-2.mdx'), /^\*\*Published [A-Z][a-z]+ \d{1,2}, \d{4}\.\*\*/m);
  assert.match(read('site/src/content/docs/releases/v0-42-1.mdx'), /^\*\*Published [A-Z][a-z]+ \d{1,2}, \d{4}\.\*\*/m);
  assert.match(sidebar, /Waza v0\.42\.3.*releases\/v0-42-3/);
  assert.match(sidebar, /Waza v0\.42\.2.*releases\/v0-42-2/);
  assert.match(sidebar, /Waza v0\.42\.1.*releases\/v0-42-1/);
  assert.match(reference, /v0\.42\.3: Harbor interoperability and auto model defaults/);
  assert.match(reference, /v0\.42\.2: responder, trace and partial-grade fixes/);
  assert.match(reference, /v0\.42\.1: close the dogfood loop/);
  assert.match(read('site/src/content/docs/quick-start.mdx'), /Published standalone `v0\.42\.5`/);
  const readme = read('README.md').replace(/\s+/g, ' ');
  assert.match(readme, /\[v0\.42\.5 patch release\]\(site\/src\/content\/docs\/releases\/v0-42-5\.mdx\), published December 10, 2026/);
  assert.match(readme, /\[v0\.42\.4 hotfix release\]\(site\/src\/content\/docs\/releases\/v0-42-4\.mdx\), published December 8, 2026/);
  assert.match(readme, /\[v0\.42\.3 patch release\]\(site\/src\/content\/docs\/releases\/v0-42-3\.mdx\), published December 8, 2026/);
  assert.match(readme, /\[v0\.42\.1 hotfix\]\(site\/src\/content\/docs\/releases\/v0-42-1\.mdx\), published November 30, 2026/);
  assert.doesNotMatch(readme, /v0\.42\.[1-5] (?:hotfix |patch )?candidate|not yet a publication record/, 'README must not describe published releases as candidates');
  for (const path of [
    'README.md', 'CHANGELOG.md', 'docs/blog/v0.42.1-hotfix.md', 'docs/blog/v0.42.4-hotfix.md', 'docs/GUIDE.md',
    'site/src/content/docs/releases/v0-42-1.mdx',
    'site/src/content/docs/releases/v0-42-2.mdx',
    'site/src/content/docs/releases/v0-42-3.mdx',
    'site/src/content/docs/releases/v0-42-5.mdx',
    'site/src/content/docs/reference/releases.mdx',
    'site/src/content/docs/quick-start.mdx', 'site/src/content/docs/getting-started.mdx',
    'site/src/content/docs/reference/cli.mdx',
  ]) {
    assert.doesNotMatch(read(path), /\{\{[A-Z_]+\}\}/, `${path}: publication placeholders must be replaced`);
  }
});

function documentationSentences(text) {
  return text.replace(/\s+/g, ' ').split(/(?<=[.!?])\s+/);
}

const recordedObservationLink = /\]\(https:\/\/github\.com\/microsoft\/waza\/issues\/1117#issuecomment-(\d+)\)/;
const negatedSuccess = /\b(?:no\s+authenticated(?:\s+[\w/-]+)*?\s+(?:checks?|tests?|runs?)(?:\s+(?:has|have|had|was|were|is|are|did|does|do))?|did(?: not|n't)\s+complet(?:e|ed) successfully|did(?: not|n't)|does(?: not|n't)|do(?: not|n't)|was not|were not|is not|are not|isn't|aren't|wasn't|weren't|has not|have not|hasn't|haven't|not(?:\s+been)?|never(?:\s+been)?)\s+(?:been\s+)?(?:pass(?:ed)?|succeed(?:ed)?|success(?:ful(?:ly)?)?|complet(?:e|ed) successfully|work(?:s|ed)?|green|verified|validated)\b/gi;
// Recognized scope terms for this bounded regression guard, not arbitrary prose analysis.
const continuationScopeTerm = /\b(?:windows|linux|macos|darwin|arm64|amd64|aarch64|x64|x86(?:[_-]64)?|native|bare[ -]metal|rosetta|hosts?|platforms?|architectures?|operating systems?|cross-platform|every|all|any|resume)\b/gi;

// Only post-publication results recorded on #1117 may report authenticated success, and each
// sentence must stay within the operating system, architecture and environment its record observed.
const recordedAuthenticatedScopes = [
  {
    platform: 'Windows amd64',
    comments: ['7289971883', '7290505233', '7290645502'],
    scope: /\bpublished Windows amd64\b/i,
    os: /\bwindows\b/gi,
    osArch: /\bwindows amd64\b/gi,
    excluded: /\b(?:linux|macos|darwin|arm64|every|all|any|cross-platform|platforms?)\b/i,
    continuation: /^(?:windows|amd64|x64|resume)$/i,
  },
  {
    platform: 'macOS arm64',
    comments: ['7293753050'],
    scope: /\bpublished macOS arm64\b/i,
    os: /\bmacos\b/gi,
    osArch: /\bmacos arm64\b/gi,
    excluded: /\b(?:windows|linux|darwin|amd64|x64|x86(?:[_-]64)?|rosetta|every|all|any|cross-platform|platforms?)\b/i,
    continuation: /^(?:macos|arm64|native|host|resume)$/i,
  },
  {
    // Containerized, not bare-metal; uninstrumented transcripts did not record session.resume (#1152).
    platform: 'Linux amd64',
    comments: ['7294448575'],
    scope: /^(?=.*\bpublished Linux amd64\b)(?=.*\bcontainer\b)/i,
    os: /\blinux\b/gi,
    osArch: /\blinux amd64\b/gi,
    excluded: /\b(?:windows|macos|darwin|arm64|every|all|any|cross-platform|platforms?|native|bare-metal)\b|resume/i,
    continuation: /^(?:linux|amd64|x64)$/i,
  },
];

function boundedEvidencePlatform(sentence) {
  const comments = [...sentence.matchAll(new RegExp(recordedObservationLink, 'g'))].map((match) => match[1]);
  if (comments.length === 0) return undefined;
  // The cited sentence may name only the scope terms its record also permits for a continuation.
  const namedScope = sentence.match(continuationScopeTerm) ?? [];
  return recordedAuthenticatedScopes.find(({ comments: recorded, scope, os, osArch, excluded, continuation }) =>
    comments.every((comment) => recorded.includes(comment))
    && scope.test(sentence)
    && namedScope.every((term) => continuation.test(term))
    && (sentence.match(os) ?? []).length === (sentence.match(osArch) ?? []).length
    && !excluded.test(sentence))?.platform;
}

function boundedAuthenticatedEvidence(text, platform) {
  return documentationSentences(text).filter((sentence) => boundedEvidencePlatform(sentence) === platform);
}

function assertRecordedPlatformEvidence(text, label) {
  const windows = boundedAuthenticatedEvidence(text, 'Windows amd64');
  const macos = boundedAuthenticatedEvidence(text, 'macOS arm64');
  const linux = boundedAuthenticatedEvidence(text, 'Linux amd64');
  assert.equal(macos.length, 1, `${label}: report the recorded macOS arm64 observation once`);
  assert.match(macos[0], /\[recorded for macOS arm64\]\(https:\/\/github\.com\/microsoft\/waza\/issues\/1117#issuecomment-7293753050\)/);
  assert.match(macos[0], /standalone binary and (?:the )?registry-installed extension each passed an authenticated two-turn create\/resume evaluation/);
  assert.equal(linux.length, 1, `${label}: report the recorded containerized Linux amd64 observation once`);
  assert.match(linux[0], /\[recorded for Linux amd64\]\(https:\/\/github\.com\/microsoft\/waza\/issues\/1117#issuecomment-7294448575\)/);
  assert.match(linux[0], /Debian 12 container/);
  assert.match(text, /\]\(https:\/\/github\.com\/microsoft\/waza\/issues\/1152\)|\(#1152\)/, `${label}: track the missing Linux resume event`);
  assert.doesNotMatch(text, /amd64 only|other platforms remain unverified|stays open|is (?:now )?closed/i, `${label}: superseded or unverified status`);
  assert.doesNotMatch(text.replace(negatedSuccess, ''), /\b(?:pass(?:ed|es)?|verified|validated|works?)\s+(?:on|across)\s+(?:all|every)\s+(?:supported\s+)?(?:platforms?|architectures?|operating systems)\b|cross-platform (?:validation|coverage)|bare-metal Linux (?:host )?passed/i, `${label}: overbroad platform claim`);
  assert.match(text.replace(/\s+/g, ' '), /bare-metal Linux/, `${label}: disclose that Linux evidence is containerized`);
  for (const [observation, mutations] of [
    [macos[0], [
      ['unscoped macOS', (sentence) => sentence.replaceAll('macOS arm64', 'macOS')],
      ['macOS amd64', (sentence) => sentence.replaceAll('macOS arm64', 'macOS amd64')],
      ['added macOS x64', (sentence) => sentence.replace('published macOS arm64', 'published macOS arm64 and x64')],
      ['added macOS x86_64', (sentence) => sentence.replace('published macOS arm64', 'published macOS arm64 and x86_64')],
      ['macOS under Rosetta', (sentence) => sentence.replace('published macOS arm64', 'published macOS arm64 under Rosetta')],
      ['added Linux', (sentence) => sentence.replace('published macOS arm64', 'published macOS arm64 and Linux')],
      ['all features', (sentence) => sentence.replace('passed', 'passed for all SDK features')],
      ['unpublished build', (sentence) => sentence.replace('published macOS arm64', 'macOS arm64')],
      ['mismatched record', (sentence) => sentence.replace('7293753050', '7290645502')],
    ]],
    [linux[0], [
      ['unscoped Linux', (sentence) => sentence.replaceAll('Linux amd64', 'Linux')],
      ['Linux arm64', (sentence) => sentence.replaceAll('Linux amd64', 'Linux arm64')],
      ['bare-metal host', (sentence) => sentence.replace('container', 'bare-metal host')],
      ['added bare metal', (sentence) => sentence.replace('Debian 12 container', 'Debian 12 container and on bare metal')],
      ['added Linux aarch64', (sentence) => sentence.replace('published Linux amd64', 'published Linux amd64 and aarch64')],
      ['unrecorded resume', (sentence) => sentence.replace('two-turn', 'two-turn create/resume')],
      ['every platform', (sentence) => sentence.replace('passed', 'passed on every platform')],
      ['mismatched record', (sentence) => sentence.replace('7294448575', '7293753050')],
    ]],
    ...windows.map((observation) => [observation, [
      ['added Windows aarch64', (sentence) => sentence.replace('published Windows amd64', 'published Windows amd64 and aarch64')],
      ['added Windows x86', (sentence) => sentence.replace('published Windows amd64', 'published Windows amd64 and x86')],
      ['Windows arm64', (sentence) => sentence.replaceAll('Windows amd64', 'Windows arm64')],
    ]]),
  ]) {
    for (const continuation of [
      'Those checks passed on Windows arm64.',
      'Those checks passed on macOS amd64.',
      'Those checks passed on native Linux amd64.',
      'Those checks passed on bare-metal Linux.',
    ]) {
      assert.equal(claimsUnsupportedEvaluationPass(`${observation} ${continuation}`), true, `${label}: continuation must not widen recorded scope: ${continuation}`);
    }
    assert.equal(claimsUnsupportedEvaluationPass(`${observation} Those checks passed.`), false, `${label}: unscoped continuation of recorded evidence must remain accepted`);
    assert.equal(claimsUnsupportedEvaluationPass(observation.replace(recordedObservationLink, '](https://example.invalid)')), true, `${label}: the observation must be accepted only because it is bounded`);
    for (const [control, mutate] of mutations) {
      const claim = mutate(observation);
      assert.notEqual(claim, observation, `control must change the observation: ${control}`);
      assert.equal(claimsUnsupportedEvaluationPass(`${text} ${claim}`), true, `control must be detected: ${control}`);
    }
  }
  return windows;
}

function claimsUnsupportedEvaluationPass(text) {
  const sentences = documentationSentences(text);
  const evaluationClaim = /\b(?:windows|linux|macos|authenticated|live|synthetic)\b/i;
  const evaluation = /\b(?:evaluation|live run|create\/resume)\b/i;
  const authenticatedActivity = /\bauthenticated\b(?:\s+[\w/-]+)*?\s+(?:checks?|tests?|runs?)\b/i;
  const hasClaimContext = (text) => (evaluation.test(text) && evaluationClaim.test(text)) || authenticatedActivity.test(text);
  const success = /\b(?:pass(?:ed)?|succeed(?:ed)?|success(?:ful(?:ly)?)?|completed successfully|work(?:s|ed)?|green|verified|validated)\b/i;
  const referencedSuccess = /\b(?:it|they|(?:(?:that|this|the|these|those)|(?:all|both|every|each)(?:\s+of)?(?:\s+(?:the|these|those))?)\s+(?:evaluations?|runs?|checks?|tests?))\s+(?:(?:has|have|was|were|is|are|did|does|do)\s+)?(?:been\s+)?(?:(?:\w+ly|also|all|each)\s+){0,2}(?:pass(?:ed)?|succeed(?:ed)?|success(?:ful(?:ly)?)?|complet(?:e|ed) successfully|work(?:s|ed)?|green|verified|validated)\b/i;

  return sentences.some((sentence, index) => {
    if (boundedEvidencePlatform(sentence)) return false;
    const positiveSentence = sentence.replace(negatedSuccess, '');
    if (!success.test(positiveSentence)) return false;
    const priorSentence = sentences[index - 1] ?? '';
    const isReference = referencedSuccess.test(positiveSentence);
    const priorScope = recordedAuthenticatedScopes.find(({ platform }) => platform === boundedEvidencePlatform(priorSentence));
    if (priorScope && isReference) {
      // Drop the reference and predicate so "All checks passed" is not itself read as widening scope.
      const namedScope = positiveSentence.replace(referencedSuccess, '').match(continuationScopeTerm) ?? [];
      return !namedScope.every((term) => priorScope.continuation.test(term));
    }
    return hasClaimContext(sentence) || (isReference && hasClaimContext(priorSentence));
  });
}

test('authenticated evidence guard handles the reviewed environment, work and no-checks claims', () => {
  const changelog = hotfixChangelogEntry();
  const [linux] = boundedAuthenticatedEvidence(changelog, 'Linux amd64');
  const [macos] = boundedAuthenticatedEvidence(changelog, 'macOS arm64');
  assert.ok(linux);
  assert.ok(macos);
  const cases = [
    [`${linux} That evaluation passed on bare metal Linux amd64.`, true],
    [`${macos} That evaluation passed under Rosetta.`, true],
    ['Authenticated SDK checks work on Linux arm64.', true],
    ['The authenticated SDK test works on Linux arm64.', true],
    ['Authenticated SDK checks do not work on Linux arm64.', false],
    ['No authenticated SDK checks passed on Windows arm64.', false],
    ['No authenticated SDK checks work on Linux arm64.', false],
    ['No authenticated SDK checks passed on Windows arm64, but authenticated SDK checks work on Linux arm64.', true],
  ];
  assert.deepEqual(
    cases.map(([claim]) => ({ claim, unsupported: claimsUnsupportedEvaluationPass(claim) })),
    cases.map(([claim, unsupported]) => ({ claim, unsupported })),
  );
});

test('authenticated evidence guard accepts negated subjects with auxiliaries', () => {
  const cases = [
    ['No authenticated SDK checks have passed on Windows arm64.', false],
    ['No authenticated SDK checks have been verified on every supported platform.', false],
    ['No authenticated SDK tests had been validated on Linux arm64.', false],
    ['No authenticated SDK run was successful on macOS amd64.', false],
    ['No authenticated SDK tests were green on Linux arm64.', false],
    ['No authenticated SDK checks do work on Linux arm64.', false],
    ['No authenticated SDK checks have passed on Windows arm64, but authenticated SDK checks work on Linux arm64.', true],
    ['No authenticated SDK checks have been verified on every supported platform, but authenticated SDK checks passed on Windows arm64.', true],
  ];
  assert.deepEqual(
    cases.map(([claim]) => ({ claim, unsupported: claimsUnsupportedEvaluationPass(claim) })),
    cases.map(([claim, unsupported]) => ({ claim, unsupported })),
  );
});

test('recorded platform assertion accepts negated subjects with auxiliaries', () => {
  const entry = hotfixChangelogEntry();
  for (const limitation of [
    'No authenticated SDK checks have passed on Windows arm64.',
    'No authenticated SDK checks have been verified on every supported platform.',
  ]) {
    assert.doesNotThrow(() => assertRecordedPlatformEvidence(`${entry} ${limitation}`, 'CHANGELOG.md'), limitation);
    const affirmative = limitation.replace(/^No /, '');
    assert.notEqual(affirmative, limitation);
    assert.equal(claimsUnsupportedEvaluationPass(affirmative), true, `must reject: ${affirmative}`);
  }
  assert.throws(
    () => assertRecordedPlatformEvidence(`${entry} No authenticated SDK checks have passed on Windows arm64, but authenticated SDK checks have been verified on every supported platform.`, 'CHANGELOG.md'),
    /overbroad platform claim/,
    'a negated subject must not hide a later affirmative claim',
  );
});

test('authenticated check, test and run claims stay within recorded platform evidence', () => {
  for (const claim of [
    'Authenticated Copilot SDK v2 end-to-end live checks passed on Windows arm64.',
    'Authenticated SDK checks were verified on Windows arm64.',
    'Authenticated SDK checks were validated on Linux arm64.',
    'Authenticated SDK checks on Windows arm64 have been verified.',
    'Authenticated SDK checks ran on macOS amd64. That run was verified.',
    'Authenticated SDK tests ran on native Linux amd64. That run was validated.',
    'Authenticated SDK checks ran on macOS amd64. The checks passed.',
    'Authenticated SDK tests ran on native Linux amd64. Those tests passed.',
    'Authenticated SDK runs ran on Windows arm64. These runs succeeded.',
    'Authenticated SDK checks ran on bare-metal Linux. They have been verified.',
    'Authenticated SDK checks ran on macOS amd64. All checks passed.',
    'Authenticated SDK runs ran on Windows arm64. Both runs passed.',
    'Authenticated SDK tests ran on Linux arm64. Every test passed.',
    'Authenticated SDK checks ran on bare-metal Linux. Each of the checks was verified.',
    'Authenticated SDK checks passed on Windows arm64.',
    'Authenticated Linux checks passed on a bare-metal host.',
    'Authenticated SDK tests passed on Linux arm64.',
    'Authenticated runs succeeded on macOS amd64.',
    'Authenticated checks passed on native Linux amd64.',
    'The authenticated SDK test passed on bare-metal Linux.',
    'Authenticated runs passed on every supported platform.',
  ]) {
    assert.equal(claimsUnsupportedEvaluationPass(claim), true, `must reject: ${claim}`);
  }
  for (const statement of [
    'Authenticated behavior on other architectures and bare-metal Linux has not been verified.',
    'Authenticated SDK checks did not pass on Windows arm64.',
    'Authenticated Copilot SDK v2 end-to-end live checks did not pass on Windows arm64.',
    'Authenticated SDK checks were not verified on Windows arm64.',
    'Authenticated SDK checks were not validated on Linux arm64.',
    'Authenticated SDK checks on Windows arm64 have not been verified.',
    'Authenticated SDK checks ran on macOS amd64. That run was not verified.',
    'Authenticated SDK tests ran on native Linux amd64. That run was not validated.',
    'Authenticated SDK checks ran on macOS amd64. The checks did not pass.',
    'Authenticated SDK tests ran on native Linux amd64. Those tests have not been verified.',
    'Authenticated SDK runs ran on Windows arm64. These runs were not validated.',
    'Authenticated SDK checks ran on macOS amd64. All checks did not pass.',
    'Authenticated SDK runs ran on Windows arm64. Both runs have not been verified.',
    'The offline native smoke passed on every published target.',
  ]) {
    assert.equal(claimsUnsupportedEvaluationPass(statement), false, `must not reject: ${statement}`);
  }
  const changelog = hotfixChangelogEntry().replace(/\s+/g, ' ');
  for (const platform of ['Windows amd64', 'macOS arm64', 'Linux amd64']) {
    const [recorded] = boundedAuthenticatedEvidence(changelog, platform);
    assert.ok(recorded, `CHANGELOG.md: recorded ${platform} evidence must remain accepted`);
    assert.equal(claimsUnsupportedEvaluationPass(recorded), false, `recorded ${platform} evidence must remain accepted`);
    assert.equal(claimsUnsupportedEvaluationPass(`${recorded} Those checks passed.`), false, `recorded ${platform} continuation must remain accepted`);
    const sameScope = platform === 'Linux amd64'
      ? 'Linux amd64 in a Debian 12 container on Docker Desktop'
      : platform;
    for (const subject of ['Those checks', 'All checks', 'Both tests', 'Every test', 'Each run', 'That evaluation']) {
      const continuation = `${subject} passed on ${sameScope}.`;
      assert.equal(claimsUnsupportedEvaluationPass(`${recorded} ${continuation}`), false, `recorded ${platform} same-scope continuation must remain accepted: ${continuation}`);
    }
    if (platform === 'macOS arm64') {
      assert.equal(claimsUnsupportedEvaluationPass(`${recorded} Those checks passed on native macOS arm64.`), false, 'native macOS arm64 repeats the recorded environment');
      assert.equal(claimsUnsupportedEvaluationPass(`${recorded} Those checks passed on x64.`), true, 'x64 must not widen the recorded macOS arm64 scope');
    }
    for (const continuation of [
      'Those checks passed on Windows arm64.',
      'Those checks passed on macOS amd64.',
      'Those checks passed on native Linux amd64.',
      'Those checks passed on bare-metal Linux.',
      'That evaluation passed on every supported platform.',
    ]) {
      assert.equal(claimsUnsupportedEvaluationPass(`${recorded} ${continuation}`), true, `recorded ${platform} continuation must not widen scope: ${continuation}`);
      const negated = continuation.replace('passed', 'did not pass');
      assert.equal(claimsUnsupportedEvaluationPass(`${recorded} ${negated}`), false, `recorded ${platform} negated continuation must remain accepted: ${negated}`);
    }
  }
});

function hotfixChangelogEntry() {
  const entry = read('CHANGELOG.md').match(/^## \[0\.42\.1\] - (\d{4}-\d{2}-\d{2})\r?\n([\s\S]*?)^## \[/m);
  assert.ok(entry, 'the changelog must contain a v0.42.1 entry');
  return entry[2];
}

test('v0.42.1 changelog discloses SDK v2 limits without an unsupported live evaluation claim', () => {
  const entry = hotfixChangelogEntry().replace(/\s+/g, ' ');
  for (const field of [
    'billing.tokenPrices.cachePrice',
    'billing.tokenPrices.contextMax',
    'billing.tokenPrices.longContext.cachePrice',
    'billing.tokenPrices.longContext.contextMax',
  ]) {
    assert.ok(entry.includes(`\`${field}\``), `CHANGELOG.md: disclose omitted optional field ${field}`);
  }
  assert.match(entry, /At publication, authenticated create\/resume and live evaluation on the final source were unverified/);
  assert.match(entry, /\[run 46496310126\]\(https:\/\/github\.com\/microsoft\/waza\/actions\/runs\/46496310126\) passed offline native smoke of the published standalone and extension bytes/);
  assert.equal(assertRecordedPlatformEvidence(entry, 'CHANGELOG.md').length, 1, 'CHANGELOG.md: report the recorded Windows amd64 observation once');
  assert.doesNotThrow(() => assertRecordedPlatformEvidence(`${entry} Authenticated SDK checks have not been verified on every supported platform.`, 'CHANGELOG.md'), 'a negated platform limitation must remain accepted');
  assert.throws(() => assertRecordedPlatformEvidence(`${entry} Authenticated SDK checks have been verified on every supported platform.`, 'CHANGELOG.md'), /overbroad platform claim/);
  assert.match(entry, /Authenticated behavior on other architectures and bare-metal Linux has not been verified/);
  assert.doesNotMatch(entry, /final source remain unverified/, 'CHANGELOG.md: label the original limitation as publication-time status');
  assert.equal(claimsUnsupportedEvaluationPass(entry), false);
});

function hotfixSourceFrontier() {
  const entry = hotfixChangelogEntry();
  const frontier = entry.replace(/\s+/g, ' ').match(/Published [A-Z][a-z]+ \d{1,2}, \d{4} from qualified tag commit `([0-9a-f]{40})`/)?.[1];
  assert.ok(frontier, 'the v0.42.1 changelog entry must name its full qualified tag frontier');
  assert.match(entry.replace(/\s+/g, ' '), /Qualification run \[46334042587\].*?publication run \[46339374353\]/);
  return frontier;
}

for (const path of hotfixReleaseNotes) {
  test(`published SDK v2 evidence remains qualified in ${path}`, () => {
    const notes = read(path).replace(/\s+/g, ' ');
    assert.match(notes, /https:\/\/github\.com\/microsoft\/waza\/pull\/1118/);
    assert.match(notes, /published v0\.42\.1/i);
    assert.match(notes, /qualified and published source frontier is tag commit `[0-9a-f]{40}`/);
    assert.ok(notes.includes(`\`${hotfixSourceFrontier()}\``), `${path}: use the changelog's full source frontier`);
    assert.doesNotMatch(notes, /\{\{[A-Z_]+\}\}/, `${path}: publication placeholders must be replaced`);
    assert.match(notes, /custom Copilot CLI supplied through `COPILOT_CLI_PATH` must speak protocol 4.*?protocol-3 runtimes, including CLI 1\.0\.85, fail at startup before a session is created/i);
    for (const field of [
      'billing.tokenPrices.cachePrice',
      'billing.tokenPrices.contextMax',
      'billing.tokenPrices.longContext.cachePrice',
      'billing.tokenPrices.longContext.contextMax',
    ]) {
      assert.ok(notes.includes(field), `${path}: disclose omitted optional field ${field}`);
    }
    assert.match(notes, /cacheReadPrice` and `maxPromptTokens`, respectively, when available\. Those fields are optional too/i);
    assert.match(notes, /prompt graders with `evidence_context`, an override must identify the pinned embedded executable/i);
    assert.match(notes, /owned native execution rejects any nonempty `COPILOT_CLI_PATH` override; clear the variable/i);
    assert.match(notes, /same tree as its final pull request head, `675c916b1a7a6258fafed2f616f4fc5ca385c969`/i);
    assert.match(notes, /Go CI run 46322595834\]\(https:\/\/github\.com\/microsoft\/waza\/actions\/runs\/46322595834\).*?guarded offline runtime/i);
    assert.match(notes, /native-platform run 46322595806\]\(https:\/\/github\.com\/microsoft\/waza\/actions\/runs\/46322595806\).*?candidate packages.*?Those are not the distributed release bytes/i);
    assert.match(notes, /At publication, authenticated session create\/resume and live evaluation on the final source were explicitly deferred and unverified/i);
    assert.doesNotMatch(notes, /final source were explicitly deferred and remain unverified|remain separate and unavailable/i, `${path}: superseded release-time status must be labeled as such`);
    assert.match(notes, /earlier preliminary single-turn live run does not establish them for the final source/i);
    assert.match(notes, /\[(?:published-release native smoke run|Run) 46496310126\]\(https:\/\/github\.com\/microsoft\/waza\/actions\/runs\/46496310126\) downloaded the published v0\.42\.1 standalone and extension assets, verified them against `checksums\.txt` and `release-provenance\.txt`/);
    assert.match(notes, /six standalone targets \(Linux, macOS and Windows on amd64 and arm64\) and three extension targets \(linux\/amd64, darwin\/arm64 and windows\/amd64\) under a guard that rejects Copilot runtime launch\. It did not use signed-in sessions/);
    assert.match(notes, /\[Additional Windows amd64 checks\]\(https:\/\/github\.com\/microsoft\/waza\/issues\/1117#issuecomment-7290505233\)/);
    assert.match(notes, /They do not cover every SDK feature, provider, tool policy or integration, and authenticated behavior on the other published architectures has not been verified\. The published-byte native smoke (?:below|above) reaches more targets, but it runs offline/);
    assert.match(notes, /first installed-extension run using Auto failed because the model routing service was busy/, `${path}: disclose the failed Linux attempt`);
    assert.match(notes, /proxy-instrumented run confirmed the resume request and captured the event/, `${path}: distinguish instrumented resume evidence`);
    assert.doesNotMatch(notes, /every SDK feature, provider, tool policy and integration, remain unverified/, `${path}: do not imply the recorded checks verified nothing`);
    const windowsEvidence = assertRecordedPlatformEvidence(notes, path);
    assert.equal(windowsEvidence.length, 2, `${path}: report the recorded standalone and installed-extension Windows amd64 observations`);
    assert.match(windowsEvidence[0], /\[recorded on #1117\]\(https:\/\/github\.com\/microsoft\/waza\/issues\/1117#issuecomment-7289971883\)/);
    assert.match(windowsEvidence[0], /create\/resume/);
    assert.match(windowsEvidence[1], /\[installed from the Waza registry\]\(https:\/\/github\.com\/microsoft\/waza\/issues\/1117#issuecomment-7290645502\).*create\/resume scenario through `azd waza run` with the bundled runtime/);
    assert.doesNotMatch(notes, /rather than through azd/, `${path}: the installed azd entry point was observed`);
    assert.equal(claimsUnsupportedEvaluationPass(notes), false, `${path}: no unsupported live or platform evaluation claim`);
    for (const observation of windowsEvidence) {
      assert.equal(claimsUnsupportedEvaluationPass(observation.replace(recordedObservationLink, '](https://example.invalid)')), true, `${path}: the Windows observation must be accepted only because it is bounded`);
      for (const [label, mutate] of [
        ['unscoped Windows', (sentence) => sentence.replaceAll('Windows amd64', 'Windows')],
        ['Windows arm64', (sentence) => sentence.replaceAll('Windows amd64', 'Windows arm64')],
        ['added Linux', (sentence) => sentence.replace('Windows amd64', 'Windows amd64 and Linux')],
        ['every platform', (sentence) => sentence.replace('passed', 'passed on every platform')],
        ['all features', (sentence) => sentence.replace('passed', 'passed for all SDK features')],
        ['unpublished build', (sentence) => sentence.replace('published Windows amd64', 'Windows amd64')],
        ['unrecorded observation', (sentence) => sentence.replace(recordedObservationLink, '](https://github.com/microsoft/waza/issues/1117)')],
        ['mismatched record', (sentence) => sentence.replace(recordedObservationLink, '](https://github.com/microsoft/waza/issues/1117#issuecomment-7293753050)')],
      ]) {
        const claim = mutate(observation);
        assert.notEqual(claim, observation, `control must change the observation: ${label}`);
        assert.equal(claimsUnsupportedEvaluationPass(`${notes} ${claim}`), true, `control must be detected: ${label}`);
      }
    }
    assert.doesNotMatch(notes, /#1114|#1120/, 'deferred work must not be included in the candidate scope');
    for (const claim of [
      'A preliminary synthetic evaluation on Windows also passed.',
      'A preliminary synthetic evaluation on Windows.\nThat evaluation passed.',
      'A preliminary synthetic Windows evaluation passed.',
      'A Windows synthetic evaluation succeeded.',
      'The live run on Windows passed.',
      'The authenticated live evaluation on Linux passed.',
      'The live evaluation on Linux was successful.',
      'The live evaluation on Linux was completed successfully.',
      'Authenticated create/resume on macOS succeeded.',
      'Authenticated create/resume and every SDK feature passed.',
    ]) {
      assert.equal(claimsUnsupportedEvaluationPass(`${notes} ${claim}`), true, `control must be detected: ${claim}`);
    }
    assert.equal(
      claimsUnsupportedEvaluationPass('A live evaluation was run on Linux. It passed.'),
      true,
      `${path}: an explicit pronoun continuation must inherit the prior evaluation context`,
    );
    assert.equal(
      claimsUnsupportedEvaluationPass('A live evaluation was run on Linux. It also passed.'),
      true,
      `${path}: an adverbial success continuation must retain its evaluation context`,
    );
    assert.equal(
      claimsUnsupportedEvaluationPass('The live evaluation on Linux was not successful.'),
      false,
      `${path}: a negated success must not be reported as a successful evaluation claim`,
    );
    assert.equal(
      claimsUnsupportedEvaluationPass('The live evaluation on Linux did not complete successfully.'),
      false,
      `${path}: negated completion must not be reported as successful`,
    );
    assert.equal(
      claimsUnsupportedEvaluationPass('The live evaluation on Linux remains unverified. This offline check passed.'),
      false,
      `${path}: an offline-check reference must not inherit the adjacent live-evaluation context`,
    );
    assert.equal(
      claimsUnsupportedEvaluationPass('The live evaluation on Linux remains unverified. It was not run, but the offline check passed.'),
      false,
      `${path}: an unrelated success in a pronoun sentence must not inherit evaluation context`,
    );
    assert.equal(
      claimsUnsupportedEvaluationPass(`${notes} Offline Linux checks passed. Authenticated live evaluation on the final source remains unverified.`),
      false,
      `${path}: unrelated offline checks must not be attributed to the unverified live evaluation`,
    );
  });
}

test('v0.41.0 article is a published release record with its limits', () => {
  const article = read('site/src/content/docs/releases/v0-41-0.mdx');
  const text = article.replace(/\s+/g, ' ');
  assert.match(article, /^title: "Waza v0\.41\.0: recover durable work, keep the evidence"$/m);
  assert.match(article, /\*\*Released November 13, 2026\*\*/);
  assert.match(read('CHANGELOG.md'), /^## \[0\.41\.0\] - 2026-11-13$/m);
  assert.doesNotMatch(article, /pending|Draft|preview|gates remain open|Release media|After publication/i);
  const record = article.split('## Publication record')[1]?.split('\n## ')[0];
  assert.ok(record, 'publication record must be present');
  for (const fact of [
    'd537bf00d4d442a1935ceba2fbc664b9ccb497b2',
    'https://github.com/microsoft/waza/releases/tag/v0.41.0',
    'https://github.com/microsoft/waza/releases/tag/azd-ext-microsoft-azd-waza_0.41.0',
    'https://github.com/microsoft/waza/pull/987',
    'https://github.com/microsoft/waza/actions/runs/43417374149',
    '#902 released-consumer validation',
    'actions/runs/43422782810', 'actions/runs/43422781752',
  ]) assert.ok(record.includes(fact), fact);
  for (const pr of ['#929', '#942', '#944', '#945', '#958', '#959', '#960', '#961', '#962',
    '#966', '#968', '#969', '#970', '#971', '#972', '#973', '#975', '#976', '#977', '#978', '#979', '#980', '#982', '#921', '#983']) {
    assert.ok(article.includes(pr), `${pr} must be included in the release inventory`);
  }
  const limits = article.split("## Upgrade with the release's limits in view")[1];
  assert.ok(limits, 'limits must be present');
  assert.match(limits, /\[#965\]/);
  for (const issue of ['#825', '#835', '#974', '#981']) assert.ok(limits.includes(issue), `${issue} must be listed as moved to v0.42.0`);
  assert.match(text, /0\.39\.1` in `version\.txt` and `extension\.yaml`/);
  assert.match(text, /not a new verification of binary provenance/);
  assert.match(text, /applies prospectively to v0\.41\.0/);
  assert.match(article, /reference\/releases\/#capabilities-introduced-in-v0390/);
  const changelog = read('CHANGELOG.md');
  assert.match(changelog, /historical v0\.40\.1 tags retain `0\.39\.1`/);
  assert.match(changelog.split('## [0.41.0]')[1]?.split('## [0.40.1]')[0] ?? '', /### Moved to v0\.42\.0[\s\S]*#825[\s\S]*#835[\s\S]*#974[\s\S]*#981/);
  assert.ok(read('site/astro.config.mjs').includes("{ label: 'Waza v0.41.0', slug: 'releases/v0-41-0' }"));
});

test('v0.42.0 published article retains production integration limits', () => {
  const article = read('site/src/content/docs/releases/v0-42-0.mdx').replace(/\r\n/g, '\n');
  const visible = article.replace(/<!--[\s\S]*?-->/g, '');
  assert.match(article, /^title: "Waza v0\.42\.0: verifiable production integration"$/m);
  assert.match(visible, /\*\*Released November 21, 2026\.\*\*/);
  assert.doesNotMatch(visible, /publication pending|\*\*Draft|preview|is pending/i);
  const changelog = read('CHANGELOG.md');
  const candidate = changelog.split('## [0.42.0] - 2026-11-21')[1]?.split('## [0.41.0]')[0];
  assert.ok(candidate, 'candidate must own the folded Unreleased entries');
  assert.doesNotMatch(candidate, /pending|preparation only|downloads remain/i);
  for (const link of ['releases/tag/v0.42.0', 'releases/tag/azd-ext-microsoft-azd-waza_0.42.0',
    'site/src/content/docs/releases/v0-42-0.mdx', 'site/src/content/docs/reference/releases.mdx']) {
    assert.ok(candidate.includes(link), `tagged changelog must link ${link}`);
  }
  const frontier = candidate.match(/scope merged on current `main`\s+`([a-f0-9]{40})`, compared with published v0\.41\.0/)?.[1];
  assert.ok(frontier, 'release frontier must be a full commit SHA');
  assert.ok(visible.includes(`frontier is \`${frontier}\``), 'article and changelog frontiers must agree');
  assert.ok(visible.includes(`compare/v0.41.0..${frontier})`), 'comparison must use the same source frontier');
  assert.match(candidate, /Product usage telemetry/);
  assert.match(candidate, /Independent inline prompt graders/);
  assert.match(changelog, /^\[0\.42\.0\]: https:\/\/github\.com\/microsoft\/waza\/compare\/v0\.41\.0\.\.\.v0\.42\.0$/m);
  for (const issue of [756, 769, 770, 771, 772, 773, 774, 775, 835, 898, 905,
    937, 964, 974, 981, 984, 1024, 1025, 1027, 1029, 1030, 1056, 1057, 1071]) {
    assert.ok(visible.includes(`issues/${issue})`), `milestone issue #${issue} must be inventoried`);
  }
  for (const limit of ['#544', '#545', 'loopback', 'post-run', 'managed-KMS',
    'Windows peak memory', 'External schedulers', 'previously published images']) {
    assert.ok(visible.includes(limit), `retain limit: ${limit}`);
  }
  assert.match(visible, /Managed-KMS signing is unavailable \(exit 5\)/);
  assert.match(visible, /Keyless signing is optional and is not a\s+release requirement; local Ed25519 remains the default signer/);
  for (const gap of ['verifier-supplied Sigstore trusted root', 'certificate-transparency', 'Lab/API keyless verification',
    'GitHub Enterprise\nServer or custom OIDC issuers', 'live public-good acceptance testing', 'pull/1086)']) {
    assert.ok(visible.includes(gap), `keyless release note must state: ${gap}`);
  }
  assert.match(candidate, /Keyless execution signing is opt-in and optional, not a release requirement/);
  assert.match(candidate, /Managed-KMS signing\s+is\s+unavailable/);
  const publication = visible.split('## Publication record')[1]?.split('\n## ')[0];
  assert.ok(publication, 'release evidence must be recorded separately from the source frontier');
  for (const evidence of ['releases/tag/v0.42.0', 'releases/download/v0.42.0/checksums.txt',
    'releases/tag/azd-ext-microsoft-azd-waza_0.42.0', '0dffb882834bedd3c798ca9d2917a2bf20b353cf',
    'actions/runs/44981911687', 'pull/1104', 'actions/runs/44986511723']) {
    assert.ok(publication.includes(evidence), `missing publication evidence: ${evidence}`);
  }
  assert.match(publication, /policy\s+denied its registry PR creation[\s\S]*manually/);
  assert.match(publication, /passed its native smoke matrix using a same-source rebuild, not the published bytes/);
  assert.doesNotMatch(changelog + article, /PENDING SIGNER FOLLOW-UP|Date TBD|## \[0\.42\.0\] - TBD/);
  assert.match(read('README.md'), /\*\*v0\.42\.0 added\*\*/);
  assert.ok(read('site/astro.config.mjs').includes("{ label: 'Waza v0.42.0', slug: 'releases/v0-42-0' }"));
  const reference = read('site/src/content/docs/reference/releases.mdx');
  assert.ok(reference.includes('[**Waza v0.42.0: verifiable production integration**](../../releases/v0-42-0/)'));
  assert.doesNotMatch(reference + read('README.md'), /v0\.42\.0 preview|still being finalized/);
});

test('published v0.42.2 records publication and bounded responder evidence', () => {
  const changelog = read('CHANGELOG.md');
  const entry = changelog.split(/^## \[0\.42\.2\] - \d{4}-\d{2}-\d{2}$/m)[1]?.split('\n## [')[0] ?? '';
  const flatEntry = entry.replace(/\s+/g, ' ');
  const article = read('site/src/content/docs/releases/v0-42-2.mdx').replace(/\s+/g, ' ');
  const guide = read('site/src/content/docs/guides/otel.mdx').replace(/\s+/g, ' ');
  const sidebar = read('site/astro.config.mjs');
  const sourceScope = article.split('## Source scope')[1] ?? '';

  assert.ok(entry, 'CHANGELOG must contain a dated 0.42.2 entry');
  assert.doesNotMatch(changelog, /## \[0\.42\.2\] - Unreleased/);
  for (const pr of ['#1145', '#1151', '#1154', '#1155']) {
    assert.ok(entry.includes(pr), `changelog must include ${pr}`);
  }
  for (const text of [flatEntry, article]) {
    assert.match(text, /unmodified #1123 fixture/);
    assert.match(text, /no retries/);
    assert.match(text, /`contains_cs: BLUE`/);
    assert.match(text, /`Blue\.`/);
    assert.match(text, /`Session not found`/);
    assert.match(text, /not a full fixture pass or a proven root cause/);
    assert.match(text, /issues\/1123#issuecomment-7328647527/);
    assert.doesNotMatch(text, /original fixture on the final candidate remains pending/);
    assert.match(text, /pre-publication source verification, not an evaluation of(?: the)? published (?:v0\.42\.2 )?binaries/);
    assert.match(text, /no recorded authenticated evaluation/);
  }
  assert.doesNotMatch(article, /beyond the bounded #1123/);
  assert.doesNotMatch(article, /Candidate draft/);
  assert.match(article, /PR #1155\]\(https:\/\/github\.com\/microsoft\/waza\/pull\/1155\)/);
  assert.match(article, /PR #1154\]\(https:\/\/github\.com\/microsoft\/waza\/pull\/1154\)/);
  assert.match(article, /It does not establish the root cause/);
  assert.match(article, /A final-grader error leaves `validations` empty; a checkpoint error retains `_checkpoint_error` there/);
  assert.match(sourceScope, /compare\/v0\.42\.1\.\.[0-9a-f]{40}/);
  assert.match(guide, /\[v0\.42\.2\]\(\.\.\/\.\.\/releases\/v0-42-2\/\)/);
  assert.doesNotMatch(guide, /v0\.42\.2 candidate|not yet qualified or published/);
  assert.match(sidebar, /slug: 'releases\/v0-42-2'/);
  assert.match(sidebar, /slug: 'releases\/v0-42-1'/);
});

test('v0.42.3 publication record is dated and scoped to the tag', () => {
  const changelog = read('CHANGELOG.md');
  const entry = changelog.split(/^## \[0\.42\.3\] - \d{4}-\d{2}-\d{2}$/m)[1]?.split('\n## [')[0] ?? '';
  const article = read('site/src/content/docs/releases/v0-42-3.mdx').replace(/\s+/g, ' ');
  const sourceScope = article.split('## Source scope')[1] ?? '';

  assert.ok(entry, 'CHANGELOG must contain a dated 0.42.3 entry');
  assert.doesNotMatch(changelog, /## \[0\.42\.3\] - Unreleased/);
  for (const pr of ['#1178', '#1238', '#1243', '#1249']) {
    assert.ok(entry.includes(pr), `changelog must include ${pr}`);
  }
  for (const text of [entry.replace(/\s+/g, ' '), article]) {
    assert.match(text, /06377349c31c24f57139887308a288158eb309c9/);
    assert.match(text, /actions\/runs\/47946632775/);
    assert.match(text, /no recorded authenticated evaluation/);
  }
  assert.doesNotMatch(article, /Candidate draft|not published, qualified or tagged/);
  assert.match(sourceScope, /compare\/v0\.42\.2\.\.[0-9a-f]{40}/);
});

test('v0.42.0 availability labels and Pages publication gate are consistent', () => {
  for (const path of [
    'README.md',
    'docs/COMPONENT_INVENTORY.md',
    'docs/EXECUTION_BUDGETS.md',
    'docs/EXECUTION_ISOLATION.md',
    'docs/EXECUTION_PROVENANCE.md',
    'docs/EXECUTION_TELEMETRY.md',
    'site/src/content/docs/guides/component-inventory.mdx',
    'site/src/content/docs/guides/execution-budgets.mdx',
    'site/src/content/docs/guides/execution-isolation.mdx',
    'site/src/content/docs/guides/execution-provenance.mdx',
    'site/src/content/docs/guides/execution-telemetry.mdx',
    'site/src/content/docs/guides/runner-adapters.mdx',
    'site/src/content/docs/reference/cli.mdx',
    'site/src/content/docs/reference/releases.mdx',
  ]) {
    const text = read(path);
    assert.doesNotMatch(text,
      /unreleased,? (?:planned|targeted) for v0\.42\.0|main-only,? after v0\.41\.0|main branch, not yet released|available on main; not yet in a release/i,
      path);
  }
  assert.match(read('site/src/content/docs/reference/releases.mdx'), /Capabilities available in v0\.42\.0/);

  const pages = read('.github/workflows/pages.yml');
  assert.match(pages, /publication_ready: \$\{\{ steps\.publication\.outputs\.ready \}\}/);
  assert.match(pages, /git ls-remote origin "refs\/tags\/v\$\{version\}"/);
  assert.match(pages, /actions\/workflows\/release\.yml\/runs\?head_sha=/);
  assert.match(pages, /if: needs\.build\.outputs\.publication_ready == 'true'/);
});

test('Pages publication checks the checked-out release before admitting every event', () => {
  const pages = read('.github/workflows/pages.yml').replace(/\r\n/g, '\n');
  const assertPublicationGate = (workflow) => {
    workflow = workflow.replace(/\r\n/g, '\n');
    const gate = workflow.match(/id: publication\n([\s\S]*?)(?=^      - name:)/m)?.[1];
    assert.ok(gate, 'expected the production publication step');
    assert.match(gate, /^ +shell: bash$/m, 'GitHub Actions must enable pipefail for the API pipelines');
    assert.match(gate, /run: \|\n +version="\$\(tr -d '\\r\\n' < version\.txt\)"/,
      'every event must start by checking the checked-out version');
    assert.equal((gate.match(/echo "ready=true"/g) ?? []).length, 1,
      'publication must have only one successful admission');
    assert.match(gate, /if \[\[ "\$successful_release" != "true" \]\]; then[\s\S]*?if \[\[ "\$published_release" != "true" \]\]; then\s+echo "ready=false"/,
      'a non-successful Release must pass the publication fallback');
    assert.doesNotMatch(gate, /EVENT_NAME|github\.event_name/,
      'publication must not bypass release checks based on event type');
  };
  assertPublicationGate(pages);
  assertPublicationGate(pages.replace(/\n/g, '\r\n'));
  const mutated = pages.replace('        run: |\n', `        run: |
          if [[ "$EVENT_NAME" == "workflow_run" ]]; then
            echo "ready=true" >> "$GITHUB_OUTPUT"
            exit 0
          fi

`);
  assert.notEqual(mutated, pages, 'mutation must restore the bypass in the actual workflow');
  assert.throws(() => assertPublicationGate(mutated),
    /every event must start by checking the checked-out version/);
  assert.throws(() => assertPublicationGate(mutated.replace(/\n/g, '\r\n')),
    /every event must start by checking the checked-out version/);
});

test('checkpoint command warning preserves the v0.41.0 release boundary', () => {
  const cli = read('site/src/content/docs/reference/cli.mdx');
  const checkpoint = cli.split('### Checkpoint commands (v0.41.0+)')[1]?.split('\n### ')[0];
  assert.ok(checkpoint, 'expected the checkpoint command section');
  assert.match(checkpoint, /^Installed v0\.40\.x artifacts do not contain these commands\.$/m);
  assert.doesNotMatch(checkpoint, /Installed v0\.41\.x artifacts do not contain these commands/);
});

test('Pages shell requires a successful Release or verified publication fallback for the checked-out tag', () => {
  const workflow = read('.github/workflows/pages.yml').replace(/\r\n/g, '\n');
  const extractShell = (source) => {
    const step = source.match(/id: publication\n([\s\S]*?)(?=^      - name:)/m)?.[1];
    const shell = step?.split('        run: |\n')[1]?.replace(/^          /gm, '');
    assert.ok(shell, 'expected the actual Pages publication shell step');
    return shell;
  };
  const script = extractShell(workflow);
  const tagSha = 'a'.repeat(40);
  const otherSha = 'b'.repeat(40);
  const failedPush = { id: 42, run_attempt: 2, head_sha: tagSha, head_branch: 'v0.42.0',
    event: 'push', status: 'completed', conclusion: 'failure' };
  const step = (name, conclusion) => ({ name, conclusion });
  const steps = [step('Publish Extension', 'success'), step('Publish Extension Provenance', 'success'),
    step('Create Release PR', 'failure')];
  const extensionJob = { name: 'Release Extension', conclusion: 'failure', steps };
  const qualification = 'Shared candidate and release qualification';
  const validation = `${qualification} / Run exact-source release validation`;
  const requiredJobs = ['Setup Version', `${validation} / Complete exact-source release validation`,
    `${qualification} / Build, attest, verify and package qualification evidence`,
    'Publish qualified release runner image / Publish Linux AMD64 release image', 'Release CLI'];
  // Job inventory of Release run 44981911687 (latest attempt).
  const jobs = [
    'Setup Version', `${qualification} / Resolve exact candidate or tag source`,
    `${validation} / Release lint`, `${validation} / Windows release validation`,
    `${validation} / Release build and remaining tests`,
    ...[2, 3, 1, 4, 0].map((shard) => `${validation} / native-test-shards / Native regression shard ${shard}`),
    `${validation} / Complete exact-source release validation`,
    `${qualification} / Build, attest, verify and package qualification evidence`,
    'Publish qualified release runner image / Validate exact release tag',
    'Publish qualified release runner image / Publish Linux AMD64 release image', 'Release CLI',
  ].map((name) => ({ name, conclusion: 'success' }))
    .concat([extensionJob, { name: 'Native package smoke', conclusion: 'skipped' }]);
  assert.equal(jobs.length, 17);
  const withExtension = (job) => jobs.map((entry) => entry.name === 'Release Extension' ? job : entry);
  const published = { tag_name: 'v0.42.0', draft: false, assets: [{ name: 'checksums.txt' }] };
  const fallback = { tag: tagSha, release: tagSha, conclusion: 'failure', runs: [failedPush], jobs, published };
  const wrongStep = { ...fallback, name: 'different failed step', ready: false,
    jobs: withExtension({ ...extensionJob, steps: [...steps.slice(0, 2), step('Pack Extension', 'failure')] }) };
  const skippedRequired = requiredJobs.map((required) => ({ ...fallback, name: `${required} skipped`, ready: false,
    jobs: jobs.map((job) => job.name === required ? { ...job, conclusion: 'skipped' } : job) }));
  const missingRequired = requiredJobs.map((required) => ({ ...fallback, name: `${required} missing`, ready: false,
    jobs: jobs.filter((job) => job.name !== required) }));
  const duplicateRequired = requiredJobs.map((required) => ({ ...fallback, name: `${required} duplicated`, ready: false,
    jobs: [...jobs, { name: required, conclusion: 'success' }] }));
  const cases = [
    { name: 'absent tag', tag: '', release: tagSha, conclusion: 'success', ready: false },
    { name: 'failed release', tag: tagSha, release: tagSha, conclusion: 'failure', ready: false },
    { name: 'mismatched release', tag: tagSha, release: otherSha, conclusion: 'success', ready: false },
    { name: 'matching successful release', tag: tagSha, release: tagSha, conclusion: 'success', ready: true },
    { name: 'older workflow_run after main advances', tag: '', release: otherSha,
      conclusion: 'success', event: 'workflow_run', ready: false },
    { name: 'workflow_run matching current release', tag: tagSha, release: tagSha,
      conclusion: 'success', event: 'workflow_run', ready: true },
    { ...fallback, name: 'registry PR only failed', ready: true, usedFallback: true },
    wrongStep,
    { ...fallback, name: 'different failed job', ready: false,
      jobs: jobs.map((job) => job.name === 'Release CLI' ? { ...extensionJob, name: 'Release CLI' }
        : job.name === 'Release Extension' ? { ...job, conclusion: 'success' } : job) },
    { ...fallback, name: 'additional failed job', ready: false,
      jobs: [...jobs, { name: 'Publish image', conclusion: 'failure' }] },
    { ...fallback, name: 'additional skipped job', ready: false,
      jobs: [...jobs, { name: 'Publish image', conclusion: 'skipped' }] },
    ...skippedRequired,
    ...missingRequired,
    ...duplicateRequired,
    { ...fallback, name: 'additional failed step', ready: false,
      jobs: withExtension({ ...extensionJob, steps: [...steps, step('Cleanup', 'failure')] }) },
    { ...fallback, name: 'extension publish skipped', ready: false,
      jobs: withExtension({ ...extensionJob, steps: [step('Publish Extension', 'skipped'), ...steps.slice(1)] }) },
    { ...fallback, name: 'extension provenance skipped', ready: false,
      jobs: withExtension({ ...extensionJob, steps: [steps[0], step('Publish Extension Provenance', 'skipped'), steps[2]] }) },
    { ...fallback, name: 'draft release', ready: false, published: { ...published, draft: true } },
    { ...fallback, name: 'release has no checksums', ready: false, published: { ...published, assets: [] } },
    { ...fallback, name: 'missing release', ready: false, published: null, apiError: true },
    { ...fallback, name: 'API fails after returning a page', ready: false, runsApiError: true, apiError: true },
    { ...fallback, name: 'another source SHA', ready: false, runs: [{ ...failedPush, head_sha: otherSha }] },
    { ...fallback, name: 'another tag', ready: false, runs: [{ ...failedPush, head_branch: 'v0.41.0' }] },
    { ...fallback, name: 'manual dispatch', ready: false, runs: [{ ...failedPush, event: 'workflow_dispatch' }] },
    { ...fallback, name: 'job inventory truncated', ready: false, jobTotal: jobs.length + 1 },
  ];
  const stubs = `
git() {
  printf '%s\\n' "$*" >> calls
  [[ "$*" == "ls-remote origin refs/tags/v0.42.0 refs/tags/v0.42.0^{}" ]] || return 91
  if [[ -n "$FAKE_TAG_SHA" ]]; then
    printf '%s\\trefs/tags/v0.42.0\\n%s\\trefs/tags/v0.42.0^{}\\n' "$FAKE_TAG_OBJECT" "$FAKE_TAG_SHA"
  fi
}
gh() {
  printf '%s\\n' "$*" >> calls
  case "$*" in
    "api repos/microsoft/waza/actions/workflows/release.yml/runs?head_sha=$FAKE_TAG_SHA&status=success&per_page=100 --jq "*)
      printf '%s\\n' "$FAKE_SUCCESS_RUNS" | jq "$4" ;;
    "api --paginate repos/microsoft/waza/actions/workflows/release.yml/runs?head_sha=$FAKE_TAG_SHA&event=push&branch=v0.42.0&status=failure&per_page=100")
      printf '%s\\n' "$FAKE_FAILED_RUNS"
      if [[ "$FAKE_RUNS_API_ERROR" == true ]]; then
        echo 'gh: Failed to fetch next page (HTTP 500)' >&2
        return 1
      fi ;;
    "api --paginate --slurp repos/microsoft/waza/actions/runs/42/attempts/2/jobs?per_page=100")
      printf '%s\\n' "$FAKE_JOBS" ;;
    "api repos/microsoft/waza/releases/tags/v0.42.0")
      if [[ "$FAKE_PUBLISHED" == null ]]; then
        echo 'gh: Not Found (HTTP 404)' >&2
        return 1
      fi
      printf '%s\\n' "$FAKE_PUBLISHED" ;;
    *) echo "Unexpected GitHub API call: $*" >&2; return 92 ;;
  esac
}
`;
  const assertCase = (shell, scenario) => {
    const dir = mkdtempSync(resolve(tmpdir(), 'waza-pages-'));
    try {
      writeFileSync(resolve(dir, 'version.txt'), '0.42.0\r\n');
      writeFileSync(resolve(dir, 'output'), '');
      writeFileSync(resolve(dir, 'summary'), '');
      writeFileSync(resolve(dir, 'calls'), '');
      const result = spawnSync('bash', ['--noprofile', '--norc', '-e', '-o', 'pipefail'], {
        cwd: dir, input: stubs + shell, encoding: 'utf8', timeout: 10_000,
        env: { ...process.env, BASH_ENV: '', GH_TOKEN: 'offline-test',
          GITHUB_REPOSITORY: 'microsoft/waza', GITHUB_OUTPUT: 'output', GITHUB_STEP_SUMMARY: 'summary',
          EVENT_NAME: scenario.event ?? 'push', GITHUB_EVENT_NAME: scenario.event ?? 'push',
          FAKE_TAG_OBJECT: otherSha, FAKE_TAG_SHA: scenario.tag,
          FAKE_SUCCESS_RUNS: JSON.stringify({ workflow_runs: scenario.release === scenario.tag
            && scenario.conclusion === 'success' ? [{ conclusion: 'success' }] : [] }),
          FAKE_FAILED_RUNS: JSON.stringify({ workflow_runs: scenario.runs ?? [] }),
          FAKE_RUNS_API_ERROR: String(scenario.runsApiError ?? false),
          FAKE_JOBS: JSON.stringify([{ total_count: scenario.jobTotal ?? scenario.jobs?.length ?? 0,
            jobs: scenario.jobs ?? [] }]),
          FAKE_PUBLISHED: JSON.stringify(scenario.published ?? null) },
      });
      assert.ifError(result.error);
      assert.equal(result.status, scenario.apiError ? 1 : 0, `${scenario.name}: ${result.stderr}`);
      if (scenario.apiError) {
        assert.equal(readFileSync(resolve(dir, 'output'), 'utf8'), '', scenario.name);
        assert.match(result.stderr, scenario.runsApiError ? /HTTP 500/ : /HTTP 404/);
        return;
      }
      assert.equal(readFileSync(resolve(dir, 'output'), 'utf8'), `ready=${scenario.ready}\n`, scenario.name);
      const calls = readFileSync(resolve(dir, 'calls'), 'utf8').trim().split('\n');
      if (!scenario.tag || scenario.conclusion === 'success' && scenario.release === scenario.tag) {
        assert.equal(calls.length, scenario.tag ? 2 : 1, `${scenario.name}: preserve the original admission path`);
      }
      assert.match(calls[0], /^ls-remote origin refs\/tags\/v0\.42\.0 refs\/tags\/v0\.42\.0\^\{\}$/);
      const summary = readFileSync(resolve(dir, 'summary'), 'utf8');
      if (scenario.usedFallback) {
        assert.match(summary, /fallback used for v0\.42\.0: Release run 42/);
      } else if (!scenario.ready) {
        assert.ok(summary.includes(scenario.tag ? 'no successful Release run or verified publication fallback' : 'v0.42.0 is not tagged.'),
          `${scenario.name}: withheld publication must be explained`);
      }
    } finally {
      rmSync(dir, { recursive: true, force: true });
    }
  };
  for (const scenario of cases) assertCase(script, scenario);
  const mutated = workflow.replace('        run: |\n', `        run: |
          echo "ready=true" >> "$GITHUB_OUTPUT"
          exit 0
`);
  assert.notEqual(mutated, workflow, 'mutation must force admission in the actual workflow');
  assert.throws(() => assertCase(extractShell(mutated), cases[4]), /older workflow_run after main advances/);
  const noStepName = script.replace(' | .name] == ["Create Release PR"]', '] | length == 1');
  assert.notEqual(noStepName, script, 'mutation must remove the actual failed-step name check');
  assertCase(noStepName, { ...wrongStep, ready: true, usedFallback: true });
  assert.throws(() => assertCase(noStepName, wrongStep), /different failed step/);
  const noRequiredJobs = script.replace(
    /\n +all\(\("Setup Version",[\s\S]*?== \["success"\]\) and\n +all\(\$jobs\[\] \| select\(\.conclusion == "skipped"\); \.name == "Native package smoke"\) and/,
    '');
  assert.notEqual(noRequiredJobs, script, 'mutation must remove the actual required-job and skip checks');
  for (const scenario of [...skippedRequired, ...missingRequired]) {
    assertCase(noRequiredJobs, { ...scenario, ready: true, usedFallback: true });
    assert.throws(() => assertCase(noRequiredJobs, scenario), new RegExp(scenario.name.replace(/[.*+?^${}()|[\]\\/]/g, '\\$&')));
  }
});

test('v0.41 features are labeled as released in v0.41.0', () => {
  const paths = ['README.md', 'docs/EXECUTION_ATTEMPTS.md', 'docs/EXECUTION_CHECKPOINTS.md',
    'docs/EXECUTION_LIFECYCLE.md', 'docs/MANIFEST_AGGREGATION.md', 'docs/GUIDE.md', 'docs/PRD.md',
    'docs/DEMO-GUIDE.md', 'docs/COMPATIBILITY.md',
    ...markdownFiles(resolve(root, 'site/src/content/docs/guides')),
    ...markdownFiles(resolve(root, 'site/src/content/docs/reference')),
    'site/src/content/docs/concepts.mdx'];
  for (const path of paths) {
    assert.doesNotMatch(read(path),
      /unreleased v0\.41|source preview|embedding preview|unreleased (?:source|checkpoint|execution-lineage)|source-only attempt|\bsource Lab\b|not (?:in|available in) installed v0\.40\.1/i, path);
  }
});

test('v0.42.5 article owns patch detail while the homepage leads with the current release', () => {
  const homepage = read('site/src/pages/index.astro');
  const intro = homepage.split('<p class="hero-promise">')[0];
  assert.doesNotMatch(intro, /<Aside\b/);
  assert.equal((intro.match(/href=\{docs\('releases\/v0-42-5'\)\}/g) ?? []).length, 1);
  assert.match(intro, /New in v0\.42\.5:/);
  assert.doesNotMatch(intro, /New in v0\.4[01]\.\d|New in v0\.42\.[01234]:/);
  const announcement = intro.replace(/\s+/g, ' ');
  for (const boundary of [
    'validates an optional skill <code>compatibility</code> value',
    '1-500 code-point string',
    'advisory warning and exit behavior',
  ]) assert.ok(announcement.includes(boundary), boundary);
  assert.doesNotMatch(announcement, /(?:all|every) (?:supported )?(?:platforms?|architectures?)|root cause|#1123/, 'responder evidence limits belong in the release article');
  assert.doesNotMatch(announcement, /no extra setup/, 'only runtime setup is unnecessary; live evaluations still need authentication');
  assert.match(homepage, /A mock pass proves harness wiring, not agent quality/);
  assert.match(homepage, /authentication, permissions and possible-cost prerequisites/);
  assert.match(read('README.md'), /https:\/\/microsoft\.github\.io\/waza\/releases\/v0-40-1\//);
  assert.match(read('README.md'), /https:\/\/microsoft\.github\.io\/waza\/releases\/v0-40-0\//);

  const hotfix = read('site/src/content/docs/releases/v0-40-1.mdx');
  const hotfixText = hotfix.replace(/\s+/g, ' ');
  assert.match(hotfix, /^title: "Waza v0\.40\.1: make release workflows match their contracts"$/m);
  assert.match(hotfix, /\*\*Released November 6, 2026\*\*/);
  for (const heading of [
    'Count and group the work that will actually run',
    'Make automation observe the documented process result',
    'Keep saved runs and artifact paths distinct',
    'Avoid canceling healthy execution and large graders',
    'Upgrade without changing the experiment',
  ]) assert.ok(hotfix.includes(`## ${heading}`), heading);
  for (const phrase of [
    'reports zero tasks and Partial coverage',
    '`waza tokens check --strict` now exits **1**',
    '`config.group_by: tags`',
    'top-level eval `inputs`',
    'distinct, monotonic nanosecond-resolution run IDs',
    '`waza adversarial --artifacts-dir`',
    'disarms the first-event watchdog without canceling the active request',
    'reads its context directly from file descriptor 0',
  ]) assert.match(hotfixText, new RegExp(phrase.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')));
  assert.match(hotfixText, /v0\.40\.0\.\.\.v0\.40\.1 comparison/);

  const article = read('site/src/content/docs/releases/v0-40-0.mdx');
  assert.match(article, /^title: "Waza v0\.40\.0: run exactly the work you declared"$/m);
  assert.match(article, /\*\*Released November 4, 2026\*\*/);
  for (const heading of [
    'Execute one attempt, not an implicit suite',
    'Know which input a result belongs to',
    'Handle failed checks differently from failed infrastructure',
    'Use the same boundary locally or in a container',
    'Design more focused tests and inspect better evidence',
    "Upgrade with the published release's limits in view",
  ]) assert.ok(article.includes(`## ${heading}`), heading);
  assert.match(article, /sha256-waza-c14n-v1/);
  assert.match(article, /input-derived identities, not execution attestations/);
  assert.match(article, /one explicitly selected, pinned AgentV\s+case-sensitive `contains` assertion/);
  assert.match(article, /whole-task\/suite interoperability and full evidence\/provenance round trips\s+remain unsupported/);
  assert.match(article, /#761\]\(https:\/\/github\.com\/microsoft\/waza\/issues\/761\)/);
  assert.match(article, /#789\]\(https:\/\/github\.com\/microsoft\/waza\/issues\/789\)/);
  assert.match(article, /#882\]\(https:\/\/github\.com\/microsoft\/waza\/pull\/882\) is \*\*main-only and unreleased\*\*/);
  assert.match(article, /cancellation-cleanup follow-up/);
  assert.match(article, /Those main changes have not been republished as v0\.40\.0/);
  assert.match(article, /make build VERSION=0\.40\.0/);
});

test('Dashboard Lab article distinguishes saved results, synthetic examples, and release decisions', () => {
  const article = read('site/src/content/docs/releases/dashboard-lab.mdx');
  assert.match(article, /waza serve --lab --results-dir \.\/results --no-browser/);
  assert.match(article, /experimental, opt-in viewer for saved evaluation results/);
  assert.match(article, /Synthetic demo screenshot/);
  assert.match(article, /Fixture-backed saved-result view with cached mock provenance/);
  assert.match(article, /not an active-worker monitor/);
  assert.match(article, /descriptive comparisons, not statistical-significance tests/);
  assert.match(article, /\]\(\.\.\/\.\.\/guides\/dashboard-lab\/\)/);
  assert.match(article, /\]\(\.\.\/v0-39-0\/\)/);
  assert.match(read('site/src/content/docs/releases/v0-39-0.mdx'), /\]\(\.\.\/dashboard-lab\/\)/);
});

test('release overview identifies v0.42.5 and retains verified historical downloads', () => {
  const overview = read('site/src/content/docs/reference/releases.mdx');
  assert.match(overview, /## Current published standalone release: v0\.42\.5/);
  assert.match(overview, /### v0\.42\.4 Download Binaries \(Historical\)/);
  assert.match(overview, /### v0\.42\.3 Download Binaries \(Historical\)/);
  assert.match(overview, /### v0\.42\.2 Download Binaries \(Historical\)/);
  assert.match(overview, /### v0\.42\.1 Download Binaries \(Historical\)/);
  assert.match(overview, /## v0\.42\.0 Download Binaries \(Historical\)/);
  assert.match(overview, /id="upcoming-main-only-capabilities"/);
  const downloads = [...overview.matchAll(/releases\/download\/v0\.42\.0\/(waza-[^)\s]+)/g)].map((match) => match[1]);
  assert.deepEqual(downloads.toSorted(), [
    'waza-darwin-amd64', 'waza-darwin-arm64', 'waza-linux-amd64',
    'waza-linux-arm64', 'waza-windows-amd64.exe', 'waza-windows-arm64.exe',
  ]);
  for (const version of ['0.42.1', '0.42.2', '0.42.3', '0.42.4', '0.42.5']) {
    const assets = [...overview.matchAll(new RegExp(`releases/download/v${version.replaceAll('.', '\\.')}/(waza-[^)\\s]+)`, 'g'))].map((match) => match[1]);
    assert.deepEqual([...new Set(assets)].toSorted(), downloads.toSorted(), `v${version} downloads`);
  }
  const historicalDownloads = overview.split('## v0.42.0 Download Binaries (Historical)')[1].split('## Quick Install')[0];
  assert.match(historicalDownloads, /same-source rebuild, not the published bytes/);
  const currentRelease = overview.split('## Current published standalone release: v0.42.5')[1].split('## v0.42.4 publication record (historical)')[0];
  assert.match(currentRelease, /releases\/download\/v0\.42\.5\/checksums\.txt/);
  assert.match(currentRelease, /\[Release run 48617487472\]\(https:\/\/github\.com\/microsoft\/waza\/actions\/runs\/48617487472\)/);
  assert.match(currentRelease, /The published v0\.42\.5 binaries have no recorded authenticated\s+evaluation/);
  assert.equal(claimsUnsupportedEvaluationPass(currentRelease), false);
  const v0424Release = overview.split('## v0.42.4 publication record (historical)')[1].split('## v0.42.3 publication record (historical)')[0];
  assert.match(v0424Release, /releases\/download\/v0\.42\.4\/checksums\.txt/);
  assert.equal(claimsUnsupportedEvaluationPass(v0424Release), false);
  const v0422Release = overview.split('## v0.42.2 publication record (historical)')[1].split('## v0.42.1 publication record (historical)')[0];
  assert.match(v0422Release, /releases\/download\/v0\.42\.2\/checksums\.txt/);
  assert.match(v0422Release, /releases\/v0-42-2\/#responder-restrictions/);
  assert.equal(claimsUnsupportedEvaluationPass(v0422Release), false);
  const previousRelease = overview.split('## v0.42.1 publication record (historical)')[1].split('## v0.42.0 qualification and publication boundaries')[0];
  assert.match(previousRelease, /native-platform run 46344724308\]\([^)]+\)\s+succeeded as a same-source rebuild of the tagged source only; it did not test\s+the published bytes/);
  assert.doesNotMatch(previousRelease, /no completed result\s+is claimed/);
  assert.match(previousRelease, /\[published-release native smoke run 46496310126\]\(https:\/\/github\.com\/microsoft\/waza\/actions\/runs\/46496310126\)/);
  assert.equal(assertRecordedPlatformEvidence(previousRelease, 'releases overview').length, 1, 'report the recorded Windows amd64 observation once');
  assert.match(previousRelease.replace(/\s+/g, ' '), /Authenticated behavior on other architectures and bare-metal Linux has not been verified/);
  assert.equal(claimsUnsupportedEvaluationPass(previousRelease), false);
  assert.doesNotMatch(historicalDownloads, /smoke of these exact files/);
  assert.match(overview, /releases\/download\/v0\.42\.0\/checksums\.txt/);
  assert.match(overview, /publication does not\s+by itself establish execution on every platform/);
  assert.doesNotMatch(overview, /releases\/(?:download|tag)\/v0\.38\.10/);
  assert.match(read('site/src/content/docs/guides/dashboard-lab.mdx'), /Available in v0\.39\.0 and opt-in/);
});

test('extension installation guidance identifies the current registry version', () => {
  assertRegistryGuidance(read);
});

test('release entry points agree on published versions and the current runner result writer', () => {
  const published = publishedReleaseVersion(read('CHANGELOG.md'), read('site/src/content/docs/reference/releases.mdx'));
  const sourceVersion = read('version.txt').trim();
  assert.match(sourceVersion, /^\d+\.\d+\.\d+$/);
  assert.equal(read('extension.yaml').match(/^version: (\S+)\s*$/m)?.[1], sourceVersion);
  const readme = read('README.md').replace(/\s+/g, ' ');
  assert.equal(readme.match(/published standalone CLI is `v([^`]+)`/)?.[1], published);
  assert.equal(
    read('site/src/content/docs/reference/releases.mdx')
      .match(/^## Current published standalone release: v(\S+)$/m)?.[1],
    published,
  );

  const writer = read('internal/models/schema_version.go')
    .match(/CurrentResultSchemaVersion = "([^"]+)"/)?.[1];
  assert.match(writer ?? '', /^\d+\.\d+$/);
  const escapedWriter = writer.replace('.', '\\.');
  const compatibilityRow = read('site/src/content/docs/guides/runner-compatibility.mdx')
    .match(/^\| Local results \| ([^|]+)\|/m)?.[1];
  assert.match(compatibilityRow ?? '', new RegExp(`\\bschema ${escapedWriter}\\b`));
  // Released v0.40.0 entries keep the writer that release shipped, which can
  // trail the current source writer.
  const releaseWriter = read('site/src/content/docs/reference/releases.mdx')
    .match(/v0\.40\.0 result writers emit \*\*(\d+\.\d+)\*\*/)?.[1];
  assert.match(releaseWriter ?? '', /^\d+\.\d+$/);
  const escapedReleaseWriter = releaseWriter.replace('.', '\\.');
  const preview = read('docs/PRD.md').split('The v0.40.0 runner')[1]?.split('### The Problem')[0];
  assert.match(preview ?? '', new RegExp(`result schema ${escapedReleaseWriter}\\b`));
  const changelogEntry = read('CHANGELOG.md').split('\n')
    .find((line) => line.startsWith('- **Bounded local compatibility'));
  assert.match(changelogEntry ?? '', new RegExp(`writer schema ${escapedReleaseWriter}\\b`));

  const sdk = read('go.mod').match(/github\.com\/microsoft\/copilot-sdk\/go\/v2 v(\S+)/)?.[1];
  const bundledCLI = read('internal/embedded/zcopilot_darwin_arm64.go').match(/Version:\s+"([^"]+)"/)?.[1];
  assert.ok(sdk && bundledCLI);
  for (const path of embeddedFiles) {
    const target = path.match(/(darwin|linux|windows)_(amd64|arm64)\.go$/)?.[0].slice(0, -3);
    assert.ok(target, `${path}: expected an embedded CLI target`);
    const bundled = read(path);
    const executable = `zcopilot_${bundledCLI}_${target}${target.startsWith('windows_') ? '.exe' : ''}`;
    assert.equal(bundled.match(/Version:\s+"([^"]+)"/)?.[1], bundledCLI, `${path}: embedded CLI version mismatch`);
    assert.ok(bundled.includes(`//go:embed ${executable}.zst`), `${path}: embedded CLI bundle mismatch`);
    assert.ok(bundled.includes(`//go:embed ${executable}.license`), `${path}: embedded CLI license mismatch`);
    const runtimeAssets = [...bundled.matchAll(/^\/\/go:embed (zcopilotruntime(?:wrapper|assets)?_\S+)$/gm)]
      .map((match) => match[1]);
    assert.equal(runtimeAssets.length, target.startsWith('linux_') ? 6 : 3, `${path}: missing runtime companions`);
    for (const asset of [`${executable}.zst`, `${executable}.license`, ...runtimeAssets]) {
      assert.ok(asset.includes(`_${bundledCLI}_`), `${path}: ${asset} version mismatch`);
      const location = resolve(root, 'internal/embedded', asset);
      assert.ok(existsSync(location) && statSync(location).isFile() && statSync(location).size > 0, `${path}: missing ${asset}`);
    }
  }
  assert.ok(read('site/src/content/docs/reference/cli.mdx').includes(
    `github.com/microsoft/copilot-sdk/go/v2\` v${sdk} with bundled CLI ${bundledCLI}`,
  ));
  const runtimeEntry = read('CHANGELOG.md').split('\n')
    .find((line) => line.startsWith('- **Copilot runtime dependencies**'));
  assert.ok(runtimeEntry?.includes(`Go SDK to \`${sdk}\` and bundled CLI to \`${bundledCLI}\``));
  assert.ok(read('site/src/content/docs/guides/custom-agents.mdx').includes(
    `The bundled Copilot CLI ${bundledCLI} uses the \`workflow\` permission kind.`,
  ));
});

test('released feature guides retain scope and separate publication gates', () => {
  const article = read('site/src/content/docs/releases/v0-40-0.mdx');
  assert.match(article, /\*\*mock\/text\*\* and explicitly opted-in \*\*Copilot\/text\*\*/);
  assert.match(article, /tools and skills\s+disabled/);
  assert.match(article, /General native file\/tool\/skill workflows remain unsupported/);
  assert.match(article, /default\s+scratch target is mock-only/);
  assert.match(article, /Linux AMD64/);
  assert.match(article, /not live-provider reliability/);
  assert.match(article, /published-image record\]\(\.\.\/\.\.\/guides\/runner-container\/#published-image-and-acceptance-evidence\)/);

  const overview = read('site/src/content/docs/reference/releases.mdx')
    .split('## v0.40.0 highlights and boundaries')[1]?.split('<span id=')[0];
  assert.match(overview ?? '', /guides describe standalone v0\.40\.0/);
  assert.match(overview ?? '', /mock\/text and explicitly opted-in\s+Copilot\/text profiles, with tools and skills disabled/);
  assert.match(overview ?? '', /General native file\/tool\/skill workflows and full external task\/suite interoperability remain incomplete/);
  assert.match(overview ?? '', /For the historical v0\.40\.0 publication, the GHCR publisher and separate\s+verifier had independent gates/);
  assert.match(overview ?? '', /\[selected AgentV assertion adapter\]\(\.\.\/\.\.\/guides\/external-interoperability\/\)/);
  assert.match(overview ?? '', /`waza interop import\/export`/);
  assert.match(overview ?? '', /#789\]\(https:\/\/github\.com\/microsoft\/waza\/issues\/789\)\s+remains open/);
  const released = read('CHANGELOG.md').split('## [0.40.0] - 2026-11-04')[1]?.split('## [0.39.1]')[0];
  assert.match(released ?? '', /Selected AgentV assertion interoperability/);
  assert.match(released ?? '', /`waza interop import\/export`/);
  assert.match(released ?? '', /not whole-task\/suite support/);
  assert.match(released ?? '', /#789 remains open/);
  assert.match(overview ?? '', /\[local container foundation\]\(\.\.\/\.\.\/guides\/runner-container\/\)/);
  assert.match(overview ?? '', /published native reference passed digest-pinned\s+acceptance on Linux AMD64/);
  assert.match(overview ?? '', /Publisher attempt 1 and the verifier succeeded: anonymous pull, source\/platform,/);
  assert.match(overview ?? '', /signed provenance\/finalization and mock\/native synthetic-provider production\s+controls passed/);
  assert.match(overview ?? '', /publisher run alone\s+does not establish public-image acceptance/);
  assert.match(overview ?? '', /azd extension artifact and registry sync are\s+independent gates/);
  assert.match(overview ?? '', /v0\.40\.0 result writers emit \*\*1\.8\*\*; v0\.39\.1 writes \*\*1\.7\*\*/);
  assert.match(overview ?? '', /legacy eval\/result inputs still default to \*\*1\.4\*\*/);
  assert.match(overview ?? '', /Runner request and terminal\s+schemas remain independently versioned \*\*1\.0\*\*/);
  assert.match(overview ?? '', /task YAML has no independent\s+version field/);

  for (const [path, heading] of [
    ['site/src/content/docs/guides/eval-yaml.mdx', '### Task-level MCP mocks'],
    ['site/src/content/docs/guides/graders.mdx', '#### Background shell lifecycle'],
    ['site/src/content/docs/guides/graders.mdx', '## Program'],
    ['site/src/content/docs/guides/dependency-recovery.mdx', '### Multi-turn MCP sequences'],
    ['site/src/content/docs/guides/dashboard-lab.mdx', '### Read a multi-turn conversation'],
  ]) {
    const section = read(path).split(heading)[1]?.split(/\n#{2,4} /)[0];
    assert.match(section ?? '', /\*\*Added in v0\.40\.0:\*\*/, `${path}: ${heading}`);
    assert.match(section ?? '', /v0\.39\.1/, `${path}: ${heading}`);
  }
});

test('release scope does not claim the legacy multi-trial timeout is fixed', () => {
  for (const path of [
    'README.md', 'CHANGELOG.md', 'docs/GUIDE.md', 'docs/PRD.md', 'docs/RUNNER_CONTRACT.md',
    'site/src/content/docs/releases/v0-40-0.mdx', 'site/src/content/docs/reference/releases.mdx',
    'site/src/content/docs/guides/runner-contract.mdx',
  ]) {
    const text = read(path).replace(/\s+/g, ' ');
    assert.match(text, /(?:do not fix|do not resolve) the (?:broader |separate )?legacy multi-trial timeout issue/, path);
    assert.match(text, /\[#865\]\(https:\/\/github\.com\/microsoft\/waza\/issues\/865\)/, path);
    assert.match(text, /\[#870\]\(https:\/\/github\.com\/microsoft\/waza\/pull\/870\)/, path);
    assert.match(text, /post-v0\.40\.0 source behavior, not included in the published v0\.40\.0 artifacts/, path);
    assert.doesNotMatch(text, /remains open\/backlogged/, path);
  }
  const changelog = read('CHANGELOG.md');
  const laterReleases = changelog.split('## [0.42.0]')[1]?.split('## [0.40.1]')[0];
  const hotfix = changelog.split('## [0.40.1]')[1]?.split('## [0.40.0]')[0];
  assert.match(laterReleases ?? '', /Trial timeout recovery and result persistence/);
  assert.match(laterReleases ?? '', /pull\/870/);
  assert.doesNotMatch(laterReleases ?? '', /\*\*JavaScript `code` grader input\*\*/);
  assert.match(hotfix ?? '', /\*\*JavaScript `code` grader input\*\*/);
  assert.match(hotfix ?? '', /pull\/882/);
  const candidateVersion = read('version.txt').trim().replaceAll('.', '\\.');
  assert.match(changelog, new RegExp(`^\\[Unreleased\\]: https://github\\.com/microsoft/waza/compare/v${candidateVersion}\\.\\.\\.HEAD$`, 'm'));
  const published = changelog.split('## [0.40.0]')[1]?.split('## [0.39.1]')[0];
  assert.doesNotMatch(published ?? '', /\*\*Trial timeout recovery and result persistence\*\*/);
  assert.doesNotMatch(published ?? '', /\*\*JavaScript `code` grader input\*\*/);
  assert.match(read('README.md'), /\*\*Post-v0\.40\.0 source behavior:\*\* The following cleanup notes describe/);
  assert.match(laterReleases ?? '', /\*\*Cancellation force-stop join\*\*/);
  assert.doesNotMatch(published ?? '', /\*\*Cancellation force-stop join\*\*/);
});

test('released runner guides no longer require an unpublished source preview', () => {
  for (const name of ['runner-contract', 'runner-identities', 'runner-terminal', 'runner-compatibility']) {
    const path = `site/src/content/docs/guides/${name}.mdx`;
    assert.match(read(path), /Available in standalone v0\.40\.0/, path);
    assert.doesNotMatch(read(path), /Source-build preview|publication pending|This unreleased layer|belong to the next release layer|^## Initial contract notes \(unreleased\)/m, path);
  }
  assert.doesNotMatch(read('docs/RUNNER_CONTRACT.md'),
    /Native integration and pinned published-image acceptance remain outstanding/);
  assert.doesNotMatch(read('docs/RUNNER_IDENTITIES.md'), /The next #760 layer/);
  assert.match(read('docs/RUNNER_COMPATIBILITY_MIGRATION.md'), /^\| Category \| v0\.40\.0 behavior \|$/m);
  assert.match(read('site/src/content/docs/guides/external-interoperability.mdx'), /Standalone \*\*v0\.40\.0\*\* converts/);
  assert.match(read('site/src/content/docs/guides/runner-container.mdx'),
    /Published native reference from v0\.40\.0 source; accepted on Linux AMD64/);
  assert.match(read('CHANGELOG.md'), /^## \[0\.40\.0\] - 2026-11-04$/m);
  assert.doesNotMatch(read('CHANGELOG.md').split('## [0.40.0]')[1]?.split('## [0.39.1]')[0] ?? '',
    /v0\.40\.0 preview|publication pending|This is not a release announcement|No release blog or publication is implied/);
});

test('release preparation preserves incoming preview anchors', () => {
  for (const [path, ids] of [
    ['README.md', ['waza-interop-source-build-preview', 'waza-runner-source-build-preview']],
    ['docs/GUIDE.md', ['waza-runner-source-build-preview']],
    ['site/src/content/docs/reference/releases.mdx', ['source-build-v0400-preview', 'v0400-release-candidate-publication-pending', 'upcoming-main-only-capabilities']],
    ['site/src/content/docs/guides/runner-contract.mdx', ['initial-contract-notes-unreleased']],
    ['site/src/content/docs/guides/runner-container.mdx', ['published-candidate-and-acceptance-evidence']],
    ['examples/runner/container/MAINTAINERS.md', ['update-and-eventual-publication-policy']],
  ]) {
    for (const id of ids) assert.ok(anchors(read(path)).has(id), `${path}: preserve #${id}`);
  }
});

test('public image acceptance binds the literal digest to source, platform and verifier evidence', () => {
  const guide = read('site/src/content/docs/guides/runner-container.mdx');
  const record = guide.split('## Published image and acceptance evidence')[1]?.split('## Host and build requirements')[0];
  assert.ok(record, 'published image record must exist');
  assert.equal(record.match(/ghcr\.io\/microsoft\/waza-runner-reference@sha256:[a-f0-9]{64}/g)?.length, 1);
  assert.match(record, /ghcr\.io\/microsoft\/waza-runner-reference@sha256:ded068a636dc721b8e38dc2a68bcbcbdb0d4b33ce5da8d182d562d189a712a39/);
  assert.match(record, /`93e80d7fdcbf9206215366d6ecca7ed08d26b2b3`/);
  assert.match(record, /Declared runtime platform \| `linux\/amd64`/);
  assert.match(record, /actions\/runs\/41825487985/);
  assert.match(record, /Passed \[verifier result\]\(https:\/\/github\.com\/microsoft\/waza\/actions\/runs\/41826111839\): 1\/1 test, 0 skipped/);
  assert.match(record, /verifier anonymously pulled this exact digest on Linux AMD64/);
  assert.match(record, /provenance against successful publisher attempt 1 and its finalization/);
  assert.match(record, /review was \*\*waived for\s+this one publication, not performed\*\*/);
  assert.match(record, /not an ARM64 or Windows claim/);
  assert.match(record, /not.*live-provider, billing or inference-quality evidence/);
  assert.match(record, /historical image predates release-version stamping and reports the source\s+default `dev`/);
  assert.match(record, /passes `WAZA_VERSION` to the\s+Docker build and verifies that the resulting image reports the candidate\s+version/);
});

test('tagged source builds explicitly stamp the release rather than trusting stale metadata', () => {
  const makefile = read('Makefile');
  assert.match(makefile, /^VERSION\?=0\.0\.0-dev$/m);
  assert.match(makefile, /^LDFLAGS=-ldflags "-X main\.version=\$\(VERSION\)"$/m);
  assert.match(makefile, /^GO_BUILD_TAGS=-tags copilot_no_inprocess$/m);
  assert.match(makefile, /go build \$\(GO_BUILD_TAGS\) \$\(LDFLAGS\) -o \$\(BUILD_DIR\)\/\$\(BINARY_NAME\) \.\/cmd\/waza/);
  const release = read('.github/workflows/release-qualification.yml');
  assert.match(release, /version="\$\{EVENT_REF#refs\/tags\/v\}"/);
  assert.match(release, /test "\$VERSION_INPUT" = "\$version"/);
  assert.match(release, /-ldflags "-X main\.version=\$\{VERSION\}"/);
  for (const path of ['README.md', 'site/src/content/docs/reference/releases.mdx']) {
    const text = read(path);
    assert.match(text, /git clone --branch v0\.42\.5 https:\/\/github\.com\/microsoft\/waza\.git/, path);
    assert.match(text, /make build VERSION=0\.42\.5/, path);
    assert.match(text, /`version\.txt` and `extension\.yaml`/, path);
    assert.match(text, /defaults to `VERSION=0\.0\.0-dev`/, path);
    assert.match(text, /`d537bf00d4d442a1935ceba2fbc664b9ccb497b2`/, path);
  }
});

function taggedBuildVersions(text) {
  const versions = [];
  for (const [, block] of text.matchAll(/^```(?:bash|sh)\s*\n([\s\S]*?)^```/gm)) {
    const tag = block.match(/git clone --branch v(\d+\.\d+\.\d+)\b/)?.[1];
    if (!tag) continue;
    const stamp = block.match(/make build VERSION=(\d+\.\d+\.\d+)\b/)?.[1];
    assert.equal(stamp, tag, `source tag v${tag} must match its build VERSION`);
    versions.push(tag);
  }
  return versions;
}

test('current onboarding uses matching published source tags and build stamps', () => {
  const published = publishedReleaseVersion(read('CHANGELOG.md'), read('site/src/content/docs/reference/releases.mdx'));
  for (const path of ['README.md', 'docs/GUIDE.md', 'site/src/content/docs/quick-start.mdx',
    'site/src/content/docs/getting-started.mdx', 'site/src/content/docs/reference/releases.mdx']) {
    assert.ok(taggedBuildVersions(read(path)).includes(published), `${path} must show the published release`);
  }
  const gettingStarted = read('site/src/content/docs/getting-started.mdx');
  assert.equal(gettingStarted.match(/standalone stable is `v([^`]+)`/)?.[1], published);
  const cliReference = read('site/src/content/docs/reference/cli.mdx');
  assert.equal(cliReference.match(/published standalone `v([^`]+)`/)?.[1], published);
  for (const path of ['site/src/pages/index.astro', 'site/src/content/docs/overview.mdx', 'site/src/content/docs/concepts.mdx']) {
    assert.match(read(path), new RegExp(`install(?:ing)? v${published.replaceAll('.', '\\.')}`), path);
  }

  const historical = '```bash\ngit clone --branch v0.40.0 https://github.com/microsoft/waza.git\nmake build VERSION=0.40.0\n```';
  assert.deepEqual(taggedBuildVersions(historical), ['0.40.0']);
  assert.throws(() => taggedBuildVersions(historical.replace('VERSION=0.40.0', 'VERSION=0.41.0')));
  assert.throws(() => taggedBuildVersions(historical.replace(' VERSION=0.40.0', '')));
});

test('a dated candidate cannot replace the verified published download version', () => {
  const changelog = read('CHANGELOG.md');
  const reference = read('site/src/content/docs/reference/releases.mdx');
  const published = publishedReleaseVersion(changelog, reference);
  const [major, minor, patch] = published.split('.').map(Number);
  const candidate = `${major}.${minor}.${patch + 1}`;
  const staged = `## [${candidate}] - 2026-11-23\n\nHotfix candidate; qualification and publication are pending.\n\n${changelog}`;
  assert.equal(publishedReleaseVersion(staged, reference), published);
  const promoted = reference.replace(
    `## Current published standalone release: v${published}`,
    `## Current published standalone release: v${candidate}`,
  );
  assert.throws(() => publishedReleaseVersion(staged, promoted), /a candidate is not a publication record/);
});

function assertSchemaAttribution(text, sourceWriter) {
  assert.match(text, /This table describes current source\./);
  assert.match(text, /Published standalone `v0\.41\.0` writes\s+results `1\.9`/);
  assert.match(text, /`v0\.40\.0` and `v0\.40\.1` write `1\.8`/);
  assert.match(text, /`v0\.39\.1`\s+writes `1\.7`/);
  const writer = text.match(/^\| Newly generated `results\.json` \| `schemaVersion` \| `([^`]+)` \|$/m)?.[1];
  assert.equal(writer, sourceWriter);
}

test('schema reference distinguishes current and published result writers', () => {
  const writer = read('internal/models/schema_version.go').match(/CurrentResultSchemaVersion = "([^"]+)"/)?.[1];
  assert.ok(writer);
  const reference = read('site/src/content/docs/reference/schema-changes.md');
  assertSchemaAttribution(reference, writer);
  assert.throws(() => assertSchemaAttribution(reference.replace('This table describes current source.', 'This table describes standalone v0.40.0.'), writer));
  assert.throws(() => assertSchemaAttribution(reference.replace('results `1.9`', 'results `1.8`'), writer));
});

test('published workflow guides do not require unreleased main for v0.39.0 features', () => {
  const paths = [
    'README.md', 'docs/GETTING-STARTED.md', 'docs/GUIDE.md',
    'docs/TUTORIAL.md', 'docs/CONTROLLED-COMPARISONS.md',
    'site/src/content/docs/releases/v0-40-0.mdx',
    'site/src/content/docs/getting-started.mdx', 'site/src/content/docs/quick-start.mdx',
    'site/src/content/docs/concepts.mdx', 'site/src/content/docs/about.mdx',
    'site/src/content/docs/reference/cli.mdx',
    ...['eval-yaml', 'preflight', 'snapshot-replay', 'controlled-comparisons', 'ci-cd', 'graders', 'dashboard-lab', 'adversarial']
      .map((name) => `site/src/content/docs/guides/${name}.mdx`),
  ];
  for (const path of paths) {
    const text = read(path);
    assert.match(text, /v0\.39\.0/, path);
    assert.doesNotMatch(text, /(?:upcoming|current source)\/main-only|source-build-only|require upcoming main|build upcoming main/i, path);
    assert.match(text, /reference\/releases|releases\/#(?:upcoming-main-only-capabilities|feature-availability)/, path);
  }
});

test('waza serve reference lists only flags the serve command registers', () => {
  const command = read(serveCommandInput);
  const registered = new Set(
    [...command.matchAll(/\.Flags\(\)\.(?:String|Bool|Int|StringSlice|Duration)Var\([^,]+,\s*"([^"]+)"/g)]
      .map((match) => match[1]),
  );
  assert.ok(registered.size > 0, 'serve command must register at least one flag');
  assert.ok(!registered.has('stdio'), 'serve command must not register --stdio');

  const reference = read('site/src/content/docs/reference/cli.mdx');
  const section = reference.split('## waza serve')[1]?.split('\n## ')[0];
  assert.ok(section, 'waza serve reference section must exist');

  const tableFlags = [...section.matchAll(/^\| `--([a-z0-9-]+)` \|/gm)]
    .map((match) => match[1]);
  assert.ok(tableFlags.length > 0, 'waza serve flags table must list flags');
  for (const flag of tableFlags) {
    assert.ok(registered.has(flag), `documented serve flag --${flag} is not registered in cmd_serve.go`);
  }

  const examples = [...section.matchAll(/```bash\n([\s\S]*?)```/g)]
    .map((match) => match[1]).join('\n');
  const exampleFlags = [...examples.matchAll(/--([a-z0-9-]+)/g)]
    .map((match) => match[1]);
  assert.ok(exampleFlags.length > 0, 'waza serve examples must use flags');
  for (const flag of exampleFlags) {
    assert.ok(registered.has(flag), `serve example flag --${flag} is not registered in cmd_serve.go`);
  }

  assert.doesNotMatch(section, /--stdio\b/, 'waza serve reference must not reintroduce --stdio');
  assert.doesNotMatch(
    read('site/src/content/docs/guides/dashboard.mdx'),
    /waza serve --stdio\b/,
    'dashboard guide must not reintroduce waza serve --stdio',
  );
});

test('release material and Lab captions use waza serve --lab consistently', () => {
  for (const [lineEnding, command] of lineEndingVariants(read(serveCommandInput))) {
    assert.match(command, /Use:\s+"serve"/, `${lineEnding}: Lab guidance must name the registered serve command`);
    assert.match(command, /\.BoolVar\(&lab,\s*"lab"/,
      `${lineEnding}: Lab guidance must use the registered --lab flag`);
  }

  const releaseMaterial = [
    'docs/RELEASE-MEDIA.md', 'docs/templates/release-media-task.md', 'web/e2e/release-media.spec.ts',
  ];
  for (const path of releaseMaterial) {
    for (const [lineEnding, text] of lineEndingVariants(read(path))) {
      assert.doesNotMatch(text, /waza dashboard --lab\b/,
        `${lineEnding}: ${path} must not use the invalid dashboard command`);
    }
  }

  for (const path of ['docs/RELEASE-MEDIA.md', 'docs/templates/release-media-task.md']) {
    for (const [lineEnding, text] of lineEndingVariants(read(path))) {
      assert.match(text, /waza serve --lab\b/,
        `${lineEnding}: ${path} must use the registered Lab command`);
    }
  }

  for (const [lineEnding, source] of lineEndingVariants(read('web/e2e/release-media.spec.ts'))) {
    const labCaptions = [...source.matchAll(/captions\.say\("([^"]*--lab[^"]*)"/g)]
      .map((match) => match[1]);
    assert.ok(labCaptions.length > 0,
      `${lineEnding}: release-media capture must retain at least one Lab caption`);
    for (const caption of labCaptions) {
      assert.match(caption, /waza serve --lab\b/,
        `${lineEnding}: release-media caption diverged: ${caption}`);
    }
  }
});

test('optimizer schemas are published at their canonical $id', () => {
  const endpoint = read('site/src/pages/schemas/[schema].json.ts');
  const optimizerSchemas = readdirSync(resolve(root, 'schemas')).filter((name) => /^optimizer-.*\.schema\.json$/.test(name));
  assert.ok(optimizerSchemas.length >= 4);
  for (const name of optimizerSchemas) {
    const id = JSON.parse(read(`schemas/${name}`)).$id;
    assert.equal(id, `https://microsoft.github.io/waza/schemas/${name}`);
    const route = name.replace(/\.json$/, '');
    assert.match(endpoint, new RegExp(`schema: '${route.replaceAll('.', '\\.')}'`), `${name} is not served by the schema endpoint`);
  }
});

test('durable execution guide connects every v0.41 contract in order with resolvable anchors', () => {
  const path = 'site/src/content/docs/guides/durable-execution.mdx';
  const guide = read(path);
  assert.match(read('site/astro.config.mjs'), /slug: 'guides\/durable-execution'/);
  assert.match(read('site/src/content/docs/concepts.mdx'), /\]\(\.\.\/guides\/durable-execution\/\)/);
  const headings = [...withoutCode(guide).matchAll(/^## (.+)$/gm)].map((match) => match[1]);
  assert.deepEqual(headings.slice(0, 7), [
    '1. Submit a distinct attempt', '2. Publish and inspect immutable artifacts',
    '3. Create checkpoints at safe boundaries', '4. Watch lineage and lifecycle',
    '5. Retry or resume', '6. Aggregate completed manifests', '7. Review evidence states',
  ]);
  const failures = [];
  const targets = new Set();
  for (const [, target] of withoutCode(guide).matchAll(/\]\((\.\.\/[^)\s]+)\)/g)) {
    const [page, fragment] = target.replace(/^\.\.\//, '').split('#');
    const destination = resolve(root, 'site/src/content/docs/guides', `${page.replace(/\/$/, '')}.mdx`);
    targets.add(page);
    if (!existsSync(destination)) failures.push(`missing ${target}`);
    else if (fragment && !anchors(readFileSync(destination, 'utf8')).has(fragment)) failures.push(`missing anchor ${target}`);
  }
  assert.deepEqual(failures, []);
  for (const page of ['immutable-artifacts/', 'runner-identities/', 'runner-terminal/', 'manifest-aggregation/',
    'evidence-review/', 'dashboard-lab/']) {
    assert.ok(targets.has(page), `${path} must link ${page}`);
  }
});

test('execution isolation guide, CLI reference and schema route stay wired', () => {
  assert.match(read('site/astro.config.mjs'), /slug: 'guides\/execution-isolation'/);
  assert.match(read('site/src/pages/schemas/[schema].json.ts'), /schema: 'execution-isolation-1\.0\.schema'/);
  assert.equal(JSON.parse(read('schemas/execution-isolation-1.0.schema.json')).$id,
    'https://microsoft.github.io/waza/schemas/execution-isolation-1.0.schema.json');
  const cli = read('site/src/content/docs/reference/cli.mdx');
  for (const flag of ['## waza isolation preflight', '`--isolation-request`', '`--isolation-host`', '`--isolation-report`']) {
    assert.ok(cli.includes(flag), `${flag} missing from CLI reference`);
  }
  const guide = read('site/src/content/docs/guides/execution-isolation.mdx');
  for (const term of ['no_provider', 'probe_violated', 'probe_inconclusive', 'copilot-native-sandbox', '#544']) {
    assert.ok(guide.includes(term), `${term} missing from isolation guide`);
  }
  assert.match(read('site/src/content/docs/guides/dashboard-lab.mdx'), /\*\*Inspect execution isolation\*\*/);
});

test('production integration assurance package, site navigation and schema route stay wired', () => {
  const packageData = JSON.parse(read('docs/PRODUCTION_INTEGRATION_ASSURANCE-1.0.json'));
  const page = read('site/src/content/docs/guides/production-integration-assurance.mdx');
  const sidebar = read('site/astro.config.mjs');
  const schemaRoute = read('site/src/pages/schemas/[schema].json.ts');
  const schema = JSON.parse(read('schemas/production-integration-assurance-1.0.schema.json'));

  assert.equal(packageData.kind, 'waza.production-integration-assurance');
  assert.equal(packageData.schema_version, '1.0');
  assert.equal(schema.$id, 'https://microsoft.github.io/waza/schemas/production-integration-assurance-1.0.schema.json');
  assert.match(schemaRoute, /schema: 'production-integration-assurance-1\.0\.schema'/);
  assert.match(sidebar, /label: 'Production Integration'[\s\S]*slug: 'guides\/production-integration-assurance'/);
  for (const section of ['Operator conformance matrix', 'Threat model',
    'Production-readiness checklist', 'Verification limits', 'Migration and reassessment',
    'Existing Lab evidence']) {
    assert.ok(page.includes(`## ${section}`), `${section} must be published`);
  }
  for (const issue of [769, 770, 771, 772, 773, 774]) {
    assert.ok(packageData.lab_evidence.some((item) => item.issue === issue), `missing Lab evidence for #${issue}`);
    assert.ok(page.includes(`#${issue}`), `missing rendered evidence link for #${issue}`);
  }
  assert.match(page, /no new Lab dashboard view/i);
  assert.match(page, /CLI supports opt-in Sigstore keyless signing using GitHub Actions OIDC/i);
  assert.match(page, /Waza execution-provenance CLI has no managed-KMS signer/i);
  for (const path of ['docs/EXECUTION_PROVENANCE.md', 'site/src/content/docs/guides/execution-provenance.mdx']) {
    const provenance = read(path);
    for (const requirement of ['id-token: write', 'contents: read', '--trusted-root',
      '--certificate-identity', '--certificate-oidc-issuer', 'https://fulcio.sigstore.dev',
      'https://rekor.sigstore.dev', 'cosign initialize', 'publicly recorded']) {
      assert.ok(provenance.includes(requirement), `${path} must explain ${requirement}`);
    }
    assert.match(provenance, /not an installed Waza release requirement/i);
    assert.match(provenance, /does \*\*not\*\* verify certificate-transparency SCTs/i);
  }
  assert.match(page, /Candidate qualification retains inventory and attestation evidence in workflow-run artifacts only/i);
  assert.match(page, /Registry publication and inventory attestation occur only in the qualified tag-release path/i);
  assert.match(page, /no live execution-path telemetry emission/i);
  assert.match(page, /no scheduler is included/i);
  assert.match(read('site/astro.config.mjs'), /slug: 'guides\/execution-provenance'/);
  assert.match(read('site/astro.config.mjs'), /slug: 'guides\/component-inventory'/);
  assert.match(read('site/astro.config.mjs'), /slug: 'guides\/execution-telemetry'/);
  assert.match(read('site/astro.config.mjs'), /slug: 'guides\/execution-budgets'/);
  assert.match(read('site/astro.config.mjs'), /slug: 'guides\/execution-isolation'/);
  assert.match(read('site/astro.config.mjs'), /slug: 'guides\/runner-adapters'/);
});