#!/usr/bin/env node
'use strict';
const vm = require('node:vm');
const { prepareExport } = require('./static-export.cjs');

// Compiled into the overview in place of its fixed-width analytics matrix.
// Card, Button, query lifecycle and colors belong to the enclosing application.
function FlowAnalytics({ React, Button, Card, report, actions }) {
  const h = React.createElement;
  const ru = (document.documentElement.lang || navigator.language).toLowerCase().startsWith('ru');
  const t = (r, e) => (ru ? r : e);
  const [search, find] = React.useState('');
  const [filter, select] = React.useState('all');
  const [sort, order] = React.useState('name');
  const [open, expand] = React.useState('');
  const small = (...text) => h('div', { className: 'fa-note' }, ...text);
  const line = (...children) =>
    h(
      'div',
      { className: 'fa-line' },
      ...children.map((c) => (typeof c === 'string' || typeof c === 'number' ? h('span', null, c) : c)),
    );
  const label = (title, ...children) => h('div', { className: 'fa-stat' }, small(title), ...children);
  const tone = (state, ...text) =>
    h(
      'span',
      {
        className: 'fa-tone',
        style: {
          color: {
            ok: 'var(--axo-status-ok)',
            critical: 'var(--axo-status-crit)',
            warning: 'var(--axo-status-warn)',
            unknown: 'var(--axo-text-muted)',
          }[state],
        },
      },
      ...text,
    );
  const btn = (title, onClick, props = {}) =>
    h(Button, { size: 'sm', variant: 'outline', onClick, ...props }, title);
  const link = (href, text) =>
    h(
      'a',
      { href, className: 'axo-focus-ring text-[var(--axo-accent)] text-[13px] font-medium' },
      text,
      ' ↗',
    );
  const stamp = (at, full = false) =>
    at
      ? new Date(at).toLocaleString(ru ? 'ru-RU' : 'en-GB', {
          ...(full ? { day: '2-digit', month: '2-digit', year: 'numeric' } : {}),
          hour: '2-digit',
          minute: '2-digit',
        })
      : '—';
  const ms = (n) => (n > 0 ? Math.round(n) + t(' мс', ' ms') : '—');
  const percent = (n) => (Number.isFinite(n) ? Number(n.toFixed(1)) + '%' : '—');
  const ratio = (c) => c.available_evidence + '/' + c.expected_evidence;
  const state = (s) =>
    ({
      ok: t('В норме', 'OK'),
      critical: t('Ошибка', 'Failed'),
      warning: t('Внимание', 'Warning'),
      unknown: t('Не проверено', 'Unchecked'),
      not_applicable: t('Не требуется', 'Not required'),
    })[s];
  const css = `
 .fa{container-type:inline-size;color:var(--axo-text);overflow-wrap:anywhere;font-size:14px;line-height:1.45;font-variant-numeric:tabular-nums}
 .fa .fa-line{display:flex;align-items:center;gap:8px 14px;flex-wrap:wrap;justify-content:space-between}
 .fa h3{font-size:17px;font-weight:600;letter-spacing:-.02em}
 .fa .fa-note{font-size:12px;color:var(--axo-text-muted);font-weight:400}
 .fa .fa-tone{font-weight:550}
 .fa .fa-tools{margin:16px 0 12px;display:flex;gap:8px;align-items:center;flex-wrap:wrap}
 .fa .fa-tools :is(input,select){min-width:0;max-width:100%;height:34px;background:var(--axo-surface);border:1px solid var(--axo-border);border-radius:11px;padding:0 10px;font-size:13px;color:inherit}
 .fa .fa-tools input{flex:1 1 155px}
 .fa .fa-tools select{flex:0 1 auto}
 .fa .fa-item{border-top:1px solid var(--axo-border)}
 .fa .fa-row{display:grid;grid-template-columns:1.35fr 1.15fr 1fr 1fr .85fr 20px;align-items:center;text-align:left;width:100%;gap:14px;padding:18px 4px;cursor:pointer}
 .fa .fa-row:is(:hover,:focus-visible){background:var(--axo-surface-2)}
 .fa .fa-row[aria-expanded=true] svg{transform:rotate(180deg)}
 .fa .fa-row>div{min-width:0}
 .fa .fa-stat{display:grid;gap:3px;min-width:0}
 .fa .fa-name{font-size:15px;font-weight:600}
 .fa .fa-meter{background:var(--axo-surface-3);height:4px;border-radius:4px;max-width:108px;overflow:hidden}
 .fa .fa-detail{display:grid;grid-template-columns:repeat(auto-fit,minmax(min(100%,295px),1fr));gap:20px;align-items:start}
 .fa .fa-panel{border-radius:14px;margin:0 0 14px;padding:16px;background:var(--axo-surface-2);display:grid;gap:15px}
 .fa .fa-panel .fa-stat{gap:8px;font-size:13px}
 .fa .fa-foot{border-top:1px solid var(--axo-border);padding-top:12px;display:grid;gap:5px}
 .fa .fa-risk>.fa-tone{white-space:nowrap}
 .fa .fa-risk{display:flex;align-items:center;gap:8px;margin:12px 0;color:var(--axo-text-muted);font-size:13px}
 @container (max-width:830px){
 .fa .fa-row{grid-template-columns:1fr 1fr 1fr 20px;gap:12px}
 .fa .fa-row .fa-name{grid-column:span 2}
 .fa .fa-row svg{grid-column:4;grid-row:1}
 }
 @container (max-width:565px){
 .fa .fa-row{grid-template-columns:1fr 1fr 14px}
 .fa .fa-row .fa-name{grid-column:span 2}
 .fa .fa-row svg{grid-column:3}
 .fa .fa-row .fa-stat:nth-child(4){grid-column:1}
 .fa .fa-row .fa-stat:nth-child(3),.fa .fa-row .fa-stat:nth-child(5){grid-column:span 2}
 .fa .fa-tools select{flex:1 1 110px}
 .fa .fa-panel{padding:12px}
 }
 `;
  const flows = report.data?.flows || [];
  const checks = (f) => f.tunnel?.checks || [];
  const slow = (f) => Math.max(0, ...checks(f).map((c) => c.latency_ms || 0));
  const failed = (f) =>
    [
      f.tunnel,
      f.deployment,
      f.config,
      f.certificates,
      f.pool_eligibility,
      f.regional_reachability,
      f.capacity,
    ].some((c) => ['critical', 'warning'].includes(c?.status)) || ['critical', 'warning'].includes(f.status);
  const attention = (f) =>
    failed(f) ||
    slow(f) > 1500 ||
    f.tunnel?.status === 'unknown' ||
    !f.tunnel ||
    f.capacity.freshness === 'partial' ||
    f.capacity.status === 'unknown' ||
    [f.certificates, f.deployment, f.pool_eligibility, f.regional_reachability].some(
      (c) => c.status === 'unknown',
    );
  const visible = flows
    .filter(
      (f) =>
        f.name.toLocaleLowerCase().includes(search.trim().toLocaleLowerCase()) &&
        (filter === 'all' || (filter === 'risk' ? attention(f) : f.deployment.draft_pending)),
    )
    .sort(
      (x, y) =>
        (sort === 'latency'
          ? slow(y) - slow(x)
          : sort === 'load'
            ? (y.capacity.max_utilization_percent ?? -1) - (x.capacity.max_utilization_percent ?? -1)
            : 0) || x.name.localeCompare(y.name, ru ? 'ru' : 'en'),
    );
  const routes = flows.flatMap(checks);
  const ok = routes.filter((r) => r.status === 'ok').length;
  const exclusions = flows.reduce((n, f) => n + (f.tunnel?.direct_excluded || 0), 0);
  const entries = (f) => (f.members || []).filter((n) => n.role === 'entry');
  const singles = Array.from(
    new Set(flows.flatMap((f) => (entries(f).length === 1 ? [entries(f)[0].name] : []))),
  );
  const deployment = (c) =>
    ({
      deployment_applied: t('Применена', 'Applied'),
      deployment_verified: t('Подтверждена', 'Verified'),
      deployment_drift_detected: t('Расхождение', 'Drift'),
      deployment_apply_failed: t('Ошибка применения', 'Apply failed'),
      deployment_partial: t('Частично', 'Partial'),
      deployment_apply_in_progress: t('Применяется', 'Applying'),
    })[c.code] || state(c.status);
  const reason = (c) =>
    ({
      timeout: t('Таймаут HTTPS', 'HTTPS timeout'),
      https: t('Ошибка HTTPS', 'HTTPS failed'),
      unexpected_response: t('Ответ не 204', 'Non-204 response'),
      no_access: t('Нет доступа к входу', 'No inbound access'),
      dns: t('Ошибка DNS', 'DNS failed'),
      entry_changed: t('Вход изменился', 'Entry changed'),
      unsupported: t('Транспорт не поддержан', 'Unsupported transport'),
      xray_start: t('Xray не запущен', 'Xray unavailable'),
      service_account: t('Проверьте служебный аккаунт', 'Check service account'),
    })[c.code] ||
    c.code ||
    state(c.status);
  const pathName = (n) =>
    n === 'entry'
      ? t('Основной вход', 'Published entry')
      : n === 'template'
        ? t('Шаблон', 'Template')
        : (n.startsWith('ai_') ? 'AI · ' : '') +
          n
            .replace(/^(ai_)?r_/, '')
            .replaceAll('_', ' → ')
            .toUpperCase();
  const info = (f) => {
    const {
      deployment: d,
      config: g,
      certificates: c,
      regional_reachability: r,
      pool_eligibility: p,
      tunnel: v,
      latency: l,
    } = f;
    const fid = encodeURIComponent(f.flow_id);
    return h(
      'div',
      { className: 'fa-panel', id: 'fa-' + fid },
      h(
        'div',
        { className: 'fa-detail' },
        label(
          t('Проверки через Xray', 'Xray checks'),
          ...checks(f).map((x) =>
            line(
              pathName(x.name),
              tone(
                x.latency_ms > 1500 ? 'warning' : x.status,
                x.status === 'ok' ? ms(x.latency_ms) : reason(x),
              ),
            ),
          ),
          !checks(f).length &&
            small(
              v?.code === 'tunnel_stale'
                ? t('Замер старше 15 минут', 'Check older than 15 minutes')
                : t('Для этой версии замеров ещё нет.', 'No measurements for this version yet.'),
            ),
          !!v?.observed_at && small(t('С панели · ', 'Panel · '), stamp(v.observed_at, true)),
          !!v?.direct_excluded &&
            small(t('Без замера прямых веток · ', 'Direct paths not measured · '), v.direct_excluded),
          !!l.p95_latency_ms &&
            small(
              'P95 · ',
              ms(l.p95_latency_ms),
              ' · ',
              l.latency_sample_count,
              t(' замеров за 24 ч', ' samples in 24 h'),
            ),
        ),
        label(
          t('Версия и конфигурация', 'Release and configuration'),
          line(deployment(d), stamp(d.observed_at, true)),
          line(
            t('Совпадение на нодах', 'Matching nodes'),
            tone(g.status, g.expected_evidence ? ratio(g) : state(g.status)),
          ),
          d.draft_pending &&
            small(
              t(
                'Есть сохранённые изменения. Проверяется активная версия.',
                'Draft pending. Checks use the active version.',
              ),
            ),
          c.code === 'certificate_reality'
            ? small(
                t(
                  'REALITY на всех входах. Сертификат сервера не требуется.',
                  'All inbounds use REALITY. No server certificate needed.',
                ),
              )
            : line(
                t('Сертификаты TLS', 'TLS certificates'),
                tone(c.status, c.days_left != null ? c.days_left + t(' дн.', ' days') : state(c.status)),
              ),
          ...(r.regions || []).map((z) => line(z.region || z.provider_name, tone(z.status, state(z.status)))),
          r.code === 'regional_unchecked' &&
            small(t('Региональные пробы ожидаются', 'Waiting for regional checks')),
          ...(p.pools || []).map((z) =>
            line(
              z.group_name || t('Пул', 'Pool'),
              tone(z.status, z.healthy_runtime_members + '/' + z.applied_members + ' · ' + state(z.status)),
            ),
          ),
        ),
        label(
          t('Ноды · CPU / память / диск', 'Nodes · CPU / memory / disk'),
          ...(f.members || []).map((n) => line(n.name, [n.cpu, n.memory, n.disk].map(percent).join(' / '))),
          f.resilience.single_point_stages > 0 &&
            small(t('Этапов с одной нодой · ', 'Single-node stages · '), f.resilience.single_point_stages),
          small(t('Метрики · ', 'Metrics · '), stamp(f.capacity.observed_at, true)),
        ),
      ),
      line(
        link('/new/connection-units/' + fid, t('Открыть Flow', 'Open Flow')),
        link(
          '/new/connection-units/verification?flow_id=' + fid,
          t('Готовность входов', 'Listener readiness'),
        ),
        link('/new/connection-units/verification?mode=simulation&flow_id=' + fid, 'Failure Lab'),
      ),
    );
  };
  function row(f) {
    const { deployment: d, capacity: a, config: g, tunnel: v, pool_eligibility: p } = f;
    const entry = entries(f),
      exits = (f.members || []).filter((n) => n.role === 'transit');
    const top = a.max_utilization_percent,
      resource = a.max_utilization_resource;
    const node = (f.members || []).find((n) => resource && n[resource] === top);
    const resources = { memory: t('Память', 'RAM'), cpu: 'CPU', disk: t('Диск', 'Disk') };
    const expanded = open === f.flow_id;
    const pools = p.pools || [];
    const problem = failed(f);
    const count = checks(f).length;
    const current = checks(f).find((c) => c.name === 'entry');
    return h(
      'div',
      { key: f.flow_id, 'data-flow-row': f.flow_id, className: 'fa-item' },
      h(
        'button',
        {
          type: 'button',
          className: 'fa-row axo-focus-ring',
          'aria-expanded': expanded,
          'aria-controls': expanded ? 'fa-' + encodeURIComponent(f.flow_id) : undefined,
          onClick: () => expand(expanded ? '' : f.flow_id),
        },
        h(
          'div',
          { className: 'fa-stat fa-name' },
          h('div', null, f.name),
          small(
            d.version ? 'v' + d.version + ' · ' : '',
            d.status === 'ok' ? deployment(d) : tone(d.status, deployment(d)),
          ),
          d.draft_pending && small(t('Есть черновик', 'Draft pending')),
          problem && tone('critical', t('Требует внимания', 'Needs attention')),
        ),
        label(
          t('Туннель · HTTPS', 'Tunnel · HTTPS'),
          line(
            tone(
              v?.status || 'unknown',
              count
                ? (v.successful || 0) + '/' + count + (v.failed ? t(' · сбой', ' · failed') : '')
                : v?.code === 'tunnel_stale'
                  ? t('Устарело', 'Stale')
                  : t('Нет замера', 'No check'),
            ),
          ),
          small(current?.latency_ms ? ms(current.latency_ms) + ' · ' : '', stamp(v?.observed_at)),
          slow(f) > 1500 && tone('warning', t('До ', 'Up to '), ms(slow(f))),
        ),
        label(
          t('Вход → выходы', 'Entry → exits'),
          h('div', null, (entry.map((n) => n.name).join(', ') || '—') + ' → ' + exits.length),
          small(
            f.certificates.code === 'certificate_reality'
              ? 'REALITY'
              : t('Сертификаты', 'Certificates') + ' · ' + state(f.certificates.status),
          ),
        ),
        label(
          t('Максимум по нодам', 'Highest usage'),
          h('div', null, resources[resource] || '', ' ', tone(a.status, percent(top))),
          Number.isFinite(top) &&
            h(
              'div',
              { className: 'fa-meter' },
              h('div', {
                style: {
                  background:
                    'var(--axo-status-' +
                    ({ ok: 'ok', warning: 'warn', critical: 'crit' }[a.status] || 'mute') +
                    ')',
                  width: Math.max(0, Math.min(100, top)) + '%',
                  height: '100%',
                },
              }),
            ),
          small(node?.name || state(a.status), a.freshness === 'partial' ? ' · ' + ratio(a) : ''),
        ),
        label(
          t('Пулы', 'Pools'),
          tone(
            p.status,
            pools.length
              ? pools.filter((z) => z.status === 'ok').length + '/' + pools.length
              : state(p.status),
          ),
          small(g.status === 'ok' ? t('Ноды ', 'Nodes ') + ratio(g) : tone(g.status, state(g.status))),
        ),
        h(
          'svg',
          {
            width: 16,
            height: 16,
            viewBox: '0 0 24 24',
            fill: 'none',
            stroke: 'currentColor',
            strokeWidth: 1.8,
            'aria-hidden': true,
          },
          h('path', { d: 'm6 9 6 6 6-6' }),
        ),
      ),
      expanded && info(f),
    );
  }
  const options = (value, change, title, items) =>
    h(
      'select',
      { value, onChange: (e) => change(e.target.value), 'aria-label': title },
      items.map(([v, label]) => h('option', { key: v, value: v }, label)),
    );
  return h(
    Card,
    { padding: 'md', className: 'mb-4' },
    h(
      'section',
      { className: 'fa', 'data-flow-dashboard': '' },
      h('style', null, css),
      line(
        h(
          'div',
          null,
          h('h3', null, t('Активные маршруты', 'Active routes')),
          small(
            routes.length
              ? ok +
                  '/' +
                  routes.length +
                  t(
                    ' проверок прошли · HTTPS через Xray с панели',
                    ' checks passed · HTTPS via Xray from panel',
                  )
              : t('Проверка HTTPS с панели', 'Panel HTTPS checks'),
          ),
        ),
        btn(t('Обновить данные', 'Refresh data'), () => report.refresh(), { disabled: !!report.loading }),
      ),
      actions,
      report.error && tone('critical', t('Не удалось обновить отчёт.', 'Could not update report.')),
      !report.data
        ? small(report.loading ? t('Загрузка…', 'Loading…') : '')
        : !flows.length
          ? small(t('Нет применённых Flow.', 'No deployed Flows.'))
          : h(
              React.Fragment,
              null,
              h(
                'div',
                { className: 'fa-tools' },
                h('input', {
                  type: 'search',
                  placeholder: t('Поиск по Flow', 'Find a Flow'),
                  value: search,
                  'aria-label': t('Поиск по Flow', 'Find a Flow'),
                  onChange: (e) => find(e.target.value),
                }),
                options(filter, select, t('Состояние', 'State'), [
                  ['all', t('Все', 'All') + ' · ' + flows.length],
                  ['risk', t('Нужна проверка', 'Check') + ' · ' + flows.filter(attention).length],
                  ['draft', t('С черновиком', 'Draft')],
                ]),
                options(sort, order, t('Сортировка', 'Sort'), [
                  ['name', t('По названию', 'Name')],
                  ['latency', t('Сначала медленные', 'Slowest first')],
                  ['load', t('По нагрузке', 'Highest usage')],
                ]),
              ),
              singles.length > 0 &&
                h(
                  'div',
                  { className: 'fa-risk' },
                  tone('warning', t('Один вход', 'Single entry')),
                  singles.join(', ') +
                    t(
                      ' · при отказе входа каскад будет недоступен.',
                      ' · relay unavailable if its entry fails.',
                    ),
                ),
              ...visible.map(row),
              !visible.length && small(t('По этому фильтру ничего не найдено.', 'No matches.')),
              h(
                'div',
                { className: 'fa-foot' },
                small(
                  t(
                    'Время входа включает подключение и ответ HTTPS с панели. Раскройте Flow, чтобы увидеть каждый маршрут.',
                    'Entry timing includes the connection and HTTPS response. Select a Flow for a breakdown.',
                  ),
                ),
                exclusions > 0 &&
                  small(
                    t(
                      'Проверяются входы и каскады. Прямых веток без замера · ',
                      'Checks cover published entries and relays. Unmeasured direct branches · ',
                    ),
                    exclusions,
                  ),
                flows.every((f) => f.regional_reachability.code === 'regional_not_configured') &&
                  small(t('Региональные проверки не настроены.', 'Regional probes are not configured.')),
              ),
            ),
    ),
  );
}

