// Copyright (c) Microsoft Corporation. All rights reserved.
// Licensed under the MIT License. See LICENSE in the project root for license information.

// Prepares Typist's inventory and pattern search so the agent only traces one candidate.
const { mkdirSync, readFileSync, readdirSync, writeFileSync } = require('node:fs');
const path = require('node:path');

const outputFile = '/tmp/gh-aw/agent/typist-evidence.json';
const trees = ['web/src', 'web/e2e', 'site/src', 'site/e2e'];
const prunedDirs = new Set(['node_modules', 'dist', 'build', 'coverage', 'generated', 'vendor', '.astro']);
const generatedFile = /\.d\.ts$|\.(gen|generated)\.tsx?$/;
const generatedHeader = /@generated|Code generated|DO NOT EDIT/;
const configFile = /^tsconfig(\..+)?\.json$|^(vite|astro|playwright)\.config\.[cm]?[jt]s$/;
const versionedPackages = ['typescript', 'react', 'astro', '@playwright/test'];
const kindOrder = ['duplicate-export', 'double-assertion', 'any', 'repeated-assertion'];
const repeatedAssertionMin = 3;
const maxHits = 25;
const maxLocations = 10;
const maxCandidates = 3;
const patterns = {
  any: /(?:[:<,|&([?]|\b(?:as|extends|satisfies)|=>)\s*any(?=\s*(?:[,>)\]|;=&{?:]|\[\]|$))/,
  'double-assertion': /\bas\s+(?:unknown|any)\s+as\b/,
};
const assertionTarget = /\bas\s+([A-Z][\w$.]*(?:<[^<>]*(?:<[^<>]*>[^<>]*)*>)?(?:\[[^\]]*\])?)/g;
// Asserting to an unknown-valued container such as Record<string, unknown> is the usual first narrowing step.
const narrowingTarget = /\bunknown\s*>+(?:\[\])?$/;
const exportedType = /^\s*export\s+(?:declare\s+)?(?:type|interface)\s+([A-Za-z_$][\w$]*)/;

function authoredFiles(root, tree) {
  const files = [];
  const walk = relative => {
    const entries = readdirSync(path.join(root, relative), { withFileTypes: true })
      .sort((a, b) => (a.name < b.name ? -1 : Number(a.name > b.name)));
    for (const entry of entries) {
      const child = `${relative}/${entry.name}`;
      if (entry.isDirectory() && !prunedDirs.has(entry.name)) walk(child);
      else if (entry.isFile() && /\.tsx?$/.test(entry.name) && !generatedFile.test(entry.name)) files.push(child);
    }
  };
  walk(tree);
  return files;
}

function projectConfigs(root, project) {
  const files = readdirSync(path.join(root, project)).filter(name => configFile.test(name)).sort()
    .map(name => `${project}/${name}`);
  const manifest = JSON.parse(readFileSync(path.join(root, project, 'package.json'), 'utf8'));
  const versions = {};
  for (const name of versionedPackages) {
    const version = manifest.dependencies?.[name] ?? manifest.devDependencies?.[name];
    if (version) versions[name] = version;
  }
  return { files: [`${project}/package.json`, ...files], versions };
}

const scopeOf = location => (/\/e2e\/|\.(test|spec)\.tsx?$/.test(location.replace(/:\d+$/, '')) ? 'test' : 'production');

function compareLocations(a, b) {
  const [, fileA, lineA] = a.match(/^(.*):(\d+)$/);
  const [, fileB, lineB] = b.match(/^(.*):(\d+)$/);
  return fileA < fileB ? -1 : fileA > fileB ? 1 : Number(lineA) - Number(lineB);
}

function addGroup(groups, kind, key, location) {
  const id = `${kind}\0${key}`;
  if (!groups.has(id)) groups.set(id, { kind, key, locations: [] });
  groups.get(id).locations.push(location);
}

function rankCandidates(groups) {
  return groups
    .map(({ kind, key, locations }) => ({
      kind, key, count: locations.length,
      scope: locations.some(location => scopeOf(location) === 'production') ? 'production' : 'test',
      locations: locations.slice(0, maxLocations),
    }))
    .sort((a, b) => (a.scope === b.scope ? 0 : a.scope === 'production' ? -1 : 1)
      || kindOrder.indexOf(a.kind) - kindOrder.indexOf(b.kind)
      || b.count - a.count
      || (a.key < b.key ? -1 : Number(a.key > b.key)));
}

function collectEvidence(root) {
  const byTree = {};
  const sources = [];
  let generatedSkipped = 0;
  for (const tree of trees) {
    byTree[tree] = 0;
    for (const file of authoredFiles(root, tree)) {
      const lines = readFileSync(path.join(root, file), 'utf8').split(/\r?\n/);
      if (lines.slice(0, 5).some(line => generatedHeader.test(line))) {
        generatedSkipped++;
        continue;
      }
      byTree[tree]++;
      sources.push({ file, lines });
    }
  }
  if (!sources.length) throw new Error(`No authored TypeScript files found under ${trees.join(', ')}`);

  const groups = new Map();
  const exports = new Map();
  for (const { file, lines } of sources) {
    lines.forEach((line, index) => {
      if (/^\s*(\/\/|\/\*|\*)/.test(line)) return;
      const location = `${file}:${index + 1}`;
      for (const [kind, pattern] of Object.entries(patterns)) {
        if (pattern.test(line)) addGroup(groups, kind, file, location);
      }
      for (const [, target] of line.matchAll(assertionTarget)) {
        if (!narrowingTarget.test(target)) addGroup(groups, 'assertion', `${file} as ${target}`, location);
      }
      const exported = line.match(exportedType)?.[1];
      if (exported) {
        if (!exports.has(exported)) exports.set(exported, []);
        exports.get(exported).push(location);
      }
    });
  }
  for (const [name, locations] of exports) {
    if (new Set(locations.map(location => location.replace(/:\d+$/, ''))).size > 1) {
      for (const location of locations) addGroup(groups, 'duplicate-export', name, location);
    }
  }

  const findings = [...groups.values()].flatMap(group => {
    if (group.kind !== 'assertion') return [group];
    return group.locations.length >= repeatedAssertionMin ? [{ ...group, kind: 'repeated-assertion' }] : [];
  });
  const counts = {};
  const hits = {};
  for (const kind of kindOrder) {
    const ofKind = findings.filter(group => group.kind === kind);
    const locations = ofKind.flatMap(group => group.locations).sort(compareLocations);
    counts[kind] = kind === 'any' || kind === 'double-assertion' ? locations.length : ofKind.length;
    hits[kind] = locations.slice(0, maxHits);
  }
  return {
    files: { total: sources.length, generated_skipped: generatedSkipped, by_tree: byTree },
    configs: { web: projectConfigs(root, 'web'), site: projectConfigs(root, 'site') },
    counts,
    hits,
    candidates: rankCandidates(findings).slice(0, maxCandidates),
  };
}

function writeEvidence(root, file) {
  let snapshot;
  try {
    snapshot = `${JSON.stringify(collectEvidence(root), null, 1)}\n`;
  } catch (error) {
    console.error(`Typist evidence unavailable: ${error.message}`);
    snapshot = `${JSON.stringify({ error: error.message })}\n`;
  }
  mkdirSync(path.dirname(file), { recursive: true });
  writeFileSync(file, snapshot, { flag: 'wx' });
}

if (require.main === module) writeEvidence(process.cwd(), outputFile);
module.exports = { collectEvidence, writeEvidence };
