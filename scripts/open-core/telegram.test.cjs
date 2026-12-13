'use strict';
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const assert = require('node:assert/strict');
const test = require('node:test');
const { migrate, validChats } = require('./telegram.cjs');

test('validates individual chats, groups and distinct topics', () => {
  const a = { chat: '-100111', topic: '100' };
  assert.ok(validChats([a, { chat: a.chat, topic: '' }, { chat: '123', topic: '' }]));
  assert.ok(!validChats([a, a]));
  assert.ok(!validChats(Array.from({ length: 6 }, (_, i) => ({ ...a, topic: String(i + 1) }))));
  for (const chat of ['0001', '0', '-0', '100.12', 'abc', '@user', '+1', '12345678901234567'])
    assert.ok(!validChats([{ chat, topic: '' }]));
  for (const topic of ['0', '00', '-10', '10.2', '2147483648']) assert.ok(!validChats([{ ...a, topic }]));
});
const root = process.env.AXOTTLE_UI_137_FIXTURE;
test(
  'replaces placeholder bot settings and links all notification sources to a single editor',
  { skip: !root },
  (t) => {
    const tmp = fs.mkdtempSync(path.join(os.tmpdir(), 'telegram-ui-'));
    t.after(() => fs.rmSync(tmp, { recursive: true, force: true }));
    const dest = path.join(tmp, 'ui');
    migrate(root, dest);
    const dir = path.join(dest, '_next/static/chunks/app/new/settings');
    const files = fs.readdirSync(dir);
    assert.equal(files.length, 1);
    const source = fs.readFileSync(path.join(dir, files[0]), 'utf8');
    for (const fn of ['TelegramForm', 'HealthForm', 'AbuseForm', 'ProbeSettings'])
      assert.ok(source.includes('function ' + fn + '('));
    assert.equal(source.split('/new/settings?tab=telegram').length - 1, 3);
    assert.ok(!source.includes('function _0x75972('));
    assert.ok(!source.includes('change(base.recommended)'));
    assert.ok(fs.readFileSync(path.join(dest, 'new/settings.html'), 'utf8').includes(files[0]));
  },
);
