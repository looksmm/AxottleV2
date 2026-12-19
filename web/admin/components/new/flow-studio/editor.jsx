'use client';
import React, { useEffect, useMemo, useRef, useState } from 'react';
import {
  ReactFlow,
  Background,
  Controls,
  Handle,
  Position,
  applyNodeChanges,
  applyEdgeChanges,
} from '@xyflow/react';
import '@xyflow/react/dist/style.css';
import {
  Globe,
  Server,
  Network,
  Radio,
  Cloud,
  Ban,
  Route,
  Satellite,
  Earth,
  MapPin,
  LogOut,
  AlertTriangle,
  ArrowLeft,
  Save,
  Settings,
  History,
  PanelRight,
} from 'lucide-react';
import { Button } from '../button';
import { Card } from '../card';
import { Dialog } from '../dialog';
import { StudioPanels } from './panels';
import { Properties } from './properties';
import { request } from '@/lib/api';
import { useSession } from '@/lib/state';
import { NginxLogs } from './nginx-logs';
import { Palette } from './palette';
import { blocks, blockMime, addBlock, relayLinkAllowed, freePosition, appearance } from './blocks';
import {
  titles,
  fixed,
  make,
  label,
  pack,
  unpack,
  allowed,
  remove,
  issueIds,
  entryCaption,
  linkedPools,
  clientPoolDraft,
  setCDNLegs,
} from './graph.mjs';
const icons = {
  globe: Globe,
  server: Server,
  network: Network,
  tower: Radio,
  cloud: Cloud,
  ban: Ban,
  route: Route,
  gateway: Satellite,
  internet: Earth,
  geo: MapPin,
  output: LogOut,
  error: AlertTriangle,
};
const title = (key) =>
  key === 'connectionUnits.palette'
    ? 'Палитра'
    : key === 'connectionUnits.paletteHint'
      ? 'Перетащите блок на схему'
      : key === 'connectionUnits.standaloneSingleTarget'
        ? 'В этом режиме доступен один вход'
        : key;
function Block({ data, selected }) {
  const type = data.blockType,
    d = data.payload;
  const style = blocks.find((b) => (b.type || b.key) === type && (!b.backend || b.backend === d.backend));
  const Icon = icons[style?.icon] || (fixed.has(type) ? Globe : AlertTriangle);
  const accent = style ? appearance(style).accent : 'text-[var(--axo-accent)]';
  return (
    <div
      className={
        'rounded-xl border bg-[var(--axo-surface)] w-[202px] px-4 py-3 shadow-sm ' +
        (selected
          ? 'border-[var(--axo-accent)] ring-2 ring-[var(--axo-accent)]'
          : 'border-[var(--axo-border)]')
      }
    >
      {!['gateway_root', 'gateway'].includes(type) && (
        <Handle
          type="target"
          position={Position.Left}
          style={{ width: 12, height: 12, background: 'var(--axo-accent)' }}
        />
      )}
      <div className="flex items-center gap-2">
        <Icon size={18} className={accent} />
        <strong className="text-sm truncate">{data.label}</strong>
      </div>
      <div className="text-xs mt-1 truncate text-[var(--axo-text-muted)]">
        {data.detail || style?.label || label(type)}
      </div>
      {!['pool_output', 'internet', 'blackhole'].includes(type) && (
        <Handle
          type="source"
          position={Position.Right}
          style={{ width: 12, height: 12, background: 'var(--axo-accent)' }}
        />
      )}
    </div>
  );
}
const nodeTypes = { block: Block };
const rows = (doc) => doc.items || doc.nodes || doc.groups || [];
export function Studio({ pool = false }) {
  const { project, can } = useSession();
  const [id, select] = useState('');
  useEffect(() => {
    select(location.pathname.split('/').filter(Boolean).pop());
  }, []);
  if (!project || !id) return <Card>Выберите проект</Card>;
  if (!can('connection_units.view')) return <p>Нет доступа к проекту</p>;
  return <Workspace key={project.id + id} project={project.id} id={id} pool={pool} can={can} />;
}
function OriginCheck({ host, node, domain, check }) {
  const match = check?.dns === 'match';
  const strict = check?.tls === 'strict';
  return (
    <div className="text-sm space-y-1 break-words">
      <p>
        Cloudflare · {host} → {node} ({domain})
      </p>
      <p className={match && strict ? 'text-emerald-500' : 'text-orange-500'}>
        {match ? 'DNS совпадает' : check?.dns === 'mismatch' ? 'DNS расходится с планом' : 'DNS не проверен'}
        {check?.actual && !match && ' · В DNS указана ' + check.actual}
        {' · '}
        {strict ? 'Строгий TLS в зоне' : 'Строгий TLS не подтверждён'}
      </p>
    </div>
  );
}

