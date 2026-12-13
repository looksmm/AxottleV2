'use strict';
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const vm = require('node:vm');
const assert = require('node:assert/strict');
const test = require('node:test');
const { migrate, HealthForm } = require('./health-policy.cjs');

function render(runtime, can_manage = true) {
  const form = vm.runInNewContext('(' + HealthForm.toString() + ')', {
    document: { documentElement: { lang: 'ru' } },
  });
  let index = 0;
  const noop = () => {};
  const React = {
    createElement: (tag, props, ...children) => ({ tag, props, children }),
    useState: (value) => [index++ === 2 ? runtime : value, noop],
    useReducer: () => [0, noop],
    useRef: () => ({ current: 0 }),
    useEffect: noop,
  };
  return JSON.stringify(
    form({
      React,
      initial: {
        can_manage,
        scheduler_enabled: true,
        metrics_retention_days: 7,
        notification_channels: ['panel'],
      },
    }),
  );
}
test('scheduler checkbox cannot impersonate worker health', () => {
  const status = { scheduler_enabled: true, count: 5, ok: 5, failed: 0 };
  assert.doesNotMatch(render({}), /Работает/);
  assert.match(render({ watch: { fresh: false, status } }), /Давно нет связи/);
  assert.match(render({ watch: { fresh: true, status } }), /Работает/);
  assert.match(
    render({ watch: { fresh: true, status: { ...status, scheduler_enabled: false } } }),
    /Ожидает применения/,
  );
  assert.match(render({ tunnels: { fresh: true, status: { ...status, failed: 2 } } }), /Есть проблемы/);
  assert.match(render(false), /Ошибка загрузки/);
  assert.doesNotMatch(render({}, false), /Сохранить/);
});
const fixture = process.env.AXOTTLE_UI_134_FIXTURE;
test('pinned migration only replaces Health in settings', { skip: !fixture }, (t) => {
  const tmp = fs.mkdtempSync(path.join(os.tmpdir(), 'health-ui-'));
  t.after(() => fs.rmSync(tmp, { recursive: true, force: true }));
  const target = path.join(tmp, 'ui');
  migrate(fixture, target);
  const dest = path.join(target, '_next/static/chunks/app/new/settings');
  const files = fs.readdirSync(dest);
  assert.equal(files.length, 1);
  const source = fs.readFileSync(path.join(dest, files[0]), 'utf8');
  assert.match(source, /function HealthForm/);
  assert.ok(fs.readFileSync(path.join(target, 'new/settings.html'), 'utf8').includes(files[0]));
  assert.throws(() => migrate(target, path.join(tmp, 'bad')));
});
