// The catalog, published inlets and tunnel analytics are independent reads.
// Never attribute a measurement taken on another revision to the current Flow.
export const checks = {
  deployment: 'Развёртывание',
  resilience: 'Резерв',
  config: 'Конфигурация',
  capacity: 'Ресурсы',
  certificates: 'TLS',
  latency: 'Задержка',
  pool_eligibility: 'Пулы',
  regional_reachability: 'Регионы',
};
export const strategies = {
  leastPing: 'Низкая задержка',
  leastLoad: 'Стабильные пути',
  roundRobin: 'По кругу',
  random: 'Случайно',
};
const cellLabels = {
  deployment_apply_failed: 'Не применено',
  deployment_drift_detected: 'Нужна сверка',
  deployment_apply_in_progress: 'Применяется',
  deployment_partial: 'Частично',
  topology_single_point: 'Нет резерва',
  topology_redundant: 'Есть резерв',
  config_drift: 'Расхождение',
  config_ok: 'Совпадает',
  pool_catalog_missing: 'Пул удалён',
  pool_changes_waiting: 'Есть изменения',
  pool_runtime_below_minimum: 'Мало доступных',
  pool_catalog_below_minimum: 'Мало участников',
  pool_member_degraded: 'Есть сбой',
  certificate_expired: 'Истёк',
  certificate_expiring: 'Истекает',
  regional_not_configured: 'Не заданы',
  tunnel_failed: 'Сбой туннеля',
  tunnel_partial: 'Частичный сбой',
  tunnel_incomplete: 'Неполный замер',
};
export function metric(cell) {
  if (cell?.freshness === 'fresh' && Number.isFinite(cell.p95_latency_ms) && cell.p95_latency_ms > 0)
    return Math.round(cell.p95_latency_ms) + ' мс';
  return '—';
}
export function result(cell) {
  if (!cell) return ['muted', 'Нет данных'];
  const { status, code, freshness } = cell;
  const level = { critical: 'crit', warning: 'warn', ok: 'ok' }[status] || 'muted';
  if (code === 'capacity_critical' || code === 'capacity_warning') {
    const name = { cpu: 'CPU', memory: 'Память', disk: 'Диск' }[cell.max_utilization_resource] || 'Ресурсы';
    return [
      level,
      name +
        (Number.isFinite(cell.max_utilization_percent)
          ? ' · ' + Math.round(cell.max_utilization_percent) + '%'
          : ''),
    ];
  }
  if (status === 'not_applicable') return ['muted', cellLabels[code] || 'Не требуется'];
  if (level === 'crit' || level === 'warn')
    return [
      level,
      cellLabels[code] || (metric(cell) !== '—' ? metric(cell) : level === 'crit' ? 'Сбой' : 'Внимание'),
    ];
  if (freshness === 'stale') return ['muted', 'Устарело'];
  if (freshness === 'partial') return ['muted', 'Частично'];
  if (status !== 'ok' || freshness !== 'fresh') return ['muted', cellLabels[code] || 'Нет данных'];
  return [level, cellLabels[code] || (metric(cell) !== '—' ? metric(cell) : 'Норма')];
}
export function memberState(m) {
  if (!m.online) return ['warn', 'Агент не в сети'];
  if (m.service === 'inactive') return ['crit', 'Служба остановлена'];
  const ports = m.inlets || [];
  if (ports.some((p) => p.status === 'missing')) return ['crit', 'Порт не слушает'];
  if (m.service !== 'active' || !ports.length || ports.some((p) => p.status !== 'listening'))
    return ['muted', 'Нет замера'];
  return ['ok', 'Слушает'];
}
export function poolMemberState(m) {
  if (!m.enabled) return ['muted', 'Выключен'];
  if (m.drained) return ['muted', 'Выведен'];
  return m.agent_status === 'online' ? ['ok', 'В сети'] : ['warn', 'Нет связи'];
}
function state(flow, ready, cells, members) {
  const { applied, observed } = flow.state || {};
  if (
    ready?.pending ||
    applied?.transition === 'reconciliation_required' ||
    applied?.status === 'drift_detected'
  )
    return ['warn', 'Нужна сверка'];
  if (applied?.transition === 'failed') return ['crit', 'Не применено'];
  if (applied?.transition === 'applying') return ['muted', 'Применяется'];
  if (!flow.active_version_id) return ['muted', 'Черновик'];
  const fresh = observed?.freshness === 'fresh';
  if ((fresh && observed.status === 'critical') || cells?.tunnel?.status === 'critical')
    return ['crit', 'Сбой'];
  for (const key of ['capacity', 'certificates', 'regional_reachability', 'resilience']) {
    const c = cells?.[key];
    if (c?.status === 'critical' && c.freshness !== 'stale')
      return ['warn', key === 'capacity' ? result(c)[1] : checks[key] + ' · ' + result(c)[1]];
  }
  if (
    (fresh && observed.status === 'degraded') ||
    members.some((m) => ['warn', 'crit'].includes(memberState(m)[0])) ||
    [cells?.deployment, cells?.config, cells?.latency, cells?.tunnel, cells?.pool_eligibility].some(
      (c) => c?.status === 'critical' || (c?.status === 'warning' && c?.code === 'tunnel_partial'),
    )
  )
    return ['warn', 'Есть сбой'];
  if (
    cells?.tunnel
      ? cells.tunnel.status === 'ok' && cells.tunnel.freshness === 'fresh'
      : fresh && observed.status === 'healthy'
  )
    return ['ok', 'Работает'];
  if (cells?.tunnel?.freshness === 'stale' || observed?.freshness === 'stale')
    return ['muted', 'Замер устарел'];
  return ['muted', 'Нет замера'];
}
function current(byId, flow) {
  const value = byId.get(flow.id);
  return flow.active_version_id && value?.active_version_id === flow.active_version_id ? value : null;
}
export function directory(
  project,
  flows,
  pools,
  verification,
  analytics,
  now = Date.now(),
  unavailable = false,
) {
  const assigned = new Map();
  const inventory = new Map(verification.map((r) => [r.id, r]));
  const health = new Map(analytics.map((r) => [r.flow_id, r]));
  const rows = flows
    .filter((f) => f.project_id === project && f.status !== 'archived' && f.work_state !== 'archived')
    .map((flow) => {
      const ready = current(inventory, flow),
        raw = current(health, flow);
      const expired = Date.parse(raw?.tunnel?.expires_at) <= now;
      const stale = { status: 'unknown', freshness: 'stale', code: 'tunnel_stale' };
      const cells = unavailable
        ? { tunnel: stale }
        : expired
          ? { ...raw, tunnel: stale, latency: stale }
          : raw;
      const members = ready?.members || [];
      const item = {
        ...flow,
        ready,
        cells,
        members,
        entries: members.filter((m) => m.role === 'entry'),
        links: [],
        draft:
          !flow.active_version_id ||
          !!flow.state?.desired?.has_unapplied_changes ||
          flow.work_state === 'dirty',
        statusInfo: state(
          unavailable || expired ? { ...flow, state: { ...flow.state, observed: null } } : flow,
          ready,
          cells,
          members,
        ),
      };
      assigned.set(item.id, item);
      return item;
    });
  const groups = pools
    .filter((p) => p.project_id === project)
    .map((pool) => {
      const links = new Map();
      for (const ref of pool.flow_links || []) {
        const flow = assigned.get(ref.flow_id);
        if (!flow) continue;
        if (ref.source === 'active' && (!flow.active_version_id || ref.version_id !== flow.active_version_id))
          continue;
        if (ref.source === 'draft' && (ref.version_id !== flow.draft_version_id || !flow.draft)) continue;
        if (!links.has(flow.id)) links.set(flow.id, { id: flow.id, name: flow.name, sources: new Set() });
        links.get(flow.id).sources.add(ref.source);
      }
      for (const link of links.values())
        assigned.get(link.id).links.push({ id: pool.id, name: pool.name, sources: link.sources });
      return { ...pool, links: [...links.values()], members: pool.members || [] };
    });
  return { flows: rows, pools: groups };
}
export function visiblePools(flow) {
  const source = flow.active_version_id ? 'active' : 'draft';
  return flow.links.filter((link) => link.sources.has(source));
}
export function findRows(rows, query) {
  const q = query.trim().toLowerCase();
  return q
    ? rows.filter((row) =>
        [
          row.name,
          ...row.members.flatMap((m) => [m.node_name, m.relay_name]),
          ...row.links.map((l) => l.name),
        ].some((s) => s?.toLowerCase().includes(q)),
      )
    : rows;
}
export const filters = {
  Все: () => true,
  Сбои: (r) => ['crit', 'warn'].includes(r.statusInfo[0]),
  'Без замера': (r) => ['Нет замера', 'Замер устарел'].includes(r.statusInfo[1]),
  Черновики: (r) => r.draft,
};

