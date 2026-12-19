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
export type Factory = { id: () => string; edge: (source: string, target: string) => Edge };
export type PaletteScope = {
  pool: boolean;
  poolTypes: ReadonlySet<string>;
  canSelectRelay: boolean;
  supported?: ReadonlySet<string>;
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
    openEditor: true,
    icon: 'network',
    color: 'cyan',
    connect: 'gateway',
    initial: () => ({ address: '', port: 443, cloudflare: false }),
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
    incomplete: true,
  },
  {
    key: 'tcp_relay_systemd',
    label: 'systemd',
    icon: 'server',
    color: 'sky',
    type: 'tcp_relay',
    backend: 'systemd',
    incomplete: true,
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
  return blocks
    .filter((item) => !scope.supported || scope.supported.has(item.type || item.key))
    .filter((item) =>
      scope.pool
        ? !item.backend && scope.poolTypes.has(item.key)
        : !item.poolOnly && (!item.backend || scope.canSelectRelay),
    );
}

export function disabled(item: Definition, scope: PaletteScope, graph: Graph) {
  return (
    item.key === 'entry_node' &&
    scope.standalone &&
    graph.nodes.some((n) => n.data.blockType === 'entry_node')
  );
}

export function freePosition(nodes: Block[], point: Point) {
  const pos = { ...point };
  while (nodes.some((n) => Math.abs(n.position.x - pos.x) < 225 && Math.abs(n.position.y - pos.y) < 112))
    pos.y -= 140;
  return pos;
}

function systemLink(edge: Edge): Edge {
  return { ...edge, deletable: false, data: { locked: true, system: true } };
}
export function addBlock(
  graph: Graph,
  scope: PaletteScope,
  key: string,
  point: Point,
  make: Factory,
  label: (type: string) => string,
) {
  const item = visibleBlocks(scope).find((b) => b.key === key);
  if (!item || disabled(item, scope, graph)) return null;
  const nodes = graph.nodes.map((n) => ({ ...n, selected: false }));
  const edges: Edge[] = graph.edges.map((e) => ({ ...e, selected: false }));
  const payload = item.backend ? { backend: item.backend } : (item.initial?.() ?? {});
  const node: Block = {
    id: make.id(),
    type: 'block',
    position: point,
    selected: false,
    data: {
      blockType: item.type || item.key,
      label: item.label || label(item.key),
      payload,
      status: item.incomplete ? 'incomplete' : 'ok',
    },
  };
  if (scope.pool && item.key === 'transit_node') {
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
    graph: { nodes: [...nodes, node], edges },
  };
}

export function relayPreset(backend: unknown) {
  return blocks.find((b) => b.backend && b.backend === backend);
}

// Use the same restriction on drag preview and on commit. Only the server
// may resolve a registered listener. Either end can be connected first.
export function relayLinkAllowed(
  nodes: Block[],
  edges: Edge[],
  { source, target }: Pick<Edge, 'source' | 'target'>,
) {
  const types = new Map(nodes.map(n => [n.id, n.data.blockType]));
  const front = (id: string) => ['tcp_relay', 'external_ingress', 'l4_relay'].includes(types.get(id) || '');
  const from = types.get(source), to = types.get(target);
  const input = front(target), output = front(source);
  if (!input && !output) return !edges.some(e => e.target === target && front(e.source));
  // One default and one domain route can leave the same external front.
  const branches = edges.filter(e => e.source === source);
  const split = from === 'external_ingress' && to === 'transit_node' &&
    branches.length < 2 && branches.every(e => types.get(e.target) === 'transit_node');
  if (source === target || edges.some(e => (output && !split && e.source === source) ||
      (e.target === target && !(from === 'tcp_relay' && to === 'entry_node' && types.get(e.source) === 'tcp_relay')))) return false;
  if (input && !output) return from === 'gateway_root';
  if (!input) return to === 'entry_node' || (from !== 'tcp_relay' && to === 'transit_node');
  if (from !== 'l4_relay' || to !== 'l4_relay') return false;
  // Only HAProxy can form a chain. The candidate must not close a path.
  const next = new Map(edges.map(e => [e.source, e.target]));
  const seen = new Set([source]);
  for (let id: string | undefined = target; id && front(id); id = next.get(id)) {
    if (seen.has(id)) return false;
    seen.add(id);
  }
  return true;
}
