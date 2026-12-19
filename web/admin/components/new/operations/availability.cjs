'use strict';
const { pollVisible } = require('./poll.cjs');
// Same read permission as the availability and external-providers endpoints.
function canReadAvailability(can) {
  return (
    can('nodes.view') &&
    ['health.view', 'health.manage', 'settings.view', 'settings.manage'].some((p) => can(p))
  );
}

function agentHint(n, t) {
  if (n.has_agent === false) return t('Агент отсутствует', 'No agent');
  if (!n.live) return t('Нет связи', 'Offline');
  if (!n.capable) return t('Обновите агент', 'Update agent');
  if (!n.supported) return t('Нужны домен и публичный IP', 'Domain and public IP required');
  return n.host;
}

function Availability({ React, api, Card, Title, Button, id }) {
  const h = React.createElement,
    ru = (document.documentElement.lang || navigator.language).toLowerCase().startsWith('ru');
  const t = (r, e) => (ru ? r : e);
  const [view, set] = React.useState(null),
    [error, fail] = React.useState(false),
    [reload, retry] = React.useReducer((x) => x + 1, 0);
  React.useEffect(() => {
    let live = true,
      seq = 0;
    const read = async () => {
      const ticket = ++seq;
      try {
        const v = await api.get(
          '/api/v1/health/availability' + (id ? '?node_id=' + encodeURIComponent(id) : ''),
        );
        if (!Array.isArray(v.nodes) || (id && v.nodes[0]?.id !== id)) throw Error();
        if (live && ticket === seq) {
          fail(false);
          set(v);
        }
      } catch {
        if (live && ticket === seq) fail(true);
      }
    };
    const stop = pollVisible(read, 30000);
    return () => {
      live = false;
      stop();
    };
  }, [id, reload]);
  const layout = {
    display: 'grid',
    gap: 14,
    minWidth: 0,
    overflowWrap: 'anywhere',
    gridTemplateColumns: 'minmax(0,1fr)',
  };
  const row = (...children) =>
    h(
      'div',
      {
        style: {
          display: 'flex',
          gap: 10,
          flexWrap: 'wrap',
          alignItems: 'center',
          justifyContent: 'space-between',
        },
      },
      ...children,
    );
  const note = (...children) =>
    h('div', { style: { fontSize: 13, lineHeight: 1.55, color: 'var(--axo-text-muted)' } }, ...children);
  const stack = (...children) => h('div', { style: layout }, ...children);
  const button = (label, fn) => h(Button, { size: 'sm', variant: 'outline', onClick: fn }, label);
  const card = (title, desc, ...children) =>
    h(Card, { padding: 'md' }, stack(h(Title, { title, description: desc }), ...children));
  const tone = (state, text) =>
    h(
      'span',
      {
        style: {
          fontWeight: 500,
          color:
            'var(--axo-' +
            (state === 'ok'
              ? 'status-ok'
              : state === 'incident'
                ? 'status-crit'
                : state === 'pending'
                  ? 'status-warn'
                  : 'text-muted') +
            ')',
        },
      },
      text,
    );
  const time = (at) => (at ? new Date(at * 1000).toLocaleString(ru ? 'ru-RU' : 'en-GB') : '—');
  const heading = t('Доступность', 'Availability');
  if (error)
    return card(
      heading,
      t('Проверьте доступ к Health и управляемой ноде.', 'Check Health and managed node permissions.'),
      button(t('Повторить', 'Retry'), retry),
    );
  if (!view || (id && view.nodes[0]?.id !== id)) return note(t('Получаем результаты…', 'Loading results…'));
  const signal = (n) =>
    n.paused || !view.scheduler
      ? t('Пауза', 'Paused')
      : n.stale
        ? t('Нет свежих данных', 'No fresh samples')
        : {
            incident: t('Сбой', 'Incident'),
            ok: t('Доступен', 'Available'),
            pending: t('Перепроверяем', 'Rechecking'),
          }[n.signal.status] || t('Недостаточно данных', 'Insufficient data');
  const badge = (n) => tone(n.stale ? 'unknown' : n.signal.status, signal(n));
  if (!id)
    return card(
      t('Агенты Axottle', 'Axottle agents'),
      t(
        'Автоматически подключаются управляемые ноды текущего проекта. Расписание и уведомления настраиваются в Health.',
        'Managed nodes in this project participate automatically. Configure schedules and alerts in Health.',
      ),
      note(
        t('С панели', 'Panel'),
        ' · ',
        view.https ? t('включено', 'on') : t('выключено', 'off'),
        '  /  ',
        t('Между нодами', 'Between nodes'),
        ' · ',
        view.peers ? t('включено', 'on') : t('выключено', 'off'),
      ),
      !view.nodes.length && note(t('Нет управляемых нод', 'No managed nodes')),
      ...view.nodes.map((n) =>
        row(
          h(
            'a',
            {
              href: '/new/nodes/' + encodeURIComponent(n.id) + '?tab=monitoring',
              style: { color: 'var(--axo-accent)' },
            },
            n.name,
          ),
          note(agentHint(n, t)),
          badge(n),
        ),
      ),
    );
  const n = view.nodes[0],
    src = n.sources || {},
    hist = n.history || [];
  const label = (k) =>
    k === 'core'
      ? t('Панель', 'Panel')
      : k === 'xray'
        ? 'Xray'
        : view.names[k] || t('Прежняя нода', 'Previous node');
  const why = (v) =>
    !v || !v.total
      ? t('Нет замера', 'No sample')
      : {
          ok: t('Доступен', 'Available'),
          dns: t('Ошибка DNS', 'DNS failed'),
          dns_mismatch: t('Другой IP в DNS', 'DNS mismatch'),
          certificate: t('Ошибка сертификата', 'Invalid certificate'),
          tcp: t('TCP недоступен', 'TCP failed'),
          tls_timeout: t('Тайм-аут TLS', 'TLS timeout'),
          tls: t('Ошибка TLS', 'TLS failed'),
          http: t('Ошибка HTTP', 'HTTP failed'),
          tunnel: t('Сбой туннеля', 'Tunnel failure'),
        }[v.code] || '—';
  const evidence = (v) =>
    v?.evidence === 'zero'
      ? t(
          'Агент дважды увидел 0 входящих байт на тестовом соединении. Место потери неизвестно.',
          'Agent observed zero received bytes twice. Loss location unknown.',
        )
      : v?.evidence === 'received'
        ? t('Агент подтвердил получение данных.', 'Agent confirmed incoming data.')
        : t('Нет парного замера', 'No paired measurement');
  const report = () => {
    const lines = [
      t('Диагностика HTTPS', 'HTTPS diagnostics'),
      n.host + ' · ' + n.ip + ' · TCP 443',
      t('Время UTC. Только проверки с сервера панели.', 'UTC. Only HTTPS checks from the panel.'),
    ];
    for (const v of hist.filter((x) => x.source === 'core').slice(0, 50)) {
      lines.push(
        [
          new Date(v.at * 1000).toISOString(),
          v.client || '—',
          why(v),
          'TCP ' + (v.tcp_ms || '—') + ' ms',
          'TLS ' + (v.tls_ms || '—') + ' ms',
          'HTTP ' + (v.http || '—'),
          t('TLS отправлено / получено', 'TLS sent / read') +
            ' ' +
            (v.sent || 0) +
            ' / ' +
            (v.read || 0) +
            ' B',
          evidence(v),
        ].join(' · '),
      );
    }
    const url = URL.createObjectURL(new Blob([lines.join('\n')], { type: 'text/plain;charset=utf-8' }));
    const a = document.createElement('a');
    a.href = url;
    a.download = 'HTTPS-' + n.host + '.txt';
    a.click();
    setTimeout(() => URL.revokeObjectURL(url), 2000);
  };
  const ms = (x) => (x ? x + t(' мс', ' ms') : '—');
  const show = (source, v) => {
    const old = n.stale || v?.stale || !v?.total;
    return h(
      'div',
      { key: source, style: { paddingTop: 12, borderTop: '1px solid var(--axo-border)' } },
      row(
        h('strong', null, label(source)),
        tone(
          old ? 'unknown' : v.code === 'ok' ? 'ok' : 'incident',
          old && v ? t('Устарело', 'Stale') : why(v),
        ),
      ),
      v &&
        row(
          note(
            source === 'xray'
              ? v.ok + ' / ' + v.total + ' · ' + t('затронуто Flow ', 'affected Flows ') + (v.flows || 0)
              : 'DNS ' +
                  ms(v.dns_ms) +
                  ' · TCP ' +
                  ms(v.tcp_ms) +
                  ' · TLS ' +
                  ms(v.tls_ms) +
                  ' · HTTP ' +
                  (v.http || '—'),
          ),
          note(time(v.at)),
        ),
      v?.failed > 0 &&
        v.failed < view.confirm &&
        note(t('Подтверждения сбоя ', 'Failure confirmations '), v.failed, ' / ', view.confirm),
      v?.alarm &&
        v.passed > 0 &&
        note(t('Подтверждения восстановления ', 'Recovery confirmations '), v.passed, ' / ', view.recover),
    );
  };
  const graph = (key, name) => {
    const entries = (n.daily || []).filter((v) => v.source === key && v.total);
    if (!entries.length) return null;
    const sum = (k) => entries.reduce((a, v) => a + v[k], 0),
      pct = (x, y) => ((100 * x) / y).toFixed(1) + '%';
    const day = Math.floor(Date.parse(view.now) / 86400000);
    return stack(
      row(h('span', null, name), note(sum('ok'), ' / ', sum('total'), ' · ', pct(sum('ok'), sum('total')))),
      h(
        'div',
        { style: { display: 'flex', gap: 2, height: 34 } },
        ...Array.from({ length: view.days }, (_, i) => {
          const d = day - view.days + 1 + i,
            v = entries.find((x) => x.day === d);
          const title =
            new Date(d * 86400000).toISOString().slice(0, 10) +
            ' · ' +
            (v ? v.ok + '/' + v.total + ' · ' + pct(v.ok, v.total) : '—');
          return h(
            'div',
            {
              title,
              key: d,
              role: 'img',
              'aria-label': title,
              style: {
                flex: 1,
                borderRadius: 4,
                background: v ? 'var(--axo-status-crit)' : 'var(--axo-surface-3)',
                display: 'flex',
                alignItems: 'end',
                overflow: 'hidden',
              },
            },
            v &&
              h('div', {
                style: {
                  width: '100%',
                  height: (100 * v.ok) / v.total + '%',
                  background: 'var(--axo-status-ok)',
                },
              }),
          );
        }),
      ),
    );
  };
  const peers = Object.keys(view.names).filter((k) => k !== id);
  const c = src.core;
  return stack(
    card(
      heading,
      n.name + ' · ' + (n.host || '—') + ' · ' + n.ip,
      row(
        badge(n),
        row(
          button(t('Обновить', 'Refresh'), retry),
          hist.some((x) => x.source === 'core') && button(t('Отчёт для хостера', 'Provider report'), report),
        ),
      ),
      !view.https && note(t('Проверки HTTPS выключены в Health.', 'HTTPS checks are disabled in Health.')),
      !n.supported &&
        note(t('Для проверки необходимы домен и публичный IP.', 'Requires a public IP and domain.')),
      view.https && show('core', c),
      c &&
        view.https &&
        note(
          'ClientHello · ',
          c.sent || 0,
          ' B   /   ServerHello · ',
          c.server_hello ? t('получен', 'received') : '—',
          '   /   ',
          evidence(c),
        ),
      show('xray', src.xray),
    ),
    card(
      t('Проверки с других нод', 'Peer measurements'),
      t(
        'HTTPS на порту 443 с проверкой имени и сертификата. Туннели Xray измеряются отдельно.',
        'HTTPS on port 443 with hostname and certificate verification. Xray is tested separately.',
      ),
      !view.peers
        ? note(t('Выключено в Health', 'Disabled in Health'))
        : !peers.length
          ? note(t('Нет других управляемых нод', 'No peers'))
          : peers.map((k) => show(k, src[k])),
    ),
    card(
      t('История доступности', 'Availability history'),
      t(
        'Доля успешных проверок по дням UTC. Серый цвет означает отсутствие замеров.',
        'Daily success ratios in UTC. Gray indicates missing samples.',
      ),
      graph('core', 'HTTPS · ' + label('core')),
      graph('peers', t('HTTPS · ноды', 'HTTPS · nodes')),
      graph('xray', 'Xray'),
      !hist.length && note(t('Ожидаем первый замер', 'Waiting for measurements')),
      !!hist.length &&
        h(
          'details',
          null,
          h('summary', { style: { cursor: 'pointer' } }, t('Последние проверки', 'Recent checks')),
          h(
            'div',
            { style: { maxHeight: 352, overflow: 'auto' } },
            ...hist.map((v) =>
              h(
                'div',
                {
                  key: v.at + v.source,
                  style: { paddingBlock: 8, borderBottom: '1px solid var(--axo-border)' },
                },
                row(label(v.source), note(time(v.at)), why(v)),
                v.evidence && note(evidence(v)),
              ),
            ),
          ),
        ),
    ),
  );
}
module.exports = { Availability, canReadAvailability, agentHint };
