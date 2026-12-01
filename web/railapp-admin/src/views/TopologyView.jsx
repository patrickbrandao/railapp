import { ArrowRight, Cable, Crosshair, Grid3x3, Route, Server, Share2 } from 'lucide-react';
import { useMemo, useState } from 'react';
import { buildMesh, buildPaths } from '../components/topology/graph';
import { TopologyCanvas } from '../components/topology/TopologyCanvas';
import { Badge, Button, Check, Drawer, DrawerSection, KeyValue, Segmented, Status } from '../components/ui';
import { fmtMs } from '../lib/format';
import { store, stored } from '../lib/route';
import { RoleBadge } from './shared';

const LEGEND = {
  paths: [
    ['Menor caminho', 'spt'],
    ['Alternativo', 'alt'],
  ],
  mesh: [
    ['Ativo', 'up'],
    ['Sem resposta', 'down'],
    ['Desativado', 'off'],
  ],
};

function nodeState(n) {
  if (!n.online) return { tone: 'danger', label: 'Offline' };
  return n.overload ? { tone: 'warn', label: 'Overload' } : { tone: 'ok', label: 'Online' };
}

/** A rota de menor custo entre dois servidores, salto a salto. */
function RouteSteps({ path, nameOf }) {
  if (!path?.reachable) return <p className="list-empty">Inalcançável</p>;
  if (path.hop_count === 0) return null;
  return (
    <ol className="rail-hops">
      {path.tunnels.map((tunnel, i) => (
        <li key={`${tunnel}-${i}`}>
          <span className="hop">
            {nameOf(path.hops[i])} <ArrowRight /> {nameOf(path.hops[i + 1])}
          </span>
          <span className="via">{tunnel}</span>
          <span className="cost">{path.step_costs?.[i] ?? '—'}</span>
        </li>
      ))}
    </ol>
  );
}

function RouteSummary({ path }) {
  if (!path?.reachable || path.hop_count === 0) return null;
  return (
    <KeyValue
      rows={[
        ['Custo', String(path.total_cost), true],
        ['Latência', fmtMs(path.est_latency_ms), true],
        ['Saltos', String(path.hop_count), true],
      ]}
    />
  );
}

