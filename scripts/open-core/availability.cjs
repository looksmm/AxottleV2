#!/usr/bin/env node
'use strict';
const vm = require('node:vm');
const { prepareExport } = require('./static-export.cjs');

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
    read();
    const timer = setInterval(read, 30000);
    return () => {
      live = false;
      clearInterval(timer);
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
              href: '/new/nodes/' + encodeURIComponent(n.id) + '?tab=availability',
              style: { color: 'var(--axo-accent)' },
            },
            n.name,
          ),
          note(
            !n.capable
              ? t('Обновите агент', 'Update agent')
              : !n.live
                ? t('Нет связи', 'Offline')
                : !n.supported
                  ? t('Нужны домен и публичный IP', 'Domain and public IP required')
                  : n.host,
          ),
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

function settings({ card, t, row, toggle, draft }) {
  const counts = [1, 2, 3, 4, 5, 6, 7, 8, 9, 10];
  return card(
    t('Доступность нод и туннелей', 'Node and tunnel availability'),
    t(
      'Общий инцидент для всех затронутых Flow одной ноды. Автоматического переключения маршрутов нет.',
      'One incident per node across affected Flows. Routing stays unchanged.',
    ),
    toggle(
      'https_enabled',
      t('HTTPS с панели', 'HTTPS from panel'),
      t(
        'Домен управляемой ноды, DNS, TCP 443, TLS, сертификат и HTTP.',
        'Managed node domain, DNS, TCP 443, TLS, certificate and HTTP.',
      ),
    ),
    row(
      'https_interval',
      t('Интервал HTTPS', 'HTTPS interval'),
      t('Для каждого публичного адреса.', 'Per public address.'),
      [60, 120, 300, 600, 900],
    ),
    toggle(
      'peer_checks_enabled',
      t('Проверки между нодами', 'Peer checks'),
      t(
        'Агенты одного проекта проверяют HTTPS друг у друга.',
        'Agents in one project check each other over HTTPS.',
      ),
    ),
    row(
      'peer_interval',
      t('Интервал агентов', 'Peer interval'),
      t('При занятости агента замер откладывается.', 'Busy agents defer checks.'),
      [300, 600, 900, 1800, 3600],
    ),
    toggle(
      'socket_check_enabled',
      t('Двусторонняя проверка TLS', 'Paired TLS check'),
      t(
        'При повторном сбое HTTPS с панели агент проверит счётчик принятых байтов тестового соединения.',
        'On repeated TLS failure from the panel, read the receive counter for the test socket.',
      ),
    ),
    row(
      'path_failures',
      t('Подтверждения сбоя', 'Confirm failure'),
      t('Отдельно для каждого источника.', 'Per source.'),
      counts,
      String,
    ),
    row(
      'path_recoveries',
      t('Подтверждения восстановления', 'Confirm recovery'),
      t('Только успешные замеры подряд.', 'Consecutive successes only.'),
      counts,
      String,
    ),
    toggle(
      'path_repeat_enabled',
      t('Повторять при изменении доступности', 'Notify on availability changes'),
      t(
        'По умолчанию Telegram сообщает только о начале сбоя и восстановлении ноды. Для IWTSY действуют отдельные правила.',
        'When off, Telegram sends one alert per incident and one recovery per node. IWTSY has separate notification rules.',
      ),
    ),
    draft.path_repeat_enabled &&
      row(
        'path_delta',
        t('Порог повторного оповещения', 'Change threshold'),
        t(
          'Изменение доли успешных проверок с последнего уведомления.',
          'Change in successful checks since the last notification.',
        ),
        [5, 10, 15, 20, 25, 50, 100],
        (n) => n + t(' п. п.', ' pp'),
      ),
    row(
      'path_history_days',
      t('Хранение истории доступности', 'Availability retention'),
      t('Уменьшение срока удалит старые замеры.', 'Reducing this value deletes old samples.'),
      [1, 7, 14, 30, 60, 90],
      (n) => n + t(' дн.', ' days'),
    ),
  );
}

