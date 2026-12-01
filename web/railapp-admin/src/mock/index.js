/*
 * Dados simulados do railapp-admin (`npm run dev:mock`): uma malha de 7 servidores
 * em memória, com os mesmos formatos JSON da API real (pkg/admin). As mutações
 * valem até recarregar a página; a topologia (custos e menores caminhos) é
 * recalculada a cada consulta, como no servidor.
 */

const now = () => new Date().toISOString();
const hex = (n, len) => n.toString(16).padStart(len, '0');
let seq = 0;

/** UUIDv7-like (ordenável no tempo): suficiente para chave e exibição. */
function uuid() {
  const ts = hex(Date.now(), 12);
  const rnd = () => hex(Math.floor(Math.random() * 0xffff), 4);
  seq = (seq + 1) & 0xfff;
  return `${ts.slice(0, 8)}-${ts.slice(8)}-7${hex(seq, 3)}-${hex(0x8000 | Math.floor(Math.random() * 0x3fff), 4)}-${rnd()}${rnd()}${rnd()}`;
}

const crid = (id) => hex(0x9e3779b1 * id, 8).slice(-8).repeat(4);
const lo4 = (id) => `169.254.${252 + Math.floor(id / 256)}.${id % 256}`;
const lo6 = (id) => `fd00:169:254:255::${id.toString(16)}`;

/** Posição de cada servidor simulado ("lat,lon"), nas cidades que os nomes sugerem. */
const GPS = {
  1: '-23.550520,-46.633308',
  2: '-22.906847,-43.172897',
  3: '25.761681,-80.191788',
  4: '-30.034647,-51.217658',
  5: '-8.047562,-34.876964',
  6: '50.110924,8.682127',
  7: '-23.185708,-46.897806',
};

function server(id, name, role, pub, extra = {}) {
  const srvid = String(id).padStart(3, '0');
  return {
    uuid: uuid(),
    crid: crid(id),
    id,
    srvid,
    status: 'on',
    role,
    name,
    hostname: `${name}.mesh.example.net`,
    address: pub ? `${pub},${name}.mesh.example.net` : '',
    description: '',
    asn: 0,
    lo4: lo4(id),
    lo6: lo6(id),
    gps: GPS[id] ?? '0.000000,0.000000',
    ...extra,
  };
}

const OSPF_DEFAULT = {
  status: 'on',
  ospfv2: true,
  ospfv3: true,
  bfd: true,
  overload: false,
  mss_clamp: true,
  probe_port: 48101,
  probe_interval: 15,
  probe_burst: 3,
  probe_window: 8,
  probe_best_k: 3,
  hysteresis_pct: 5,
  hysteresis_min: 4,
  hello_interval: 5,
  dead_interval: 20,
  bfd_tx_ms: 300,
  bfd_rx_ms: 300,
  bfd_mult: 3,
};

const state = {
  servers: [
    server(1, 'core-sao1', 'core', '198.51.100.11', { description: 'Fundador da malha', asn: 64512 }),
    server(2, 'core-rio1', 'core', '198.51.100.22', { asn: 64512 }),
    server(3, 'core-mia1', 'core', '203.0.113.33', { asn: 64513 }),
    server(4, 'edge-poa1', 'edge', '198.51.100.44'),
    server(5, 'edge-rec1', 'edge', '198.51.100.55'),
    server(6, 'edge-fra1', 'edge', '203.0.113.66'),
    server(7, 'sat-loja12', 'satellite', '', { description: 'Atrás de CGNAT' }),
  ],
  offline: new Set(['006']),
  ospf: {},
  vlinks: [],
  tunnels: [],
  events: [],
  commands: [],
  bootAt: Date.now(),
};
for (const s of state.servers) state.ospf[s.srvid] = { ...OSPF_DEFAULT };
state.ospf['005'].overload = true;

const byId = (srvid) => state.servers.find((s) => s.srvid === srvid);

