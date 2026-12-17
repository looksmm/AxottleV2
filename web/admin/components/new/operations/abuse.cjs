'use strict';
const { pollVisible } = require('./poll.cjs');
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
    const stop = pollVisible(check, 30000);
    return () => {
      ++seq;
      stop();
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
        h(
          'a',
          {
            href: '/new/settings?tab=telegram',
            style: { color: 'var(--axo-accent)', textDecoration: 'underline' },
          },
          t('Настроить уведомления в Telegram ↗', 'Telegram settings ↗'),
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
              onClick: () =>
                change({ ...base.recommended, telegram_alerts_enabled: draft.telegram_alerts_enabled }),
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
module.exports = { AbuseForm };
