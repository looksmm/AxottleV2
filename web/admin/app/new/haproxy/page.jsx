'use client';
import React, { useEffect, useRef, useState } from 'react';
import { ChevronRight, Globe, Plus, Server, Network, RefreshCw, Pencil, ArrowUpRight } from 'lucide-react';
import { ConfigHeader } from '@/components/new/workspace/config-header';
import { Indicator } from '@/components/new/workspace/config-details';
import { useSession } from '@/lib/state';
import { Button } from '@/components/new/button';
import { Card } from '@/components/new/card';
import { useProjectAPI } from '@/components/new/operations/host';
import {
  sections,
  keyFor,
  paths,
  readDirectory,
  connections,
  listenersOf,
  membersOf,
  portOf,
  linkStatus,
  proxyMeasurement,
} from './resources.mjs';
import { ResourceForm } from './resource-form';
import s from './resources.module.css';

const icons = { instance: Server, pool: Network, proxy: Globe };
const labels = {
  resources: 'HAProxy',
  proxies: 'прокси',
  groups: 'группы прокси',
  nodes: 'ноды',
  usage: 'связи с Flow',
};
export default function Page() {
  const { project, can } = useSession();
  if (!project || !can('connection_units.edit'))
    return <p>Для управления ресурсами нужно право редактирования Flow.</p>;
  const nodes = can('nodes.view'),
    operate = can('nodes.operate');
  return (
    <Park
      key={[project.id, nodes, operate].join('/')}
      project={project.id}
      nodes={nodes}
      operate={operate}
      view={can('connection_units.view')}
    />
  );
}

function Park({ project, nodes, operate, view }) {
  const api = useProjectAPI(project);
  const [data, setData] = useState(null),
    [selection, select] = useState(''),
    [form, edit] = useState(null);
  const [reading, loading] = useState(true),
    [checking, check] = useState(''),
    [error, fail] = useState('');
  const sequence = useRef(0);
  async function reload() {
    const rev = ++sequence.current;
    loading(true);
    fail('');
    const next = await readDirectory(api, project, nodes);
    if (rev !== sequence.current) return;
    setData(next);
    loading(false);
  }
  useEffect(() => {
    select(new URLSearchParams(location.search).get('resource') || '');
    reload();
    return () => {
      ++sequence.current;
    };
  }, [api]);
  function choose(item) {
    const key = keyFor(item);
    const url = new URL(location.href);
    url.searchParams.set('resource', key);
    history.replaceState(history.state, '', url);
    select(key);
    fail('');
  }
  async function saved(item) {
    edit(null);
    choose(item);
    await reload();
  }
  async function probe(item) {
    check(keyFor(item));
    fail('');
    try {
      await api.post(paths.proxies + '/' + encodeURIComponent(item.id) + '/check', {});
      await reload();
    } catch (e) {
      if (e.name !== 'AbortError') fail(e.message);
    } finally {
      check('');
    }
  }
  const busy = reading || !!checking;
  const groups = sections.map((section) => ({
    ...section,
    items:
      section.kind === 'proxy'
        ? data?.proxies || []
        : data?.resources.filter((r) => r.kind === section.kind) || [],
  }));
  const all = groups.flatMap((g) => g.items);
  const current = selection ? all.find((item) => keyFor(item) === selection) : all[0];
  function allowed(kind) {
    if (kind === 'proxy') return !data.errors.proxies;
    return nodes && operate && !data.errors.resources && !data.errors.nodes;
  }
  return (
    <div className="space-y-4">
      <ConfigHeader active="resources">
        <Button variant="outline" leftIcon={<RefreshCw size={15} />} disabled={busy} onClick={reload}>
          Обновить
        </Button>
      </ConfigHeader>
      {error && <p role="alert">{error}</p>}
      {data && Object.keys(data.errors).length > 0 && (
        <p role="alert" className={s.warn}>
          Не удалось загрузить{' '}
          {Object.keys(data.errors)
            .map((k) => labels[k])
            .join(', ')}
          . Обновите список.
        </p>
      )}
      {!data ? (
        <p role="status">Загружаем ресурсы…</p>
      ) : (
        <div className={s.board} aria-busy={reading}>
          <div className={s.split}>
            <nav aria-label="Ресурсы" className={s.list}>
              {groups.map(({ kind, label, title, items }) => {
                const Icon = icons[kind];
                const available = !data.errors[kind === 'proxy' ? 'proxies' : 'resources'];
                const create = allowed(kind);
                return (
                  <section key={kind}>
                    <div className={s.category}>
                      <h2>{title}</h2>
                      {create && (
                        <Button
                          aria-label={'Добавить · ' + label}
                          variant="ghost"
                          size="icon"
                          disabled={busy}
                          onClick={() => edit({ kind })}
                        >
                          <Plus size={16} aria-hidden />
                        </Button>
                      )}
                    </div>
                    <div className={s.options}>
                      {!items.length && <small>{available ? 'Пока нет записей' : 'Нет данных'}</small>}
                      {items.map((item) => (
                        <button
                          type="button"
                          className={s.option}
                          key={item.id}
                          aria-pressed={current === item}
                          onClick={() => choose(item)}
                        >
                          <Icon size={16} aria-hidden />
                          <span>{item.name}</span>
                          {item.enabled === false && <small>Откл.</small>}
                          {current === item && <ChevronRight size={15} aria-hidden />}
                        </button>
                      ))}
                    </div>
                  </section>
                );
              })}
            </nav>
            {current ? (
              <Inspector
                {...{ data, item: current, choose, view, operate, busy, probe, checking }}
                onEdit={allowed(current.kind) ? () => edit(current) : null}
              />
            ) : (
              <Card>
                <h2 className="font-semibold">
                  {selection ? 'Выбранный ресурс недоступен' : 'Нет выбранного ресурса'}
                </h2>
                <p className={s.muted}>
                  {all.length
                    ? 'Выберите запись из списка.'
                    : Object.keys(data.errors).length
                      ? 'Часть данных недоступна. Обновите список.'
                      : operate && nodes
                        ? 'Добавьте сервер HAProxy или внешний прокси кнопкой «+» у нужного раздела.'
                        : 'Добавьте внешний прокси кнопкой «+».'}
                </p>
              </Card>
            )}
          </div>
          {form && (
            <ResourceForm
              {...{ data, api, item: form, saved }}
              close={() => edit(null)}
              onGroupCreated={(group) => setData((d) => ({ ...d, groups: [...d.groups, group] }))}
            />
          )}
        </div>
      )}
    </div>
  );
}

