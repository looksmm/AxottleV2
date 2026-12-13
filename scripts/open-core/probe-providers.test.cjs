'use strict';
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const assert = require('node:assert/strict');
const test = require('node:test');
const { migrate, parseSelection } = require('./probe-providers.cjs');
test('bind only the selected node and individual TCP ports', () => {
  const node = { id: 'a', address: 'node.example' };
  for (const ports of ['', '1-2', '0', '65536', '443,443', '22,', '1.5', '2e2', '1,2,3,4,5,6,7,8,9']) {
    assert.equal(parseSelection([{ node, ports }]), null);
  }
  assert.deepEqual(
    parseSelection([{ node, ports: '443, 2053' }]),
    [443, 2053].map((port) => ({ node_id: 'a', address: 'node.example', port })),
  );
});
const root = process.env.AXOTTLE_UI_136_FIXTURE;
test('settings export replaces former provider editor and keeps other settings', { skip: !root }, (t) => {
  const tmp = fs.mkdtempSync(path.join(os.tmpdir(), 'probe-ui-'));
  t.after(() => fs.rmSync(tmp, { recursive: true, force: true }));
  const dest = path.join(tmp, 'ui');
  migrate(root, dest);
  const dir = path.join(dest, '_next/static/chunks/app/new/settings');
  const files = fs.readdirSync(dir);
  assert.equal(files.length, 1);
  const source = fs.readFileSync(path.join(dir, files[0]), 'utf8');
  for (const fn of ['ProbeSettings', 'ProbeEditor', 'HealthForm', 'AbuseForm'])
    assert.ok(source.includes('function ' + fn + '('));
  assert.ok(!source.includes('function _0x55cade('));
  assert.ok(fs.readFileSync(path.join(dest, 'new/settings.html'), 'utf8').includes(files[0]));
});