function vlink(srvid, name, type, iface, local, endpoint, extra = {}) {
  const v6 = type.endsWith('6');
  const nat = type.startsWith('nat');
  state.vlinks.push({
    srvid,
    vlink: {
      name,
      uuid: uuid(),
      status: 'on',
      type,
      network: type.startsWith('lan') ? 'dc-sao' : 'public',
      direction: nat ? 'outbound' : 'both',
      trusted: type.startsWith('lan'),
      group: name.replace(/[46]$/, ''),
      provider: '',
      description: '',
      interface: iface,
      mtu: 1500,
      bw_up: 1000,
      bw_down: 1000,
      local,
      gateway: v6 ? 'fe80::1' : local.replace(/\.\d+\/\d+$/, '.1'),
      bind: local.split('/')[0],
      endpoint: nat ? '' : endpoint,
      protocols: v6 ? ['wireguard6', 'gre6', 'vxlan6'] : type.startsWith('lan') ? ['direct4', 'vxlan4'] : ['wireguard4', 'gre4', 'ipip4', 'vxlan4'],
      udp_sports: '',
      udp_dports: nat ? '' : '51820-51899',
      tcp_sports: '',
      tcp_dports: '',
      ...extra,
    },
  });
}

vlink('001', 'wan4', 'wan4', 'eth0', '198.51.100.11/24', '198.51.100.11', { provider: 'Carrier A' });
vlink('001', 'wan6', 'wan6', 'eth0', '2001:db8:11::2/64', '2001:db8:11::2', { provider: 'Carrier A' });
vlink('001', 'lan4', 'lan4', 'eth1', '10.128.1.1/24', '10.128.1.1');
vlink('002', 'wan4', 'wan4', 'eth0', '198.51.100.22/24', '198.51.100.22', { provider: 'Carrier A' });
vlink('002', 'wan6', 'wan6', 'eth0', '2001:db8:22::2/64', '2001:db8:22::2', { provider: 'Carrier A' });
vlink('003', 'wan4', 'dnat4', 'ens5', '172.31.4.20/20', '203.0.113.33', { provider: 'Cloud B' });
vlink('004', 'wan4', 'wan4', 'eth0', '198.51.100.44/24', '198.51.100.44', { provider: 'Carrier C' });
vlink('004', 'lan4', 'lan4', 'eth1', '10.128.1.4/24', '10.128.1.4');
vlink('005', 'wan4', 'wan4', 'eth0', '198.51.100.55/24', '198.51.100.55', { provider: 'Carrier C' });
vlink('006', 'wan4', 'dnat4', 'ens5', '172.31.9.7/20', '203.0.113.66', { provider: 'Cloud B' });
vlink('007', 'lte4', 'nat4', 'wwan0', '100.72.14.9/10', '', { provider: 'Operadora móvel', mtu: 1420, bw_up: 20, bw_down: 80 });
vlink('007', 'fibra4', 'nat4', 'eth0', '192.168.15.20/24', '', { provider: 'ISP local', bw_up: 300, bw_down: 600 });

const TYPE_OF = { wge: 'wireguard4', lan: 'direct4', gre: 'gre4', vxl: 'vxlan4' };
const MTU_OF = { wge: 1420, lan: 1500, gre: 1476, vxl: 1450 };

/** Túnel p2p: `lat` é a latência de ida (ms) usada para derivar custo e RTT. */
function tunnel(pfx, a, b, lat, extra = {}) {
  const id = state.tunnels.length + 1;
  const base = id * 4;
  const v4 = (n) => `169.254.${Math.floor((base + n) / 256)}.${(base + n) % 256}/30`;
  state.tunnels.push({
    lat,
    tunnel: {
      name: `${pfx}-${a}a-${b}a`,
      uuid: uuid(),
      tunnel_id: id,
      status: 'on',
      kind: 'p2p',
      type: TYPE_OF[pfx],
      a_srvid: a,
      b_srvid: b,
      mtu: MTU_OF[pfx],
      a_ipv4: v4(1),
      b_ipv4: v4(2),
      a_ipv6: `fd00:169:254::${hex(base + 1, 1)}/126`,
      b_ipv6: `fd00:169:254::${hex(base + 2, 1)}/126`,
      ospfv2: true,
      ospfv3: true,
      bgp: false,
      description: '',
      ...extra,
    },
  });
}

tunnel('wge', '001', '002', 6.2, { bgp: true });
tunnel('wge', '001', '003', 108.4);
tunnel('wge', '002', '003', 112.9);
tunnel('lan', '001', '004', 0.4);
tunnel('wge', '002', '004', 21.3);
tunnel('wge', '002', '005', 32.7);
tunnel('gre', '004', '005', 48.1);
tunnel('wge', '003', '006', 92.5);
tunnel('wge', '004', '007', 9.6);
tunnel('wge', '005', '007', 41.8);
tunnel('vxl', '001', '005', 38.0, { status: 'off', description: 'Em manutenção' });

