export const channels = [
  {
    id: 'network',
    label: 'Сеть',
    axes: [
      ['rx', 'Приём'],
      ['tx', 'Передача'],
    ],
  },
  { id: 'cpu', label: 'CPU', axes: [['cpu', 'CPU']] },
  { id: 'memory', label: 'ОЗУ', axes: [['memory', 'ОЗУ']] },
  { id: 'disk', label: 'Диск', axes: [['disk', 'Диск']] },
];
export const timeLabel = (ms) =>
  new Date(ms).toLocaleTimeString('ru-RU', { hour: '2-digit', minute: '2-digit' });
export const number = (value) => value.toLocaleString('ru-RU', { maximumFractionDigits: 2 });
export function tabName(search) {
  const key = new URLSearchParams(search).get('tab');
  return key === 'availability' ? 'monitoring' : key || 'overview';
}

// Slots are aligned with the server clock. Preserve missing minutes and
// individual missing counters even when another series has a reading.
export function chartWindow(data, hours, channel) {
  const count = 60 * hours;
  const stop = Math.floor(Date.parse(data?.as_of) / 60000);
  if (!Number.isFinite(stop) || data.hours !== hours || !Array.isArray(data.samples)) return null;
  const start = stop - count;
  const points = Array.from({ length: count + 1 }, (_, i) => ({ ms: (start + i) * 60000 }));
  for (const sample of data.samples) {
    const pt = points[Math.floor(Date.parse(sample?.at) / 60000) - start];
    if (!pt) continue;
    for (const [key] of channel.axes) {
      const value = sample[key];
      if (Number.isFinite(value) && value >= 0) pt[key] = value;
    }
  }
  const values = points.flatMap((pt) => channel.axes.map(([key]) => pt[key]).filter(Number.isFinite));
  const peak = Math.max(0, ...values);
  const pow = 10 ** Math.floor(Math.log10(peak || 1));
  const max =
    channel.id === 'network' ? Math.max(0.04, [1, 2, 4, 8, 10].find((v) => v * pow >= peak) * pow) : 100;
  return { points, max, hasSamples: values.length > 0 };
}

export function segments(points, key, max) {
  const paths = [];
  let path;
  for (const [i, p] of points.entries()) {
    if (!Number.isFinite(p[key])) {
      path = null;
      continue;
    }
    if (!path) {
      path = [];
      paths.push(path);
    }
    path.push([(i * 600) / (points.length - 1), 160 * (1 - p[key] / max)]);
  }
  return paths;
}

export function checkRows(n, health, asOf) {
  const rows = [];
  function add(name, v, age, tab) {
    rows.push({ name, ...v, age, tab });
  }
  add('Агент Axottle', n.agent, n.heartbeat, 'agent');
  if (n.isRelay) {
    const backend = { nginx: 'Nginx Stream', systemd: 'systemd' }[n.relay?.backend] || 'Мост';
    add([backend, n.relay?.target].filter(Boolean).join(' → '), n.service, n.checked, 'relay');
  } else {
    if (n.expectService || n.checked != null) add('Remnanode', n.service, n.checked, 'services');
    if (n.expectRW || n.snapshot != null) add('Remnawave', n.rw, n.snapshot, 'services');
  }
  if (!health) return rows;
  const v = health.nodes?.find((row) => row.id === n.id);
  for (const [key, name] of [
    ['core', 'HTTPS с панели'],
    ['xray', 'Туннели Xray'],
  ]) {
    const r = v?.sources?.[key];
    // Tunnel probes are attributed to the actual ingress. A standby or
    // relay may have no Xray sample of its own.
    if (key === 'xray' && !r && (n.standby || n.isRelay || n.routed === false)) continue;
    const age = r?.at ? Math.floor(Date.parse(asOf) / 1000 - r.at) : null;
    const off = health.scheduler === false || v?.paused || (key === 'core' && health.https === false);
    const unsupported = key === 'core' && v?.supported === false && !r;
    const stale = v?.stale || r?.stale || !Number.isFinite(age) || age < -60;
    const valid = !off && !stale && r?.total > 0 && r.ok >= 0 && r.ok <= r.total;
    const success = valid && r.ok === r.total && r.code === 'ok';
    const value = valid
      ? key === 'xray'
        ? r.ok + ' из ' + r.total
        : success
          ? 'Доступен'
          : 'Сбой HTTPS'
      : off
        ? 'Отключено'
        : unsupported
          ? 'Нет цели HTTPS'
          : r?.total
            ? 'Устарело'
            : 'Нет замера';
    add(
      name,
      {
        label: value,
        tone: !valid ? 'muted' : success ? 'good' : 'bad',
        source: key,
        incomplete: !off && !valid,
      },
      !Number.isFinite(age) || age < -60 ? null : Math.max(age, 0),
      'monitoring',
    );
  }
  return rows;
}

