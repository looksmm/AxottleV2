'use client';
import * as React from 'react';

// Bind to the panel's own components. The external export supplies its React
// instance too, so focus management, portals, themes and shortcuts are shared.
type Controls = {
  Button: typeof import('./button').Button;
  Modal: typeof import('./dialog').Dialog;
  Field: typeof import('./input').FormField;
  Input: typeof import('./input').Input;
  Select: typeof import('./select').Select;
  useLocale: () => { lang: string };
};
type Target = { id: string; name: string; domain: string };
type Site = { domain: string; template: string; unknown: string };
type Status = {
  state: 'pending' | 'verified' | 'disabled' | 'removing';
  backend?: string;
  target_id: string;
  connection_id: string;
  port: number;
  limit: number;
  listen_ip: string;
  target_ip: string;
  server_name: string;
  client_address?: string;
  domains?: string[];
  site?: Site;
  site_pending: boolean;
  site_healthy?: boolean;
  can_site: boolean;
  checked_at?: string;
  last_success_at?: string;
  observation?: 'offline' | 'stale' | 'fresh' | 'pending' | 'unknown';
  valid_for_seconds?: number;
  healthy?: boolean;
  updated_at: string;
};
type Change = {
  title: string;
  description: string;
  danger?: boolean;
  action: 'site' | 'verify' | 'switch' | 'remove';
  payload?: object;
};
type Snapshot = { status: Status; targets: Target[] };
type Props = { project: string; nodeId: string; signal?: AbortSignal };
const muted = 'text-[13px] text-[var(--axo-text-muted)] leading-relaxed';
const grid = 'grid grid-cols-1 sm:grid-cols-2 gap-4';
const box =
  'rounded-[var(--axo-radius-xl)] bg-[var(--axo-surface)] border border-[var(--axo-border)] shadow-[var(--axo-shadow-sm)] p-5 space-y-4';
const title = 'text-[15px] font-semibold text-[var(--axo-text)]';
const group = 'flex items-center flex-wrap gap-2';
const services = [
  { value: 'nginx', label: 'Nginx Stream' },
  { value: 'systemd', label: 'systemd-socket-proxyd' },
];
const templates = ['Inkdown', 'TextBench', 'JSONSmith', 'HueLab'].map((label) => ({
  value: label.toLowerCase(),
  label,
}));

async function relayRequest<T>(
  props: Props,
  action: string,
  payload: object,
  signal: AbortSignal,
): Promise<T> {
  const { nodeId, project } = props;
  signal.throwIfAborted();
  if (!project || sessionStorage.getItem('axo.workspace') !== project) throw Error('Проект изменился.');
  const response = await fetch('/api/v1/nodes/install/relay-' + action, {
    method: 'POST',
    cache: 'no-store',
    signal,
    headers: {
      'X-Axottle-Project': project,
      'Content-Type': 'application/json',
      'X-Axottle-Action': 'flow-tools',
    },
    body: JSON.stringify({ ...payload, node_id: nodeId }),
  });
  const data = await response.json().catch(() => null);
  signal.throwIfAborted();
  if (!response.ok || !data) throw Error(data?.error || 'HTTP ' + response.status);
  return data;
}

