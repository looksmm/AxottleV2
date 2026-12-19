'use client';
import React, { useEffect, useMemo, useRef, useState } from 'react';
import { RefreshCw, Search, Workflow } from 'lucide-react';
import { pollVisible } from '../operations/poll.cjs';
import { request } from '@/lib/api';
import { useResource, useSession } from '@/lib/state';
import { Button } from '../button';
import { Input } from '../input';
import { ErrorState, InlineLoader } from '../state';
import { CountryFlag } from './node-visuals';
import { ConfigHeader } from './config-header';
import { FlowDetails, PoolDetails, Meter, Indicator, Links, Scheme } from './config-details';
import {
  checks,
  directory,
  findRows,
  filters,
  memberState,
  metric,
  poolMemberState,
  result,
  strategies,
  visiblePools,
} from './config-model.mjs';
import s from './configs.module.css';

const columns = {
  flows: ['Flow', 'Порты входов', 'Пулы', 'Состояние', 'Задержка', ''],
  pools: ['Пул', 'Серверы', 'Балансировка', 'Используется', ''],
  overview: ['Flow', ...Object.values(checks)],
};
const emptyView = { query: '', chip: 'Все', selected: '' };

// Keep browsing context per project and section. A direct link always
// reveals its target, even if an old search would otherwise hide the row.
function useView(key, loaded, savedRevision) {
  const [view, set] = useState(null);
  const restore = useRef(false);
  const position = useRef(null);
  useEffect(() => {
    if (savedRevision > 0) set(emptyView);
  }, [savedRevision]);
  useEffect(() => {
    const capture = () => {
      try {
        sessionStorage.setItem(key + '.position', String(window.scrollY));
      } catch {}
    };
    window.addEventListener('pagehide', capture);
    return () => window.removeEventListener('pagehide', capture);
  }, [key]);
  useEffect(() => {
    let saved = null;
    try {
      saved = JSON.parse(sessionStorage.getItem(key));
    } catch {}
    const url = new URL(location.href);
    const target = url.searchParams.get('show');
    if (target) {
      url.searchParams.delete('show');
      history.replaceState(history.state, '', url);
    }
    if (!target) {
      try {
        position.current = sessionStorage.getItem(key + '.position');
        sessionStorage.removeItem(key + '.position');
      } catch {}
    }
    restore.current = true;
    set(
      target
        ? { ...emptyView, selected: target }
        : {
            query: typeof saved?.query === 'string' ? saved.query : '',
            chip: Object.hasOwn(filters, saved?.chip) ? saved.chip : 'Все',
            selected: typeof saved?.selected === 'string' ? saved.selected : '',
          },
    );
  }, [key]);
  useEffect(() => {
    if (!view) return;
    try {
      sessionStorage.setItem(key, JSON.stringify(view));
    } catch {}
    if (loaded && restore.current) {
      const frame = requestAnimationFrame(() => {
        restore.current = false;
        if (position.current !== null) window.scrollTo(0, Number(position.current));
        else if (view.selected)
          document.getElementById('config-' + view.selected)?.scrollIntoView({ block: 'start' });
      });
      return () => cancelAnimationFrame(frame);
    }
  }, [view, key, loaded]);
  return [view || emptyView, (patch) => set({ ...view, selected: '', ...patch })];
}

