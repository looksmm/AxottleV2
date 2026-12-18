import * as React from 'react';
import { addBlock, blockMime, freePosition, relayLinkAllowed } from './blocks';
import { Palette } from './palette';
import { createRelayEditor } from './relay-editor';

function snapshot(canvas) {
  return { nodes: canvas.nodesRef.current, edges: canvas.edgesRef.current };
}

function commit(canvas, { nodes, edges }) {
  if (canvas.readOnly) return;
  canvas.queue({ nodes, edges });
  canvas.nodesRef.current = nodes;
  canvas.edgesRef.current = edges;
  canvas.setNodes(nodes);
  canvas.setEdges(edges);
}

function afterAdd(canvas, node, open) {
  const w = canvas.walkthrough.current;
  if (w.active && node.data.blockType === 'entry_node' && w.step === 'canvas_entry')
    w.advance('entry_config');
  if (w.active && node.data.blockType === 'warp' && w.step === 'canvas_warp') w.advance('canvas_link_warp');
  if (open) setTimeout(() => canvas.initialEditor({ node: { ...node }, isInitial: true }), 0);
}

export function createStudio(host) {
  const { Provider: Inventory, Editor, Node, Context } = createRelayEditor(host);
  const StudioContext = React.createContext(null);
  const make = { id: host.newId, edge: host.newEdge };
  const poolTypes = new Set(host.poolChoices.map(([type]) => type));

  function Controller({ canvas, children }) {
    const { t, readOnly, pool, mode, compact } = canvas;
    const inventory = React.useContext(Context);
    const scope = {
      readOnly: readOnly || !inventory?.canChangeGraph,
      pool,
      poolTypes,
      standalone: mode === 'standalone',
      canSelectRelay: !!inventory?.canEdit,
      supported: inventory?.supported,
    };
    function select(key, point) {
      const graph = snapshot(canvas);
      if (!point) {
        const r = canvas.panelRef.current.getBoundingClientRect();
        point = freePosition(
          graph.nodes,
          canvas.screenToFlow({ x: r.left + r.width / 2 - 78, y: r.top + r.height / 2 - 22 }),
        );
      }
      const next = addBlock(graph, scope, key, point, make, (type) => host.label(t, type));
      if (!next) {
        if (key === 'external_ingress')
          canvas.report(
            t('connectionUnits.ingressGatewayMissing', 'Не найдена точка выдачи для входного блока.'),
          );
        return;
      }
      commit(canvas, next.graph);
      afterAdd(canvas, next.node, next.openEditor);
    }
    function drop(event) {
      event.preventDefault();
      const key = event.dataTransfer.getData(blockMime);
      if (!key || readOnly || compact) return;
      event.stopPropagation();
      select(key, canvas.screenToFlow({ x: event.clientX, y: event.clientY }));
    }
    return (
      <StudioContext.Provider value={{ canvas, scope, inventory, select, drop }}>
        {children}
      </StudioContext.Provider>
    );
  }
  function Provider({ value, children, ...canvas }) {
    return (
      <host.CanvasContext.Provider value={value}>
        <Inventory {...canvas}>
          <Controller canvas={canvas}>{children}</Controller>
        </Inventory>
      </host.CanvasContext.Provider>
    );
  }
  function Sidebar() {
    const { canvas, scope, inventory, select } = React.useContext(StudioContext);
    return (
      <Palette
        scope={scope}
        graph={canvas}
        icons={host.icons}
        t={canvas.t}
        label={(type) => host.label(canvas.t, type)}
        select={select}
        compact={canvas.compact}
      >
        {inventory?.error && (
          <host.Button variant="outline" size="sm" onClick={inventory.refresh}>
            {inventory.t('Обновить список блоков', 'Refresh blocks')}
          </host.Button>
        )}
      </Palette>
    );
  }

  const Surface = React.forwardRef(function Surface({ children, ...props }, ref) {
    const { canvas, drop, scope } = React.useContext(StudioContext);
    return (
      <div {...props} ref={ref} onDrop={drop}>
        {children}
        {canvas.compact && scope.canSelectRelay && (
          <div className="absolute" style={{ top: 8, left: 8, zIndex: 5 }}>
            <Sidebar />
          </div>
        )}
      </div>
    );
  });
  return { Provider, Sidebar, Surface, Node, Editor, relayLinkAllowed };
}
