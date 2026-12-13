#!/usr/bin/env node
// Build-time adaptation for the separately versioned static Next export.
// React, navigation, cards, buttons, project selection and the session-aware
// HTTP client come from the panel. No DOM observers or network interception.
'use strict';
const vm = require('node:vm');
const { prepareExport } = require('./static-export.cjs');
const inputs = {
  overview: [
    '_next/static/chunks/app/new/connection-units/page-3b39457cda98d68e.js',
    '3b39457cda98d68ea5e00a68fe0b7533391d9b457e3e2b12038698045b9e1ef2',
  ],
  verification: [
    '_next/static/chunks/app/new/connection-units/verification/page-74053ccc9f9c015c.js',
    '1f21b6172a8b2319ac059c663fed9f2dc397825a1a87065936cd3370dcc87402',
  ],
  detail: [
    '_next/static/chunks/app/new/connection-units/%5Bid%5D/page-bb2f19f26704483e.js',
    'bb2f19f26704483ea98ce3367b431814f315e94d53d56ead29fcdb4a23f37f67',
  ],
};

// This function is compiled into both the readiness page and the Flow tab.
function Readiness({ React, Button, Card, useData, http, flowId, simulation }) {
  const h = React.createElement;
  const ru = (document.documentElement.lang || navigator.language).toLowerCase().startsWith('ru');
  const t = (r, e) => (ru ? r : e);
  const link = (href, text) =>
    h('a', { href, className: 'axo-focus-ring text-[var(--axo-accent)] text-[13px] font-medium' }, text);
  const small = 'text-[13px] text-[var(--axo-text-muted)]';
  const row = 'flex flex-wrap items-center gap-3';
  const title = 'text-[16px] font-semibold text-[var(--axo-text)]';
  const query = new URLSearchParams(location.search);
  const lab = simulation || query.get('mode') === 'simulation';
  const requested = flowId || query.get('flow_id');
  const path =
    '/api/v1/connection-units/verification' + (flowId ? '?flow_id=' + encodeURIComponent(flowId) : '');
  const { data, error, refresh, loading } = useData(path, { pollMs: 30000 });
  const [current, select] = React.useState(requested || '');
  const [target, setTarget] = React.useState('');
  const [progress, setProgress] = React.useState('');
  const [busy, setBusy] = React.useState(false);
  const flows = data?.flows || [];
  const selected = flowId || current;
  const visible = selected ? flows.filter((f) => f.id === selected) : flows;
  const message = (text) => h('p', { className: small, role: 'status' }, text);
  const btn = (text, onClick, props = {}) =>
    h(Button, { size: 'sm', variant: 'outline', onClick, ...props }, text);
  const check = async () => {
    setBusy(true);
    setProgress('');
    try {
      const output = await http.post(
        '/api/v1/connection-units/verification' + (current ? '?flow_id=' + encodeURIComponent(current) : ''),
      );
      setProgress(checkSummary(output, ru));
      await refresh();
    } catch {
      setProgress(
        t(
          'Не удалось проверить входы. Проверьте доступ и повторите.',
          'Could not check listeners. Check permissions and retry.',
        ),
      );
    } finally {
      setBusy(false);
    }
  };
  const role = {
    entry: t('Вход', 'Entry'),
    transit: t('Транзит', 'Transit'),
    exit: t('Выход', 'Exit'),
    utility: t('Сервис', 'Service'),
  };
  const url = (f) => '/new/connection-units/' + encodeURIComponent(f.id);
  const badge = (text, ok) =>
    h(
      'span',
      {
        className: 'text-[13px] font-medium',
        style: {
          color:
            ok == null ? 'var(--axo-text-muted)' : ok ? 'var(--axo-status-ok)' : 'var(--axo-status-crit)',
        },
      },
      text,
    );
  function member(m) {
    return h(
      'div',
      { key: m.node_id + '-' + m.role, className: 'grid gap-2 border-t border-[var(--axo-border)] py-3' },
      h(
        'div',
        { className: row },
        h('strong', { className: 'text-[14px]' }, m.node_name),
        h('span', { className: small }, role[m.role] || m.role),
        badge(
          m.online ? t('Агент на связи', 'Agent online') : t('Нет свежей связи', 'No recent heartbeat'),
          m.online,
        ),
        badge(
          m.service === 'active'
            ? t('Remnanode работает', 'Remnanode active')
            : m.service === 'inactive'
              ? t('Remnanode остановлен', 'Remnanode stopped')
              : t('Нет данных о службе', 'Service unknown'),
          m.service === 'unknown' ? null : m.service === 'active',
        ),
      ),
      m.inlets.length
        ? m.inlets.map((p) =>
            h(
              'div',
              { className: row, key: p.protocol + p.port },
              h('code', null, p.protocol.toUpperCase() + ' ' + p.port),
              badge(
                p.status === 'listening'
                  ? t('Порт слушает', 'Listening')
                  : p.status === 'missing'
                    ? t('Нет слушателя', 'Missing listener')
                    : t('Нет свежей проверки', 'No recent check'),
                p.status === 'unknown' ? null : p.status === 'listening',
              ),
              p.checked_at &&
                h(
                  'time',
                  { className: small, dateTime: p.checked_at },
                  new Date(p.checked_at).toLocaleString(ru ? 'ru-RU' : 'en-GB'),
                ),
            ),
          )
        : message(t('Нет подходящих входов для проверки.', 'No supported listeners to inspect.')),
    );
  }
  function simulate(f) {
    const nodes = [...new Map(f.members.map((m) => [m.node_id, m])).values()];
    const off = nodes.find((m) => f.id + '@' + m.node_id === target);
    const lost = f.members.filter((m) => m.node_id === off?.node_id);
    const shared = flows.filter((o) => o.members.some((m) => m.node_id === off?.node_id));
    return h(
      'div',
      { className: 'grid gap-3' },
      h(
        'div',
        { className: small },
        t(
          'Выберите ноду для расчёта последствий её отключения. Расчёт учитывает назначения активной версии. Возможность переключения трафика требует отдельной проверки.',
          'Choose a node to simulate a failure. This estimate uses active assignments. Traffic failover is unverified.',
        ),
      ),
      h(
        'div',
        { className: row },
        nodes.map((m) =>
          btn(m.node_name, () => setTarget(f.id + '@' + m.node_id), {
            key: m.node_id,
            variant: m.node_id === off?.node_id ? 'primary' : 'outline',
            'aria-pressed': m.node_id === off?.node_id,
          }),
        ),
      ),
      off &&
        h(
          'div',
          { role: 'status', className: 'grid gap-2' },
          h('strong', null, t('Недоступная нода · ', 'Node unavailable · ') + off.node_name),
          lost.map((m) => {
            const remaining = f.members.filter((n) => n.role === m.role && n.node_id !== off.node_id);
            return h(
              'div',
              { key: m.role, className: row },
              h(
                'span',
                null,
                (role[m.role] || m.role) + ' · ' + t('потеряно входов ', 'listeners lost ') + m.inlets.length,
              ),
              remaining.length
                ? h(
                    'span',
                    { className: small },
                    t('Другие ноды этого этапа · ', 'Other nodes at this stage · ') +
                      remaining.map((n) => n.node_name).join(', '),
                  )
                : badge(t('На этом этапе не останется нод', 'No nodes left at this stage'), false),
            );
          }),
          !flowId &&
            h(
              'div',
              { className: small },
              t('Затронутые Flow · ', 'Affected flows · ') + shared.map((o) => o.name).join(', '),
            ),
          btn(t('Сбросить расчёт', 'Reset'), () => setTarget('')),
        ),
    );
  }
  function card(f) {
    return h(
      Card,
      { key: f.id, padding: 'md' },
      h(
        'div',
        { className: 'grid gap-3' },
        h(
          'div',
          { className: row },
          h('h2', { className: title }, f.name),
          link(url(f) + '?tab=canvas', t('Холст', 'Canvas')),
          link(url(f) + '?tab=health', t('Диагностика', 'Diagnostics')),
        ),
        f.pending
          ? message(t('Сначала завершите сверку применения.', 'Reconcile the deployment first.'))
          : !f.members.length
            ? message(
                t('Для этой версии не найдены назначения нод.', 'This version has no node assignments.'),
              )
            : lab
              ? simulate(f)
              : f.members.map(member),
      ),
    );
  }
  return h(
    'div',
    { className: 'grid gap-4 mx-auto max-w-[1400px]' },
    h(
      Card,
      { padding: 'md' },
      h(
        'div',
        { className: 'grid gap-3' },
        h(
          'div',
          { className: row },
          link('/new/connection-units', t('Конфиги', 'Flows')),
          h(
            'h1',
            { className: 'text-[20px] font-semibold' },
            lab ? 'Failure Lab' : t('Центр готовности Flow', 'Flow readiness'),
          ),
        ),
        message(
          lab
            ? t(
                'Моделирование отказа ноды. Все службы продолжают работать.',
                'Static node failure simulation. Services are not interrupted.',
              )
            : t(
                'Проверяем связь с агентами, службу Remnanode и порты применённых версий. Открытый порт сам по себе не подтверждает прохождение трафика через туннель.',
                'Checks agent heartbeats, Remnanode and deployed listeners. An open port alone does not confirm end-to-end traffic.',
              ),
        ),
        !flowId &&
          flows.length > 0 &&
          h(
            'div',
            { className: row },
            btn(
              t('Все Flow', 'All flows'),
              () => {
                select('');
                setTarget('');
                setProgress('');
              },
              { variant: !current ? 'primary' : 'outline' },
            ),
            flows.map((f) =>
              btn(
                f.name,
                () => {
                  select(f.id);
                  setTarget('');
                  setProgress('');
                },
                { key: f.id, variant: current === f.id ? 'primary' : 'outline' },
              ),
            ),
          ),
        h(
          'div',
          { className: row },
          !lab &&
            data?.can_check &&
            btn(t('Проверить входы', 'Check listeners'), check, {
              loading: busy,
              disabled: busy || !visible.length,
              variant: 'primary',
            }),
          btn(t('Обновить', 'Refresh'), () => refresh(), { loading }),
          link(
            '/new/connection-units/verification?' +
              new URLSearchParams({
                ...(selected ? { flow_id: selected } : {}),
                ...(!lab ? { mode: 'simulation' } : {}),
              }),
            lab ? t('К проверкам', 'Readiness') : 'Failure Lab',
          ),
        ),
        progress && message(progress),
      ),
    ),
    error
      ? message(
          t(
            'Не удалось загрузить активные версии. Повторите обновление.',
            'Failed to load active versions. Retry.',
          ),
        )
      : !data
        ? message(t('Загрузка…', 'Loading…'))
        : !visible.length
          ? message(
              t(
                'Нет активной версии. Черновики в проверке не участвуют.',
                'No active version. Drafts are excluded.',
              ),
            )
          : visible.map(card),
  );
}

