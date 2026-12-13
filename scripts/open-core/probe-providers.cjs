#!/usr/bin/env node
'use strict';
const vm = require('node:vm');
const { prepareExport } = require('./static-export.cjs');

function parseSelection(rows) {
  const targets = [];
  for (const { node, ports } of rows) {
    const list = ports.split(',').map((p) => p.trim());
    if (
      list.length > 8 ||
      list.some((p) => !/^[1-9]\d{0,4}$/.test(p) || +p > 65535) ||
      new Set(list).size !== list.length
    )
      return null;
    for (const port of list) targets.push({ node_id: node.id, address: node.address, port: Number(port) });
  }
  return targets;
}

function ProbeSettings(props) {
  const { React, Button, api } = props,
    h = React.createElement;
  const ru = (document.documentElement.lang || navigator.language).toLowerCase().startsWith('ru'),
    t = (r, e) => (ru ? r : e);
  const endpoint = '/api/v1/health/external-providers';
  const [view, setView] = React.useState(null),
    [failed, error] = React.useState(false),
    [active, select] = React.useState('latencylab');
  const order = React.useRef(0);
  const accept = (v) => {
    order.current++;
    setView(v);
    error(false);
  };
  async function refresh() {
    const req = ++order.current;
    try {
      const v = await api.get(endpoint);
      if (!v.probes) throw Error();
      if (req === order.current) accept(v);
    } catch {
      if (req === order.current) error(true);
    }
  }
  React.useEffect(() => {
    refresh();
    const id = setInterval(refresh, 20000);
    return () => {
      clearInterval(id);
      order.current++;
    };
  }, []);
  const kinds = ['latencylab', 'iwtsy'];
  const names = { latencylab: 'LatencyLab', iwtsy: 'IWTSY' };
  return h(
    'div',
    { className: 'pr-form' },
    h(
      'style',
      null,
      `.pr-form,.pr-form .pr-stack{display:grid;grid-template-columns:minmax(0,1fr);gap:16px;min-width:0}.pr-form{container-type:inline-size;font-size:14px}.pr-form .pr-line{display:flex;flex-wrap:wrap;align-items:center;justify-content:space-between;gap:10px}.pr-form .pr-help{color:var(--axo-text-muted);font-size:13px;line-height:1.55;overflow-wrap:anywhere}.pr-form .pr-list{display:grid;grid-template-columns:minmax(0,1fr);max-height:350px;overflow:auto;overscroll-behavior:contain}.pr-form .pr-item{padding:12px 4px;display:grid;grid-template-columns:minmax(0,1fr) minmax(130px,32%);gap:12px;align-items:center;overflow-wrap:anywhere}.pr-form .pr-item+.pr-item{border-top:1px solid var(--axo-border)}.pr-form .pr-fields{display:grid;grid-template-columns:repeat(auto-fit,minmax(min(215px,100%),1fr));gap:16px}.pr-form fieldset{margin:0;padding:0;min-width:0;border:0}.pr-form .pr-tip{background:var(--axo-surface-2);border-radius:14px;padding:12px 16px}.pr-form .pr-group{display:flex;gap:8px;align-items:center;flex-wrap:wrap}.pr-form .pr-group>button{flex:1 0 auto}.pr-form a{color:var(--axo-accent);text-decoration:underline}.pr-form .pr-stack>div{min-width:0;overflow-wrap:anywhere}.pr-form summary{cursor:pointer}@container(max-width:600px){.pr-form .pr-item,.pr-form .pr-fields{grid-template-columns:minmax(0,1fr)}.pr-form .pr-stack>div{flex-wrap:wrap}.pr-form .pr-group{width:100%}.pr-form .pr-group>button{flex:1 1 124px;padding-inline:8px}}`,
    ),
    failed &&
      h(
        'div',
        { className: 'pr-line', role: 'alert' },
        t(
          'Не удалось получить настройки. Проверьте доступ к нодам и настройкам.',
          'Could not load settings. Check node and settings access.',
        ),
        h(Button, { variant: 'outline', onClick: refresh }, t('Повторить', 'Retry')),
      ),
    !view && !failed && t('Загрузка…', 'Loading…'),
    view &&
      h(
        'div',
        { className: 'pr-line' },
        h(
          'div',
          { className: 'pr-group' },
          ...kinds.map((k) =>
            h(
              Button,
              {
                key: k,
                variant: active === k ? 'primary' : 'outline',
                onClick: () => select(k),
                'aria-pressed': k === active,
              },
              names[k],
            ),
          ),
        ),
        h(
          'span',
          { className: 'pr-help' },
          !view.scheduler
            ? t('Планировщик Health выключен', 'Health scheduler disabled')
            : view.telegram
              ? t('Telegram подключён', 'Telegram connected')
              : t(
                  'Telegram недоступен · проверьте Health и Watch',
                  'Telegram unavailable · check Health and Watch',
                ),
        ),
      ),
    view &&
      kinds.map((kind) =>
        h(
          'div',
          { hidden: active !== kind, key: view.project + '/' + kind },
          h(ProbeEditor, { ...props, kind, view, accept, endpoint, t, failed }),
        ),
      ),
  );
}

