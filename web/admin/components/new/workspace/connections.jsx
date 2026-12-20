// The same project-scoped screen is used by both admin builds.
export function createConnections({ React, Button, Input, Field, Modal, Inspector }) {
  const format = (v) => (v ? new Date(v).toLocaleString('ru-RU') : 'Ещё не выполнялась');
  const labels = {
    nodes: 'Ноды',
    agents: 'Агенты',
    pages: 'Страницы подписок',
    flows: 'Действующие Flow',
    services: 'Служебные ресурсы',
    backups: 'Профили резервного копирования',
  };
  return function Connections({ project }) {
    const [state, set] = React.useState(null),
      [busy, lock] = React.useState(''),
      [error, fail] = React.useState('');
    const [mode, open] = React.useState(''),
      [notice, report] = React.useState(''),
      [confirm, type] = React.useState('');
    const pending = React.useRef(null);
    const item = state?.item,
      details = state?.details;
    const path = item ? '/' + encodeURIComponent(item.id) : '';
    const close = () => {
      open('');
      type('');
      fail('');
    };
    async function run(action, body) {
      if (pending.current) return;
      const task = new AbortController();
      pending.current = task;
      lock(action);
      fail('');
      report('');
      async function send(suffix = '', method = 'GET', data) {
        const res = await fetch('/api/v1/remnawave/connections' + suffix, {
          signal: task.signal,
          method,
          cache: 'no-store',
          credentials: 'same-origin',
          headers: { 'X-Axottle-Project': project, ...(data ? { 'Content-Type': 'application/json' } : {}) },
          body: data ? JSON.stringify(data) : undefined,
        });
        const doc = await res.json().catch(() => null);
        if (task.signal.aborted) throw Error('cancelled');
        if (!res.ok || !doc || doc.ok === false) {
          if (action === 'save' || action === 'remove') close();
          if (res.status === 401) throw Error('Сессия истекла. Войдите в панель заново.');
          if (res.status === 403) throw Error('Недостаточно прав для этой операции.');
          if (res.status === 409) {
            throw Error(doc?.error || 'Подключение изменилось. Обновите список.');
          }
          if (action === 'test')
            throw Error(
              'Проверка API не пройдена. Проверьте адрес, токен и доступ к сквадам. ' + (doc?.error || ''),
            );
          if (doc?.failed_resources?.length)
            throw Error('Не получены данные Remnawave — ' + doc.failed_resources.join(', '));
          throw Error(doc?.error || 'Панель не ответила. Повторите запрос.');
        }
        return doc;
      }
      async function load() {
        const data = await send();
        const row = data.connections.find((i) => i.project_id === project);
        const info = row ? await send('/' + encodeURIComponent(row.id) + '/overview') : null;
        if (
          row &&
          (info.connection_id !== row.id || info.project_id !== project || info.revision !== row.revision)
        )
          throw Error('Данные изменились во время загрузки. Обновите список.');
        set({ item: row, details: info, manage: data.can_manage });
      }
      try {
        if (action === 'reload') await load();
        else {
          try {
            if (action === 'save') {
              await send(path, item ? 'PATCH' : 'POST', body);
              close();
              report('Настройки сохранены. Проверьте подключение к API.');
            } else if (action === 'remove') {
              await send(path + '?revision=' + encodeURIComponent(details.revision), 'DELETE');
              close();
              report('Подключение удалено.');
            } else {
              const result = await send(path + '/' + action, 'POST', {});
              report(
                action === 'test'
                  ? 'API ответил и вернул список внутренних сквадов.'
                  : 'Синхронизация завершена. Нод — ' +
                      result.nodes_count +
                      ', профилей — ' +
                      result.config_profiles_count +
                      ', сквадов — ' +
                      result.squads_count +
                      '.',
              );
            }
          } finally {
            if (!task.signal.aborted) await load();
          }
        }
      } catch (e) {
        if (!task.signal.aborted) fail(e.message);
      } finally {
        if (!task.signal.aborted) {
          pending.current = null;
          lock('');
        }
      }
    }
    React.useEffect(() => {
      run('reload');
      return () => {
        pending.current?.abort();
        pending.current = null;
      };
    }, [project]);
    function save(e) {
      e.preventDefault();
      const f = new FormData(e.currentTarget);
      const name = f.get('name').trim(),
        api_url = f.get('api_url').trim().replace(/\/+$/, ''),
        api_token = f.get('token').trim();
      if (!name || !api_url || (!api_token && (!item || api_url !== item.api_url))) {
        fail('Укажите название, адрес API и токен. При смене адреса нужен новый токен.');
        return;
      }
      run('save', { name, api_url, api_token, ...(item ? { revision: item.revision } : {}) });
    }
    const start = (action) => {
      fail('');
      report('');
      open(action);
      type('');
    };
    const connected = item?.status === 'connected';
    const canManage = state?.manage;
    return (
      <div className="space-y-4" data-engine-screen="connections">
        <div className="flex items-center justify-between gap-3">
          <h1 className="text-2xl font-semibold">Remnawave</h1>
          <Button
            variant="outline"
            loading={busy === 'reload'}
            disabled={!!busy}
            onClick={() => run('reload')}
          >
            Обновить
          </Button>
        </div>
        {notice && <p role="status">{notice}</p>}
        {error && !mode && <p role="alert">{error}</p>}
        {state && (
          <section className="axo-ext-card grid gap-4">
            {!item ? (
              <>
                <h2 className="font-semibold">Нет подключения</h2>
                <p>Подключите панель Remnawave для работы с нодами, профилями и сквадами этого проекта.</p>
                {canManage && (
                  <Button className="justify-self-start" disabled={!!busy} onClick={() => start('save')}>
                    Подключить панель
                  </Button>
                )}
              </>
            ) : (
              <>
                <div className="flex flex-wrap items-center justify-between gap-3">
                  <div className="min-w-0">
                    <h2 className="break-all text-lg font-semibold">{item.name}</h2>
                    <p className="break-all text-sm text-[var(--axo-text-muted)]">{item.api_url}</p>
                  </div>
                  <span className="inline-flex items-center gap-2 text-sm font-medium">
                    <span
                      aria-hidden="true"
                      className="h-2 w-2 rounded-full"
                      style={{
                        background: connected
                          ? 'var(--axo-success, #19b681)'
                          : item.status === 'error'
                            ? 'var(--axo-danger, #e15353)'
                            : 'var(--axo-text-muted)',
                      }}
                    />
                    {connected
                      ? 'Подключено'
                      : item.status === 'error'
                        ? 'Ошибка подключения'
                        : 'Ожидает проверки'}
                  </span>
                </div>
                <dl className="grid gap-3 sm:grid-cols-2 text-sm">
                  <div>
                    <dt className="text-[var(--axo-text-muted)]">Последняя проверка</dt>
                    <dd className="font-medium">{format(item.last_test_at)}</dd>
                  </div>
                  <div>
                    <dt className="text-[var(--axo-text-muted)]">Успешная синхронизация</dt>
                    <dd className="font-medium">{format(item.last_sync_at)}</dd>
                  </div>
                </dl>
                {canManage && (
                  <div className="flex flex-wrap gap-2">
                    <Button disabled={!!busy} loading={busy === 'test'} onClick={() => run('test')}>
                      Проверить API
                    </Button>
                    <Button
                      variant="outline"
                      disabled={!!busy}
                      loading={busy === 'sync'}
                      onClick={() => run('sync')}
                    >
                      Синхронизировать
                    </Button>
                    <Button variant="ghost" disabled={!!busy} onClick={() => start('save')}>
                      Изменить
                    </Button>
                  </div>
                )}
                <p className="text-sm text-[var(--axo-text-muted)]">
                  Проверка запрашивает список сквадов. Синхронизация обновляет сведения о нодах и проверяет
                  доступность профилей и сквадов.
                </p>
              </>
            )}
          </section>
        )}
        {details && (
          <section className="axo-ext-card grid gap-3">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <h2 className="text-lg font-semibold">Связи проекта</h2>
              <span className="text-sm text-[var(--axo-text-muted)]">
                Нод в снимке Remnawave · {details.snapshot_nodes}
              </span>
            </div>
            <dl className="grid gap-4 sm:grid-cols-2 lg:grid-cols-3">
              {Object.entries(labels).map(([id, label]) => (
                <div
                  key={id}
                  className="flex items-center justify-between gap-3 border-b border-[var(--axo-border)] py-2"
                >
                  <dt className="text-sm">{label}</dt>
                  <dd className="font-semibold">{details.dependencies[id]}</dd>
                </div>
              ))}
            </dl>
            {details.users_at && (
              <p className="text-sm">
                Пользователей в снимке · {details.total_users} · {format(details.users_at)}
              </p>
            )}
            {Inspector && <Inspector key={details.connection_id+details.revision} id={details.connection_id} project={project} />}
            {canManage &&
              (details.can_remove ? (
                <Button
                  className="justify-self-start"
                  disabled={!!busy}
                  variant="outline"
                  onClick={() => start('remove')}
                >
                  Удалить подключение
                </Button>
              ) : (
                <p className="text-sm text-[var(--axo-text-muted)]">
                  Перед удалением освободите связанные ресурсы проекта.
                </p>
              ))}
          </section>
        )}
        {mode === 'save' && (
          <Modal
            open
            title={item ? 'Изменить подключение' : 'Подключить панель'}
            onClose={() => {
              if (!busy) close();
            }}
          >
            <form className="space-y-4" onSubmit={save}>
              <Field label="Название" required>
                <Input required name="name" aria-label="Название" defaultValue={item?.name} maxLength={120} />
              </Field>
              <Field label="URL API" required>
                <Input
                  required
                  name="api_url"
                  type="url"
                  aria-label="URL API"
                  defaultValue={item?.api_url}
                  placeholder="https://panel.example.com"
                />
              </Field>
              <Field label="Токен API" required={!item}>
                <Input
                  name="token"
                  aria-label="Токен API"
                  autoComplete="new-password"
                  type="password"
                  required={!item}
                />
              </Field>
              {item && (
                <p>
                  Для смены адреса укажите новый токен. Чтобы сохранить текущий токен, оставьте поле пустым.
                </p>
              )}
              {error && <p role="alert">{error}</p>}
              <Button type="submit" disabled={!!busy} loading={busy === 'save'}>
                Сохранить
              </Button>
            </form>
          </Modal>
        )}
        {mode === 'remove' && item && (
          <Modal
            open
            title="Удалить подключение?"
            onClose={() => {
              if (!busy) close();
            }}
          >
            <div className="space-y-4">
              <p>AxottleV2 удалит сохранённый токен и локальные снимки. Данные в Remnawave сохранятся.</p>
              <Field label={'Введите ' + item.name}>
                <Input
                  value={confirm}
                  aria-label="Название подключения"
                  onChange={(e) => type(e.target.value)}
                />
              </Field>
              {error && <p role="alert">{error}</p>}
              <Button
                variant="danger"
                disabled={!!busy || confirm !== item.name || !details.can_remove}
                onClick={() => run('remove')}
              >
                Удалить
              </Button>
            </div>
          </Modal>
        )}
      </div>
    );
  };
}
