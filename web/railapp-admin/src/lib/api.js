/* Cliente da API do railapp-admin. No modo mock (`npm run dev:mock`) as chamadas
   são atendidas em memória por src/mock, sem nenhum daemon no ar. */
export const MOCK = import.meta.env.VITE_MOCK === '1';

let mockApi = null;
const mock = async () => (mockApi ??= await import('../mock/index.js'));

async function request(path, options = {}) {
  if (MOCK) return (await mock()).handle(path, options);
  const res = await fetch(path, {
    headers: { 'Content-Type': 'application/json', ...(options.headers || {}) },
    ...options,
  });
  const text = await res.text();
  let data = null;
  try {
    data = text ? JSON.parse(text) : null;
  } catch {
    data = { raw: text };
  }
  if (!res.ok) throw new Error(data?.error || data?.message || `HTTP ${res.status}`);
  return data;
}

const enc = encodeURIComponent;
const json = (method, body) => ({ method, body: JSON.stringify(body) });

export const api = {
  overview: () => request('/api/v1/overview'),
  updateServer: (srvid, body) => request(`/api/v1/servers/${enc(srvid)}`, json('PUT', body)),
  updateOSPF: (srvid, body) => request(`/api/v1/servers/${enc(srvid)}/ospf`, json('PUT', body)),

  vlinks: () => request('/api/v1/vlinks'),
  putVLink: (srvid, name, body) => request(`/api/v1/vlinks/${enc(srvid)}/${enc(name)}`, json('PUT', body)),
  deleteVLink: (srvid, name) => request(`/api/v1/vlinks/${enc(srvid)}/${enc(name)}`, { method: 'DELETE' }),

  tunnels: () => request('/api/v1/tunnels'),
  updateTunnel: (name, body) => request(`/api/v1/tunnels/${enc(name)}`, json('PUT', body)),
  deleteTunnel: (name) => request(`/api/v1/tunnels/${enc(name)}`, { method: 'DELETE' }),
  planMesh: (apply = false) => request(`/api/v1/tunnels/plan?apply=${apply ? '1' : '0'}`, { method: 'POST' }),

  topology: () => request('/api/v1/topology'),
  events: (params = {}) => {
    const q = new URLSearchParams();
    for (const [k, v] of Object.entries(params)) if (v !== '' && v != null) q.set(k, String(v));
    return request(`/api/v1/events?${q.toString()}`);
  },
  commands: (limit = 100) => request(`/api/v1/commands?limit=${limit}`),
  execCommand: (target, action, params = {}, waitMs = 6000) =>
    request('/api/v1/commands', json('POST', { target, action, params, wait_ms: waitMs })),
};

/** Stream de eventos do kvsync (WebSocket); reconecta sozinho. Devolve a função que encerra. */
export function connectEventStream(onEvent, onState) {
  if (MOCK) {
    let stop = () => {};
    let closed = false;
    onState?.('connecting');
    mock().then((m) => {
      if (closed) return;
      onState?.('live');
      stop = m.subscribe(onEvent);
    });
    return () => {
      closed = true;
      stop();
    };
  }

  const proto = window.location.protocol === 'https:' ? 'wss:' : 'ws:';
  const url = `${proto}//${window.location.host}/api/v1/events/stream`;
  let ws = null;
  let closed = false;
  let timer = null;

  const open = () => {
    if (closed) return;
    onState?.('connecting');
    ws = new WebSocket(url);
    ws.onopen = () => onState?.('live');
    ws.onmessage = (evt) => {
      try {
        onEvent?.(JSON.parse(evt.data));
      } catch {
        // quadro malformado: ignora
      }
    };
    ws.onclose = () => {
      onState?.('offline');
      if (!closed) timer = window.setTimeout(open, 2500);
    };
    ws.onerror = () => {
      try {
        ws.close();
      } catch {
        // já fechado
      }
    };
  };

  open();
  return () => {
    closed = true;
    if (timer) window.clearTimeout(timer);
    if (ws) ws.close();
  };
}
