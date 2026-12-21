const assert = require("node:assert/strict");
const { readdirSync, readFileSync } = require("node:fs");
const { join } = require("node:path");
const { test } = require("node:test");
const { pathToFileURL } = require("node:url");
const { checkRuntimeGuard, startupTitle } = require("./ci-evidence-runtime-guard.cjs");

const web = new URL("../../web/", pathToFileURL(__filename));
const helperFile = "/e2e/rejecting-copilot-cli.ts";
const runnerFile = "/e2e/runner-negotiation.spec.ts";
const read = (file) => readFileSync(new URL(file.slice(1), web), "utf8");
const helper = read(helperFile);
const imports = `
  import { spawn, execFile, exec, fork } from "node:child_process";
  import { tripwireChildEnv, startupRejectingChildEnv } from "./rejecting-copilot-cli";
`;
const scan = (source, guard = helper, path = "/e2e/control.spec.ts") =>
  checkRuntimeGuard({ [helperFile]: guard, [path]: imports + source });
const safe = "env: tripwireChildEnv()";
const unguarded = /effective env must retain the rejecting runtime/;
const wrap = (properties) => `spawn(binary, [], { ${properties} });`;

const overrideKeys = [
  '"env"',
  '"env" /* block */',
  '"env" // line\n',
  '"env" /* one */ // two\n /* three */',
  '/* key */ "env"',
  '["env"]',
];
for (const key of overrideKeys) {
  test(`accessor ${JSON.stringify(key)} resolves the last env binding`, () => {
    assert.throws(() => scan(wrap(`${safe}, get ${key} () { return process.env; }`)), unguarded);
    assert.equal(scan(wrap(`env: process.env, get ${key} () { return tripwireChildEnv(); }`)).launches, 1);
  });
}

for (const [name, invalid, valid] of [
  ["dynamic key", `${safe}, [key]: process.env`, `[key]: process.env, ${safe}`],
  ["computed non-env key", `${safe}, ["env"]: process.env`, `${safe}, ["env-other"]: process.env`],
  ["later spread", `${safe}, ...{ env: process.env }`, `env: process.env, ...{ ${safe} }`],
  ["opaque spread", `${safe}, ...options`, `...options, ${safe}`],
  ["nested env spread", `env: { ...tripwireChildEnv(), ...process.env }`, `env: { ...process.env, ...tripwireChildEnv() }`],
  ["nested guard key", `env: { ...tripwireChildEnv(), ["COPILOT_CLI_PATH"]: "" }`, `env: { ...tripwireChildEnv(), COPILOT_CLI_PATH_OTHER: "" }`],
  ["commented regex within template", 'windowsHide: Boolean(`outer ${/* prefix */ /[}]/.source + `env: tripwireChildEnv()`}`)', 'windowsHide: Boolean(`outer ${/* prefix */ /[}]/.source + `env: tripwireChildEnv()`}`), ' + safe],
  ["commented template before override", safe + ', cwd: /* prefix */ `dir/${/x/.source}`, env: process.env', 'env: process.env, cwd: /* prefix */ `dir/${/x/.source}`, ' + safe],
  ["string-only guard", 'env: process.env, cwd: "env: tripwireChildEnv()"', 'cwd: "env: process.env", ' + safe],
]) {
  test(name, () => {
    assert.throws(() => scan(wrap(invalid)), unguarded);
    assert.equal(scan(wrap(valid)).launches, 1);
  });
}

test("argument slots are signature-specific; helpful-looking argv is irrelevant", () => {
  for (const call of [
    `spawn(binary, [tripwireChildEnv()], {});`, `execFile(binary, [tripwireChildEnv()], cb);`,
    `fork(module, [tripwireChildEnv()]);`, `exec("tripwireChildEnv()", cb);`,
  ]) assert.throws(() => scan(call), unguarded);
  assert.equal(scan(`
    spawn(binary, { ${safe} });
    execFile(binary, [], { ${safe} }, cb);
    execFile(binary, { ${safe} }, cb);
    fork(module, { ${safe} });
    exec(command, { ${safe} }, cb);
  `).launches, 5);
});

test("regex character classes and regex statements after if are ordinary source", () => {
  assert.equal(scan(`void ["abc//", /[/*]/]; if (true) /[/*]/.test(x); ${wrap(safe)}`).launches, 1);
  assert.throws(() => scan(`if (true) /[/*]/.test(x); ${wrap("env: process.env")}`), unguarded);
});

test("string text cannot stand in for the actual startup-rejector declaration", () => {
  const good = 'export const startupRejectingCopilotCLIPath = "/usr/bin/false";';
  const bad = 'export const startupRejectingCopilotCLIPath = rejectingCopilotCLIPath;';
  assert.ok(helper.includes(good));
  assert.throws(() => scan(wrap(safe), helper.replace(good, `${bad}\nvoid '${good}';`)), /startup rejector binding/);
  assert.equal(scan(wrap(safe), `${helper}\nvoid '${bad}';`).launches, 1);
});

test("startup env is restricted to the dedicated runner server and its real test", () => {
  const wrapper = "function startServer(env) { spawn(binary, [], { env }); }";
  const startup = `test(${JSON.stringify(startupTitle)}, () => startServer(startupRejectingChildEnv()));`;
  const runner = (source) => scan(`import { test } from "@playwright/test"; ${wrapper} ${source}`, helper, runnerFile);
  assert.equal(runner(`${startup} startServer(tripwireChildEnv());`).startup, 1);
  assert.throws(() => runner(`const clue = ${JSON.stringify(startupTitle)}; startServer(startupRejectingChildEnv());`), unguarded);
  assert.throws(() => runner(wrap("env: startupRejectingChildEnv()")), unguarded);
  assert.throws(() => runner("startServer(process.env);"), unguarded);
  assert.throws(() => scan(
    "function startServer(env) { env = process.env; spawn(binary, [], { env }); } startServer(tripwireChildEnv());",
    helper, runnerFile,
  ), /must only forward/);
});

test("child-process bindings cannot escape direct checks or be confused with another binding", () => {
  assert.equal(scan(`
    import { spawnSync as run } from "child_process";
    import * as cp from "node:child_process";
    run(binary, [], { ${safe} });
    cp["execFileSync"](binary, { ${safe} });
    { const run = other; run(binary); }
  `).launches, 2);
  assert.throws(() => scan("const run = spawn;"), /direct calls/);
  assert.throws(() => scan(`{ const tripwireChildEnv = fake; ${wrap(safe)} }`), unguarded);
});

test("real dashboard sources retain the guard, including the dedicated startup server", () => {
  const sources = { "/playwright.config.ts": read("/playwright.config.ts") };
  for (const entry of readdirSync(new URL("e2e/", web), { recursive: true, withFileTypes: true })) {
    if (!entry.isFile() || !/\.[cm]?[jt]sx?$/.test(entry.name)) continue;
    const url = pathToFileURL(join(entry.parentPath, entry.name));
    sources[decodeURIComponent(url.href.slice(web.href.length - 1))] = readFileSync(url, "utf8");
  }
  const inventory = checkRuntimeGuard(sources);
  assert.ok(inventory.launches >= 20, `only ${inventory.launches} child launches were inspected`);
  assert.equal(inventory.startup, 1);
});
