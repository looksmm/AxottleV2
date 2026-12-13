'use strict';
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const assert = require('node:assert/strict');
const test = require('node:test');
const { migrate, currentRuntime } = require('./security.cjs');
test('requires a current Anti-abuse cycle for the active revision', () => {
  const policy = { revision: 'r', monitor: { enabled: true, detector_interval_sec: 60 } };
  const sample = { revision: 'r', now: '2026-01-01T10:00:00Z', at: '2026-01-01T09:59:58Z' };
  assert.equal(currentRuntime(policy, sample), 'current');
  for (const v of [
    null,
    {},
    { ...sample, at: '2026-01-01T09:57:59Z' },
    { ...sample, at: '2026-01-01T10:01:00Z' },
    { ...sample, revision: 'old' },
  ])
    assert.equal(currentRuntime(policy, v), 'stale');
  policy.monitor.enabled = false;
  assert.equal(currentRuntime(policy, sample), 'paused');
});
const root = process.env.AXOTTLE_UI_139_FIXTURE;
test('security page replaces legacy controls and keeps shared UI components', { skip: !root }, (t) => {
  const tmp = fs.mkdtempSync(path.join(os.tmpdir(), 'security-ui-'));
  t.after(() => fs.rmSync(tmp, { recursive: true, force: true }));
  const dest = path.join(tmp, 'ui');
  migrate(root, dest);
  const shared = path.join(dest, '_next/static/chunks/app/new');
  const nav = fs.readdirSync(shared).find((n) => /^layout-.*\.js$/.test(n));
  assert.ok(fs.readFileSync(path.join(shared, nav), 'utf8').includes("_0x10b883('security.view')"));
  const dir = path.join(dest, '_next/static/chunks/app/new/abuse');
  const names = fs.readdirSync(dir);
  assert.equal(names.length, 1);
  const code = fs.readFileSync(path.join(dir, names[0]), 'utf8');
  for (const marker of [
    'function SecurityCenter',
    '/api/v1/security/',
    'function currentRuntime',
    'require(0x107aa)',
    'require(0x419f)',
  ])
    assert.ok(code.includes(marker));
  for (const marker of ['function _0x3724ef', 'egress_guard.apply', 'security.apply', 'function _0x2865e4'])
    assert.ok(!code.includes(marker));
  assert.ok(fs.readFileSync(path.join(dest, 'new/abuse.html'), 'utf8').includes(names[0]));
});