/* ---------------------------------------------------------------- eventos -- */

const listeners = new Set();

function emit(key, type, value, status = 1) {
  const ev = {
    version: uuid(),
    key,
    status,
    type,
    from: `agent-${crid(1).slice(0, 12)}`,
    step: 0,
    sid: state.events.length + 1,
    space: 'railapp',
    timestamp: now(),
    value,
  };
  state.events.unshift(ev);
  if (state.events.length > 500) state.events.length = 500;
  for (const listener of listeners) listener(ev);
  return ev;
}

// Histórico inicial: o cadastro da malha, espalhado nos últimos minutos.
{
  const seed = [
    ...state.servers.map((s) => [`servers/${s.srvid}`, 'kvsync.server', s]),
    ...state.vlinks.map((v) => [`vlinks/${v.srvid}/${v.vlink.name}`, 'kvsync.vlink', v.vlink]),
    ...state.tunnels.map((t) => [`tunnels/${t.tunnel.name}`, 'kvsync.tunnel', t.tunnel]),
    ...state.servers.map((s) => [`ospf/${s.srvid}`, 'kvsync.ospf', state.ospf[s.srvid]]),
  ];
  seed.forEach(([key, type, value], i) => {
    const ev = emit(key, type, value);
    ev.timestamp = new Date(Date.now() - (seed.length - i) * 41_000).toISOString();
  });
}

/** Stream ao vivo: de tempos em tempos um nó republica o próprio estado OSPF. */
export function subscribe(listener) {
  listeners.add(listener);
  const timer = setInterval(() => {
    const up = state.servers.filter((s) => !state.offline.has(s.srvid));
    const s = up[Math.floor(Math.random() * up.length)];
    for (const t of state.tunnels) t.jitter = 1 + (Math.random() - 0.5) * 0.06;
    emit(`ospf-state/${s.srvid}`, 'kvsync.ospf-state', { srvid: s.srvid, router_id: s.lo4, updated_at: now(), clock_synced: true });
  }, 7000);
  return () => {
    listeners.delete(listener);
    clearInterval(timer);
  };
}

/* -------------------------------------------------------------- topologia -- */

const costOf = (ms) => Math.max(1, Math.min(65534, Math.floor((ms * 1000 * 256) / 1000)));
const isUp = (srvid) => !state.offline.has(srvid) && byId(srvid)?.status === 'on';
const tunnelUp = (t) => t.tunnel.status === 'on' && isUp(t.tunnel.a_srvid) && isUp(t.tunnel.b_srvid);

/** Latências de um túnel nos dois sentidos (assimetria fixa pequena + oscilação). */
function latency(t) {
  const j = t.jitter ?? 1;
  const ab = t.lat * j;
  const ba = t.lat * j * (1 + ((t.tunnel.tunnel_id * 7) % 9) / 100);
  return { ab, ba, rtt: ab + ba };
}

function directedEdges() {
  const edges = [];
  for (const t of state.tunnels) {
    if (!tunnelUp(t)) continue;
    const { ab, ba, rtt } = latency(t);
    const push = (from, to, ms, ip) => {
      const overload = state.ospf[from]?.overload;
      const cost = overload ? 65535 : costOf(ms);
      edges.push({
        id: `${t.tunnel.name}:${from}->${to}`,
        from_srvid: from,
        to_srvid: to,
        tunnel_name: t.tunnel.name,
        tunnel_type: t.tunnel.type,
        cost,
        est_latency_ms: round(ms),
        rtt_min_ms: round(rtt),
        tx_avg_ms: round(ms),
        rx_avg_ms: round(rtt - ms),
        mode: 'one-way',
        source: 'telemetry',
        local_ip: ip.split('/')[0],
        mtu: t.tunnel.mtu,
        failures: 0,
      });
    };
    push(t.tunnel.a_srvid, t.tunnel.b_srvid, ab, t.tunnel.a_ipv4);
    push(t.tunnel.b_srvid, t.tunnel.a_srvid, ba, t.tunnel.b_ipv4);
  }
  return edges;
}

const round = (n) => Math.round(n * 100) / 100;

