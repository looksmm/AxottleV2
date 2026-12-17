// Shared by the Flow and transit pool editors. The palette key identifies
// a preset. Its graph type is the persistent contract with Core.
export type Backend = 'nginx' | 'systemd';
export type Point = { x: number; y: number };
type Data = Record<string, unknown> & { assigned_node_ids?: string[] };
export type Block = {
  id: string;
  type: 'block';
  position: Point;
  selected?: boolean;
  deletable?: boolean;
  data: { blockType: string; label: string; status: string; payload: Data };
};
export type Edge = {
  id: string;
  source: string;
  target: string;
  selected?: boolean;
  deletable?: boolean;
  data?: Record<string, unknown>;
};
export type Graph = { nodes: Block[]; edges: Edge[] };
export type PairEdit = {
  target_id: string;
  expected_id: string;
  relay_id?: string;
  backend?: Backend;
  remove?: boolean;
};
export type Factory = { id: () => string; edge: (source: string, target: string) => Edge };
export type PaletteScope = {
  pool: boolean;
  poolTypes: ReadonlySet<string>;
  canSelectRelay: boolean;
  readOnly: boolean;
  standalone: boolean;
};
export const blockMime = 'application/axottle-block';

export const colors = {
  green: ['text-emerald-400', 'bg-emerald-500/8', 'border-emerald-500/30'],
  sky: ['text-sky-400', 'bg-sky-500/8', 'border-sky-500/30'],
  cyan: ['text-cyan-400', 'bg-cyan-500/8', 'border-cyan-500/30'],
  blue: ['text-blue-400', 'bg-blue-500/8', 'border-blue-500/30'],
  rose: ['text-rose-400', 'bg-rose-500/8', 'border-rose-500/30'],
  violet: ['text-violet-400', 'bg-violet-500/8', 'border-violet-500/30'],
  amber: ['text-amber-400', 'bg-amber-500/8', 'border-amber-500/30'],
  pink: ['text-fuchsia-400', 'bg-fuchsia-500/8', 'border-fuchsia-500/30'],
  grey: ['text-zinc-400', 'bg-zinc-500/8', 'border-zinc-500/30'],
  teal: ['text-teal-400', 'bg-teal-500/8', 'border-teal-500/30'],
  accent: ['text-accent', 'bg-accent/8', 'border-accent/30'],
  output: ['text-[var(--axo-accent)]', 'bg-[var(--axo-surface)]', 'border-[var(--axo-border-strong)]'],
  error: ['text-red-400', 'bg-red-500/8', 'border-red-500/30'],
} as const;
export type Icon =
  | 'globe'
  | 'server'
  | 'network'
  | 'tower'
  | 'cloud'
  | 'ban'
  | 'route'
  | 'gateway'
  | 'internet'
  | 'geo'
  | 'output'
  | 'error';
