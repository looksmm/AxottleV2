#!/usr/bin/env node
'use strict';
const vm = require('node:vm');
const { prepareExport } = require('./static-export.cjs');

// Split the system link, keeping unrelated edges, route rules and entry
// payloads intact. The saved block contains only references to inventory.
function editGraph(nodes, edges, edit, id, edge, point) {
  const { target_id: target, relay_id: relay, backend, expected_id: expected, remove } = edit;
  const root = nodes.find((n) => n.data.blockType === 'gateway_root');
  const entries = nodes.filter(
    (n) => n.data.blockType === 'entry_node' && n.data.payload?.assigned_node_ids?.includes(target),
  );
  const old = nodes.filter((n) => n.data.blockType === 'tcp_relay' && n.data.payload?.target_id === target);
  const current = old[0];
  if (
    old.length > 1 ||
    (current?.data.payload.relay_id || '') !== expected ||
    (!remove && (!root || entries.length !== 1))
  )
    return null;
  const entry = entries[0];
  const rid = current?.id || id();
  const source = edges.find((e) => e.target === rid && e.source === root?.id);
  const dest = edges.find((e) => e.source === rid && e.target === entry?.id);
  const direct = edges.find((e) => e.source === root?.id && e.target === entry?.id);
  const rest = edges.filter((e) => e.source !== rid && e.target !== rid);
  if (remove) {
    if (!current) return null;
    if (root && entry && !rest.some((e) => e.target === entry.id))
      rest.push({
        ...(source || edge(root.id, entry.id)),
        target: entry.id,
        deletable: false,
        data: { locked: true, system: true },
      });
    return { nodes: nodes.filter((n) => n.id !== rid), edges: rest };
  }
  const payload = { target_id: target, relay_id: relay, backend };
  let position = current?.position || point;
  if (!position) {
    const x = Math.min(root.position.x, entry.position.x - 530);
    if (x !== root.position.x)
      nodes = nodes.map((n) => (n === root ? { ...root, position: { ...root.position, x } } : n));
    position = { x: x + 245, y: entry.position.y };
  }
  if (!current) {
    position = { ...position };
    while (
      nodes.some((n) => Math.abs(n.position.x - position.x) < 225 && Math.abs(n.position.y - position.y) < 112)
    )
      position.y -= 140;
  }
  const next = {
    id: rid,
    type: 'block',
    position,
    deletable: false,
    data: {
      blockType: 'tcp_relay',
      label: backend === 'nginx' ? 'Nginx Stream' : 'systemd',
      status: 'ok',
      payload,
    },
  };
  const before = source || direct || edge(root.id, rid);
  const after = dest || edge(rid, entry.id);
  return {
    nodes: current ? nodes.map((n) => (n === current ? next : n)) : [...nodes, next],
    edges: [
      ...rest.filter((e) => e !== direct),
      { ...before, target: rid, deletable: true, data: {} },
      { ...after, deletable: true, data: {} },
    ],
  };
}