function migrate(root, dest) {
  const base = '_next/static/chunks/app/new/';
  const edit = (s, old, value) => {
    if (s.split(old).length !== 2) throw Error('Missing or ambiguous UI anchor ' + old);
    return s.replace(old, () => value);
  };
  prepareExport(root, dest, {
    required: 'new/nodes/_.html',
    removed: [],
    forbidden: /(?!)/,
    inputs: {
      nodes: [
        base + 'nodes/%5Bid%5D/page-b891e787678b13da.js',
        'b891e787678b13da70dee7dc58b5549a4d68137389059d7ee0688ec2df61ab85',
      ],
      settings: [
        base + 'settings/page-40277fb2a9cdaa8f.js',
        '40277fb2a9cdaa8fc2bf4eedcfdcdfac6b39fef8ec8429610d04b5f43b6018ad',
      ],
      overview: [
        base + 'connection-units/page-9d5a69b1fd94fd43.js',
        '9d5a69b1fd94fd433eb37156d2dc54ec8ec3717c06f5766de331aead6eaec082',
      ],
    },
    transform(name, s) {
      if (name === 'nodes') {
        const k = 'function _0x1e19d9(){';
        s = edit(s, k, Availability.toString() + '\n' + k);
        s = edit(
          s,
          "(_0x40712c[_0x555f42(0xbce)](_0x40712c['BAdIu'],_0x2001f1)||",
          "(_0x2001f1==='availability'||_0x40712c[_0x555f42(0xbce)](_0x40712c['BAdIu'],_0x2001f1)||",
        );
        const next = "},{'value':_0x1bcdc4['aVjMx'],'label':_0x1bcdc4[_0x257e96(0xdb9)]";
        s = edit(
          s,
          next,
          "},{value:'availability',label:(document.documentElement.lang||navigator.language).toLowerCase().startsWith('ru')?'Доступность':'Availability',icon:_0x1136ce.createElement('svg',{viewBox:'0 0 24 24',width:16,height:16,stroke:'currentColor',strokeWidth:2,fill:'none'},_0x1136ce.createElement('path',{d:'M2 12h5l4-9 4 18 3-9h4'}))" +
            next,
        );
        const start = "'children':[_0x1bcdc4[_0x257e96(0x189e)](_0x1bcdc4[_0x257e96(0x196f)],_0x43ee71)";
        s = edit(
          s,
          start,
          "'children':[_0x43ee71==='availability'&&_0x1136ce.createElement(Availability,{id:_0x81a4d5,React:_0x1136ce,api:_0x4ab784.FH,Button:_0xb065e5.$,Card:_0x485b62.Zp,Title:_0x485b62.aR})," +
            start.slice(12),
        );
      } else if (name === 'settings') {
        s = edit(
          s,
          'function ProbeSettings(props) {',
          Availability.toString() + '\nfunction ProbeSettings(props) {',
        );
        s = edit(s, '...kinds.map((k) =>', "...['agents',...kinds].map((k) =>");
        s = edit(
          s,
          "const names = { latencylab: 'LatencyLab', iwtsy: 'IWTSY' };",
          "const names = { agents: t('Агенты Axottle','Axottle agents'), latencylab: 'LatencyLab', iwtsy: 'IWTSY' };",
        );
        s = edit(
          s,
          '      kinds.map((kind) =>',
          "      active === 'agents' && h(Availability,props),view && kinds.map((kind) =>",
        );
        const fields = [
          'https_enabled',
          'peer_checks_enabled',
          'socket_check_enabled',
          'https_interval',
          'peer_interval',
          'path_failures',
          'path_recoveries',
          'path_repeat_enabled',
          'path_delta',
          'path_history_days',
        ];
        s = edit(
          s,
          "      'unit_synthetic_interval',\n      'scheduler_enabled',",
          "      'unit_synthetic_interval', ..." + JSON.stringify(fields) + ",\n      'scheduler_enabled',",
        );
        s = edit(s, "const main = key === 'scheduler_enabled',", "const main = key.endsWith('_enabled'),");
        const anchor = "card(\n        t('Уведомления Watch',";
        s = edit(s, anchor, '(' + settings.toString() + ')({card,t,row,toggle,draft}),' + anchor);
        s = s
          .replace('Прямые ветки не проверяются.', 'Прямые ветки включены.')
          .replace('Direct branches are excluded.', 'Direct branches are included.');
      } else {
        const line = "h('div', null, f.name),";
        s = edit(
          s,
          line,
          line +
            "...Array.from(new Set((f.members||[]).filter(m=>m.availability_node).map(m=>m.name))).map(name=>tone('critical',name+t(' · сбой доступности',' · availability incident'))),",
        );
        const panel = "{ className: 'fa-panel', id: 'fa-' + fid },";
        s = edit(
          s,
          panel,
          panel +
            "...Array.from(new Map((f.members||[]).filter(m=>m.availability_node).map(m=>[m.availability_node,m.name]))).map(([id,name])=>link('/new/nodes/'+encodeURIComponent(id)+'?tab=availability',name+t(' · диагностика',' · diagnostics'))),",
        );
      }
      new vm.Script(s);
      return s;
    },
  });
}
if (require.main === module) migrate(...process.argv.slice(2));
module.exports = { migrate, Availability, settings };
