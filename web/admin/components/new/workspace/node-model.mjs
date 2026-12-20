export const resources = [
  { key: 'cpu', name: 'CPU', warn: 75, critical: 90 },
  { key: 'memory', name: 'ОЗУ', warn: 80, critical: 90 },
  { key: 'disk', name: 'Диск', warn: 85, critical: 95 },
];
export const filters = [
  ['all', 'Все', () => true],
  ['routes', 'В маршрутах', (n) => n.routed],
  ['issues', 'Проблемы', (n) => n.problem],
  ['missing', 'Без свежих данных', (n) => n.missing],
  ['standby', 'Резерв', (n) => n.standby],
];
export const orders = [
  { value: 'issues', label: 'Сначала проблемы' },
  { value: 'name', label: 'По названию' },
  ...resources.map((r) => ({
    value: r.key,
    label: 'По ' + (r.key === 'disk' ? 'диску' : r.name),
  })),
];
// Watch uses separate deadlines for heartbeat, service and inspection results.
// Metric samples follow the 15 minute window used by Flow. The clock comes
// from this response, even if the operator's computer is in another time zone.
const ttl = { heartbeat: 120, service: 360, relay: 660, metrics: 900, snapshot: 180 };
const roleNames = {
  entry: 'Вход',
  transit: 'Выход',
  exit: 'Выход',
  utility: 'Служебная',
  relay: 'Ретранслятор',
};
const state = (tone, label) => ({ tone, label });
const unknown = state('muted', 'Нет данных');
function age(asOf, when) {
  const seconds = (Date.parse(asOf) - Date.parse(when)) / 1000;
  return !Number.isFinite(seconds) || seconds < -60 ? null : Math.max(0, Math.floor(seconds));
}
const recent = (elapsed, limit) => elapsed !== null && elapsed <= limit;
export function ago(seconds) {
  if (seconds == null) return 'Нет замера';
  if (seconds < 60) return seconds + ' с';
  if (seconds < 3600) return Math.floor(seconds / 60) + ' мин';
  if (seconds < 86400) return Math.floor(seconds / 3600) + ' ч';
  return Math.floor(seconds / 86400) + ' дн.';
}
export function percent(value) {
  if (value == null) return '—';
  if (value > 0 && value < 0.1) return '<0,1%';
  return value.toLocaleString('ru-RU', { maximumFractionDigits: 1 }) + '%';
}
function loads(evidence) {
  const m = evidence.metrics;
  const elapsed = age(evidence.as_of, m?.measured_at);
  const fresh = recent(elapsed, ttl.metrics) && recent(age(evidence.as_of, m?.received_at), ttl.metrics);
  const metrics = resources.map((r) => {
    const x = m?.[r.key];
    const value = fresh && Number.isFinite(x) && x >= 0 && x <= 100 ? x : null;
    return { ...r, value, tone: value >= r.critical ? 'bad' : value >= r.warn ? 'warn' : '' };
  });
  return { elapsed, metrics, fresh };
}
function agentStatus(row, e) {
  if (e.has_agent === false) return state('muted', 'Без агента');
  const elapsed = age(e.as_of, e.heartbeat_at);
  if (row.agent_status === 'offline' || (row.agent_status === 'online' && elapsed > ttl.heartbeat))
    return state('bad', 'Нет связи');
  if (!row.agent_status || row.agent_status === 'not_installed') return state('muted', 'Без агента');
  if (row.agent_status === 'online' && recent(elapsed, ttl.heartbeat)) return state('good', 'В сети');
  return state('muted', 'Нет отчёта');
}
function remnanode(e) {
  const report = e.remnanode;
  if (!recent(age(e.as_of, report?.at), ttl.service)) return unknown;
  if (report.state === 'absent') return state('bad', 'Не установлен');
  if (report.state === 'activating') return state('muted', 'Запускается');
  if (report.state === 'active') return state('good', 'Работает');
  return ['failed', 'inactive', 'exited', 'dead', 'stopped'].includes(report.state)
    ? state('bad', 'Остановлен')
    : unknown;
}
function snapshot(row, e) {
  if (row.remnawave_status === 'disabled') return state('muted', 'Отключена');
  if (!recent(age(e.as_of, row.remnawave_status_updated_at), ttl.snapshot)) return unknown;
  if (row.remnawave_status === 'connected') return state('good', 'На связи');
  return row.remnawave_status === 'disconnected' ? state('bad', 'Нет связи') : unknown;
}
function inspect(e) {
  const r = e.relay;
  if (!r) return unknown;
  if (r.state === 'disabled') return state('muted', 'Отключён');
  if (r.state !== 'verified') return state('muted', 'Настраивается');
  if (!recent(age(e.as_of, r.checked_at), ttl.relay)) return unknown;
  if (r.verified === true) return state('good', 'Мост доступен');
  return r.verified === false ? state('bad', 'Сбой моста') : unknown;
}
function diagnose(n) {
  const { agent, rw, service, isRelay, metrics, managed, disabled, standby, missing } = n;
  const notices = [];
  const add = (tone, label, reason) => notices.push({ tone, label, reason });
  if (agent.tone === 'bad')
    add('bad', 'Нет связи', 'Нет связи с агентом. Проверьте службу axottle-agent и связь с панелью.');
  if ((n.expectService || isRelay) && service.tone === 'bad')
    add(
      'bad',
      isRelay ? 'Сбой моста' : 'Сбой службы',
      isRelay
        ? 'Проверка ретранслятора не прошла. Проверьте службу и целевой мост.'
        : 'Remnanode ' + service.label.toLowerCase() + '. Проверьте журнал контейнера и состояние входа.',
    );
  if (!disabled && rw.tone === 'bad') add('bad', 'Сбой Remnawave', 'Remnawave потеряла связь с нодой.');
  for (const r of metrics)
    if (r.tone)
      add(
        r.tone,
        r.name + ' ' + percent(r.value),
        `${r.name} · занято ${percent(r.value)}. Порог ${r.tone === 'bad' ? r.critical : r.warn}%.`,
      );
  if (disabled) add('muted', 'Отключена', 'Нода отключена от трафика.');
  else if (n.draining) add('muted', 'Вывод из трафика', 'Нода выводится из трафика.');
  if (managed && agent.tone === 'muted')
    add('muted', agent.label, 'Агент ещё не подтвердил связь с панелью.');
  if (n.elapsed != null && !n.fresh)
    add('muted', 'Замер устарел', 'Последний замер нагрузки устарел. Проверьте отправку метрик агентом.');
  else if (missing && agent.tone === 'good')
    add(
      'muted',
      n.fresh ? 'Неполный замер' : 'Нет замера',
      'Нет свежих данных по ресурсам — ' +
        metrics
          .filter((r) => r.value === null)
          .map((r) => r.name)
          .join(', ') +
        '.',
    );
  if (!disabled && (isRelay || n.expectService) && service.tone === 'muted')
    add(
      'muted',
      isRelay ? 'Нет проверки' : 'Нет отчёта',
      isRelay ? 'Нет свежей проверки моста.' : 'Нет свежего отчёта Remnanode.',
    );
  if (!disabled && n.expectRW && rw.tone === 'muted')
    add('muted', 'Нет проверки', 'Нет свежих данных о связи с Remnawave.');
  if (!notices.length) {
    if (isRelay && service.tone === 'good')
      add('good', 'Мост доступен', 'Ретранслятор прошёл проверку моста.');
    else if (!managed && agent.tone === 'muted')
      add(
        rw.tone,
        rw.label,
        rw.tone === 'good'
          ? 'Связь подтверждена Remnawave. Замеры нагрузки от агента недоступны.'
          : 'Агент не установлен. Нет подтверждения связи с Remnawave.',
      );
    else if (standby) add('good', 'В резерве', 'Нода находится в резерве.');
    else if (!n.expectService && !n.expectRW)
      add('good', 'Агент в сети', 'Агент отвечает. Входы Remnawave не назначены.');
    else add('good', 'В норме', 'Последние проверки служб прошли.');
  }
  const rank = { bad: 0, warn: 1, muted: 2, good: 3 };
  notices.sort((a, b) => rank[a.tone] - rank[b.tone]);
  return notices;
}
const countries = new Map();
function countryLabel(code, lang) {
  if (!/^[a-z]{2}$/.test(code) || code === 'zz' || typeof Intl.DisplayNames !== 'function') return;
  if (!countries.has(lang))
    countries.set(lang, new Intl.DisplayNames(lang, { type: 'region', fallback: 'none' }));
  return countries.get(lang).of(code.toUpperCase());
}

