import { Handle, Position } from '@xyflow/react';
import { Check, Router, SatelliteDish, Server, TriangleAlert, X, Zap } from 'lucide-react';
import { memo } from 'react';
import { cx } from '../ui';

/*
 * O nó do servidor, ao estilo do n8n: uma caixa quadrada com o ícone no
 * centro, o estado no canto (✓ online, ! overload, × offline), os conectores
 * nas bordas e o nome embaixo. A origem dos caminhos tem a borda esquerda
 * arredondada e o raio, como um nó de gatilho.
 */

const ICON = { core: Server, edge: Router, satellite: SatelliteDish };

const Handles = ({ hidden }) => (
  <>
    <Handle type="target" position={Position.Left} id="in" isConnectable={false} className={hidden ? 'ghost' : undefined} />
    <Handle type="source" position={Position.Right} id="out" isConnectable={false} className={hidden ? 'ghost' : undefined} />
    <Handle type="source" position={Position.Left} id="out-l" isConnectable={false} className="ghost" />
    <Handle type="target" position={Position.Right} id="in-r" isConnectable={false} className="ghost" />
  </>
);

function detail({ node, origin, path, mode }) {
  if (mode === 'mesh') return node.active_tunnels > 0 ? `${node.active_tunnels} enlaces · ${node.avg_latency_ms.toFixed(1)} ms` : node.lo4;
  if (origin) return 'origem';
  if (!path?.reachable) return 'inalcançável';
  return `${path.total_cost} · ${path.est_latency_ms.toFixed(1)} ms`;
}

function ServerNode({ data, selected }) {
  const { node, origin, path, mode, dim } = data;
  const Icon = ICON[node.role] ?? Server;
  const state = !node.online ? 'off' : node.overload ? 'warn' : 'ok';
  const lost = mode === 'paths' && !origin && !path?.reachable;
  return (
    <div className={cx('n8n-node', `role-${node.role}`, `is-${state}`, origin && 'origin', selected && 'selected', (dim || lost) && 'dim')}>
      <div className="box">
        <Handles hidden={mode === 'mesh'} />
        {origin && (
          <span className="trig" aria-hidden>
            <Zap />
          </span>
        )}
        <Icon className="ic" />
        <span className="st" title={state === 'ok' ? 'Online' : state === 'warn' ? 'Overload' : 'Offline'}>
          {state === 'ok' ? <Check /> : state === 'warn' ? <TriangleAlert /> : <X />}
        </span>
      </div>
      <div className="cap">
        <span className="nm">{node.name}</span>
        <span className="sl">{detail(data)}</span>
      </div>
    </div>
  );
}

export const nodeTypes = { server: memo(ServerNode) };
