'use strict';
const test = require('node:test');
const assert = require('node:assert/strict');
const { activateButton } = require('./domain-switch.cjs');
test('the node dialog only offers a verified replacement and reuses the saved certificate', async () => {
  const events = [];
  const row = {
    managed: true,
    dns_ready: true,
    id: 'new',
    domain: 'new.example.org',
  };
  const args = {
    row,
    node: { domain: 'old.example.org' },
    count: 1,
    permitted: true,
    busy: false,
    jsx: (_, props) => props,
    Button: 'button',
    t: (ru) => ru,
    action: async (id, fn) => {
      events.push(id);
      await fn();
    },
    base: '/api/v1/nodes/n/domains',
    api: { post: async (path) => events.push(path) },
    notify: (s) => events.push(s),
  };
  for (const o of [
    { count: 2 },
    { permitted: false },
    { node: row },
    { row: { ...row, managed: false } },
  ])
    assert.equal(activateButton({ ...args, ...o }), null);
  for (const o of [{ busy: true }, { row: { ...row, dns_ready: false } }])
    assert.equal(activateButton({ ...args, ...o }).disabled, true);
  const button = activateButton(args);
  assert.equal(button.disabled, false);
  await button.onClick();
  assert.deepEqual(events, [
    'new',
    '/api/v1/nodes/n/domains/new/activate',
    'Основной домен обновлён',
  ]);
});