function shortestPaths(nodes, edges) {
  const out = {};
  for (const e of edges) (out[e.from_srvid] ??= []).push(e);
  const matrix = {};
  for (const src of nodes) {
    const dist = { [src.srvid]: 0 };
    const prev = {};
    const done = new Set();
    for (;;) {
      let u = null;
      for (const id of Object.keys(dist)) if (!done.has(id) && (u === null || dist[id] < dist[u])) u = id;
      if (u === null) break;
      done.add(u);
      for (const e of out[u] ?? []) {
        const d = dist[u] + e.cost;
        if (dist[e.to_srvid] === undefined || d < dist[e.to_srvid]) {
          dist[e.to_srvid] = d;
          prev[e.to_srvid] = e;
        }
      }
    }
    matrix[src.srvid] = {};
    for (const dst of nodes) {
      const reachable = dist[dst.srvid] !== undefined;
      const hops = [];
      const tunnels = [];
      const steps = [];
      if (reachable) {
        let cur = dst.srvid;
        hops.unshift(cur);
        while (prev[cur]) {
          const e = prev[cur];
          tunnels.unshift(e.tunnel_name);
          steps.unshift(e.cost);
          cur = e.from_srvid;
          hops.unshift(cur);
        }
      }
      const total = reachable ? dist[dst.srvid] : 0;
      matrix[src.srvid][dst.srvid] = {
        from_srvid: src.srvid,
        to_srvid: dst.srvid,
        to_name: dst.name,
        reachable,
        direct: reachable && tunnels.length === 1,
        total_cost: total,
        est_latency_ms: round(total / 256),
        hop_count: tunnels.length,
        hops,
        tunnels,
        step_costs: steps,
      };
    }
  }
  return matrix;
}

function topology() {
  const edges = directedEdges();
  const nodes = state.servers.map((s) => {
    const mine = edges.filter((e) => e.from_srvid === s.srvid);
    return {
      srvid: s.srvid,
      name: s.name,
      hostname: s.hostname,
      role: s.role,
      status: s.status,
      lo4: s.lo4,
      lo6: s.lo6,
      online: isUp(s.srvid),
      overload: !!state.ospf[s.srvid]?.overload,
      clock_synced: isUp(s.srvid),
      active_tunnels: mine.length,
      avg_latency_ms: mine.length ? round(mine.reduce((sum, e) => sum + e.est_latency_ms, 0) / mine.length) : 0,
    };
  });
  return { collected_at: now(), source: 'telemetry', local_srvid: '001', nodes, edges, matrix: shortestPaths(nodes, edges) };
}

/* ------------------------------------------------------------------ visões -- */

function serverViews() {
  return state.servers.map((s) => {
    const online = isUp(s.srvid);
    const n = s.id;
    const services = online
      ? { 'railapp-kvsync': 'active', 'railapp-netd': 'active', 'railapp-ospf': 'active', frr: s.srvid === '005' ? 'failed' : 'active' }
      : {};
    return {
      server: s,
      online,
      ospf_config: state.ospf[s.srvid],
      vlinks_count: state.vlinks.filter((v) => v.srvid === s.srvid).length,
      tunnels_count: state.tunnels.filter((t) => t.tunnel.a_srvid === s.srvid || t.tunnel.b_srvid === s.srvid).length,
      telemetry: {
        srvid: s.srvid,
        reachable: online,
        endpoint: s.address ? `http://${s.address.split(',')[0]}:48100` : '',
        error: online ? '' : 'dial tcp: i/o timeout',
        collected_at: now(),
        services,
        ospf_state_available: online,
        ospf_state: { clock_synced: online && s.srvid !== '004', clock_esterror_us: 180 + n * 37, overload: !!state.ospf[s.srvid]?.overload },
        host: {
          os: 'linux',
          arch: 'amd64',
          num_cpu: s.role === 'core' ? 8 : s.role === 'edge' ? 4 : 2,
          uptime_sec: online ? Math.floor((Date.now() - state.bootAt) / 1000) + n * 86400 * 3 + n * 4321 : 0,
          load1: online ? 0.08 + n * 0.11 : 0,
          load5: online ? 0.1 + n * 0.09 : 0,
          load15: online ? 0.12 + n * 0.07 : 0,
          mem_total_mb: s.role === 'core' ? 16384 : s.role === 'edge' ? 8192 : 2048,
          mem_avail_mb: s.role === 'core' ? 11020 - n * 300 : s.role === 'edge' ? 5210 - n * 100 : 910,
        },
      },
    };
  });
}

