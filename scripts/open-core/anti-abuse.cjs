#!/usr/bin/env node
'use strict';
const vm = require('node:vm');
const { prepareExport } = require('./static-export.cjs');

// The two pages must edit the same revision. Keep a single form and link
// from Security rather than submitting the legacy policy over the new one.
function AbuseForm({ initial, React, api, Card, Title, Button, Toggle, Interval, Input, Field }) {
  const h = React.createElement,
    ru = (document.documentElement.lang || navigator.language).toLowerCase().startsWith('ru'),
    t = (r, e) => (ru ? r : e);
  const endpoint = '/api/v1/abuse/policy';
  const [base, setBase] = React.useState(initial),
    [draft, setDraft] = React.useState(initial.monitor),
    [runtime, setRuntime] = React.useState(null),
    [busy, setBusy] = React.useState(false),
    [feedback, setFeedback] = React.useState(''),
    [tick, refresh] = React.useReducer((x) => x + 1, 0);
  const edited = React.useRef(false);
  const load = (p) => {
    setBase(p);
    setDraft(p.monitor);
    edited.current = false;
    setFeedback('');
  };
  React.useEffect(() => {
    let live = true;
    api
      .get(endpoint)
      .then((p) => {
        if (live && !edited.current) load(p);
      })
      .catch(() => {
        if (live && !edited.current) setFeedback('failed');
      });
    return () => {
      live = false;
    };
  }, []);
  React.useEffect(() => {
    let seq = 0;
    async function check() {
      const id = ++seq;
      try {
        const info = await api.get('/api/v1/abuse/runtime');
        if (id === seq) setRuntime(info);
      } catch {
        if (id === seq) setRuntime(false);
      }
    }
    check();
    const timer = setInterval(check, 30000);
    return () => {
      ++seq;
      clearInterval(timer);
    };
  }, [tick]);
  const readonly = !base.can_manage,
    locked = busy || readonly,
    stale = ['conflict', 'failed'].includes(feedback);
  const dirty = JSON.stringify(draft) !== JSON.stringify(base.monitor);
  const change = (v) => {
    if (!locked && !stale) {
      edited.current = true;
      setDraft(v);
      setFeedback('');
    }
  };
  async function save() {
    if (locked || !dirty || stale) return;
    setBusy(true);
    setFeedback('');
    try {
      const p = await api.patch(endpoint, { revision: base.revision, monitor: draft });
      load(p);
      setFeedback('saved');
      refresh();
    } catch (e) {
      setFeedback(
        e.status === 409 || e.statusCode === 409 || /policy changed|409/.test(String(e.message))
          ? 'conflict'
          : 'error',
      );
    } finally {
      setBusy(false);
    }
  }
  async function reload() {
    setBusy(true);
    try {
      load(await api.get(endpoint));
      refresh();
    } catch {
      setFeedback('failed');
    } finally {
      setBusy(false);
    }
  }
  const note = (...children) => h('div', { className: 'aa-note' }, ...children);
  const card = (title, description, ...content) =>
    h(
      Card,
      { padding: 'md' },
      h(Title, { title, description }),
      h('div', { className: 'aa-stack' }, ...content),
    );
  const toggle = (key, label, hint) =>
    h(Toggle, {
      label,
      hint,
      checked: draft[key],
      disabled: locked || stale,
      onChange: (v) => change({ ...draft, [key]: v }),
    });
  const choice = (key, label, hint, options, unit) =>
    h(Interval, {
      label,
      hint,
      value: draft[key],
      onChange: (v) => change({ ...draft, [key]: Number(v) }),
      options: options.map((value) => ({ value, label: value + unit })),
    });
  const field = (key, label, min, max) =>
    h(
      Field,
      { label },
      h(Input, {
        type: 'number',
        'aria-label': label,
        min,
        max,
        required: true,
        step: 1,
        value: draft[key],
        onChange: (e) => change({ ...draft, [key]: e.target.value === '' ? '' : Number(e.target.value) }),
      }),
    );
  const nodes = runtime?.nodes || [],
    ready = runtime && runtime.revision === base.revision;
  const fresh =
    ready &&
    Date.parse(runtime.now) - Date.parse(runtime.at) < (base.monitor.detector_interval_sec + 60) * 1000;
  const time = ready ? new Date(runtime.at).toLocaleTimeString(ru ? 'ru-RU' : 'en-GB') : '';
  const summary = !base.monitor.enabled
    ? t('На паузе', 'Paused')
    : runtime === false
      ? t('Ошибка чтения отчёта', 'Could not read report')
      : !ready
        ? t('Ожидаем первую проверку', 'Waiting for first check')
        : !fresh
          ? t('Отчёт устарел', 'Report is stale') + ' · ' + time
          : t('Проверено в ', 'Checked at ') + time;
  const detail = (n) => {
    const c = n.counts,
      ns = {
        off: t('Отключено', 'Off'),
        unsupported: t('Нет доступа к conntrack', 'Conntrack unavailable'),
        failed: t('Ошибка агента', 'Agent error'),
        incomplete: t('Неполный ответ', 'Incomplete result'),
        waiting: t('Ожидаем замер', 'Pending'),
        offline: t('Нет связи', 'Offline'),
        paused: t('На паузе', 'Paused'),
      };
    if (n.paused) return ns.paused;
    if (!n.online) return ns.offline;
    if (!c) return ns[n.snapshot] || '—';
    if (n.snapshot === 'udp_only') return t('Только UDP', 'UDP only') + ' · ' + c.udp_dest_fanout;
    return (
      t('Соединений ', 'Connections ') +
      c.tcp_udp_count +
      ' · UDP ' +
      c.udp_dest_fanout +
      ' · SMTP ' +
      c.smtp_count +
      t(' · портов ', ' · ports ') +
      c.unique_ports
    );
  };
  const invalid = draft.peak_mbps <= draft.sustained_mbps;
  const message = {
    conflict: t(
      'Другой оператор изменил политику. Загрузите новую версию.',
      'Settings changed. Reload the policy.',
    ),
    failed: t('Не удалось загрузить политику.', 'Could not load policy.'),
    error: t(
      'Не удалось сохранить. Проверьте значения и повторите.',
      'Save failed. Check the values and retry.',
    ),
    saved: t('Настройки сохранены', 'Settings saved'),
  }[feedback];
  return h(
    'form',
    {
      className: 'aa-form',
      onSubmit: (e) => {
        e.preventDefault();
        if (!invalid) save();
      },
    },
    h(
      'style',
      null,
      `.aa-form,.aa-form .aa-stack,.aa-form fieldset{display:grid;grid-template-columns:minmax(0,1fr);gap:16px;min-width:0}.aa-form{container-type:inline-size}.aa-form fieldset{border:0;padding:0;margin:0}.aa-form .aa-stack{margin-top:16px}.aa-form .aa-note{color:var(--axo-text-muted);font-size:13px;line-height:1.55;overflow-wrap:anywhere}.aa-form .aa-line,.aa-form .aa-actions{display:flex;align-items:center;gap:8px;flex-wrap:wrap}.aa-form .aa-line{justify-content:space-between;font-size:14px}.aa-form .aa-fields{display:grid;grid-template-columns:repeat(2,minmax(0,1fr));gap:16px}.aa-form .aa-nodes{display:grid;gap:10px;padding:14px 16px;border-radius:14px;background:var(--axo-surface-2)}.aa-form .axo-scroll-x-hidden{flex-wrap:wrap;overflow:visible}@container(max-width:680px){.aa-form .aa-fields{grid-template-columns:minmax(0,1fr)}.aa-form .aa-stack>div{flex-wrap:wrap}.aa-form .aa-actions{width:100%}.aa-form .aa-actions>button{flex:1 1 124px;padding-inline:8px}}`,
    ),
    card(
      t('Наблюдение за нодами', 'Node monitoring'),
      t(
        'Пороги общие для панели. Отчёт показывает управляемые ноды текущего проекта.',
        'Thresholds apply globally. This report covers managed nodes in this project.',
      ),
      h(
        'div',
        { className: 'aa-line', role: 'status' },
        h('strong', null, summary),
        fresh &&
          base.monitor.enabled &&
          note(
            t('Скорость ', 'Rates ') +
              nodes.filter((n) => n.rates).length +
              '/' +
              nodes.length +
              (base.monitor.connections_enabled
                ? t(' · соединения ', ' · connections ') +
                  nodes.filter((n) => n.snapshot === 'ok').length +
                  '/' +
                  nodes.length +
                  t(' · только UDP ', ' · UDP only ') +
                  nodes.filter((n) => n.snapshot === 'udp_only').length
                : ''),
          ),
      ),
      fresh &&
        base.monitor.enabled &&
        (nodes.length
          ? h(
              'div',
              { className: 'aa-nodes' },
              ...nodes.map((n) =>
                h(
                  'div',
                  { key: n.id, className: 'aa-line' },
                  h('strong', null, n.name),
                  note(
                    n.window
                      ? n.mean_mbps.toFixed(1) + t(' Мбит/с за 5 мин', ' Mbps over 5 min')
                      : n.rates
                        ? t('Собираем замеры', 'Sampling')
                        : t('Нет свежих метрик', 'No fresh metrics'),
                  ),
                  note(detail(n)),
                ),
              ),
            )
          : note(t('Нет управляемых нод', 'No managed nodes'))),
      h(
        'div',
        { className: 'aa-line' },
        note(
          t(
            'Инциденты разбирает оператор. Скорость и доступ клиентов не меняются.',
            'Operator review only. Client access and rates are unchanged.',
          ),
        ),
        base.can_review &&
          h(
            Button,
            { type: 'button', variant: 'outline', onClick: () => location.assign('/new/abuse') },
            t('Открыть инциденты', 'Open incidents'),
          ),
      ),
    ),
    h(
      'fieldset',
      { disabled: locked || stale },
      card(
        t('Проверки и оповещения', 'Checks and alerts'),
        t(
          'Core проверяет нагрузку. Watch отправляет одно сообщение при открытии инцидента.',
          'Core evaluates traffic. Watch notifies you once for each new case.',
        ),
        toggle(
          'enabled',
          t('Включить Anti-abuse', 'Enable Anti-abuse'),
          t(
            'Одна карточка на ноду и причину. После закрытия повтор возможен через час.',
            'One open case per node and reason. One hour cooldown after closing.',
          ),
        ),
        choice(
          'detector_interval_sec',
          t('Интервал проверки', 'Check interval'),
          t(
            'Для соединений используется последний полный снимок агента.',
            'Uses the most recent complete snapshot from the agent.',
          ),
          [60, 120, 300],
          t(' сек.', ' sec'),
        ),
        toggle(
          'telegram_alerts_enabled',
          'Telegram',
          runtime?.telegram_ready
            ? t(
                'Бот Watch настроен. Учитываются отключения уведомлений на нодах.',
                'Watch bot configured. Node mutes apply.',
              )
            : t(
                'Нет подтверждения от Watch. Проверьте расписание и канал Telegram в Health.',
                'Check Watch and the Telegram channel in Health.',
              ),
        ),
        choice(
          'evidence_retention_days',
          t('Хранить данные инцидента', 'Case evidence'),
          t(
            'После закрытия отсчёт идёт до удаления показаний. Журнал и решение сохраняются.',
            'Measurements expire after closing. Decisions and audit history are kept.',
          ),
          [7, 14, 30, 60, 90],
          t(' дн.', ' days'),
        ),
      ),
      card(
        t('Скорость ноды', 'Node throughput'),
        t(
          'Берём большее из двух направлений. Для пика нужны два замера подряд.',
          'The higher of RX and TX is used. A peak needs two consecutive samples.',
        ),
        h(
          'div',
          { className: 'aa-fields' },
          field('peak_mbps', t('Пик, Мбит/с', 'Peak, Mbps'), 2, 100000),
          field('sustained_mbps', t('Средняя за 5 минут, Мбит/с', '5-minute average, Mbps'), 1, 99999),
        ),
        invalid &&
          h(
            'span',
            { role: 'alert' },
            t('Пик должен быть выше средней скорости.', 'Peak must exceed the sustained rate.'),
          ),
      ),
      card(
        t('Сетевые соединения', 'Connections'),
        t(
          'Агент передаёт только счётчики conntrack. IP-адреса, сайты и имена клиентов в отчёт не попадают.',
          'Only aggregate conntrack counters. No IPs, websites or user names.',
        ),
        toggle(
          'connections_enabled',
          t('Проверять соединения', 'Check connections'),
          t(
            'Старые агенты могут вернуть только UDP. На нодах без conntrack остаётся проверка скорости.',
            'Older agents may only report UDP. Without conntrack only rates are monitored.',
          ),
        ),
        draft.connections_enabled &&
          h(
            'div',
            { className: 'aa-fields' },
            field('connection_count', t('Соединения TCP и UDP', 'TCP and UDP connections'), 100, 10000000),
            field('unique_ports', t('Разные порты назначения', 'Distinct destination ports'), 10, 65535),
            field('udp_dest_fanout', t('Пары адреса и порта UDP', 'UDP destination pairs'), 10, 1000000),
            field('smtp_count', t('Соединения SMTP', 'SMTP connections'), 1, 100000),
          ),
        draft.connections_enabled &&
          note(
            t(
              'SMTP учитывает TCP-порты 25, 465, 587 и 2525. Превышение порога требует проверки и само по себе не доказывает нарушение.',
              'SMTP counts TCP ports 25, 465, 587 and 2525. A threshold crossing alone does not establish abuse.',
            ),
          ),
      ),
    ),
    h(
      'div',
      { className: 'aa-line' },
      h(
        'div',
        { role: feedback && feedback !== 'saved' ? 'alert' : 'status', className: 'aa-note' },
        message ||
          (readonly
            ? t('Только просмотр', 'Read only')
            : dirty
              ? t('Есть несохранённые изменения', 'Unsaved changes')
              : ''),
      ),
      !readonly &&
        h(
          'div',
          { className: 'aa-actions' },
          h(
            Button,
            {
              type: 'button',
              variant: 'outline',
              disabled: locked || stale,
              onClick: () => change(base.recommended),
            },
            t('Рекомендуемые', 'Recommended'),
          ),
          h(
            Button,
            {
              type: 'button',
              variant: 'outline',
              disabled: locked || (!stale && !dirty),
              onClick: stale ? reload : () => load(base),
            },
            stale ? t('Загрузить заново', 'Reload') : t('Отменить', 'Discard'),
          ),
          h(
            Button,
            { type: 'submit', loading: busy, disabled: locked || stale || !dirty || invalid },
            t('Сохранить', 'Save'),
          ),
        ),
    ),
  );
}

