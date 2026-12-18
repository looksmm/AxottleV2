'use client';
import React, { useEffect, useState } from 'react';
import { useSession } from '@/lib/state';
import { Button } from '@/components/new/button';
import { Card } from '@/components/new/card';
import { Dialog } from '@/components/new/dialog';
import { Input, FormField as Field } from '@/components/new/input';
import { Select } from '@/components/new/select';
import { useProjectAPI, Tabs } from '@/components/new/operations/host';

const base = 'connection-units/',
  ha = base + 'haproxy-park/resources',
  proxy = base + 'proxy-park/items';
const types = { instance: 'Сервер HAProxy', pool: 'Пул HAProxy', proxy: 'Внешний прокси' };
export default function Page() {
  const { project, can } = useSession();
  return project && can('connection_units.edit') ? (
    <Park key={project.id} project={project.id} manage={can('nodes.operate') && can('nodes.view')} />
  ) : (
    <p>Для управления ресурсами нужно право редактирования Flow.</p>
  );
}
function Park({ project, manage }) {
  const api = useProjectAPI(project);
  const [data, set] = useState(null),
    [form, edit] = useState(null),
    [error, fail] = useState(''),
    [busy, lock] = useState(false),
    [tab, show] = useState('instance');
  async function load() {
    lock(true);
    fail('');
    try {
      const [resources, proxies, nodes] = await Promise.all([
        api.get(ha),
        api.get(proxy),
        manage ? api.get('nodes') : { items: [] },
      ]);
      set({ resources: resources.resources, proxies: proxies.items, nodes: nodes.items });
    } catch (e) {
      fail(e.message);
    } finally {
      lock(false);
    }
  }
  useEffect(() => {
    load();
  }, []);
  const isProxy = tab === 'proxy';
  function start(item = {}) {
    fail('');
    edit({
      ...item,
      name: item.name || '',
      address: item.address || '',
      port: item.port || 1080,
      proxy_type: item.proxy_type || 'socks',
      enabled: item.enabled ?? true,
      spec: item.spec
        ? structuredClone(item.spec)
        : tab === 'pool'
          ? { pool: { members: [], balance: 'leastconn' } }
          : {
              instance: {
                address: '',
                node_id: '',
                listeners: [{ id: crypto.randomUUID(), bind_address: '0.0.0.0', port: 443 }],
              },
            },
    });
  }
  const patch = (partial) => edit({ ...form, ...partial });
  const instance = form?.spec.instance,
    pool = form?.spec.pool;
  const setInstance = (p) => patch({ spec: { instance: { ...instance, ...p } } });
  const setPool = (p) => patch({ spec: { pool: { ...pool, ...p } } });
  async function save() {
    if (busy) return;
    lock(true);
    fail('');
    try {
      const { name, version, spec, id, address, port, proxy_type, username, password, group_id, enabled } =
        form;
      const body = isProxy
        ? { name, address, port, proxy_type, username, password, group_id, enabled }
        : { name, version, spec, kind: tab };
      const url = isProxy ? proxy : ha;
      if (id) await api.put(url + '/' + id, body);
      else await api.post(url, body);
      edit(null);
      await load();
    } catch (e) {
      fail(e.message);
    } finally {
      lock(false);
    }
  }
  const rows = data && (isProxy ? data.proxies : data.resources.filter((r) => r.kind === tab));
  const editAllowed = manage || isProxy;
  const warning = error && <p role="alert">{error}</p>;
  return (
    <div className="space-y-4">
      <div className="flex items-center flex-wrap gap-3">
        <a href="/new/connection-units">← Flow</a>
        <h1 className="text-xl font-semibold mr-auto">Ресурсы Flow</h1>
        <Button disabled={busy} variant="outline" onClick={load}>
          Обновить
        </Button>
        {editAllowed && data && (
          <Button disabled={busy} onClick={() => start()}>
            Добавить
          </Button>
        )}
      </div>
      <Tabs
        items={Object.entries(types).map(([value, label]) => ({ value, label }))}
        value={tab}
        onChange={show}
      />
      <p className="text-sm">
        Выберите ресурс в свойствах блока. Изменения попадут в конфигурацию при следующем применении Flow.
      </p>
      {!form && warning}
      {rows && !rows.length && <p>Ресурсов пока нет.</p>}
      {rows?.map((r) => (
        <Card key={r.id} className="flex flex-wrap gap-3 items-center">
          <strong className="mr-auto">{r.name}</strong>
          {isProxy
            ? r.address + ' · ' + r.port
            : r.spec.instance?.address || r.spec.pool?.members?.length + ' серверов'}
          {editAllowed && (
            <Button variant="outline" onClick={() => start(r)}>
              Изменить
            </Button>
          )}
        </Card>
      ))}
      {form && (
        <Dialog
          open
          title={types[tab]}
          onClose={() => !busy && edit(null)}
          footer={
            <Button disabled={busy || !form.name.trim()} onClick={save}>
              Сохранить
            </Button>
          }
        >
          <div className="grid gap-3">
            {warning}
            <Field label="Название">
              <Input value={form.name} onChange={(e) => patch({ name: e.target.value })} />
            </Field>
            {isProxy ? (
              <>
                <Field label="Протокол">
                  <Select
                    value={form.proxy_type}
                    options={['socks', 'http'].map((value) => ({ value, label: value.toUpperCase() }))}
                    onChange={(proxy_type) => patch({ proxy_type })}
                  />
                </Field>
                {['address', 'port', 'username', 'password'].map((k, i) => (
                  <Field key={k} label={['Адрес', 'Порт', 'Логин', 'Пароль'][i]}>
                    <Input
                      value={form[k] ?? ''}
                      autoComplete="off"
                      type={['text', 'number', 'text', 'password'][i]}
                      onChange={(e) => patch({ [k]: i === 1 ? Number(e.target.value) : e.target.value })}
                    />
                  </Field>
                ))}
                {form.has_credentials && (
                  <p>Оставьте логин и пароль пустыми, чтобы сохранить текущие данные.</p>
                )}
                <label>
                  <input
                    type="checkbox"
                    checked={form.enabled}
                    onChange={(e) => patch({ enabled: e.target.checked })}
                  />{' '}
                  Включён
                </label>
              </>
            ) : instance ? (
              <>
                <Field label="Нода">
                  <Select
                    value={instance.node_id}
                    disabled={!!form.id}
                    options={data.nodes.map((n) => ({ value: n.id, label: n.name }))}
                    onChange={(node_id) =>
                      setInstance({ node_id, address: data.nodes.find((n) => n.id === node_id)?.ip || '' })
                    }
                  />
                </Field>
                <Field label="Адрес сервера">
                  <Input
                    value={instance.address}
                    onChange={(e) => setInstance({ address: e.target.value })}
                  />
                </Field>
                {instance.listeners.map((l, i) => (
                  <div className="grid gap-2 sm:grid-cols-2" key={l.id}>
                    {['bind_address', 'port'].map((k) => (
                      <Field key={k} label={k === 'port' ? 'Порт' : 'Слушать на'}>
                        <Input
                          type={k === 'port' ? 'number' : 'text'}
                          value={l[k] ?? (k === 'port' ? l.listen_port : '0.0.0.0')}
                          onChange={(e) =>
                            setInstance({
                              listeners: instance.listeners.map((o, j) =>
                                j === i
                                  ? { ...o, [k]: k === 'port' ? Number(e.target.value) : e.target.value }
                                  : o,
                              ),
                            })
                          }
                        />
                      </Field>
                    ))}
                  </div>
                ))}
                <Button
                  variant="outline"
                  onClick={() =>
                    setInstance({
                      listeners: [
                        ...instance.listeners,
                        { id: crypto.randomUUID(), bind_address: '0.0.0.0', port: 8443 },
                      ],
                    })
                  }
                >
                  Добавить порт
                </Button>
              </>
            ) : (
              <>
                <Field label="Балансировка">
                  <Select
                    value={pool.balance}
                    options={['roundrobin', 'leastconn', 'source'].map((value) => ({ value, label: value }))}
                    onChange={(balance) => setPool({ balance })}
                  />
                </Field>
                {data.resources
                  .filter((r) => r.spec.instance)
                  .flatMap((r) =>
                    r.spec.instance.listeners.map((l) => {
                      const chosen = pool.members.find(
                        (m) => m.instance_id === r.id && m.listener_id === l.id,
                      );
                      return (
                        <label key={r.id + l.id}>
                          <input
                            type="checkbox"
                            checked={!!chosen}
                            onChange={(e) =>
                              setPool({
                                members: chosen
                                  ? pool.members.filter((m) => m !== chosen)
                                  : [...pool.members, { instance_id: r.id, listener_id: l.id, weight: 1 }],
                              })
                            }
                          />{' '}
                          {r.name} · {l.port || l.listen_port}
                        </label>
                      );
                    }),
                  )}
              </>
            )}
          </div>
        </Dialog>
      )}
    </div>
  );
}
