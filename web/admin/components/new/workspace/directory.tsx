'use client';
import * as React from 'react';
import { useState } from 'react';
import { Select } from '../select';
import { CloudDownload, Plus, Trash2 } from 'lucide-react';
import { useI18n } from '@/lib/i18n';
import { useResource, useSession } from '@/lib/state';
import { usePresentation } from '@/lib/presentation';
import { request } from '@/lib/api';
import { Button } from '../button';
import { NodeBoard } from './node-board';
import { FormField, Input } from '../input';
import { Dialog } from '../dialog';
import { ErrorState } from '../state';
import { PageHeader } from '../feedback';
import { createListActions } from '../flow-studio/list-actions';
import { NginxLogs, type NginxInstaller } from '../flow-studio/nginx-logs';
import { Installation } from '../operations/install';
import { ConfigBoard } from './config-board';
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
type Plan = {
  nginx_log_installers?: NginxInstaller[];
  status: string;
  issues?: { code: string; message?: string; severity?: string }[];
};

export function Directory({ kind, overview = false }: { kind: Kind; overview?: boolean }) {
  const { project, can, scope } = useSession();
  const { workspace_tools } = usePresentation();
  if (workspace_tools !== 'enabled' || !can(kinds[kind].read))
    return <ErrorState message="Раздел недоступен." />;
  if (!project) return <PageHeader title="Выберите проект" />;
  return (
    <DirectoryPage
      key={scope + (overview ? 'overview' : kind)}
      kind={kind}
      overview={overview}
      project={project.id}
    />
  );
}

function DirectoryPage({ kind, project, overview }: { kind: Kind; project: string; overview: boolean }) {
  const { can } = useSession();
  const { action, path, write } = kinds[kind];
  const listing = useResource<{ items: Item[] }>(kind === 'flows' ? path : path + '?view=directory');
  const { refresh } = listing;
  const [edit, select] = useState<Partial<Item> | null>(null);
  const [busy, lock] = useState(false),
    [problem, fail] = useState(''),
    [note, report] = useState('');
  const [mode, setMode] = useState('balanced');
  const [saved, markSaved] = useState(0);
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
          : { name, description: field('description'), mode: field('mode') || 'balanced' };
    await run(async () => {
      await request(path + (edit.id ? '/' + encodeURIComponent(edit.id) : ''), {
        method: edit.id ? 'PATCH' : 'POST',
        body,
        project,
      });
      markSaved((n) => n + 1);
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
  return (
    <>
      {!nodes ? (
        <ConfigBoard
          project={project}
          tab={overview ? 'overview' : kind}
          listing={listing}
          saved={saved}
          create={
            can(write) &&
            !overview && (
              <Button disabled={busy} leftIcon={<Plus size={16} />} onClick={() => begin({})}>
                {action}
              </Button>
            )
          }
          feedback={
            <>
              {problem && !edit && <p role="alert">{problem}</p>}
              {note && <p role="status">{note}</p>}
            </>
          }
          actions={(item: Item) => (
            <>
              {flow && can(write) && (
                <Button size="sm" variant="ghost" disabled={busy} onClick={() => begin(item)}>
                  Изменить
                </Button>
              )}
              {flow && can('connection_units.apply') && (
                <Button size="sm" variant="outline" disabled={busy} onClick={() => verify(item)}>
                  Проверить план
                </Button>
              )}
              <Actions item={item} refresh={refresh} point={pool} />
            </>
          )}
        />
      ) : (
        <NodeBoard
          project={project}
          listing={listing}
          saved={saved}
          busy={busy}
          create={
            can(write) && (
              <Button disabled={busy} leftIcon={<Plus size={16} />} onClick={() => begin({})}>
                {action}
              </Button>
            )
          }
          actions={
            <>
              <Button
                variant="ghost"
                leftIcon={<CloudDownload size={16} />}
                onClick={() => location.assign('/new/agent-updates')}
              >
                Обновления агентов
              </Button>
              <Installation project={project} />
              <FleetPanel />
            </>
          }
          feedback={
            <>
              {problem && !edit && <p role="alert">{problem}</p>}
              {note && <p role="status">{note}</p>}
            </>
          }
        />
      )}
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
            {flow && !edit.id && (
              <FormField label="Входные ноды">
                <input type="hidden" name="mode" value={mode} />
                <Select
                  value={mode}
                  onChange={setMode}
                  options={[
                    { value: 'balanced', label: 'Несколько входов' },
                    { value: 'standalone', label: 'Один вход' },
                  ]}
                />
              </FormField>
            )}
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
          <NginxLogs files={plan.nginx_log_installers} />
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