function RowName({ row, expanded, toggle }) {
  const flag = row.name.match(/^\p{Regional_Indicator}{2}/u)?.[0];
  return (
    <button type="button" className={s.name} aria-expanded={expanded} onClick={toggle}>
      {flag ? <CountryFlag emoji={flag} /> : <Workflow size={19} aria-hidden />}
      <span>
        {flag ? row.name.slice(flag.length).trim() || row.name : row.name}
        {row.draft && row.active_version_id && <small>Есть черновик</small>}
      </span>
    </button>
  );
}
function RowCells({ row, tab, toggle, poolsReady }) {
  if (tab === 'pools')
    return (
      <>
        <Meter values={row.members.map(poolMemberState)} label="Серверы в сети" />
        <span className={s.policy}>
          {strategies[row.policy?.strategy] || row.policy?.strategy || 'Не задана'}
        </span>
        <span className={s.usage}>
          {row.flow_usage_count} Flow
          {row.balancer_usage_count > 0 && <small>Балансировщиков {row.balancer_usage_count}</small>}
        </span>
        <Scheme pool row={row} />
      </>
    );
  if (tab === 'overview')
    return Object.entries(checks).map(([k, label]) => {
      const [tone, text] = result(row.cells?.[k]);
      return (
        <button
          key={k}
          type="button"
          className={s.test}
          title={label + ' · ' + text}
          aria-label={label + ' · ' + text}
          onClick={toggle}
        >
          <small>{label}</small>
          <span data-tone={tone}>{text}</span>
        </button>
      );
    });
  return (
    <>
      <Meter values={row.entries.map(memberState)} label="Входы с подтверждёнными портами" />
      <Links items={poolsReady ? visiblePools(row) : null} pool />
      <Indicator info={row.statusInfo} />
      <span
        className={s.latency}
        title={
          row.cells?.latency?.p95_latency_ms
            ? 'P95 успешных проверок туннеля за 24 часа после применения · последний замер ' +
              new Date(row.cells.latency.observed_at).toLocaleString('ru-RU')
            : 'Нет актуальной задержки'
        }
      >
        {metric(row.cells?.latency)}
      </span>
      <Scheme row={row} />
    </>
  );
}

