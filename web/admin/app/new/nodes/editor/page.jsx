'use client';
import React, { useEffect, useState } from 'react';
import { useSession } from '@/lib/state';
import { useI18n } from '@/lib/i18n';
import { Button } from '@/components/new/button';
import { Card } from '@/components/new/card';
import { Input, FormField as Field } from '@/components/new/input';
import { Dialog as Modal } from '@/components/new/dialog';
import { Select } from '@/components/new/select';
import { Services, Warp } from '@/components/new/operations/services';
import { createRelayService } from '@/components/new/relay-service';
import { Operations, Tabs, useProjectAPI } from '@/components/new/operations/host';
const Relay = createRelayService({ Button, Input, Field, Modal, Select, useLocale: useI18n });
const path = {
  warp: 'agent/tasks',
  agent: 'agent',
  tasks: 'agent/tasks',
  domains: 'domains',
  services: 'agent/services',
  network: 'network',
  site: 'selfsteal',
  events: 'events',
};
const tabs = {
  warp: 'WARP',
  agent: 'Агент',
  tasks: 'Задачи',
  domains: 'Домены и TLS',
  network: 'Сеть',
  services: 'Службы',
  site: 'SelfSteal',
  relay: 'Ретранслятор',
  events: 'События',
  monitoring: 'Доступность',
};
export default function Page() {
  const { project, can } = useSession();
  const [id, select] = useState('');
  useEffect(() => select(location.pathname.split('/').filter(Boolean).pop()), []);
  if (!project || !id || !can('nodes.view')) return <p>Выберите доступный проект</p>;
  return <NodePage key={project.id + id} project={project.id} id={id} can={can} />;
}
function NodePage({ project, id, can }) {
  const api = useProjectAPI(project),
    base = '/nodes/' + id;
  const [node, show] = useState(null),
    [tab, go] = useState(new URLSearchParams(location.search).get('tab') || 'agent'),
    [data, set] = useState(null),
    [error, fail] = useState(''),
    [busy, lock] = useState(false),
    [note, report] = useState(''),
    [template, select] = useState(''),
    [refresh, reload] = useState(0);
  const edit = can('nodes.operate');
  const roles = {
    relay: edit,
    monitoring: can('health.view') || can('health.manage'),
    site: can('selfsteal.view') || can('selfsteal.manage'),
  };
  const items = Object.entries(tabs)
    .filter(([k]) => roles[k] !== false)
    .map(([value, label]) => ({ value, label }));
  const active = items.some((i) => i.value === tab) ? tab : 'agent';
  useEffect(() => {
    let live = true,
      t;
    fail('');
    set(null);
    async function read() {
      try {
        const n = await api.get(base);
        if (!live) return;
        show(n);
        const r = path[active] ? await api.get(base + '/' + path[active]) : {};
        if (active === 'site' && can('selfsteal.manage'))
          r.templates = (await api.get('/decoy/templates')).templates;
        if (!live) return;
        set(r);
        if (
          ['tasks', 'warp'].includes(active) &&
          r.tasks?.some((t) => ['pending', 'running', 'leased'].includes(t.status))
        )
          t = setTimeout(read, 5000);
      } catch (e) {
        if (live) fail(e.message);
      }
    }
    read();
    return () => {
      live = false;
      clearTimeout(t);
    };
  }, [active, refresh, api]);
  async function send(action, body, title, method = 'post') {
    if (busy || !confirm(title + ' · ' + node.name + '?')) return;
    lock(true);
    fail('');
    report('');
    try {
      const r = await api[method](base + '/' + action, body);
      report(
        r?.task_id || r?.id
          ? 'Задача принята · ' + (r.task_id || r.id)
          : 'Запрос обработан. Обновите состояние службы.',
      );
      reload((i) => i + 1);
    } catch (e) {
      fail(e.message);
    } finally {
      lock(false);
    }
  }
  return (
    <div className="space-y-4">
      <div className="flex items-center flex-wrap gap-3">
        <a href="/new/nodes">← Ноды</a>
        <h1 className="text-xl font-semibold">{node?.name}</h1>
        {node?.ip} · {node?.agent_status}
        <Button variant="outline" onClick={() => reload((v) => v + 1)}>
          Обновить
        </Button>
      </div>
      <Tabs
        items={items}
        value={active}
        onChange={(k) => {
          set(null);
          go(k);
          report('');
          history.replaceState(null, '', '?tab=' + k);
        }}
      />
      {error && <p role="alert">{error}</p>}
      {note && <p role="status">{note}</p>}
      {!data && !error && <p>Загружаем…</p>}
      {data && active === 'agent' && (
        <Card>
          {data.agent ? (
            <div className="space-y-2">
              <strong>{node.agent_version}</strong>
              <p>
                {node.os_name} {node.arch}
              </p>
              <p>
                CPU {node.cpu_percent ?? '—'} % · RAM {node.memory_percent ?? '—'} % · Диск{' '}
                {node.disk_percent ?? '—'} %
              </p>
              <p>
                Последняя связь ·{' '}
                {data.agent.last_heartbeat_at
                  ? new Date(data.agent.last_heartbeat_at).toLocaleString()
                  : 'Нет замеров'}
              </p>
            </div>
          ) : (
            'Нет зарегистрированного агента'
          )}
        </Card>
      )}
      {data && active === 'monitoring' && <Operations section="monitoring" id={id} />}
      {data && active === 'relay' && <Relay project={project} nodeId={id} />}
      {data && active === 'services' && <Services {...{ api, base, edit, busy, send }} />}
      {data && active === 'warp' && <Warp {...{ node, edit, busy, send }} tasks={data.tasks || []} />}
      {data && active === 'site' && (
        <Card className="space-y-3">
          <strong>{data.validation?.domain || 'Домен не назначен'}</strong>
          <p>
            DNS · {data.validation?.dns_resolves ? 'Подтверждён' : 'Проверьте адрес'} · TLS ·{' '}
            {data.validation?.ssl_valid ? 'Действителен' : 'Не подтверждён'}
          </p>
          <p>{data.deployment?.deploy_status || 'Сайт не установлен'}</p>
          {data.validation?.reasons?.map((r, i) => (
            <p key={i}>{r.message}</p>
          ))}
          {edit && can('selfsteal.manage') && (
            <>
              <Select
                value={template}
                options={(data.templates || []).map((t) => ({ value: t.id, label: t.name }))}
                onChange={select}
                placeholder="Шаблон сайта"
              />
              <Button
                disabled={!template || !data.validation?.can_enable || busy}
                onClick={() => send('selfsteal', { template_id: template }, 'Установить сайт')}
              >
                Установить
              </Button>
              {data.deployment && (
                <Button
                  disabled={busy}
                  variant="danger"
                  onClick={() => send('selfsteal', undefined, 'Удалить сайт', 'delete')}
                >
                  Удалить сайт
                </Button>
              )}
            </>
          )}
        </Card>
      )}
      {data && active === 'network' && (
        <Card className="space-y-3">
          <strong>{data.primary_ip || node.ip}</strong>
          {(data.addresses || []).map((a, i) => (
            <p key={i}>
              {typeof a === 'string' ? a : a.address || a.ip} {a.interface}
            </p>
          ))}
          {edit && (
            <Button disabled={busy} onClick={() => send('network/refresh', {}, 'Запросить сетевые адреса')}>
              Запросить адреса
            </Button>
          )}
        </Card>
      )}
      {data && ['services', 'domains', 'events', 'tasks'].includes(active) && (
        <>
          {!Object.keys(data[active] || {}).length && <p>Записей пока нет</p>}
          {(Array.isArray(data[active]) ? data[active] : Object.values(data[active] || {})).map((r, i) => (
            <Card key={r.id || i} className="space-y-2">
              <strong>{r.kind || r.domain || r.name || r.title || r.service || r.id}</strong> ·{' '}
              {r.status || r.state || r.cert_status}
              {r.created_at && <p>{new Date(r.created_at).toLocaleString()}</p>}
              {active === 'domains' && edit && (
                <div className="flex flex-wrap gap-2">
                  <Button
                    variant="outline"
                    disabled={busy}
                    onClick={() => send('domains/' + r.id + '/check', {}, 'Проверить DNS')}
                  >
                    Проверить DNS
                  </Button>
                  <Button
                    variant="outline"
                    disabled={busy}
                    onClick={() =>
                      send('domains/' + r.id + '/certificate/inspect', {}, 'Проверить сертификат')
                    }
                  >
                    Проверить TLS
                  </Button>
                  {can('nodes.edit') && node.domain !== r.domain && (
                    <Button
                      variant="outline"
                      disabled={busy}
                      onClick={() =>
                        send('domains/' + r.id + '/activate', {}, 'Сделать ' + r.domain + ' основным доменом')
                      }
                    >
                      Сделать основным
                    </Button>
                  )}
                  {can('nodes.edit') && (
                    <Button
                      variant="outline"
                      disabled={busy}
                      onClick={() =>
                        send(
                          'domains/' + r.id + '/certificate/' + (r.cert_not_after ? 'renew' : 'issue'),
                          {},
                          'Запросить сертификат',
                        )
                      }
                    >
                      Запросить сертификат
                    </Button>
                  )}
                </div>
              )}
            </Card>
          ))}
        </>
      )}
    </div>
  );
}