export function TopologyView({ topology, tunnels = [], onOpen }) {
  const nodes = topology?.nodes || [];
  const matrix = topology?.matrix || {};
  const [mode, setModeState] = useState(() => stored('topology-mode', 'paths'));
  const [originPick, setOrigin] = useState('');
  const [showAlt, setShowAlt] = useState(false);
  const [selection, setSelection] = useState(null);
  const [cell, setCell] = useState(null);

  const origin = matrix[originPick] ? originPick : topology?.local_srvid || nodes[0]?.srvid || '';
  const byId = useMemo(() => Object.fromEntries(nodes.map((n) => [n.srvid, n])), [nodes]);
  const nameOf = (srvid) => byId[srvid]?.name ?? srvid;

  const setMode = (next) => {
    setModeState(next);
    store('topology-mode', next);
    setSelection(null);
    setCell(null);
  };

  const graph = useMemo(() => {
    if (!topology || mode === 'matrix') return { nodes: [], edges: [] };
    return mode === 'paths' ? buildPaths(topology, origin, showAlt) : buildMesh(topology, tunnels);
  }, [topology, tunnels, mode, origin, showAlt]);

  const pickedNode = selection?.type === 'node' ? byId[selection.id] : null;
  const pickedEdge = selection?.type === 'edge' ? graph.edges.find((e) => e.id === selection.id) : null;
  const pickedPath = pickedNode && mode === 'paths' ? matrix[origin]?.[pickedNode.srvid] : null;
  const cellPath = cell ? matrix[cell.from]?.[cell.to] : null;

  return (
    <>
      <div className="stage-head rail-stage-head">
        <Segmented
          label="Visão"
          value={mode}
          onChange={setMode}
          items={[
            { key: 'paths', label: 'Caminhos', icon: <Route /> },
            { key: 'mesh', label: 'Malha', icon: <Share2 /> },
            { key: 'matrix', label: 'Matriz', icon: <Grid3x3 /> },
          ]}
        />
        {mode === 'paths' && (
          <>
            <select
              className="field field-auto"
              value={origin}
              aria-label="Origem"
              onChange={(e) => {
                setOrigin(e.target.value);
                setSelection(null);
              }}
            >
              {nodes.map((n) => (
                <option key={n.srvid} value={n.srvid}>
                  {n.srvid} · {n.name}
                </option>
              ))}
            </select>
            <Check label="Alternativos" checked={showAlt} onChange={setShowAlt} />
          </>
        )}
        <span className="grow" />
        {topology && (
          <Badge tone="outline" mono title="Fonte dos custos">
            {topology.source}
          </Badge>
        )}
      </div>

      <div className="rail-stage">
      {mode === 'matrix' ? (
        <div className="stage-body">
          <div className="rail-matrix-wrap">
            <table className="rail-matrix">
              <thead>
                <tr>
                  <th />
                  {nodes.map((dst) => (
                    <th key={dst.srvid}>
                      {dst.name}
                      <small>{dst.srvid}</small>
                    </th>
                  ))}
                </tr>
              </thead>
              <tbody>
                {nodes.map((src) => (
                  <tr key={src.srvid}>
                    <th>
                      {src.name}
                      <small>{src.srvid}</small>
                    </th>
                    {nodes.map((dst) => {
                      const sp = matrix[src.srvid]?.[dst.srvid];
                      if (src.srvid === dst.srvid) return <td key={dst.srvid} className="self" />;
                      const on = cell?.from === src.srvid && cell?.to === dst.srvid;
                      return (
                        <td key={dst.srvid} className={on ? 'on' : undefined}>
                          <button type="button" onClick={() => setCell({ from: src.srvid, to: dst.srvid })}>
                            {sp?.reachable ? (
                              <>
                                <b>{sp.total_cost}</b>
                                <small>
                                  {sp.est_latency_ms.toFixed(1)} ms · {sp.hop_count}
                                </small>
                              </>
                            ) : (
                              <b className="lost">∞</b>
                            )}
                          </button>
                        </td>
                      );
                    })}
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </div>
      ) : (
        <TopologyCanvas
          graph={graph}
          mode={mode}
          layoutKey={mode === 'paths' ? `paths:${origin}` : 'mesh'}
          selection={selection}
          onSelect={setSelection}
          legend={LEGEND[mode]}
        />
      )}

      {pickedNode && (
        <Drawer stage title={pickedNode.name} icon={<Server className="rail-dh-ic" />} onClose={() => setSelection(null)}>
          <div className="rail-badges">
            <Status tone={nodeState(pickedNode).tone}>{nodeState(pickedNode).label}</Status>
            <RoleBadge role={pickedNode.role} />
            <Badge mono>{pickedNode.srvid}</Badge>
          </div>
          <DrawerSection>
            <KeyValue
              rows={[
                ['lo4', pickedNode.lo4, true],
                ['lo6', pickedNode.lo6, true],
                ['Enlaces ativos', String(pickedNode.active_tunnels), true],
                ['Latência média', pickedNode.active_tunnels ? fmtMs(pickedNode.avg_latency_ms) : '', true],
              ]}
            />
          </DrawerSection>
          {pickedPath && pickedNode.srvid !== origin && (
            <DrawerSection title={`Desde ${nameOf(origin)}`}>
              <RouteSummary path={pickedPath} />
              <RouteSteps path={pickedPath} nameOf={nameOf} />
            </DrawerSection>
          )}
          <DrawerSection>
            <div className="rail-actions">
              {mode === 'paths' && pickedNode.srvid !== origin && (
                <Button
                  size="sm"
                  variant="ghost"
                  onClick={() => {
                    setOrigin(pickedNode.srvid);
                    setSelection(null);
                  }}
                >
                  <Crosshair /> Usar como origem
                </Button>
              )}
              <Button size="sm" variant="ghost" onClick={() => onOpen('servers', pickedNode.srvid)}>
                <Server /> Abrir servidor
              </Button>
            </div>
          </DrawerSection>
        </Drawer>
      )}

      {pickedEdge && <EdgeDrawer edge={pickedEdge} nameOf={nameOf} onClose={() => setSelection(null)} onOpen={onOpen} />}

      {cellPath && (
        <Drawer stage title={`${nameOf(cell.from)} → ${nameOf(cell.to)}`} icon={<Route className="rail-dh-ic" />} onClose={() => setCell(null)}>
          <DrawerSection>
            <RouteSummary path={cellPath} />
            <RouteSteps path={cellPath} nameOf={nameOf} />
          </DrawerSection>
        </Drawer>
      )}
      </div>
    </>
  );
}

function EdgeDrawer({ edge, nameOf, onClose, onOpen }) {
  const { data } = edge;
  const tv = data.view;
  const dir = (e) => (e ? `${e.cost} · ${fmtMs(e.est_latency_ms)}` : '');
  const [a, b] = [edge.source, edge.target];
  return (
    <Drawer stage title={data.tunnel} icon={<Cable className="rail-dh-ic" />} onClose={onClose}>
      <p className="rail-route">
        <span>
          {nameOf(a)}
          <small>{a}</small>
        </span>
        <ArrowRight />
        <span>
          {nameOf(b)}
          <small>{b}</small>
        </span>
      </p>
      <DrawerSection>
        {tv ? (
          <KeyValue
            rows={[
              ['Tipo', tv.tunnel.type, true],
              ['Status', tv.tunnel.status, true],
              ['Custo', tv.cost_ab ? `${tv.cost_ab} → · ← ${tv.cost_ba}` : '', true],
              ['Latência', tv.tx_ab_ms ? `${fmtMs(tv.tx_ab_ms)} → · ← ${fmtMs(tv.tx_ba_ms)}` : '', true],
              ['RTT mínimo', tv.rtt_min_ms ? fmtMs(tv.rtt_min_ms) : '', true],
              ['MTU', String(tv.tunnel.mtu), true],
              ['Falhas', tv.fails_a || tv.fails_b ? `${tv.fails_a} / ${tv.fails_b}` : '', true],
            ]}
          />
        ) : (
          <KeyValue
            rows={[
              ['Tipo', data.forward?.tunnel_type, true],
              ['Ida', dir(data.forward), true],
              ['Volta', dir(data.back), true],
              ['RTT mínimo', data.forward?.rtt_min_ms ? fmtMs(data.forward.rtt_min_ms) : '', true],
              ['MTU', data.forward?.mtu ? String(data.forward.mtu) : '', true],
              ['Fonte', data.forward?.source, true],
            ]}
          />
        )}
      </DrawerSection>
      <DrawerSection>
        <div className="rail-actions">
          <Button size="sm" variant="ghost" onClick={() => onOpen('tunnels', data.tunnel)}>
            <Cable /> Abrir túnel
          </Button>
        </div>
      </DrawerSection>
    </Drawer>
  );
}