export function ConfigBoard({ project, tab, listing, saved, create, feedback, actions }) {
  const pool = tab === 'pools',
    overview = tab === 'overview';
  const { can, scope } = useSession();
  const health = can('health.view') || can('health.manage');
  const related = useResource(pool ? 'connection-units' : 'node-groups?view=directory');
  const flowList = pool ? related : listing,
    poolList = pool ? listing : related;
  const verify = useResource(pool ? null : 'connection-units/verification');
  const analytics = useResource(!pool && health ? 'health/connection-units/analytics' : null);
  const [pending, setPending] = useState(false),
    [queue, report] = useState(''),
    [problem, fail] = useState('');
  const busy = pending || [listing, related, verify, analytics].some((x) => x.loading);
  const [now, tick] = useState(Date.now);
  const poll = useRef(null);
  poll.current = () => {
    if (!busy) reload();
  };
  useEffect(() => {
    if (pool) return;
    const stop = pollVisible(async (first) => {
      tick(Date.now());
      if (!first) poll.current();
    }, 60000);
    const timer = setInterval(() => {
      if (!document.hidden) tick(Date.now());
    }, 10000);
    return () => {
      stop();
      clearInterval(timer);
    };
  }, [pool, project, tab]);
  const stamp = analytics.data?.generated_at;
  const stale = !pool && health && !!(analytics.error || (stamp && now - Date.parse(stamp) > 120000));
  const model = useMemo(
    () =>
      directory(
        project,
        flowList.error ? [] : flowList.data?.items || [],
        poolList.error ? [] : poolList.data?.items || [],
        verify.error ? [] : verify.data?.flows || [],
        analytics.error ? [] : analytics.data?.items || [],
        now,
        stale,
      ),
    [
      project,
      flowList.data,
      poolList.data,
      verify.data,
      analytics.data,
      flowList.error,
      poolList.error,
      verify.error,
      analytics.error,
      now,
      stale,
    ],
  );
  const [{ chip, query, selected }, change] = useView(
    'axo.configs.' + scope + '.' + tab,
    !busy && !!listing.data,
    saved,
  );
  const matching = findRows(pool ? model.pools : model.flows, query);
  const rows = pool ? matching : matching.filter(filters[chip]);
  function reload() {
    listing.refresh();
    related.refresh();
    if (!pool) {
      verify.refresh();
      if (health) analytics.refresh();
    }
  }
  async function inspect() {
    if (busy) return;
    setPending(true);
    fail('');
    report('');
    try {
      const res = await request('connection-units/verification', { project, method: 'POST', body: {} });
      report(
        'Поставлено в очередь ' +
          res.queued +
          ' · ожидается ' +
          res.waiting +
          '. Обновите результаты после выполнения.',
      );
      reload();
    } catch (e) {
      fail(e.message);
    } finally {
      setPending(false);
    }
  }
  return (
    <div className={s.board}>
      <ConfigHeader
        active={tab}
        counts={{
          flows: flowList.data && !flowList.error ? model.flows.length : undefined,
          pools: poolList.data && !poolList.error ? model.pools.length : undefined,
        }}
      >
        {create}
        {overview && verify.data?.can_check && can('nodes.operate') && (
          <Button disabled={busy} onClick={inspect}>
            Проверить активные входы
          </Button>
        )}
      </ConfigHeader>
      <div className={s.panel}>
        <div className={s.tools}>
          {!pool && (
            <div className={s.filters} role="group" aria-label="Состояние Flow">
              {Object.entries(filters).map(([label, predicate]) => (
                <button
                  type="button"
                  aria-pressed={chip === label}
                  key={label}
                  onClick={() => change({ chip: label })}
                >
                  {label}
                  <span>{matching.filter(predicate).length}</span>
                </button>
              ))}
            </div>
          )}
          <div className={s.search}>
            <Input
              type="search"
              value={query}
              aria-label="Поиск"
              placeholder="Поиск по Flow, ноде или пулу"
              leftIcon={<Search size={16} />}
              onChange={(e) => change({ query: e.target.value })}
            />
            <Button
              size="icon"
              variant="outline"
              aria-label="Обновить"
              title="Обновить"
              disabled={busy}
              onClick={reload}
            >
              <RefreshCw size={16} />
            </Button>
          </div>
        </div>
        {feedback}
        {problem && <p role="alert">{problem}</p>}
        {queue && <p role="status">{queue}</p>}
        {related.error && (
          <p role="alert">
            Связи с {pool ? 'Flow' : 'пулами'} недоступны. {related.error}
          </p>
        )}
        {!pool && verify.error && <p role="alert">Проверки портов недоступны. {verify.error}</p>}
        {!pool && analytics.error && <p role="alert">Аналитика недоступна. {analytics.error}</p>}
        {!pool && health && (stamp || stale) && (
          <p className="text-sm" role="status">
            {stale ? 'Сводка устарела. ' : ''}
            {stamp && 'Последний срез · ' + new Date(stamp).toLocaleTimeString('ru-RU')}
          </p>
        )}
        {overview && !health && (
          <p>
            Для расширенной диагностики нужны права на просмотр доступности. Откройте строку для проверки
            входов.
          </p>
        )}
        {listing.error ? (
          <ErrorState message={listing.error} onRetry={reload} />
        ) : !listing.data ? (
          <InlineLoader />
        ) : !rows.length ? (
          <div className="p-5">
            {query || chip !== 'Все' ? (
              <>
                Ничего не найдено.{' '}
                <Button variant="ghost" onClick={() => change(emptyView)}>
                  Сбросить фильтры
                </Button>
              </>
            ) : (
              'В этом проекте пока нет ' + (pool ? 'пулов.' : 'Flow.')
            )}
          </div>
        ) : (
          <div className={s.table} data-tab={tab}>
            <div className={s.head}>
              {columns[tab].map((label) => (
                <span key={label}>{label}</span>
              ))}
            </div>
            {rows.map((row) => {
              const expanded = selected === row.id;
              const toggle = () => change({ selected: expanded ? '' : row.id });
              return (
                <section className={s.entry} key={row.id} data-open={expanded} id={'config-' + row.id}>
                  <div
                    className={s.row}
                    onClick={(event) => {
                      if (!event.target.closest('button,a') && !window.getSelection()?.toString()) toggle();
                    }}
                  >
                    <RowName row={row} expanded={expanded} toggle={toggle} />
                    <RowCells
                      tab={tab}
                      row={row}
                      toggle={toggle}
                      poolsReady={!!poolList.data && !poolList.error}
                    />
                  </div>
                  {expanded && (
                    <div className={s.detail}>
                      {row.description && <p>{row.description}</p>}
                      {pool ? <PoolDetails row={row} /> : <FlowDetails row={row} health={health} />}
                      <div className={s.actions}>
                        <Scheme row={row} pool={pool} full overview={overview} />
                        {actions(row)}
                      </div>
                      <button className={s.collapse} onClick={toggle}>
                        Свернуть
                      </button>
                    </div>
                  )}
                </section>
              );
            })}
          </div>
        )}
      </div>
    </div>
  );
}
