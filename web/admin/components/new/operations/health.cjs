'use strict';
const { pollVisible } = require('./poll.cjs');
function HealthForm({
  initial,
  React,
  api,
  Card,
  Title,
  Button,
  Toggle,
  Interval,
  StatusLabel,
  canViewNodes,
  renderActions = (content) => content,
}) {
  const h = React.createElement;
  const ru = (document.documentElement.lang || navigator.language).toLowerCase().startsWith('ru');
  const t = (r, e) => (ru ? r : e);
  const endpoint = '/api/v1/health/settings';
  const [base, setBase] = React.useState(initial),
    [draft, setDraft] = React.useState(initial);
  const [runtime, setRuntime] = React.useState(null),
    [busy, setBusy] = React.useState(false);
  const [feedback, report] = React.useState(''),
    [conflict, setConflict] = React.useState(false);
  const [tick, refresh] = React.useReducer((x) => x + 1, 0);

  const dirty = JSON.stringify(base) !== JSON.stringify(draft);
  const locked = busy || !base.can_manage;
  const update = (key, v) => {
    if (!locked) {
      revision.current++;
      setDraft((d) => ({ ...d, [key]: v }));
      report('');
    }
  };
  React.useEffect(() => {
    let current = true,
      seq = 0;
    const read = async () => {
      const id = ++seq;
      try {
        const result = await api.get(endpoint + '/runtime');
        if (current && id === seq) setRuntime(result);
      } catch {
        if (current && id === seq) setRuntime(false);
      }
    };
    const stop = pollVisible(read, 30000);
    return () => {
      current = false;
      stop();
    };
  }, [tick]);
  // Remounting a tab can reuse a previous settings snapshot from the parent.
  // Never silently replace edits with the result of a late request.
  const revision = React.useRef(0);
  React.useEffect(() => {
    let live = true;
    const id = revision.current;
    api
      .get(endpoint)
      .then((fresh) => {
        if (live && revision.current === id && !dirty) {
          setBase(fresh);
          setDraft(fresh);
        }
      })
      .catch(() => {
        if (live && revision.current === id && !dirty) report('load');
      });
    return () => {
      live = false;
    };
  }, [initial.revision]);
  const reset = async () => {
    if (!conflict && feedback !== 'load') {
      setDraft(base);
      report('');
      return;
    }
    setBusy(true);
    try {
      const latest = await api.get(endpoint);
      setBase(latest);
      setDraft(latest);
      setConflict(false);
      report('');
      refresh();
    } catch {
      report('load');
    } finally {
      setBusy(false);
    }
  };
  async function save() {
    if (locked || !dirty || conflict) return;
    setBusy(true);
    report('');
    const patch = { revision: base.revision };
    for (const k of [
      'node_reachability_interval',
      'node_service_interval',
      'unit_synthetic_interval',
      ...[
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
      ],
      'scheduler_enabled',
      'metrics_retention_days',
      'notification_channels',
    ]) {
      if (JSON.stringify(base[k]) !== JSON.stringify(draft[k])) patch[k] = draft[k];
    }
    try {
      const saved = await api.patch(endpoint, patch);
      setBase(saved);
      setDraft(saved);
      report('saved');
      refresh();
    } catch (e) {
      const changed =
        e.status === 409 || e.statusCode === 409 || /policy changed|409/.test(String(e.message));
      setConflict(changed);
      report(changed ? 'changed' : 'error');
    } finally {
      setBusy(false);
    }
  }
  const note = (...children) => h('div', { className: 'hp-note' }, ...children);
  const card = (title, desc, ...children) =>
    h(
      Card,
      { padding: 'md' },
      h(Title, { title, description: desc }),
      h('div', { className: 'hp-stack' }, ...children),
    );
  const duration = (v) =>
    v < 60 ? v + t(' сек.', ' sec') : v === 3600 ? t('1 час', '1 hour') : v / 60 + t(' мин.', ' min');
  const row = (key, label, hint, options, fmt = duration) =>
    h(Interval, {
      inline: true,
      disabled: locked,
      label,
      hint,
      value: draft[key],
      onChange: (v) => update(key, Number(v)),
      options: options.map((value) => ({ value, label: fmt(value) })),
    });
  const toggle = (key, label, hint) => {
    const main = key.endsWith('_enabled'),
      channels = draft.notification_channels,
      checked = main ? draft[key] : channels.includes(key);
    return h(Toggle, {
      inline: true,
      label,
      hint,
      checked,
      disabled: locked,
      onChange: (v) =>
        main
          ? update(key, v)
          : update(
              'notification_channels',
              v ? [...channels, key].sort() : channels.filter((c) => c !== key),
            ),
    });
  };
  const date = (val) =>
    val && Date.parse(val) > 0
      ? new Date(val).toLocaleString(ru ? 'ru-RU' : 'en-GB', {
          month: 'short',
          day: 'numeric',
          hour: '2-digit',
          minute: '2-digit',
          second: '2-digit',
        })
      : '—';
  function worker(kind, title) {
    const w = runtime?.[kind],
      s = w?.status,
      node = kind === 'watch';
    let label = t('Ожидание', 'Waiting'),
      tone = 'muted',
      details = [];
    if (runtime === false) label = t('Ошибка загрузки', 'Read failed');
    else if (runtime && !w) label = t('Нет отчёта в проекте', 'No report in project');
    else if (w) {
      if (!w.fresh && !s.running) label = t('Давно нет связи', 'Stale');
      else if (s.scheduler_enabled !== base.scheduler_enabled) label = t('Ожидает применения', 'Pending');
      else if (!s.scheduler_enabled) label = t('На паузе', 'Paused');
      else if (s.running && Date.parse(runtime.now) - Date.parse(w.at) < 240000)
        label = t('Проверяет', 'Running');
      else if (!w.fresh) label = t('Давно нет связи', 'Stale');
      else if (
        s.error ||
        s.failed ||
        (s.pending && !node) ||
        s.telegram === 'retry' ||
        s.telegram === 'missing' ||
        (node && s.ok < s.count)
      ) {
        tone = 'warn';
        label = t('Есть проблемы', 'Attention');
      } else if (!s.count) label = t('Нет объектов', 'No targets');
      else {
        label = t('Работает', 'Active');
        tone = 'ok';
      }
      if (w.fresh && s.scheduler_enabled && !s.running) {
        if (node) {
          details.push(
            t('Агенты на связи ', 'Agents online ') +
              s.ok +
              '/' +
              s.count +
              t(' · Инциденты ', ' · Incidents ') +
              s.failed,
          );
          details.push(t('Проверка связи · ', 'Connectivity · ') + date(s.at_reach));
          details.push(t('Проверка служб · ', 'Service cycle · ') + date(s.at_service));
        } else {
          details.push(
            t('Успешно ', 'Passed ') +
              s.ok +
              '/' +
              s.count +
              t(' · Ошибки ', ' · Failed ') +
              s.failed +
              t(' · Без результата ', ' · Unknown ') +
              s.pending,
          );
          details.push(t('Последний запуск · ', 'Last run · ') + date(s.at_tunnel));
        }
      }
      if (!w.fresh) details.push(t('Последний отчёт · ', 'Last report · ') + date(w.at));
    }
    return h(
      'div',
      { className: 'hp-worker' },
      h('div', { className: 'hp-row' }, h('strong', null, title), h(StatusLabel, { tone }, label)),
      ...details.map((v) => note(v)),
    );
  }
  const tg = runtime?.watch?.fresh && runtime.watch.status.telegram;
  const tgHint =
    {
      configured: t('У Watch настроен бот.', 'Watch has bot credentials.'),
      retry: t('Ошибка доставки. Watch повторит отправку.', 'Delivery failed. Watch will retry.'),
      missing: t('У Watch не настроен бот.', 'Bot credentials missing.'),
      disabled: t('Доставка выключена.', 'Delivery is off.'),
    }[tg] || t('Нет свежего отчёта Watch.', 'No fresh Watch report.');
  const message = {
    saved: t(
      'Сохранено. Службы читают настройки каждые 30 секунд.',
      'Saved. Workers read settings every 30 seconds.',
    ),
    changed: t(
      'Другой администратор изменил настройки. Загрузите текущую версию.',
      'Settings changed elsewhere. Reload the current version.',
    ),
    load: t('Не удалось обновить настройки.', 'Unable to refresh settings.'),
    error: t('Сохранить не удалось. Изменения остались в форме.', 'Save failed. Your edits are still here.'),
  }[feedback];
  return h(
    'div',
    {
      className: 'hp-form',
    },
    h(
      'div',
      { className: 'hp-columns' },
      h(
        'aside',
        { className: 'hp-monitor' },
        card(
          t('Мониторинг проекта', 'Project monitoring'),
          t(
            'Фактические результаты служб. Обновляются каждые 30 секунд.',
            'Live worker reports. Updated every 30 seconds.',
          ),
          h(
            'div',
            { className: 'hp-workers' },
            worker('watch', t('Ноды · Watch', 'Nodes · Watch')),
            worker('tunnels', t('Туннели · Xray', 'Tunnels · Xray')),
          ),
          h(
            'div',
            { className: 'hp-row' },
            note(
              t(
                'Расписание и каналы действуют для всех проектов панели.',
                'The schedule and channels apply to the entire panel.',
              ),
            ),
            h(
              Button,
              { size: 'sm', variant: 'outline', onClick: refresh },
              t('Обновить статус', 'Refresh status'),
            ),
          ),
          canViewNodes && h('a', { href: '/new/nodes' }, t('К нодам ↗', 'View nodes ↗')),
        ),
      ),
      h(
        'fieldset',
        { disabled: locked, inert: locked ? true : undefined },
        card(
          t('Расписание проверок', 'Check schedule'),
          t(
            'Пауза останавливает автоматические проверки Watch и Xray. Агенты продолжают присылать метрики.',
            'Pausing stops scheduled Watch and Xray checks. Agents still send metrics.',
          ),
          toggle(
            'scheduler_enabled',
            t('Автоматические проверки', 'Scheduled checks'),
            t(
              'Уже начатые проверки завершатся. Ручная диагностика доступна всегда.',
              'In-flight checks finish. Manual checks remain available.',
            ),
          ),
          row(
            'node_reachability_interval',
            t('Связь с агентами', 'Agent connectivity'),
            t(
              'Watch проверяет время последнего сигнала агента. Для оповещения нужны два подтверждения.',
              'Watch evaluates the latest heartbeat. Alerts require two confirmations.',
            ),
            [30, 60, 120, 300],
          ),
          row(
            'node_service_interval',
            t('Службы и входы нод', 'Node services and listeners'),
            t(
              'Watch проверяет входы Xray и назначенные туннели через агентов. Отчёты служб поступают отдельно.',
              'Watch schedules listener and tunnel checks. Service telemetry arrives independently.',
            ),
            [60, 120, 300, 600],
          ),
          row(
            'unit_synthetic_interval',
            t('HTTPS через Xray', 'HTTPS via Xray'),
            t(
              'Запрос с сервера панели через доступные служебному аккаунту входы и каскады Flow. Прямые ветки включены.',
              'From the panel through accessible Flow entries and relays. Direct branches are included.',
            ),
            [300, 600, 900, 1800, 3600],
          ),
        ),
        availabilitySettings({ card, t, row, toggle, draft }),
        card(
          t('Уведомления Watch', 'Watch notifications'),
          t('Подтверждённые проблемы нод и восстановления.', 'Confirmed node incidents and recoveries.'),
          toggle(
            'panel',
            t('В панели', 'In the panel'),
            t(
              'Показывать инциденты Watch в разделе «Здоровье». Статус агентов виден всегда.',
              'Show Watch incidents in Health. Agent status is always visible.',
            ),
          ),
          h(
            'a',
            {
              href: '/new/settings?tab=telegram',
              style: { color: 'var(--axo-accent)', textDecoration: 'underline' },
            },
            t('Настроить уведомления в Telegram ↗', 'Telegram settings ↗'),
          ),
          note(tgHint),
          note(
            t(
              'Изменения настроек и инцидентов всегда записываются в журнал аудита.',
              'Settings and incident changes are always audited.',
            ),
          ),
        ),
        card(
          t('Хранение метрик нод', 'Node metrics retention'),
          t(
            'История нагрузки процессора, памяти, диска и сети.',
            'CPU, memory, disk and network usage history.',
          ),
          row(
            'metrics_retention_days',
            t('Срок хранения', 'Retention'),
            t(
              'Core удаляет более старые точки раз в час. Уменьшение срока необратимо.',
              'Core deletes older samples hourly. Shortening retention is irreversible.',
            ),
            [...new Set([7, 14, 31, 60, 90, base.metrics_retention_days])].sort((a, b) => a - b),
            (n) => n + t(' дн.', ' days'),
          ),
        ),
      ),
    ),
    renderActions(
      h(
        'div',
        { className: 'hp-footer' },
        h(
          'div',
          { role: feedback && feedback !== 'saved' ? 'alert' : 'status', className: 'hp-note' },
          message ||
            (!base.can_manage
              ? t('Только просмотр', 'Read only')
              : dirty
                ? t('Есть несохранённые изменения', 'Unsaved changes')
                : ''),
        ),
        base.can_manage &&
          h(
            'div',
            { className: 'hp-actions' },
            h(
              Button,
              {
                variant: 'ghost',
                disabled: busy || (!dirty && !conflict && feedback !== 'load'),
                onClick: reset,
              },
              conflict || feedback === 'load' ? t('Загрузить заново', 'Reload') : t('Отменить', 'Discard'),
            ),
            h(
              Button,
              { loading: busy, disabled: !dirty || busy || conflict, onClick: save },
              t('Сохранить', 'Save'),
            ),
          ),
      ),
    ),
  );
  function availabilitySettings({ card, t, row, toggle, draft }) {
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
}
module.exports = { HealthForm };