export type Definition = {
  key: string;
  icon: Icon;
  color: keyof typeof colors;
  label?: string;
  backend?: Backend;
  type?: string;
  initial?: () => Data;
  incomplete?: boolean;
  openEditor?: boolean;
  connect?: 'gateway' | 'internet';
  poolOnly?: boolean;
};
export const blocks: readonly Definition[] = [
  { key: 'entry_node', icon: 'globe', color: 'green', incomplete: true, openEditor: true },
  {
    key: 'transit_node',
    icon: 'server',
    color: 'sky',
    incomplete: true,
    openEditor: true,
    initial: () => ({
      segment: 'transit_node',
      protocol_template: 'vless_reality_vision',
      protocol: 'vless',
      transport: 'tcp',
      security: 'reality',
      flow: 'xtls-rprx-vision',
      sniffing: { enabled: true, destOverride: ['http', 'tls'], routeOnly: true, metadataOnly: false },
      routing: { behavior: 'to_gateway', domainStrategy: 'IPIfNonMatch' },
      reality: {
        dest: 'www.microsoft.com:443',
        serverNames: ['www.microsoft.com'],
        shortIds: [],
        fingerprint: 'chrome',
      },
      transport_settings: {},
      fallbacks: { enabled: false, items: [] },
      advanced: {},
      assigned_node_ids: [],
      visibility: 'internal_only',
    }),
  },
  {
    key: 'external_ingress',
    icon: 'network',
    color: 'cyan',
    connect: 'gateway',
    initial: () => ({ address: '', port: 443, forwarding: 'haproxy' }),
  },
  {
    key: 'l4_relay',
    label: 'HAProxy',
    icon: 'network',
    color: 'blue',
    incomplete: true,
    initial: () => ({ haproxy_resource_id: '' }),
  },
  {
    key: 'tcp_relay_nginx',
    label: 'Nginx Stream',
    icon: 'network',
    color: 'green',
    type: 'tcp_relay',
    backend: 'nginx',
  },
  {
    key: 'tcp_relay_systemd',
    label: 'systemd',
    icon: 'server',
    color: 'sky',
    type: 'tcp_relay',
    backend: 'systemd',
  },
  {
    key: 'external_transit_node',
    icon: 'tower',
    color: 'rose',
    incomplete: true,
    openEditor: true,
    connect: 'internet',
    initial: () => ({ vless_uri: '', health_check: true }),
  },
  {
    key: 'route_rule',
    icon: 'route',
    color: 'amber',
    poolOnly: true,
    initial: () => ({ condition_type: 'all', priority: 100, enabled: true }),
  },
  {
    key: 'warp',
    icon: 'cloud',
    color: 'violet',
    connect: 'internet',
    initial: () => ({
      mode: 'managed',
      profile: 'default',
      backend: 'native_wireguard',
      with_psiphon: true,
      runtime_detection: 'auto',
      interface: 'warp',
      psiphon_host: '127.0.0.1',
      psiphon_port: 1080,
      health_check: true,
    }),
  },
  {
    key: 'external_proxy',
    icon: 'network',
    color: 'pink',
    connect: 'internet',
    initial: () => ({ proxy_type: 'socks', health_check: true }),
  },
  { key: 'blackhole', icon: 'ban', color: 'grey', initial: () => ({ response_type: 'none' }) },
  {
    key: 'openflux',
    icon: 'tower',
    color: 'teal',
    incomplete: true,
    openEditor: true,
    initial: () => ({ instance_id: '', deployment_ids: [], entry_node_id: '', bridge_port: 18443 }),
  },
];

// Graph-only nodes can never be created from untrusted drag data.
const fixed: readonly Definition[] = [
  { key: 'pool_output', icon: 'output', color: 'output' },
  { key: 'gateway_root', icon: 'gateway', color: 'accent' },
  { key: 'gateway', icon: 'gateway', color: 'accent' },
  { key: 'internet', icon: 'internet', color: 'cyan' },
  { key: 'geo_asset', icon: 'geo', color: 'teal' },
  { key: 'unresolved_target', icon: 'error', color: 'error' },
];
export function appearance(item: Definition) {
  const [accent, bg, border] = colors[item.color];
  return { accent, bg, border };
}
export function canvasTypes<T>(icons: Record<Icon, T>) {
  const map: Record<string, { type: string; icon: T; accent: string; bg: string; border: string }> = {};
  for (const item of [...fixed, ...blocks]) {
    const type = item.type || item.key;
    map[type] ??= { type, icon: icons[item.icon], ...appearance(item) };
  }
  return map;
}

export function visibleBlocks(scope: PaletteScope) {
  if (scope.readOnly) return [];
  return blocks.filter((item) =>
    scope.pool
      ? !item.backend && scope.poolTypes.has(item.key)
      : !item.poolOnly && (!item.backend || scope.canSelectRelay),
  );
}

export function disabled(item: Definition, scope: PaletteScope, graph: Graph) {
  return (
    item.key === 'entry_node' && scope.standalone && graph.nodes.some((n) => n.data.blockType === 'entry_node')
  );
}

export function freePosition(nodes: Block[], point: Point) {
  const pos = { ...point };
  while (nodes.some((n) => Math.abs(n.position.x - pos.x) < 225 && Math.abs(n.position.y - pos.y) < 112))
    pos.y -= 140;
  return pos;
}

