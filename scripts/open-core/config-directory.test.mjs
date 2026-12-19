import { test } from 'node:test';
import assert from 'node:assert/strict';
import {
  directory,
  tunnelLabel,
  siteLabel,
  filters,
  findRows,
  metric,
  result,
  visiblePools,
  memberState,
} from '../../web/admin/components/new/workspace/config-model.mjs';

const flow = {
  project_id: 'p',
  id: 'f',
  name: 'Route',
  active_version_id: 'v',
  draft_version_id: 'd',
  work_state: 'applied',
};
const port = {
  node_name: 'Bridge',
  role: 'entry',
  relay_name: 'Relay',
  online: true,
  service: 'active',
  inlets: [{ status: 'listening' }],
};
const ready = {
  id: 'f',
  active_version_id: 'v',
  members: [port, { ...port, role: 'transit', node_name: 'Exit' }],
};
const analytics = { flow_id: 'f', active_version_id: 'v', tunnel: { status: 'ok', freshness: 'fresh' } };
function group(id, source, version_id) {
  const link = { flow_id: 'f', version_id, source };
  return { id, name: id, project_id: 'p', flow_links: [link, link] };
}
test('published membership, draft replacements and project boundaries', () => {
  const groups = [
    group('Published', 'active', 'v'),
    group('New', 'draft', 'd'),
    group('Old', 'active', 'other'),
    { ...group('Private', 'active', 'v'), project_id: 'q' },
  ];
  const model = directory(
    'p',
    [
      { ...flow, work_state: 'dirty' },
      { ...flow, id: 'other', project_id: 'q' },
    ],
    groups,
    [ready],
    [analytics],
  );
  assert.equal(model.flows.length, 1);
  const [row] = model.flows;
  assert.deepEqual(
    visiblePools(row).map((x) => x.id),
    ['Published'],
  );
  assert.equal(model.pools.length, 3);
  assert.deepEqual(
    model.pools.map((x) => x.links.length),
    [1, 1, 0],
  );
  assert.ok(filters['Черновики'](row));
  assert.equal(row.entries.length, 1);
  for (const q of ['exit', 'relay', 'published', 'new']) assert.equal(findRows([row], q).length, 1);
  assert.equal(findRows(model.pools, 'route').length, 2);
});
test('a saved draft is not always an unpublished change, an open port is not a tunnel check', () => {
  const [row] = directory('p', [flow], [], [ready], []).flows;
  assert.equal(filters['Черновики'](row), false);
  assert.equal(memberState(row.entries[0])[0], 'ok');
  assert.equal(filters['Без замера'](row), true);
  assert.equal(filters['Сбои'](row), false);
});
test('ignore readings from another apply and label stale evidence', () => {
  const [old] = directory('p', [{ ...flow, active_version_id: 'v2' }], [], [ready], [analytics]).flows;
  assert.equal(old.entries.length, 0);
  assert.equal(old.cells, null);
  assert.equal(filters['Без замера'](old), true);
  const [stale] = directory(
    'p',
    [{ ...flow, state: { observed: { status: 'healthy', freshness: 'stale' } } }],
    [],
    [],
    [],
  ).flows;
  assert.equal(stale.statusInfo[1], 'Замер устарел');
  assert.equal(metric({ freshness: 'stale', p95_latency_ms: 33 }), '—');
  assert.equal(
    result({ freshness: 'stale', status: 'critical', code: 'deployment_apply_failed' })[0],
    'crit',
  );
});
test('partial tunnel failure, unconfirmed apply and missing ports stay visible', () => {
  const failed = { ...analytics, tunnel: { status: 'warning', code: 'tunnel_partial', freshness: 'fresh' } };
  for (const [inventory, health] of [
    [ready, failed],
    [{ ...ready, pending: true }, analytics],
    [{ ...ready, members: [{ ...port, inlets: [{ status: 'missing' }] }] }, analytics],
  ]) {
    const [row] = directory('p', [flow], [], [inventory], [health]).flows;
    assert.ok(filters['Сбои'](row));
  }
});

test('tunnel labels distinguish AI and keep the website status separate', () => {
  assert.equal(tunnelLabel('entry'), 'Основной вход');
  assert.equal(tunnelLabel('r_ne-1'), 'NE-1 · Вход');
  assert.equal(tunnelLabel('ai_r_fi-1'), 'FI-1 · AI');
  assert.equal(tunnelLabel('d_exit'), 'EXIT · Прямой выход');
  assert.equal(siteLabel(undefined), '');
  assert.equal(siteLabel(999), '');
  assert.match(siteLabel(-1), /не ответила/);
  assert.match(siteLabel(200), /HTTP 200/);
  assert.match(siteLabel(405), /HEAD .*405/);
});
