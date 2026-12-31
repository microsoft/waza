'use strict';
const { execFileSync } = require('node:child_process');
const { appendFileSync, readFileSync } = require('node:fs');
const { setTimeout: delay } = require('node:timers/promises');
const { crc32 } = require('node:zlib');
const { candidates, modelFamily, reviewSha256, validateSource } = require('./verdict-v1.cjs');
const attestationPrefix = /^waza-review-author-v1 /i; // Matches the workflow trigger's case-insensitive startsWith.
const attestationPattern = /^waza-review-author-v1 ([a-f0-9]{40}) ([a-z0-9.-]+)$/;
const readyEvents = new Set(['opened', 'reopened', 'ready_for_review', 'synchronize']);
// Attributes from the empty tree stop the checkout's unpinned .gitattributes from moving function boundaries, so no
// repository content beyond the bound commits and the publisher's pinned blobs can change the reviewed bytes.
const diffOptions = ['--attr-source=4b825dc642cb6eb9a060e54bf8d69288fbee4904', 'diff', '--no-ext-diff', '--no-textconv', '--no-renames'];
const patchCap = 96 * 1024;
const gitCap = 64 * 1024 * 1024;
const repo = 'repos/microsoft/waza';
const api = (...args) => JSON.parse(execFileSync('gh', ['api', '--hostname', 'github.com', ...args], { timeout: 30_000 }));
async function writer(user, get) {
  if (user?.type !== 'User' || !Number.isSafeInteger(user.id) || !/^[a-zA-Z0-9-]{1,39}$/.test(user.login)) return false;
  const role = await get(`${repo}/collaborators/${user.login}/permission`);
  return role.user?.id === user.id && ['write', 'admin'].includes(role.permission);
}
async function sourceFromEvent(event, env, get = api, wait = delay, admit = async () => true) {
  const dispatch = env.GITHUB_EVENT_NAME === 'workflow_dispatch';
  const comment = env.GITHUB_EVENT_NAME === 'issue_comment';
  const source = {
    event: 'pull_request',
    repository: env.GITHUB_REPOSITORY, target: env.GITHUB_SHA,
    run: env.GITHUB_RUN_ID, attempt: env.GITHUB_RUN_ATTEMPT,
  };
  const pr = dispatch ? Number(event.inputs?.pr) : comment ? event.issue?.number : event.number;
  const original = event.pull_request, assertedHead = attestationPattern.exec(event.comment?.body)?.[1];
  const retarget = event?.action === 'edited' && typeof event.changes?.base?.ref?.from === 'string';
  if (env.GITHUB_REF !== 'refs/heads/main' || !Number.isSafeInteger(pr) || pr <= 0 ||
    (dispatch ? !await writer(event.sender, get) : comment ? event.action !== 'created' || !event.issue?.pull_request ||
      !assertedHead || !Number.isSafeInteger(event.comment.id) || event.comment.id <= 0 ||
      !await writer(event.comment.user, get) : env.GITHUB_EVENT_NAME !== 'pull_request_target' ||
      (!readyEvents.has(event.action) && !retarget) || original?.number !== pr)) throw new Error('Invalid review trigger');
  let admitted;
  for (let attempt = 0; attempt < 5; attempt++) {
    const live = await get(`${repo}/pulls/${pr}`);
    if (live.number !== pr || live.state !== 'open' || live.draft !== false ||
      live.base?.ref !== 'main' || live.base.repo?.full_name !== source.repository ||
      (dispatch && live.head?.sha !== event.inputs?.head) ||
      (comment && live.head?.sha !== assertedHead) || (admitted && live.head?.sha !== admitted) ||
      (!dispatch && !comment && (live.base.sha !== original.base?.sha || live.head?.sha !== original.head?.sha))) {
      throw new Error('PR no longer matches the review event');
    }
    // Admission precedes test-merge readiness, so an unadmitted PR never fails on conflicts or a slow merge.
    if (!admitted) {
      admitted = live.head?.sha;
      if (!await admit({ pr, head: admitted })) return null;
    }
    if (live.mergeable === false) throw new Error('PR has merge conflicts');
    if (live.mergeable === true && live.merge_commit_sha) {
      Object.assign(source, { pr, head: live.head?.sha, base: live.base.sha, target: live.merge_commit_sha });
      break;
    }
    if (attempt === 4) throw new Error('GitHub test merge is still pending');
    await wait(2_000);
  }
  validateSource(source);
  return source;
}
function localGit(cwd) {
  return (...args) => execFileSync('git', ['--no-replace-objects', ...args],
    { cwd, timeout: 15_000, maxBuffer: gitCap, stdio: ['ignore', 'pipe', 'pipe'] });
}
const oversized = message => Object.assign(new Error(`Patch ${message}, over the ${patchCap / 1024} KiB review cap. ` +
  'Route: split this PR into a stack of layers that each fit (AGENTS.md "PR size and stacking"); ' +
  'the admin lane covers only CODEOWNERS paths.'), { oversize: true });