export function nodeRow(row, canViewFlows, lang = 'ru') {
  const e = row.directory || {},
    isRelay = row.node_type === 'relay';
  const links = canViewFlows && Array.isArray(row.flows) ? row.flows.filter((f) => f?.id) : [];
  const flows = [...new Map(links.map((f) => [f.id, f])).values()];
  const roles = [...new Set(links.map((f) => roleNames[f.role]).filter(Boolean))];
  const agent = agentStatus(row, e),
    rw = isRelay ? unknown : snapshot(row, e);
  const disabled =
    row.traffic_status === 'disabled' ||
    row.status === 'disabled' ||
    (isRelay ? e.relay?.state === 'disabled' : row.remnawave_status === 'disabled');
  const draining = row.traffic_status === 'draining';
  const standby = !disabled && !draining && row.traffic_status === 'standby' && !flows.length;
  const routed = flows.length > 0 || row.in_use === true;
  const managed = isRelay || row.management_mode === 'axottle_managed' || agent.tone !== 'muted';
  const expectRW = !isRelay && Boolean(row.remnawave_node_id);
  const expectService =
    !isRelay && managed && Boolean(expectRW || routed || (e.remnanode && e.remnanode.state !== 'absent'));
  const relay = isRelay ? e.relay : null;
  const service = isRelay ? inspect(e) : remnanode(e);
  const { metrics, elapsed, fresh } = loads(e);
  const missing = metrics.some((r) => r.value == null);
  const code = String(row.country_code || row.location?.country_code || '').toLowerCase();
  const name = row.display_name || row.name || row.id;
  const provider = typeof row.location?.provider === 'string' ? row.location.provider : '';
  const city = row.city || (typeof row.location?.city === 'string' ? row.location.city : '');
  const supplied =
    row.country_name || (typeof row.location?.country_name === 'string' && row.location.country_name);
  const geo =
    countryLabel(code, lang) ||
    supplied ||
    code.toUpperCase() ||
    (lang === 'ru' ? 'Страна неизвестна' : 'Unknown country');
  const role = row.node_type === 'bot_runner' ? (lang === 'en' ? 'Bots only' : 'Только боты') : isRelay
    ? 'Ретранслятор'
    : roles.join(' / ') ||
      (standby ? 'Резерв' : roleNames[row.node_type] || (routed ? 'В трафике' : 'Не назначена'));
  const n = {
    id: row.id,
    name,
    ip: row.ip,
    domain: row.domain,
    description: row.description,
    code,
    provider,
    city,
    geo,
    role,
    agent,
    rw,
    service,
    expectService,
    expectRW,
    managed,
    isRelay,
    relay,
    flows,
    disabled,
    standby,
    draining,
    routed,
    metrics,
    elapsed,
    missing,
    fresh,
    heartbeat: age(e.as_of, e.heartbeat_at),
    checked: age(e.as_of, isRelay ? relay?.checked_at : e.remnanode?.at),
    snapshot: age(e.as_of, row.remnawave_status_updated_at),
  };
  n.search = [
    name,
    row.name,
    row.ip,
    row.domain,
    code,
    geo,
    supplied || '',
    city,
    provider,
    role,
    relay?.target,
    ...flows.map((f) => f.name),
  ]
    .join(' ')
    .toLocaleLowerCase('ru');
  n.notices = diagnose(n);
  n.status = n.notices[0];
  n.problem = ['bad', 'warn'].includes(n.status.tone);
  return n;
}
const collate = new Intl.Collator('ru', { numeric: true, sensitivity: 'base' });
export function selectNodes(rows, view) {
  const term = view.query.trim().toLocaleLowerCase('ru');
  const matches = rows.filter((n) =>
    view.flow ? n.flows.some((f) => f.id === view.flow) : n.search.includes(term),
  );
  const groups = filters.map(([id, label, match]) => ({ id, label, items: matches.filter(match) }));
  const chosen = groups.find((g) => g.id === view.filter) || groups[0];
  const metric = resources.findIndex((r) => r.key === view.order);
  const rank = (n) =>
    n.status.tone === 'bad' ? 0 : n.status.tone === 'warn' ? 1 : n.missing ? 2 : n.standby ? 4 : 3;
  const display = chosen.items.sort((a, b) => {
    const diff =
      metric >= 0
        ? (b.metrics[metric].value ?? -1) - (a.metrics[metric].value ?? -1)
        : view.order === 'issues'
          ? rank(a) - rank(b)
          : 0;
    return diff || collate.compare(a.name, b.name) || a.id.localeCompare(b.id);
  });
  return { groups, display };
}
