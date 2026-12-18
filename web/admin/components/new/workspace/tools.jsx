// The same React tree, project scope and shared controls as the host application.
export function createWorkspace({
  React,
  Button,
  Input,
  Field,
  Modal,
  current,
  mode,
  History,
  Connections = null,
  embedded = false,
}) {
  const { useState, useEffect } = React;
  const date = (value) =>
    new Date(value).toLocaleString('ru-RU', { dateStyle: 'medium', timeStyle: 'short' });
  const scope = () => current().id || '';
  function subscribe(next) {
    let old = current().signal,
      live = true;
    const move = () =>
      queueMicrotask(() => {
        if (!live) return;
        old = current().signal;
        old.addEventListener('abort', move, { once: true });
        next();
      });
    old.addEventListener('abort', move, { once: true });
    return () => {
      live = false;
      old.removeEventListener('abort', move);
    };
  }
  async function request(resource, project, body, method, signal) {
    const res = await fetch('/api/v1/workspace/' + resource, {
      method: method || (body ? 'POST' : 'GET'),
      cache: 'no-store',
      credentials: 'same-origin',
      signal,
      headers: {
        ...(project ? { 'X-Axottle-Project': project } : {}),
        ...(body ? { 'Content-Type': 'application/json' } : {}),
      },
      body: body ? JSON.stringify(body) : undefined,
    });
    const data = await res.json().catch(() => null);
    if (!res.ok || !data) throw Error(data?.error || 'Панель не ответила. Обновите страницу.');
    return data;
  }
  function archiveIssue(issue) {
    return (
      {
        permission: 'Не хватает прав на эту операцию.',
        createdb: 'Для восстановления в отдельную базу нужна роль PostgreSQL с правом CREATEDB.',
        pg_restore: 'Установите pg_restore на сервере панели.',
        pg_dump: 'Установите pg_dump на сервере панели.',
        archive_storage: 'Проверьте каталог данных и ключ установки.',
        postgres_uri: 'Укажите подключение к PostgreSQL в формате URI.',
      }[issue] || 'Проверьте права и настройки PostgreSQL.'
    );
  }
  function Copy({ value, label = 'Скопировать' }) {
    const [msg, set] = useState('');
    return (
      <Button
        type="button"
        variant="outline"
        onClick={async () => {
          try {
            await navigator.clipboard.writeText(value);
            set('Скопировано');
          } catch {
            set('Выделите и скопируйте вручную');
          }
        }}
      >
        {msg || label}
      </Button>
    );
  }
  function Login() {
    const [enabled, enable] = useState(false),
      [busy, lock] = useState(false),
      [err, fail] = useState(''),
      [code, setCode] = useState(null);
    const started = React.useRef(false);
    async function run(finish) {
      lock(true);
      fail('');
      try {
        const data = await request(
          'telegram/' + (finish ? 'finish' : 'login'),
          '',
          finish ? { totp_code: code || '' } : {},
        );
        if (data.totp_required) setCode('');
        else if (data.ok) location.replace('/new');
        else if (data.url) location.assign(data.url);
      } catch (e) {
        fail(e.message);
        setCode(null);
      } finally {
        lock(false);
      }
    }
    useEffect(() => {
      if (started.current) return;
      started.current = true;
      const state = new URLSearchParams(location.search).get('telegram');
      if (state === 'finish' || state === 'error') history.replaceState(history.state, '', location.pathname);
      if (state === 'error') fail('Не удалось подтвердить Telegram. Повторите вход.');
      request('telegram/status', '')
        .then((d) => enable(d.enabled))
        .catch(() => {});
      if (state === 'finish') run(true);
    }, []);
    if (!enabled && !err && code === null && !busy) return null;
    return (
      <>
        {err && <p role="alert">{err}</p>}
        {code !== null && (
          <Input
            aria-label="Код 2FA Telegram"
            inputMode="numeric"
            autoComplete="one-time-code"
            placeholder="Код двухфакторной защиты"
            value={code}
            onChange={(e) => setCode(e.target.value)}
            onKeyDown={(e) => {
              if (e.key === 'Enter') {
                e.preventDefault();
                if (!busy) run(true);
              }
            }}
          />
        )}
        <Button
          type="button"
          size="lg"
          className="w-full"
          variant="outline"
          disabled={busy}
          onClick={() => run(code !== null)}
        >
          {code === null ? 'Войти через Telegram' : 'Подтвердить код'}
        </Button>
      </>
    );
  }
  function Panel({ project }) {
    const path = { auth: 'telegram', mcp: 'keys', backups: 'archives', nodes: 'fleet', home: 'checklist' }[
      mode
    ];
    const [data, set] = useState(null),
      [error, fail] = useState(''),
      [busy, lock] = useState(false);
    const [tick, refresh] = React.useReducer((n) => n + 1, 0);
    const [confirm, ask] = useState(null),
      [password, pass] = useState(''),
      [totp, code] = useState('');
    const [name, rename] = useState(''),
      [days, ttl] = useState('30'),
      [token, show] = useState('');
    const [secret, change] = useState(''),
      [client, identify] = useState(null);
    const [ids, select] = useState([]),
      [batch, files] = useState(null),
      [notice, note] = useState('');
    useEffect(() => {
      const ctrl = new AbortController();
      request(path, project, null, 'GET', ctrl.signal)
        .then((result) => {
          if (ctrl.signal.aborted) return;
          set(result);
          fail('');
          if (result.nodes) select((old) => old.filter((id) => result.nodes.some((n) => n.id === id)));
        })
        .catch((e) => {
          if (!ctrl.signal.aborted) fail(e.message);
        });
      return () => ctrl.abort();
    }, [tick]);
    const close = () => {
      ask(null);
      pass('');
      code('');
      fail('');
    };
    async function submit() {
      if (busy || !confirm) return;
      lock(true);
      fail('');
      note('');
      try {
        const value = await request(
          confirm.path,
          project,
          confirm.remove ? null : { ...confirm.input, password, totp_code: totp },
          confirm.remove ? 'DELETE' : 'POST',
        );
        if (value.url) {
          location.assign(value.url);
          return;
        }
        if (value.token) {
          show(value.token);
          rename('');
        }
        if (value.files) {
          files(value);
          select([]);
        }
        if (value.revoked !== undefined) {
          show('');
          files(null);
        }
        if (path === 'telegram') {
          change('');
          identify(null);
        }
        note(value.database ? 'Проверенная копия базы — ' + value.database : confirm.done || 'Готово');
        close();
        refresh();
      } catch (e) {
        fail(e.message);
      } finally {
        pass('');
        code('');
        lock(false);
      }
    }
    if (mode === 'home') {
      if (error)
        return (
          <p role="alert">
            {error}{' '}
            <Button variant="outline" onClick={refresh}>
              Повторить
            </Button>
          </p>
        );
      if (!data) return null;
      const titles = {
        connections: 'Подключить Remnawave',
        nodes: 'Проверить связь с агентом',
        flows: 'Опубликовать первый Flow',
        totp: 'Включить двухфакторную защиту',
      };
      const href = {
        connections: '/new/connections',
        nodes: '/new/nodes',
        flows: embedded ? '/new/connection-units' : '/new/connection-units?section=flows',
        totp: embedded ? '/new/profile' : '/new/settings?tab=accounts',
      };
      return (
        <details className="axo-ext-card mt-4" data-engine-screen="checklist">
          <summary className="cursor-pointer font-semibold">
            Настройка проекта · {data.steps.filter((step) => step.done).length} из {data.steps.length}
          </summary>
          {data.steps.map((step) => (
            <div key={step.id} className="axo-studio-bar">
              <a className="axo-action" href={href[step.id]}>
                {titles[step.id]}
              </a>
              <span>{step.done ? 'Готово' : 'Ожидает'}</span>
            </div>
          ))}
          <Button type="button" variant="outline" onClick={refresh}>
            Проверить заново
          </Button>
        </details>
      );
    }
    const changeProvider = (enabled) =>
      ask({
        title: enabled ? 'Сохранить вход через Telegram' : 'Отключить вход через Telegram',
        path,
        input: { enabled, client_id: client ?? data.client_id, client_secret: secret },
      });
    return (
      <section className="space-y-4" data-engine-screen={mode}>
        {mode !== 'nodes' && (
          <div className="axo-studio-bar">
            <h1 className="text-xl font-semibold">
              {{ auth: 'Способы входа', mcp: 'Доступ MCP', backups: 'Резервные копии' }[mode]}
            </h1>
            <Button variant="outline" type="button" disabled={busy} onClick={refresh}>
              Обновить
            </Button>
          </div>
        )}
        {error && !confirm && <p role="alert">{error}</p>}
        {notice && <p role="status">{notice}</p>}
        {!data && !error && <p role="status">Загружаем…</p>}
        {mode === 'auth' && data && (
          <>
            <section className="axo-ext-card space-y-3">
              <h2>Telegram · {data.enabled ? 'включён' : 'выключен'}</h2>
              <p>
                Вход по паролю сохраняется. Если включена двухфакторная защита, код потребуется и после входа
                через Telegram.
              </p>
              {data.can_manage && (
                <>
                  {data.callback ? (
                    <>
                      <p>В BotFather откройте Web Login, добавьте адрес панели и этот адрес возврата.</p>
                      <div className="axo-studio-bar">
                        <code className="break-all">{data.callback}</code>
                        <Copy value={data.callback} />
                      </div>
                      <Field label="Client ID">
                        <Input
                          inputMode="numeric"
                          value={client ?? data.client_id}
                          onChange={(e) => identify(e.target.value.trim())}
                        />
                      </Field>
                      <Field label="Client Secret">
                        <Input
                          type="password"
                          autoComplete="new-password"
                          value={secret}
                          placeholder={
                            data.configured
                              ? 'Оставьте пустым, чтобы сохранить текущий ключ'
                              : 'Из настроек Web Login'
                          }
                          onChange={(e) => change(e.target.value)}
                        />
                      </Field>
                      <div className="axo-studio-bar">
                        <Button onClick={() => changeProvider(true)}>
                          {data.enabled ? 'Сохранить' : 'Включить'}
                        </Button>
                        {data.enabled && (
                          <Button variant="outline" onClick={() => changeProvider(false)}>
                            Отключить
                          </Button>
                        )}
                      </div>
                    </>
                  ) : (
                    <p>Для настройки входа задайте HTTPS-адрес панели в AXOTTLE_PUBLIC_URL.</p>
                  )}
                </>
              )}
            </section>
            <section className="axo-ext-card space-y-3">
              <h2>Моя учётная запись</h2>
              <p>
                {data.linked
                  ? 'Telegram привязан.'
                  : data.enabled
                    ? 'Подтвердите пароль и выберите аккаунт Telegram.'
                    : 'Сначала администратор должен включить вход.'}
              </p>
              {(data.linked || data.enabled) && (
                <Button
                  variant="outline"
                  onClick={() =>
                    ask({
                      title: data.linked ? 'Отвязать Telegram' : 'Привязать Telegram',
                      path: path + (data.linked ? '/unlink' : '/link'),
                    })
                  }
                >
                  {data.linked ? 'Отвязать Telegram' : 'Привязать Telegram'}
                </Button>
              )}
              <div className="axo-studio-bar">
                <a className="axo-action" href={embedded ? '/new/profile' : '/new/settings?tab=accounts'}>
                  Учётные записи и 2FA
                </a>
                <a className="axo-action" href={embedded ? '/new/settings' : '/new/settings?tab=telegram'}>
                  Настроить уведомления
                </a>
              </div>
            </section>
          </>
        )}
        {mode === 'mcp' && data && (
          <>
            <section className="axo-ext-card space-y-3">
              <h2>Текущий проект · только чтение</h2>
              <p>
                Клиент видит названия, ID и состояние нод и Flow. Подключение по Streamable HTTP с ключом
                Bearer.
              </p>
              <div className="axo-studio-bar">
                <code className="break-all">{location.origin}/api/v1/workspace/mcp</code>
                <Copy value={location.origin + '/api/v1/workspace/mcp'} label="Копировать адрес" />
              </div>
              <Field label="Название ключа">
                <Input
                  maxLength={80}
                  value={name}
                  onChange={(e) => rename(e.target.value)}
                  placeholder="Мой клиент"
                />
              </Field>
              <Field label="Срок действия в днях">
                <Input type="number" min={1} max={90} value={days} onChange={(e) => ttl(e.target.value)} />
              </Field>
              <Button
                disabled={!name.trim() || !Number.isInteger(+days) || +days < 1 || +days > 90}
                onClick={() =>
                  ask({ title: 'Создать ключ MCP', path, input: { label: name.trim(), days: +days } })
                }
              >
                Создать ключ
              </Button>
              {token && (
                <div className="space-y-2">
                  <p>Ключ виден только сейчас. Сохраните его в клиенте.</p>
                  <code className="break-all">{token}</code>
                  <div className="axo-studio-bar">
                    <Copy value={token} />
                    <Button variant="outline" onClick={() => show('')}>
                      Скрыть
                    </Button>
                  </div>
                </div>
              )}
            </section>
            <section className="axo-ext-card">
              <h2>Мои ключи · {data.keys.length}</h2>
              {data.keys.map((k) => (
                <div key={k.id} className="axo-studio-bar">
                  <strong>{k.label}</strong>
                  <span>До {date(k.expires_at)}</span>
                  <span>
                    {k.last_used_at ? 'Последний запрос ' + date(k.last_used_at) : 'Ещё не использован'}
                  </span>
                  <Button
                    variant="outline"
                    onClick={() =>
                      ask({ title: 'Отозвать ключ «' + k.label + '»', path: path + '/' + k.id, remove: true })
                    }
                  >
                    Отозвать
                  </Button>
                </div>
              ))}
            </section>
          </>
        )}
        {mode === 'backups' && data && (
          <>
            <section className="axo-ext-card space-y-3">
              <h2>Зашифрованные архивы панели</h2>
              <p>
                В архив входит база PostgreSQL. Храните ключ установки отдельно. Для восстановления создаётся
                отдельная база на этом сервере. Рабочая панель остаётся на текущей базе.
              </p>
              {data.can_create ? (
                <Button onClick={() => ask({ title: 'Создать резервную копию', path, done: 'Архив создан' })}>
                  Создать копию
                </Button>
              ) : (
                <p>{archiveIssue(data.create_issue)}</p>
              )}
              {data.archives.map((item) => (
                <div key={item.id} className="space-y-2">
                  <div className="axo-studio-bar">
                    <strong>{date(item.created_at)}</strong>
                    <span>{(item.size_bytes / 1048576).toFixed(2)} МБ</span>
                    {data.can_restore && (
                      <Button
                        variant="outline"
                        onClick={() =>
                          ask({
                            title: 'Восстановить в отдельную базу',
                            text:
                              'Архив от ' +
                              date(item.created_at) +
                              '. Для копии потребуется дополнительное место на этом сервере.',
                            path: path + '/' + item.id + '/restore',
                            input: { confirm: item.id },
                          })
                        }
                      >
                        Восстановить копию
                      </Button>
                    )}
                  </div>
                  {item.restored_db && (
                    <p className="break-all">
                      {date(item.restored_at)} · {item.restored_db}
                    </p>
                  )}
                </div>
              ))}
              {!data.can_restore && <p>{archiveIssue(data.restore_issue)}</p>}
            </section>
            <History key={tick} />
          </>
        )}
        {mode === 'nodes' && data && (
          <>
            <p>
              Подготовьте по одному файлу cloud-init для каждой карточки без агента. Передайте файл только
              выбранному серверу в поле User data. Ключ действует один час.
            </p>
            {!data.ready && <p>Укажите публичный HTTPS-адрес панели в AXOTTLE_PUBLIC_URL.</p>}
            {data.nodes.length === 0 && (
              <p>Нет свободных нод. Добавьте карточку без агента или отзовите неиспользованный ключ.</p>
            )}
            {data.nodes.map((n) => (
              <label key={n.id} className="flex items-center gap-2">
                <input
                  type="checkbox"
                  checked={ids.includes(n.id)}
                  onChange={(e) => select(e.target.checked ? [...ids, n.id] : ids.filter((i) => i !== n.id))}
                />
                {n.name}
              </label>
            ))}
            <div className="axo-studio-bar">
              <Button
                disabled={!data.ready || !ids.length || ids.length > 50 || !!batch}
                onClick={() =>
                  ask({
                    title: 'Подготовить cloud-init',
                    text: 'Выбрано нод — ' + ids.length,
                    path,
                    input: { node_ids: ids },
                  })
                }
              >
                Создать файлы
              </Button>
              <Button variant="outline" onClick={refresh}>
                Обновить
              </Button>
            </div>
            {batch && (
              <section className="axo-ext-card">
                <h2>Файлы доступны до закрытия окна</h2>
                {batch.files.map((f) => (
                  <div key={f.node_id} className="axo-studio-bar">
                    <strong>{f.name}</strong>
                    <Copy value={f.cloud_init} />
                    <Button
                      variant="outline"
                      onClick={() => {
                        const link = document.createElement('a');
                        link.download = f.node_id + '.yaml';
                        link.href = URL.createObjectURL(new Blob([f.cloud_init], { type: 'text/yaml' }));
                        link.click();
                        setTimeout(() => URL.revokeObjectURL(link.href), 10000);
                      }}
                    >
                      Скачать
                    </Button>
                  </div>
                ))}
                <Button variant="outline" onClick={() => files(null)}>
                  Скрыть файлы
                </Button>
              </section>
            )}
            {[...new Set(data.history.map((c) => c.batch_id))].map((id) => {
              const items = data.history.filter((c) => c.batch_id === id);
              const active = (c) => !c.used_at && !c.revoked_at && Date.parse(c.expires_at) > Date.now();
              return (
                <section className="axo-ext-card" key={id}>
                  <h2>До {date(items[0].expires_at)}</h2>
                  {items.map((c, i) => (
                    <div className="axo-studio-bar" key={i}>
                      <strong>{c.name}</strong>
                      <span>
                        {c.used_at
                          ? 'Подключена'
                          : c.revoked_at
                            ? 'Отозван'
                            : active(c)
                              ? 'Ожидает'
                              : 'Срок истёк'}
                      </span>
                    </div>
                  ))}
                  {items.some(active) && (
                    <Button
                      variant="outline"
                      onClick={() =>
                        ask({
                          title: 'Отозвать все неиспользованные ключи этой группы',
                          path: path + '/' + id,
                          remove: true,
                        })
                      }
                    >
                      Отозвать неиспользованные
                    </Button>
                  )}
                </section>
              );
            })}
          </>
        )}
        {confirm && (
          <Modal
            open
            title={confirm.title}
            size="sm"
            onClose={() => {
              if (!busy) close();
            }}
            footer={
              <>
                <Button variant="outline" disabled={busy} onClick={close}>
                  Отмена
                </Button>
                <Button loading={busy} disabled={busy || (!confirm.remove && !password)} onClick={submit}>
                  Подтвердить
                </Button>
              </>
            }
          >
            <div className="space-y-3">
              {confirm.text && <p>{confirm.text}</p>}
              {error && <p role="alert">{error}</p>}
              {!confirm.remove && (
                <>
                  <Field label="Текущий пароль">
                    <Input
                      type="password"
                      autoComplete="current-password"
                      value={password}
                      onChange={(e) => pass(e.target.value)}
                    />
                  </Field>
                  <Field label="Код 2FA, если включена">
                    <Input
                      inputMode="numeric"
                      autoComplete="one-time-code"
                      value={totp}
                      onChange={(e) => code(e.target.value)}
                    />
                  </Field>
                </>
              )}
            </div>
          </Modal>
        )}
      </section>
    );
  }
  function Scoped() {
    const project = React.useSyncExternalStore(subscribe, scope, scope);
    if (mode === 'connections' && project) return <Connections key={project} project={project} />;
    return project ? <Panel key={project} project={project} /> : <p>Выберите проект.</p>;
  }
  if (mode === 'login') return Login;
  if (mode === 'nodes')
    return ({ open, onClose }) =>
      open ? (
        <Modal open onClose={onClose} title="Массовая установка · cloud-init" size="lg">
          <Scoped />
        </Modal>
      ) : null;
  if (mode === 'mcp' || mode === 'home' || mode === 'connections') return Scoped;
  return Panel;
}
