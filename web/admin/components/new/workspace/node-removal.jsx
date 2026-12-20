'use client';
import { useEffect, useState } from 'react';
import { Trash2 } from 'lucide-react';
import { request } from '@/lib/api';
import { useSession } from '@/lib/state';
import { Button } from '../button';
import { Dialog } from '../dialog';
import { Input } from '../input';

export function NodeRemoval({ id, project, compact = false }) {
  const { can } = useSession();
  const [open, setOpen] = useState(false);
  if (!can('nodes.delete') || !project || !id) return null;
  return (
    <>
      <Button
        type="button"
        aria-label="Удалить ноду"
        title="Удалить ноду"
        variant="outline"
        size={compact ? 'icon' : 'sm'}
        onClick={() => setOpen(true)}
      >
        <Trash2 size={16} aria-hidden />
        {!compact && 'Удалить ноду'}
      </Button>
      {open && (
        <RemovalDialog key={project + '/' + id} id={id} project={project} close={() => setOpen(false)} />
      )}
    </>
  );
}

function RemovalDialog({ id, project, close }) {
  const path = 'nodes/' + encodeURIComponent(id);
  const [attempt, retry] = useState(0);
  const [preview, show] = useState(null);
  const [choice, choose] = useState('');
  const [input, type] = useState('');
  const [busy, saving] = useState(false);
  const [error, fail] = useState('');
  useEffect(() => {
    const controller = new AbortController();
    request(path + '/removal', { project, signal: controller.signal })
      .then((data) => {
        if (controller.signal.aborted) return;
        if (data.id !== id || !Array.isArray(data.blockers)) throw new Error('Проверьте версию панели.');
        show(data);
        choose(data.remote_id ? '' : 'local');
      })
      .catch((e) => {
        if (!controller.signal.aborted) fail(e.message);
      });
    return () => controller.abort();
  }, [id, project, path, attempt]);

  const remote = choice === 'both';
  const allowed =
    preview &&
    !preview.blockers.length &&
    !error &&
    !busy &&
    choice &&
    (!remote || !preview.remote_blocker) &&
    input === preview.name;
  async function remove() {
    if (!allowed) return;
    saving(true);
    try {
      const result = await request(path + (remote ? '?remnawave=true' : '?remnawave=false'), {
        method: 'DELETE',
        project,
        body: {
          confirm_name: input,
          address: preview.address,
          remote_id: preview.remote_id,
          remote_name: preview.remote_name,
          remote_address: preview.remote_address,
        },
      });
      if (!result.ok || result.id !== id || result.remnawave_deleted !== remote)
        throw new Error('Проверьте состояние ноды в списке.');
      window.location.replace('/new/nodes?from=node');
    } catch (e) {
      saving(false);
      fail(e.message);
    }
  }
  function refresh() {
    show(null);
    choose('');
    type('');
    fail('');
    retry((i) => i + 1);
  }
  function option(value, title, description, disabled = false) {
    return (
      <label className="flex items-start gap-3">
        <input
          type="radio"
          name="removal-scope"
          disabled={busy || disabled}
          className="mt-1"
          checked={choice === value}
          onChange={() => {
            choose(value);
            type('');
          }}
        />
        <span>
          <strong>{title}</strong>
          <span className="block text-[var(--axo-text-muted)]">{description}</span>
        </span>
      </label>
    );
  }
  return (
    <Dialog
      open
      size="sm"
      title="Удаление ноды"
      onClose={() => !busy && close()}
      footer={
        <>
          <Button type="button" variant="outline" disabled={busy} onClick={close}>
            Отмена
          </Button>
          {error || preview?.blockers.length > 0 ? (
            <Button type="button" onClick={refresh}>
              Проверить снова
            </Button>
          ) : (
            <Button type="button" variant="danger" loading={busy} disabled={!allowed} onClick={remove}>
              {remote ? 'Удалить из обеих панелей' : 'Удалить карточку'}
            </Button>
          )}
        </>
      }
    >
      <div className="space-y-4 break-words text-sm">
        {error ? (
          <p role="alert">{error}</p>
        ) : !preview ? (
          <p role="status">Проверяем связи ноды…</p>
        ) : (
          <>
            <div>
              <strong>{preview.name}</strong>
              <p className="text-[var(--axo-text-muted)]">
                {[...new Set([preview.address, preview.domain].filter(Boolean))].join(' · ')}
              </p>
              {preview.remote_name && (
                <p>
                  Remnawave · {preview.remote_name} · {preview.remote_address}
                </p>
              )}
            </div>
            {preview.blockers.length ? (
              preview.blockers.map((message) => (
                <p role="alert" key={message}>
                  {message}
                </p>
              ))
            ) : (
              <>
                {preview.remote_id ? (
                  <>
                    {option(
                      'both',
                      'Из AxottleV2 и Remnawave',
                      preview.remote_blocker ||
                        'Удалится отключённая нода и её карточка. Повторная регистрация создаст новый UUID.',
                      !!preview.remote_blocker,
                    )}
                    {option(
                      'local',
                      'Только из AxottleV2',
                      'Запись в Remnawave может по-прежнему занимать имя или адрес.',
                    )}
                  </>
                ) : (
                  <p>Удалится только карточка AxottleV2. Связи с Remnawave нет.</p>
                )}
                {preview.profile_hosts > 0 && (
                  <p>
                    С профилем связано хостов по последней синхронизации — {preview.profile_hosts}. Профиль и
                    хосты сохранятся. На новую ноду они автоматически не перенесутся.
                  </p>
                )}
                <p className="text-[var(--axo-text-muted)]">
                  Файлы и службы на сервере останутся.{preview.agent && ' Агент потеряет доступ к панели.'}
                </p>
                {choice && (
                  <label className="block">
                    Для подтверждения введите <strong>{preview.name}</strong>
                    <Input
                      className="mt-2"
                      aria-label="Название ноды для подтверждения"
                      autoComplete="off"
                      disabled={busy}
                      value={input}
                      onChange={(e) => type(e.target.value)}
                    />
                  </label>
                )}
              </>
            )}
          </>
        )}
      </div>
    </Dialog>
  );
}