function Workspace({ project, id, pool, can }) {
  const path = (pool ? 'node-groups/' : 'connection-units/') + encodeURIComponent(id);
  const [doc, load] = useState(null),
    [graph, draw] = useState({ nodes: [], edges: [] }),
    [busy, setBusy] = useState(false),
    [error, fail] = useState(''),
    [note, report] = useState('');
  const [dirty, touch] = useState(false),
    [item, edit] = useState(null),
    [menu, popup] = useState(null),
    [tab, show] = useState(''),
    [plan, review] = useState(null);
  const [xhttpDraft, setXHTTPDraft] = useState(null);
  const [configSaving, setConfigSaving] = useState(false);
  const view = useRef(null),
    box = useRef(null),
    writing = useRef(false),
    controller = useRef(null);
  const api = useMemo(
    () =>
      (route = '', body, method, graphStamp) =>
        sessionStorage.getItem('axo.workspace') !== project
          ? Promise.reject(Error('Проект изменился'))
          : request(route.startsWith('/') ? route.slice(1) : path + route, {
              body,
              method: method || (body ? 'POST' : 'GET'),
              project,
              graphStamp,
              signal: controller.current?.signal,
            }),
    [path, project],
  );
  async function run(task) {
    if (writing.current) return;
    writing.current = true;
    setBusy(true);
    report('');
    fail('');
    try {
      await task();
    } catch (e) {
      if (e.name !== 'AbortError') fail(e.status === 409 ? 'Конфликт изменений. ' + e.message : e.message);
    } finally {
      writing.current = false;
      setBusy(false);
    }
  }
  async function start() {
    const canEdit = can('connection_units.edit');
    const signal = controller.current?.signal;
    const missing = {};
    async function catalog(key, route) {
      try {
        return await api(route);
      } catch (e) {
        if (e.name === 'AbortError') throw e;
        missing[key] = true;
        return {};
      }
    }
    const [unit, res, source, nodes, groups, ha, proxy] = await Promise.all([
      api(),
      !pool || canEdit
        ? api('/' + path + '/resources')
        : Promise.resolve({ can_edit: false, block_types: [] }),
      pool ? null : api('/' + path + '/graph'),
      can('nodes.view') ? api('/nodes') : {},
      pool ? {} : api('/node-groups'),
      canEdit ? catalog('l4_relay', '/connection-units/haproxy-park/resources') : {},
      canEdit ? catalog('external_proxy', '/connection-units/proxy-park/items') : {},
    ]);
    if (signal?.aborted) return;
    if (
      unit.project_id !== project ||
      (res.project_id && res.project_id !== project) ||
      (source && unit.draft_version_id !== source.version_id)
    )
      throw Error('Проект или версия изменились. Обновите схему.');
    const original = pool ? unit.graph : source;
    const model = unpack(original);
    load({
      unit,
      res,
      original,
      inventory: {
        missing,
        nodes: rows(nodes),
        pools: rows(groups),
        ha: ha.resources || [],
        proxy: proxy.items || [],
        listeners: res.listeners || [],
      },
    });
    draw(model);
    touch(false);
    edit(null);
    review(null);
  }
  useEffect(() => {
    const signal = new AbortController();
    controller.current = signal;
    run(start);
    return () => {
      signal.abort();
      writing.current = false;
    };
  }, [id, project]);
  useEffect(() => {
    if (!dirty && !busy && !xhttpDraft && !configSaving) return;
    const warn = (e) => {
      e.preventDefault();
      e.returnValue = true;
    };
    window.addEventListener('beforeunload', warn);
    return () => window.removeEventListener('beforeunload', warn);
  }, [dirty, busy, xhttpDraft, configSaving]);
  const unit = doc?.unit;
  const supported = new Set(doc?.res.block_types || []);
  const unknown =
    !!doc?.res.can_edit &&
    graph.nodes.some((n) => !supported.has(n.data.blockType) || !titles[n.data.blockType]);
  const locked = busy || !doc?.res.can_edit || unknown;
  const unavailable = graph.nodes.some((n) => doc?.inventory.missing[n.data.blockType]);
  const scope = {
    readOnly: locked,
    standalone: unit?.mode === 'standalone',
    pool,
    canSelectRelay: !pool,
    supported,
    poolTypes: supported,
  };
  function change(g) {
    if (locked) return;
    draw(g);
    touch(true);
    review(null);
    fail('');
    report('');
    popup(null);
  }
  function center() {
    const b = box.current.getBoundingClientRect();
    return freePosition(
      graph.nodes,
      view.current.screenToFlowPosition({ x: b.left + b.width / 2 - 100, y: b.top + b.height / 2 - 42 }),
    );
  }
  function add(key, at) {
    if (locked || !view.current) return;
    const created = addBlock(graph, scope, key, at || center(), make, label);
    if (!created) return;
    const n = created.node;
    if (n.data.blockType === 'entry_node')
      n.data.payload = {
        protocol: 'vless',
        transport: 'xhttp',
        security: 'reality',
        flow: '',
        assigned_node_ids: [],
        advanced: { port: 443 },
        transport_settings: { mode: 'auto', path: '/' },
        reality: { shortIds: [], fingerprint: 'chrome' },
      };
    change(created.graph);
    if (created.openEditor) edit(n);
  }
  function copy(n) {
    if (locked || fixed.has(n.data.blockType)) return;
    const clone = {
      ...structuredClone(n),
      id: make.id(),
      position: freePosition(graph.nodes, { x: n.position.x + 20, y: n.position.y + 120 }),
      selected: true,
    };
    delete clone.data.original;
    delete clone.data.detail;
    if (clone.data.blockType === 'entry_node' && scope.standalone)
      return fail('В этом режиме доступен один вход.');
    change({ ...graph, nodes: [...graph.nodes.map((a) => ({ ...a, selected: false })), clone] });
  }
  function erase(n) {
    change(remove(graph, n));
  }
  useEffect(() => {
    function keys(e) {
      if (
        locked ||
        tab ||
        item ||
        !box.current?.contains(e.target) ||
        e.target.closest('input,textarea,button,select,[contenteditable]')
      )
        return;
      const selected = [...graph.nodes, ...graph.edges].filter((n) => n.selected);
      if (e.key === 'Delete' || e.key === 'Backspace') {
        e.preventDefault();
        if (selected.length) change(selected.reduce(remove, graph));
      }
      if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === 'd' && selected[0]?.type === 'block') {
        e.preventDefault();
        copy(selected[0]);
      }
      if (e.key === 'Escape') popup(null);
    }
    window.addEventListener('keydown', keys);
    return () => window.removeEventListener('keydown', keys);
  });
  async function save(next = graph) {
    if (locked || (!dirty && next === graph)) return;
    const data = pack(next, doc.original);
    const result = pool
      ? await api('/' + path, { graph: data, revision: unit.revision }, 'PATCH')
      : await api(
          '/' + path + '/graph',
          { blocks: data.blocks, edges: data.edges, layout: data.layout, relay_graph_version: 1, expected_flow_updated_at: unit.updated_at },
          'PUT',
          doc.original.graphStamp,
        );
    if (!pool && (!result.blocks || !result.flow_updated_at || !result.graphStamp)) {
      await start();
      report('Черновик сохранён.');
      return;
    }
    const original = pool ? result.graph : result;
    draw(unpack(original));
    load({ ...doc, original, unit: pool ? result : { ...unit, updated_at: result.flow_updated_at } });
    touch(false);
    review(null);
    report(pool ? 'Точка сохранена. Проверьте связанные Flow перед публикацией.' : 'Черновик сохранён.');
  }
  function navigate(issue) {
    const id = issueIds(issue).find((id) => graph.nodes.some((n) => n.id === id));
    if (!id) return fail('Блок из проверки отсутствует в этой версии.');
    show('');
    const node = graph.nodes.find((n) => n.id === id);
    view.current?.fitView({ nodes: [node], maxZoom: 1.15 });
    edit(node);
  }
  async function compile() {
    review(null);
    const p = await api('/' + path + '/compile', {});
    review(p);
    show('План');
  }
  async function publish() {
    if (!plan?.id || !plan.revision || dirty || unknown || unavailable || plan.bundle_id !== id) return;
    const r = await api('/' + path + '/apply', {
      expected_compile_plan_id: plan.id,
      expected_compile_revision: plan.revision,
    });
    if (r.status !== 'applied' || !r.apply_version_id)
      throw Error('Применение не подтверждено. Проверьте состояние Flow.');
    show('');
    await start();
    report(['Опубликована версия №' + r.version_number, ...(r.cleanup_notes || [])].join(' '));
  }
  const warning = error && (
    <p role="alert" className="text-orange-500 text-sm break-words">
      {error}
    </p>
  );
  if (!doc)
    return (
      <Card>
        {warning || 'Загружаем схему…'}
        {!busy && <Button onClick={() => run(start)}>Обновить</Button>}
      </Card>
    );
  const inventory = doc.inventory;
  function detail(n) {
    const d = n.data.payload;
    if (n.data.blockType === 'external_ingress') {
      const connected = linkedPools(graph, n);
      if (connected) return connected.entry ? 'Пул выбирает сервер' : 'Пул выбирает клиент';
    }
    if (d.haproxy_resource_id) {
      const ha = inventory.ha.find((x) => x.id === d.haproxy_resource_id);
      if (!ha) return 'HAProxy · нет данных';
      if (ha.kind === 'pool') return 'Пул HAProxy · ' + ha.name;
      const port = ha.spec.instance?.listeners?.find((l) => l.id === d.haproxy_listener_id);
      return ha.name + (port ? ' · TCP ' + (port.port || port.listen_port) : ' · проверьте порт');
    }
    if (d.proxy_park_item_id) {
      const proxy = inventory.proxy.find((x) => x.id === d.proxy_park_item_id);
      return proxy ? proxy.name + (proxy.enabled === false ? ' · отключён' : '') : 'Прокси · нет данных';
    }
    if (d.node_group_id)
      return 'Пул · ' + (inventory.pools.find((x) => x.id === d.node_group_id)?.name || 'Недоступен');
    if (d.relay_id) {
      const pair = inventory.listeners.find((x) => x.id === d.relay_id && x.target_id === d.target_id);
      return pair ? pair.name + ' → ' + pair.bridge : 'Проверьте привязку';
    }
    if (d.assigned_node_ids?.length)
      return inventory.nodes
        .filter((x) => d.assigned_node_ids.includes(x.id))
        .map((x) => x.name)
        .join(', ');
    return n.data.status === 'incomplete' ? 'Заполните свойства' : '';
  }
  const cdnEntryNode = graph.nodes.find(
    (n) => n.data.blockType === 'entry_node' && n.data.payload?.cdn_provider === 'yandex',
  );
  const options = pool
    ? ['Балансировка', 'Связанные Flow', 'Гео']
    : ['Настройки', 'IPv6', 'Версии', 'Выдача'];
  const menuAt = (e, n) => {
    e.preventDefault();
    popup({
      x: Math.min(e.clientX, window.innerWidth - 205),
      y: Math.min(e.clientY, window.innerHeight - 156),
      n,
    });
  };
  return (
    <div className="space-y-3">
      <div className="flex flex-wrap gap-2 items-center">
        <Button
          size="icon"
          aria-label="К списку"
          variant="ghost"
          onClick={() => {
            const params = new URLSearchParams(location.search);
            if (params.get('from') === 'resources') {
              location.assign('/new/haproxy?resource=' + encodeURIComponent(params.get('resource') || ''));
              return;
            }
            const overview = params.get('from') === 'overview';
            location.assign(
              pool
                ? '/new/node-groups'
                : overview
                  ? '/new/connection-units/verification'
                  : '/new/connection-units',
            );
          }}
        >
          <ArrowLeft size={17} />
        </Button>
        <h1 className="text-xl font-semibold mr-auto">{unit.name}</h1>
        <span className="text-xs text-[var(--axo-text-muted)]">
          {dirty ? 'Есть изменения' : pool ? 'Внутренняя точка' : 'Flow Studio'}
        </span>
        {!locked && (
          <Button variant="outline" leftIcon={<Save size={16} />} disabled={!dirty} onClick={() => run(save)}>
            Сохранить
          </Button>
        )}
        {!pool && can('connection_units.apply') && (
          <Button disabled={busy || dirty || unknown || unavailable} onClick={() => run(compile)}>
            Проверить план
          </Button>
        )}
      </div>
      <div className="flex gap-2 flex-wrap">
        {options.map((t) => (
          <Button
            variant="secondary"
            size="sm"
            key={t}
            disabled={busy || dirty}
            onClick={() => {
              fail('');
              show(t);
            }}
          >
            {t === 'IPv6' && cdnEntryNode ? 'Каскады IPv4/IPv6' : t}
          </Button>
        ))}
        <Button
          size="sm"
          variant="ghost"
          disabled={busy}
          onClick={() => {
            if (!dirty || confirm('Загрузить сохранённую схему и сбросить локальные изменения?')) run(start);
          }}
        >
          Обновить
        </Button>
      </div>
      {unknown && (
        <p role="alert">У схемы есть неизвестный блок. Сохранение отключено во избежание потери данных.</p>
      )}
      {Object.keys(inventory.missing).length > 0 && (
        <p role="alert">
          Не удалось загрузить{' '}
          {Object.keys(inventory.missing)
            .map((k) => (k === 'l4_relay' ? 'HAProxy' : 'внешние прокси'))
            .join(', ')}
          .{unavailable && ' Проверка и применение приостановлены. Привязки сохранены.'} Обновите схему.
        </p>
      )}
      {warning}
      {note && <p role="status">{note}</p>}
      <div className={'grid gap-3 ' + (!locked ? 'lg:grid-cols-[218px_minmax(0,1fr)]' : '')}>
        {!locked && (
          <aside className="max-lg:max-h-44 overflow-auto">
            <Palette graph={graph} scope={scope} icons={icons} t={title} label={label} select={add} />
          </aside>
        )}
        <div
          ref={box}
          tabIndex={0}
          className="relative min-w-0 rounded-xl border border-[var(--axo-border)] overflow-hidden h-[65vh] min-h-96"
          onDragOver={(e) => e.preventDefault()}
          onDrop={(e) => {
            e.preventDefault();
            add(
              e.dataTransfer.getData(blockMime),
              view.current.screenToFlowPosition({ x: e.clientX, y: e.clientY }),
            );
          }}
        >
          <ReactFlow
            nodeTypes={nodeTypes}
            nodes={graph.nodes.map((n) => ({
              ...n,
              data: { ...n.data, label: entryCaption(n.data, inventory.nodes), detail: detail(n) },
            }))}
            edges={graph.edges.map((e) => ({
              ...e,
              label:
                e.data?.condition?.route_mode === 'conditions' ? 'Фильтр · ' + e.data.priority : undefined,
              style: { stroke: 'var(--axo-accent)', strokeWidth: e.selected ? 4 : 1.8 },
            }))}
            onInit={(instance) => {
              view.current = instance;
            }}
            fitView
            minZoom={0.1}
            maxZoom={2}
            deleteKeyCode={null}
            onNodesChange={(changes) => {
              const safe = changes.filter(
                (c) => c.type === 'select' || c.type === 'dimensions' || (c.type === 'position' && !locked),
              );
              if (safe.some((c) => c.type === 'position')) {
                touch(true);
                review(null);
              }
              draw((g) => ({ ...g, nodes: applyNodeChanges(safe, g.nodes) }));
            }}
            onEdgesChange={(c) =>
              draw((g) => ({
                ...g,
                edges: applyEdgeChanges(
                  c.filter((x) => x.type === 'select'),
                  g.edges,
                ),
              }))
            }
            onNodeDoubleClick={(_, n) => edit(n)}
            onEdgeDoubleClick={(_, e) => edit(e)}
            onNodeContextMenu={menuAt}
            onEdgeContextMenu={menuAt}
            onPaneClick={() => popup(null)}
            onNodeClick={() => {
              popup(null);
              box.current.focus();
            }}
            onEdgeClick={() => {
              popup(null);
              box.current.focus();
            }}
            nodesDraggable={!locked}
            nodesConnectable={!locked}
            onConnect={(l) => {
              if (allowed(graph, l, relayLinkAllowed))
                change({ ...graph, edges: [...graph.edges, make.edge(l.source, l.target)] });
              else
                fail(
                  'Проверьте направление связи, повтор или цикл. Ретранслятор соединяется с входной нодой.',
                );
            }}
          >
            <Background gap={20} color="var(--axo-border)" />
            <Controls showInteractive={false} />
          </ReactFlow>
          {menu && (
            <Card className="fixed z-50 flex flex-col gap-1 !p-2" style={{ left: menu.x, top: menu.y }}>
              <Button
                variant="ghost"
                onClick={() => {
                  edit(menu.n);
                  popup(null);
                }}
              >
                Свойства
              </Button>
              {!locked && !fixed.has(menu.n.data?.blockType) && (
                <>
                  {menu.n.type === 'block' && (
                    <Button variant="ghost" onClick={() => copy(menu.n)}>
                      Копировать
                    </Button>
                  )}
                  <Button variant="ghost" onClick={() => erase(menu.n)}>
                    Удалить
                  </Button>
                </>
              )}
            </Card>
          )}
        </div>
      </div>
      <div className="text-sm text-[var(--axo-text-muted)]">
        Двойное нажатие открывает свойства. Для связи перетащите маркер между блоками. Контекстное меню
        доступно по правой кнопке.
      </div>
      {[...graph.nodes, ...graph.edges]
        .filter((n) => n.selected)
        .slice(0, 1)
        .map((n) => (
          <Button key={n.id} variant="outline" onClick={(e) => menuAt(e, n)}>
            Действия с выбранным элементом
          </Button>
        ))}
      {item && (
        <Properties
          item={item}
          xmuxScope={[project, id, item.id]}
          pool={pool}
          locked={locked || !!inventory.missing[item.data?.blockType]}
          inventory={inventory}
          close={() => edit(null)}
          linked={!pool && linkedPools(graph, item)}
          save={(n, conversion) => {
            const key = n.type === 'block' ? 'nodes' : 'edges';
            const draft = { ...graph, [key]: graph[key].map((o) => (o.id === n.id ? n : o)) };
            change(conversion ? clientPoolDraft(draft, n, conversion.zone) : draft);
            edit(null);
          }}
        />
      )}
      {tab && (
        <Dialog
          open
          title={tab === 'IPv6' && cdnEntryNode ? 'Каскады IPv4/IPv6' : tab}
          size="xl"
          onClose={() => {
            if (busy || configSaving) return;
            if (xhttpDraft && !confirm('Закрыть настройки и сбросить несохранённые изменения XHTTP?')) return;
            setXHTTPDraft(null);
            show('');
          }}
        >
          <div className="space-y-4">
            {warning}
            {tab === 'План' && plan && (
              <>
                <strong>{plan.status === 'compiled' ? 'План собран' : 'Требуется проверка'}</strong>
                {Object.entries(plan.palette?.yandex_cdn || {}).map(([id, y]) => (
                  <Card key={id}>
                    <div className="space-y-2 break-words">
                      <strong>Yandex Cloud CDN · XHTTP packet-up</strong>
                      <p>
                        {y.address}:443 → {y.origin}:443 → 127.0.0.1:9003
                      </p>
                      <p className="text-sm">
                        Клиент получит домен CDN. Пул и правила маршрутизации применяются на источнике. Порт
                        Xray останется локальным.
                      </p>
                      {Object.entries(plan.profiles?.find((p) => p.role === 'entry')?.cdn_routes || {}).map(
                        ([tag, l]) => (
                          <p key={tag} className="text-sm">
                            {l.node} ·{' '}
                            {l.source ? 'IPv6' : l.family === 'ipv4' ? 'IPv4' : 'По настройкам пула'} ·{' '}
                            {l.address || 'Нет адреса'}
                          </p>
                        ),
                      )}
                      <p className="text-sm">
                        Проверка CDN охватывает путь до Nginx. Результат запроса через Xray появится после
                        применения в «Конфиги → Обзор».
                      </p>
                    </div>
                  </Card>
                ))}
                {plan.websocket_delivery && (
                  <Card>
                    {plan.websocket_delivery.selection === 'client' ? (
                      <>
                        <strong>Выбор выхода на клиенте · Xray JSON</strong>
                        <p className="text-sm">
                          Основных путей — {plan.websocket_delivery.primary}. По доменным правилам —{' '}
                          {plan.websocket_delivery.filtered}. При одном адресе подключения пути различаются по
                          WebSocket. Отдельная ссылка содержит только основной путь.
                        </p>
                      </>
                    ) : (
                      <>
                        <strong>Маршрутизация на сервере</strong>
                        <p className="text-sm">
                          Клиент подключается ко входу. Дальнейший маршрут выбирает Xray на принимающей ноде.
                        </p>
                      </>
                    )}
                  </Card>
                )}
                <NginxLogs files={plan.nginx_log_installers} />
                {(plan.websocket_entries || []).map((w) => (
                  <Card key={[w.block_id, w.origin, w.path].join(':')}>
                    <div className="space-y-2 break-words">
                      <strong>
                        WebSocket · TLS{w.external ? ' · Внешний вход' : ''}
                        {plan.websocket_delivery?.selection === 'client' &&
                          (w.filtered ? ' · По доменам' : ' · По умолчанию')}
                      </strong>
                      <dl className="grid gap-3 sm:grid-cols-2 text-sm">
                        <div>
                          <dt className="text-[var(--axo-text-muted)]">Адрес в подписке</dt>
                          <dd>
                            {w.address}:{w.port}
                          </dd>
                        </div>
                        <div>
                          <dt className="text-[var(--axo-text-muted)]">Принимающая нода</dt>
                          <dd>
                            {w.node} · {w.origin}
                            {!w.local && ':' + w.origin_port}
                            {w.local && <div>Локально · 127.0.0.1:{w.origin_port}</div>}
                          </dd>
                        </div>
                        <div>
                          <dt className="text-[var(--axo-text-muted)]">Host и SNI</dt>
                          <dd>{w.address}</dd>
                        </div>
                        <div>
                          <dt className="text-[var(--axo-text-muted)]">Путь</dt>
                          <dd className="break-all">{w.path}</dd>
                        </div>
                      </dl>
                      {w.cdn_host && (
                        <OriginCheck
                          host={w.cdn_host}
                          node={w.node}
                          domain={w.origin}
                          check={plan.websocket_checks?.find(
                            (x) => x.node_id === w.node_id && x.host === w.cdn_host,
                          )}
                        />
                      )}
                    </div>
                  </Card>
                ))}
                {(plan.issues || []).map((issue, i) => (
                  <Card key={i}>
                    <p>{issue.message || issue.params?.message || issue.code}</p>
                    <small>{issue.code}</small>
                    {issueIds(issue).length > 0 && (
                      <Button variant="ghost" onClick={() => navigate(issue)}>
                        Показать блок
                      </Button>
                    )}
                  </Card>
                ))}
                <details>
                  <summary>Операции плана</summary>
                  <pre className="overflow-auto text-xs">
                    {JSON.stringify(plan.operations || plan.actions || [], null, 2)}
                  </pre>
                </details>
                {plan.status === 'compiled' && !plan.issues?.some((x) => x.severity === 'error') && (
                  <Button
                    disabled={busy || unavailable || !plan.revision || !plan.id}
                    onClick={() => {
                      if (
                        confirm(
                          'Применить проверенный план «' + unit.name + '»? Могут измениться общие профили.',
                        )
                      )
                        run(publish);
                    }}
                  >
                    Применить Flow
                  </Button>
                )}
              </>
            )}
            {tab !== 'План' && (
              <StudioPanels
                saveCDN={
                  cdnEntryNode
                    ? async (changes) => {
                        await save(setCDNLegs(graph, cdnEntryNode, changes));
                        show('');
                      }
                    : undefined
                }
                {...{ unit, api, tab, project, pool, can, busy, run, report, locked }}
                transport={{ draft: xhttpDraft, setDraft: setXHTTPDraft, saving: setConfigSaving, busy, configSaving }}
                onConfigured={(config) => {
                  review(null);
                  load((current) => ({ ...current, unit: {
                    ...current.unit,
                    updated_at: config.flow_updated_at,
                    balancer_settings: config.balancer_settings,
                  } }));
                }}
                updated={async () => {
                  setXHTTPDraft(null);
                  show('');
                  await start();
                }}
              />
            )}
          </div>
        </Dialog>
      )}
    </div>
  );
}