function studio({
  R,
  Button,
  Modal,
  Field,
  Select,
  useLocale,
  CanvasContext,
  Block,
  theme,
  icons,
  Handle,
  Position,
  update,
}) {
  const h = R.createElement,
    Context = R.createContext(null);
  const names = { nginx: 'Nginx Stream', systemd: 'systemd' };
  const mime = 'application/axottle-block';
  const types = Object.keys(names);
  const inlet = (n) => n.data.blockType === 'entry_node';
  const assignments = (n) => n.data.payload?.assigned_node_ids || [];
  const pairFor = (data, target) =>
    data.relay_options?.find((o) => o.target_id === target && o.id === data.pairs[target]);
  const stop = (e) => e.stopPropagation();

  function Provider({
    value,
    children,
    flow,
    project,
    nodes,
    edges,
    enabled,
    dirty,
    flush,
    commit,
    toPoint,
    compact,
  }) {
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
        const next = update(nodes, edges, edit, choice.point);
        if (!next)
          throw Error(
            t(
              'Проверьте шлюз и назначение моста. Обновите схему.',
              'Check the gateway and bridge assignment. Reload the canvas.',
            ),
          );
        if (!(await commit(next)))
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
            compact,
            data: view,
            entries,
            edges,
            pairs,
            orphaned,
            toPoint,
            error,
            loading,
            refresh,
          }
        : null;
    return h(
      CanvasContext.Provider,
      { value },
      h(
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
      ),
    );
  }

  function palette(items, ui) {
    if (!ui) return items;
    return items.flatMap((item) =>
      item.type === 'l4_relay'
        ? [
            item,
            ...types.map((backend) => ({
              type: 'tcp_relay_' + backend,
              backend,
              icon: icons[backend],
              accent: theme[backend].accent,
              bg: theme[backend].bg,
              border: theme[backend].border,
              paletteDraggable: true,
            })),
          ]
        : [item],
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
  const Surface = R.forwardRef(function Surface({ onDrop, ...props }, ref) {
    const ui = R.useContext(Context);
    return h('div', {
      ...props,
      ref,
      children: ui?.compact
        ? h(
            R.Fragment,
            null,
            props.children,
            h(
              'div',
              { className: 'absolute flex gap-2', style: { top: 8, left: 8, zIndex: 5 } },
              types.map((b) =>
                h(Button, { key: b, variant: 'outline', size: 'sm', onClick: () => ui.open(b) }, names[b]),
              ),
              h(Extras, { ui }),
            ),
          )
        : props.children,
      onDrop: (e) => {
        const selected = types.find((type) => e.dataTransfer.getData(mime) === 'tcp_relay_' + type);
        if (!selected) return onDrop?.(e);
        e.preventDefault();
        stop(e);
        if (!ui || !onDrop) return;
        const id = e.target.closest?.('.react-flow__node')?.dataset.id;
        ui.open(
          selected,
          '',
          ui.entries.find((n) => n.id === id)?.id || '',
          id ? undefined : ui.toPoint({ x: e.clientX, y: e.clientY }),
        );
      },
    });
  });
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
  return { Provider, Context, Node, Surface, palette, Extras, names };
}

// Apply only to the exact shipped canvas. Reuse its palette renderer,
// native form controls, graph save callback and React Flow component.
function adapt(name, s, renamed) {
  const replace = (anchor, replacement) => {
    const start = s.indexOf(anchor);
    if (start < 0 || start !== s.lastIndexOf(anchor)) throw Error('Unsupported Flow editor anchor ' + anchor);
    s = s.slice(0, start) + replacement + s.slice(start + anchor.length);
  };
  if (name === 'runtime') {
    const [a, b] = renamed.entries().next().value;
    replace(a.split('.')[1], b.split('.')[1]);
    s += '\nwindow.axottleRelayPalette=true;\n';
  } else {
    replace('_0x134b5d=new Set([', "_0x134b5d=new Set(['tcp_relay',");
    const link = 'function _0x1992fd(_0x5b1fc9,_0xa6599b){';
    replace(
      link,
      link +
        `if(_0x5b1fc9==='tcp_relay'||_0xa6599b==='tcp_relay')return !arguments[2]&&((_0x5b1fc9==='gateway_root'&&_0xa6599b==='tcp_relay')||(_0x5b1fc9==='tcp_relay'&&_0xa6599b==='entry_node'));`,
    );
    const caption = "(0x0,_0x123a68['jL'])(_0x49861f,_0x2a431e)[_0x327479(0xb48)]";
    replace(caption, "_0x2a431e==='tcp_relay'?'TCP Relay':" + caption);
    replace("'deletable':!_0x36af30", "'deletable':_0x2a431e!=='tcp_relay'&&!_0x36af30");
    replace("let _0x2e8d00={'layout':{}", "let _0x2e8d00={'layout':{},...(_0x407212?{}:{relay_graph_version:1})");
    const start = 'function _0x574f92(_0x3a0a14){';
    replace(
      start,
      `
      _0x1de26c.tcp_relay={..._0x1de26c.l4_relay,type:'tcp_relay',paletteDraggable:false};
      const relayStudio=(${studio.toString()})({
        R:_0x85e246, Button:_0x335881.$,Modal:_0x49a683.lG,Field:_0x4d62c6.zB,
        Select:_0x51d41c.l,useLocale:_0x5ac442.s,CanvasContext:_0x2c71ff,Block:_0x5ca8e9.block,
        Handle:_0x42a3b0.h7, Position:_0x22f4aa.yX,
        update:(nodes,edges,edit,point)=> (${editGraph.toString()})(nodes,edges,edit,_0x34e853,_0x7616ee,point),
        icons:{nginx:_0x40ceef.A,systemd:_0xe50f55.A},
        theme:{nginx:_0x1de26c.entry_node,systemd:_0x1de26c.transit_node}
      });
      const relayTypes={..._0x5ca8e9,block:relayStudio.Node};
      ${start}const relayUI=_0x85e246.useContext(relayStudio.Context);
    `,
    );
    replace('_0x169297[_0x2cb357(0x291e)]', 'relayStudio.palette(_0x169297,relayUI)[_0x2cb357(0x291e)]');
    replace(
      "'draggable':!_0x22b183",
      "onClick:_0xb2adc2.backend?()=>relayUI.open(_0xb2adc2.backend):undefined,'draggable':!_0x22b183",
    );
    const label = "(0x0,_0x123a68['jL'])(_0x3fd7a0,_0xb2adc2[_0xaeb94(0xec0)])[_0xaeb94(0xb48)]";
    replace(label, 'relayStudio.names[_0xb2adc2.backend]||' + label);
    replace(
      '})})]});}function _0x202d49',
      '})}),_0x85e246.createElement(relayStudio.Extras,{ui:relayUI})]});}function _0x202d49',
    );
    replace(
      "_0x2c71ff['Provider'],{'value':_0x1e3a94",
      `relayStudio.Provider,{
      enabled:!_0x407212&&!_0x1dda2c, compact:_0x4c5ada, project:_0x7765c9,flow:_0x5d36f6,nodes:_0x5f139c,
      dirty:_0xca6cb0,flush:()=>_0x535bd9(_0x30075b.current,_0x25f830.current),edges:_0x2ef8fb,
      toPoint:p=>_0x5a88ae.current?.screenToFlowPosition(p),
      commit:async({nodes,edges})=>{
       if(_0xca6cb0.current||_0x5d822f)return false;
       const generation=_0x34e52a.current;
       if(!await _0x535bd9(nodes,edges)||generation!==_0x34e52a.current)return false;
       _0xc09306();_0x30075b.current=nodes;_0x25f830.current=edges;
       _0x2c055f(nodes);_0x17be5c(edges);return true;
      },value:_0x1e3a94`,
    );
    replace("_0x4c2024[_0x587c(0x2d1)],{'ref':_0x3e1f52", "relayStudio.Surface,{'ref':_0x3e1f52");
    replace("'nodeTypes':_0x5ca8e9", "'nodeTypes':relayTypes");
  }
  new vm.Script(s);
  return s;
}

function migrate(root, dest) {
  prepareExport(root, dest, {
    required: 'new/connection-units/_.html',
    removed: [],
    inputs: {
      canvas: [
        '_next/static/chunks/8944.0b3546ae896706da.js',
        '0b3546ae896706da43fdbbbe356786eb9114c79b05d2db5106e0b339ad304d63',
      ],
      runtime: [
        '_next/static/chunks/webpack-7595a305afed2c65.js',
        '7595a305afed2c657b182184f4310a48d81537f657d6bafb296fdc3895ced3b6',
      ],
    },
    transform: adapt,
    forbidden: /0b3546ae896706da|7595a305afed2c65/,
  });
}
if (require.main === module) migrate(...process.argv.slice(2));
module.exports = { migrate, editGraph };
