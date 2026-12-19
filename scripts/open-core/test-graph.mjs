import test from 'node:test';
import assert from 'node:assert/strict';
import { unpack, pack, allowed, remove, issueIds, cdnEntry, setCDNLegs } from '../../web/admin/components/new/flow-studio/graph.mjs';

const block = (id, type, data = {}) => ({ id, type, data, status: 'ok', position_x: -1, position_y: 21.3 });
const edge = (source, target) => ({
  id: source + '-' + target, source_block_id: source, target_block_id: target,
  edge_type: 'flow', condition: { network: 'tcp' }, priority: 0, custom: 'preserve',
});
for (const backend of ['nginx', 'systemd']) {
  test('round trip including unknown fields and a ' + backend + ' relay', () => {
    const original = {
      layout: { zoom: 1.4 }, version_id: 'draft',
      blocks: [block('a', 'gateway_root'), block('b', 'tcp_relay', { backend }),
        block('c', 'entry_node'), block('d', 'future_type', { nested: ['v'] })],
      edges: [edge('a', 'b'), edge('b', 'c'), edge('c', 'd')],
    };
    const model = unpack(structuredClone(original));
    assert.deepEqual(pack(model, original), original);
    assert.equal(allowed(model, { source: 'd', target: 'b' }, () => true), false);
    assert.equal(allowed(model, { source: 'a', target: 'b' }, () => true), false);
    assert.equal(allowed(model, { source: 'a', target: 'd' }, () => false), false);
    assert.equal(remove(model, model.nodes[0]), model);
    assert.deepEqual(remove(model, model.nodes[1]).edges.map(e => e.id), ['c-d']);
  });
}
test('invalid graphs and nested issue references', () => {
  const b = block('a', 'entry_node');
  assert.throws(() => unpack({ blocks: [b, b] }));
  assert.throws(() => unpack({ blocks: [b], edges: [edge('a', 'b')] }));
  assert.deepEqual(issueIds({ params: { block_ids: ['a/pool/leaf'] } }), ['a']);
});

test('CDN settings round-trip without changing the pool or the previous revision', () => {
  const key = 'out/pool/member@exit';
  const original = {
    blocks: [block('in', 'entry_node', { ...cdnEntry('node'), cdn_family: 'ipv4' }),
      block('out', 'transit_node', { pool_id: 'p' })],
    edges: [edge('in', 'out')],
  };
  const graph = unpack(original);
  const next = setCDNLegs(graph, graph.nodes[0], { [key]: 'ipv6' });
  assert.equal(graph.nodes[0].data.payload.cdn_routes, undefined);
  const saved = JSON.parse(JSON.stringify(pack(next, original)));
  assert.equal(saved.blocks[0].data.cdn_family, 'ipv4');
  assert.deepEqual(saved.blocks[0].data.cdn_routes, { [key]: 'ipv6' });
  assert.deepEqual(saved.blocks[1], original.blocks[1]);
  const restored = unpack(saved);
  const cleared = setCDNLegs(restored, restored.nodes[0], { [key]: 'entry' });
  assert.equal(pack(cleared, saved).blocks[0].data.cdn_routes, undefined);
  assert.equal(cdnEntry('').cdn_family, undefined);
});
