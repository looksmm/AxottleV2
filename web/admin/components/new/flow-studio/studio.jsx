import * as React from 'react';
import { addBlock, blocks, blockMime, disabled, freePosition, removePair, visibleBlocks } from './blocks';
import { Palette } from './palette';
import { createRelayEditor } from './relay-editor';

function snapshot(canvas) {
  return { nodes: canvas.nodesRef.current, edges: canvas.edgesRef.current };
}

// Use the editor's undo stack and serializer for every insertion. Confirmed
// changes must survive a version check before the dialog reports success.
async function commit(canvas, { nodes, edges }, confirmed) {
  if (canvas.readOnly) return false;
  if (confirmed) {
    if (canvas.dirty.current) return false;
    const gen = canvas.generation.current;
    if (!(await canvas.save(nodes, edges)) || gen !== canvas.generation.current) return false;
    canvas.history();
  } else canvas.queue({ nodes, edges });
  canvas.nodesRef.current = nodes;
  canvas.edgesRef.current = edges;
  canvas.setNodes(nodes);
  canvas.setEdges(edges);
  return true;
}

function afterAdd(canvas, node, open) {
  const w = canvas.walkthrough.current;
  if (w.active && node.data.blockType === 'entry_node' && w.step === 'canvas_entry') w.advance('entry_config');
  if (w.active && node.data.blockType === 'warp' && w.step === 'canvas_warp') w.advance('canvas_link_warp');
  if (open) setTimeout(() => canvas.initialEditor({ node: { ...node }, isInitial: true }), 0);
}

// The host supplies React Flow primitives, translations and controls.
// Block selection, placement and graph changes are owned by this module.
export function createStudio(host) {
  const relay = createRelayEditor(host);
  const StudioContext = React.createContext(null);
  const make = { id: host.newId, edge: host.newEdge };
  const poolTypes = new Set(host.poolChoices.map(([type]) => type));
  const scopeFor = (canvas, ui) => ({
    readOnly: canvas.readOnly,
    pool: canvas.pool,
    poolTypes,
    standalone: canvas.mode === 'standalone',
    canSelectRelay: !!ui,
  });

  async function place(canvas, scope, item, point, edit) {
    const graph = snapshot(canvas);
    if (!point && !edit) {
      const r = canvas.panelRef.current.getBoundingClientRect();
      point = freePosition(
        graph.nodes,
        canvas.screenToFlow({ x: r.left + r.width / 2 - 78, y: r.top + r.height / 2 - 22 }),
      );
    }
    const next = addBlock(graph, scope, item.key, point, make, (type) => host.label(canvas.t, type), edit);
    if (!next) {
      if (item.connect === 'gateway')
        canvas.report(
          canvas.t('connectionUnits.ingressGatewayMissing', 'Не найдена точка выдачи для входного блока.'),
        );
      return false;
    }
    if (!(await commit(canvas, next.graph, !!edit))) return false;
    afterAdd(canvas, next.node, next.openEditor);
    return true;
  }

  function Controller({ canvas, children }) {
    const { t, readOnly, compact, screenToFlow } = canvas;
    const ui = React.useContext(relay.Context);
    const scope = scopeFor(canvas, ui);
    function select(key, point, over) {
      const item = visibleBlocks(scope).find((b) => b.key === key);
      if (!item || disabled(item, scope, snapshot(canvas))) return;
      if (item.backend) {
        const target = ui.entries.find((n) => n.id === over);
        ui.open(item.backend, '', target?.id || '', target ? undefined : point);
      } else void place(canvas, scope, item, point);
    }
    function drop(event) {
      event.preventDefault();
      const key = event.dataTransfer.getData(blockMime);
      if (!key || readOnly || compact) return;
      event.stopPropagation();
      const point = screenToFlow({ x: event.clientX, y: event.clientY });
      select(key, point, event.target.closest?.('.react-flow__node')?.dataset.id);
    }
    return (
      <StudioContext.Provider
        value={{
          scope,
          graph: canvas,
          icons: host.icons,
          t,
          label: (type) => host.label(t, type),
          select,
          drop,
          ui,
          compact,
        }}
      >
        {children}
      </StudioContext.Provider>
    );
  }

  function Provider({ value, children, ...canvas }) {
    function applySelection(edit, point, ui) {
      const scope = scopeFor(canvas, ui);
      if (!scope.canSelectRelay || scope.readOnly || scope.pool) return false;
      if (edit.remove) {
        const next = removePair(snapshot(canvas), edit, make);
        return !!next && commit(canvas, next, true);
      }
      const item = blocks.find((b) => b.backend && b.backend === edit.backend);
      return !!item && place(canvas, scope, item, point, edit);
    }
    return (
      <host.CanvasContext.Provider value={value}>
        <relay.Provider
          {...canvas}
          enabled={!canvas.pool && !canvas.readOnly}
          applySelection={applySelection}
          flush={() => canvas.save(canvas.nodesRef.current, canvas.edgesRef.current)}
        >
          <Controller canvas={canvas}>{children}</Controller>
        </relay.Provider>
      </host.CanvasContext.Provider>
    );
  }
  function Sidebar() {
    const state = React.useContext(StudioContext);
    return (
      <Palette {...state}>
        <relay.Extras ui={state.ui} />
      </Palette>
    );
  }
  const Surface = React.forwardRef(function Surface({ children, ...props }, ref) {
    const { compact, ui, drop } = React.useContext(StudioContext);
    return (
      <div {...props} ref={ref} onDrop={drop}>
        {children}
        {compact && ui && (
          <div className="absolute" style={{ top: 8, left: 8, zIndex: 5 }}>
            <Sidebar />
          </div>
        )}
      </div>
    );
  });
  return { Provider, Sidebar, Surface, Node: relay.Node };
}
