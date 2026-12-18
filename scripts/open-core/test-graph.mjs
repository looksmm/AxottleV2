import test from 'node:test';
import assert from 'node:assert/strict';
import { unpack, pack, allowed, remove, issueIds } from '../../web/admin/components/new/flow-studio/graph.mjs';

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
