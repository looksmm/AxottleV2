'use client';
import React, { useEffect, useState } from 'react';
import { useSession } from '@/lib/state';
import { Button } from '@/components/new/button';
import { Card } from '@/components/new/card';
import { useProjectAPI } from '@/components/new/operations/host';

export default function Page() {
  const { project, can } = useSession();
  return project && can('nodes.view') ? (
    <Updates key={project.id} project={project.id} edit={can('nodes.operate')} />
  ) : (
    <p>Выберите доступный проект</p>
  );
}
function Updates({ project, edit }) {
  const api = useProjectAPI(project);
  const [data, set] = useState(null),
    [error, fail] = useState(''),
    [busy, lock] = useState(false),
    [selected, choose] = useState([]);
  const path = 'agent/update-rollouts';
  async function load() {
    lock(true);
    fail('');
    try {
      const [nodes, history, release] = await Promise.all([
        api.get('nodes'),
        api.get(path),
        edit
          ? api
              .get('engine/capabilities')
              .then((c) => (c.agent_rollout_version ? { version: c.agent_rollout_version } : null))
          : null,
      ]);
      set({ nodes: nodes.items, history: history.items, release });
      choose([]);
    } catch (e) {
      fail(e.message);
    } finally {
      lock(false);
    }
  }
  useEffect(() => {
    load();
  }, []);
  async function start() {
    if (
      !selected.length ||
      busy ||
      !confirm('Обновить агентов по очереди? При первом сбое обновление остановится.')
    )
      return;
    lock(true);
    fail('');
    try {
      await api.post(path, {
        node_ids: selected,
        target_version: data.release.version,
        max_parallel: 1,
        canary_size: 1,
        stop_on_failure: true,
      });
      await load();
    } catch (e) {
      fail(e.message);
    } finally {
      lock(false);
    }
  }
  return (
    <div className="space-y-4">
      <div className="flex items-center flex-wrap gap-2">
        <a href="/new/nodes">← Ноды</a>
        <h1 className="font-semibold text-xl mr-auto">Обновления агентов</h1>
        <Button disabled={busy} variant="outline" onClick={load}>
          Обновить
        </Button>
      </div>
      {error && <p role="alert">{error}</p>}
      {data && (
        <>
          <Card className="space-y-3">
            {edit && <strong>{data.release?.version || 'Подписанная версия агента недоступна'}</strong>}
            {data.nodes.map((n) => (
              <label key={n.id} className="flex items-center gap-2">
                <input
                  type="checkbox"
                  disabled={
                    !data.release ||
                    busy ||
                    n.agent_status !== 'online' ||
                    n.agent_version === data.release.version
                  }
                  checked={selected.includes(n.id)}
                  onChange={(e) =>
                    choose(e.target.checked ? [...selected, n.id] : selected.filter((x) => x !== n.id))
                  }
                />
                {n.name} · {n.agent_status} · {n.agent_version || '—'}
              </label>
            ))}
            {data.release && (
              <Button disabled={busy || !selected.length} onClick={start}>
                Обновить выбранных ({selected.length})
              </Button>
            )}
          </Card>
          <h2 className="font-semibold">История</h2>
          {!data.history.length && 'Обновлений пока нет.'}
          {data.history.map((r) => (
            <Card key={r.id}>
              {r.target_version} · {r.status} · {new Date(r.created_at).toLocaleString()}
              {r.nodes?.map((n) => (
                <p key={n.node_id}>
                  {n.node_name} · {n.status}
                </p>
              ))}
            </Card>
          ))}
        </>
      )}
    </div>
  );
}
