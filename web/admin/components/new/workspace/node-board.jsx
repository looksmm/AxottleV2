'use client';
import React, { useEffect, useMemo, useState } from 'react';
import {
  Archive,
  ArrowDown,
  ArrowDownWideNarrow,
  ArrowUpRight,
  CheckCircle2,
  ChevronDown,
  ChevronUp,
  CircleAlert,
  Clock3,
  Ellipsis,
  Info,
  Layers,
  Network,
  RefreshCw,
  Search,
  Server,
} from 'lucide-react';
import { useSession } from '@/lib/state';
import { useI18n } from '@/lib/i18n';
import { Button } from '../button';
import { Input } from '../input';
import { Select } from '../select';
import { SectionNav, SectionCount, StatusLabel } from '../section-nav';
import { ErrorState, InlineLoader } from '../state';
import { ago, nodeRow, orders, percent, resources, selectNodes } from './node-model.mjs';
import { CountryFlag, ResourceMeter } from './node-visuals';
import { NodeRemoval } from './node-removal';
import s from './nodes.module.css';

const sorting = orders.map((o) => ({ ...o, icon: <ArrowDownWideNarrow aria-hidden size={16} /> }));
const icons = { all: Server, routes: Network, issues: CircleAlert, missing: Clock3, standby: Archive };
const initial = { filter: 'all', order: 'issues', query: '', flow: '', open: '' };

function State({ value, elapsed }) {
  return (
    <StatusLabel className={s.status} tone={value.tone}>
      {value.label}
      {elapsed != null && ' · ' + ago(elapsed) + ' назад'}
    </StatusLabel>
  );
}
function Load({ metrics }) {
  return (
    <span className={s.load}>
      {metrics.map((r) => (
        <span className={s.metric} data-tone={r.tone} key={r.key}>
          <span className={s.metricName}>{r.name}</span>
          <span>{percent(r.value)}</span>
          <ResourceMeter metric={r} />
        </span>
      ))}
    </span>
  );
}
function roleSummary(n, canView) {
  if (n.disabled) return 'Отключена';
  if (n.draining) return 'Вывод из трафика';
  const count =
    canView && n.flows.length
      ? n.flows.length + ' Flow'
      : n.routed
        ? 'В трафике'
        : n.standby
          ? 'Без трафика'
          : '';
  return [n.relay?.target, count].filter(Boolean).join(' · ');
}

function Services({ node: n }) {
  const backend = { nginx: 'Nginx Stream', systemd: 'systemd' }[n.relay?.backend];
  return (
    <div className={s.group}>
      <h3>Службы</h3>
      <dl>
        <div>
          <dt>Агент Axottle</dt>
          <dd>
            <State value={n.agent} elapsed={n.heartbeat} />
          </dd>
        </div>
        {n.isRelay ? (
          <>
            <div>
              <dt>{backend || 'Ретранслятор'}</dt>
              <dd>
                <State value={n.service} elapsed={n.checked} />
              </dd>
            </div>
            <div>
              <dt>Следующий мост</dt>
              <dd>
                {n.relay?.target || 'Не назначен'}
                {n.relay?.port ? ' · TCP/' + n.relay.port : ''}
              </dd>
            </div>
          </>
        ) : (
          <>
            {(n.expectService || n.checked != null) && (
              <div>
                <dt>Remnanode</dt>
                <dd>
                  <State value={n.service} elapsed={n.checked} />
                </dd>
              </div>
            )}
            {(n.expectRW || n.snapshot != null) && (
              <div>
                <dt>Remnawave</dt>
                <dd>
                  <State value={n.rw} elapsed={n.snapshot} />
                </dd>
              </div>
            )}
          </>
        )}
      </dl>
    </div>
  );
}

