'use client';
import React, { useEffect, useState } from 'react';
import { request } from '@/lib/api';
import { useSession } from '@/lib/state';
import { Button } from '@/components/new/button';
import { Card } from '@/components/new/card';
const tests = {
  deployment: 'Развёртывание',
  resilience: 'Резервирование',
  config: 'Конфигурация',
  capacity: 'Ресурсы',
  certificates: 'TLS',
  latency: 'Задержка',
  pool_eligibility: 'Пулы',
  regional_reachability: 'Регионы',
  tunnel: 'Туннель',
};
const labels = {
  ok: 'Норма',
  healthy: 'Работает',
  not_applicable: 'Не требуется',
  unknown: 'Нет замеров',
  stale: 'Устарело',
  partial: 'Частично',
  failed: 'Сбой',
  error: 'Ошибка',
  warning: 'Внимание',
};
export default function Page() {
  const { can, project } = useSession();
  return project && can('connection_units.view') ? (
    <Checks key={project.id} project={project.id} health={can('health.view') || can('health.manage')} />
  ) : (
    <p>Выберите доступный проект</p>
  );
}
function Checks({ project, health }) {
  const [view, set] = useState(null),
    [cells, details] = useState([]),
    [busy, lock] = useState(false),
    [error, fail] = useState('');
  async function load(post = false) {
    lock(true);
    fail('');
    try {
      const doc = await request('connection-units/verification', {
        project,
        method: post ? 'POST' : 'GET',
        body: post ? {} : undefined,
      });
      set(doc);
      if (health) details((await request('health/connection-units/analytics', { project })).items);
    } catch (e) {
      fail(e.message);
    } finally {
      lock(false);
    }
  }
  useEffect(() => {
    load();
  }, []);
  return (
    <div className="space-y-4">
      <div className="flex items-center gap-3 flex-wrap">
        <h1 className="font-semibold text-xl mr-auto">Диагностика Flow</h1>
        <Button variant="outline" disabled={busy} onClick={() => load()}>
          Обновить
        </Button>
        {view?.can_check && (
          <Button disabled={busy} onClick={() => load(true)}>
            Проверить активные входы
          </Button>
        )}
      </div>
      {error && <p role="alert">{error}</p>}
      {view && (
        <p>
          Поставлено в очередь {view.queued} · ожидается {view.waiting}
        </p>
      )}
      {view && !view.flows?.length && 'Нет опубликованных схем.'}
      {view?.flows?.map((f) => (
        <Card key={f.id} className="space-y-3">
          <a className="text-[var(--axo-accent)] font-medium" href={'/new/connection-units/' + f.id}>
            {f.name} ↗
          </a>
          {f.pending && <p>Проверить незавершённое применение</p>}
          <div className="grid gap-3 sm:grid-cols-3">
            {Object.entries(tests).map(([k, v]) => {
              const t = cells.find((x) => x.flow_id === f.id)?.[k];
              return (
                t && (
                  <div key={k} title={t.code}>
                    <div className="text-xs text-[var(--axo-text-muted)]">{v}</div>
                    {labels[t.freshness] || labels[t.status] || t.status}
                    {t.p95_latency_ms ? ' · ' + Math.round(t.p95_latency_ms) + ' мс' : ''}
                  </div>
                )
              );
            })}
          </div>
          {f.members?.map((m) => (
            <div key={m.node_id + m.role}>
              <a href={'/new/nodes/' + m.node_id}>{m.node_name}</a> ·{' '}
              {m.online ? 'Агент в сети' : 'Агент не в сети'} · {m.service}{' '}
              {m.inlets?.map((i) => (
                <span key={i.port + i.protocol}>
                  {' '}
                  · {i.protocol}/{i.port} {labels[i.status] || i.status}
                </span>
              ))}
            </div>
          ))}
        </Card>
      ))}
    </div>
  );
}
