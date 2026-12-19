'use client';
import React, { useEffect, useState } from 'react';
import { Button } from '@/components/new/button';
import { Input } from '@/components/new/input';
import { Card } from '@/components/new/card';
import { Select } from '@/components/new/select';
import { pollVisible } from '@/components/new/operations/poll.cjs';

const labels = {
  pending: 'В очереди',
  leased: 'Получена агентом',
  running: 'Выполняется',
  succeeded: 'Готово',
  failed: 'Ошибка',
  canceled: 'Отмена',
};
const when = (time) => new Date(time).toLocaleString('ru-RU');
const valid = (id) => typeof id === 'string' && /^[A-Za-z0-9_-]{1,128}$/.test(id);
export function TaskLink({ node, id }) {
  if (!valid(id)) return null;
  return (
    <a
      className="underline break-all"
      href={'/new/nodes/' + encodeURIComponent(node) + '?tab=tasks&task=' + encodeURIComponent(id)}
    >
      Задача · {id}
    </a>
  );
}
export function InstallStatus({ api, base, node }) {
  const [recipe, set] = useState(null),
    [error, fail] = useState('');
  useEffect(() => {
    let live = true,
      done = false;
    const stop = pollVisible(async () => {
      if (done) return;
      try {
        const r = await api.get(base + '/recipes/latest');
        if (!live) return;
        set(r.recipe);
        fail('');
        done = r.recipe?.status !== 'running';
        if (done) stop();
      } catch (e) {
        if (live) fail(e.message);
      }
    }, 6000);
    return () => {
      live = false;
      stop();
    };
  }, [api, base]);
  const step = recipe?.steps?.find((s) => s.status === 'failed' || s.status === 'running');
  if (!error && (!recipe || recipe.status === 'success')) return null;
  return (
    <Card className="space-y-2">
      <strong>Установка · {step?.title || recipe?.status}</strong>
      {error && <p role="alert">Журнал установки недоступен. {error}</p>}
      {step?.error && <p role="alert">{step.error}</p>}
      {step?.result?.code && (
        <small className="block">
          {step.type} · {step.result.code}
        </small>
      )}
      <TaskLink node={node} id={step?.result?.task_id} />
      {step?.type === 'cdn.site' && (
        <a className="block underline" href={'?tab=site'}>
          Состояние сайта
        </a>
      )}
    </Card>
  );
}
export function Tasks({ api, base, node }) {
  const initial = new URLSearchParams(location.search).get('task') || '';
  const [search, edit] = useState(initial),
    [id, select] = useState(initial),
    [status, filter] = useState('');
  const [rows, set] = useState(null),
    [error, fail] = useState(''),
    [revision, retry] = useState(0);
  useEffect(() => {
    let live = true,
      failures = 0;
    set(null);
    fail('');
    if (id && !valid(id)) {
      fail('Проверьте ID задачи.');
      return;
    }
    const endpoint =
      base +
      '/agent/tasks' +
      (id ? '/' + encodeURIComponent(id) : '') +
      '?view=summary' +
      (!id && status ? '&status=' + status : '');
    const stop = pollVisible(async () => {
      try {
        const result = await api.get(endpoint);
        if (!live) return;
        const items = id ? [result] : result.tasks || [];
        if (id && (result.node_id !== node || result.id !== id))
          throw Error('Задача недоступна на этой ноде');
        fail('');
        set(items);
        failures = 0;
        if (!items.some((r) => ['pending', 'running', 'leased'].includes(r.status))) stop();
      } catch (e) {
        if (!live) return;
        fail(e.status === 404 ? 'Задача не найдена на этой ноде.' : e.message);
        if ([400, 401, 403, 404].includes(e.status) || ++failures >= 3) stop();
      }
    }, 5000);
    return () => {
      live = false;
      stop();
    };
  }, [api, base, id, status, node, revision]);
  function open(next) {
    const url = new URL(location.href);
    if (next) url.searchParams.set('task', next);
    else url.searchParams.delete('task');
    history.replaceState(history.state, '', url);
    edit(next);
    select(next);
    retry((i) => i + 1);
  }
  return (
    <div className="space-y-3">
      <form
        className="flex items-center flex-wrap gap-2"
        onSubmit={(e) => {
          e.preventDefault();
          open(search.trim());
        }}
      >
        <Input
          value={search}
          maxLength={128}
          placeholder="ID задачи"
          aria-label="ID задачи"
          onChange={(e) => edit(e.target.value)}
        />
        <Button type="submit">{search.trim() ? 'Найти' : 'Обновить'}</Button>
        {id ? (
          <Button type="button" variant="outline" onClick={() => open('')}>
            К списку задач
          </Button>
        ) : (
          <Select
            ariaLabel="Статус задачи"
            value={status}
            onChange={filter}
            options={[
              { value: '', label: 'Все статусы' },
              ...Object.entries(labels).map(([value, label]) => ({ value, label })),
            ]}
          />
        )}
      </form>
      {error && <p role="alert">{error}</p>}
      {!error && !rows && <p>Загрузка…</p>}
      {rows?.length === 0 && <p>Нет задач по выбранному фильтру</p>}
      {rows?.map((r) => (
        <Card key={r.id} className="space-y-2">
          <strong>{r.kind}</strong> · {labels[r.status] || r.status}
          <p className="break-all">
            <TaskLink node={node} id={r.id} />
          </p>
          <small>
            Создана {when(r.created_at)}
            {r.finished_at
              ? ' · Завершена ' + when(r.finished_at)
              : r.started_at
                ? ' · Начата ' + when(r.started_at)
                : ''}
          </small>
          {r.error_message && <p data-tone="bad">{r.error_message}</p>}
        </Card>
      ))}
    </div>
  );
}
