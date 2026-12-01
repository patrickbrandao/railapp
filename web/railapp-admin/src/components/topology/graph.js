import { MarkerType } from '@xyflow/react';

/*
 * Adaptador API → nós/arestas do React Flow, nos dois modos do palco:
 *  - "paths": menores caminhos a partir da origem; a coluna de cada nó é o
 *    número de saltos (o fluxo anda da esquerda para a direita, como no n8n);
 *  - "mesh": a malha cadastrada, um nó por servidor e uma aresta por túnel,
 *    em roda (cores primeiro), com os enlaces em linha reta de caixa a caixa:
 *    é o arranjo que continua legível numa malha completa.
 */

export const COL = 300;
export const ROW = 190;
/** Lado da caixa do nó (o rótulo fica abaixo, fora da medida). */
export const BOX = 96;

const ROLE_ORDER = { core: 0, edge: 1, satellite: 2 };
const arrow = (color) => ({ type: MarkerType.ArrowClosed, color, width: 16, height: 16 });

/** Empilha os nós de cada coluna, centralizados na vertical. */
function place(columns) {
  const pos = {};
  for (const [col, ids] of columns) {
    ids.sort();
    ids.forEach((id, row) => {
      pos[id] = { x: col * COL, y: (row - (ids.length - 1) / 2) * ROW };
    });
  }
  return pos;
}

function group(nodes, colOf) {
  const columns = new Map();
  for (const n of nodes) {
    const col = colOf(n);
    columns.set(col, [...(columns.get(col) ?? []), n.srvid]);
  }
  return columns;
}

export function buildPaths(topology, origin, showAlt) {
  const { nodes, edges, matrix } = topology;
  const paths = matrix[origin] ?? {};
  const far = Math.max(0, ...Object.values(paths).map((p) => (p.reachable ? p.hop_count : 0))) + 1;
  const pos = place(group(nodes, (n) => (n.srvid === origin ? 0 : paths[n.srvid]?.reachable ? paths[n.srvid].hop_count : far)));

  const flowNodes = nodes.map((n) => ({
    id: n.srvid,
    type: 'server',
    position: pos[n.srvid],
    data: { node: n, origin: n.srvid === origin, path: paths[n.srvid], mode: 'paths' },
  }));

  // A árvore de menores caminhos: cada salto de cada rota, uma vez só.
  const flowEdges = [];
  const used = new Set();
  for (const path of Object.values(paths)) {
    if (!path.reachable) continue;
    for (let i = 0; i < path.tunnels.length; i += 1) {
      const [from, to, name] = [path.hops[i], path.hops[i + 1], path.tunnels[i]];
      const id = `${name}:${from}->${to}`;
      if (used.has(id)) continue;
      used.add(id);
      used.add(name);
      const edge = edges.find((e) => e.id === id) ?? edges.find((e) => e.from_srvid === from && e.to_srvid === to && e.tunnel_name === name);
      const back = edges.find((e) => e.from_srvid === to && e.to_srvid === from && e.tunnel_name === name);
      flowEdges.push({
        id,
        source: from,
        target: to,
        type: 'link',
        markerEnd: arrow('var(--accent-soft)'),
        data: { kind: 'spt', label: String(path.step_costs[i]), tunnel: name, forward: edge, back },
      });
    }
  }

  if (showAlt) {
    const seen = new Set();
    for (const e of edges) {
      if (used.has(e.tunnel_name) || seen.has(e.tunnel_name)) continue;
      seen.add(e.tunnel_name);
      const back = edges.find((b) => b.tunnel_name === e.tunnel_name && b.from_srvid === e.to_srvid);
      // Da coluna mais próxima da origem para a mais distante.
      const flip = (pos[e.from_srvid]?.x ?? 0) > (pos[e.to_srvid]?.x ?? 0);
      const [forward, reverse] = flip && back ? [back, e] : [e, back];
      flowEdges.push({
        id: `alt:${e.tunnel_name}`,
        source: forward.from_srvid,
        target: forward.to_srvid,
        type: 'link',
        data: { kind: 'alt', label: String(forward.cost), tunnel: e.tunnel_name, forward, back: reverse },
      });
    }
  }
  return { nodes: flowNodes, edges: flowEdges };
}

