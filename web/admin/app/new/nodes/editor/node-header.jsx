'use client';
import { canReadAvailability } from '@/components/new/operations/availability.cjs';
import { CountryFlag } from '@/components/new/workspace/node-visuals';
import { SectionNav } from '@/components/new/section-nav';
import React, { useEffect, useRef, useState } from 'react';
import {
  Activity,
  ArrowLeft,
  ArrowUpRight,
  ChartLine,
  ChevronDown,
  ClipboardList,
  Cloud,
  Copy,
  FileClock,
  Globe2,
  Info,
  LayoutDashboard,
  MonitorDot,
  Network,
  PanelTop,
  RefreshCw,
  Search,
  ServerCog,
  ShieldCheck,
  Waypoints,
  Check,
} from 'lucide-react';
import { Button } from '@/components/new/button';
import { Input } from '@/components/new/input';
import { Dialog } from '@/components/new/dialog';
import { NodeRemoval } from '@/components/new/workspace/node-removal';
import { ago } from '@/components/new/workspace/node-model.mjs';
import s from './detail.module.css';
const definitions = [
  ['overview', 'Обзор', LayoutDashboard],
  ['monitoring', 'Доступность', Activity],
  ['metrics', 'Нагрузка', ChartLine],
  ['services', 'Службы', ServerCog],
  ['network', 'Сеть', Globe2],
  ['domains', 'Домены и TLS', ShieldCheck],
  ['events', 'События', FileClock],
  ['agent', 'Агент', MonitorDot],
  ['tasks', 'Задачи', ClipboardList],
  ['site', 'SelfSteal', PanelTop],
  ['warp', 'WARP', Cloud],
  ['relay', 'Ретранслятор', Waypoints],
];
export function sections(can, node) {
  return definitions.filter(
    ([key]) =>
      ({
        monitoring: canReadAvailability(can),
        site: can('selfsteal.view') || can('selfsteal.manage'),
        relay: node?.node_type === 'relay' && can('nodes.operate') && can('nodes.edit'),
      })[key] !== false,
  );
}
function CopyValue({ value }) {
  const [done, set] = useState(false);
  useEffect(() => {
    if (done) {
      const t = setTimeout(() => set(false), 1600);
      return () => clearTimeout(t);
    }
  }, [done]);
  if (!value) return null;
  return (
    <button
      type="button"
      aria-label={'Скопировать ' + value}
      onClick={async (e) => {
        const el = e.currentTarget;
        try {
          await navigator.clipboard.writeText(value);
          set(true);
        } catch {
          const r = document.createRange();
          r.selectNodeContents(el);
          window.getSelection()?.removeAllRanges();
          window.getSelection()?.addRange(r);
        }
      }}
    >
      <span title={value}>{value}</span>
      {done ? <Check size={14} /> : <Copy size={14} />}
    </button>
  );
}
export function Pair({ label, children }) {
  return (
    <div className={s.kv}>
      <span>{label}</span>
      <span>{children || '—'}</span>
    </div>
  );
}
export function Host({ node: n, row }) {
  const m = row.directory?.metrics;
  const up = n.fresh && m?.uptime > 0 ? ago(m.uptime) : null;
  return (
    <>
      <Pair label="Название">{n.name}</Pair>
      <Pair label="IP">{n.ip}</Pair>
      <Pair label="Домен">{n.domain}</Pair>
      <Pair label="Расположение">{[n.geo, n.city, n.provider].filter(Boolean).join(' · ')}</Pair>
      <Pair label="Роль">{n.role}</Pair>
      <Pair label="Система">
        {[row.os_distro || row.os_family, row.os_version, row.arch].filter(Boolean).join(' ')}
      </Pair>
      <Pair label="Время работы">{up}</Pair>
      <Pair label="Версия агента">{row.agent_version}</Pair>
      <Pair label="Связь с агентом">{n.heartbeat != null ? ago(n.heartbeat) + ' назад' : n.agent.label}</Pair>
      <Pair label="Нагрузка">{n.elapsed != null ? ago(n.elapsed) + ' назад' : 'Нет замера'}</Pair>
    </>
  );
}
function Route({ entry, pool }) {
  const prefix = pool ? 'node-groups' : 'connection-units';
  return (
    <a className={s.route} href={'/new/' + prefix + '?show=' + encodeURIComponent(entry.id)}>
      {entry.name || entry.id}
      {entry.drained ? ' · Выведена' : entry.enabled === false ? ' · Отключена' : ''}
      <ArrowUpRight aria-hidden size={14} />
    </a>
  );
}
export function Routes({ node: n, row }) {
  return (
    <>
      {n.isRelay && (
        <Pair label="Мост">
          {n.relay?.target}
          {n.relay?.port ? ' · TCP/' + n.relay.port : ''}
        </Pair>
      )}
      <div className={s.routeList}>
        {n.flows.length ? (
          n.flows.map((f) => <Route key={f.id} entry={f} />)
        ) : (
          <small>Нет связанных Flow</small>
        )}
      </div>
      <Pair label="Пулы">
        {row.memberships?.length ? (
          <span className={s.routeList}>
            {row.memberships.map((p) => (
              <Route entry={p} pool key={p.id} />
            ))}
          </span>
        ) : null}
      </Pair>
      <Pair label="Роль">{n.role}</Pair>
    </>
  );
}
function NodeList({ api, id, project }) {
  const [list, set] = useState(null),
    [query, search] = useState('');
  useEffect(() => {
    let live = true;
    api
      .get('/nodes')
      .then((data) => {
        if (live) set((data.items || []).filter((n) => n.project_id === project));
      })
      .catch(() => {
        if (live) set(false);
      });
    return () => {
      live = false;
    };
  }, [api, project]);
  if (!list) return <p>{list === null ? 'Загружаем ноды…' : 'Список недоступен'}</p>;
  const matches = list.filter((n) =>
    [n.name, n.display_name, n.ip, n.domain, n.city]
      .join(' ')
      .toLowerCase()
      .includes(query.trim().toLowerCase()),
  );
  return (
    <>
      <Input
        type="search"
        aria-label="Поиск по нодам"
        placeholder="Имя, адрес или город"
        value={query}
        onChange={(e) => search(e.target.value)}
        leftIcon={<Search size={16} />}
      />
      {matches.length ? (
        matches.map((n) => (
          <a
            key={n.id}
            className={s.option}
            href={'/new/nodes/' + encodeURIComponent(n.id)}
            aria-current={n.id === id ? 'page' : undefined}
          >
            <CountryFlag width={32} code={String(n.country_code || '').toLowerCase()} />
            <span className={s.optionText}>
              <span title={n.display_name || n.name}>{n.display_name || n.name}</span>
              <small>
                {n.ip}
                {n.city && <span title={n.city}>{n.city}</span>}
              </small>
            </span>
            {n.id === id && <Check size={16} />}
          </a>
        ))
      ) : (
        <p className={s.empty}>Нод не найдено</p>
      )}
    </>
  );
}
export function NodeHeader({ node: n, row, items, active, navigate, refresh, api, project, canView }) {
  const [modal, open] = useState(''),
    [width, measure] = useState(0);
  const nav = useRef(null);
  useEffect(() => {
    const observer = new ResizeObserver(([e]) => measure(e.contentRect.width));
    observer.observe(nav.current);
    return () => observer.disconnect();
  }, []);
  const count =
    width >= 1024 ? 7 : width >= 808 ? 6 : width >= 640 ? 5 : width >= 480 ? 4 : width >= 342 ? 3 : 2;
  const visible = items.slice(0, count);
  if (!visible.some(([k]) => k === active)) visible[visible.length - 1] = items.find(([k]) => k === active);
  const select = (k) => {
    open('');
    navigate(k);
    requestAnimationFrame(() =>
      nav.current?.querySelector('[aria-selected=true]')?.focus({ preventScroll: true }),
    );
  };
  const place = [n.geo, n.city].filter(Boolean).join(', ');
  const suffix = n.name.length <= 28 ? ' · ' + n.name : '';
  const titles = {
    nodes: 'Ноды',
    more: 'Разделы ноды',
    routes: 'Маршруты' + suffix,
    info: 'О ноде' + suffix,
  };
  function onKey(e) {
    const i = visible.findIndex(([k]) => k === active);
    const target = {
      ArrowRight: (i + 1) % visible.length,
      ArrowLeft: (i + visible.length - 1) % visible.length,
      Home: 0,
      End: visible.length - 1,
    }[e.key];
    if (target != null) {
      e.preventDefault();
      select(visible[target][0]);
    }
  }
  return (
    <>
      <div className={s.top}>
        <a href="/new/nodes?from=node">
          <ArrowLeft size={16} />
          Ноды
        </a>
        <button onClick={refresh} type="button" aria-label="Обновить ноду" title="Обновить">
          {row.directory?.as_of &&
            new Date(row.directory.as_of).toLocaleString('ru-RU', {
              day: 'numeric',
              month: 'short',
              hour: '2-digit',
              minute: '2-digit',
            })}
          <RefreshCw size={16} />
        </button>
      </div>
      <div className={s.heading}>
        <div className={s.title}>
          <h1>
            <button onClick={() => open('nodes')} aria-label={'Выбрать ноду, сейчас ' + n.name}>
              <CountryFlag width={32} code={n.code} />
              <span title={n.name}>{n.name}</span>
              <ChevronDown size={18} />
            </button>
          </h1>
          <span>{n.role}</span>
        </div>
        <div className={s.sub}>
          {place && (
            <span>
              <span title={place}>{place}</span>
            </span>
          )}
          {n.provider && (
            <span>
              <span title={n.provider}>{n.provider}</span>
            </span>
          )}
          <CopyValue value={n.ip} />
          <CopyValue value={n.domain} />
        </div>
        <div className={s.actions}>
          {canView && (
            <Button variant="outline" onClick={() => open('routes')}>
              <Network size={16} />
              {n.flows.length} Flow
              <ChevronDown size={16} />
            </Button>
          )}
          <Button aria-label="О ноде" variant="outline" size="icon" onClick={() => open('info')}>
            <Info size={16} />
          </Button>
          <NodeRemoval id={n.id} project={project} compact />
        </div>
      </div>
      <div className={s.nav} ref={nav}>
        <SectionNav role="tablist" aria-label="Разделы ноды" onKeyDown={onKey}>
          {visible.map(([k, label, Icon]) => (
            <button
              type="button"
              key={k}
              role="tab"
              tabIndex={active === k ? 0 : -1}
              aria-selected={active === k}
              onClick={() => select(k)}
            >
              <Icon size={16} aria-hidden />
              {label}
            </button>
          ))}
        </SectionNav>
        <button className={s.more} onClick={() => open('more')} aria-label="Все разделы">
          Ещё <ChevronDown size={16} />
        </button>
      </div>
      <Dialog open={!!modal} title={titles[modal]} onClose={() => open('')}>
        <div className={s.modal}>
          {modal === 'more' &&
            items.map(([k, label, Icon]) => (
              <button className={s.option} key={k} onClick={() => select(k)}>
                <Icon size={16} />
                {label}
                {k === active && <Check size={16} />}
              </button>
            ))}
          {modal === 'nodes' && <NodeList api={api} id={n.id} project={project} />}
          {modal === 'info' && <Host row={row} node={n} />}
          {modal === 'routes' && canView && <Routes row={row} node={n} />}
        </div>
      </Dialog>
    </>
  );
}