function Inspector({ data, item, choose, view, onEdit, operate, busy, probe, checking }) {
  const kind = item.kind,
    Icon = icons[kind],
    label = sections.find((g) => g.kind === kind).label;
  const instance = item.spec?.instance;
  const proxy = kind === 'proxy';
  const related = connections(item, data.resources);
  const nodes = data.nodes.find((n) => n.id === instance?.node_id);
  const group = data.groups.find((g) => g.id === item.group_id);
  const links = data.usage.filter((l) => l.resource === keyFor(item));
  const listeners = listenersOf(item);
  const subtitle = instance
    ? [nodes?.name, instance.address].filter(Boolean).join(' · ')
    : proxy
      ? (item.proxy_type === 'socks' ? 'SOCKS5' : 'HTTP') + ' · ' + item.address + ' · ' + item.port
      : 'Участников ' + membersOf(item).length + ' · ' + (item.spec.pool.balance || 'leastconn');
  return (
    <section className={s.details} aria-label="Сведения о ресурсе">
      <header className={s.title}>
        <span className={s.icon}>
          <Icon size={21} aria-hidden />
        </span>
        <div>
          <h2>{item.name}</h2>
          <p>
            {label} · {subtitle}
          </p>
        </div>
        {onEdit && (
          <Button
            disabled={busy}
            size="sm"
            variant="outline"
            leftIcon={<Pencil size={14} />}
            onClick={onEdit}
          >
            Изменить
          </Button>
        )}
      </header>
      <div className={s.main}>
        {proxy ? (
          <div>
            <h3>{!item.group_id ? 'Без группы' : group ? 'Группа · ' + group.name : 'Группа недоступна'}</h3>
            <div className={s.measure}>
              <Indicator info={proxyMeasurement(item)} />
              {item.last_checked_at && item.enabled && item.health_status !== 'unknown' && (
                <small>С панели · {new Date(item.last_checked_at).toLocaleString('ru-RU')}</small>
              )}
              {operate && item.enabled && (
                <Button size="sm" variant="outline" disabled={busy} onClick={() => probe(item)}>
                  {checking === keyFor(item) ? 'Проверяем…' : 'Проверить с панели'}
                </Button>
              )}
            </div>
          </div>
        ) : (
          <>
            {instance && (
              <div>
                <h3>Порты TCP</h3>
                <div className={s.ports}>
                  {listeners.map((l) => (
                    <span key={l.id}>
                      {portOf(l)}
                      <small>
                        {l.bind_address || '0.0.0.0'}
                        {l.max_connections > 0 ? ' · лимит ' + l.max_connections : ''}
                      </small>
                    </span>
                  ))}
                </div>
              </div>
            )}
            <div>
              <h3>{instance ? 'Пулы HAProxy' : 'Участники пула'}</h3>
              {related.length === 0 && (
                <p className={s.muted}>{instance ? 'В пулы HAProxy не входит.' : 'В пуле нет серверов.'}</p>
              )}
              <div className={s.related}>
                {related.map(({ item: target, port, member }, i) => {
                  const title = target?.name || 'Сервер недоступен';
                  const Target = target ? icons[target.kind] : Server;
                  return (
                    <button type="button" key={i} disabled={!target} onClick={() => choose(target)}>
                      <Target size={16} aria-hidden />
                      <span>{title}</span>
                      <small>
                        {!port ? 'Порт недоступен' : 'TCP ' + port}
                        {member.backup ? ' · резерв' : ''}
                      </small>
                      <ArrowUpRight size={15} aria-hidden />
                    </button>
                  );
                })}
              </div>
            </div>
          </>
        )}
        <div>
          <h3>Связанные Flow</h3>
          {data.errors.usage ? (
            <p className={s.warn}>Связи не проверены.</p>
          ) : links.length === 0 ? (
            <p className={s.muted}>Связей с текущими версиями Flow не найдено.</p>
          ) : (
            links.map((link) => {
              const Row = view ? 'a' : 'div';
              return (
                <Row
                  className={s.flow}
                  key={link.flow_id}
                  href={
                    view
                      ? '/new/connection-units/' +
                        encodeURIComponent(link.flow_id) +
                        '?from=resources&resource=' +
                        encodeURIComponent(keyFor(item))
                      : undefined
                  }
                >
                  <span>{link.name}</span>
                  <Indicator info={linkStatus(link)} />
                  {view && <ChevronRight size={16} aria-hidden />}
                </Row>
              );
            })
          )}
          {links.some((l) => l.unverified || l.pending) && (
            <p className={s.muted}>
              Для части связей нет подтверждённого плана. Сверьте результат применения в Flow.
            </p>
          )}
        </div>
      </div>
    </section>
  );
}