function PolicyLink({ policy, React, Card, Title, Button }) {
  const ru = (document.documentElement.lang || navigator.language).toLowerCase().startsWith('ru'),
    t = (r, e) => (ru ? r : e),
    h = React.createElement,
    p = policy?.monitor;
  return h(
    Card,
    { padding: 'md' },
    h(Title, {
      title: t('Политика Anti-abuse', 'Anti-abuse policy'),
      description: !p
        ? t('Политика недоступна', 'Policy unavailable')
        : p.enabled
          ? t('Наблюдение каждые ', 'Monitoring every ') +
            p.detector_interval_sec +
            t(' сек. Без автоблокировок.', ' sec. No automatic blocking.')
          : t('Наблюдение на паузе', 'Monitoring paused'),
    }),
    h(
      'div',
      { style: { marginTop: 16 } },
      h(
        Button,
        { variant: 'outline', onClick: () => location.assign('/new/settings?tab=antiabuse') },
        t('Открыть настройки Anti-abuse', 'Open Anti-abuse settings'),
      ),
    ),
  );
}

function Review({
  React,
  Card,
  Title,
  Button,
  api,
  loading,
  error,
  signals,
  incidents,
  onOpen,
  onRetry,
  refresh,
  manage,
}) {
  const ru = (document.documentElement.lang || navigator.language).toLowerCase().startsWith('ru'),
    t = (r, e) => (ru ? r : e),
    h = React.createElement;
  const [action, choose] = React.useState(null),
    [why, reason] = React.useState(''),
    [busy, lock] = React.useState(false),
    [failure, fail] = React.useState(false);
  const items = signals || incidents || [],
    date = (v) => new Date(v).toLocaleString(ru ? 'ru-RU' : 'en-GB');
  const labels = {
    bandwidth_spike: t('Пик скорости', 'Peak rate'),
    bandwidth_sustained: t('Средняя скорость', 'Sustained rate'),
    udp_fanout: t('Назначения UDP', 'UDP destinations'),
    connection_count: t('Число соединений', 'Connections'),
    destination_ports: t('Порты назначения', 'Destination ports'),
    smtp_count: 'SMTP',
  };
  const resolution = {
    resolved: t('Решён', 'Resolved'),
    false_positive: t('Ложное срабатывание', 'False positive'),
    open: t('Открыт', 'Open'),
  };
  const select = (v) => {
    choose(v);
    reason('');
    fail(false);
  };
  async function commit() {
    if (!action || !why.trim() || busy) return;
    lock(true);
    fail(false);
    try {
      await api.post('/api/v1/abuse/incidents/' + encodeURIComponent(action.id) + '/close', {
        status: action.status,
        reason: why.trim(),
      });
      select(null);
      refresh();
    } catch {
      fail(true);
    } finally {
      lock(false);
    }
  }
  const wrap = (...children) =>
    h(
      'div',
      { style: { display: 'flex', gap: 10, alignItems: 'center', flexWrap: 'wrap', marginTop: 12 } },
      ...children,
    );
  const btn = (label, onClick, disabled = false, variant = 'outline') =>
    h(Button, { size: 'sm', variant, disabled: busy || disabled, onClick }, label);
  if (error || loading || !items.length)
    return h(
      Card,
      { padding: 'md' },
      error
        ? t('Не удалось получить данные', 'Could not load data')
        : loading
          ? t('Загрузка…', 'Loading…')
          : signals
            ? t('Сигналов нет', 'No signals')
            : t('Нет инцидентов по выбранным условиям', 'No matching cases'),
      error && onRetry && btn(t('Обновить', 'Refresh'), onRetry),
    );
  return h(
    'div',
    { style: { display: 'grid', gap: 12 } },
    ...items.map((i) => {
      const current = i.detected_by === 'axottle-abuse' || i.source === 'axottle-abuse',
        active = action?.id === i.id;
      if (signals)
        return h(
          Card,
          { key: i.id, padding: 'md' },
          h(Title, {
            title: labels[i.signal_type] || i.signal_type,
            description: [i.node_name || i.node_id, i.user_username, date(i.detected_at)]
              .filter(Boolean)
              .join(' · '),
          }),
          current
            ? wrap(
                t('Значение ', 'Value ') + Number(i.metric.value).toFixed(1),
                t('Порог ', 'Threshold ') + i.threshold.threshold,
              )
            : wrap(btn(t('Подробнее', 'Details'), () => onOpen(i.id))),
        );
      return h(
        Card,
        { key: i.id, padding: 'md' },
        h(Title, {
          title: i.title,
          description: [
            resolution[i.status] || i.status,
            i.node_name || i.node_id,
            i.user_username,
            date(i.opened_at),
          ]
            .filter(Boolean)
            .join(' · '),
        }),
        i.summary && h('p', { style: { fontSize: 14, marginTop: 10, overflowWrap: 'anywhere' } }, i.summary),
        i.closed_reason && wrap(t('Решение оператора · ', 'Decision · ') + i.closed_reason),
        !current && wrap(btn(t('Подробнее', 'Details'), () => onOpen(i.id))),
        current &&
          manage &&
          i.status === 'open' &&
          (active
            ? wrap(
                h('input', {
                  className: 'axo-input',
                  style: { maxWidth: '100%', flex: '1 1 240px' },
                  maxLength: 500,
                  placeholder: t('Причина решения', 'Reason'),
                  value: why,
                  onChange: (e) => reason(e.target.value),
                }),
                btn(t('Отменить', 'Cancel'), () => select(null)),
                btn(
                  t('Подтвердить · ', 'Confirm · ') + resolution[action.status],
                  commit,
                  !why.trim(),
                  'primary',
                ),
                failure &&
                  h(
                    'span',
                    { role: 'alert' },
                    t('Не удалось закрыть. Обновите список.', 'Close failed. Refresh the list.'),
                  ),
              )
            : wrap(
                ...['resolved', 'false_positive'].map((status) =>
                  btn(resolution[status], () => select({ id: i.id, status })),
                ),
              )),
      );
    }),
  );
}

