'use client';
import React, { useEffect, useRef, useState } from 'react';
import { useSession } from '@/lib/state';
import { useI18n } from '@/lib/i18n';
import { Button } from '@/components/new/button';
import { Card } from '@/components/new/card';
import { Input, FormField as Field } from '@/components/new/input';
import { Dialog as Modal } from '@/components/new/dialog';
import { Select } from '@/components/new/select';
import { Services, Warp } from '@/components/new/operations/services';
import { createRelayService } from '@/components/new/relay-service';
import { Operations, useProjectAPI } from '@/components/new/operations/host';
import { pollVisible } from '@/components/new/operations/poll.cjs';
import { nodeRow, percent } from '@/components/new/workspace/node-model.mjs';
import { NodeHeader, Host, sections } from './node-header';
import { Tasks, TaskLink, InstallStatus } from './tasks';
import { CDNCheck } from './cdn-check';
import { Overview, Panel } from './overview';
import { tabName, siteDelay, siteWait } from './detail-model.mjs';
import s from './detail.module.css';
const Relay = createRelayService({ Button, Input, Field, Modal, Select, useLocale: useI18n });
const path = {
  warp: 'agent/tasks',
  domains: 'domains',
  services: 'agent/services?view=current',
  network: 'network',
  site: 'selfsteal',
};
export default function Page() {
  const { project, can } = useSession();
  const [id, select] = useState('');
  useEffect(() => select(location.pathname.split('/').filter(Boolean).pop()), []);
  if (!project || !id || !can('nodes.view')) return <p>Выберите доступный проект</p>;
  return <NodePage key={project.id + ':' + id} project={project.id} id={id} can={can} />;
}
function NodePage({ project, id, can }) {
  const { lang } = useI18n();
  const content = useRef(null);
  const api = useProjectAPI(project),
    base = '/nodes/' + encodeURIComponent(id);
  const [node, show] = useState(null),
    [tab, setTab] = useState(() => tabName(location.search)),
    [data, set] = useState(null),
    [error, fail] = useState(''),
    [busy, lock] = useState(false),
    [note, report] = useState(''),
    [task, linkTask] = useState(''),
    [observed, observe] = useState(0),
    [template, select] = useState(''),
    [refresh, reload] = useState(0);
  const cdn = node?.domain_config?.yandex_cdn;
  const isOrigin = (r) => cdn?.origin && cdn.origin === node.domain && r.domain === cdn.origin;
  const edit = can('nodes.operate');
  const canView = can('connection_units.view');
  const items = sections(can, node);
  // A direct relay link must wait for node_type before mounting the fallback
  // dashboard. The relay component still requires the loaded, authorized tab.
  const active = (!node && tab === 'relay') || items.some(([k]) => k === tab) ? tab : 'overview';
  const dashboard = ['overview', 'metrics', 'events'].includes(active);
  const templates = can('selfsteal.manage');
  const current = node ? nodeRow(node, canView, lang) : null;
  useEffect(() => {
    function back() {
      set(null);
      report('');
      linkTask('');
      reload((i) => i + 1);
      setTab(tabName(location.search));
    }
    window.addEventListener('popstate', back);
    return () => window.removeEventListener('popstate', back);
  }, []);
  function go(key) {
    if (key === active) return;
    const url = new URL(location.href);
    linkTask('');
    url.searchParams.delete('task');
    url.searchParams.set('tab', key);
    window.history.pushState(null, '', url);
    set(null);
    report('');
    setTab(key);
    if (content.current?.getBoundingClientRect().top < 0) {
      content.current.scrollIntoView({ block: 'start' });
    }
  }
  useEffect(() => {
    let live = true,
      timer,
      failures = 0;
    fail('');
    set(null);
    async function read() {
      let header = false;
      try {
        const n = await api.get(base + '?view=directory');
        if (!live) return;
        if (n.project_id !== project || n.id !== id) throw Error('Карточка недоступна в этом проекте');
        header = true;
        show(n);
        const r = path[active] ? await api.get(base + '/' + path[active]) : {};
        if (!live) return;
        if (active === 'site' && templates) {
          const catalog = await api.get('/decoy/templates');
          if (!live) return;
          r.templates = (catalog.templates || []).filter((t) => ['active', 'available'].includes(t.status));
        }
        if (active === 'site') {
          observe(Date.now());
          failures = 0;
          if (r.deployment?.deploy_status === 'installing') {
            timer = setTimeout(read, siteDelay(r.deployment));
          }
        }
        if (!live) return;
        fail('');
        set(r);
        if (active === 'warp' && r.tasks?.some((t) => ['pending', 'running', 'leased'].includes(t.status)))
          timer = setTimeout(read, 5000);
      } catch (e) {
        if (live) {
          if (active === 'site' && ![401, 403, 404].includes(e.status)) {
            fail('Не удалось обновить состояние сайта. ' + e.message);
            if (++failures <= 5) timer = setTimeout(read, Math.min(30000, 4000 * failures));
            return;
          }
          if (!header) show(null);
          set(null);
          fail(e.message);
        }
      }
    }
    const stop = dashboard ? pollVisible(read, 30000) : null;
    if (!dashboard) read();
    return () => {
      live = false;
      stop?.();
      clearTimeout(timer);
    };
  }, [active, base, api, project, id, dashboard, refresh, templates, canView]);
  async function send(action, body, title, method = 'post') {
    if (busy || !confirm(title + ' · ' + node.name + '?')) return;
    lock(true);
    linkTask('');
    fail('');
    report('');
    try {
      const r = await api[method](base + '/' + action, body);
      if (action === 'selfsteal' && r?.ok !== false) select('');
      if (r?.ok === false) throw Error(r.error || 'Проверка не пройдена');
      linkTask(r?.task_id || '');
      report(
        action.endsWith('/certificate/check-renewal')
          ? r.result?.changed
            ? 'Certbot перешёл на Nginx. Пробное продление прошло.'
            : 'Пробное продление прошло. Таймер Certbot активен.'
          : action.endsWith('/certificate/inspect')
            ? 'Сертификат проверен.'
            : r?.task_id || r?.id
              ? 'Задача принята · ' + (r.task_id || r.id)
              : 'Запрос обработан. Обновите состояние службы.',
      );
      reload((i) => i + 1);
    } catch (e) {
      linkTask(e.task_id || '');
      fail(e.message);
    } finally {
      lock(false);
    }
  }
  const retry = () => reload((i) => i + 1);
  if (!current)
    return error ? (
      <div role="alert">
        {error}{' '}
        <Button variant="outline" onClick={retry}>
          Повторить
        </Button>{' '}
        <a href="/new/nodes?from=node">К нодам</a>
      </div>
    ) : (
      <p>Загружаем ноду…</p>
    );
  return (
    <div ref={content} className={s.root}>
      <NodeHeader
        node={current}
        row={node}
        items={items}
        active={active}
        navigate={go}
        refresh={retry}
        api={api}
        project={project}
        canView={canView}
      />
      <div className={s.content}>
        {error && <p role="alert">{error}</p>}
        {task && <TaskLink node={id} id={task} />}
        {active === 'overview' && node?.management_mode === 'axottle_managed' && (
          <InstallStatus api={api} base={base} node={id} />
        )}
        {active === 'tasks' && data && <Tasks key={refresh} api={api} base={base} node={id} />}
        {note && <p role="status">{note}</p>}
        {dashboard ? (
          <Overview
            api={api}
            node={current}
            row={node}
            active={active}
            items={items}
            canView={canView}
            go={go}
            refresh={refresh}
          />
        ) : (
          !data && !error && <p>Загружаем…</p>
        )}
        {data && active === 'agent' && (
          <Panel
            title="Агент Axottle"
            action={<span data-tone={current.agent.tone}>{current.agent.label}</span>}
          >
            <Host node={current} row={node} />
            <div className={s.routeList}>
              {current.metrics.map((m) => (
                <button type="button" className={s.route} key={m.key} onClick={() => go('metrics')}>
                  {m.name} · {percent(m.value)}
                </button>
              ))}
            </div>
          </Panel>
        )}
        {data &&
          active === 'monitoring' &&
          (node.status === 'active' && node.management_mode === 'axottle_managed' ? (
            <Operations section="monitoring" id={id} />
          ) : (
            <Card>Проверки доступны для активных управляемых нод.</Card>
          ))}
        {data &&
          active === 'relay' &&
          (current.relay && node.status === 'active' ? (
            <Relay project={project} nodeId={id} />
          ) : (
            <Card className="space-y-2">
              <strong>{node.status === 'active' ? 'Пара ещё не настроена' : 'Нода отключена'}</strong>
              <p>
                Проверьте журнал установки. Для новой пары выберите ретранслятор и целевую ноду в мастере
                установки по SSH.
              </p>
              <a className="underline" href="/new/nodes">
                К мастеру установки
              </a>
            </Card>
          ))}
        {data && active === 'services' && <Services {...{ api, base, edit, busy, send }} />}
        {data && active === 'warp' && <Warp {...{ node, edit, busy, send }} tasks={data.tasks || []} />}
        {data && active === 'site' && (
          <Card className="space-y-3">
            <strong>{data.validation?.domain || 'Домен не назначен'}</strong>
            <p>
              DNS · {data.validation?.dns_resolves ? 'Подтверждён' : 'Проверьте адрес'} · TLS ·{' '}
              {data.validation?.ssl_valid ? 'Действителен' : 'Не подтверждён'}
            </p>
            {data.validation?.yandex_cdn && <p>Публичный домен CDN · {data.validation.yandex_cdn.address}</p>}
            <p>
              {data.deployment?.template?.name && data.deployment.deploy_status !== 'installing'
                ? data.deployment.template.name + ' · '
                : ''}
              {{
                deployed: 'Сайт установлен',
                installing:
                  data.deployment && siteDelay(data.deployment) === 30000
                    ? 'Нет подтверждения установки'
                    : 'Устанавливаем сайт…',
                failed: 'Ошибка установки',
              }[data.deployment?.deploy_status] ||
                data.deployment?.deploy_status ||
                'Сайт не установлен'}
            </p>
            {data.deployment?.deploy_status === 'installing' && (
              <>
                <p>
                  {siteWait(data.deployment)} · Данные обновлены{' '}
                  {new Date(observed).toLocaleTimeString('ru-RU')}
                </p>
                <Button variant="outline" type="button" onClick={retry}>
                  Проверить состояние сайта
                </Button>
              </>
            )}
            {data.deployment && <TaskLink node={id} id={data.deployment.metadata?.last_task_id} />}
            {data.validation?.reasons?.map((r, i) => (
              <p key={i}>{r.message}</p>
            ))}
            {edit && can('selfsteal.manage') && (
              <>
                <Select
                  ariaLabel="Шаблон сайта"
                  value={template}
                  options={(data.templates || []).map((t) => ({ value: t.id, label: t.name }))}
                  onChange={select}
                  placeholder="Шаблон сайта"
                />
                <Button
                  disabled={
                    !template ||
                    !data.validation?.can_enable ||
                    busy ||
                    data.deployment?.deploy_status === 'installing'
                  }
                  onClick={() => send('selfsteal', { template_id: template }, 'Установить сайт')}
                >
                  {data.deployment?.deploy_status === 'deployed' ? 'Сменить шаблон' : 'Установить'}
                </Button>
                {data.deployment && !data.validation?.yandex_cdn && (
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
        {data && ['services', 'domains'].includes(active) && (
          <>
            {!Object.keys(data[active] || {}).length && <p>Записей пока нет</p>}
            {(Array.isArray(data[active]) ? data[active] : Object.values(data[active] || {})).map((r, i) => (
              <Card key={r.id || i} className="space-y-2">
                <strong>{r.kind || r.domain || r.name || r.title || r.service || r.id}</strong> ·{' '}
                {r.status || r.state || r.cert_status}
                {(r.created_at || r.ts) && <p>{new Date(r.created_at || r.ts).toLocaleString('ru-RU')}</p>}
                {active === 'services' && r.sub_state && <small>{r.sub_state}</small>}
                {active === 'domains' && isOrigin(r) && (
                  <CDNCheck
                    api={api}
                    base={base}
                    allowed={edit && canView}
                    address={cdn.address}
                    domain={r}
                  />
                )}
                {active === 'domains' && r.renewal_check && (
                  <p className="text-sm">
                    {r.renewal_check.verified && r.renewal_check.status === 'succeeded'
                      ? 'Пробное продление прошло'
                      : ['pending', 'leased', 'running'].includes(r.renewal_check.status)
                        ? 'Проверяем продление…'
                        : 'Продление не подтверждено. Проверьте журнал агента.'}
                    {' · '}
                    {new Date(r.renewal_check.at).toLocaleString('ru-RU')}
                  </p>
                )}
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
                          send(
                            'domains/' + r.id + '/activate',
                            {},
                            'Сделать ' + r.domain + ' основным доменом',
                          )
                        }
                      >
                        Сделать основным
                      </Button>
                    )}
                    {can('nodes.edit') && r.cert_not_after && !isOrigin(r) && (
                      <Button
                        variant="outline"
                        disabled={busy}
                        onClick={() =>
                          send(
                            'domains/' + r.id + '/certificate/check-renewal',
                            {},
                            'Проверить продление для ' +
                              r.domain +
                              ' через тестовый центр Let’s Encrypt и при конфликте порта 80 перевести Certbot на Nginx',
                          )
                        }
                      >
                        Проверить продление
                      </Button>
                    )}
                    {can('nodes.edit') && !isOrigin(r) && (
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
    </div>
  );
}