function Details({ project, node: n, canView, onFlow, remember }) {
  const tab = new URLSearchParams(location.search).get('tab');
  const link =
    '/new/nodes/' + encodeURIComponent(n.id) + (['site', 'tasks'].includes(tab) ? location.search : '');
  return (
    <section id="node-details" className={s.details} aria-label={'Сведения о ' + n.name}>
      <div className={s.group}>
        <div className={s.identity}>
          <span>{n.domain || n.ip || n.name}</span>
          <a href={link} onClick={remember}>
            Карточка ноды
            <ArrowUpRight size={15} aria-hidden />
          </a>
        </div>
        <p className={s.mobileMeta}>{[n.role, roleSummary(n, canView)].filter(Boolean).join(' · ')}</p>
        {n.description && <p>{n.description}</p>}
        {n.notices.map((notice, i) => {
          const Icon = notice.tone === 'good' ? CheckCircle2 : notice.tone === 'muted' ? Info : CircleAlert;
          return (
            <p className={s.reason} key={i} data-tone={notice.tone}>
              <Icon aria-hidden size={16} />
              <span>{notice.reason}</span>
            </p>
          );
        })}
        <NodeRemoval id={n.id} project={project} />
      </div>
      <Services node={n} />
      <div className={s.group}>
        <h3>Маршруты</h3>
        {!canView ? (
          <p>Для просмотра Flow нужны права на конфиги.</p>
        ) : n.flows.length ? (
          <div className={s.links}>
            {n.flows.map((f) => (
              <button
                type="button"
                key={f.id}
                title={`Показать ноды Flow «${f.name}»`}
                onClick={() => onFlow(f)}
              >
                <Layers size={15} aria-hidden />
                {f.name || f.id}
              </button>
            ))}
          </div>
        ) : (
          <p>{n.routed ? 'Есть входы в Remnawave без привязки к Flow.' : 'Нет связанных Flow.'}</p>
        )}
      </div>
    </section>
  );
}
function NodeRecord({ project, node: n, open, toggle, onFlow, canView, remember }) {
  return (
    <li className={s.record}>
      <button
        type="button"
        className={s.row}
        onClick={toggle}
        aria-expanded={open}
        aria-controls={open ? 'node-details' : undefined}
      >
        <span className={s.name}>
          <CountryFlag code={n.code} />
          <span>
            <strong>{n.name}</strong>
            <small>{n.ip || n.domain || 'Без адреса'}</small>
          </span>
        </span>
        <span className={s.place}>
          {n.geo}
          <small>{[n.city, n.provider].filter(Boolean).join(' · ') || '—'}</small>
        </span>
        <span className={s.role}>
          {n.role}
          <small>{roleSummary(n, canView)}</small>
        </span>
        <span className={s.health}>
          <State value={n.status} />
          <small>
            {n.agent.tone === 'good'
              ? 'Агент в сети'
              : n.agent.tone === 'bad'
                ? 'Агент недоступен'
                : n.agent.label}
          </small>
        </span>
        <Load metrics={n.metrics} />
        <span className={s.age}>
          <span>Замер</span>
          {!n.fresh && n.elapsed != null && <Clock3 size={15} aria-hidden />}
          {ago(n.elapsed)}
        </span>
        {open ? (
          <ChevronUp className={s.chev} size={16} aria-hidden />
        ) : (
          <ChevronDown className={s.chev} size={16} aria-hidden />
        )}
      </button>
      {open && <Details project={project} remember={remember} node={n} canView={canView} onFlow={onFlow} />}
    </li>
  );
}

