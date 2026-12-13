#!/usr/bin/env node
'use strict';
const vm = require('node:vm');
const { prepareExport } = require('./static-export.cjs');

// This replaces just the Health form in the signed-off static settings
// page. Keep the surrounding tab state, HTTP client, controls and theme.
function HealthForm({ initial, React, api, Card, Title, Button, Toggle, Interval }) {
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
    read();
    const timer = setInterval(read, 30000);
    return () => {
      current = false;
      clearInterval(timer);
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
        if (live && revision.current === id) {
          setBase(fresh);
          setDraft(fresh);
        }
      })
      .catch(() => {
        if (live && revision.current === id) report('load');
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
      label,
      hint,
      value: draft[key],
      onChange: (v) => update(key, Number(v)),
      options: options.map((value) => ({ value, label: fmt(value) })),
    });
  const toggle = (key, label, hint) => {
    const main = key === 'scheduler_enabled',
      channels = draft.notification_channels,
      checked = main ? draft[key] : channels.includes(key);
    return h(Toggle, {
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
      h(
        'div',
        { className: 'hp-row' },
        h('strong', null, title),
        h(
          'span',
          { style: { color: tone === 'muted' ? 'var(--axo-text-muted)' : 'var(--axo-status-' + tone + ')' } },
          label,
        ),
      ),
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
      'style',
      null,
      `.hp-form{display:grid;grid-template-columns:minmax(0,1fr);gap:16px;min-width:0;container-type:inline-size}
 .hp-form .hp-stack{display:grid;grid-template-columns:minmax(0,1fr);gap:18px;margin-top:16px;min-width:0}
 .hp-form .hp-workers{display:grid;grid-template-columns:repeat(2,minmax(0,1fr));gap:12px}
 .hp-form .hp-worker{padding:14px 16px;border-radius:14px;background:var(--axo-surface-2);display:grid;gap:6px;align-content:start}
 .hp-form .hp-note{color:var(--axo-text-muted);font-size:13px;line-height:1.55}
 .hp-form .hp-row{display:flex;align-items:center;justify-content:space-between;gap:8px;flex-wrap:wrap;font-size:14px}
 .hp-form fieldset{grid-template-columns:minmax(0,1fr);border:0;min-width:0;margin:0;padding:0;display:grid;gap:16px}
 .hp-form .hp-actions{display:flex;gap:8px;flex-wrap:wrap}
 .hp-form .hp-stack .axo-scroll-x-hidden{flex-wrap:wrap;overflow:visible}
 .hp-form .hp-footer{display:flex;flex-wrap:wrap;justify-content:space-between;align-items:center;gap:12px}
 @container (max-width:680px){.hp-form .hp-workers{grid-template-columns:1fr}.hp-form .hp-stack>div{flex-wrap:wrap}.hp-form .hp-actions{width:100%}.hp-form .hp-actions>button{flex:1 1 124px;padding-inline:8px}}`,
    ),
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
            'Расписание и каналы ниже общие для всей панели.',
            'The schedule and channels below apply to the entire panel.',
          ),
        ),
        h(
          Button,
          { size: 'sm', variant: 'outline', onClick: refresh },
          t('Обновить статус', 'Refresh status'),
        ),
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
            'Запрос с сервера панели через доступные служебному аккаунту входы и каскады Flow. Прямые ветки не проверяются.',
            'From the panel through accessible Flow entries and relays. Direct branches are excluded.',
          ),
          [300, 600, 900, 1800, 3600],
        ),
      ),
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
        toggle('telegram', 'Telegram', t('Бот службы Watch. ', 'Watch service bot. ') + tgHint),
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
              variant: 'outline',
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
  );
}
function migrate(root, dest) {
  prepareExport(root, dest, {
    required: 'new/settings.html',
    removed: [],
    inputs: {
      settings: [
        '_next/static/chunks/app/new/settings/page-a00d7a2dc389b3b8.js',
        'a00d7a2dc389b3b839db5b527db3071b328f84d17efaffb3080a0547d666e792',
      ],
    },
    transform: (_, s) => {
      const start = s.indexOf('function _0x3ddd27('),
        end = s.indexOf('function _0x455df8(', start);
      if (start < 0 || end <= start) throw Error('Missing settings form');
      const updated =
        s.slice(0, start) +
        HealthForm.toString() +
        `\nfunction _0x3ddd27(props){return _0x28b472.createElement(HealthForm,{...props,React:_0x28b472,api:_0x195563.FH,Card:_0x921ce2.Zp,Title:_0x921ce2.aR,Button:_0x4a88d3.$,Toggle:_0x4384ed.dO,Interval:_0x72e1e7})}\n` +
        s.slice(end);
      new vm.Script(updated);
      return updated;
    },
    forbidden: /(?!)/,
  });
}
if (require.main === module) migrate(...process.argv.slice(2));
module.exports = { migrate, HealthForm };
