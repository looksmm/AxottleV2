'use client';
import React, { useEffect, useState, useRef } from 'react';
import { useSession } from '@/lib/state';
import { pollVisible } from '@/components/new/operations/poll.cjs';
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
  const serial = useRef(0);
  const active = data?.history.some((r) => ['canary', 'rolling'].includes(r.status));
  async function load(background = false) {
    const current = ++serial.current;
    if (!background) lock(true);
    try {
      const [nodes, history] = await Promise.all([
        api.get('nodes'),
        api.get(path + (edit ? '?candidates=1' : '')),
      ]);
      if (current !== serial.current) return;
      const candidates = history.candidates || {};
      set({
        nodes: nodes.items,
        history: history.items,
        release: edit && history.target_version ? { version: history.target_version } : null,
        candidates,
        checked: history.checked_at,
      });
      choose((ids) => ids.filter((id) => candidates[id]?.eligible));
      fail('');
    } catch (e) {
      if (current === serial.current) fail(e.message);
    } finally {
      if (current === serial.current && !background) lock(false);
    }
  }
  useEffect(() => {
    load();
    return () => {
      serial.current++;
    };
  }, [api]);
  useEffect(() => {
    if (!active || busy) return;
    return pollVisible(async (first) => {
      if (!first) await load(true);
    }, 5000);
  }, [active, busy, api]);
  async function start() {
    if (
      active ||
      !selected.length ||
      busy ||
      !confirm('Обновить агентов по очереди? При первом сбое обновление остановится.')
    )
      return;
    serial.current++;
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
      choose([]);
      await load();
    } catch (e) {
      if (e.status === 409) await load();
      fail(e.message);
    } finally {
      lock(false);
    }
  }
  return (
    <div className="space-y-4">
      <a className="text-sm text-[var(--axo-text-muted)]" href="/new/nodes">
        ← Ноды
      </a>
      <div className="flex items-center flex-wrap gap-2">
        <h1 className="font-semibold text-xl mr-auto">Обновления агентов</h1>
        <Button disabled={busy} variant="outline" onClick={() => load()}>
          Обновить
        </Button>
      </div>
      {error && <p role="alert">{error}</p>}
      {data && (
        <>
          <Card className="space-y-3">
            {edit && (
              <p className="break-words font-semibold">
                {data.release
                  ? 'Версия для установки · ' + data.release.version
                  : 'Подписанная версия агента недоступна'}
              </p>
            )}
            {data.nodes.map((n) => (
              <label key={n.id} className="flex items-center gap-2">
                <input
                  type="checkbox"
                  disabled={!data.release || busy || active || !data.candidates[n.id]?.eligible}
                  checked={selected.includes(n.id)}
                  onChange={(e) =>
                    choose(e.target.checked ? [...selected, n.id] : selected.filter((x) => x !== n.id))
                  }
                />
                <span className="min-w-0 break-words">
                  <span className="block font-medium">{n.name}</span>
                  <span className="block text-sm text-[var(--axo-text-muted)]">
                    {agentDetails(n, data.candidates[n.id])}
                  </span>
                </span>
              </label>
            ))}
            {data.release && (
              <Button disabled={busy || active || !selected.length} onClick={start}>
                Обновить выбранных ({selected.length})
              </Button>
            )}
          </Card>
          <div className="flex flex-wrap items-baseline justify-between gap-2">
            <h2 className="font-semibold">История</h2>
            {data.checked && (
              <small className="text-[var(--axo-text-muted)]">
                Последняя проверка · {new Date(data.checked).toLocaleTimeString('ru-RU')}
              </small>
            )}
          </div>
          {!data.history.length && <p>Обновлений пока нет.</p>}
          {data.history.map((r) => (
            <Card key={r.id} className="break-words">
              {r.target_version} · {statusText(r.status)} · {new Date(r.created_at).toLocaleString()}
              {r.error_message && <p role="alert">{statusText(r.error_message)}</p>}
              {r.nodes?.map((n) => (
                <p key={n.node_id}>
                  {n.ordinal}. {n.node_name} · {n.phase === 'canary' ? 'Пробная группа' : 'Очередь'} ·{' '}
                  {statusText(n.status)}
                  {n.reason && ' · ' + statusText(n.reason)}
                </p>
              ))}
            </Card>
          ))}
        </>
      )}
    </div>
  );
}

function agentDetails(node, candidate) {
  const status = candidate?.agent_status || node.agent_status;
  if (candidate?.reason === 'missing' || (!candidate && status === 'not_installed'))
    return 'Агент отсутствует';
  const label =
    candidate?.message ||
    (status === 'online' ? 'В сети' : status === 'offline' ? 'Нет связи' : 'Нет данных');
  const version = candidate ? candidate.version : node.agent_version;
  return version ? label + ' · ' + version : label;
}

function statusText(value) {
  return (
    {
      waiting: 'Ожидает',
      in_progress: 'Устанавливается',
      succeeded: 'Готово',
      failed: 'Ошибка',
      blocked: 'Пропущено',
      rolling: 'Основная группа',
      canary: 'Пробная группа',
      'stopped after failure': 'Остановлено после сбоя',
      'one or more Agent updates failed': 'Не удалось обновить одного или нескольких агентов',
      'agent registration changed': 'Регистрация агента изменилась',
      'paired release changed': 'Сборка изменилась',
      restored: 'Возврат к предыдущей версии',
      'no update confirmation within one hour': 'За час обновление не подтверждено',
    }[value] || value
  );
}