function migrate(root, dest) {
  prepareExport(root, dest, {
    required: 'new/settings.html',
    removed: [],
    inputs: {
      settings: [
        '_next/static/chunks/app/new/settings/page-58e81b39ad057098.js',
        '58e81b39ad0570983de0297eb592c96f4c3c621804385c9a41eedb0731688349',
      ],
      center: [
        '_next/static/chunks/app/new/abuse/page-8efa07da291b6962.js',
        'c98e4251794f18bfad78c67f0c00b7087265145648d7680d6f72af9fb7d2d0db',
      ],
    },
    transform: (name, s) => {
      function replace(start, stop, code) {
        const i = s.indexOf('function ' + start + '('),
          j = s.indexOf('function ' + stop + '(', i);
        if (i < 0 || j < i) throw Error('Missing ' + name + ' form');
        s = s.slice(0, i) + code + '\n' + s.slice(j);
      }
      if (name === 'settings') {
        replace(
          '_0x1708b7',
          'HealthForm',
          AbuseForm.toString() +
            `\nfunction _0x1708b7(props){return _0x28b472.createElement(AbuseForm,{...props,React:_0x28b472,api:_0x195563.FH,Card:_0x921ce2.Zp,Title:_0x921ce2.aR,Button:_0x4a88d3.$,Toggle:_0x4384ed.dO,Interval:_0x72e1e7,Input:_0x95bfcd.pd,Field:_0x95bfcd.zB})}`,
        );
      } else {
        const deps =
          'React:_0x4581eb,api:_0x540068.FH,Card:_0x3a9768.Zp,Title:_0x3a9768.aR,Button:_0x3ecee5.$';
        replace(
          '_0x3cb4d8',
          '_0x4463d7',
          Review.toString() +
            `\nfunction _0x3cb4d8(props){return _0x4581eb.createElement(Review,{...props,${deps}})}`,
        );
        replace(
          '_0x3ec8d6',
          '_0x577981',
          `function _0x3ec8d6(props){return _0x4581eb.createElement(Review,{...props,${deps}})}`,
        );
        const marker = "'incidents':_0x4bed6f";
        if (!s.includes(marker)) throw Error('Missing incidents');
        s = s.replace(marker, marker + ',manage:!!_0x171966.data?.can_manage,refresh:_0x25b4c3');
        replace(
          '_0x475d10',
          '_0x308814',
          PolicyLink.toString() +
            `\nfunction _0x475d10(props){return _0x4581eb.createElement(PolicyLink,{...props,React:_0x4581eb,Card:_0x3a9768.Zp,Title:_0x3a9768.aR,Button:_0x3ecee5.$})}`,
        );
      }
      new vm.Script(s);
      return s;
    },
    forbidden: /(?!)/,
  });
}
if (require.main === module) migrate(...process.argv.slice(2));
module.exports = { migrate, AbuseForm };
