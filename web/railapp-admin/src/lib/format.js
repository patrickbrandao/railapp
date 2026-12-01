const date = (iso) => {
  if (!iso) return null;
  const d = new Date(iso);
  return Number.isNaN(d.getTime()) ? null : d;
};

export const fmtTime = (iso) => date(iso)?.toLocaleTimeString('pt-BR', { hour12: false }) ?? '—';
export const fmtDateTime = (iso) => date(iso)?.toLocaleString('pt-BR', { hour12: false }) ?? '—';

export function fmtUptime(sec) {
  if (!sec || sec <= 0) return '—';
  const d = Math.floor(sec / 86400);
  const h = Math.floor((sec % 86400) / 3600);
  const m = Math.floor((sec % 3600) / 60);
  if (d > 0) return `${d}d ${h}h`;
  if (h > 0) return `${h}h ${m}m`;
  return `${m}m`;
}

export const fmtMs = (ms, digits = 2) => (ms || ms === 0 ? `${Number(ms).toFixed(digits)} ms` : '—');

export function prettyJSON(raw) {
  if (raw == null) return '{}';
  try {
    return JSON.stringify(typeof raw === 'string' ? JSON.parse(raw) : raw, null, 2);
  } catch {
    return String(raw);
  }
}

/** Estado de um servidor numa palavra: tom do indicador e rótulo. */
export function serverState(sv) {
  if (!sv.online) return { tone: 'danger', label: 'Offline' };
  if (sv.ospf_config?.overload) return { tone: 'warn', label: 'Overload' };
  return { tone: 'ok', label: 'Online' };
}

export const ROLE_TONE = { core: 'accent', edge: 'info', satellite: 'warn' };
