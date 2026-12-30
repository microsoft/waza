'use strict';

// Deterministic, conservative scan of a fork PR's added lines (#1768). It is a review aid, not proof a
// patch is safe: it never reports matched values, only the rule, a sanitized path and the line number.
const { execFileSync } = require('node:child_process');
const { isIPv6 } = require('node:net');

const BLOCKING_RULES = [
  ['private key', /-----BEGIN (?:[A-Z0-9]+ )*PRIVATE KEY(?: BLOCK)?-----/],
  ['access token', new RegExp([
    '\\b(?:gh[pousr]_[A-Za-z0-9]{36,}|github_pat_[A-Za-z0-9_]{60,})\\b', '\\bAKIA[0-9A-Z]{16}\\b',
    '\\bxox[abposr]-[A-Za-z0-9-]{10,}', '\\bAIza[0-9A-Za-z_-]{35}\\b', 'AccountKey=[A-Za-z0-9+/]{40,}',
    '\\bsk-(?:proj-|ant-)?[A-Za-z0-9_-]{32,}', '\\beyJ[A-Za-z0-9_-]{10,}\\.eyJ[A-Za-z0-9_-]{10,}\\.[A-Za-z0-9_-]{10,}',
  ].join('|'))],
  ['email address', { test: line => emails(line).length > 0 }],
  ['phone number', /(?<![\w.+-])(?:\(\d{3}\) ?\d{3}-\d{4}|\+\d{1,3}[ .-]\(?\d{2,4}\)?[ .-]\d{3,4}[ .-]\d{3,4}|\d{3}-\d{3}-\d{4})(?![\w-]|\.[\w.])/],
  ['IP address', { test: line => publicIPv4s(line).length > 0 || hasPublicIPv6(line) }],
];

