'use strict';
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const vm = require('node:vm');
const assert = require('node:assert/strict');
const test = require('node:test');
const { migrate, FlowAnalytics } = require('./flow-dashboard.cjs');

test('a failed branch, draft, exclusions and singleton entry are distinct from an applied revision', () => {
  const render = vm.runInNewContext('(' + FlowAnalytics.toString() + ')', {
    document: { documentElement: { lang: 'ru' } },
  });
  const React = {
    createElement: (tag, props, ...children) => ({ tag, props, children }),
    useState: (value) => [value === '' ? '' : value, () => {}],
  };
  const ok = { status: 'ok', expected_evidence: 2, available_evidence: 2 };
  const flow = {
    flow_id: 'flow',
    name: 'Example',
    members: [{ name: 'Entry', role: 'entry' }],
    deployment: { ...ok, code: 'deployment_applied', draft_pending: true, version: 3 },
    config: ok,
    capacity: ok,
    certificates: { status: 'not_applicable', code: 'certificate_reality' },
    pool_eligibility: ok,
    regional_reachability: { status: 'not_applicable', code: 'regional_not_configured' },
    tunnel: {
      status: 'warning',
      checks: [
        { name: 'entry', status: 'ok', latency_ms: 435 },
        { name: 'r_a_b', status: 'failed', code: 'https' },
      ],
      failed: 1,
      successful: 1,
      direct_excluded: 2,
    },
  };
  const text = () =>
    JSON.stringify(render({ React, Card: 'card', Button: 'button', report: { data: { flows: [flow] } } }));
  for (const pattern of [
    /1\/2 · сбой/,
    /v3 · /,
    /Применена/,
    /Есть черновик/,
    /Entry/,
    /REALITY/,
    /Прямых веток без замера/,
    /Региональные проверки не настроены/,
  ])
    assert.match(text(), pattern);
  flow.tunnel = { status: 'unknown', code: 'tunnel_stale' };
  assert.match(text(), /Устарело/);
  assert.doesNotMatch(text(), /435 мс|проверок прошли/);
});

const fixture = process.env.AXOTTLE_UI_133_FIXTURE;
test(
  'upgrade the pinned export, preserve readiness actions and reject mixed input',
  { skip: !fixture },
  (t) => {
    const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'axo-flow-dashboard-'));
    t.after(() => fs.rmSync(dir, { recursive: true, force: true }));
    const target = path.join(dir, 'flow-134');
    migrate(fixture, target);
    const folder = path.join(target, '_next/static/chunks/app/new/connection-units');
    const scripts = fs.readdirSync(folder).filter((n) => n.endsWith('.js'));
    assert.equal(scripts.length, 1);
    const body = fs.readFileSync(path.join(folder, scripts[0]), 'utf8');
    for (const match of [
      /function FlowAnalytics/,
      /Проверить входы всех Flow/,
      /verification\?mode=simulation/,
      /checkSummary/,
      /data-flow-dashboard/,
    ])
      assert.match(body, match);
    assert.ok(fs.readFileSync(path.join(target, 'new/connection-units.html'), 'utf8').includes(scripts[0]));
    assert.throws(() => migrate(target, path.join(dir, 'mixed')));
  },
);