function tunnelViews() {
  return state.tunnels.map((t) => {
    const up = tunnelUp(t);
    const { ab, ba, rtt } = latency(t);
    const { a_srvid: a, b_srvid: b } = t.tunnel;
    return {
      tunnel: t.tunnel,
      a_name: byId(a)?.name ?? '',
      b_name: byId(b)?.name ?? '',
      cost_ab: up ? (state.ospf[a].overload ? 65535 : costOf(ab)) : 0,
      cost_ba: up ? (state.ospf[b].overload ? 65535 : costOf(ba)) : 0,
      rtt_min_ms: up ? round(rtt) : 0,
      tx_ab_ms: up ? round(ab) : 0,
      tx_ba_ms: up ? round(ba) : 0,
      mode_a: up ? 'one-way' : '',
      mode_b: up ? 'one-way' : '',
      fails_a: t.tunnel.status === 'on' && !up ? 12 : 0,
      fails_b: t.tunnel.status === 'on' && !up ? 12 : 0,
    };
  });
}

function overview() {
  const servers = serverViews();
  const tunnels = tunnelViews();
  const active = tunnels.filter((t) => t.cost_ab > 0);
  return {
    collected_at: now(),
    local_server: state.servers[0],
    workspace: { workspace: 'railapp', keys_active: state.servers.length * 2 + state.vlinks.length + state.tunnels.length, log_count: state.events.length },
    hash: { hash: 'c41f7a9be2d0835566a1f0c9d37e48aa5b12e6f09d8c3b7a41e0f25c6d9a8b13' },
    active_streams: servers.filter((s) => s.online).length - 1,
    servers_total: servers.length,
    servers_online: servers.filter((s) => s.online).length,
    vlinks_total: state.vlinks.length,
    tunnels_total: tunnels.length,
    tunnels_active: active.length,
    avg_latency_ms: active.length ? round(active.reduce((sum, t) => sum + t.tx_ab_ms, 0) / active.length) : 0,
    recent_events: state.events.slice(0, 10),
    servers,
  };
}

/* ----------------------------------------------------------------- comandos -- */

const OUTPUT = {
  reconcile: () => 'reconcile: 0 alterações, manifestos em dia',
  'discover-vlinks': (srvid) => `discover-vlinks: ${state.vlinks.filter((v) => v.srvid === srvid).length} vlinks publicados`,
  'mesh-plan': () => 'mesh-plan: 0 túneis novos',
  'ospf-overload': (_s, p) => `ospf-overload: ${p.overload === 'on' ? 'max-metric ativo (65535)' : 'operação normal'}`,
  'service-restart': (_s, p) => `systemctl restart ${p.service}: ok`,
  'service-reload': (_s, p) => `systemctl reload ${p.service}: ok`,
};

function execCommand({ target, action, params = {} }) {
  const targets = target === 'all' ? state.servers.map((s) => s.srvid) : [target];
  const items = targets.map((srvid) => {
    const id = uuid();
    const command = { id, target_srvid: srvid, action, params, requested_by: 'railapp-admin', requested_at: now() };
    const record = { command, pending: false };
    if (!isUp(srvid)) {
      record.pending = true;
    } else {
      if (action === 'ospf-overload') {
        state.ospf[srvid] = { ...state.ospf[srvid], overload: params.overload === 'on' };
        emit(`ospf/${srvid}`, 'kvsync.ospf', state.ospf[srvid]);
      }
      record.result = {
        id,
        target_srvid: srvid,
        action,
        ok: true,
        output: (OUTPUT[action] ?? (() => 'ok'))(srvid, params),
        error: '',
        executed_at: now(),
        duration_ms: 40 + Math.floor(Math.random() * 380),
      };
    }
    emit(`commands/${srvid}/${id}`, 'kvsync.command', command);
    if (record.result) emit(`command_results/${srvid}/${id}`, 'kvsync.command-result', record.result);
    state.commands.unshift(record);
    return record;
  });
  return { items };
}

