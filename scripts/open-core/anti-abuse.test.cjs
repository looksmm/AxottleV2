'use strict';
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const vm = require('node:vm');
const assert = require('node:assert/strict');
const test = require('node:test');
const { migrate, AbuseForm } = require('./anti-abuse.cjs');

function render(runtime, can_manage = true) {
  const form = vm.runInNewContext('(' + AbuseForm.toString() + ')', {
    document: { documentElement: { lang: 'ru' } },
  });
  let index = 0;
  const noop = () => {};
  const React = {
    createElement: (tag, props, ...children) => ({ tag, props, children }),
    useState: (value) => [index++ === 2 ? runtime : value, noop],
    useRef: () => ({ current: false }),
    useReducer: () => [0, noop],
    useEffect: noop,
  };
  return JSON.stringify(
    form({
      React,
      initial: {
        can_manage,
        revision: 'current',
        monitor: { enabled: true, connections_enabled: true, detector_interval_sec: 60 },
      },
    }),
  );
}
test('missing, old or partial data never count as a full connection snapshot', () => {
  const run = {
    revision: 'current',
    at: '2026-03-01T04:05:06Z',
    now: '2026-03-01T04:05:45Z',
    nodes: [{ name: 'a', id: 'n', online: true, snapshot: 'udp_only', counts: { udp_dest_fanout: 6 } }],
  };
  assert.match(render(run), /Только UDP · 6/);
  assert.match(render(run), /соединения 0\/1/);
  assert.doesNotMatch(render({ ...run, revision: 'prior' }), /Только UDP/);
  assert.match(render({ ...run, now: '2026-03-02T00:00:00Z' }), /Отчёт устарел/);
  assert.doesNotMatch(render(run, false), /Сохранить/);
  assert.match(render(false), /Ошибка чтения отчёта/);
});
const fixture = process.env.AXOTTLE_UI_135_FIXTURE;
test('pinned Anti-abuse migration keeps Health and replaces both editors', { skip: !fixture }, (t) => {
  const tmp = fs.mkdtempSync(path.join(os.tmpdir(), 'abuse-ui-'));
  t.after(() => fs.rmSync(tmp, { recursive: true, force: true }));
  const target = path.join(tmp, 'ui');
  migrate(fixture, target);
  for (const [name, parts] of [
    ['settings', ['HealthForm', 'AbuseForm']],
    ['abuse', ['Review', 'PolicyLink']],
  ]) {
    const dir = path.join(target, '_next/static/chunks/app/new', name);
    const files = fs.readdirSync(dir);
    assert.equal(files.length, 1);
    const src = fs.readFileSync(path.join(dir, files[0]), 'utf8');
    for (const part of parts) assert.ok(src.includes('function ' + part + '('));
    assert.ok(fs.readFileSync(path.join(target, 'new', name + '.html'), 'utf8').includes(files[0]));
  }
  assert.throws(() => migrate(target, path.join(tmp, 'bad')));
});
