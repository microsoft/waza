#!/usr/bin/env node
// Installs the pinned, reviewed Cracktro release into .agents/skills/cracktro/ (gitignored).
// Equivalent to `gh skill install githubnext/cracktro skills/cracktro@v0.2.0 --agent universal`, for hosts whose
// GitHub token cannot call the API for githubnext (for example SAML enforcement). The public tag is cloned
// anonymously and rejected unless it resolves to the pinned commit; the installer metadata is then written in the
// same front-matter shape `gh skill install` uses, so `scaffold.mjs --version` reports the release.
//
// Usage (from the repository root): node skills/waza-talk/scripts/install-cracktro.mjs [--force]
import { execFileSync } from "node:child_process";
import { constants, cpSync, existsSync, lstatSync, mkdirSync, mkdtempSync, readFileSync, readdirSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { dirname, join, resolve } from "node:path";

const PIN = Object.freeze({
  repo: "githubnext/cracktro",
  tag: "v0.2.0",
  commit: "d9b2c4ea151978a4ae0d4c1cf69ee0a9e94769cf",
  path: "skills/cracktro",
});
const DEST = join(".agents", "skills", "cracktro");

const git = (args, cwd) =>
  execFileSync("git", ["-c", "credential.helper=", "-c", "core.autocrlf=false", ...args], {
    cwd,
    encoding: "utf8",
    env: { ...process.env, GIT_TERMINAL_PROMPT: "0" },
    stdio: ["ignore", "pipe", "pipe"],
  }).trim();

function withMetadata(skillText, treeSha) {
  const match = /^---\r?\n([\s\S]*?)\r?\n---/.exec(skillText);
  if (!match) throw new Error("Upstream SKILL.md has no front matter");
  if (/^metadata:/m.test(match[1])) throw new Error("Upstream SKILL.md already declares metadata");
  const metadata = [
    "metadata:",
    `  github-repo: https://github.com/${PIN.repo}`,
    `  github-ref: refs/tags/${PIN.tag}`,
    `  github-path: ${PIN.path}`,
    `  github-tree-sha: ${treeSha}`,
  ].join("\n");
  return skillText.replace(match[0], `---\n${match[1]}\n${metadata}\n---`);
}

function install(force) {
  const dest = resolve(DEST);
  if (existsSync(dest) && !force) {
    throw new Error(`${DEST} already exists; rerun with --force to replace it (local edits are discarded)`);
  }
  const work = mkdtempSync(join(tmpdir(), "waza-cracktro-"));
  try {
    const checkout = join(work, "cracktro");
    git(["clone", "--quiet", "--depth", "1", "--branch", PIN.tag, `https://github.com/${PIN.repo}.git`, checkout]);
    const head = git(["rev-parse", "HEAD"], checkout);
    if (head !== PIN.commit) {
      throw new Error(`${PIN.repo}@${PIN.tag} resolved to ${head}, expected pinned ${PIN.commit}`);
    }
    const treeSha = git(["rev-parse", `HEAD:${PIN.path}`], checkout);
    mkdirSync(dirname(dest), { recursive: true });
    if (force) rmSync(dest, { recursive: true, force: true });
    mkdirSync(dest);
    const source = join(checkout, ...PIN.path.split("/"));
    for (const entry of readdirSync(source)) {
      if (entry === "SKILL.md") {
        const file = join(source, entry);
        if (lstatSync(file).isSymbolicLink()) throw new Error(`Refusing symbolic link in upstream skill: ${file}`);
        writeFileSync(join(dest, entry), withMetadata(readFileSync(file, "utf8"), treeSha), { flag: "wx" });
        continue;
      }
      cpSync(join(source, entry), join(dest, entry), {
        recursive: true,
        force: false,
        errorOnExist: true,
        mode: constants.COPYFILE_EXCL,
        filter: file => {
          if (lstatSync(file).isSymbolicLink()) throw new Error(`Refusing symbolic link in upstream skill: ${file}`);
          return true;
        },
      });
    }
    const version = execFileSync(process.execPath, [join(dest, "scaffold.mjs"), "--version"], { encoding: "utf8" }).trim();
    console.log(`Installed ${PIN.repo}@${PIN.tag} (${PIN.commit}) into ${DEST}: ${version}`);
  } finally {
    rmSync(work, { recursive: true, force: true });
  }
}

install(process.argv.includes("--force"));
