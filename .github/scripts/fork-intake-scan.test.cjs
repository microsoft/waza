'use strict';

const assert = require('node:assert/strict');
const test = require('node:test');
const { addedLines, emails, publicIPv4s, safePath, scanFiles, treeHosts, urlHosts } = require('./fork-intake-scan.cjs');

const patchOf = (...lines) => `@@ -0,0 +1,${lines.length} @@\n${lines.map(line => `+${line}`).join('\n')}`;
const scanOne = (filename, ...lines) => scanFiles([{ filename, additions: lines.length, patch: patchOf(...lines) }]);
// Seeded values are assembled at runtime so this file does not itself trip secret scanners.
const SEEDS = {
  'private key': `-----BEGIN RSA ${'PRIVATE'} KEY-----`,
  'access token': `token := "ghp_${'a'.repeat(36)}"`,
  'email address': 'contact jane.doe@contoso.com for access',
  'phone number': 'call (425) 555-0100 today',
  'IP address': 'server = "52.168.12.7"',
};

test('flags seeded personal data and secrets without echoing the values', () => {
  for (const [rule, line] of Object.entries(SEEDS)) {
    const { blocking } = scanOne('cmd/waza/main.go', 'ok', line);
    assert.deepEqual(blocking, [`cmd/waza/main.go:2 adds what looks like a ${rule}.`], rule);
  }
});

test('ordinary code, placeholders and reserved ranges are not flagged', () => {
  const { blocking } = scanOne('cmd/waza/main.go',
    'author: 7681382+spboyer@users.noreply.github.com', 'mail: user@example.com, dev@acme.test',
    'git clone git@github.com:microsoft/waza.git', '@app.get("/health")', 'version 1.2.3', 'go 1.27.5',
    'addr := "127.0.0.1:8080"; lan := "192.168.1.10"; doc := "203.0.113.5"', 'v1.2.3.4', 'when := "2026-12-29"',
    'ratio := 3.14159', 'https://user@example.com/path', 'sk-short', 'id 425-555-01000', '999.1.1.1');
  assert.deepEqual(blocking, []);
  assert.deepEqual(emails('a@b.co x@y.example').map(match => match[0]), ['a@b.co']);
  assert.deepEqual(emails('jane+noreply@contoso.com noreply@contoso.com 1+x@users.noreply.github.com').map(m => m[0]),
    ['jane+noreply@contoso.com'], 'only real no-reply formats are exempt');
  assert.deepEqual(publicIPv4s('192.0.0.8 192.88.99.1 198.18.0.1 198.19.255.1 198.20.0.1').map(m => m[0]), ['198.20.0.1']);
  assert.equal(publicIPv4s('8.8.8.8 10.1.2.3 01.2.3.4').length, 1);
});

test('maintainer review flags sensitive paths, renames, network code, new hosts and unscannable files', () => {
  const files = [
    { filename: '.github/workflows/x.yml', additions: 1, patch: patchOf('on: push') },
    { filename: 'internal/usagetelemetry/send.go', additions: 1, patch: patchOf('x := 1') },
    { filename: 'docs/old.md', previous_filename: 'go.mod', additions: 0, patch: '' },
    { filename: 'internal/x/client.go', additions: 2, patch: patchOf('import "net/http"', 'u := "https://collector.evil.io/x"') },
    { filename: 'docs/links.md', additions: 1, patch: patchOf('see https://GitHub.com/microsoft/waza and https://www.github.com/') },
    { filename: 'web/public/logo.png', additions: 3 },
  ];
  const { blocking, review } = scanFiles(files, new Set(['github.com']));
  assert.deepEqual(blocking, []);
  assert.deepEqual(review, [
    '.github/workflows/x.yml changes a workflow or repository automation path.',
    'internal/usagetelemetry/send.go changes a telemetry path.',
    'docs/old.md changes a dependency manifest path.',
    'internal/x/client.go adds network client code.',
    'web/public/logo.png could not be fully scanned (missing or incomplete patch); review it by hand.',
    'Adds 1 outbound URL host(s) not found in the base tree.',
  ]);
});

