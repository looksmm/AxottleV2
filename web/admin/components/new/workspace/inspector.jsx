'use client';
import React, { useEffect, useRef, useState } from 'react';
import { Button } from '../button';
import { FormField as Field, Input } from '../input';
import { Dialog } from '../dialog';

const labels = {
  schedule: 'Сохранить расписание',
  sync: 'Синхронизировать сейчас',
  start: 'Запустить',
  stop: 'Остановить',
  restart: 'Перезапустить',
  logs: 'Открыть журнал',
  backup: 'Создать архив',
  restore: 'Восстановить в новую БД',
};
const when = (v) => (v ? new Date(v).toLocaleString('ru-RU') : '—');
const outcome = { running: 'Выполняется', failed: 'Ошибка', done: 'Завершено' };
export function Inspector({ project, id }) {
  const [data, set] = useState(null),
    [form, change] = useState({}),
    [error, fail] = useState(''),
    [note, report] = useState(''),
    [logs, show] = useState(null);
  const [pending, ask] = useState(null),
    [busy, lock] = useState(false);
  const ref = useRef(null);
  useEffect(() => () => ref.current?.abort(), []);
  async function run(action, archive) {
    if (ref.current) return;
    const task = new AbortController();
    ref.current = task;
    lock(true);
    fail('');
    report('');
    show(null);
    async function send(body) {
      const res = await fetch('/api/v1/remnawave/connections/' + encodeURIComponent(id) + '/inspector', {
        method: body ? 'POST' : 'GET',
        headers: { 'X-Axottle-Project': project, 'Content-Type': 'application/json' },
        cache: 'no-store',
        signal: task.signal,
        body: body ? JSON.stringify(body) : undefined,
      });
      const v = await res.json().catch(() => null);
      if (!res.ok || !v)
        throw Error(res.status === 403 ? 'Недостаточно прав' : v?.error || 'Инспектор недоступен');
      return v;
    }
    try {
      if (action) {
        const r = await send({
          action,
          archive,
          confirm: id,
          revision: data.revision,
          ...(action === 'schedule' ? form : {}),
        });
        if (action === 'logs') {
          show(r.logs);
          return;
        }
        report(r.result || 'Операция завершена');
      }
      const value = await send();
      if (value.connection_id !== id) throw Error('Подключение изменилось');
      set(value);
      change({
        enabled: value.enabled,
        hours: value.hours,
        partial: value.partial,
        interval: value.interval,
      });
    } catch (e) {
      if (!task.signal.aborted) {
        fail(e.message);
        set(null);
      }
    } finally {
      ref.current = null;
      lock(false);
    }
  }
  const field = (k, title) => (
    <Field label={title}>
      <Input
        type="number"
        min={1}
        max={168}
        value={form[k] ?? ''}
        onChange={(e) => change({ ...form, [k]: e.target.value === '' ? '' : Number(e.target.value) })}
      />
    </Field>
  );
  const toggle = (k, title) => (
    <label className="flex items-center gap-2">
      <input
        type="checkbox"
        checked={!!form[k]}
        onChange={(e) => change({ ...form, [k]: e.target.checked })}
      />
      {title}
    </label>
  );
  const btn = (action, archive) =>
    data?.actions.includes(action) && (
      <Button
        key={action}
        disabled={
          busy ||
          data.busy ||
          (action === 'schedule' &&
            [form.hours, form.interval].some((n) => !Number.isInteger(n) || n < 1 || n > 168))
        }
        variant="outline"
        onClick={() => (action === 'logs' ? run(action) : ask({ action, archive }))}
      >
        {labels[action]}
      </Button>
    );
  return (
    <section className="grid gap-3 border-t border-[var(--axo-border)] pt-4 text-sm">
      <Button className="justify-self-start" variant="outline" loading={busy} onClick={() => run()}>
        {data ? 'Обновить инспектор' : 'Инспектор Remnawave'}
      </Button>
      {error && <p role="alert">{error}</p>}
      {note && <p role="status">{note}</p>}
      {data && (
        <>
          {data.operation && (
            <p>
              {labels[data.operation]} ·{' '}
              {data.outcome === 'running' && !data.busy ? 'Результат не подтверждён' : outcome[data.outcome]}
            </p>
          )}
          <h3 className="font-semibold">Синхронизация пользователей</h3>
          <p>
            Последняя попытка · {when(data.attempt)}
            <br />
            Полный снимок · {when(data.synced)}
            <br />
            Активные · {when(data.active)}
            <br />
            Следующая проверка · {data.enabled ? when(data.next) : 'Выключена'}
          </p>
          {data.problem && <p role="alert">Ответ API не подтверждён. Предыдущий снимок сохранён.</p>}
          <fieldset
            className="grid gap-3 md:grid-cols-2"
            disabled={!data.actions.includes('schedule') || busy || data.busy}
          >
            {toggle('enabled', 'Запускать по расписанию')}
            {field('hours', 'Полный снимок каждые, ч')}
            {toggle('partial', 'Уточнять число активных отдельно')}
            {form.partial && field('interval', 'Счётчик активных каждые, ч')}
          </fieldset>
          <div className="flex flex-wrap gap-2">
            {btn('schedule')}
            {btn('sync')}
          </div>
          <h3 className="font-semibold">Служба Docker Compose</h3>
          {data.service ? (
            <>
              <p>
                {data.service} · {data.state}
              </p>
              <div className="flex flex-wrap gap-2">
                {btn('logs')}
                {data.state !== 'unknown' &&
                  (data.state === 'running' ? (
                    <>
                      {btn('stop')}
                      {btn('restart')}
                    </>
                  ) : (
                    btn('start')
                  ))}
              </div>
              {logs && (
                <>
                  <p>До 60 последних событий. Отображаются время UTC и уровень.</p>
                  <pre className="overflow-auto max-h-56">{logs.join('\n') || 'Журнал пуст'}</pre>
                </>
              )}
            </>
          ) : (
            <p>Для этого подключения нет доступа к локальной службе.</p>
          )}
          <h3 className="font-semibold">База Remnawave</h3>
          {data.source ? (
            <>
              <p>
                Источник · {data.source}. Назначение ·{' '}
                {data.target ? 'новая база в ' + data.target : 'восстановление недоступно'}.
              </p>
              {btn('backup')}
              {(data.archives || []).map((name) => (
                <div key={name} className="flex flex-wrap gap-2 items-center">
                  <span className="break-all">{name}</span>
                  {btn('restore', name)}
                </div>
              ))}
            </>
          ) : (
            <p>Требуется подключение PostgreSQL на сервере Core и право просмотра архивов.</p>
          )}
        </>
      )}
      {pending && (
        <Dialog open title={labels[pending.action]} onClose={() => ask(null)}>
          <p className="mb-4 break-words">
            {pending.archive
              ? 'Архив ' +
                pending.archive +
                ' будет проверен и восстановлен в отдельную базу на ' +
                data.target +
                '.'
              : pending.action === 'schedule'
                ? form.enabled
                  ? 'Проверки начнутся в течение минуты.'
                  : 'Остановить автоматические проверки?'
                : pending.action === 'sync'
                  ? 'Обновить снимок пользователей из API?'
                  : pending.action === 'backup'
                    ? 'Создать зашифрованный архив базы ' + data.source + '?'
                    : 'Служба ' + data.service + '. Возможен краткий перерыв в работе.'}
          </p>
          <Button
            onClick={() => {
              ask(null);
              run(pending.action, pending.archive);
            }}
          >
            Подтвердить
          </Button>
        </Dialog>
      )}
    </section>
  );
}