const EXAMPLE_DOMAIN = /(?:^|\.)(?:example\.(?:com|org|net)|example|test|invalid|localhost|local)$/i;
const SENSITIVE_PATHS = [
  ['workflow or repository automation', /^\.github\//],
  ['telemetry', /telemetry/i],
  ['dependency manifest', /(?:^|\/)(?:go\.(?:mod|sum|work|work\.sum)|package(?:-lock)?\.json|npm-shrinkwrap\.json|pnpm-lock\.yaml|yarn\.lock|\.npmrc|requirements[^/]*\.txt|pyproject\.toml|Dockerfile)$/],
];
const NETWORK_CLIENT = new RegExp([
  '\\bnet\\/http\\b', '\\bhttp\\.(?:Get|Head|Post|PostForm|NewRequest(?:WithContext)?)\\(', '\\bhttp\\.(?:DefaultClient|Client\\b)',
  '\\bnet\\.Dial', '\\bfetch\\(', '\\baxios\\b', '\\bXMLHttpRequest\\b', '\\bnew WebSocket\\(', '\\bsendBeacon\\(',
  '\\bhttps?\\.(?:request|get)\\(', '\\b(?:net|tls)\\.connect\\(', '\\brequests\\.(?:get|post|put|patch|delete|request|Session)\\b',
  '\\burllib\\b', '\\bhttpx\\b',
  '\\b\\w*(?:client|transport)\\.(?:Do|RoundTrip)\\s*\\(',
].join('|'), 'i');
// Scheme is case-insensitive and userinfo (user:pass@) is skipped so it cannot hide the host.
const URL_HOST = /\bhttps?:\/\/(?:[^\s/?#@'"<>`]*@)?([A-Za-z0-9.-]+)/gi;
const NOREPLY = /^(?:no-?reply)@|@(?:users\.)?noreply\.github\.com$/i;

function emails(line) {
  const text = line.replace(/\bmailto:/gi, ' ');
  return [...text.matchAll(/(?<![\w.%+\/:-])[A-Za-z0-9][A-Za-z0-9._%+-]*@([A-Za-z0-9-]+(?:\.[A-Za-z0-9-]+)*\.[A-Za-z]{2,})\b/g)]
    .filter(({ 0: address, 1: domain, index }) => !NOREPLY.test(address) && !EXAMPLE_DOMAIN.test(domain) &&
      !(/^git@/i.test(address) && /^:[\w/~]/.test(text.slice(index + address.length))));
}

// Private, shared, loopback, link-local, benchmarking and documentation ranges are not personal data.
function publicIPv4s(line) {
  return [...line.matchAll(/(?<![\w.])(\d{1,3})\.(\d{1,3})\.(\d{1,3})\.(\d{1,3})(?!\w|\.[\w.])/g)].filter(([, ...parts]) => {
    const [a, b, c] = parts.map(Number);
    if (parts.some(part => Number(part) > 255 || (part.length > 1 && part.startsWith('0')))) return false;
    return !(a === 0 || a === 10 || a === 127 || a >= 224 || (a === 169 && b === 254) || (a === 172 && b >= 16 && b <= 31) ||
      (a === 192 && b === 168) || (a === 192 && b === 0 && (c === 0 || c === 2)) || (a === 192 && b === 88 && c === 99) ||
      (a === 198 && (b === 18 || b === 19)) || (a === 198 && b === 51 && c === 100) ||
      (a === 203 && b === 0 && c === 113) || (a === 100 && b >= 64 && b <= 127));
  });
}

function hasPublicIPv6(line) {
  for (const [address] of line.matchAll(/(?<![\w:])(?:[23][\da-f]{3}):[\da-f:.]*(?![\w:])/gi)) {
    const candidate = address.replace(/\.$/, '');
    if (isIPv6(candidate) && !/^(?:2001:0?db8:|3fff:(?:0?[\da-f]{1,3})?:)/i.test(candidate)) return true;
  }
  return false;
}

function normalizeHost(host) {
  return host.toLowerCase().replace(/\.+$/, '').replace(/^www\./, '');
}

function urlHosts(text) {
  return [...String(text).matchAll(URL_HOST)].map(match => normalizeHost(match[1]))
    .filter(host => host.includes('.') && !EXAMPLE_DOMAIN.test(host) && !/^127\.|^0\.0\.0\.0$/.test(host));
}

function safePath(path) {
  if (!/^[A-Za-z0-9._/@+-]{1,200}(?![\s\S])/.test(path)) return '(file with an unprintable name)';
  return path.split('/').map(part => BLOCKING_RULES.some(([, pattern]) =>
    pattern.test(part) || pattern.test(part.replace(/\.[A-Za-z]+\w*$/, ''))) ? '[redacted]' : part).join('/');
}

function addedLines(patch) {
  const lines = [];
  let next;
  for (const line of String(patch).split('\n')) {
    const hunk = /^@@ -\d+(?:,\d+)? \+(\d+)(?:,\d+)? @@/.exec(line);
    if (hunk) next = Number(hunk[1]);
    else if (next !== undefined && line.startsWith('+')) lines.push({ number: next++, text: line.slice(1) });
    else if (next !== undefined && line.startsWith(' ')) next++;
  }
  return lines;
}

function scanFiles(files, knownHosts = new Set()) {
  const blocking = [];
  const review = [];
  const newHosts = new Set();
  let incomplete = 0;
  for (const file of files) {
    const path = safePath(file.filename);
    for (const name of [file.filename, file.previous_filename].filter(Boolean)) {
      const sensitive = SENSITIVE_PATHS.find(([, pattern]) => pattern.test(name));
      if (sensitive) {
        review.push(`${path} changes a ${sensitive[0]} path.`);
        break;
      }
    }
    const lines = addedLines(file.patch ?? '');
    if ((file.status !== 'removed' && typeof file.patch !== 'string') || lines.length !== file.additions) {
      incomplete++;
      review.push(`${path} could not be fully scanned (missing or incomplete patch); review it by hand.`);
    }
    let network = false;
    for (const { number, text } of lines) {
      for (const [rule, pattern] of BLOCKING_RULES) {
        if (pattern.test(text)) blocking.push(`${path}:${number} adds what looks like a ${rule}.`);
      }
      network ||= NETWORK_CLIENT.test(text);
      for (const host of urlHosts(text)) if (!knownHosts.has(host)) newHosts.add(host);
    }
    if (network) review.push(`${path} adds network client code.`);
  }
  if (newHosts.size) review.push(`Adds ${newHosts.size} outbound URL host(s) not found in the base tree.`);
  return { blocking, review, incomplete };
}

// Hosts already referenced anywhere in the checked-out (base) tree.
function treeHosts(cwd = process.cwd()) {
  const output = execFileSync('git', ['grep', '-h', '-o', '-I', '-i', '-E', 'https?://([^[:space:]/?#@\'"<>`]*@)?[A-Za-z0-9.-]+'],
    { cwd, encoding: 'utf8', maxBuffer: 256 * 1024 * 1024 });
  return new Set(urlHosts(output));
}

module.exports = { addedLines, emails, publicIPv4s, safePath, scanFiles, treeHosts, urlHosts };
