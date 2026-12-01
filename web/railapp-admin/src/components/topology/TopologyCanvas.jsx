import { ReactFlow, ReactFlowProvider, useNodesState, useReactFlow } from '@xyflow/react';
import { LayoutTemplate, Maximize, Minus, Plus } from 'lucide-react';
import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { store, stored } from '../../lib/route';
import { useTheme } from '../../lib/theme';
import { IconButton } from '../ui';
import { EdgeUi, edgeTypes } from './edges';
import { floatingLine, focusSet, handlesFor } from './graph';
import { nodeTypes } from './nodes';

const FIT = { padding: 0.3, maxZoom: 1 };

/**
 * O palco da topologia. `layoutKey` identifica o arranjo (modo + origem): as
 * posições arrastadas ficam guardadas por arranjo, no navegador.
 */
export function TopologyCanvas(props) {
  return (
    <ReactFlowProvider>
      <Canvas {...props} />
    </ReactFlowProvider>
  );
}

function Canvas({ graph, mode, layoutKey, selection, onSelect, legend }) {
  const [theme] = useTheme();
  const { fitView, zoomIn, zoomOut } = useReactFlow();
  const [hovered, setHovered] = useState(null);
  const [nodes, setNodes, onNodesChange] = useNodesState([]);
  const moved = useRef({});

  // Grafo novo (dados, modo ou origem): mantém onde o usuário largou cada nó.
  useEffect(() => {
    moved.current = stored(`topology:${layoutKey}`, {});
    setNodes(graph.nodes.map((n) => ({ ...n, position: moved.current[n.id] ?? n.position })));
  }, [graph, layoutKey, setNodes]);

  useEffect(() => {
    const timer = setTimeout(() => void fitView(FIT), 80);
    return () => clearTimeout(timer);
  }, [fitView, layoutKey, graph.nodes.length]);

  const onNodeDragStop = useCallback(
    (_event, node) => {
      moved.current = { ...moved.current, [node.id]: node.position };
      store(`topology:${layoutKey}`, moved.current);
    },
    [layoutKey],
  );

  const reset = () => {
    moved.current = {};
    store(`topology:${layoutKey}`, {});
    setNodes(graph.nodes);
    setTimeout(() => void fitView(FIT), 60);
  };

  const focus = useMemo(() => focusSet(selection, graph.edges, mode), [selection, graph.edges, mode]);
  const dimmed = (id) => focus !== null && !focus.has(id);

  const viewNodes = useMemo(
    () => nodes.map((n) => ({ ...n, selected: selection?.type === 'node' && selection.id === n.id, data: { ...n.data, dim: dimmed(n.id) } })),
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [nodes, selection, focus],
  );
  const viewEdges = useMemo(() => {
    const pos = Object.fromEntries(nodes.map((n) => [n.id, n.position]));
    return graph.edges
      .filter((e) => pos[e.source] && pos[e.target])
      .map((e) => {
        const { bulge, ...handles } = e.data.float ? {} : handlesFor(pos[e.source], pos[e.target]);
        return {
          ...e,
          ...handles,
          selected: selection?.type === 'edge' && selection.id === e.id,
          // Os enlaces acesos sobem para a frente dos esmaecidos.
          zIndex: focus?.has(e.id) || e.data.kind === 'spt' ? 1 : 0,
          data: {
            ...e.data,
            bulge,
            line: e.data.float ? floatingLine(pos[e.source], pos[e.target]) : undefined,
            dim: dimmed(e.id),
            // Com um nó selecionado, os enlaces dele mostram o rótulo.
            lit: selection?.type === 'node' && focus?.has(e.id),
          },
        };
      });
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [nodes, graph.edges, selection, focus]);

  // Atalho "f" enquadra o grafo.
  useEffect(() => {
    const down = (event) => {
      if (event.key !== 'f' || event.metaKey || event.ctrlKey || event.altKey) return;
      if (event.target instanceof HTMLElement && /^(INPUT|TEXTAREA|SELECT)$/.test(event.target.tagName)) return;
      void fitView(FIT);
    };
    document.addEventListener('keydown', down);
    return () => document.removeEventListener('keydown', down);
  }, [fitView]);

  const ui = useMemo(() => ({ hovered, select: (id) => onSelect({ type: 'edge', id }) }), [hovered, onSelect]);

  return (
    <EdgeUi.Provider value={ui}>
      <div className="stage-wrap">
        <ReactFlow
          nodes={viewNodes}
          edges={viewEdges}
          nodeTypes={nodeTypes}
          edgeTypes={edgeTypes}
          colorMode={theme}
          onNodesChange={onNodesChange}
          onNodeDragStop={onNodeDragStop}
          onNodeClick={(_e, node) => onSelect({ type: 'node', id: node.id })}
          onEdgeClick={(_e, edge) => onSelect({ type: 'edge', id: edge.id })}
          onPaneClick={() => onSelect(null)}
          onEdgeMouseEnter={(_e, edge) => setHovered(edge.id)}
          onEdgeMouseLeave={() => setHovered(null)}
          nodesConnectable={false}
          edgesFocusable={false}
          deleteKeyCode={null}
          minZoom={0.3}
          maxZoom={1.75}
        />
        <div className="stage-toolbar">
          <IconButton label="Aproximar" onClick={() => zoomIn()}>
            <Plus />
          </IconButton>
          <IconButton label="Afastar" onClick={() => zoomOut()}>
            <Minus />
          </IconButton>
          <IconButton label="Enquadrar (f)" onClick={() => fitView(FIT)}>
            <Maximize />
          </IconButton>
          <div className="sep" />
          <IconButton label="Reorganizar" onClick={reset}>
            <LayoutTemplate />
          </IconButton>
        </div>
        {legend && (
          <div className="stage-legend">
            {legend.map(([label, cls]) => (
              <span key={label}>
                <i className={`rail-legend ${cls}`} /> {label}
              </span>
            ))}
          </div>
        )}
      </div>
    </EdgeUi.Provider>
  );
}
