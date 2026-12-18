'use client';
import React, { useState } from 'react';
import { Card } from '../card';
import { Button } from '../button';
import { Input } from '../input';

export function Services({ api, base, edit, busy, send }) {
  const [report, set] = useState(null),
    [filter, search] = useState(''),
    [detail, show] = useState(null),
    [lines, log] = useState(null),
    [loading, lock] = useState(false),
    [error, fail] = useState('');
  async function inspect(name, logs = false) {
    if (loading) return;
    lock(true);
    fail('');
    log(null);
    try {
      const path = base + '/agent/systemd';
      if (logs) {
        log((await api.get(path + '/journal?lines=60&unit=' + encodeURIComponent(name))).entries);
        return;
      }
      show(null);
      if (!name) set(await api.get(path));
      else show(await api.get(path + '?unit=' + encodeURIComponent(name)));
    } catch (e) {
      fail(e.message);
    } finally {
      lock(false);
    }
  }
  return (
    <Card className="space-y-3">
      <div className="flex flex-wrap gap-3 items-center">
        <h2 className="mr-auto font-semibold">systemd</h2>
        <Button variant="outline" disabled={loading || busy} onClick={() => inspect()}>
          Запросить службы
        </Button>
      </div>
      {error && <p role="alert">{error}</p>}
      {report && (
        <>
          <Input value={filter} placeholder="Поиск службы" onChange={(e) => search(e.target.value)} />
          <div className="grid gap-1 overflow-y-auto max-h-72">
            {report.units
              .filter((u) => u.name.toLowerCase().includes(filter.toLowerCase()))
              .map((u) => (
                <button
                  type="button"
                  className="flex flex-wrap gap-2 justify-between text-left rounded-md p-2 hover:bg-[var(--axo-surface-2)] break-all"
                  key={u.name}
                  disabled={loading}
                  onClick={() => inspect(u.name)}
                >
                  <strong>{u.name}</strong>
                  {u.active_state} · {u.sub_state}
                </button>
              ))}
          </div>
        </>
      )}
      {detail && (
        <>
          <strong>
            {detail.unit.name} · {detail.unit.active_state}
          </strong>
          <p>{detail.unit.description}</p>
          <div className="flex flex-wrap gap-2">
            {edit && (
              <Button variant="outline" disabled={loading} onClick={() => inspect(detail.unit.name, true)}>
                Журнал
              </Button>
            )}
            {edit &&
              !detail.protected &&
              detail.actions?.map((a) => (
                <Button
                  key={a}
                  disabled={loading || busy}
                  variant="outline"
                  onClick={() =>
                    send(
                      'agent/tasks',
                      {
                        kind: 'systemd.action',
                        payload: { unit: detail.unit.name, action: a, confirmed: true },
                      },
                      a + ' · ' + detail.unit.name,
                    )
                  }
                >
                  {a}
                </Button>
              ))}
          </div>
        </>
      )}
      {lines && (
        <pre className="max-h-64 overflow-auto whitespace-pre-wrap break-all">
          {lines.map((l) => l.message).join('\n') || 'Записей пока нет.'}
        </pre>
      )}
    </Card>
  );
}
export function Warp({ tasks, edit, busy, send, node }) {
  const job = tasks.find((t) => t.kind === 'warp.status' && t.status === 'succeeded');
  const value = job?.result;
  const pending = tasks.some(
    (t) => t.kind.startsWith('warp.') && ['pending', 'running', 'leased'].includes(t.status),
  );
  const action = (kind, title, payload = {}) => (
    <Button
      variant="outline"
      disabled={busy || pending || node.agent_status !== 'online'}
      onClick={() => send('agent/tasks', { kind: 'warp.' + kind, payload }, title)}
    >
      {title}
    </Button>
  );
  return (
    <Card className="space-y-3">
      <h2 className="font-semibold">WARP</h2>
      {value ? (
        <>
          <p>
            {value.human || value.status || 'Нет статуса'} · {value.backend}
          </p>
          <p>Psiphon · {value.psiphon?.status || 'Нет замера'}</p>
          <p>{new Date(job.finished_at).toLocaleString()}</p>
        </>
      ) : (
        'Запросите актуальное состояние у агента.'
      )}
      {pending && <p>Ожидаем ответ агента</p>}
      {edit && (
        <div className="flex flex-wrap gap-2">
          {action('status', 'Проверить WARP')}
          {node.capabilities?.can_manage_psiphon && (
            <>
              {value?.installed && (
                <>
                  {action('connect', 'Подключить')}
                  {action('disconnect', 'Отключить')}
                </>
              )}
              {action('install', 'Установить WARP', { backend: 'auto' })}
              {action('install', 'Установить WARP и Psiphon', { backend: 'auto', with_psiphon: true })}
            </>
          )}
        </div>
      )}
    </Card>
  );
}
