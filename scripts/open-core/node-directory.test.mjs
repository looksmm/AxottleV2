import test from 'node:test';
import assert from 'node:assert/strict';
import { nodeRow, selectNodes, percent, ago } from '../../web/admin/components/new/workspace/node-model.mjs';
const now = Date.parse('2026-03-01T10:00:00Z');
const at = (s) => new Date(now - s * 1000).toISOString();
const sample = { measured_at: at(15), received_at: at(8), cpu: 0, memory: 30, disk: 50 };
function row(item = {}, directory = {}, permission = true) {
  return nodeRow(
    {
      id: '1',
      name: 'RU-2',
      ip: '192.0.2.1',
      agent_status: 'online',
      traffic_status: 'active',
      management_mode: 'axottle_managed',
      remnawave_node_id: 'rw',
      remnawave_status: 'connected',
      remnawave_status_updated_at: at(30),
      ...item,
      directory: {
        as_of: at(0),
        has_agent: true,
        heartbeat_at: at(5),
        remnanode: { at: at(20), state: 'active' },
        metrics: sample,
        ...directory,
      },
    },
    permission,
  );
}
const choose = (rows, changes = {}) =>
  selectNodes(rows, { order: 'issues', filter: 'all', query: '', ...changes }).display;
test('zero, incomplete and expired observations stay distinct', () => {
  const idle = row();
  assert.equal(idle.missing, false);
  assert.equal(percent(idle.metrics[0].value), '0%');
  for (const m of [
    null,
    { ...sample, measured_at: at(901) },
    { ...sample, received_at: at(901) },
    { ...sample, measured_at: at(-90) },
  ]) {
    const stale = row({ cpu_percent: 75 }, { metrics: m });
    assert(stale.missing);
    assert.equal(stale.metrics[0].value, null);
    assert.equal(stale.problem, false);
    assert.equal(stale.agent.tone, 'good');
    assert.equal(choose([stale, idle], { order: 'cpu' })[0], idle);
  }
  const partial = row({}, { metrics: { ...sample, cpu: 120, memory: null } });
  assert.deepEqual(
    partial.metrics.map((m) => m.value),
    [null, null, 50],
  );
  assert.equal(ago(null), 'Нет замера');
  assert.equal(ago(0), '0 с');
});
test('new heartbeat cannot confirm service, traffic or memory health', () => {
  const down = row({}, { remnanode: { at: at(60), state: 'inactive' } });
  assert.equal(down.agent.tone, 'good');
  assert.equal(down.service.tone, 'bad');
  const expired = row({}, { remnanode: { at: at(361), state: 'inactive' } });
  assert.equal(expired.service.tone, 'muted');
  assert.equal(row({}, { heartbeat_at: at(121) }).agent.tone, 'bad');
  assert.equal(
    row({ remnawave_status: 'disconnected', remnawave_status_updated_at: at(700) }).rw.tone,
    'muted',
  );
  const high = row({}, { metrics: { ...sample, memory: 86 } });
  assert.equal(high.status.tone, 'warn');
  const reserve = row(
    { traffic_status: 'standby', remnawave_node_id: null },
    { remnanode: { state: 'absent', at: at(6) } },
  );
  assert.equal(reserve.problem, false);
  assert.deepEqual(choose([high, reserve, down], { filter: 'issues' }), [down, high]);
  assert.deepEqual(choose([high, reserve, down], { filter: 'standby' }), [reserve]);
});
test('current relay, imported node and managed server use different evidence', () => {
  const machine = { node_type: 'relay', remnawave_status: 'disconnected' };
  const relay = { state: 'verified', backend: 'nginx', target: 'RU-5', checked_at: at(60), verified: true };
  assert.equal(row(machine, { relay }).status.label, 'Мост доступен');
  assert.equal(row(machine, { relay: { ...relay, verified: false } }).problem, true);
  assert.equal(row(machine, { relay: { ...relay, checked_at: at(661) } }).status.tone, 'muted');
  const ext = row(
    { management_mode: 'unmanaged', agent_status: 'unknown' },
    { has_agent: false, heartbeat_at: null, remnanode: null, metrics: null },
  );
  assert.equal(ext.agent.label, 'Без агента');
  assert.equal(ext.problem, false);
  assert.equal(ext.expectService, false);
  assert(ext.missing);
});
test('routes are filtered by ID, deduplicated and hidden without permission', () => {
  const flow = { id: 'a', name: 'Турция', role: 'entry' };
  const item = {
    city: 'Москва',
    location: { provider: 'Beget' },
    flows: [flow, { ...flow, role: 'transit' }],
  };
  const a = row(item),
    b = row({ ...item, id: '2', flows: [{ ...flow, id: 'b' }] });
  assert.equal(a.flows.length, 1);
  assert.equal(a.role, 'Вход / Выход');
  assert.deepEqual(choose([a, b], { flow: 'b', query: 'Турция' }), [b]);
  for (const query of ['МОСКВА', 'beget', 'ТУРЦИЯ', '192.0.2.1'])
    assert.equal(choose([a], { query }).length, 1);
  assert.deepEqual(choose([row(item, {}, false)], { query: 'Турция' }), []);
});

test('node countries follow the panel locale without losing search terms or unknown labels', () => {
  const node = row({ country_code: 'de', country_name: 'Germany' });
  assert.equal(node.geo, 'Германия');
  assert.ok(node.search.includes('германия') && node.search.includes('germany'));
  assert.equal(row({ location: { country_code: 'SE', country_name: 'Sweden' } }).geo, 'Швеция');
  assert.equal(nodeRow({ id: '2', country_code: 'SE' }, false, 'en').geo, 'Sweden');
  assert.equal(row({ country_code: 'ZZ', country_name: 'Офис' }).geo, 'Офис');
  assert.equal(row({ country_code: '---', country_name: 'Офис' }).geo, 'Офис');
});