export function diagnosis(n, rows) {
  const failed = rows.filter((r) => r.tone === 'bad');
  const primary = failed[0],
    issue = n.notices[0];
  if (primary) {
    const reasons = failed
      .slice(1)
      .map((r) =>
        r.source === 'xray'
          ? 'Проверки Xray прошли ' + r.label
          : r.name === 'Remnawave'
            ? 'Нет связи с Remnawave'
            : r.name + ' · ' + r.label,
      );
    if (primary.name === 'Remnanode' && failed.some((r) => r.source === 'xray')) {
      const probe = failed.find((r) => r.source === 'xray');
      return {
        tone: 'bad',
        title: 'Remnanode ' + primary.label.toLowerCase(),
        body:
          'Успешных проверок Xray — ' +
          probe.label +
          '.' +
          (n.agent.tone === 'good' ? ' Агент на связи.' : ''),
        tab: primary.tab,
      };
    }
    if (n.agent.tone === 'good') reasons.push('Агент на связи');
    return {
      tone: 'bad',
      title: primary.name + ' ' + primary.label.toLowerCase(),
      body: reasons.join('. ') || 'Проверьте результаты последнего опроса.',
      tab: primary.tab,
    };
  }
  if (n.metrics.some((m) => m.tone) && ['bad', 'warn'].includes(issue.tone))
    return { tone: issue.tone, title: issue.label, body: issue.reason, tab: 'metrics' };
  const incomplete = rows.filter((r) => r.incomplete);
  if (incomplete.length && issue.tone === 'good')
    return {
      tone: 'muted',
      title: 'Проверки неполны',
      body: incomplete.map((r) => r.name + ' · ' + r.label.toLowerCase()).join('. '),
      tab: 'monitoring',
    };
  return {
    tone: issue.tone,
    title: issue.label,
    body: issue.reason,
    tab: n.isRelay ? 'relay' : n.missing ? 'agent' : 'services',
  };
}

export function timeline(events, health, id) {
  const items = (events || []).map((ev) => ({
    key: 'e' + ev.id,
    at: Date.parse(ev.created_at),
    label: ev.message || ev.title || ev.kind,
    tone:
      ev.kind === 'remnanode.state' && ev.details?.to === 'active'
        ? 'good'
        : ['error', 'critical', 'crit'].includes(ev.severity)
          ? 'bad'
          : ['warn', 'warning'].includes(ev.severity)
            ? 'warn'
            : 'muted',
    tab: ev.kind === 'remnanode.state' ? 'services' : 'events',
    marker: ev.kind === 'remnanode.state' ? (ev.details?.to === 'active' ? 'Запуск' : 'Остановка') : null,
  }));
  // Watch history contains samples, not incident changes.
  const hist = health?.nodes?.find((row) => row.id === id)?.history || [];
  const last = {};
  for (const r of [...hist].sort((a, b) => a.at - b.at)) {
    if (!['core', 'xray'].includes(r.source) || r.stale || !r.total) continue;
    const ok = r.code === 'ok' && r.ok === r.total;
    const prev = last[r.source];
    last[r.source] = ok;
    if (prev === ok || prev === undefined) continue;
    const name = r.source === 'core' ? 'HTTPS с панели' : 'Туннели Xray';
    items.push({
      key: r.source + r.at,
      at: r.at * 1000,
      tone: ok ? 'good' : 'bad',
      tab: 'monitoring',
      label: name + ' · ' + (ok ? 'проверка пройдена' : r.ok + ' из ' + r.total),
      marker: ok ? 'Восстановление' : 'Сбой проверки',
    });
  }
  return items.filter((e) => Number.isFinite(e.at)).sort((a, b) => b.at - a.at);
}

function siteAge(site, now) {
  const start = Date.parse(site.metadata?.last_install_scheduled_at || site.updated_at || site.created_at);
  return Number.isFinite(start) ? Math.max(0, now - start) : null;
}
export function siteDelay(site, now = Date.now()) {
  const age = siteAge(site, now);
  return age === null || age >= 720000 ? 30000 : age >= 120000 ? 12000 : 4000;
}
export function siteWait(site, now = Date.now()) {
  const age = siteAge(site, now);
  if (age === null) return 'Нет времени старта. Проверьте задачу агента';
  return (
    (age >= 720000 ? 'Подтверждение задерживается. Откройте задачу агента' : 'Ожидаем подтверждения агента') +
    ' · ' +
    Math.floor(age / 60000) +
    ' мин ' +
    (Math.floor(age / 1000) % 60) +
    ' с'
  );
}