/** Auto-mesh: propõe WireGuard para cada par core↔core e core↔edge ainda sem túnel. */
function planMesh(apply) {
  const linked = new Set(state.tunnels.map((t) => `${t.tunnel.a_srvid}|${t.tunnel.b_srvid}`));
  const planned = [];
  for (const a of state.servers) {
    for (const b of state.servers) {
      if (a.id >= b.id || linked.has(`${a.srvid}|${b.srvid}`)) continue;
      if (a.role === 'core' && b.role !== 'satellite') planned.push([a.srvid, b.srvid]);
    }
  }
  if (apply) {
    for (const [a, b] of planned) {
      tunnel('wge', a, b, 20 + ((Number(a) * 13 + Number(b) * 29) % 90));
      const created = state.tunnels[state.tunnels.length - 1].tunnel;
      emit(`tunnels/${created.name}`, 'kvsync.tunnel', created);
    }
  }
  return { count: planned.length, applied: apply, items: planned.map(([a, b]) => ({ name: `wge-${a}a-${b}a`, type: 'wireguard4' })) };
}

/* ------------------------------------------------------------------ rotas -- */

const delay = (ms) => new Promise((resolve) => setTimeout(resolve, ms));
const fail = (message) => {
  throw new Error(message);
};

export async function handle(path, options = {}) {
  await delay(90 + Math.random() * 120);
  const method = options.method || 'GET';
  const body = options.body ? JSON.parse(options.body) : {};
  const url = new URL(path, 'http://mock');
  const parts = url.pathname.replace('/api/v1/', '').split('/').map(decodeURIComponent);

  switch (parts[0]) {
    case 'overview':
      return overview();
    case 'topology':
      return topology();
    case 'servers': {
      const s = byId(parts[1]) ?? fail('server_not_found');
      if (parts[2] === 'ospf') {
        state.ospf[s.srvid] = { ...state.ospf[s.srvid], ...body };
        emit(`ospf/${s.srvid}`, 'kvsync.ospf', state.ospf[s.srvid]);
        return { config: state.ospf[s.srvid] };
      }
      if (!/^[a-z0-9][a-z0-9-]*$/.test(body.name ?? '')) fail('name inválido: use um slug (a-z, 0-9, hífen)');
      Object.assign(s, { name: body.name, status: body.status, role: body.role, asn: body.asn, address: body.address, description: body.description });
      emit(`servers/${s.srvid}`, 'kvsync.server', s);
      return { server: s };
    }
    case 'vlinks': {
      if (parts.length === 1) {
        return {
          items: state.vlinks.map((v) => ({ srvid: v.srvid, server_name: byId(v.srvid)?.name ?? '', key: `vlinks/${v.srvid}/${v.vlink.name}`, vlink: v.vlink })),
        };
      }
      const index = state.vlinks.findIndex((v) => v.srvid === parts[1] && v.vlink.name === parts[2]);
      if (index < 0) fail('vlink_not_found');
      const key = `vlinks/${parts[1]}/${parts[2]}`;
      if (method === 'DELETE') {
        const [removed] = state.vlinks.splice(index, 1);
        emit(key, 'kvsync.vlink', removed.vlink, 0);
        return { deleted: true };
      }
      state.vlinks[index].vlink = { ...state.vlinks[index].vlink, ...body, name: parts[2] };
      emit(key, 'kvsync.vlink', state.vlinks[index].vlink);
      return { vlink: state.vlinks[index].vlink };
    }
    case 'tunnels': {
      if (parts.length === 1) return { items: tunnelViews() };
      if (parts[1] === 'plan') return planMesh(url.searchParams.get('apply') === '1');
      const index = state.tunnels.findIndex((t) => t.tunnel.name === parts[1]);
      if (index < 0) fail('tunnel_not_found');
      if (method === 'DELETE') {
        const [removed] = state.tunnels.splice(index, 1);
        emit(`tunnels/${parts[1]}`, 'kvsync.tunnel', removed.tunnel, 0);
        return { deleted: true };
      }
      Object.assign(state.tunnels[index].tunnel, body);
      emit(`tunnels/${parts[1]}`, 'kvsync.tunnel', state.tunnels[index].tunnel);
      return { tunnel: state.tunnels[index].tunnel };
    }
    case 'events':
      return { items: state.events.slice(0, Number(url.searchParams.get('limit')) || 250) };
    case 'commands':
      if (method === 'POST') {
        await delay(500);
        return execCommand(body);
      }
      return { items: state.commands.slice(0, Number(url.searchParams.get('limit')) || 100) };
    default:
      return fail(`rota não simulada: ${url.pathname}`);
  }
}
