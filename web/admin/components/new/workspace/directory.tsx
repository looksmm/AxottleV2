'use client';
import * as React from 'react';
import { useState } from 'react';
import { Select } from '../select';
import { Trash2 } from 'lucide-react';
import { useI18n } from '@/lib/i18n';
import { useResource, useSession } from '@/lib/state';
import { usePresentation } from '@/lib/presentation';
import { request } from '@/lib/api';
import { Button } from '../button';
import { Card, CardHeader } from '../card';
import { FormField, Input } from '../input';
import { Dialog } from '../dialog';
import { InlineLoader, ErrorState } from '../state';
import { PageHeader } from '../feedback';
import { createListActions } from '../flow-studio/list-actions';
import { Installation } from '../operations/install';
import { FleetPanel } from './embedded';

const kinds = {
  nodes: { title: 'Ноды', action: 'Добавить ноду', path: 'nodes', read: 'nodes.view', write: 'nodes.create' },
  flows: {
    title: 'Flow',
    action: 'Создать Flow',
    path: 'connection-units',
    read: 'connection_units.view',
    write: 'connection_units.edit',
  },
  pools: {
    title: 'Внутренние точки',
    action: 'Создать пул',
    path: 'node-groups',
    read: 'connection_units.view',
    write: 'connection_units.edit',
  },
};
type Kind = keyof typeof kinds;
type Item = {
  id: string;
  name: string;
  status: string;
  project_id: string;
  updated_at: string;
  description?: string;
  active_version_id?: string;
  revision?: string;
  member_count?: number;
  eligible_count?: number;
  flow_usage_count?: number;
  balancer_usage_count?: number;
  node_count?: number;
  ip?: string;
  domain?: string;
  agent_status?: string;
};
type Plan = { status: string; issues?: { code: string; message?: string; severity?: string }[] };

export function Directory({ kind }: { kind: Kind }) {
  const { project, can } = useSession();
  const { workspace_tools } = usePresentation();
  if (workspace_tools !== 'enabled' || !can(kinds[kind].read))
    return <ErrorState message="Раздел недоступен." />;
  if (!project) return <PageHeader title="Выберите проект" />;
  return <DirectoryPage key={project.id + ':' + kind} kind={kind} project={project.id} />;
}

