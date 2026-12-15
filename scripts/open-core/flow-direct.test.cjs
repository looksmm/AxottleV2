'use strict';
const assert = require('node:assert/strict');
const test = require('node:test');
const { pathLabel } = require('./flow-direct.cjs');

test('distinguish the published entry, direct, relay and AI routes', () => {
  const ru = (s) => s;
  assert.equal(pathLabel('entry', ru), 'Основной вход');
  assert.equal(pathLabel('d_exit', ru), 'Напрямую · EXIT');
  assert.equal(pathLabel('ai_d_exit', ru), 'AI · Напрямую · EXIT');
  assert.equal(pathLabel('r_entry_exit', ru), 'Каскад · ENTRY → EXIT');
  assert.equal(pathLabel('ai_r_entry_exit', (_, en) => en), 'AI · Relay · ENTRY → EXIT');
});