const lockfile = path => /(?:^|\/)(?:package-lock\.json|npm-shrinkwrap\.json|go\.sum)$/.test(path);
const absent = /^0{6} 0{40}$/;
// Blob ids come from the diff itself, so no path is ever reinterpreted as a pathspec when it is read.
function rawChanges(git, range) {
  const records = git(...diffOptions, '--raw', '-z', '--no-abbrev', ...range).toString().split('\0');
  const changes = [];
  for (let i = 0; i + 1 < records.length; i += 2) {
    const [, oldMode, newMode, oldOid, newOid] = /^:(\d{6}) (\d{6}) ([0-9a-f]{40}) ([0-9a-f]{40}) [A-Z]$/.exec(records[i]) ?? [];
    if (!oldMode) throw new Error('Unrecognized raw diff record');
    changes.push({ path: records[i + 1], oldMode, newMode, oldOid, newOid });
  }
  return changes;
}
function lockfileChanges(changes) {
  return changes.filter(({ path }) => lockfile(path)).map(({ path, oldMode, newMode, oldOid, newOid }) =>
    ({ path, before: `${oldMode} ${oldOid}`, after: `${newMode} ${newOid}` })).sort((a, b) => a.path < b.path ? -1 : 1);
}
// Each parser requires image data and walks the format to its end marker, where the blob must end, so appended payloads are refused.
function png(b) {
  if (!b.subarray(0, 8).equals(Buffer.from('89504e470d0a1a0a', 'hex'))) return false;
  let idat = 0;
  for (let at = 8; at + 12 <= b.length;) {
    const size = b.readUInt32BE(at), end = at + 12 + size, type = b.toString('latin1', at + 4, at + 8);
    if (end > b.length || !/^[A-Za-z]{4}$/.test(type) || (at === 8) !== (type === 'IHDR') || (type === 'IHDR' && size !== 13) ||
      crc32(b.subarray(at + 4, end - 4)) !== b.readUInt32BE(end - 4)) return false;
    if (type === 'IDAT') idat += size;
    if (type === 'IEND') return end === b.length && size === 0 && idat > 0;
    at = end;
  }
  return false;
}
function jpeg(b) {
  if (b[0] !== 0xff || b[1] !== 0xd8) return false;
  const restart = marker => marker >= 0xd0 && marker <= 0xd7;
  let frame = false, scan = false;
  for (let at = 2; b[at] === 0xff;) {
    while (b[at] === 0xff) at++;
    const marker = b[at++];
    if (marker === 0xd9) return at === b.length && scan;
    if (restart(marker) || marker === 0x01) continue;
    if (marker === undefined || marker === 0x00 || at + 2 > b.length || b.readUInt16BE(at) < 2) return false;
    const length = b.readUInt16BE(at), sof = marker >= 0xc0 && marker <= 0xcf && ![0xc4, 0xc8, 0xcc].includes(marker);
    // Header minimums count at least one component; an out-of-range count byte is undefined and fails the comparison.
    if (sof && !(b[at + 7] > 0 && length >= 8 + 3 * b[at + 7])) return false;
    if (marker === 0xda && !(frame && b[at + 2] > 0 && length >= 6 + 2 * b[at + 2])) return false;
    frame ||= sof;
    at += length;
    if (marker !== 0xda) continue;
    // Entropy-coded scan data ends at the first marker that is neither a stuffed zero nor a restart.
    const coded = at;
    while (at < b.length && !(b[at] === 0xff && b[at + 1] !== 0x00 && !restart(b[at + 1]))) at++;
    if (at === coded) return false;
    scan = true;
  }
  return false;
}
function gif(b) {
  if (b.length < 13 || !/^GIF8[79]a$/.test(b.toString('latin1', 0, 6))) return false;
  const table = flags => flags & 0x80 ? 3 << ((flags & 7) + 1) : 0;
  let at = 13 + table(b[10]), image = false;
  const blocks = () => {
    while (at < b.length && b[at] !== 0) at += b[at] + 1;
    return ++at <= b.length;
  };
  while (at < b.length) {
    const kind = b[at++];
    if (kind === 0x3b) return at === b.length && image;
    if (kind === 0x21) at++;
    else if (kind === 0x2c && at + 9 <= b.length) {
      at += 10 + table(b[at + 8]);
      // Every image's first sub-block after the LZW minimum code size must carry image data.
      if (!(b[at] > 0)) return false;
      image = true;
    }
    else return false;
    if (!blocks()) return false;
  }
  return false;
}
function webp(b) {
  if (b.length < 20 || b.toString('latin1', 0, 4) !== 'RIFF' || b.toString('latin1', 8, 12) !== 'WEBP' ||
    b.readUInt32LE(4) + 8 !== b.length || !['VP8 ', 'VP8L', 'VP8X'].includes(b.toString('latin1', 12, 16))) return false;
  const walk = (start, end, counts) => {
    let at = start, image = false;
    while (at + 8 <= end) {
      const type = b.toString('latin1', at, at + 4), size = b.readUInt32LE(at + 4), data = at + 8;
      if (size > end - data) return false;
      // A recognized frame chunk that fails validation rejects the image, even beside a valid frame.
      const counted = counts(type, data, size);
      if (counted === false) return false;
      image ||= counted;
      at = data + size + (size & 1);
    }
    return at === end && image;
  };
  // A frame needs a VP8L or VP8 chunk holding its whole header and signature; an ANMF needs its header and a nested frame.
  const frame = (type, data, size) => type === 'VP8L' ? size >= 5 && b[data] === 0x2f :
    type === 'VP8 ' ? size >= 10 && b.toString('hex', data + 3, data + 6) === '9d012a' : undefined;
  return walk(12, b.length, (type, data, size) => type === 'ANMF' ? size >= 24 && walk(data + 16, data + size, frame) :
    frame(type, data, size));
}
const rasters = [[/\.png$/i, png], [/\.jpe?g$/i, jpeg], [/\.gif$/i, gif], [/\.webp$/i, webp]];
const imageRoots = ['docs/images/', 'site/public/images/', 'web/public/'];
// A generated file's bytes are omitted because the required check named here fails unless they equal its generator's output,
// so the reviewer judges the generator's text diff instead.
const generated = new Map([['.docs/waza-explained-simply.pptx', { generator: '.docs/build_deck.py', check: 'Lint' }]]);
// The tool-free reviewer cannot judge binary bytes, so only declared generated files and verified raster images under image roots
// may change beside text.
function binaryManifest(git, changes, binaries) {
  // A mode-only change is not binary, so every change to a declared path is checked here.
  for (const { path, oldMode, newMode } of changes) {
    if (generated.has(path) && (newMode !== '100644' || !['000000', '100644'].includes(oldMode)))
      throw new Error(`Generated file ${JSON.stringify(path)} must stay a regular non-executable file`);
  }
  const records = changes.filter(({ path }) => binaries.has(path)).map(({ path, oldMode, newMode, oldOid, newOid }) => {
    const declared = generated.get(path);
    if (declared) return JSON.stringify({ path, blob: newOid, ...declared });
    const parse = imageRoots.some(root => path.startsWith(root)) && rasters.find(([extension]) => extension.test(path))?.[1];
    const side = (mode, oid) => {
      if (mode === '000000') return [null, null];
      const bytes = parse && mode === '100644' ? git('cat-file', 'blob', oid) : null;
      if (!bytes || !parse(bytes)) throw new Error(`Binary change to ${JSON.stringify(path)} is not an allowlisted raster image`);
      return [oid, bytes.length];
    };
    const [[oldBlob, oldSize], [newBlob, newSize]] = [side(oldMode, oldOid), side(newMode, newOid)];
    return JSON.stringify({ path, oldBlob, newBlob, oldSize, newSize });
  });
  if (records.length !== binaries.size) throw new Error('Binary diff paths do not match the raw diff');
  return records.length ? ['waza-binary-summary-v1: generated by the review harness from the base and test-merge blobs. ' +
    'Each JSON record is one binary file whose bytes are omitted from the patch. A record with oldBlob and newBlob is a verified ' +
    'PNG, JPEG, GIF or WebP image; null marks an absent side. A record with generator and check is a declared generated file: ' +
    'the required status named by check fails unless these bytes equal the generator\'s output, so judge the generator\'s diff.',
  ...records, ''].join('\n') : '';
}
function blob(git, side) {
  if (absent.test(side)) return '';
  const [mode, oid] = side.split(' ');
  if (!['100644', '100755'].includes(mode)) throw new Error(`mode ${mode} is not a regular file`);
  return new TextDecoder('utf-8', { fatal: true }).decode(git('cat-file', 'blob', oid));
}
// Arrays and scalars are compared whole; objects recurse so each record names one changed value.
function delta(before, after, path = [], out = []) {
  const object = value => value !== null && typeof value === 'object' && !Array.isArray(value);
  if (object(before) && object(after)) {
    for (const key of [...new Set([...Object.keys(before), ...Object.keys(after)])].sort())
      delta(before[key], after[key], [...path, key], out);
  } else if (JSON.stringify(before) !== JSON.stringify(after)) {
    out.push(before === undefined ? [path, '+', after] : after === undefined ? [path, '-', before] : [path, '~', before, after]);
  }
  return out;
}
function npmSummary(before, after) {
  const parse = text => {
    const lock = text ? JSON.parse(text) : { packages: {} };
    if (lock === null || typeof lock.packages !== 'object' || lock.packages === null || Array.isArray(lock.packages))
      throw new Error('lockfile has no packages map');
    return lock;
  };
  const [old, now] = [parse(before), parse(after)], lines = [], flags = [];
  const host = url => { try { return new URL(url).host; } catch { return url; } };
  // A conventional registry tarball is derivable from name, version and host, so only its host is shown.
  const shown = (key, entry) => {
    if (!entry || typeof entry !== 'object') return entry;
    const name = entry.name ?? key.slice(key.lastIndexOf('node_modules/') + 13);
    const tarball = `/${name}/-/${name.split('/').at(-1)}-${entry.version}.tgz`;
    // Only the exact reconstructed URL is compacted; any query, credentials, port or fragment keeps the full URL.
    const [, registry, path] = /^https:\/\/([a-z0-9.-]+)(\/[^?#]*)$/i.exec(entry.resolved ?? '') ?? [];
    const resolved = path === tarball ? `conventional tarball on ${registry}` : entry.resolved;
    const integrity = typeof entry.integrity === 'string' ? `${entry.integrity.slice(0, 24)}…` : entry.integrity;
    return { ...entry, ...(resolved !== undefined && { resolved }), ...(integrity !== undefined && { integrity }) };
  };
  const { packages: oldPackages, ...oldTop } = old, { packages: newPackages, ...newTop } = now;
  const top = delta(oldTop, newTop);
  const hosts = new Set(Object.values(oldPackages).map(entry => typeof entry?.resolved === 'string' && host(entry.resolved)));
  if (top.length) lines.push(JSON.stringify(['~', '(lockfile)', top]));
  for (const key of [...new Set([...Object.keys(oldPackages), ...Object.keys(newPackages)])].sort()) {
    const a = oldPackages[key], b = newPackages[key];
    const changes = delta(shown(key, a), shown(key, b));
    if (!changes.length && JSON.stringify(a) === JSON.stringify(b)) continue;
    lines.push(JSON.stringify(a === undefined ? ['+', key, shown(key, b)] : b === undefined ? ['-', key, shown(key, a)] : ['~', key, changes]));
    if (b?.resolved !== undefined && shown(key, b).resolved === b.resolved) flags.push(['nonconventional resolved URL', key, b.resolved]);
    if (a?.resolved && b?.resolved && host(a.resolved) !== host(b.resolved)) flags.push(['resolved host changed', key, host(a.resolved), host(b.resolved)]);
    else if (!a?.resolved && typeof b?.resolved === 'string' && !hosts.has(host(b.resolved))) flags.push(['new resolved host', key, host(b.resolved)]);
    const registry = key.includes('node_modules/') && !b?.link && !b?.inBundle;
    if (b && !b.integrity && (b.resolved || registry)) flags.push(['no integrity', key]);
    if (a && b && a.integrity !== b.integrity && a.version === b.version && a.resolved === b.resolved)
      flags.push(['integrity changed without a version or URL change', key]);
    if (b?.hasInstallScript === true && a?.hasInstallScript !== true) flags.push(['install script', key, b.version]);
  }
  return [...flags.map(flag => `! ${JSON.stringify(flag)}`), ...lines];
}
function goSumSummary(before, after) {
  const parse = text => {
    const sums = new Map();
    for (const line of text.split('\n').filter(Boolean)) {
      const [, module, version, hash] = /^(\S+) (\S+) (h1:[A-Za-z0-9+/=]+)$/.exec(line) ?? [];
      if (!hash) throw new Error('unrecognized go.sum line');
      if (sums.has(`${module} ${version}`)) throw new Error(`duplicate go.sum entry for ${module} ${version}`);
      sums.set(`${module} ${version}`, { module, version, hash });
    }
    return sums;
  };
  const [old, now] = [parse(before), parse(after)], modules = new Map(), flags = [];
  for (const key of new Set([...old.keys(), ...now.keys()])) {
    const a = old.get(key), b = now.get(key), { module, version } = a ?? b;
    if (a && b) {
      if (a.hash !== b.hash) flags.push(`! ${JSON.stringify(['hash changed for the same version', module, version])}`);
      continue;
    }
    if (!modules.has(module)) modules.set(module, { '-': [], '+': [] });
    modules.get(module)[a ? '-' : '+'].push(`${version} ${(a ?? b).hash}`);
  }
  return [...flags.sort(), ...[...modules].sort(([x], [y]) => x < y ? -1 : 1)
    .map(([module, { '-': removed, '+': added }]) => JSON.stringify([module, removed.sort(), added.sort()]))];
}
// Raw diff lines always carry a +, -, space or backslash prefix, so PR content cannot forge this unprefixed section.
function lockfileSummary(git, locks) {
  const sections = ['waza-lockfile-summary-v1: generated by the review harness from the base and test-merge blobs. ' +
    'It replaces the raw hunks of each file below. Records are JSON; integrity values are truncated; "!" lines flag supply-chain changes.'];
  for (const { path, before, after } of locks) {
    const [old, now] = [blob(git, before), blob(git, after)];
    const lines = path.endsWith('go.sum') ? goSumSummary(old, now) : npmSummary(old, now);
    const [oldMode, newMode] = [before, after].map(side => absent.test(side) ? null : side.slice(0, 6));
    const mode = oldMode && newMode && oldMode !== newMode ? [`! ${JSON.stringify(['file mode', oldMode, newMode])}`] : [];
    sections.push(`== ${JSON.stringify(path)}`, ...mode, ...lines);
  }
  return `${sections.join('\n')}\n`;
}
function testMergeBase(source, git) {
  const parents = git('show', '-s', '--format=%P', source.target).toString().trim().split(' ');
  if (parents.length !== 2 || parents[1] !== source.head) throw new Error('Test-merge parents do not match the pull request');
  return parents[0];
}
async function bindTestMergeBase(source, git, get) {
  // GitHub can regenerate a test merge while the PR API still reports its old base SHA.
  const reviewed = { ...source, base: testMergeBase(source, git) };
  validateSource(reviewed);
  const ref = await get(`${repo}/git/ref/heads/main`);
  const main = ref?.object?.sha;
  if (ref?.ref !== 'refs/heads/main' || ref.object?.type !== 'commit' ||
    typeof main !== 'string' || main.length !== 40 || !/^[a-f0-9]+$/.test(main)) throw new Error('Invalid main ref');
  const compare = await get(`${repo}/compare/${main}...${reviewed.base}?per_page=1`);
  if (!['behind', 'identical'].includes(compare?.status) || compare.base_commit?.sha !== main ||
    compare.merge_base_commit?.sha !== reviewed.base) throw new Error('Test-merge base is not on main');
  return reviewed;
}
function captureSnapshot(source, git) {
  validateSource(source);
  if (testMergeBase(source, git) !== source.base) throw new Error('Test-merge parents do not match the pull request');
  const range = [source.base, source.target, '--'];
  const changes = git(...diffOptions, '--numstat', '-z', ...range).toString().split('\0').filter(Boolean);
  const binaries = new Set(changes.filter(change => change.startsWith('-\t-\t')).map(change => change.slice(4)));
  const raw = rawChanges(git, range), manifest = binaryManifest(git, raw, binaries);
  const excluded = paths => paths.map(path => `:(exclude,literal)${path}`);
  const notice = message => console.error(`::notice title=Independent review::${message}`);
  // The tool-free reviewer sees only this patch, so whole functions expose guards and early returns between hunks.
  const fit = (paths, summary = '') => {
    for (const context of [['--function-context'], []]) {
      let patch;
      try {
        patch = Buffer.concat([git(...diffOptions, '--no-color', ...context, ...range, ...paths), Buffer.from(summary + manifest)]);
      } catch (error) {
        if (error.code !== 'ENOBUFS') throw error;
      }
      if (patch && patch.length <= patchCap) return patch;
      if (context.length) notice(`Whole-function patch exceeds ${patchCap / 1024} KiB; reviewing the 3-line-context patch`);
    }
  };
  let patch = fit(binaries.size ? ['.', ...excluded([...binaries])] : []), size;
  const locks = patch ? [] : lockfileChanges(raw);
  if (!patch && locks.length) {
    notice(`3-line-context patch exceeds ${patchCap / 1024} KiB; summarizing ${locks.length} lockfile(s)`);
    let summary;
    try { summary = lockfileSummary(git, locks); } catch (error) {
      // execFileSync failures carry the process result; parse and decode failures are lockfile content.
      if (error.code !== 'ENOBUFS' && error.stdout !== undefined) throw error;
      throw oversized(`exceeds the cap and its lockfiles cannot be summarized (${error.message})`);
    }
    size = Buffer.byteLength(summary);
    patch = fit(['.', ...excluded([...binaries, ...locks.map(({ path }) => path)])], summary);
  }
  if (!patch) throw oversized(locks.length ? `is still over the cap after summarizing lockfiles (summary ${size} bytes)` : 'exceeds the cap');
  // The manifest alone gives the tool-free reviewer nothing to judge, so a binary-only change is still empty.
  if (patch.length === Buffer.byteLength(manifest) || patch.includes(0)) {
    throw new Error('Empty or binary diff is not eligible for review');
  }
  const text = new TextDecoder('utf-8', { fatal: true }).decode(patch);
  // Raw diff lines are prefixed, so an unprefixed Binary line means a binary path escaped its exclusion.
  if (/^Binary files /m.test(text)) throw new Error('Empty or binary diff is not eligible for review');
  if (/^[-+ ](?:version https:\/\/git-lfs\.github\.com\/spec\/v1|oid sha256:[0-9a-f]{64})\r?$/m.test(text))
    throw new Error('LFS object changes cannot be reviewed as text');
  return text;
}
async function authorProof({ pr, head, commentId }, get = api) {
  if (!Number.isSafeInteger(pr) || pr <= 0 || !/^[a-f0-9]{40}$/.test(head)) throw new Error('Invalid author subject');
  const pages = await get(`${repo}/issues/${pr}/comments?per_page=100`, '--paginate', '--slurp');
  const approved = [];
  let forged = false;
  // Any non-writer or malformed attestation fails; a writer's attestation for an earlier head is skipped.
  for (const comment of pages.flat()) {
    if (typeof comment?.body !== 'string' || !attestationPrefix.test(comment.body)) continue;
    const [, claimed, model] = attestationPattern.exec(comment.body) ?? [];
    const wellFormed = claimed && modelFamily(model) && Number.isSafeInteger(comment.id) && comment.id > 0;
    if (!await writer(comment.user, get)) forged = true;
    else if (!wellFormed) throw new Error(`PR ${pr} has a malformed author attestation`);
    else if (claimed === head) approved.push({ pr, head, model, attestation: comment.id });
  }
  if (forged) throw new Error(`PR ${pr} has an author attestation from a non-writer`);
  if (approved.length > 1) throw new Error(`PR ${pr} has conflicting author attestations for ${head}`);
  if (commentId !== undefined && approved[0]?.attestation !== commentId)
    throw new Error('Triggering comment is not the verified author attestation');
  if (!approved.length) return null;
  const live = await get(`${repo}/pulls/${pr}`);
  if (live.head?.sha !== head || (live.user?.id === 49699333) !== (approved[0].model === 'dependabot'))
    throw new Error('Author attribution did not match the live GitHub PR');
  return approved[0];
}
// A PR without a qualifying attestation for its current head yields no evidence, so no receipt is ever posted for it.
async function reviewInput(event, env, get, git, wait = delay) {
  const commentId = env.GITHUB_EVENT_NAME === 'issue_comment' ? event.comment.id : undefined;
  const prove = pull => authorProof({ ...pull, commentId }, get);
  let awaiting;
  let source = await sourceFromEvent(event, env, get, wait, async pull => {
    const proof = await prove(pull);
    if (!proof || !candidates([proof]).length) awaiting = { ...pull, routed: proof?.model };
    return !awaiting;
  });
  if (!source) return { awaiting };
  git('fetch', '--no-tags', '--depth=2', 'origin', source.target);
  source = await bindTestMergeBase(source, git, get);
  // Proving again once the test merge is ready catches attestations that changed while it was polled.
  const author = await prove({ pr: source.pr, head: source.head });
  if (!author) throw new Error(`PR ${source.pr} needs one authorized author attestation for its head`);
  const diff = captureSnapshot(source, git);
  return { source: { ...source, reviewSha256: reviewSha256(diff) }, authors: [author], diff };
}
async function main(env = process.env, get = api, git = localGit(process.cwd()), wait = delay) {
  const input = await reviewInput(JSON.parse(readFileSync(env.GITHUB_EVENT_PATH, 'utf8')), env, get, git, wait);
  if (input.awaiting) {
    const { pr, head, routed } = input.awaiting;
    const notice = routed ? `an effective author model attestation for ${head}; ${routed} is routed` : `author attestation for ${head}`;
    console.error(`::notice title=Independent review::PR #${pr} awaiting ${notice}`);
    appendFileSync(env.GITHUB_OUTPUT, 'awaiting=true\n');
  } else process.stdout.write(`${JSON.stringify(input)}\n`);
}
// Workflow commands end at a newline, so lockfile-derived text must not start a new command.
const failure = error => {
  const message = String(error.message).replace(/%/g, '%25').replace(/\r/g, '%0D').replace(/\n/g, '%0A');
  return error.oversize ? `::error title=Independent review oversize::${message}` : message;
};
if (require.main === module) main().catch(error => {
  console.error(failure(error));
  process.exitCode = 1;
});
module.exports = { api, authorProof, captureSnapshot, failure, localGit, main, reviewInput, sourceFromEvent, writer };
