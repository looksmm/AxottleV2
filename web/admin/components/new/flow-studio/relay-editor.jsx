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
    const key = JSON.stringify([project, flow, pool, readOnly]);
    const request = React.useRef(null);
    const refresh = React.useCallback(async () => {
      if ((!pool && !project) || !flow || readOnly) return;
      request.current?.abort();
      const ctrl = new AbortController();
      request.current = ctrl;
      setLoading(true);
      try {
        const response = await fetch(
          (pool ? '/api/v1/node-groups/' : '/api/v1/connection-units/') +
            encodeURIComponent(flow) +
            '/resources',
          {
            headers: project ? { 'X-Axottle-Project': project } : {},
            cache: 'no-store',
            signal: ctrl.signal,
          },
        );
        if (!response.ok) throw Error();
        const data = await response.json();
        if (ctrl.signal.aborted) return;
        if (
          data.flow_id !== flow ||
          !data.project_id ||
          (project && data.project_id !== project) ||
          !Array.isArray(data.block_types)
        )
          throw Error();
        setInventory({
          key,
          allowed: data.can_edit === true,
          supported: new Set(data.can_edit === true ? data.block_types : []),
          options: data.listeners || [],
        });
        setError(!!data.relay_unavailable);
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
      if (!pool) window.addEventListener('focus', refresh);
      return () => {
        request.current?.abort();
        window.removeEventListener('focus', refresh);
      };
    }, [refresh, pool]);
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
          canChangeGraph: !readOnly && active?.allowed === true,
          supported: active?.supported ?? new Set(),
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
    if (
      target &&
      (!Array.isArray(entry.data.payload?.assigned_node_ids) ||
        !entry.data.payload.assigned_node_ids.includes(target))
    )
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

  function Editor({ node, onSave, onCancel }) {
    const ui = React.useContext(Context);
    const { t, options, canEdit, loading, error, refresh } = ui;
    const saved = node.data.payload;
    const service = relayPreset(
      saved.backend ||
        options.find((o) => o.id === saved.relay_id && o.target_id === saved.target_id)?.backend,
    );
    const [name, setName] = React.useState(
      node.data.label === 'TCP Relay' ? service?.label || '' : node.data.label,
    );
    const [selected, setSelected] = React.useState(saved.relay_id || '');
    const [target, setTarget] = React.useState(saved.target_id || '');

    const choices = options.filter((o) => !service || o.backend === service.backend);
    const match = choices.find((o) => o.id === selected && o.target_id === target);
    const warning = wiring(ui, node.id, match?.target_id);
    const save = () => {
      if (!match || loading || error || !canEdit) return;
      onSave(node.id, {
        label: name.trim() || relayPreset(match.backend)?.label || 'TCP Relay',
        status: 'ok',
        payload: { backend: match.backend, relay_id: match.id, target_id: match.target_id },
      });
    };
    const caption = t('Сервер и порт', 'Server and port');
    const nameLabel = t('Название', 'Name');
    return (
      <Modal
        open
        size="lg"
        title={service?.label || 'TCP Relay'}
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
              disabled={loading || !canEdit || error}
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
            <dl className="rounded-[var(--axo-radius-xl)] bg-[var(--axo-surface-2)] p-4 space-y-3 text-sm">
              {[
                [
                  t('Адрес в подписке', 'Subscription address'),
                  (match.client_address || match.listen_ip) + ':' + match.port,
                ],
                [t('Мост', 'Bridge'), match.bridge],
                ['REALITY SNI', match.server_name],
              ].map(([label, value]) => (
                <div key={label} className="flex flex-wrap gap-2 justify-between">
                  <dt className="text-[var(--axo-text-muted)]">{label}</dt>
                  <dd className="font-medium break-all">{value}</dd>
                </div>
              ))}
            </dl>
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
              {match ? t('Сервисы ноды', 'Node services') : t('Все ноды', 'All nodes')} ↗
            </a>
          </div>
        </div>
      </Modal>
    );
  }
  return { Provider, Editor, Node, Context };
}
