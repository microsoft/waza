import { spawnSync } from 'node:child_process';
import { mkdtempSync, readFileSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { test } from 'node:test';
import assert from 'node:assert/strict';

const installer = new URL('../../skills/waza-talk/scripts/install-cracktro.mjs', import.meta.url).href;

for (const scenario of ['normal', 'concurrent', 'metadata', 'copy', 'force']) {
  test(`Cracktro installer: ${scenario}`, (t) => {
    const cwd = mkdtempSync(join(tmpdir(), 'waza-installer-test-'));
    t.after(() => rmSync(cwd, { recursive: true, force: true }));
    const script = `
      import childProcess from 'node:child_process';
      import fs from 'node:fs';
      import { mkdirSync, writeFileSync } from 'node:fs';
      import { join, resolve } from 'node:path';
      import { syncBuiltinESMExports } from 'node:module';
      const dest = join('.agents', 'skills', 'cracktro');
      const originalWrite = fs.writeFileSync;
      const originalCopy = fs.copyFileSync;
      let competed = false;
      fs.copyFileSync = (source, target, ...options) => {
        if (${JSON.stringify(scenario)} === 'copy' && !competed && resolve(target) === resolve(dest, 'asset.txt')) {
          competed = true;
          originalWrite(target, 'keep competing asset edits');
        }
        return originalCopy(source, target, ...options);
      };
      fs.writeFileSync = (file, data, ...options) => {
        if (${JSON.stringify(scenario)} === 'metadata' && !competed && resolve(file) === resolve(dest, 'SKILL.md')) {
          competed = true;
          originalWrite(file, 'keep competing metadata edits');
        }
        return originalWrite(file, data, ...options);
      };
      childProcess.execFileSync = (command, args) => {
        if (command === process.execPath) return 'v0.2.0';
        if (command !== 'git') throw new Error('Unexpected process: ' + command);
        if (args.includes('clone')) {
          const source = join(args.at(-1), 'skills', 'cracktro');
          mkdirSync(source, { recursive: true });
          writeFileSync(join(source, 'SKILL.md'), '---\\nname: cracktro\\n---\\n');
          writeFileSync(join(source, 'asset.txt'), 'upstream asset');
          if (['concurrent', 'force'].includes(${JSON.stringify(scenario)})) {
            mkdirSync(dest, { recursive: true });
            writeFileSync(join(dest, 'local.txt'), 'keep my edits');
          }
          return '';
        }
        if (args.at(-1) === 'HEAD') return 'd9b2c4ea151978a4ae0d4c1cf69ee0a9e94769cf';
        if (args.at(-1) === 'HEAD:skills/cracktro') return 'verified-tree';
        throw new Error('Unexpected git arguments: ' + args.join(' '));
      };
      syncBuiltinESMExports();
      ${scenario === 'force' ? "process.argv.push('--force');" : ''}
      await import(${JSON.stringify(installer)});
    `;
    const result = spawnSync(process.execPath, ['--input-type=module', '--eval', script], {
      cwd,
      encoding: 'utf8',
    });
    assert.ifError(result.error);
    const dest = join(cwd, '.agents', 'skills', 'cracktro');
    if (scenario === 'copy') {
      assert.notEqual(result.status, 0, 'must reject a leaf created immediately before copy');
      assert.match(result.stderr, /EEXIST/);
      assert.equal(readFileSync(join(dest, 'asset.txt'), 'utf8'), 'keep competing asset edits');
    } else if (scenario === 'metadata') {
      assert.notEqual(result.status, 0, 'must reject competing metadata publication');
      assert.match(result.stderr, /EEXIST/);
      assert.equal(readFileSync(join(dest, 'SKILL.md'), 'utf8'), 'keep competing metadata edits');
    } else if (scenario === 'concurrent') {
      assert.notEqual(result.status, 0, 'must reject a destination created during clone');
      assert.match(result.stderr, /EEXIST/);
      assert.equal(readFileSync(join(dest, 'local.txt'), 'utf8'), 'keep my edits');
      assert.throws(() => readFileSync(join(dest, 'SKILL.md')), { code: 'ENOENT' });
    } else {
      assert.equal(result.status, 0, result.stderr);
      assert.match(readFileSync(join(dest, 'SKILL.md'), 'utf8'), /github-tree-sha: verified-tree/);
      assert.match(result.stdout, /Installed githubnext\/cracktro@v0\.2\.0/);
      assert.equal(readFileSync(join(dest, 'asset.txt'), 'utf8'), 'upstream asset');
      assert.throws(() => readFileSync(join(dest, 'local.txt')), { code: 'ENOENT' });
    }
  });
}