export function createRelayService({ Button, Modal, Field, Select, Input, useLocale }: Controls) {
  function useText() {
    const { lang } = useLocale();
    return (ru: string, en: string) => (lang === 'en' ? en : ru);
  }
  function Settings({
    snapshot,
    busy,
    ask,
    refresh,
  }: {
    snapshot: Snapshot;
    busy: boolean;
    ask: (op: Change) => void;
    refresh: () => void;
  }) {
    const { status: d, targets } = snapshot;
    const t = useText();
    const [expired, expire] = React.useState<Status>();
    React.useEffect(() => {
      if (d.observation !== 'fresh') return;
      const timer = setTimeout(() => expire(d), (d.valid_for_seconds ?? 0) * 1000);
      return () => clearTimeout(timer);
    }, [d]);
    const waiting = expired === d || d.observation === 'stale'
      ? t('Проверка устарела', 'Check expired')
      : d.observation === 'offline' ? t('Агент не на связи', 'Agent offline')
      : d.observation === 'pending' ? t('Идёт проверка', 'Checking')
      : d.observation !== 'fresh' ? t('Ожидаем проверку Watch', 'Waiting for Watch') : '';
    const current = d.backend || 'systemd';
    const [backend, setBackend] = React.useState(current);
    const [bridge, setBridge] = React.useState(d.target_id);
    const [port, setPort] = React.useState(String(d.port));
    const [limit, setLimit] = React.useState(String(d.limit));
    const [domain, setDomain] = React.useState(d.site?.domain || d.domains?.[0] || '');
    const [template, setTemplate] = React.useState(d.site?.template || 'inkdown');
    const [unknown, setUnknown] = React.useState(d.site?.unknown || 'reject');
    const active = d.state !== 'disabled';
    const locked = !!d.site || d.site_pending || d.state === 'removing';
    const state = {
      verified: t('Служба настроена', 'Configured'),
      pending: t('Требуется проверка', 'Verification required'),
      disabled: t('Отключён', 'Disabled'),
      removing: t('Отключение не подтверждено', 'Removal pending'),
    }[d.state];
    const validPort = /^[1-9]\d*$/.test(port) && (+port === 443 || (+port >= 1024 && +port <= 65535));
    const validLimit = /^[1-9]\d*$/.test(limit) && +limit >= 16 && +limit <= 4096;
    const available = targets.some((n) => n.id === bridge);
    const siteChanged =
      !d.site || d.site.domain !== domain || d.site.template !== template || d.site.unknown !== unknown;
    function site(enable: boolean) {
      ask({
        action: 'site',
        danger: !enable,
        title: enable ? t('Опубликовать сайт', 'Publish website') : t('Отключить сайт', 'Disable website'),
        description: enable
          ? t(
              'Сайт ' +
                domain +
                ' будет доступен всем посетителям ноды. Для сертификата нужны TCP/80 и локальный порт 8443.',
              'Publish ' + domain + ' for this node. Requires TCP/80 and local port 8443.',
            )
          : t(
              'Все подключения на TCP/443 снова пойдут на мост. Это затронет все Flow ноды.',
              'All TCP/443 connections will go to the bridge for every Flow using this node.',
            ),
        payload: {
          page: {
            enabled: enable,
            expected_updated_at: d.updated_at,
            site: enable ? { domain, template, unknown } : null,
          },
        },
      });
    }
    const select = (
      label: string,
      value: string,
      onChange: (v: string) => void,
      options: { value: string; label: string }[],
      disabled = false,
    ) => (
      <Field label={label}>
        <Select
          ariaLabel={label}
          value={value}
          onChange={onChange}
          options={options}
          disabled={disabled || busy}
        />
      </Field>
    );
    const detail = (label: string, value: string) => (
      <div className="min-w-0">
        <dt className={muted}>{label}</dt>
        <dd className="text-sm font-medium break-all">{value}</dd>
      </div>
    );
    return (
      <>
        <section className={box}>
          <div className="flex flex-wrap items-center justify-between gap-3">
            <div>
              <h2 className={title}>{t('TCP-ретранслятор', 'TCP relay')}</h2>
              <p className={muted}>
                {state} · {services.find((s) => s.value === current)?.label}
              </p>
            </div>
            <Button size="sm" variant="outline" disabled={busy} onClick={refresh}>
              {t('Обновить статус', 'Refresh status')}
            </Button>
          </div>
          {active && (
            <>
              <dl className={grid}>
                {detail(
                  t('Адрес в подписке', 'Subscription address'),
                  (d.client_address || d.listen_ip) + ':' + d.port,
                )}
                {detail(t('Мост · REALITY SNI', 'Bridge · REALITY SNI'), d.server_name)}
                {detail(t('Адрес ноды', 'Listener'), d.listen_ip + ':' + d.port)}
                {detail(t('Адрес моста', 'Upstream'), d.target_ip + ':443')}
              </dl>
              <p className={muted}>
                {t('Лимит соединений', 'Connection limit')} · {d.limit}
              </p>
              <p className={d.healthy === false ? 'text-sm text-[var(--axo-status-crit)]' : muted}>
                {waiting || !d.checked_at
                  ? waiting || t('Нет данных', 'No data')
                  : (d.healthy
                      ? t('TLS через мост подтверждён', 'Bridge TLS verified')
                      : t('Проверка моста не пройдена', 'Bridge check failed')) +
                    ' · ' +
                    new Date(d.checked_at).toLocaleString()}
                {waiting && d.last_success_at && (
                  <span>{t(' · Последняя успешная проверка моста ', ' · Last successful bridge check ') + new Date(d.last_success_at).toLocaleString()}</span>
                )}
              </p>
            </>
          )}
          {!locked && select(t('Служба TCP', 'TCP service'), backend, setBackend, services)}
          {!active ? (
            <>
              {targets.length ? (
                <>
                  {select(
                    t('Мост', 'Bridge'),
                    available ? bridge : '',
                    setBridge,
                    targets.map((n) => ({ value: n.id, label: n.name + ' · ' + n.domain })),
                  )}
                  <div className={grid}>
                    <Field
                      label={t('Порт TCP', 'TCP port')}
                      error={!validPort ? '443, 1024–65535' : undefined}
                    >
                      <Input
                        type="number"
                        aria-label="TCP"
                        disabled={busy}
                        value={port}
                        onChange={(e) => setPort(e.target.value)}
                      />
                    </Field>
                    <Field
                      label={t('Лимит соединений', 'Connection limit')}
                      error={!validLimit ? '16–4096' : undefined}
                    >
                      <Input
                        aria-label={t('Лимит соединений', 'Connection limit')}
                        type="number"
                        disabled={busy}
                        value={limit}
                        onChange={(e) => setLimit(e.target.value)}
                      />
                    </Field>
                  </div>
                  <Button
                    disabled={busy || !validPort || !validLimit || !available}
                    onClick={() =>
                      ask({
                        action: 'verify',
                        title: t('Включить и проверить', 'Enable and verify'),
                        description:
                          services.find((s) => s.value === backend)?.label +
                          ' · TCP/' +
                          port +
                          ' → ' +
                          targets.find((n) => n.id === bridge)?.name,
                        payload: { backend, port: +port, limit: +limit, target_id: bridge },
                      })
                    }
                  >
                    {t('Включить и проверить', 'Enable and verify')}
                  </Button>
                </>
              ) : (
                <p className={muted}>
                  {t(
                    'Нет доступных мостов с VLESS XHTTP и REALITY на 443.',
                    'No eligible bridges on TCP/443.',
                  )}
                </p>
              )}
            </>
          ) : (
            <div className={group}>
              {!locked && backend !== current && (
                <Button
                  disabled={busy}
                  onClick={() =>
                    ask({
                      action: 'switch',
                      title: t('Переключить службу', 'Switch service'),
                      description:
                        services.find((s) => s.value === backend)?.label +
                        ' · ' +
                        t(
                          'Все клиенты этой ноды переподключатся. Порт и мост сохранятся.',
                          'Clients on this node will reconnect. The port and bridge will stay the same.',
                        ),
                      payload: { backend },
                    })
                  }
                >
                  {t('Переключить службу', 'Switch service')}
                </Button>
              )}
              {d.state !== 'removing' && (
                <Button
                  variant="outline"
                  disabled={busy}
                  onClick={() =>
                    ask({
                      action: 'verify',
                      title: t('Проверить и восстановить', 'Verify and repair'),
                      description: t(
                        'Агент проверит действующую службу и при необходимости восстановит её.',
                        'The agent will check the current service and repair it if needed.',
                      ),
                    })
                  }
                >
                  {t('Проверить и восстановить', 'Verify and repair')}
                </Button>
              )}
              {!d.site && !d.site_pending && (
                <Button
                  variant="ghost"
                  disabled={busy}
                  onClick={() =>
                    ask({
                      action: 'remove',
                      danger: true,
                      title: t('Отключить ретранслятор', 'Disable relay'),
                      description: t(
                        'Агент остановит службу и удалит её файлы. Действующие привязки Flow блокируют отключение.',
                        'The service will stop and its files will be removed. Active Flow bindings prevent removal.',
                      ),
                    })
                  }
                >
                  {t('Отключить ретранслятор', 'Disable relay')}
                </Button>
              )}
            </div>
          )}
        </section>
        {(d.can_site || d.site || d.site_pending) && (
          <section className={box}>
            <div>
              <h2 className={title}>{t('Локальный сайт', 'Local website')}</h2>
              <p className={muted}>
                {d.site
                  ? d.site.domain +
                    ' · ' +
                    (waiting || (d.site_healthy == null
                      ? t('Ожидаем Watch', 'Waiting for Watch')
                      : d.site_healthy
                        ? t('HTTP и HTTPS работают', 'HTTP and HTTPS verified')
                        : t('Ошибка проверки сайта', 'Website check failed')))
                  : t('Выключен', 'Off')}
              </p>
            </div>
            {d.site_pending ? (
              <p role="alert">
                {t(
                  'Изменения не подтверждены. Нажмите «Проверить и восстановить».',
                  'Changes pending. Use Verify and repair.',
                )}
              </p>
            ) : (
              d.can_site && (
                <>
                  {d.domains?.length ? (
                    <>
                      <div className={grid}>
                        {select(
                          t('Домен', 'Domain'),
                          d.domains.includes(domain) ? domain : '',
                          setDomain,
                          d.domains.map((value) => ({ value, label: value })),
                        )}
                        {select(t('Шаблон', 'Template'), template, setTemplate, templates)}
                      </div>
                      {select(t('Неизвестный SNI', 'Unknown SNI'), unknown, setUnknown, [
                        { value: 'reject', label: t('Отклонять', 'Reject') },
                        { value: 'local', label: t('Показывать сайт', 'Show website') },
                      ])}
                      {unknown === 'local' && (
                        <p className={muted}>
                          {t(
                            'При несовпадении имени браузер предупредит о сертификате.',
                            'Browsers may warn about a certificate mismatch.',
                          )}
                        </p>
                      )}
                    </>
                  ) : (
                    <p className={muted}>
                      {t(
                        'Привяжите домен в разделе «Домены и TLS».',
                        'Assign a domain under Domains and TLS.',
                      )}
                    </p>
                  )}
                  <div className={group}>
                    <Button
                      disabled={busy || !siteChanged || !d.domains?.includes(domain)}
                      onClick={() => site(true)}
                    >
                      {d.site ? t('Сохранить сайт', 'Save website') : t('Включить сайт', 'Enable website')}
                    </Button>
                    {d.site && (
                      <Button disabled={busy} variant="outline" onClick={() => site(false)}>
                        {t('Отключить сайт', 'Disable website')}
                      </Button>
                    )}
                  </div>
                </>
              )
            )}
            {d.site && (
              <p className={muted}>
                {t(
                  'Чтобы сменить службу TCP, сначала отключите сайт.',
                  'Disable the website before switching the TCP service.',
                )}
              </p>
            )}
          </section>
        )}
      </>
    );
  }

  return function RelayService(props: Props) {
    const t = useText();
    const [data, set] = React.useState<Snapshot>();
    const [change, ask] = React.useState<Change>();
    const [error, fail] = React.useState('');
    const [busy, lock] = React.useState(true);
    const flight = React.useRef<AbortController | null>(null);
    const { nodeId, project, signal: scope } = props;
    const load = React.useCallback(
      async (op?: Change, stamp?: string) => {
        if (flight.current || scope?.aborted) return;
        const controller = new AbortController();
        flight.current = controller;
        const signal = scope ? AbortSignal.any([scope, controller.signal]) : controller.signal;
        const request = <T,>(action: string, payload = {}) =>
          relayRequest<T>({ project, nodeId }, action, payload, signal);
        lock(true);
        fail('');
        ask(undefined);
        try {
          if (op) {
            const result = await request<{ ok: boolean }>(op.action, {
              ...op.payload,
              expected_updated_at: stamp,
            });
            if (!result.ok) throw Error('Операция не подтверждена');
          }
          const status = await request<Status>('status');
          if (!status.updated_at || !['verified', 'pending', 'disabled', 'removing'].includes(status.state))
            throw Error('Не удалось подтвердить состояние службы.');
          const targets =
            status.state === 'disabled'
              ? (await request<{ targets: Target[] }>('targets', { connection_id: status.connection_id }))
                  .targets || []
              : [];
          if (!signal.aborted) set({ status, targets });
        } catch (e) {
          if (!signal.aborted) {
            set(undefined);
            fail(e instanceof Error ? e.message : String(e));
          }
        } finally {
          if (flight.current === controller) {
            flight.current = null;
            if (!signal.aborted) lock(false);
          }
        }
      },
      [nodeId, project, scope],
    );
    React.useEffect(() => {
      set(undefined);
      void load();
      return () => {
        flight.current?.abort();
        flight.current = null;
      };
    }, [load]);
    return (
      <div data-relay-services="" className="space-y-4 mb-4" aria-busy={busy}>
        {error && (
          <div role="alert" className={box}>
            <p>{error}</p>
            <Button variant="outline" disabled={busy} onClick={() => load()}>
              {t('Обновить статус', 'Refresh status')}
            </Button>
          </div>
        )}
        {busy && (
          <p role="status" className={muted}>
            {t('Проверяем состояние службы…', 'Checking service…')}
          </p>
        )}
        {data && (
          <Settings
            key={data.status.updated_at}
            snapshot={data}
            busy={busy}
            ask={ask}
            refresh={() => load()}
          />
        )}
        {change && data && (
          <Modal
            size="sm"
            open
            title={change.title}
            onClose={() => ask(undefined)}
            footer={
              <>
                <Button variant="outline" onClick={() => ask(undefined)}>
                  {t('Отмена', 'Cancel')}
                </Button>
                <Button
                  variant={change.danger ? 'danger' : 'primary'}
                  disabled={busy}
                  onClick={() => load(change, data.status.updated_at)}
                >
                  {change.title}
                </Button>
              </>
            }
          >
            <p className="text-sm">{change.description}</p>
          </Modal>
        )}
      </div>
    );
  };
}
