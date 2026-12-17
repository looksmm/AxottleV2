import * as React from 'react';
import { appearance, relayPreset } from './blocks';

// The inventory comes from the current project. Its addresses and ports
// are displayed only. The draft stores the three references checked by Core.
export function createRelayEditor({ Button, Modal, Field, Input, Select, useLocale, Block, icons }) {
  const Context = React.createContext(null);
  function Provider({ project, flow, pool, readOnly, nodes, edges, children }) {
    const { lang } = useLocale();
    const t = (ru, en) => (lang === 'en' ? en : ru);
    const [inventory, setInventory] = React.useState(null);
    const [loading, setLoading] = React.useState(false);
    const [error, setError] = React.useState(false);
    const key = JSON.stringify([project, flow]);
    const request = React.useRef(null);
    const refresh = React.useCallback(async () => {
      if (!flow || pool || readOnly) return;
      request.current?.abort();
      const ctrl = new AbortController();
      request.current = ctrl;
      setLoading(true);
      try {
        const response = await fetch(
          '/api/v1/connection-units/' + encodeURIComponent(flow) + '/configurator?relay_scope=project',
          {
            headers: { 'X-Axottle-Project': project },
            cache: 'no-store',
            signal: ctrl.signal,
          },
        );
        if (!response.ok) throw Error();
        const data = await response.json();
        if (ctrl.signal.aborted) return;
        if (data.flow_id !== flow) throw Error();
        setInventory({ key, allowed: !!data.tcp_relays, options: data.relay_options || [] });
        setError(!!data.relay_options_unavailable);
      } catch {
        if (!ctrl.signal.aborted) {
          setInventory(null);
          setError(true);
        }
      } finally {
        if (!ctrl.signal.aborted) setLoading(false);
      }
    }, [project, flow, pool, readOnly, key]);
    React.useEffect(() => {
      setError(false);
      setInventory(null);
      setLoading(false);
      void refresh();
      window.addEventListener('focus', refresh);
      return () => {
        request.current?.abort();
        window.removeEventListener('focus', refresh);
      };
    }, [refresh]);
    const active = inventory?.key === key ? inventory : null;
    return (
      <Context.Provider
        value={{
          project,
          nodes,
          edges,
          t,
          refresh,
          error,
          loading,
          canEdit: !readOnly && !pool && active?.allowed,
          options: active?.options || [],
        }}
      >
        {children}
      </Context.Provider>
    );
  }

  function wiring({ nodes, edges, t }, id, target) {
    const from = edges.filter((e) => e.target === id);
    const to = edges.filter((e) => e.source === id);
    if (from.length !== 1 || to.length !== 1)
      return t(
        'Соедините точку выдачи с блоком, а блок с входной нодой.',
        'Connect the gateway to the block and the block to an entry node.',
      );
    const entry = nodes.find((n) => n.id === to[0].target);
    if (
      !nodes.some((n) => n.id === from[0].source && n.data.blockType === 'gateway_root') ||
      entry?.data.blockType !== 'entry_node'
    )
      return t('Проверьте направление связей.', 'Check connection direction.');
    if (target && !entry.data.payload?.assigned_node_ids?.includes(target))
      return t('Мост не назначен этому входу.', 'This bridge is not assigned to the connected entry.');
    if (
      edges.some(
        (e) => e.target === entry.id && nodes.find((n) => n.id === e.source)?.data.blockType !== 'tcp_relay',
      )
    )
      return t('Уберите прямую связь с входом.', 'Remove the direct link to the entry.');
    return '';
  }

  // Keep the native card, handles, selection and inspector triggers. Display
  // metadata stays in the render props and is never part of a graph write.
  function Node(props) {
    const ui = React.useContext(Context);
    if (props.data.blockType !== 'tcp_relay') return <Block {...props} />;
    const { backend, relay_id, target_id } = props.data.payload;
    const preset = relayPreset(backend);
    const opt = ui?.options.find(
      (o) => o.id === relay_id && o.target_id === target_id && o.backend === backend,
    );
    const { t } = ui;
    const warning = wiring(ui, props.id, target_id);
    const caption = opt
      ? opt.name + ' → ' + opt.bridge
      : !relay_id
        ? t('Сервер не выбран', 'Select a server')
        : ui.loading
          ? t('Проверяем…', 'Checking…')
          : !ui.canEdit && !ui.error
            ? t('TCP-ретранслятор', 'TCP relay')
            : t('Ретранслятор недоступен', 'Relay unavailable');
    const label =
      props.data.label && props.data.label !== 'TCP Relay' ? props.data.label : preset?.label || 'TCP Relay';
    return (
      <Block
        {...props}
        data={{
          ...props.data,
          label,
          status: warning || (!opt && ui.canEdit) ? 'incomplete' : props.data.status,
          studioAppearance: preset && { icon: icons[preset.icon], ...appearance(preset) },
          studioSubtitle: caption,
        }}
      />
    );
  }

  // The page belongs to a verified listener shared by every Flow.
  // Never send its settings through the graph save or copy/paste path.
  function RelayPage({ relay }) {
    const { project, t } = React.useContext(Context);
    const [status, setStatus] = React.useState(null);
    const [domain, setDomain] = React.useState('');
    const [template, setTemplate] = React.useState('inkdown');
    const [unknown, setUnknown] = React.useState('reject');
    const [busy, setBusy] = React.useState(false);
    const [error, setError] = React.useState('');
    async function request(action, payload = {}, signal) {
      const r = await fetch('/api/v1/nodes/install/relay-' + action, {
        method: 'POST',
        signal,
        cache: 'no-store',
        headers: {
          'X-Axottle-Project': project,
          'Content-Type': 'application/json',
          'X-Axottle-Action': 'flow-tools',
        },
        body: JSON.stringify({ node_id: relay.id, ...payload }),
      });
      const d = await r.json().catch(() => ({}));
      if (!r.ok) throw Error(d.error || 'HTTP ' + r.status);
      return d;
    }
    async function load(signal) {
      const d = await request('status', {}, signal);
      if (signal?.aborted) return;
      if (d.target_id !== relay.target_id || d.port !== relay.port || d.backend !== 'nginx')
        throw Error(t('Обновите список серверов.', 'Refresh the server list.'));
      setStatus(d);
      setDomain(d.site?.domain || d.domains?.[0] || '');
      setTemplate(d.site?.template || 'inkdown');
      setUnknown(d.site?.unknown || 'reject');
    }
    React.useEffect(() => {
      const ctrl = new AbortController();
      load(ctrl.signal).catch((e) => {
        if (!ctrl.signal.aborted) setError(e.message);
      });
      return () => ctrl.abort();
    }, [project, relay.id, relay.target_id]);
    async function submit(enable) {
      const prompt = enable
        ? t(
            'Опубликовать страницу на всех Flow этой ноды? Потребуются TCP/80, локальный 8443 и автоматический сертификат Let’s Encrypt.',
            'Publish on the shared node? Requires TCP/80, local 8443 and a Let’s Encrypt certificate.',
          )
        : t(
            'Отключить сайт? Все TCP-соединения на 443 снова будут передаваться мосту.',
            'Disable the page? All TCP connections on 443 will go to the bridge.',
          );
      if (busy || !window.confirm(prompt)) return;
      setBusy(true);
      setError('');
      try {
        await request('site', {
          page: {
            enabled: enable,
            expected_updated_at: status.updated_at,
            site: enable ? { domain, template, unknown } : null,
          },
        });
        await load();
      } catch (e) {
        setError(e.message);
        try {
          await load();
        } catch {}
      } finally {
        setBusy(false);
      }
    }
    if (!status)
      return (
        <p className="text-[12px] text-[var(--axo-text-muted)]">
          {error || t('Проверяем локальную страницу…', 'Checking local page…')}
        </p>
      );
    if (!status.can_site && !status.site) return null;
    const templates = [
      ['inkdown', 'Inkdown'],
      ['textbench', 'TextBench'],
      ['jsonsmith', 'JSONSmith'],
      ['huelab', 'HueLab'],
    ];
    const choose = (label, items, value, set) => (
      <Field label={label}>
        <Select
          ariaLabel={label}
          options={items.map(([value, label]) => ({ value, label }))}
          value={value}
          onChange={set}
          disabled={busy}
        />
      </Field>
    );
    return (
      <details className="space-y-3">
        <summary className="cursor-pointer text-sm font-medium">
          {t('Локальная страница', 'Local website')} · {status.site?.domain || t('Выключена', 'Off')}
        </summary>
        <p className="text-[12px] text-[var(--axo-text-muted)]">
          {relay.name} ·{' '}
          {t(
            'Изменения действуют сразу для всех Flow на этой ноде. Сертификат выпускается и продлевается автоматически.',
            'Changes apply immediately to all Flows using this node. Certificate issuance and renewal are automatic.',
          )}
        </p>
        {status.site && (
          <p className="text-sm">
            {status.site.template} ·{' '}
            {status.site_healthy === false
              ? t('Ошибка сайта', 'Site failed')
              : status.site_healthy === true
                ? t('HTTP и HTTPS работают', 'HTTP and HTTPS verified')
                : t('Ожидаем Watch', 'Waiting for Watch')}
          </p>
        )}
        {status.site_pending ? (
          <p role="alert">
            {t(
              'Операция не подтверждена. В сервисах ноды нажмите «Проверить и восстановить».',
              'Operation pending. Use Verify and repair in node services.',
            )}
          </p>
        ) : (
          status.can_site && (
            <>
              {status.domains?.length ? (
                <>
                  {choose(
                    t('Домен сайта', 'Site domain'),
                    status.domains.map((d) => [d, d]),
                    domain,
                    setDomain,
                  )}
                  {choose(t('Шаблон SelfSteal', 'SelfSteal template'), templates, template, setTemplate)}
                  {choose(
                    t('Неизвестный SNI', 'Unknown SNI'),
                    [
                      ['reject', t('Отклонять', 'Reject')],
                      ['local', t('Показать локальную страницу', 'Show local website')],
                    ],
                    unknown,
                    setUnknown,
                  )}
                  {unknown === 'local' && (
                    <p className="text-sm">
                      {t(
                        'При несовпадении имени браузер предупредит о сертификате.',
                        'Browsers warn on certificate name mismatches.',
                      )}
                    </p>
                  )}
                </>
              ) : (
                <p>{t('Привяжите домен в карточке ноды.', 'Assign a domain to this node.')}</p>
              )}
              <div className="flex flex-wrap gap-2">
                <Button
                  size="sm"
                  variant="outline"
                  disabled={busy || !status.domains?.includes(domain)}
                  onClick={() => submit(true)}
                >
                  {busy
                    ? t('Проверяем…', 'Checking…')
                    : status.site
                      ? t('Обновить страницу', 'Update site')
                      : t('Включить страницу', 'Enable site')}
                </Button>
                {status.site && (
                  <Button size="sm" variant="outline" disabled={busy} onClick={() => submit(false)}>
                    {t('Отключить страницу', 'Disable site')}
                  </Button>
                )}
              </div>
            </>
          )
        )}
        {error && <p role="alert">{error}</p>}
      </details>
    );
  }

  function Editor({ node, onSave, onCancel }) {
    const ui = React.useContext(Context);
    const { t, options, canEdit, loading, error, refresh } = ui;
    const saved = node.data.payload;
    const service = relayPreset(saved.backend);
    const [name, setName] = React.useState(
      node.data.label === 'TCP Relay' ? service?.label || '' : node.data.label,
    );
    const [selected, setSelected] = React.useState(saved.relay_id || '');
    const [target, setTarget] = React.useState(saved.target_id || '');
    React.useEffect(() => {
      void refresh();
    }, [refresh]);
    const choices = options.filter((o) => service && o.backend === service.backend);
    const match = choices.find((o) => o.id === selected && o.target_id === target);
    const warning = wiring(ui, node.id, match?.target_id);
    const save = () => {
      if (!match || loading || error || !canEdit) return;
      onSave(node.id, {
        label: name.trim() || service.label,
        status: 'ok',
        payload: { backend: service.backend, relay_id: match.id, target_id: match.target_id },
      });
    };
    const caption = t('Сервер и порт', 'Server and port');
    const nameLabel = t('Название', 'Name');
    return (
      <Modal
        open
        size="lg"
        title={(service?.label || 'TCP Relay') + t(' на холсте', ' on the canvas')}
        onClose={onCancel}
        description={t(
          'Выберите проверенный порт ретранслятора. Связи на схеме задаются вручную.',
          'Select a verified listener. Draw connections on the canvas.',
        )}
        footer={
          <>
            <Button variant="outline" onClick={onCancel}>
              {t('Отмена', 'Cancel')}
            </Button>
            <Button disabled={!canEdit || !match || error || loading} onClick={save}>
              {t('Сохранить', 'Save')}
            </Button>
          </>
        }
      >
        <div className="space-y-5">
          <Field label={nameLabel}>
            <Input
              aria-label={nameLabel}
              maxLength={120}
              value={name}
              onChange={(e) => setName(e.target.value)}
            />
          </Field>
          <Field label={caption} required>
            <Select
              ariaLabel={caption}
              value={match?.id || ''}
              options={choices.map((o) => ({
                value: o.id,
                label: o.name + ' · TCP/' + o.port,
                hint: (o.client_address || o.listen_ip) + ' → ' + o.bridge,
              }))}
              onChange={(id) => {
                setSelected(id);
                setTarget(choices.find((o) => o.id === id)?.target_id || '');
              }}
              placeholder={t('Выберите сервер', 'Choose a server')}
            />
          </Field>
          {loading ? (
            <p>{t('Проверяем…', 'Checking…')}</p>
          ) : error ? (
            <p role="alert">{t('Не удалось загрузить список серверов.', 'Could not load servers.')}</p>
          ) : !canEdit ? (
            <p>{t('Нет доступа к настройкам.', 'No permission to edit.')}</p>
          ) : !choices.length ? (
            <p>{t('Нет проверенных серверов с этой службой.', 'No verified servers for this service.')}</p>
          ) : selected && !match ? (
            <p role="alert">
              {t(
                'Сервер или мост изменился. Выберите сервер заново.',
                'Server or bridge changed. Select the server again.',
              )}
            </p>
          ) : null}
          {match && (
            <p>
              {match.name} → {match.bridge}
              <br />
              {t('Адрес в подписке', 'Subscription address')} {match.client_address || match.listen_ip}:{match.port}
              <br />
              REALITY SNI {match.server_name}
            </p>
          )}
          {match?.backend === 'nginx' && match.port === 443 && canEdit && (
            <RelayPage key={ui.project + ':' + match.id} relay={match} />
          )}
          {warning && <p className="text-[12px] text-[var(--axo-text-muted)]">{warning}</p>}
          <div className="flex items-center gap-2">
            <Button size="sm" variant="outline" disabled={loading} onClick={refresh}>
              {t('Обновить список', 'Refresh list')}
            </Button>
            <a
              className="text-[var(--axo-accent)] text-[12px]"
              target="_blank"
              rel="noopener noreferrer"
              href={'/new/nodes' + (match ? '/' + encodeURIComponent(match.id) + '?tab=services' : '')}
            >
              {t('Настройки ноды', 'Node settings')} ↗
            </a>
          </div>
        </div>
      </Modal>
    );
  }
  return { Provider, Editor, Node, Context };
}
