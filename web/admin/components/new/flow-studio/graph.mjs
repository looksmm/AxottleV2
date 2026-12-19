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

// Preserve user labels. Older WS entries may carry the name of the node that
// was originally assigned. The inventory, not that string, determines the target.
export function cdnEntry(id) {
  return id
    ? {
        assigned_node_ids: [id],
        cdn_provider: 'yandex',
        cdn_family: 'pool',
        cdn_routes: undefined,
        protocol: 'vless',
        transport: 'xhttp',
        security: 'none',
        flow: '',
        protocol_template: undefined,
        node_domain: undefined,
        advanced: undefined,
        transport_settings: undefined,
        tls: undefined,
        reality: undefined,
      }
    : {
        assigned_node_ids: [],
        cdn_provider: undefined,
        cdn_family: undefined,
        cdn_routes: undefined,
        protocol: 'vless',
        transport: 'xhttp',
        security: 'reality',
        advanced: { port: 443 },
        transport_settings: { mode: 'auto', path: '/' },
        reality: { shortIds: [], fingerprint: 'chrome' },
      };
}
export function entryCaption(data, nodes) {
  const d = data.payload;
  if (data.blockType === 'entry_node' && d.cdn_provider === 'yandex' && !d.label) {
    const node = nodes.find((n) => n.id === d.assigned_node_ids?.[0]);
    return node ? node.name + ' · Yandex CDN' : 'Yandex Cloud CDN';
  }
  if (data.blockType !== 'entry_node' || d.transport !== 'ws' || d.label) return data.label;
  const generated =
    !d.name || d.name === titles.entry_node || nodes.some((n) => d.name === n.name + ' · WebSocket');
  if (!generated) return data.label;
  const id = d.assigned_node_ids?.length === 1 && d.assigned_node_ids[0];
  const selected = id && nodes.find((n) => n.id === id);
  return selected ? selected.name + ' · WebSocket' : 'WebSocket';
}

export function linkedPools(graph, front) {
  const next = (id) => graph.edges.filter((e) => e.source === id);
  const byID = (id) => graph.nodes.find((n) => n.id === id);
  const connected = (id) => graph.edges.filter((e) => e.target === id).length === 1;
  if (!front || front.data?.blockType !== 'external_ingress') return null;
  const branches = next(front.id);
  if (!branches.length || branches.length > 2) return null;
  const first = byID(branches[0].target);
  const entry = first?.data.blockType === 'entry_node' ? first : null;
  if (
    entry &&
    (entry.data.payload.transport !== 'ws' ||
      !connected(entry.id) ||
      branches.length !== 1 ||
      branches[0].data?.condition?.route_mode === 'conditions')
  )
    return null;
  const paths = entry ? next(entry.id) : branches;
  if (paths.length < 1 || paths.length > 2 || graph.nodes.length !== 3 + paths.length + Number(!!entry))
    return null;
  const pools = paths.map((e) => byID(e.target));
  if (
    !pools.every(
      (p) =>
        p?.data.blockType === 'transit_node' &&
        p.data.payload.node_group_id &&
        connected(p.id) &&
        next(p.id).length === 1 &&
        byID(next(p.id)[0].target)?.data.blockType === 'internet',
    )
  )
    return null;
  if (!entry && !pools.every((p) => p.data.payload.pool_transport === 'ws_tls')) return null;
  return { entry, pools };
}

// Change only the editor draft. IDs of pools and filtered edges must survive
// conversion so that an already reviewed WS path stays stable.
export function clientPoolDraft(graph, front, zone) {
  const group = linkedPools(graph, front);
  if (!group?.entry || !front.data.payload.cloudflare || !zone?.trim())
    throw Error('Проверьте вход WebSocket, зону Cloudflare и связи пулов.');
  const entrance = group.entry.id;
  const link = graph.edges.find((e) => e.source === front.id && e.target === entrance);
  const cond = link.data?.condition || {};
  if (
    (link.data?.original?.edge_type || 'flow') !== 'flow' ||
    Object.keys(cond).some((k) => !['priority', 'route_mode', 'conditions'].includes(k)) ||
    !['', 'all', undefined].includes(cond.route_mode) ||
    (cond.conditions !== undefined && (!Array.isArray(cond.conditions) || cond.conditions.length))
  )
    throw Error('На связи к входу есть дополнительные условия. Проверьте их перед переносом.');
  const nodes = graph.nodes
    .filter((n) => n.id !== entrance)
    .map((n) => {
      if (n.id === front.id) {
        const payload = { ...front.data.payload };
        delete payload.cloudflare_origin;
        return { ...front, data: { ...front.data, payload } };
      }
      if (!group.pools.includes(n)) return n;
      const payload = {
        ...n.data.payload,
        pool_transport: 'ws_tls',
        ws_prefix: '/pool',
        ws_port: 2087,
        ws_listener: 'cloudflare',
        ws_zone: zone.trim().toLowerCase(),
      };
      return { ...n, data: { ...n.data, payload } };
    });
  const edges = graph.edges
    .filter((e) => e.id !== link.id)
    .map((e) => (e.source === entrance ? { ...e, source: front.id } : e));
  return { nodes, edges };
}

export const cascadeFamilies = [
  { value: 'pool', label: 'Как в пуле' },
  { value: 'ipv6', label: 'IPv6' },
  { value: 'ipv4', label: 'IPv4' },
];

export function setCDNLegs(graph, entry, changes) {
  const routes = { ...entry.data.payload.cdn_routes };
  for (const [key, value] of Object.entries(changes)) {
    if (value === 'entry') delete routes[key];
    else routes[key] = value;
  }
  const payload = { ...entry.data.payload, cdn_routes: Object.keys(routes).length ? routes : undefined };
  return {
    ...graph,
    nodes: graph.nodes.map((n) => (n.id === entry.id ? { ...n, data: { ...n.data, payload } } : n)),
  };
}
