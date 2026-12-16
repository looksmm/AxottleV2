#!/usr/bin/env node
'use strict';
const vm = require('node:vm');
const { prepareExport } = require('./static-export.cjs');

function currentRuntime(policy, runtime) {
  if (!policy?.monitor?.enabled) return 'paused';
  const age = Date.parse(runtime?.now) - Date.parse(runtime?.at);
  return policy.revision === runtime?.revision &&
    age >= -30000 &&
    age <= (policy.monitor.detector_interval_sec + 60) * 1000
    ? 'current'
    : 'stale';
}

function Readiness({ React, api, project, manage, ui }) {
  const { h, t, card, row, stack, note, btn, badge, time } = ui;
  const [report, set] = React.useState(null),
    [busy, lock] = React.useState(false),
    [notice, notify] = React.useState(''),
    [inspections, show] = React.useState({}),
    [front, checked] = React.useState({});
  const base = '/api/v1/security/readiness';
  async function load() {
    const data = await api.get(base);
    if (data.project !== project) throw Error(t('Проект изменился', 'Project changed'));
    set(data);
  }
  React.useEffect(() => {
    load().catch(() => notify(t('Нет отчёта. Обновите данные.', 'Could not load report.')));
  }, [project]);
  async function act(n, action, options = {}) {
    if (busy) return;
    lock(true);
    notify('');
    try {
      if (action === 'refresh') {
        await load();
        return;
      }
      const post = (op, fields = {}) => api.post(base, { project, node_id: n.id, action: op, ...fields });
      const data = await post(action, options);
      if (action === 'front' || action === 'ipv6') checked((old) => ({ ...old, [n.id + action]: data }));
      else if (action === 'inspect') show((old) => ({ ...old, [n.id]: data }));
      else if (action === 'region' || action === 'role') {
        await load();
        notify(
          n.name +
            ' · ' +
            (action === 'region'
              ? t('Проверка запущена. Обновите данные через минуту.', 'Check started. Refresh in a minute.')
              : t('Роль сохранена', 'Role saved')),
        );
      } else {
        show((old) => ({ ...old, [n.id]: null }));
        notify(n.name + ' · ' + t('Правила проверены', 'Rules verified'));
        const updated = await post('inspect');
        show((old) => ({ ...old, [n.id]: updated }));
      }
    } catch (e) {
      notify(
        (n?.name || '') +
          ' · ' +
          (e?.response?.data?.error || e?.message || t('Не удалось выполнить операцию', 'Operation failed')),
      );
    } finally {
      lock(false);
    }
  }
  const roles = {
    universal: t('Универсальная', 'Universal'),
    entry: t('Вход', 'Entry'),
    transit: t('Транзит', 'Relay'),
    exit: t('Выход', 'Exit'),
    standby: t('Резерв', 'Standby'),
  };
  const header = row(
    btn(t('Обновить данные', 'Refresh'), () => act(null, 'refresh'), busy),
    busy && note(t('Выполняется…', 'Working…')),
    notice && h('span', { role: 'status' }, notice),
  );
  if (!report) return stack(header);
  const names = Object.fromEntries(report.nodes.map(({ node: n }) => [n.id, n.name]));
  function sample(name, r) {
    if (!r || r.stale || r.total === 0) return note(name + ' · ' + t('нет свежего замера', 'no recent measurement'));
    return note(
      [
        name,
        r.code || '',
        r.total ? r.ok + '/' + r.total : '',
        r.tcp_ms ? 'TCP ' + r.tcp_ms + ' ms' : '',
        r.tls_ms ? 'TLS ' + r.tls_ms + ' ms' : '',
        r.http ? 'HTTP ' + r.http : '',
        r.at ? time(new Date(r.at * 1000).toISOString()) : '',
      ]
        .filter(Boolean)
        .join(' · '),
    );
  }
  function host({ node: n, settings: d, region: g, iw, bad, total }) {
    const paths = n.state.sources || {},
      live = (s) => s && !s.stale && s.total > 0;
    const peers = Object.entries(paths).filter(([id]) => names[id]);
    const recent = peers.filter(([, r]) => live(r));
    const success = recent.filter(([, r]) => r.ok === r.total).length;
    const info = inspections[n.id],
      current = d.role,
      canEdit = report.edit;
    const labels = [n.ip, d.ipv6, n.host].filter(Boolean).join(' · ');
    const flags = [];
    if (current === 'standby') flags.push(roles.standby);
    if (n.paused) flags.push(t('Наблюдение приостановлено', 'Paused'));
    if (!n.live) flags.push(t('Агент недоступен', 'Agent offline'));
    if (!live(paths.core)) flags.push(t('Ожидаем HTTPS', 'Awaiting HTTPS'));
    else if (!paths.core.ok) flags.push(t('Сбой HTTPS', 'HTTPS failed'));
    if (recent.length && success !== recent.length)
      flags.push(t('Есть недоступные направления', 'Some paths unavailable'));
    if (!recent.length && report.nodes.length > 1) flags.push(t('Ожидаем проверки с нод', 'Waiting for peers'));
    if (!d.used) flags.push(t('Нет активного Flow', 'No active Flow'));
    if (d.used && (!live(paths.xray) || paths.xray.ok !== paths.xray.total))
      flags.push(t('Туннель не подтверждён', 'Tunnel unverified'));
    const check = (op, label, off = false) => manage && btn(label, () => act(n, op), busy || off);
    function confirm(op, target, ips) {
      const answer = window.prompt(
        n.name + ' · ' + target + '\n' + t('Для подтверждения введите название ноды', 'Enter the node name to confirm'),
      );
      if (answer === n.name) act(n, op, { confirm: answer, sources: ips });
    }
    const peersAPI = (info?.api_peers || []).join(', ');
    return h(
      'section',
      { key: n.id, className: 'sc-host' },
      row(
        h('strong', null, n.name),
        badge(roles[current]),
        badge(
          flags.length ? t('Проверить', 'Review') : t('Проверки пройдены', 'Checks passed'),
          flags.length ? 'warn' : 'ok',
        ),
        note(labels),
      ),
      flags.length > 0 && note(flags.join(' · ')),
      h(
        'div',
        { className: 'sc-details' },
        stack(
          h('strong', null, 'HTTPS · 443'),
          sample(t('Панель', 'Panel'), paths.core),
          sample('Xray', paths.xray),
          front[n.id + 'front'] && sample('IPv4', front[n.id + 'front']),
          front[n.id + 'ipv6'] && sample('IPv6', front[n.id + 'ipv6']),
        ),
        stack(
          h('strong', null, t('Доступ с нод', 'Peer paths') + ' · ' + success + '/' + recent.length),
          note(
            total
              ? t('Неудачные HTTPS за 24 ч, до 400 замеров', 'Failed HTTPS in 24 h, up to 400 samples') +
                  ' · ' +
                  bad +
                  '/' +
                  total +
                  ' (' +
                  ((100 * bad) / total).toFixed(1) +
                  '%)'
              : t('Нет истории', 'No history'),
          ),
          note(
            'IWTSY · ' +
              (iw
                ? iw.ok + '/' + iw.total + ' · ' + iw.status + ' · ' + time(new Date(iw.at * 1000).toISOString())
                : t('нет проверки 443', 'no measurement on 443')),
          ),
        ),
        stack(
          h('strong', null, t('Регион выхода', 'Exit region') + ' · ' + (d.country || '—')),
          note(
            Object.entries(g.codes || {})
              .map(([k, v]) => k + ' ' + (v || '—'))
              .join(' · ') || g.state,
          ),
          g.at && note(time(g.at)),
          g.mismatch && badge(t('Страны расходятся', 'Country mismatch'), 'warn'),
        ),
      ),
      row(
        check('front', 'HTTPS IPv4', n.paused),
        d.ipv6 && check('ipv6', 'HTTPS IPv6', n.paused),
        check('region', t('Проверить регион', 'Check region'), !n.live),
        check('inspect', t('Проверить доступы', 'Inspect access'), !n.live),
      ),
      h(
        'details',
        null,
        h('summary', null, t('Направления и роль в Flow', 'Paths and Flow role')),
        stack(
          ...peers.map(([id, r]) => h('div', { key: id }, sample(names[id], r))),
          canEdit &&
            row(
              h(
                'select',
                {
                  className: 'axo-input',
                  'aria-label': n.name + ' · Flow',
                  disabled: busy,
                  value: current,
                  onChange: (e) => act(n, 'role', { role: e.target.value, previous: current }),
                },
                Object.entries(roles).map(([k, v]) => h('option', { key: k, value: k }, v)),
              ),
              note(
                t(
                  'Роль предупреждает о несовместимом назначении при сборке. Действующие маршруты сохраняются.',
                  'Roles warn during compilation. Live routes stay unchanged.',
                ),
              ),
            ),
        ),
      ),
      info &&
        stack(
          row(
            badge(
              info.active ? 'UFW · ON' : info.allowed_api?.length ? 'nftables · API' : 'UFW · OFF',
              info.active || info.allowed_api?.length ? 'ok' : 'warn',
            ),
            note(
              'Remnanode ' +
                d.api_port +
                ' · ' +
                (peersAPI || t('нет подтверждённого источника', 'no verified source')),
            ),
            note(t('Открыты всем', 'Open to all') + ' · ' + ((info.open_rules || []).join(', ') || '—')),
          ),
          info.allowed_api?.length > 0 &&
            note((info.active ? 'UFW' : 'nftables') + ' · API · ' + info.allowed_api.join(', ')),
          info.active &&
            canEdit &&
            row(
              peersAPI &&
                info.open_rules?.includes(d.api_port + '/tcp') &&
                btn(
                  t('Ограничить API', 'Limit API'),
                  () => confirm('api', 'API ' + d.api_port + ' → ' + peersAPI, info.api_peers),
                  busy,
                ),
              info.open_rules?.includes(d.ssh_port + '/tcp') &&
                btn(
                  t('Ограничить SSH', 'Limit SSH'),
                  () => {
                    const ips = window.prompt(
                      t(
                        'IP через запятую. Включите все текущие SSH-подключения и IP Core.',
                        'Comma-separated IPs. Include all connected SSH clients and Core.',
                      ),
                    );
                    if (ips?.trim()) confirm('ssh', 'SSH ' + d.ssh_port + ' → ' + ips, ips.trim().split(/[\s,]+/));
                  },
                  busy,
                ),
              d.used &&
                info.free_1234 &&
                info.open_rules?.some((s) => s.startsWith('1234/')) &&
                btn(
                  t('Убрать разрешения 1234', 'Remove public 1234 rules'),
                  () =>
                    confirm(
                      'cleanup',
                      t(
                        'Снять общие разрешения TCP/UDP 1234, если они не нужны профилю',
                        'Remove unneeded public TCP/UDP 1234 rules',
                      ),
                    ),
                  busy,
                ),
            ),
        ),
    );
  }
  return card(
    t('Готовность нод', 'Node readiness'),
    t(
      'HTTPS, туннели, регион и доступ к управлению. Для IWTSY используются только выбранные ранее цели.',
      'HTTPS, tunnels, region and management access. IWTSY only uses previously selected targets.',
    ),
    header,
    ...report.nodes.map(host),
  );
}
function SecurityCenter({ React, api, Header, Tabs, Badge, Button, Card, Title }) {
  const h = React.createElement,
    ru = document.documentElement.lang.toLowerCase().startsWith('ru'),
    t = (r, e) => (ru ? r : e);
  const [data, set] = React.useState(null),
    [tab, go] = React.useState(''),
    [busy, lock] = React.useState(false),
    [failed, fail] = React.useState(false),
    [message, notify] = React.useState(''),
    [edit, choose] = React.useState(null),
    [query, search] = React.useState(''),
    [action, select] = React.useState(null),
    [why, reason] = React.useState('');
  const order = React.useRef(0);
  const base = '/api/v1/security/',
    ab = '/api/v1/abuse/';
  async function load(quick = false) {
    const seq = ++order.current;
    try {
      const view = await api.get(base + 'overview');
      if (!view?.project) throw Error();
      if (quick && view.abuse && data?.abuse && view.project === data.project) {
        if (seq === order.current) set((previous) => ({ ...previous, ...view }));
        return;
      }
      if (view.abuse) {
        const names = ['summary', 'policy', 'runtime', 'incidents', 'signals', 'service-identities', 'qos-overrides'];
        await Promise.all(
          names.map(async (name) => {
            try {
              view[name] = await api.get(ab + name);
            } catch {
              view[name] = null;
            }
          }),
        );
      }
      if (seq === order.current) {
        set(view);
        fail(false);
      }
    } catch {
      if (seq === order.current) {
        fail(true);
        set(null);
      }
    }
  }
  const pending = !!data?.nodes?.some((n) => [n.check_status, n.egress].includes('pending'));
  React.useEffect(() => {
    load();
    const timer = setInterval(() => load(pending), pending ? 3500 : 30000);
    return () => {
      ++order.current;
      clearInterval(timer);
    };
  }, [pending]);
  const row = (...children) => h('div', { className: 'sc-row' }, ...children);
  const stack = (...children) => h('div', { className: 'sc-stack' }, ...children);
  const note = (...children) => h('div', { className: 'sc-note' }, ...children);
  const card = (title, description, ...body) =>
    h(Card, { padding: 'md' }, stack(h(Title, { title, description }), ...body));
  const btn = (label, onClick, disabled = false, variant = 'outline') =>
    h(Button, { type: 'button', onClick, variant, disabled: busy || disabled }, label);
  const badge = (text, tone = 'neutral') => h(Badge, { tone, size: 'sm' }, text);
  const time = (d) =>
    d && Date.parse(d) > 0
      ? new Date(d).toLocaleString(ru ? 'ru-RU' : 'en-GB', { dateStyle: 'short', timeStyle: 'short' })
      : '—';
  const missing = t('Не удалось получить данные', 'Could not load data');
  if (!data)
    return card(
      t('Безопасность', 'Security'),
      failed
        ? t(
            'Данные недоступны. Проверьте права на проект и повторите запрос.',
            'Data unavailable. Check your project permissions and retry.',
          )
        : t('Загрузка…', 'Loading…'),
      failed && btn(t('Повторить', 'Retry'), load),
    );
  const { nodes = [], schedule, summary, policy, runtime, can_view, can_check, abuse, project } = data;
  const runtimeState = policy ? currentRuntime(policy, runtime) : 'stale';
  const draft = edit?.project === project ? edit : null;
  const conflict = draft && draft.revision !== schedule?.revision;
  const labels = {
    ok: t('Без замечаний', 'No findings'),
    applied: t('Совпадает', 'Matches'),
    review: t('Есть замечания', 'Review'),
    offline: t('Нет связи', 'Offline'),
    pending: t('В очереди', 'Pending'),
    missing: t('Нет проверки', 'Not checked'),
    unsupported: t('Недоступно', 'Unsupported'),
    no_reference: t('Нет эталона', 'No reference'),
    stale: t('Устарело', 'Stale'),
    invalid: t('Неполный ответ', 'Invalid report'),
    failed: t('Ошибка', 'Failed'),
    timeout: t('Нет ответа', 'Timed out'),
    drift: t('Расхождение', 'Mismatch'),
  };
  const status = (v) =>
    badge(
      labels[v] || '—',
      ['ok', 'applied'].includes(v) ? 'ok' : ['drift', 'failed', 'invalid'].includes(v) ? 'crit' : 'warn',
    );
  const hints = {
    password: t('Разрешён пароль SSH', 'SSH passwords allowed'),
    root: t('Для root разрешён вход без ограничения метода', 'Unrestricted root login'),
    ssh_unknown: t('Не удалось проверить пароль SSH', 'SSH password setting unknown'),
    root_unknown: t('Неизвестны условия входа root', 'Root setting unknown'),
    ids_unknown: t('Нет статуса служб защиты', 'Service status unknown'),
    ids_inactive: t('Fail2ban и CrowdSec не активны', 'Fail2ban and CrowdSec inactive'),
    incomplete: t('Список сокетов неполный', 'Incomplete socket list'),
    smtp: t('SMTP слушает TCP 25', 'SMTP listening on TCP 25'),
    udp: t('Активен UDP Echo или Chargen', 'UDP Echo or Chargen active'),
    dns: t('DNS слушает UDP 53', 'DNS listening on UDP 53'),
  };
  async function write(type, args) {
    if (busy) return;
    ++order.current;
    lock(true);
    notify('');
    try {
      const request = { project, revision: schedule?.revision, ...args };
      if (type === 'schedule') {
        await api.patch(base + 'schedule', request);
        choose(null);
        notify(t('Расписание сохранено', 'Schedule saved'));
      } else if (type === 'close') {
        await api.post(ab + 'incidents/' + encodeURIComponent(action.id) + '/close', args);
        select(null);
        reason('');
        notify(t('Решение записано в журнал', 'Decision logged'));
      } else {
        const result = await api.post(base + 'check', request);
        notify(
          result.queued
            ? t('Заданий отправлено · ', 'Tasks queued · ') + result.queued
            : t(
                'Новых заданий нет. Проверьте связь с агентами или повторите через минуту.',
                'No new tasks. Check agent availability or retry in one minute.',
              ),
        );
      }
    } catch (e) {
      notify(
        e.status === 409 || /409|changed/.test(e.message)
          ? t('Расписание изменилось. Обновите выбор.', 'The schedule changed. Reload your selection.')
          : t(
              'Действие не выполнено. Проверьте права и повторите.',
              'Could not complete the action. Check access and retry.',
            ),
      );
    } finally {
      await load();
      lock(false);
    }
  }
  const refreshed = () => {
    notify('');
    load();
  };
  const issues = nodes.filter((n) => n.check_status === 'review' || n.egress === 'drift');
  const verified = nodes.filter((n) => n.check_status === 'ok' && n.egress === 'applied');
  const menu = [];
  const add = (value, label, count) => menu.push({ value, label, badge: count ? badge(count, 'warn') : undefined });
  if (can_view) {
    add('nodes', t('Ноды', 'Nodes'));
    add('readiness', t('Готовность', 'Readiness'));
    add('egress', 'Egress Guard', nodes.filter((n) => n.egress === 'drift').length);
  }
  if (abuse) {
    add('cases', t('Инциденты', 'Incidents'), summary?.open_incidents);
    add('signals', t('Сигналы', 'Signals'));
    add('infra', t('Инфраструктура', 'Infrastructure'));
  }
  add('policy', t('Настройки', 'Settings'));
  const current = menu.some((m) => m.value === tab) ? tab : menu[0].value;
  const change = (k) => {
    go(k);
    notify('');
    search('');
    select(null);
    reason('');
  };
  const mins = (v) => (v ? v + t(' мин', ' min') : t('Вручную', 'Manual'));
  const stat = (label, value, description) =>
    h('div', { className: 'sc-stat' }, note(label), h('strong', { className: 'text-2xl' }, value), note(description));
  const checkAll = () =>
    btn(
      t('Проверить все', 'Check all'),
      () => write('check', {}),
      !nodes.some((n) => n.online && n.check_status !== 'pending' && n.egress !== 'pending'),
      'primary',
    );
  const head = h(Header, {
    title: t('Безопасность', 'Security'),
    description: t('Проверки агентов и события Anti-abuse', 'Agent checks and Anti-abuse activity'),
    actions: row(btn(t('Обновить', 'Refresh'), refreshed), can_check && checkAll()),
  });
  const metrics = h(
    Card,
    { padding: 'md' },
    h(
      'div',
      { className: 'sc-stats' },
      can_view &&
        stat(
          t('Агенты на связи', 'Online agents'),
          nodes.filter((n) => n.online).length + ' / ' + nodes.length,
          t('Активные управляемые ноды', 'Active managed nodes'),
        ),
      can_view &&
        stat(
          t('Без замечаний', 'No findings'),
          verified.length + ' / ' + nodes.length,
          t('Замечания · ', 'Review · ') +
            issues.length +
            t('  ·  Без отчёта · ', '  ·  Unverified · ') +
            (nodes.length - verified.length - issues.length),
        ),
      can_view &&
        stat(
          'Egress Guard',
          nodes.filter((n) => n.egress === 'applied').length + ' / ' + nodes.length,
          t('Совпадают исходящие правила', 'Matching outbound rules'),
        ),
      abuse &&
        stat(
          t('Открытые инциденты', 'Open incidents'),
          summary?.open_incidents ?? '—',
          summary ? t('Сигналов за сутки · ', 'Signals over 24h · ') + summary.signals_24h : missing,
        ),
    ),
  );
  const showBool = (b) => (b == null ? '—' : b ? t('Активен', 'Active') : t('Не активен', 'Inactive'));
  const rules = (items) =>
    items.map((r) =>
      row(h('strong', null, r.id), badge(r.protocol.toUpperCase()), note(r.ports.join(', ')), badge(r.action)),
    );
  const host = (n) =>
    h(
      'div',
      { className: 'sc-host', key: n.node_id },
      h(
        'div',
        { className: 'sc-between' },
        row(
          h('strong', null, n.node_name),
          badge(n.online ? t('На связи', 'Online') : t('Нет связи', 'Offline'), n.online ? 'ok' : 'warn'),
        ),
        can_check &&
          btn(
            t('Проверить', 'Check'),
            () => write('check', { node_id: n.node_id }),
            !n.online || [n.check_status, n.egress].includes('pending'),
          ),
      ),
      current === 'egress'
        ? stack(
            row(status(n.egress), note(time(n.egress_at))),
            n.rules?.length > 0 && note(t('Ожидаемые правила', 'Expected rules')),
            ...rules(n.rules || []),
            !n.rules?.length &&
              note(
                t(
                  'Нет валидного задания для сравнения. Проверка не создаёт правила.',
                  'No valid reference. Checks never create rules.',
                ),
              ),
            n.egress === 'drift' &&
              stack(
                note(t('На ноде обнаружены другие правила', 'Live rules differ')),
                n.observed?.length
                  ? rules(n.observed)
                  : note(
                      t('Совпадающий набор правил на ноде не подтверждён.', 'The expected rule set was not confirmed.'),
                    ),
              ),
          )
        : stack(
            row(
              row(t('Проверка ноды', 'Node check'), status(n.check_status), note(time(n.checked_at))),
              row('Egress Guard', status(n.egress), note(time(n.egress_at))),
            ),
            n.issues.length > 0 &&
              h(
                'div',
                { className: 'sc-alert' },
                n.issues.map((k) => h('div', { key: k }, hints[k] || k)),
              ),
            ['ok', 'review'].includes(n.check_status) &&
              h(
                'details',
                null,
                h(
                  'summary',
                  { className: 'cursor-pointer text-sm' },
                  t('SSH и службы защиты', 'SSH and protection services'),
                ),
                h(
                  'div',
                  { className: 'sc-details' },
                  note(
                    t('Пароль SSH · ', 'SSH password · ') +
                      (n.password_auth === 'yes'
                        ? t('Разрешён', 'Allowed')
                        : n.password_auth === 'no'
                          ? t('Запрещён', 'Disabled')
                          : '—'),
                  ),
                  note('PermitRootLogin · ' + (n.permit_root_login || '—')),
                  note('UFW · ' + (n.ufw || '—')),
                  note('Fail2ban · ' + showBool(n.fail2ban)),
                  note('CrowdSec · ' + showBool(n.crowdsec)),
                ),
              ),
          ),
    );
  function hosts() {
    const e = current === 'egress';
    return card(
      e ? 'Egress Guard' : t('Состояние нод', 'Node status'),
      e
        ? t(
            'Агент читает цепочку OUTPUT в nftables. Core сверяет правила с последним заданием этой ноды. Транзит через FORWARD проверка не охватывает.',
            'The agent reads the nftables OUTPUT chain. Core compares it to this node’s last request. Forwarded traffic is outside the check.',
          )
        : t(
            'Агент проверяет настройки SSH, службы и локальные сокеты. Доступность портов из интернета проверяется отдельно.',
            'The agent checks SSH, services and local sockets. External reachability is checked separately.',
          ),
      row(
        badge(t('Расписание · ', 'Schedule · ') + mins(schedule.minutes)),
        btn(t('Настроить', 'Configure'), () => change('policy')),
      ),
      nodes.length
        ? nodes.map(host)
        : note(t('В проекте нет активных управляемых нод.', 'No active managed nodes in this project.')),
    );
  }
  function config() {
    return stack(
      can_view &&
        card(
          t('Расписание проверок', 'Check schedule'),
          t(
            'Только чтение. Автоматического изменения SSH, фаервола и доступа пользователей нет.',
            'Read only. SSH, firewall and user access are never changed automatically.',
          ),
          can_check
            ? row(
                ...[0, 15, 30, 60, 180, 360].map((m) =>
                  btn(
                    mins(m),
                    () => choose({ project, minutes: m, revision: schedule.revision }),
                    !!conflict,
                    (draft?.minutes ?? schedule.minutes) === m ? 'primary' : 'outline',
                  ),
                ),
              )
            : note(mins(schedule.minutes)),
          draft &&
            row(
              btn(
                t('Сохранить', 'Save'),
                () => write('schedule', { minutes: draft.minutes }),
                conflict || draft.minutes === schedule.minutes,
                'primary',
              ),
              btn(t('Сбросить', 'Reset'), () => choose(null)),
              conflict &&
                note(
                  t(
                    'Расписание изменено другим оператором. Сбросьте выбор.',
                    'Another operator changed the schedule. Reset your selection.',
                  ),
                ),
            ),
          note(
            t(
              'Отчёт устаревает через интервал проверки плюс 5 минут. В ручном режиме срок составляет 35 минут.',
              'Results expire after the interval plus 5 minutes, or after 35 minutes in manual mode.',
            ),
          ),
          !can_check &&
            note(
              t(
                'Для запуска нужны права управления безопасностью и операций с нодами.',
                'Requires security management and node operations.',
              ),
            ),
        ),
      abuse &&
        card(
          'Anti-abuse',
          policy
            ? t(
                'Пороговые значения создают инциденты для оператора. Автоматических санкций нет.',
                'Thresholds create incidents for review. No automatic sanctions.',
              )
            : missing,
          policy &&
            row(
              badge(
                runtimeState === 'current'
                  ? t('Наблюдение работает', 'Monitoring active')
                  : runtimeState === 'paused'
                    ? t('Отключено', 'Disabled')
                    : t('Нет свежих данных', 'Stale'),
                runtimeState === 'current' ? 'ok' : 'warn',
              ),
              note(t('Последний цикл · ', 'Last cycle · ') + time(runtime?.at)),
              note(
                'Telegram · ' +
                  (!policy.monitor?.telegram_alerts_enabled
                    ? t('Выключен', 'Disabled')
                    : runtime?.telegram_ready
                      ? t('Готов', 'Ready')
                      : t('Недоступен', 'Unavailable')),
              ),
            ),
          btn(t('Открыть настройки Anti-abuse', 'Anti-abuse settings'), () =>
            location.assign('/new/settings?tab=antiabuse'),
          ),
        ),
    );
  }
  function infra() {
    const users = data['service-identities']?.items,
      limits = data['qos-overrides']?.overrides;
    return stack(
      card(
        t('Покрытие Anti-abuse', 'Anti-abuse coverage'),
        t('Источники данных по нодам', 'Node data sources'),
        runtimeState === 'current'
          ? runtime.nodes.map((n) =>
              row(
                h('strong', null, n.name),
                note(
                  n.paused
                    ? t('На паузе', 'Paused')
                    : !n.online
                      ? t('Нет связи', 'Offline')
                      : n.rates
                        ? t('Скорость измеряется', 'Rates available')
                        : t('Нет скорости', 'No rates'),
                ),
                badge(
                  {
                    ok: t('Соединения', 'Connections'),
                    udp_only: t('Только UDP', 'UDP only'),
                    unsupported: t('Нет conntrack', 'No conntrack'),
                    off: t('Выключено', 'Off'),
                    waiting: t('Ожидание', 'Waiting'),
                    incomplete: t('Неполный отчёт', 'Partial'),
                  }[n.snapshot] || n.snapshot,
                ),
              ),
            )
          : note(runtimeState === 'paused' ? t('Наблюдение выключено', 'Monitoring disabled') : missing),
      ),
      card(
        t('Служебные аккаунты', 'Service accounts'),
        t('Записи проекта в реестре панели', 'Project registry entries'),
        users?.length
          ? users.map((u) =>
              row(h('strong', null, u.username), note(u.service_role), badge(u.status), note(u.internal_squad_name)),
            )
          : note(users ? t('Записей нет', 'No entries') : missing),
      ),
      card(
        t('Ограничения скорости', 'Rate limits'),
        t(
          'Активные записи QoS в панели. Проверка на агенте не выполняется.',
          'Active panel QoS records. Enforcement is not verified.',
        ),
        limits?.length
          ? limits.map((l) =>
              row(h('strong', null, l.user_username || '—'), note(l.rate_kbps + ' Kbps'), note(time(l.expires_at))),
            )
          : note(limits ? t('Записей нет', 'No entries') : missing),
      ),
    );
  }
  function events() {
    const signal = current === 'signals',
      group = signal ? data.signals : data.incidents;
    if (!group) return card(missing, '', btn(t('Повторить', 'Retry'), load));
    const list = group.items.filter((i) =>
      [i.title, i.node_name, i.user_username, i.signal_type, i.summary, i.status]
        .join(' ')
        .toLowerCase()
        .includes(query.trim().toLowerCase()),
    );
    const decisions = {
      resolved: t('Решён', 'Resolved'),
      false_positive: t('Ложное срабатывание', 'False positive'),
      open: t('Открыт', 'Open'),
    };
    const pick = (v) => {
      select(v);
      reason('');
    };
    return stack(
      row(
        h('input', {
          className: 'axo-input',
          placeholder: t('Поиск по событиям', 'Search events'),
          value: query,
          onChange: (e) => search(e.target.value),
        }),
        note(t('Показано · ', 'Showing · ') + list.length + ' / ' + group.total),
      ),
      !list.length && card(t('Событий нет', 'No events'), ''),
      ...list.map((i) => {
        const title =
          i.title ||
          {
            bandwidth_spike: t('Пик скорости', 'Peak rate'),
            bandwidth_sustained: t('Средняя скорость', 'Sustained rate'),
            udp_fanout: t('Назначения UDP', 'UDP destinations'),
            connection_count: t('Число соединений', 'Connections'),
            destination_ports: t('Порты назначения', 'Destination ports'),
            smtp_count: 'SMTP',
          }[i.signal_type] ||
          i.signal_type;
        return h(
          Card,
          { key: i.id, padding: 'md' },
          stack(
            h(Title, {
              title,
              description: [i.node_name, i.user_username, time(i.detected_at || i.opened_at)]
                .filter(Boolean)
                .join(' · '),
            }),
            signal
              ? note(
                  i.metric?.value != null
                    ? t('Значение · ', 'Value · ') +
                        Number(i.metric.value).toFixed(1) +
                        t('  ·  Порог · ', '  ·  Threshold · ') +
                        (i.threshold?.threshold ?? '—')
                    : i.source,
                )
              : stack(
                  row(
                    badge(decisions[i.status] || i.status, i.status === 'open' ? 'warn' : 'neutral'),
                    i.summary && note(i.summary),
                  ),
                  i.closed_reason && note(i.closed_reason),
                  i.evidence?.value != null &&
                    note(
                      t('Значение · ', 'Value · ') +
                        Number(i.evidence.value).toFixed(1) +
                        t('  ·  Порог · ', '  ·  Threshold · ') +
                        (i.evidence?.threshold ?? '—'),
                    ),
                  i.status === 'open' &&
                    group.can_manage &&
                    (action?.id === i.id
                      ? row(
                          h('input', {
                            className: 'axo-input',
                            placeholder: t('Причина решения', 'Reason'),
                            maxLength: 500,
                            value: why,
                            onChange: (e) => reason(e.target.value),
                          }),
                          btn(t('Отменить', 'Cancel'), () => pick(null)),
                          btn(
                            t('Подтвердить · ', 'Confirm · ') + decisions[action.status],
                            () => write('close', { reason: why.trim(), status: action.status }),
                            !why.trim(),
                            'primary',
                          ),
                        )
                      : row(
                          ...['resolved', 'false_positive'].map((k) =>
                            btn(decisions[k], () => pick({ id: i.id, status: k })),
                          ),
                        )),
                ),
          ),
        );
      }),
    );
  }
  return h(
    'div',
    { className: 'max-w-[1400px] mx-auto lg:px-6 lg:py-6 sc-stack' },
    h(
      'style',
      null,
      `.sc-stack,.sc-host{display:flex;flex-direction:column;gap:16px;min-width:0;overflow-wrap:anywhere}.sc-host{border-top:1px solid var(--axo-border);padding-top:18px;gap:12px}.sc-row,.sc-between{display:flex;flex-wrap:wrap;align-items:center;gap:10px}.sc-between{justify-content:space-between}.sc-note{font-size:13px;line-height:1.55;color:var(--axo-text-muted)}.sc-alert{color:var(--axo-status-warn);font-size:14px}.sc-stats,.sc-details{display:grid;grid-template-columns:repeat(auto-fit,minmax(min(185px,100%),1fr));gap:16px}.sc-details{margin-top:12px}@media(max-width:600px){.sc-stats{grid-template-columns:1fr 1fr}.sc-stack .sc-row{gap:7px}.sc-stats .sc-note{font-size:12px}}.sc-stat{display:grid;align-content:start;gap:4px}.sc-stack .axo-input{max-width:100%;width:260px}`,
    ),
    head,
    metrics,
    h(
      'div',
      { style: { maxWidth: '100%', overflowX: 'auto' } },
      h(Tabs, { items: menu, value: current, onChange: change }),
    ),
    message && h('div', { role: 'status' }, message),
    current === 'readiness'
      ? h(Readiness, {
          key: project,
          React,
          api,
          manage: can_check,
          project,
          ui: { h, t, row, stack, btn, note, badge, time, card },
        })
      : current === 'policy'
        ? config()
        : current === 'infra'
          ? infra()
          : current === 'nodes' || current === 'egress'
            ? hosts()
            : events(),
  );
}
function migrate(root, dest) {
  const active = '_next/static/chunks/app/new/abuse/page-55582d74c427b5ae.js';
  const modern = require('node:fs').existsSync(require('node:path').join(root, active));
  prepareExport(root, dest, {
    required: 'new/abuse.html',
    removed: [],
    inputs: modern
      ? { center: [active, '55582d74c427b5aebd29efc451b2d1ba39d5dcb5457778cd15329c9be1b9d752'] }
      : {
          layout: [
            '_next/static/chunks/app/new/layout-826ccb104b264250.js',
            '826ccb104b2642509ecd79d99481956fbb7acbf5ae096e794ab42a53ee30c646',
          ],
          center: [
            '_next/static/chunks/app/new/abuse/page-386f0d999461c486.js',
            '386f0d999461c4868302ba4d54dd94e35e06b457a021b99124e0fadc95d64193',
          ],
        },
    transform: (name, s) => {
      if (name === 'layout') {
        // Keep the original menu and the independent review-only entry point.
        const permission = "'icon':_0x153840['A'],'perm':_0x3fca4e(0x4c2)";
        if (s.split(permission).length !== 2) throw Error('Missing security navigation permission');
        const allow =
          "(_0x10b883('abuse.manage')||(_0x10b883('nodes.view')&&(_0x10b883('security.view')||_0x10b883('security.manage'))))";
        s = s.replace(permission, "'icon':_0x153840['A'],'perm':" + allow + "?null:'abuse.view'");
        new vm.Script(s);
        return s;
      }
      const i = s.indexOf(modern ? '0xe849:(module,exports,require)=>' : '0xe849:(_0x2ea191,_0x1e6a0b,_0x93568a)=>{'),
        j = s.indexOf('},0xfd88:', i);
      if (i < 0 || j < i) throw Error('Missing security module');
      const body = `0xe849:(module,exports,require)=>{'use strict';
 require.r(exports);require.d(exports,{default:()=>Page});
 const React=require(0x2f53),api=require(0x92f5).FH,
 {zY:Header,tU:Tabs}=require(0x107aa),Badge=require(0x6ec0).E,Button=require(0x419f).$,
 {Zp:Card,aR:Title}=require(0xcd4d);
 ${currentRuntime}
 ${Readiness}
 ${SecurityCenter}
 function Page(){return React.createElement(SecurityCenter,{React,api,Header,Tabs,Badge,Button,Card,Title})}
 `;
      s = s.slice(0, i) + body + s.slice(j);
      new vm.Script(s);
      return s;
    },
    forbidden: /(?!)/,
  });
}
if (require.main === module) migrate(...process.argv.slice(2));
module.exports = { migrate, currentRuntime };
