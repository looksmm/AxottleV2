'use strict';
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const assert = require('node:assert/strict');
const test = require('node:test');
const { migrate, checkSummary } = require('./flow-overview.cjs');

test('shared listeners count once, including missing and unmeasured ports', () => {
  const member = {
    node_id: 'entry',
    inlets: [
      { port: 443, protocol: 'tcp', status: 'listening' },
      { port: 8443, protocol: 'tcp', status: 'missing' },
    ],
  };
  const report = {
    flows: [
      { members: [member] },
      {
        members: [member, { node_id: 'other', inlets: [{ port: 443, protocol: 'tcp', status: 'unknown' }] }],
      },
    ],
    queued: 2,
    waiting: 1,
  };
  assert.match(checkSummary(report, true), /1\/3 .*без слушателя 1 .*без данных 1 .*агентов 1/);
  assert.doesNotMatch(checkSummary(report, false), /undefined/);
});

const fixture = process.env.AXOTTLE_UI_132_FIXTURE;
test('migrate the three Flow entry points and reject mixed exports', { skip: !fixture }, (t) => {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'axo-flow-ui-'));
  t.after(() => fs.rmSync(dir, { recursive: true, force: true }));
  const target = path.join(dir, 'flow-133');
  migrate(fixture, target);
  for (const component of ['', '/verification', '/%5Bid%5D']) {
    const relative = '_next/static/chunks/app/new/connection-units' + component;
    const scripts = fs.readdirSync(path.join(target, relative)).filter((n) => n.endsWith('.js'));
    assert.equal(scripts.length, 1);
    const updated = path.join(relative, scripts[0]);
    assert(!fs.existsSync(path.join(fixture, updated)));
    const body = fs.readFileSync(path.join(target, updated), 'utf8');
    assert.match(body, /connection-units\/verification/);
    assert.match(body, /checkSummary/);
    const html = fs.readFileSync(
      path.join(target, 'new/connection-units' + component.replace('%5Bid%5D', '_') + '.html'),
      'utf8',
    );
    assert(html.includes(scripts[0]));
  }
  assert.throws(() => migrate(target, path.join(dir, 'mixed')));
});
test('a shared node fails only in the selected simulation, with the other affected flows listed', () => {
  const { Readiness } = require('./flow-overview.cjs');
  const render = require('node:vm').runInNewContext('(' + Readiness.toString() + ')', {
    document: { documentElement: { lang: 'ru' } },
    location: { search: '?mode=simulation' },
    URLSearchParams,
  });
  let hook = 0;
  const React = {
    createElement: (el, props, ...children) => ({ el, props, children }),
    useState: (value) => [++hook === 2 ? 'one@shared' : value, () => {}],
  };
  const members = [{ node_id: 'shared', role: 'entry', node_name: 'Shared node', inlets: [{ port: 443 }] }];
  const flows = [
    { id: 'one', name: 'First', members },
    { id: 'two', name: 'Second', members },
  ];
  const text = JSON.stringify(
    render({ React, Button: 'button', Card: 'div', useData: () => ({ data: { flows } }) }),
  );
  assert.equal(text.match(/На этом этапе не останется нод/g)?.length, 1);
  assert.match(text, /First, Second/);
});