export function NodeBoard({ project, listing, saved, busy, actions, create, feedback }) {
  const { can, scope: key } = useSession();
  const { lang } = useI18n();
  const canView = can('connection_units.view');
  const { data, error, loading, refresh } = listing;
  // The return link and browser Back both restore the list for this tab.
  // Never reuse a saved search after a project, account or access change.
  function remember() {
    try {
      sessionStorage.setItem('axo.nodeListReturn', JSON.stringify({ key, view, at: Date.now() }));
    } catch {}
  }
  const [view, setView] = useState(() => {
    try {
      const prior = JSON.parse(sessionStorage.getItem('axo.nodeListReturn'));
      // Core suppresses the referrer. The link carries only an intent, never the search itself.
      const fromCard = new URLSearchParams(location.search).get('from') === 'node';
      const back = performance.getEntriesByType('navigation')[0]?.type === 'back_forward';
      if (
        prior?.key === key &&
        (fromCard || back) &&
        Date.now() - prior.at < 1800000 &&
        Object.keys(initial).every((k) => typeof prior.view?.[k] === 'string')
      )
        return prior.view;
    } catch {}
    return initial;
  });
  useEffect(() => {
    try {
      sessionStorage.removeItem('axo.nodeListReturn');
    } catch {}
  }, []);
  const [expanded, setExpanded] = useState(false);
  const rows = useMemo(
    () => (data?.items || []).filter((n) => n.project_id === project).map((n) => nodeRow(n, canView, lang)),
    [data, project, canView, lang],
  );
  const { groups, display } = useMemo(() => selectNodes(rows, view), [rows, view]);
  const searchHint = canView ? 'Нода, адрес, локация, хостер или Flow' : 'Нода, адрес, локация или хостер';
  const change = (patch) => setView((prev) => ({ ...prev, open: '', ...patch }));
  useEffect(() => {
    if (saved) setView(initial);
  }, [saved]);
  // Wait for the previous read to settle and pause in hidden tabs.
  useEffect(() => {
    if (loading || busy || error) return;
    const update = () => {
      if (!document.hidden) refresh();
    };
    const timer = setTimeout(update, 30000);
    document.addEventListener('visibilitychange', update);
    return () => {
      clearTimeout(timer);
      document.removeEventListener('visibilitychange', update);
    };
  }, [loading, busy, error, refresh, data]);
  function onFlow(flow) {
    change({ flow: flow.id, query: flow.name || flow.id, filter: 'all' });
    document.getElementById('node-search')?.focus();
  }
  return (
    <div className={s.board}>
      <header className={s.heading}>
        <h1>Ноды</h1>
        <Button
          type="button"
          className={s.more}
          variant="outline"
          size="icon"
          aria-label="Установка и обновления"
          aria-expanded={expanded}
          aria-controls="node-tools"
          onClick={() => setExpanded(!expanded)}
        >
          <Ellipsis size={18} />
        </Button>
        <div id="node-tools" className={s.actions} data-open={expanded}>
          {actions}
        </div>
        {create}
      </header>
      {feedback}
      {error ? (
        <ErrorState message={error} onRetry={refresh} />
      ) : !data ? (
        <InlineLoader />
      ) : (
        <>
          <SectionNav className={s.tabs} aria-label="Фильтр нод">
            {groups.map((g) => {
              const Icon = icons[g.id];
              return (
                <button
                  key={g.id}
                  type="button"
                  aria-pressed={view.filter === g.id}
                  onClick={() => change({ filter: g.id })}
                >
                  <Icon aria-hidden size={16} />
                  {g.label}
                  <SectionCount>{g.items.length}</SectionCount>
                </button>
              );
            })}
          </SectionNav>
          <div className={s.table}>
            <div className={s.tools}>
              <div className={s.search}>
                <Input
                  id="node-search"
                  type="search"
                  aria-label="Поиск по нодам"
                  placeholder="Нода или адрес"
                  title={searchHint}
                  aria-description={searchHint}
                  leftIcon={<Search size={16} />}
                  value={view.query}
                  onChange={(e) => change({ query: e.target.value, flow: '' })}
                />
              </div>
              <div className={s.sort}>
                <Select
                  ariaLabel="Сортировка нод"
                  value={view.order}
                  align="end"
                  minMenuWidth={218}
                  options={sorting}
                  onChange={(order) => change({ order })}
                />
              </div>
              <Button
                variant="outline"
                aria-label="Обновить ноды"
                title="Обновить"
                size="icon"
                disabled={busy || loading}
                onClick={refresh}
              >
                <RefreshCw size={16} />
              </Button>
            </div>
            {!rows.length ? (
              <div className="p-5">В этом проекте пока нет нод.</div>
            ) : !display.length ? (
              <div className="p-5">
                <p>Подходящих нод нет</p>
                <Button variant="outline" className="mt-3" onClick={() => setView(initial)}>
                  Сбросить фильтры
                </Button>
              </div>
            ) : (
              <>
                <div className={s.head}>
                  <span>Нода</span>
                  <span>Локация и хостер</span>
                  <span>Роль</span>
                  <span>Состояние</span>
                  <div className={s.load}>
                    {resources.map(({ name, key }) => (
                      <button
                        key={key}
                        type="button"
                        aria-pressed={view.order === key}
                        title={'Сначала наибольшая нагрузка · ' + name}
                        onClick={() => change({ order: view.order === key ? 'issues' : key })}
                      >
                        {name}
                        {view.order === key && <ArrowDown size={14} aria-hidden />}
                      </button>
                    ))}
                  </div>
                  <span>Замер</span>
                </div>
                <ul aria-label="Список нод" aria-busy={loading}>
                  {display.map((n) => (
                    <NodeRecord
                      key={n.id}
                      project={project}
                      node={n}
                      canView={canView}
                      open={view.open === n.id}
                      toggle={() => change({ open: view.open === n.id ? '' : n.id })}
                      remember={remember}
                      onFlow={onFlow}
                    />
                  ))}
                </ul>
              </>
            )}
          </div>
        </>
      )}
    </div>
  );
}
