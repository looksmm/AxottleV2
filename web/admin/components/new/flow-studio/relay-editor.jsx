import * as R from 'react';
import { blocks, appearance } from './blocks';

// Only the settings form and node body are specific to TCP relays. The
// canvas owns palette placement, graph mutation, history and persistence.
export function createRelayEditor({
  Button,
  Modal,
  Field,
  Select,
  useLocale,
  Block,
  icons: iconSet,
  Handle,
  Position,
}) {
  const h = R.createElement,
    Context = R.createContext(null);
  const presets = blocks.filter((item) => item.backend);
  const names = Object.fromEntries(presets.map((b) => [b.backend, b.label]));
  const icons = Object.fromEntries(presets.map((b) => [b.backend, iconSet[b.icon]]));
  const theme = Object.fromEntries(presets.map((b) => [b.backend, appearance(b)]));
  const types = Object.keys(names);
  const inlet = (n) => n.data.blockType === 'entry_node';
  const assignments = (n) => n.data.payload?.assigned_node_ids || [];
  const pairFor = (data, target) =>
    data.relay_options?.find((o) => o.target_id === target && o.id === data.pairs[target]);
  const stop = (e) => e.stopPropagation();

  function Provider({ children, flow, project, nodes, edges, enabled, dirty, flush, applySelection }) {
    const { lang } = useLocale(),
      t = (ru, en) => (lang === 'en' ? en : ru);
    const [data, setData] = R.useState(null),
      [error, setError] = R.useState('');
    const [notice, report] = R.useState('');
    const [choice, choose] = R.useState(null),
      [loading, load] = R.useState(false),
      [busy, wait] = R.useState(false);
    const serial = R.useRef(0),
      writing = R.useRef(false);
    const key = JSON.stringify([project, flow]),
      active = data?.key === key ? data : null;
    const entries = nodes.filter(inlet),
      targets = entries.flatMap(assignments);
    const signature = JSON.stringify(targets);
    const relays = nodes.filter((n) => n.data.blockType === 'tcp_relay');
    const pairs = Object.fromEntries(relays.map((n) => [n.data.payload.target_id, n.data.payload.relay_id]));
    const orphaned = Object.keys(pairs).filter((id) => !targets.includes(id));
    const view = active && { ...active, pairs };
    async function request() {
      const r = await fetch('/api/v1/connection-units/' + encodeURIComponent(flow) + '/configurator', {
        headers: { 'X-Axottle-Project': project },
        cache: 'no-store',
      });
      const result = await r.json().catch(() => ({}));
      if (!r.ok || result.flow_id !== flow)
        throw Error(result.error || t('Не удалось загрузить привязки Flow.', 'Unable to load Flow bindings.'));
      return { ...result, key };
    }
    async function refresh(save = false) {
      if (writing.current) return;
      const token = ++serial.current;
      setError('');
      load(true);
      try {
        if (save && !(await flush()))
          throw Error(t('Сначала сохраните изменения на схеме.', 'Save your canvas changes first.'));
        const next = await request();
        if (token === serial.current) setData(next);
      } catch (e) {
        if (token === serial.current) setError(e.message);
      } finally {
        if (token === serial.current) load(false);
      }
    }
    R.useEffect(() => {
      choose(null);
      report('');
      setData(null);
      setError('');
      load(false);
      if (enabled && flow) void refresh();
      return () => {
        ++serial.current;
      };
    }, [enabled, key]);
    R.useEffect(() => {
      if (!enabled) return;
      const wake = () => {
        if (!writing.current && !choice && !dirty.current) void refresh();
      };
      window.addEventListener('focus', wake);
      return () => window.removeEventListener('focus', wake);
    }, [key, enabled, !!choice]);
    function open(backend, target = '', block = '', point) {
      if (!enabled || writing.current) return;
      report('');
      choose({ backend, target, block, key, point });
      void refresh();
    }
    async function save(edit) {
      if (writing.current || dirty.current || loading) return;
      writing.current = true;
      wait(true);
      setError('');
      const token = ++serial.current;
      try {
        if (!(await applySelection(edit, choice.point, ui)))
          throw Error(
            t(
              'Схема не сохранена. Проверьте ошибку редактора и обновите схему.',
              'Graph not saved. Check the editor error and reload the canvas.',
            ),
          );
        if (token !== serial.current) return;
        choose(null);
        report(
          t(
            'Привязка сохранена. Пересоберите план и примените Flow.',
            'Binding saved. Rebuild the plan and apply this Flow.',
          ),
        );
      } catch (e) {
        if (token === serial.current) setError(e.message);
      } finally {
        writing.current = false;
        wait(false);
      }
    }
    const ui =
      enabled && flow && (active?.tcp_relays || error)
        ? {
            t,
            open,
            notice,
            data: view,
            entries,
            edges,
            pairs,
            orphaned,
            error,
            loading,
            refresh,
          }
        : null;
    return h(
      Context.Provider,
      { value: ui },
      children,
      choice?.key === key &&
        h(Editor, {
          ...ui,
          t,
          choice,
          data: view,
          entries,
          pairs,
          loading,
          error,
          refresh,
          busy,
          save,
          dirty: dirty.current,
          key: JSON.stringify([choice, signature, active?.updated_at]),
          close: () => {
            if (!busy) choose(null);
          },
        }),
    );
  }

  function Extras({ ui }) {
    if (!ui) return null;
    const { orphaned, t, open, data, error, refresh } = ui;
    const warning = error || data?.relay_options_unavailable;
    return h(
      R.Fragment,
      null,
      ui.notice && h('p', { role: 'status', className: 'text-[12px] text-[var(--axo-text-muted)]' }, ui.notice),
      warning &&
        h(
          Button,
          { size: 'sm', variant: 'outline', onClick: () => refresh() },
          t('Обновить ретрансляторы', 'Refresh relays'),
        ),
      orphaned.map((id) =>
        h(
          Button,
          { key: id, size: 'sm', variant: 'outline', onClick: () => open('', id) },
          t('Без входа · ', 'Missing inlet · ') + ui.pairs[id].slice(0, 8),
        ),
      ),
    );
  }
  function Node(props) {
    const ui = R.useContext(Context);
    if (props.data.blockType !== 'tcp_relay') return h(Block, props);
    const { target_id: target, relay_id: id, backend: stored } = props.data.payload;
    const o = ui?.data?.relay_options?.find((v) => v.target_id === target && v.id === id);
    const backend = names[stored] ? stored : o?.backend || 'systemd';
    const disconnected =
      ui &&
      (!ui.edges.some((e) => e.target === props.id) ||
        !ui.edges.some(
          (e) =>
            e.source === props.id && ui.entries.some((n) => n.id === e.target && assignments(n).includes(target)),
        ));
    const title = disconnected
      ? ui.t('Проверьте связи', 'Check links')
      : ui?.data && !o
        ? ui.t('Ретранслятор недоступен', 'Relay unavailable')
        : o && stored !== o.backend
          ? ui.t('Служба изменилась', 'Service changed')
          : names[backend];
    const handle = { width: 12, height: 12, background: 'var(--axo-accent)', border: '2px solid var(--axo-bg)' };
    return h(
      'div',
      {
        className: 'relative border ' + theme[backend].border,
        style: { borderRadius: 'var(--axo-radius-md)', width: 216, background: 'var(--axo-surface)' },
        onClick: stop,
        onDoubleClick: stop,
      },
      h(Handle, { type: 'target', position: Position.Left, style: handle }),
      h(
        'div',
        { className: 'flex items-center gap-2 px-3 py-2 ' + theme[backend].bg, style: { borderRadius: 'inherit' } },
        h(icons[backend], { className: 'w-4 h-4 ' + theme[backend].accent }),
        h('strong', { className: 'text-[12px]' }, title),
      ),
      h(
        'button',
        {
          type: 'button',
          'data-axo-relay': target,
          disabled: !ui,
          className: 'nodrag nopan w-full text-left px-3 py-2 text-[12px] text-[var(--axo-accent)]',
          onPointerDown: stop,
          onKeyDown: stop,
          onClick: (e) => {
            stop(e);
            ui?.open(o?.backend || backend, target);
          },
        },
        o ? o.name + ' → ' + o.bridge : (id || '—').slice(0, 12),
      ),
      h(Handle, { type: 'source', position: Position.Right, style: handle }),
    );
  }

  function Editor({ data, entries, pairs, t, choice, loading, error, refresh, busy, save, dirty, close }) {
    const [backend, setBackend] = R.useState(choice.backend || 'nginx');
    const [selected, select] = R.useState('');
    const [remove, confirm] = R.useState(false);
    const target = choice.target;
    const ids = entries.filter((n) => !choice.block || choice.block === n.id).flatMap(assignments);
    const options = (data?.relay_options || []).filter(
      (o) => ids.includes(o.target_id) && (!target || target === o.target_id),
    );
    const matches = options.filter((o) => o.backend === backend);
    const current = target ? pairs[target] : '';
    const chosen = matches.find((o) => o.id === selected) || matches.find((o) => o.id === current) || matches[0];
    const bridge = target || chosen?.target_id;
    const previous = bridge && pairs[bridge];
    const old = previous && pairFor(data, bridge);
    const known = chosen || old || options[0];
    const canSave = !!(chosen && (chosen.id !== previous || target) && !error && !data?.relay_options_unavailable);
    const disabled = loading || busy || dirty;
    const muted = 'text-[12px] text-[var(--axo-text-muted)]';
    const label = (o) => o.name + ' → ' + o.bridge;
    const link = (id, text) =>
      h(
        'a',
        {
          className: 'text-[var(--axo-accent)] text-[12px]',
          target: '_blank',
          rel: 'noopener noreferrer',
          href: '/new/nodes' + (id ? '/' + encodeURIComponent(id) + '?tab=services' : ''),
        },
        text + ' ↗',
      );
    const apply = () =>
      save({
        target_id: bridge,
        expected_id: previous || '',
        ...(remove ? { remove: true } : { relay_id: chosen.id, backend }),
      });
    const note = (ru, en) => h('p', { className: muted }, t(ru, en));
    return h(
      Modal,
      {
        open: true,
        size: 'md',
        onClose: close,
        title: remove ? t('Убрать ретранслятор из Flow?', 'Remove relay from Flow?') : names[backend],
        description: t(
          'Клиент подключается к ретранслятору. Дальше трафик идёт на выбранный мост.',
          'Clients connect to the relay, which forwards traffic to the selected bridge.',
        ),
        footer: h(
          R.Fragment,
          null,
          current &&
            !remove &&
            h(
              Button,
              { disabled, variant: 'outline', onClick: () => confirm(true) },
              t('Убрать из Flow', 'Remove from Flow'),
            ),
          h(
            Button,
            { variant: 'outline', disabled: busy, onClick: () => (remove ? confirm(false) : close()) },
            t('Отмена', 'Cancel'),
          ),
          (remove || chosen) &&
            h(
              Button,
              { disabled: disabled || (remove ? !current : !canSave), onClick: apply },
              busy
                ? t('Сохраняем…', 'Saving…')
                : remove
                  ? t('Убрать', 'Remove')
                  : previous
                    ? t('Заменить', 'Replace')
                    : t('Добавить', 'Add'),
            ),
        ),
      },
      h(
        'div',
        { className: 'grid gap-3' },
        error && h('p', { role: 'alert' }, error),
        loading
          ? note('Проверяем доступные пары…', 'Checking available pairs…')
          : !data?.tcp_relays
            ? note('Нет доступа к привязкам этого Flow.', 'Flow bindings unavailable.')
            : remove
              ? h(
                  R.Fragment,
                  null,
                  h('strong', null, old ? label(old) : current),
                  note(
                    'После применения Flow клиент будет подключаться к мосту напрямую. Служба на ноде продолжит работу.',
                    'After Apply clients will connect directly to the bridge. The relay service stays online.',
                  ),
                )
              : h(
                  R.Fragment,
                  null,
                  h(
                    'div',
                    { className: 'flex gap-2' },
                    types.map((b) =>
                      h(
                        Button,
                        {
                          key: b,
                          variant: b === backend ? 'primary' : 'outline',
                          size: 'sm',
                          disabled: busy,
                          'aria-pressed': b === backend,
                          onClick: () => {
                            setBackend(b);
                            select('');
                          },
                        },
                        names[b],
                      ),
                    ),
                  ),
                  data.relay_options_unavailable
                    ? note(
                        'Список пар недоступен. Повторите проверку.',
                        'Unable to load the list. Retry the check.',
                      )
                    : chosen
                      ? h(
                          R.Fragment,
                          null,
                          h(
                            Field,
                            { required: true, label: t('Ретранслятор → вход', 'Relay → inlet') },
                            h(Select, {
                              value: chosen.id,
                              ariaLabel: t('Выберите пару', 'Choose pair'),
                              disabled: busy,
                              onChange: select,
                              options: matches.map((o) => ({
                                value: o.id,
                                label: label(o),
                                hint: o.listen_ip + ':' + o.port,
                              })),
                            }),
                          ),
                          h(
                            'p',
                            { className: muted },
                            chosen.listen_ip + ':' + chosen.port + ' → ' + chosen.server_name + ':443',
                          ),
                        )
                      : !ids.length
                        ? note(
                            'Добавьте входную ноду и назначьте ей мост.',
                            'Add an entry node and assign a bridge.',
                          )
                        : note(
                            'Нет проверенных пар с этой службой для выбранных входов. Проверьте назначение моста и службу на ноде.',
                            'No verified pairs for these inlets. Check the bridge and service on the node.',
                          ),
                  previous &&
                    h(
                      'p',
                      { className: muted },
                      t('Сейчас в Flow · ', 'Current binding · ') +
                        (old ? names[old.backend] + ' · ' + label(old) : t('Недоступен', 'Unavailable')),
                    ),
                  link(
                    known?.id,
                    known ? t('Открыть службу на ноде', 'Open node service') : t('Открыть ноды', 'Open nodes'),
                  ),
                  note(
                    'Выбор сохраняется в черновике. Для публикации пересоберите план и примените Flow.',
                    'Rebuild the plan and apply the Flow to publish your selection.',
                  ),
                ),
        !loading &&
          dirty &&
          h(
            Button,
            { variant: 'outline', disabled: busy, onClick: () => refresh(true) },
            t('Сохранить схему и обновить пары', 'Save graph and refresh pairs'),
          ),
        !loading &&
          !dirty &&
          (error || !chosen || data?.relay_options_unavailable) &&
          h(
            Button,
            { disabled: busy, variant: 'outline', onClick: () => refresh() },
            t('Обновить список', 'Refresh list'),
          ),
      ),
    );
  }
  return { Provider, Context, Node, Extras };
}
