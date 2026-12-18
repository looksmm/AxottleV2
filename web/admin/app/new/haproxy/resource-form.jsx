import React, { useState } from 'react';
import { Button } from '@/components/new/button';
import { Dialog } from '@/components/new/dialog';
import { Input, FormField as Field } from '@/components/new/input';
import { Select } from '@/components/new/select';
import { Checkbox } from '@/components/new/controls';
import { sections, paths, listenersOf, portOf, connections } from './resources.mjs';

const listener = (port) => ({ id: crypto.randomUUID(), bind_address: '0.0.0.0', port });
const fresh = (kind) =>
  kind === 'pool'
    ? { pool: { members: [], balance: 'leastconn' } }
    : kind === 'instance'
      ? { instance: { node_id: '', address: '', listeners: [listener(443)] } }
      : null;
export function ResourceForm({ data, api, item, close, saved, onGroupCreated }) {
  const { id, kind, version } = item;
  const proxy = kind === 'proxy';
  const [form, set] = useState(() => ({
    name: item.name || '',
    address: item.address || '',
    port: item.port || 1080,
    proxy_type: item.proxy_type || 'socks',
    group_id: item.group_id || '',
    enabled: item.enabled ?? true,
    spec: item.spec ? structuredClone(item.spec) : fresh(kind),
  }));
  const [busy, lock] = useState(false),
    [error, fail] = useState(''),
    [groupName, setGroup] = useState(null);
  const patch = (partial) => set((old) => ({ ...old, ...partial }));
  const ins = form.spec?.instance,
    pool = form.spec?.pool;
  const changeInstance = (p) => patch({ spec: { ...form.spec, instance: { ...ins, ...p } } });
  const changePool = (p) => patch({ spec: { ...form.spec, pool: { ...pool, ...p } } });
  const choices = data.groups.map((g) => ({ label: g.name, value: g.id }));
  if (form.group_id && !data.groups.some((g) => g.id === form.group_id))
    choices.push({ value: form.group_id, label: 'Группа недоступна' });
  async function perform(task) {
    if (busy) return;
    fail('');
    lock(true);
    try {
      await task();
    } catch (e) {
      if (e.name !== 'AbortError') fail(e.message);
    } finally {
      lock(false);
    }
  }
  async function createGroup() {
    const g = await api.post(paths.groups, { name: groupName.trim() });
    onGroupCreated(g);
    patch({ group_id: g.id });
    setGroup(null);
  }
  async function save() {
    const { name, spec, ...values } = form;
    const body = { name: name.trim(), version, ...(proxy ? values : { spec, kind }) };
    const url = proxy ? paths.proxies : paths.resources;
    const result = id ? await api.put(url + '/' + encodeURIComponent(id), body) : await api.post(url, body);
    await saved({ id: result.id || id, kind });
  }
  const missing = pool ? connections(form, data.resources).filter((x) => !x.port) : [];
  const canSave =
    form.name.trim() && groupName === null && (!pool || (pool.members.length > 0 && !missing.length));
  return (
    <Dialog
      open
      title={sections.find((g) => g.kind === kind).label}
      onClose={() => !busy && close()}
      footer={
        <Button disabled={busy || !canSave} onClick={() => perform(save)}>
          Сохранить
        </Button>
      }
    >
      <fieldset disabled={busy} className="grid gap-3 min-w-0">
        <Field label="Название">
          <Input value={form.name} onChange={(e) => patch({ name: e.target.value })} />
        </Field>
        {proxy ? (
          <>
            <Field label="Группа">
              <Select
                ariaLabel="Группа"
                disabled={!!data.errors.groups}
                value={form.group_id}
                options={[{ value: '', label: 'Без группы' }, ...choices]}
                onChange={(group_id) => patch({ group_id })}
              />
            </Field>
            {data.errors.groups ? (
              <p>Группы не загрузились. Текущая привязка сохранится.</p>
            ) : groupName === null ? (
              <Button size="sm" variant="outline" onClick={() => setGroup('')}>
                Новая группа
              </Button>
            ) : (
              <div className="space-y-2">
                <Field label="Название группы">
                  <Input value={groupName} onChange={(e) => setGroup(e.target.value)} />
                </Field>
                <div className="flex flex-wrap gap-2">
                  <Button
                    size="sm"
                    variant="secondary"
                    disabled={!groupName.trim() || busy}
                    onClick={() => perform(createGroup)}
                  >
                    Создать группу
                  </Button>
                  <Button size="sm" variant="ghost" onClick={() => setGroup(null)}>
                    Отмена
                  </Button>
                </div>
              </div>
            )}
            <Field label="Протокол">
              <Select
                ariaLabel="Протокол"
                value={form.proxy_type}
                options={[
                  { value: 'socks', label: 'SOCKS5' },
                  { value: 'http', label: 'HTTP' },
                ]}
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
            {item.has_credentials && (
              <p>Для того же адреса и протокола оставьте логин и пароль пустыми, чтобы сохранить данные.</p>
            )}
            <Checkbox label="Включён" checked={form.enabled} onChange={(enabled) => patch({ enabled })} />
          </>
        ) : ins ? (
          <>
            <Field label="Нода">
              <Select
                ariaLabel="Нода"
                value={ins.node_id}
                disabled={!!id}
                options={data.nodes.map((n) => ({ value: n.id, label: n.name }))}
                onChange={(node_id) =>
                  changeInstance({ node_id, address: data.nodes.find((n) => n.id === node_id)?.ip || '' })
                }
              />
            </Field>
            <Field label="Адрес сервера">
              <Input value={ins.address} onChange={(e) => changeInstance({ address: e.target.value })} />
            </Field>
            {(ins.listeners || []).map((l, i) => (
              <div key={l.id} className="grid gap-2 sm:grid-cols-2">
                {['bind_address', 'port', 'max_connections'].map((k, n) => (
                  <Field key={k} label={['Слушать на', 'Порт', 'Лимит соединений'][n]}>
                    <Input
                      type={n ? 'number' : 'text'}
                      min={n === 1 ? 1 : 0}
                      max={n === 1 ? 65535 : undefined}
                      value={l[k] ?? (n === 1 ? l.listen_port : n === 0 ? '0.0.0.0' : 0)}
                      onChange={(e) =>
                        changeInstance({
                          listeners: ins.listeners.map((v, j) =>
                            j === i
                              ? {
                                  ...v,
                                  ...(n === 1 ? { listen_port: undefined } : {}),
                                  [k]: n ? Number(e.target.value) : e.target.value,
                                }
                              : v,
                          ),
                        })
                      }
                    />
                  </Field>
                ))}
                {ins.listeners.length > 1 && (
                  <Button
                    variant="ghost"
                    onClick={() => changeInstance({ listeners: ins.listeners.filter((v) => v !== l) })}
                  >
                    Убрать порт
                  </Button>
                )}
              </div>
            ))}
            <Button
              variant="outline"
              onClick={() => changeInstance({ listeners: [...(ins.listeners || []), listener(8443)] })}
            >
              Добавить порт
            </Button>
          </>
        ) : (
          <>
            <Field label="Балансировка">
              <Select
                ariaLabel="Балансировка"
                value={pool.balance || 'leastconn'}
                options={['roundrobin', 'leastconn', 'source', 'first', 'random', 'static-rr'].map(
                  (value) => ({ value, label: value }),
                )}
                onChange={(balance) => changePool({ balance })}
              />
            </Field>
            <p>Выберите один порт на каждой участвующей ноде.</p>
            {missing.map(({ member, item: target }, i) => (
              <div key={i} role="alert">
                {target?.name || 'Сервер'} · порт недоступен
                <Button
                  variant="ghost"
                  onClick={() => changePool({ members: pool.members.filter((m) => m !== member) })}
                >
                  Убрать связь
                </Button>
              </div>
            ))}
            {!data.resources.some((r) => listenersOf(r).length) && (
              <p>Сначала добавьте сервер HAProxy с портом.</p>
            )}
            {data.resources.flatMap((r) =>
              listenersOf(r).map((l) => {
                const chosen = pool.members.find((m) => m.instance_id === r.id && m.listener_id === l.id);
                return (
                  <div key={r.id + '/' + l.id} className="flex flex-wrap items-center justify-between gap-2">
                    <Checkbox
                      label={r.name + ' · TCP ' + portOf(l)}
                      checked={!!chosen}
                      onChange={() =>
                        changePool({
                          members: chosen
                            ? pool.members.filter((m) => m !== chosen)
                            : [...pool.members, { instance_id: r.id, listener_id: l.id, weight: 1 }],
                        })
                      }
                    />
                    {chosen && (
                      <Checkbox
                        label="Резерв"
                        ariaLabel={'Резерв · ' + r.name}
                        checked={!!chosen.backup}
                        onChange={(backup) =>
                          changePool({
                            members: pool.members.map((m) => (m === chosen ? { ...m, backup } : m)),
                          })
                        }
                      />
                    )}
                  </div>
                );
              }),
            )}
          </>
        )}
        <p className="text-sm text-[var(--axo-text-muted)]">
          Изменения попадут в опубликованные конфигурации при следующем применении Flow.
        </p>
        {error && (
          <p className="text-sm text-[var(--axo-status-crit)]" role="alert">
            {error}
          </p>
        )}
      </fieldset>
    </Dialog>
  );
}