function migrate(root, dest) {
  prepareExport(root, dest, {
    required: 'new/connection-units.html',
    removed: [],
    inputs: {
      overview: [
        '_next/static/chunks/app/new/connection-units/page-0bf1f19891e770ec.js',
        '0bf1f19891e770ecbf97a464f085acf43c9165685072090f74ed19d92329f0ec',
      ],
    },
    transform: (_, s) => {
      // Preserve the original action handlers and KPI cards. Keep all status
      // text in a single place so the old hero cannot imply full coverage.
      const actions = s.slice(330511, 332180);
      const call = `_0x114c5b.createElement(FlowAnalytics,{React:_0x114c5b,Button:_0x22b743.$,Card:_0x5b6945.Zp,report:_0x1660ee,actions:_0x114c5b.createElement(_0x114c5b.Fragment,null,${actions})})`;
      const updated =
        s.slice(0, 302568) +
        FlowAnalytics.toString() +
        '\n' +
        s.slice(302568, 328850) +
        call +
        ',' +
        s.slice(336965, 341072) +
        s.slice(341274);
      new vm.Script(updated);
      return updated;
    },
    forbidden: /(?!)/,
  });
}
if (require.main === module) migrate(...process.argv.slice(2));
module.exports = { FlowAnalytics, migrate };
