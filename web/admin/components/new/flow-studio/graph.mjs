export const fixed = new Set(['gateway_root', 'gateway', 'pool_output', 'internet']);
export const titles = {
  gateway_root: 'Точка выдачи',
  gateway: 'Шлюз',
  entry_node: 'Входная нода',
  transit_node: 'Транзитная нода',
  tcp_relay: 'TCP-ретранслятор',
  l4_relay: 'HAProxy',
  external_ingress: 'Внешний вход',
  external_transit_node: 'Внешняя транзитная нода',
  external_proxy: 'Внешний прокси',
  blackhole: 'Блокировка трафика',
  pool_output: 'Продолжить Flow',
  route_rule: 'Правило маршрута',
  internet: 'Интернет',
  warp: 'WARP-выход',
  geo_asset: 'Гео',
};
export const label = (type) => titles[type] || type;
export const make = {
  id: () => crypto.randomUUID(),
  edge: (source, target) => ({ id: crypto.randomUUID(), source, target }),
};
export function unpack(graph) {
  const ids = new Set();
  const nodes = (graph.blocks || []).map((b) => {
    if (!b.id || ids.has(b.id) || !b.type) throw Error('Повтор идентификатора или неизвестный формат блока.');
    ids.add(b.id);
    return {
      id: b.id,
      type: 'block',
      position: { x: b.position_x ?? 0, y: b.position_y ?? 0 },
      deletable: !fixed.has(b.type),
      data: {
        blockType: b.type,
        label:
          b.data?.label ||
          b.data?.name ||
          (b.type === 'tcp_relay'
            ? b.data?.backend === 'systemd'
              ? 'systemd'
              : 'Nginx Stream'
            : label(b.type)),
        payload: b.data || {},
        status: b.status || 'ok',
        original: b,
      },
    };
  });
  const edges = (graph.edges || []).map((e) => {
    if (!ids.has(e.source_block_id) || !ids.has(e.target_block_id))
      throw Error('В схеме есть связь с отсутствующим блоком.');
    return {
      id: e.id,
      source: e.source_block_id,
      target: e.target_block_id,
      data: { original: e, condition: e.condition || {}, priority: e.priority ?? 100 },
    };
  });
  return { nodes, edges };
}
export function pack(graph, original) {
  const blocks = graph.nodes.map(({ id, data, position }) => ({
    ...data.original,
    id,
    type: data.blockType,
    data: data.payload,
    position_x: position.x,
    position_y: position.y,
    status: data.status,
  }));
  const edges = graph.edges.map(({ id, source, target, data }) => ({
    ...data?.original,
    id,
    source_block_id: source,
    target_block_id: target,
    edge_type: data?.original?.edge_type || 'flow',
    priority: data?.priority ?? 100,
    condition: data?.condition || {},
  }));
  return { ...original, layout: original.layout || {}, blocks, edges };
}
export function allowed(graph, link, check) {
  const { source, target } = link;
  if (
    !source ||
    !target ||
    source === target ||
    graph.edges.some((e) => e.source === source && e.target === target) ||
    !check(graph.nodes, graph.edges, link)
  )
    return false;
  const seen = new Set(),
    pending = [target];
  while (pending.length) {
    const id = pending.pop();
    if (id === source) return false;
    if (seen.has(id)) continue;
    seen.add(id);
    for (const edge of graph.edges) if (edge.source === id) pending.push(edge.target);
  }
  return true;
}
export function remove(graph, item) {
  if (item.type === 'block' && fixed.has(item.data.blockType)) return graph;
  if (item.type !== 'block') return { ...graph, edges: graph.edges.filter((e) => e.id !== item.id) };
  return {
    nodes: graph.nodes.filter((n) => n.id !== item.id),
    edges: graph.edges.filter((e) => e.source !== item.id && e.target !== item.id),
  };
}
export function issueIds(issue) {
  const ids = [
    issue.block_id,
    issue.block,
    ...(Array.isArray(issue.params?.block_ids) ? issue.params.block_ids : []),
  ].filter((x) => typeof x === 'string' && x);
  return ids.map((id) => id.split('/pool/')[0]);
}