function pairState(graph: Graph, edit: PairEdit) {
  const target = edit.target_id;
  const entries = graph.nodes.filter(
    (n) => n.data.blockType === 'entry_node' && n.data.payload?.assigned_node_ids?.includes(target),
  );
  const old = graph.nodes.filter((n) => n.data.blockType === 'tcp_relay' && n.data.payload.target_id === target);
  const current = old[0];
  if (old.length > 1 || (current?.data.payload.relay_id || '') !== edit.expected_id || entries.length > 1) return;
  const root = graph.nodes.find((n) => n.data.blockType === 'gateway_root');
  const entry = entries[0];
  const before = current && graph.edges.find((e) => e.source === root?.id && e.target === current.id);
  const after = current && graph.edges.find((e) => e.source === current.id && e.target === entry?.id);
  const direct = graph.edges.find((e) => e.source === root?.id && e.target === entry?.id);
  const rest = graph.edges.filter((e) => e.source !== current?.id && e.target !== current?.id);
  return { root, entry, current, before, after, direct, rest };
}

function systemLink(edge: Edge): Edge {
  return { ...edge, deletable: false, data: { locked: true, system: true } };
}
export function removePair(graph: Graph, edit: PairEdit, make: Factory): Graph | null {
  const state = pairState(graph, edit);
  if (!state?.current || !edit.remove) return null;
  const { root, entry, current, before, rest } = state;
  if (root && entry && !rest.some((e) => e.target === entry.id))
    rest.push(systemLink({ ...(before || make.edge(root.id, entry.id)), target: entry.id }));
  return { nodes: graph.nodes.filter((n) => n !== current), edges: rest };
}

// All palette placements, including a confirmed relay selection, go through
// one factory and produce one undoable change. No network calls here.
export function addBlock(
  graph: Graph,
  scope: PaletteScope,
  key: string,
  point: Point | undefined,
  make: Factory,
  label: (type: string) => string,
  edit?: PairEdit,
) {
  const item = visibleBlocks(scope).find((b) => b.key === key);
  if (!item || disabled(item, scope, graph) || !!edit !== !!item.backend) return null;
  let nodes = graph.nodes.map((n) => ({ ...n, selected: false }));
  let edges: Edge[] = graph.edges.map((e) => ({ ...e, selected: false }));
  let payload = item.initial?.() ?? {};
  let position = point;
  let current: Block | undefined;
  const pair = edit ? pairState(graph, edit) : undefined;
  if (edit) {
    if (!pair?.root || !pair.entry || edit.remove || !edit.relay_id || edit.backend !== item.backend) return null;
    const { root, entry } = pair;
    current = pair.current;
    payload = { target_id: edit.target_id, relay_id: edit.relay_id, backend: item.backend };
    position = current?.position || point;
    if (!position) {
      const x = Math.min(root.position.x, entry.position.x - 530);
      nodes = nodes.map((n) => (n.id === root.id ? { ...n, position: { ...root.position, x } } : n));
      position = { x: x + 245, y: entry.position.y };
    }
    if (!current) position = freePosition(nodes, position);
  }
  if (!position) return null;
  const node: Block = {
    id: current?.id || make.id(),
    type: 'block',
    position,
    selected: false,
    ...(item.backend ? { deletable: false } : {}),
    data: {
      blockType: item.type || item.key,
      label: item.label || label(item.key),
      payload,
      status: item.incomplete ? 'incomplete' : 'ok',
    },
  };
  if (pair?.root && pair.entry) {
    const { root, entry, direct, before, after, rest } = pair;
    edges = [
      ...rest.filter((e) => e !== direct),
      { ...(before || direct || make.edge(root.id, node.id)), target: node.id, deletable: true, data: {} },
      { ...(after || make.edge(node.id, entry.id)), deletable: true, data: {} },
    ];
  } else if (scope.pool && item.key === 'transit_node') {
    const root = nodes.find((n) => n.data.blockType === 'gateway_root');
    const end = nodes.find((n) => n.data.blockType === 'pool_output');
    if (root && end) edges.push(make.edge(root.id, node.id), make.edge(node.id, end.id));
  } else if (item.connect === 'gateway') {
    const root = nodes.find((n) => ['gateway_root', 'gateway'].includes(n.data.blockType));
    if (!root) return null;
    edges.push(systemLink(make.edge(root.id, node.id)));
  } else if (item.connect === 'internet') {
    const end = nodes.find((n) => n.data.blockType === 'internet');
    if (end) edges.push({ ...make.edge(node.id, end.id), deletable: false, data: { locked: true } });
  }
  return {
    node,
    openEditor: !!item.openEditor,
    graph: { nodes: current ? nodes.map((n) => (n.id === node.id ? node : n)) : [...nodes, node], edges },
  };
}
