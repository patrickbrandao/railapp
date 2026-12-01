/*
 * Saúde de um servidor em cinco níveis, do melhor ao pior. É a cor da bolinha
 * no mapa: verde, azul, laranja, vermelho e preto.
 */
export const HEALTH = {
  great: { label: 'Ótimo', tone: 'ok' },
  fair: { label: 'Razoável', tone: 'accent' },
  alarm: { label: 'Alarmante', tone: 'warn' },
  bad: { label: 'Ruim', tone: 'danger' },
  offline: { label: 'Offline', tone: 'outline' },
};
export const HEALTH_ORDER = ['great', 'fair', 'alarm', 'bad', 'offline'];

const rank = (level) => HEALTH_ORDER.indexOf(level);
const worstHealth = (levels) => levels.reduce((worst, level) => (rank(level) > rank(worst) ? level : worst), 'great');

/** Faixas de um indicador: devolve o nível da primeira faixa atingida. */
function grade(value, bad, alarm, fair) {
  if (value >= bad) return 'bad';
  if (value >= alarm) return 'alarm';
  return value >= fair ? 'fair' : null;
}

/**
 * Nível e motivos de um servidor (ServerView), cruzando a telemetria dele com os
 * túneis (TunnelView) em que é ponta. `onlineById` distingue o enlace que caiu
 * porque o vizinho saiu do ar (perda de redundância) do que caiu com o vizinho de pé.
 */
export function serverHealth(sv, tunnels = [], onlineById = {}) {
  if (!sv.online) return { level: 'offline', reasons: [] };
  const id = sv.server.srvid;
  const tm = sv.telemetry || {};
  const reasons = [];
  const add = (level, text) => level && reasons.push({ level, text });

  const stopped = Object.entries(tm.services || {})
    .filter(([, st]) => st !== 'active')
    .map(([name]) => name.replace('railapp-', ''));
  if (stopped.length) add('bad', `${stopped.join(', ')} parado`);

  const mine = tunnels.filter((t) => t.tunnel.status === 'on' && (t.tunnel.a_srvid === id || t.tunnel.b_srvid === id));
  const isUp = (t) => t.cost_ab > 0 || t.cost_ba > 0;
  const down = mine.filter((t) => !isUp(t));
  if (mine.length && down.length === mine.length) {
    add('bad', 'sem enlaces ativos');
  } else {
    const peer = (t) => (t.tunnel.a_srvid === id ? t.tunnel.b_srvid : t.tunnel.a_srvid);
    const own = down.filter((t) => onlineById[peer(t)] !== false).length;
    if (own) add('alarm', `${own} ${own > 1 ? 'enlaces' : 'enlace'} sem resposta`);
    if (down.length - own) add('fair', `${down.length - own} ${down.length - own > 1 ? 'vizinhos' : 'vizinho'} offline`);
  }
  const flaky = mine.filter((t) => isUp(t) && (t.tunnel.a_srvid === id ? t.fails_a : t.fails_b) > 0).length;
  if (flaky) add('fair', `${flaky} ${flaky > 1 ? 'enlaces' : 'enlace'} com falhas de sonda`);

  if (sv.ospf_config?.overload) add('alarm', 'overload');
  if (tm.ospf_state_available && !tm.ospf_state?.clock_synced) add('alarm', 'relógio fora de sincronia');

  const host = tm.host;
  if (host?.num_cpu > 0) add(grade(host.load1 / host.num_cpu, 2, 1, 0.7), `load ${host.load1.toFixed(2)} / ${host.num_cpu} cpu`);
  if (host?.mem_total_mb > 0) {
    const free = host.mem_avail_mb / host.mem_total_mb;
    add(grade(1 - free, 0.95, 0.9, 0.8), `memória livre ${Math.round(free * 100)}%`);
  }

  reasons.sort((a, b) => rank(b.level) - rank(a.level));
  return { level: worstHealth(reasons.map((r) => r.level)), reasons, tunnels: mine.length, tunnelsUp: mine.length - down.length };
}

/** "lat,lon" em graus decimais → [lon, lat] (ordem do d3-geo), ou null se inválido. */
export function parseGps(gps) {
  const parts = String(gps || '').split(',');
  if (parts.length !== 2 || parts.some((p) => p.trim() === '')) return null;
  const [lat, lon] = parts.map(Number);
  if (!Number.isFinite(lat) || !Number.isFinite(lon) || Math.abs(lat) > 90 || Math.abs(lon) > 180) return null;
  return [lon, lat];
}
