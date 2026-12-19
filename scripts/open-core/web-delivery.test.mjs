import test from 'node:test';
import assert from 'node:assert/strict';
import {
  clientPoolDraft,
  entryCaption,
  linkedPools,
  pack,
  unpack,
} from '../../web/admin/components/new/flow-studio/graph.mjs';

function example() {
  const block = (id, type, data = {}) => ({ id, type, data });
  const edge = (source, target, condition = {}) => ({
    id: source + '-' + target,
    source_block_id: source,
    target_block_id: target,
    edge_type: 'flow',
    priority: 200,
    condition,
  });
  const pool = (id) =>
    block(id, 'transit_node', { assignment_mode: 'node_group', node_group_id: id + '-ref' });
  return unpack({
    blocks: [
      block('front', 'external_ingress', {
        address: 'public.example.org',
        cloudflare: true,
        cloudflare_origin: 'origin.example.org',
      }),
      pool('main'),
      block('root', 'gateway_root'),
      block('origin', 'entry_node', {
        name: 'Previous · WebSocket',
        transport: 'ws',
        assigned_node_ids: ['current'],
      }),
      block('end', 'internet'),
      pool('filter'),
    ],
    edges: [
      edge('root', 'front'),
      edge('main', 'end'),
      edge('filter', 'end'),
      edge('origin', 'filter', {
        route_mode: 'conditions',
        conditions: [{ type: 'domain', values: ['ai.example.org'] }],
        priority: 200,
        geo_sets: [],
      }),
      edge('origin', 'main', { route_mode: 'all', priority: 100 }),
      edge('front', 'origin', { route_mode: 'all', priority: 100 }),
    ],
  });
}
test('WebSocket client routing preserves existing IDs, filters, order and the original graph', () => {
  const graph = example();
  const before = structuredClone(graph);
  const draft = clientPoolDraft(graph, graph.nodes[0], ' Test.example.Org ');
  assert.deepEqual(graph, before);
  const doc = pack(draft, {});
  assert.equal(doc.blocks.length, 5);
  assert.equal(doc.edges.length, 5);
  assert.equal(doc.blocks[0].data.cloudflare_origin, undefined);
  assert.equal(doc.blocks[0].data.address, 'public.example.org');
  const filtered = doc.edges.find((e) => e.id === 'origin-filter');
  assert.deepEqual(filtered, { ...before.edges[3].data.original, source_block_id: 'front' });
  for (const id of ['main', 'filter']) {
    const d = doc.blocks.find((b) => b.id === id).data;
    assert.equal(d.node_group_id, id + '-ref');
    assert.equal(d.ws_zone, 'test.example.org');
    assert.equal(d.ws_listener, 'cloudflare');
    assert.equal(d.ws_port, 2087);
    assert.equal(d.pool_transport, 'ws_tls');
  }
  const reloaded = unpack(doc);
  assert.equal(linkedPools(reloaded, reloaded.nodes[0]).entry, null);
  assert.throws(() => clientPoolDraft(reloaded, reloaded.nodes[0], 'example.org'));
});
test('Additional connections or rules prevent silent loss of data', () => {
  const graph = example();
  const front = graph.nodes[0];
  assert.throws(() => clientPoolDraft(graph, front, ' '));
  graph.edges.at(-1).data.condition.unrecognized = 5;
  assert.throws(() => clientPoolDraft(graph, front, 'example.org'));
  graph.edges.push({ id: 'extra', source: 'root', target: 'origin' });
  assert.equal(linkedPools(graph, front), null);
});
test('Generated caption follows assignment and custom names survive', () => {
  const d = example().nodes[3].data;
  const nodes = [
    { id: 'old', name: 'Previous' },
    { id: 'current', name: 'Current' },
  ];
  assert.equal(entryCaption(d, nodes), 'Current · WebSocket');
  d.label = d.payload.name = 'Custom';
  assert.equal(entryCaption(d, nodes), 'Custom');
  d.label = d.payload.label = 'Fixed';
  assert.equal(entryCaption(d, nodes), 'Fixed');
});