export function tunnelLabel(name) {
  if (name === 'entry') return 'Основной вход';
  if (name === 'connection') return 'Подключение Remnawave';
  if (name === 'template') return 'Шаблон подписки';
  const match = /^(ai_)?([rd])_([a-z0-9_-]+)$/i.exec(name);
  if (!match) return name || 'Маршрут';
  const [, ai, kind, node] = match;
  const group = kind === 'd' ? 'Прямой выход' : 'Вход';
  return [node.toUpperCase(), ai ? 'AI' : group].join(' · ');
}

export function traceLabel({ timing, node_source } = {}) {
  const parts = [];
  if (node_source === 'entry_fallback') parts.push('Привязка по входу');
  if (timing?.entry_family === 'ipv4') parts.push('Вход IPv4');
  if (timing?.entry_family === 'ipv6') parts.push('Вход IPv6');
  for (const [phase, label] of [['connect', 'Локальный Xray'], ['tls', 'TLS в туннеле'], ['response', 'Ответ']]) {
    const ms = timing?.[phase + '_ms'];
    if (Number.isSafeInteger(ms) && ms >= 0)
      parts.push(label + ' ' + ms + ' мс' + (timing.phase === phase ? ' (обрыв)' : ''));
  }
  return parts.join(' · ');
}

export function siteLabel(status) {
  if (status === -1) return 'Главная страница не ответила по HTTPS';
  if (!Number.isInteger(status) || status < 100 || status > 599) return '';
  return 'Главная страница · HEAD / · HTTP ' + status;
}