export function buildMesh(topology, tunnels) {
  const { nodes } = topology;
  const ring = [...nodes].sort((a, b) => (ROLE_ORDER[a.role] ?? 3) - (ROLE_ORDER[b.role] ?? 3) || a.srvid.localeCompare(b.srvid));
  const radius = Math.max(230, ring.length * 46);
  const pos = {};
  ring.forEach((n, i) => {
    const angle = (2 * Math.PI * i) / Math.max(ring.length, 1) - Math.PI / 2;
    pos[n.srvid] = { x: Math.round(radius * 1.25 * Math.cos(angle)), y: Math.round(radius * Math.sin(angle)) };
  });
  const flowNodes = nodes.map((n) => ({ id: n.srvid, type: 'server', position: pos[n.srvid], data: { node: n, mode: 'mesh' } }));
  const ids = new Set(nodes.map((n) => n.srvid));
  const flowEdges = tunnels
    .filter((tv) => ids.has(tv.tunnel.a_srvid) && ids.has(tv.tunnel.b_srvid))
    .map((tv) => {
      const up = tv.cost_ab > 0 || tv.cost_ba > 0;
      const kind = tv.tunnel.status !== 'on' ? 'off' : up ? 'up' : 'down';
      return {
        id: `tun:${tv.tunnel.name}`,
        source: tv.tunnel.a_srvid,
        target: tv.tunnel.b_srvid,
        type: 'link',
        data: {
          kind,
          label: up ? `${tv.rtt_min_ms.toFixed(1)} ms` : kind === 'off' ? 'off' : 'sem resposta',
          tag: tv.tunnel.name.slice(0, 3),
          tunnel: tv.tunnel.name,
          view: tv,
          float: true,
        },
      };
    });
  return { nodes: flowNodes, edges: flowEdges };
}

/**
 * Os conectores de uma aresta pela posição atual das pontas: lado a lado sai
 * pela direita e entra pela esquerda; na mesma coluna, contorna pela direita
 * (`bulge`: a aresta desenha o arco, longe dos rótulos dos nós).
 */
export function handlesFor(a, b) {
  const dx = b.x - a.x;
  if (Math.abs(dx) < BOX * 1.5) return { sourceHandle: 'out', targetHandle: 'in-r', bulge: true };
  return dx > 0 ? { sourceHandle: 'out', targetHandle: 'in' } : { sourceHandle: 'out-l', targetHandle: 'in-r' };
}

/** Linha reta entre duas caixas, cortada na borda de cada uma (enlace "flutuante" da malha). */
export function floatingLine(a, b) {
  const half = BOX / 2;
  const [ax, ay, bx, by] = [a.x + half, a.y + half, b.x + half, b.y + half];
  const [dx, dy] = [bx - ax, by - ay];
  const reach = Math.max(Math.abs(dx), Math.abs(dy)) || 1;
  const k = (half + 5) / reach;
  return { sx: ax + dx * k, sy: ay + dy * k, tx: bx - dx * k, ty: by - dy * k };
}

/** O que fica aceso com a seleção atual (null = tudo). */
export function focusSet(selection, edges, mode) {
  if (!selection) return null;
  const ids = new Set();
  if (selection.type === 'edge') {
    const edge = edges.find((e) => e.id === selection.id);
    if (!edge) return null;
    return ids.add(edge.id).add(edge.source).add(edge.target);
  }
  ids.add(selection.id);
  if (mode === 'paths') {
    // A rota da origem até o nó: sobe pela árvore, aresta por aresta.
    let cur = selection.id;
    for (let guard = 0; guard < 64; guard += 1) {
      const edge = edges.find((e) => e.data.kind === 'spt' && e.target === cur);
      if (!edge) break;
      ids.add(edge.id).add(edge.source);
      cur = edge.source;
    }
    return ids;
  }
  for (const e of edges) if (e.source === selection.id || e.target === selection.id) ids.add(e.id).add(e.source).add(e.target);
  return ids;
}