function ProbeEditor({
  React,
  Button,
  Toggle,
  Input,
  Field,
  Card,
  Title,
  api,
  kind,
  view,
  accept,
  endpoint,
  t,
  failed,
}) {
  const h = React.createElement,
    lab = kind === 'latencylab',
    item = view.probes[kind],
    state = item.state;
  function initial() {
    const rows = [];
    for (const z of state.policy.targets) {
      const existing = rows.find((x) => x.node.id === z.node_id);
      if (existing) {
        existing.ports += ', ' + z.port;
        continue;
      }
      const node = view.nodes.find((n) => n.id === z.node_id && n.address === z.address) || {
        id: z.node_id,
        name: t('Адрес изменился', 'Address changed'),
        address: z.address,
      };
      rows.push({ node, ports: String(z.port) });
    }
    return { revision: state.revision, rows, policy: state.policy, key: '', clear: false };
  }
  const [edit, setEdit] = React.useState(null),
    [busy, lock] = React.useState(false),
    [msg, feedback] = React.useState(''),
    [query, search] = React.useState('');
  const draft = edit || initial(),
    p = draft.policy;
  const conflict = edit && edit.revision !== state.revision,
    locked = busy || !view.can_manage || conflict;
  const update = (x) => {
    if (!locked) {
      feedback('');
      setEdit({ ...draft, ...x });
    }
  };
  const change = (x) => update({ policy: { ...p, ...x } });
  const targets = parseSelection(draft.rows);
  const missing = draft.rows.filter(
    (x) => !view.nodes.some((n) => n.id === x.node.id && n.address === x.node.address),
  );
  const problem = missing.length
    ? t(
        'Удалите недоступные адреса и выберите узлы заново.',
        'Remove unavailable addresses and select the nodes again.',
      )
    : !targets || targets.length > 256
      ? t(
          'Укажите до 8 разных портов через запятую для каждой ноды, от 1 до 65535. Всего до 256 проверок.',
          'Use up to 8 distinct ports per node, separated by commas, from 1 to 65535. Up to 256 checks.',
        )
      : !Number.isInteger(p.interval) || p.interval < 5 || p.interval > 1440
        ? t('Интервал от 5 до 1440 минут.', 'Interval must be 5–1440 minutes.')
        : lab && (!Number.isInteger(p.daily) || p.daily < 1 || p.daily > 10000)
          ? t('Лимит от 1 до 10 000.', 'Daily limit must be 1–10,000.')
          : lab && draft.key && !/^ll_[A-Za-z0-9_.~-]{8,500}$/.test(draft.key)
            ? t('Проверьте формат ключа ll_…', 'Check the ll_… key format')
            : !p.enabled
              ? ''
              : !targets.length
                ? t('Выберите сервер и порт.', 'Select a server and port.')
                : lab && !draft.key && (!item.key_set || draft.clear)
                  ? t('Добавьте ключ LatencyLab.', 'Add a LatencyLab key.')
                  : !p.consent
                    ? t('Подтвердите передачу IP и порта.', 'Confirm sharing IP and port.')
                    : '';
  async function save() {
    if (!edit || problem || failed || locked) return;
    lock(true);
    try {
      const updated = await api.patch(endpoint, {
        project: view.project,
        kind,
        revision: draft.revision,
        policy: { ...p, targets },
        api_key: draft.key,
        remove_key: draft.clear,
      });
      accept(updated);
      setEdit(null);
      feedback('saved');
    } catch (e) {
      feedback(/409|settings changed/.test(String(e.message)) || e.status === 409 ? 'conflict' : 'error');
    } finally {
      lock(false);
    }
  }
  const note = (...parts) => h('div', { className: 'pr-help' }, ...parts);
  const warn = (x) => h('div', { role: 'alert', style: { color: 'var(--axo-status-warn)' } }, x);
  const line = (...parts) => h('div', { className: 'pr-line' }, ...parts);
  const group = (...parts) => h('div', { className: 'pr-group' }, ...parts);
  const card = (title, desc, ...parts) =>
    h(
      Card,
      { padding: 'md' },
      h('div', { className: 'pr-stack' }, h(Title, { title, description: desc }), ...parts),
    );
  const toggle = (key, label, hint) =>
    h(Toggle, { label, hint, checked: p[key], disabled: locked, onChange: (v) => change({ [key]: v }) });
  const field = (key, label, max, min = 1) =>
    h(
      Field,
      { label },
      h(Input, {
        'aria-label': label,
        type: 'number',
        min,
        max,
        step: 1,
        value: p[key],
        onChange: (e) => change({ [key]: e.target.value === '' ? '' : Number(e.target.value) }),
      }),
    );
  const link = (url, label) => h('a', { href: url, target: '_blank', rel: 'noreferrer' }, label);
  const fmt = (ts) =>
    new Date(ts * 1000).toLocaleString(undefined, {
      day: '2-digit',
      month: '2-digit',
      hour: '2-digit',
      minute: '2-digit',
    });
  const labels = {
    ok: t('Доступен', 'Available'),
    closed: t('Порт закрыт', 'Port closed'),
    partial: t('Частичный доступ', 'Partial access'),
    unreachable: t('Нет доступа', 'Unreachable'),
    cached: t('Среднее за сутки · кэш IWTSY', 'Daily average · IWTSY cache'),
    incomplete: t('Неполный ответ', 'Incomplete reply'),
    no_wl: t('Сейчас нет операторов с активным БС', 'No carriers in allowlist mode'),
    daily_limit: t('Лимит панели исчерпан', 'Daily budget exhausted'),
    account_limit: t('Квота аккаунта исчерпана', 'Account quota exhausted'),
    quota_unknown: t('Квота не подтверждена', 'Quota unavailable'),
    key_rejected: t('Проверьте ключ и его права', 'Check API key and permissions'),
    node_changed: t('Проверьте адрес ноды', 'Check node address'),
    dns_error: t('Нет публичного IPv4', 'No public IPv4'),
    paused: t('Пауза Health', 'Health paused'),
    rate_limit: t('Ограничение частоты запросов', 'Rate limited'),
    provider_denied: t('Сервис отклонил запрос', 'Service denied request'),
    provider_error: t('Сервис недоступен', 'Service unavailable'),
    operators_unavailable: t('Нет свежих данных операторов', 'Carrier data unavailable'),
    invalid_reply: t('Неизвестный ответ сервиса', 'Unexpected response'),
  };
  function result(z) {
    const k = z.node_id + ':' + z.port,
      r = state.readings[k],
      node = view.nodes.find((n) => n.id === z.node_id);
    const next = Math.max(r?.next || 0, state.blocked_until);
    const stale = r?.at && view.now > r.at + state.policy.interval * 60 + 120;
    const name = (node?.name || z.address) + ' · TCP ' + z.port;
    return h(
      'div',
      { className: 'pr-tip', key: k },
      line(
        h('strong', null, name),
        h(
          'span',
          {
            style: {
              color: stale
                ? 'var(--axo-text-muted)'
                : r?.status === 'ok'
                  ? 'var(--axo-status-ok)'
                  : r?.status
                    ? 'var(--axo-status-warn)'
                    : undefined,
            },
          },
          (labels[r?.status] || t('В очереди', 'Queued')) + (r?.total ? ' · ' + r.ok + '/' + r.total : ''),
        ),
      ),
      note(
        stale ? t('Устарело · ', 'Stale · ') : '',
        r?.at ? fmt(r.at) + ' · ' : '',
        !view.scheduler
          ? t('Пауза Health', 'Health paused')
          : next > view.now
            ? t('Далее ', 'Next ') + fmt(next)
            : t('В очереди', 'Queued'),
      ),
      r?.alert && warn(t('Подтверждённое отклонение', 'Confirmed incident')),
      !!r?.sites?.length &&
        h(
          'details',
          null,
          h(
            'summary',
            { className: 'pr-help' },
            lab ? t('Операторы', 'Carriers') : t('Регионы и сети', 'Regions and networks'),
          ),
          ...r.sites.map((s, i) =>
            h(
              'div',
              { key: i, className: 'pr-help' },
              s.name + ' · ' + (s.ok ? t('Доступен', 'Available') : t('Нет доступа', 'Failed')),
            ),
          ),
        ),
    );
  }
  const budget = targets && p.interval > 0 ? Math.ceil(1440 / p.interval) * targets.length : 0;
  const filtered = view.nodes.filter((n) =>
    (n.name + ' ' + n.address).toLowerCase().includes(query.trim().toLowerCase()),
  );
  const help = lab
    ? t(
        'TCP через мобильных операторов с активными белыми списками. Без таких операторов квота не расходуется.',
        'TCP through mobile carriers in allowlist mode. No scan when none qualify.',
      )
    : t(
        'Доступность из регионов России. На порту 22 проверяется приветствие SSH, на остальных — соединение TCP.',
        'Reachability from networks in Russia. SSH banner on port 22, TCP connection on other ports.',
      );
  return h(
    'div',
    { className: 'pr-stack' },
    h(
      'fieldset',
      { disabled: locked, className: 'pr-stack' },
      card(
        lab
          ? 'LatencyLab · ' + t('Белые списки', 'Allowlists')
          : 'IWTSY · ' + t('Доступность портов', 'Port availability'),
        help,
        toggle(
          'enabled',
          t('Проверять по расписанию', 'Run on schedule'),
          t('Первая проверка после включения и сохранения.', 'First check after enabling and saving.'),
        ),
        lab &&
          h(
            'div',
            { className: 'pr-stack' },
            h(
              Field,
              { label: t('Ключ API', 'API key') },
              h(Input, {
                'aria-label': t('Ключ API', 'API key'),
                type: 'password',
                autoComplete: 'new-password',
                spellCheck: false,
                disabled: draft.clear,
                value: draft.key,
                placeholder: item.key_set
                  ? t('Ключ сохранён · введите новый для замены', 'Saved · type to replace')
                  : 'll_…',
                onChange: (e) => update({ key: e.target.value.trim() }),
              }),
            ),
            line(
              link('https://latencylab.ru/account.html', t('Получить ключ', 'Get a key')),
              item.key_set &&
                h(
                  Button,
                  {
                    type: 'button',
                    variant: 'outline',
                    onClick: () => update({ clear: !draft.clear, key: '', policy: { ...p, enabled: false } }),
                  },
                  draft.clear ? t('Оставить ключ', 'Keep key') : t('Удалить ключ', 'Remove key'),
                ),
            ),
            draft.clear && warn(t('При сохранении ключ будет удалён.', 'The key will be deleted on save.')),
          ),
        h(
          'div',
          { className: 'pr-fields' },
          field('interval', t('Интервал, мин', 'Interval, min'), 1440, 5),
          lab && field('daily', t('Проверок на ключ в сутки', 'Checks per key per day'), 10000),
        ),
        lab
          ? h(
              'div',
              { className: 'pr-tip' },
              line(
                h('strong', null, t('Сегодня в панели · ', 'Panel today · ') + item.used + ' / ' + p.daily),
                note(t('Сброс в 00:00 UTC', 'Resets at 00:00 UTC')),
              ),
              state.account &&
                note(
                  t('Квота аккаунта на ', 'Account usage at ') +
                    fmt(state.account_at) +
                    ' · ' +
                    state.account.used +
                    ' / ' +
                    state.account.limit,
                ),
              note(
                t(
                  'Один сервер и порт расходуют одну проверку. Квота общая с ботом и консолью. При исчерпании любого лимита панель остановит проверки.',
                  'One server and port count as one check. The account quota is shared with the bot and console. Checks pause at either limit.',
                ),
              ),
              budget > p.daily &&
                warn(
                  t('По расписанию до ', 'Schedule requests up to ') +
                    budget +
                    t(
                      ' в сутки. Лимита хватит на часть проверок.',
                      ' per day. Only part of the schedule fits.',
                    ),
                ),
            )
          : note(
              t(
                'IWTSY может ограничивать частоту и возвращать среднее за сутки. Кэш не подтверждает сбой или восстановление.',
                'IWTSY can throttle requests and return cached averages. Cache does not confirm outages or recovery.',
              ),
            ),
        toggle(
          'telegram',
          t('Уведомления в Telegram', 'Telegram alerts'),
          lab
            ? t(
                'Если дважды подряд доступ есть не у всех операторов, придёт предупреждение. Когда доступ вернётся, придёт ещё одно сообщение.',
                'Two consecutive degraded or failed measurements, then recovery.',
              )
            : t(
                'Дважды подряд доступ ниже 80% или порт закрыт, затем восстановление.',
                'Two consecutive checks below 80% or closed port, then recovery.',
              ),
        ),
      ),
      card(
        t('Серверы и порты', 'Servers and ports'),
        t(
          'Укажите до 8 портов через запятую. У доменного имени проверяется один публичный IPv4.',
          'Enter up to 8 comma-separated ports. One public IPv4 is checked per hostname.',
        ),
        line(
          h('strong', null, t('Выбрано ', 'Selected ') + draft.rows.length + ' / ' + view.nodes.length),
          note(t('Проверок за цикл · ', 'Checks per cycle · ') + (targets?.length ?? '—')),
        ),
        h(Input, {
          type: 'search',
          placeholder: t('Поиск по имени или адресу', 'Search by name or address'),
          value: query,
          onChange: (e) => search(e.target.value),
        }),
        ...missing.map(({ node }) =>
          line(
            note(node.name + ' · ' + node.address),
            h(
              Button,
              {
                variant: 'outline',
                onClick: () => update({ rows: draft.rows.filter((r) => r.node.id !== node.id) }),
              },
              t('Убрать', 'Remove'),
            ),
          ),
        ),
        h(
          'div',
          { className: 'pr-list' },
          filtered.length
            ? filtered.map((n) => {
                const selected = draft.rows.find((r) => r.node.id === n.id && r.node.address === n.address);
                return h(
                  'div',
                  { className: 'pr-item', key: n.id },
                  h(Toggle, {
                    label: n.name,
                    hint: n.address + (n.imported ? ' · Remnawave' : ''),
                    checked: !!selected,
                    disabled: locked,
                    onChange: (on) =>
                      update({
                        rows: [
                          ...draft.rows.filter((r) => r.node.id !== n.id),
                          ...(on ? [{ node: n, ports: '443' }] : []),
                        ],
                      }),
                  }),
                  selected &&
                    h(Input, {
                      'aria-label': 'TCP · ' + n.name,
                      value: selected.ports,
                      maxLength: 64,
                      placeholder: '443, 2053',
                      onChange: (e) =>
                        update({
                          rows: draft.rows.map((r) => (r === selected ? { ...r, ports: e.target.value } : r)),
                        }),
                    }),
                );
              })
            : note(t('Серверы не найдены', 'No servers found')),
        ),
        toggle(
          'consent',
          t('Разрешаю передачу IP и порта', 'Allow sharing IP and port'),
          lab
            ? t(
                'Подтверждаю право проверять выбранные серверы через LatencyLab.',
                'I am authorized to check selected servers through LatencyLab.',
              )
            : t(
                'Согласен с условиями IWTSY. Адрес получат независимые участники сети. Сервис хранит полный IP 7 дней.',
                'I agree to IWTSY terms. Independent peers receive the address. IWTSY keeps the full IP for 7 days.',
              ),
        ),
        note(
          link(
            lab ? 'https://latencylab.ru/terms.html' : 'https://iwtsy.com/legal',
            t('Условия сервиса', 'Service terms'),
          ),
        ),
      ),
    ),
    !view.can_manage
      ? note(t('Только просмотр', 'Read only'))
      : line(
          h(
            'div',
            { role: 'status' },
            conflict || msg === 'conflict'
              ? warn(t('Настройки изменились. Сбросьте черновик.', 'Settings changed. Discard local edits.'))
              : msg === 'error'
                ? warn(
                    t(
                      'Не удалось сохранить. Обновите данные и повторите.',
                      'Save failed. Refresh and retry.',
                    ),
                  )
                : problem
                  ? warn(problem)
                  : msg === 'saved'
                    ? t('Сохранено', 'Saved')
                    : edit
                      ? t('Есть изменения', 'Unsaved changes')
                      : null,
          ),
          group(
            edit &&
              h(
                Button,
                {
                  variant: 'outline',
                  disabled: busy,
                  onClick: () => {
                    setEdit(null);
                    feedback('');
                  },
                },
                t('Отменить', 'Cancel'),
              ),
            h(
              Button,
              { variant: 'primary', disabled: !edit || locked || !!problem || failed, onClick: save },
              t('Сохранить', 'Save'),
            ),
          ),
        ),
    card(
      t('Результаты', 'Results'),
      t('Обновляются каждые 20 секунд.', 'Refresh every 20 seconds.'),
      !state.policy.enabled
        ? note(t('Проверки выключены', 'Checks disabled'))
        : h(
            'div',
            { className: 'pr-stack' },
            state.blocked_until > view.now &&
              warn(
                (labels[state.reason] || state.reason) +
                  ' · ' +
                  t('Пауза до ', 'Paused until ') +
                  fmt(state.blocked_until),
              ),
            ...state.policy.targets.map(result),
          ),
    ),
  );
}
function migrate(root, dest) {
  prepareExport(root, dest, {
    required: 'new/settings.html',
    removed: [],
    inputs: {
      settings: [
        '_next/static/chunks/app/new/settings/page-db8d8ebb9ec93c80.js',
        'db8d8ebb9ec93c80543a5ce72e1b39b1bcccf487b95c1694b6ff22d0dc3bd7e2',
      ],
    },
    transform(_name, s) {
      const start = s.indexOf('function _0x3d8a00('),
        end = s.indexOf('function _0xff36d6(', start);
      if (start < 0 || end <= start) throw Error('Missing external provider form');
      const code = [parseSelection, ProbeEditor, ProbeSettings].map((f) => f.toString()).join('\n');
      s =
        s.slice(0, start) +
        code +
        `
 function _0x3d8a00(){return _0x28b472.createElement(ProbeSettings,{React:_0x28b472,api:_0x195563.FH,Card:_0x921ce2.Zp,Title:_0x921ce2.aR,Button:_0x4a88d3.$,Toggle:_0x4384ed.dO,Input:_0x95bfcd.pd,Field:_0x95bfcd.zB})}` +
        s.slice(end);
      new vm.Script(s);
      return s;
    },
    forbidden: /(?!)/,
  });
}
if (require.main === module) migrate(...process.argv.slice(2));
module.exports = { migrate, parseSelection };