function checkSummary(data, ru) {
  // The same listener may be shared by multiple deployed versions.
  const unique = new Map();
  for (const f of data.flows)
    for (const m of f.members)
      for (const p of m.inlets) {
        const key = JSON.stringify([m.node_id, p.protocol, p.port]);
        if (!unique.has(key) || unique.get(key).status === 'unknown') unique.set(key, p);
      }
  const checks = [...unique.values()];
  const listening = checks.filter((c) => c.status === 'listening').length;
  const missing = checks.filter((c) => c.status === 'missing').length;
  const wait = data.waiting;
  return (
    (ru ? 'Портов со слушателем · ' : 'Listening · ') +
    listening +
    '/' +
    checks.length +
    (ru ? ' · без слушателя ' : ' · missing ') +
    missing +
    (ru ? ' · без данных ' : ' · unknown ') +
    (checks.length - listening - missing) +
    (wait ? (ru ? ' · ожидаем ответов агентов ' : ' · waiting ') + wait : '') +
    (data.queued === 0
      ? ru
        ? ' · новых задач нет, показаны последние данные'
        : ' · no new jobs, showing last results'
      : '')
  );
}

function adapt(name, s) {
  const common = checkSummary.toString() + '\n';
  const edits = {
    verification: [
      [
        76127,
        130038,
        common +
          Readiness.toString() +
          `
 function _0x3bf132(){return _0x3952e0.createElement(Readiness,{React:_0x3952e0,Button:_0x5f3940.$,Card:_0x52cacd.Zp,useData:_0x509128.st,http:_0x4b031d.FH})}`,
      ],
    ],
    detail: [
      [
        206766,
        221152,
        common +
          Readiness.toString() +
          `
 function _0x18a223({flowId}){return _0x4465f6.createElement(Readiness,{React:_0x4465f6,Button:_0x42aa87.$,Card:_0x13ee26.Zp,useData:_0x14cbe1.st,http:_0x6ace8c.FH,flowId,simulation:true})}`,
      ],
    ],
    overview: [
      // Replace the agent freshness mutation with the scoped check and display its outcome.
      [219211, 219252, `description:'Версия активна, получен свежий результат проверки маршрута.'`],
      [220299, 220334, `label:'Активная версия без свежей проверки'`],
      [
        220335,
        220377,
        `description:'Панель сохранила активную версию. Успешное прохождение трафика по маршруту пока не подтверждено.'`,
      ],
      [220378, 220409, `nextAction:'Проверьте входы в Центре готовности и подключение с устройства.'`],
      [289909, 289975, `document.documentElement.lang==='en'?'No failure reports':'Нет записей о сбоях'`],
      [
        290094,
        290170,
        `document.documentElement.lang==='en'?'No DNS, TCP or TLS failures were recorded in the last 24 hours. Traffic coverage is unverified.':'За последние 24 часа записей об ошибках DNS, TCP и TLS нет. Доступность сайтов по этим данным определить нельзя.'`,
      ],
      [302229, 302229, common],
      [
        308325,
        308408,
        `(0,_0x4adecc.y3)(async()=>_0x13945a.FH.post('/api/v1/connection-units/verification')),[checkText,setCheckText]=_0x114c5b.useState('')`,
      ],
      [
        317398,
        317483,
        `document.documentElement.lang==='en'?'Listener checks confirm ports and agent connectivity. End-to-end checks are shown separately.':'Проверка входов показывает связь с агентами и состояние портов. Для подтверждения маршрута нужен отдельный результат прохождения трафика через туннель.'`,
      ],
      [
        320836,
        320955,
        `async()=>{setCheckText('');const report=await _0x392472.run();if(report){setCheckText(checkSummary(report,document.documentElement.lang!=='en'));await _0x38bf2d()}}`,
      ],
      [329143, 329203, `!_0x2ed2cf.deployedFlows || _0x9f63f2.data?.can_check_flows===false`],
      [
        329215,
        329310,
        `document.documentElement.lang==='en'?'Check all Flow listeners':'Проверить входы всех Flow'`,
      ],
      [329845, 329937, `_0x3b0593.push('/new/connection-units/verification?mode=simulation')`],
      [
        330281,
        330281,
        `,checkText&&_0x114c5b.createElement('a',{href:'/new/connection-units/verification',role:'status',className:'mt-3 block text-[13px] text-[var(--axo-accent)]'},checkText+' →')`,
      ],
      [348078, 348151, `'/new/connection-units/verification?flow_id='+encodeURIComponent(_0x55fd2f)`],
      [348161, 348233, `document.documentElement.lang==='en'?'Check listeners':'Проверить входы'`],
      [
        349253,
        349319,
        `document.documentElement.lang==='en'?'The draft is saved and has not been applied.':'Черновик сохранён. Клиенты получат изменения после применения.'`,
      ],
    ],
  };
  for (const [a, b, replacement] of edits[name].reverse()) s = s.slice(0, a) + replacement + s.slice(b);
  new vm.Script(s);
  return s;
}
function migrate(root, dest) {
  prepareExport(root, dest, {
    required: 'new/connection-units/verification.html',
    removed: [],
    inputs,
    transform: adapt,
    forbidden: /(?!)/,
  });
}
if (require.main === module) migrate(...process.argv.slice(2));
module.exports = { migrate, checkSummary, Readiness };