function DirectoryPage({ kind, project }: { kind: Kind; project: string }) {
  const { can } = useSession();
  const { title, action, path, write } = kinds[kind];
  const { data, error, loading, refresh } = useResource<{ items: Item[] }>(path);
  const [edit, select] = useState<Partial<Item> | null>(null);
  const [busy, lock] = useState(false),
    [problem, fail] = useState(''),
    [note, report] = useState('');
  const [mode, setMode] = useState("balanced");
  const [filter, search] = useState('');
  const [plan, show] = useState<(Plan & { name: string }) | null>(null);
  const pool = kind === 'pools',
    flow = kind === 'flows',
    nodes = kind === 'nodes';
  const Actions = React.useMemo(() => {
    const send = (url: string, method: string, body?: unknown) =>
      request(url.replace(/^\/api\/v1\//, ''), { project, method, body });
    return createListActions({
      React,
      Button,
      Modal: Dialog,
      Field: FormField,
      Input,
      Trash: Trash2,
      useRights: useSession,
      useLanguage: useI18n,
      api: {
        get: (u: string) => send(u, 'GET'),
        patch: (u: string, b: unknown) => send(u, 'PATCH', b),
        delete: (u: string) => send(u, 'DELETE'),
      },
    });
  }, [project]);
  function begin(item: Partial<Item>) {
    fail('');
    report('');
    select(item);
  }
  async function run(task: () => Promise<void>) {
    if (busy) return;
    lock(true);
    fail('');
    report('');
    try {
      await task();
    } catch (e) {
      fail(e instanceof Error ? e.message : 'Не удалось выполнить операцию.');
    } finally {
      lock(false);
    }
  }
  async function save(e: React.FormEvent<HTMLFormElement>) {
    e.preventDefault();
    if (!edit) return;
    const fd = new FormData(e.currentTarget);
    const field = (key: string) => String(fd.get(key) || '').trim();
    const name = field('name');
    if (!name) {
      fail('Укажите название.');
      return;
    }
    const body = nodes
      ? {
          name,
          ip: field('ip'),
          domain: field('domain'),
          country_code: field('country'),
          management_mode: 'axottle_managed',
        }
      : pool
        ? { name, type: 'transit_pool' }
        : edit.id
          ? { name, description: field('description'), expected_updated_at: edit.updated_at }
          : { name, description: field('description'), mode: field("mode")||"balanced" };
    await run(async () => {
      await request(path + (edit.id ? '/' + encodeURIComponent(edit.id) : ''), {
        method: edit.id ? 'PATCH' : 'POST',
        body,
        project,
      });
      report(nodes ? 'Карточка создана. Подключите агент через массовую установку.' : 'Сохранено.');
      select(null);
      refresh();
    });
  }
  async function verify(item: Item) {
    await run(async () => {
      const result = await request<Plan>(path + '/' + encodeURIComponent(item.id) + '/compile', {
        project,
        method: 'POST',
        body: {},
      });
      show({ ...result, name: item.name });
      refresh();
    });
  }
  const rows = (data?.items || []).filter(
    (i) =>
      i.project_id === project &&
      [i.name, i.ip, i.domain].some((v) => v?.toLowerCase().includes(filter.trim().toLowerCase())),
  );
  return (
    <>
      <PageHeader
        title={title}
        actions={
          <div className="flex flex-wrap gap-2">
            {nodes && <><Button variant="outline" onClick={()=>location.assign("/new/agent-updates")}>Обновления агентов</Button><Installation project={project}/><FleetPanel /></>}
            {can(write) && (
              <Button disabled={busy} onClick={() => begin({})}>
                {action}
              </Button>
            )}
          </div>
        }
        description={
          nodes
            ? 'Создайте карточку и выберите её при установке агента через cloud-init.'
            : flow || pool
              ? 'Откройте схему для редактирования блоков и связей.'
              : undefined
        }
      />
      <div className="space-y-4">
        <div className="flex items-center gap-2">
          {flow && can(write) && <Button variant="outline" onClick={()=>location.assign('/new/haproxy')}>Ресурсы Flow</Button>}
          {flow && <Button variant="outline" onClick={()=>location.assign('/new/connection-units/verification')}>Диагностика</Button>}
          <Input
            aria-label="Поиск"
            placeholder="Поиск"
            value={filter}
            onChange={(e) => search(e.target.value)}
          />
          <Button variant="outline" disabled={busy || loading} onClick={refresh}>
            Обновить
          </Button>
        </div>
        {problem && !edit && <p role="alert">{problem}</p>}
        {note && <p role="status">{note}</p>}
        {loading && <InlineLoader />}
        {error ? (
          <ErrorState message={error} onRetry={refresh} />
        ) : data && !rows.length ? (
          <Card>{filter ? 'Ничего не найдено' : 'В этом проекте пока нет записей.'}</Card>
        ) : (
          rows.map((item) => (
            <Card key={item.id}>
              <CardHeader title={<span className="break-all">{item.name}</span>} />
              {nodes && (
                <p>
                  {[
                    item.domain,
                    item.ip,
                    item.agent_status === 'online'
                      ? 'Агент в сети'
                      : item.agent_status === 'not_installed'
                        ? 'Агент не установлен'
                        : 'Нет связи с агентом',
                  ]
                    .filter(Boolean)
                    .join(' · ')}
                </p>
              )}
              {flow && (
                <p>
                  {item.active_version_id ? 'Есть опубликованная версия' : 'Черновик'} · Нод{' '}
                  {item.node_count || 0}
                </p>
              )}
              {pool && (
                <p>
                  Серверов {item.eligible_count} из {item.member_count} · Flow {item.flow_usage_count} ·
                  Балансировщиков {item.balancer_usage_count}
                </p>
              )}
              {item.description && <p className="break-words">{item.description}</p>}
              <div className="mt-3 flex flex-wrap items-center gap-2">
                <Button variant="secondary" onClick={()=>location.assign('/new/'+path+'/'+encodeURIComponent(item.id)+(nodes&&['site','tasks'].includes(new URLSearchParams(location.search).get('tab')||'')?location.search:''))}>{nodes?'Карточка ноды':'Открыть схему'}</Button>
                {flow && can(write) && (
                  <Button variant="ghost" disabled={busy} onClick={() => begin(item)}>
                    Изменить
                  </Button>
                )}
                {flow && can('connection_units.apply') && (
                  <Button variant="outline" disabled={busy} onClick={() => verify(item)}>
                    Проверить план
                  </Button>
                )}
                {(flow || pool) && <Actions item={item} refresh={refresh} point={pool} />}
              </div>
            </Card>
          ))
        )}
      </div>
      {edit && (
        <Dialog
          open
          title={edit.id ? 'Изменить' : action}
          onClose={() => {
            if (!busy) {
              select(null);
              fail('');
            }
          }}
        >
          <form className="space-y-4" onSubmit={save}>
            {flow && !edit.id && <FormField label="Входные ноды"><input type="hidden" name="mode" value={mode}/><Select value={mode} onChange={setMode} options={[{value:"balanced",label:"Несколько входов"},{value:"standalone",label:"Один вход"}]}/></FormField>}
            <FormField required label="Название">
              <Input name="name" aria-label="Название" required defaultValue={edit.name} maxLength={120} />
            </FormField>
            {flow && (
              <FormField label="Описание">
                <Input name="description" defaultValue={edit.description} />
              </FormField>
            )}
            {nodes && (
              <>
                <FormField required label="IP">
                  <Input name="ip" aria-label="IP" required />
                </FormField>
                <FormField label="Домен">
                  <Input name="domain" placeholder="node.example.com" />
                </FormField>
                <FormField label="Код страны">
                  <Input
                    name="country"
                    aria-label="Код страны"
                    maxLength={2}
                    pattern="[a-zA-Z]{2}"
                    placeholder="DE"
                  />
                </FormField>
              </>
            )}
            {problem && <p role="alert">{problem}</p>}
            <Button type="submit" loading={busy} disabled={busy}>
              Сохранить
            </Button>
          </form>
        </Dialog>
      )}
      {plan && (
        <Dialog open title={'План · ' + plan.name} onClose={() => show(null)}>
          <p>
            {plan.status === 'compiled' ? 'План собран' : 'План требует проверки'}. Конфигурация не
            применялась.
          </p>
          <ul className="space-y-2">
            {plan.issues?.map((i, n) => (
              <li className="break-words" key={n}>
                {i.message || i.code}
              </li>
            ))}
          </ul>
        </Dialog>
      )}
    </>
  );
}
