'use strict';
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const assert = require('node:assert/strict');
const test = require('node:test');
const { migrate } = require('./probe-providers.cjs');
const { parseSelection } = require('../../web/admin/components/new/operations/probes.cjs');
const {
  canReadAvailability,
  agentHint,
} = require('../../web/admin/components/new/operations/availability.cjs');

test('agent overview distinguishes missing, disconnected and outdated agents', () => {
  const hint = (node) => agentHint(node, (ru) => ru);
  assert.equal(hint({ has_agent: false, live: false, capable: false }), 'Агент отсутствует');
  assert.equal(hint({ has_agent: true, live: false, capable: false }), 'Нет связи');
  assert.equal(hint({ live: true, capable: false }), 'Обновите агент');
  assert.equal(hint({ live: true, capable: true, supported: false }), 'Нужны домен и публичный IP');
  assert.equal(hint({ live: true, capable: true, supported: true, host: 'a.example' }), 'a.example');
});
test('probe and availability read access needs nodes and a health or settings permission', () => {
  const allowed = (...permissions) => canReadAvailability((p) => permissions.includes(p));
  assert.equal(allowed('nodes.view'), false);
  for (const scope of ['health.view', 'health.manage', 'settings.view', 'settings.manage']) {
    assert.equal(allowed(scope), false);
    assert.equal(allowed('nodes.view', scope), true);
  }
});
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