test('tracks new-file line numbers across hunks and ignores removed lines', () => {
  const patch = '@@ -1,2 +1,2 @@\n context\n-gone\n+first\n@@ -10,0 +20,2 @@\n+second\n+third\n\\ No newline at end of file';
  assert.deepEqual(addedLines(patch), [{ number: 2, text: 'first' }, { number: 20, text: 'second' }, { number: 21, text: 'third' }]);
});

test('untrusted file names are only reported in a plain path alphabet', () => {
  assert.equal(safePath('web/src/App.tsx'), 'web/src/App.tsx');
  for (const hostile of ['a\n::error::x', 'a b.go', '%0A.go', 'x'.repeat(201)]) {
    assert.equal(safePath(hostile), '(file with an unprintable name)');
  }
  for (const basename of ['reviewer@contoso.com', '52.168.12.7.txt', `ghp_${'a'.repeat(36)}.txt`]) {
    assert.equal(safePath(`docs/${basename}`), 'docs/[redacted]');
  }
  assert.equal(safePath('valid-looking.go\n'), '(file with an unprintable name)');
});

test('recognizes PGP, mail links and sentence punctuation without matching longer numeric runs', () => {
  const { blocking } = scanOne('readme.md', `-----BEGIN PGP ${'PRIVATE'} KEY BLOCK-----`,
    'mailto:reviewer@contoso.com', 'contact git@contoso.com', 'Call (425) 555-0100.',
    'Connect to 52.168.12.7.', 'version 52.168.12.7.8', 'invalid 425-555-0100.12',
    'git@github.com:microsoft/waza.git');
  assert.deepEqual(blocking.map(x => x.replace(/^.*? adds what looks like a /, '')),
    ['private key.', 'email address.', 'email address.', 'phone number.', 'IP address.']);
});

test('missing binary and partial patches are incomplete; available lines still get scanned', () => {
  const { incomplete, blocking, review } = scanFiles([
    { filename: 'binary.png', status: 'added', additions: 0 },
    { filename: 'deleted.png', status: 'removed', additions: 0 },
    { filename: 'partial.md', status: 'modified', additions: 2, patch: patchOf('contact reviewer@contoso.com') },
  ]);
  assert.equal(incomplete, 2);
  assert.equal(blocking.length, 1);
  assert.equal(review.length, 2);
});

test('flags global IPv6 literals but not documentation, local or malformed addresses', () => {
  const { blocking } = scanOne('config.yml', 'host: https://[2606:4700::1111]:443/',
    'connect to 2a00:1450::200e.', 'examples: 2001:db8::1 3fff:abc::1 3fff:00a::1 3fff::1',
    'local: fd00::1 fe80::1 ::1', 'bad: 2606:4700:::1111 or 2606:4700::1111zz');
  assert.deepEqual(blocking, [
    'config.yml:1 adds what looks like a IP address.',
    'config.yml:2 adds what looks like a IP address.',
  ]);
});

test('URL hosts are normalized and the base tree hosts are discoverable', () => {
  assert.deepEqual(urlHosts('http://WWW.Contoso.com:8080/a https://localhost/x http://127.0.0.1/ https://api.example.com'), ['contoso.com']);
  assert.deepEqual(urlHosts('HTTPS://user:pass@Collector.Evil.io/x https://@a.io'), ['collector.evil.io', 'a.io']);
  for (const line of ['resp, err := http.DefaultClient.Do(req)', 'c := &http.Client{}', 'r = requests.get(url)',
    "https.request(options, cb)", 'import httpx', 'tls.connect(443, host)',
    'c.httpClient.Do(req)', 'http.DefaultTransport.RoundTrip(req)']) {
    const { review } = scanFiles([{ filename: 'x/y.go', additions: 1, patch: patchOf(line) }]);
    assert.deepEqual(review, ['x/y.go adds network client code.'], line);
  }
  const hosts = treeHosts();
  assert.ok(hosts.has('github.com'), 'the repository references github.com');
  assert.ok(hosts.size > 10);
});
