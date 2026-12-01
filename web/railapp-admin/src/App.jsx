import { Cable, History, LayoutGrid, MapPin, Moon, Network, RefreshCw, Server, Terminal, Wand2, Workflow } from 'lucide-react';
import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { CommandPalette } from './components/shell/CommandPalette';
import { Layout } from './components/shell/Layout';
import { useToast } from './components/Toast';
import { api, connectEventStream } from './lib/api';
import { useRoute } from './lib/route';
import { toggleTheme } from './lib/theme';
import { CommandsView } from './views/CommandsView';
import { EventsView } from './views/EventsView';
import { MapView } from './views/MapView';
import { OverviewView } from './views/OverviewView';
import { ServersView } from './views/ServersView';
import { TopologyView } from './views/TopologyView';
import { TunnelsView } from './views/TunnelsView';
import { VLinksView } from './views/VLinksView';

const VIEWS = ['overview', 'map', 'topology', 'servers', 'vlinks', 'tunnels', 'events', 'commands'];

export default function App() {
  const toast = useToast();
  const [route, go] = useRoute();
  const view = VIEWS.includes(route) ? route : 'overview';
  const [palette, setPalette] = useState(false);
  /** Registro a abrir na tela de destino (vindo da paleta, de um alerta ou de outra tela). */
  const [focus, setFocus] = useState(null);

  const [overview, setOverview] = useState(null);
  const [vlinks, setVLinks] = useState([]);
  const [tunnels, setTunnels] = useState([]);
  const [topology, setTopology] = useState(null);
  const [events, setEvents] = useState([]);
  const [commands, setCommands] = useState([]);
  const [stream, setStream] = useState('connecting');
  const [paused, setPaused] = useState(false);
  const [refreshing, setRefreshing] = useState(false);
  const pausedRef = useRef(false);
  pausedRef.current = paused;
  const failed = useRef(false);

  const refresh = useCallback(async () => {
    setRefreshing(true);
    try {
      const [ov, vl, tun, topo, ev, cmd] = await Promise.all([
        api.overview(),
        api.vlinks(),
        api.tunnels(),
        api.topology(),
        api.events({ limit: 250, desc: 1 }),
        api.commands(100),
      ]);
      setOverview(ov);
      setVLinks(vl?.items || []);
      setTunnels(tun?.items || []);
      setTopology(topo);
      if (!pausedRef.current) setEvents(ev?.items || []);
      setCommands(cmd?.items || []);
      failed.current = false;
    } catch (err) {
      // Avisa uma vez por queda, não a cada tentativa do intervalo.
      if (!failed.current) toast.error(`API indisponível: ${err.message}`);
      failed.current = true;
    } finally {
      setRefreshing(false);
    }
  }, [toast]);

  useEffect(() => {
    void refresh();
    const timer = window.setInterval(() => {
      if (document.visibilityState === 'visible') void refresh();
    }, 15000);
    return () => window.clearInterval(timer);
  }, [refresh]);

  useEffect(
    () =>
      connectEventStream((ev) => {
        if (pausedRef.current) return;
        setEvents((prev) => (prev.some((p) => p.version === ev.version) ? prev : [ev, ...prev].slice(0, 500)));
      }, setStream),
    [],
  );

  const servers = overview?.servers || [];

  const open = useCallback(
    (target, id) => {
      setFocus(id ? { view: target, id, at: Date.now() } : null);
      go(target);
    },
    [go],
  );

  const sections = useMemo(
    () => [
      [
        { id: 'overview', label: 'Visão geral', icon: <LayoutGrid />, shortcut: 'v' },
        { id: 'map', label: 'Mapa', icon: <MapPin />, shortcut: 'm' },
        { id: 'topology', label: 'Topologia', icon: <Workflow />, shortcut: 'o' },
      ],
      [
        { id: 'servers', label: 'Servidores', icon: <Server />, count: servers.length, shortcut: 's' },
        { id: 'vlinks', label: 'VLinks', icon: <Network />, count: vlinks.length, shortcut: 'l' },
        { id: 'tunnels', label: 'Túneis', icon: <Cable />, count: tunnels.length, shortcut: 't' },
      ],
      [
        { id: 'events', label: 'Eventos', icon: <History />, shortcut: 'e' },
        { id: 'commands', label: 'Comandos', icon: <Terminal />, shortcut: 'c' },
      ],
    ],
    [servers.length, vlinks.length, tunnels.length],
  );

  const alerts = useMemo(
    () => [
      ...servers
        .filter((s) => !s.online)
        .map((s) => ({
          id: `off-${s.server.srvid}`,
          tone: 'danger',
          title: `${s.server.name} offline`,
          text: s.telemetry?.error,
          view: 'servers',
        })),
      ...servers
        .filter((s) => s.online && s.ospf_config?.overload)
        .map((s) => ({ id: `ov-${s.server.srvid}`, tone: 'warn', title: `${s.server.name} em overload`, text: 'custo 65535', view: 'servers' })),
      ...servers
        .filter((s) => s.online && Object.values(s.telemetry?.services || {}).some((st) => st !== 'active'))
        .map((s) => ({
          id: `svc-${s.server.srvid}`,
          tone: 'warn',
          title: `${s.server.name}: serviço parado`,
          text: Object.entries(s.telemetry.services)
            .filter(([, st]) => st !== 'active')
            .map(([name]) => name)
            .join(', '),
          view: 'servers',
        })),
    ],
    [servers],
  );

  const groups = useMemo(
    () => [
      {
        heading: 'Ir para',
        items: sections.flat().map((item) => ({ id: `go-${item.id}`, label: item.label, icon: item.icon, shortcut: item.shortcut, run: () => open(item.id) })),
      },
      {
        heading: 'Servidores',
        items: servers.map((s) => ({
          id: `srv-${s.server.srvid}`,
          label: s.server.name,
          sub: `${s.server.srvid} · ${s.server.lo4}`,
          icon: <Server />,
          run: () => open('servers', s.server.srvid),
        })),
      },
      {
        heading: 'Túneis',
        items: tunnels.map((t) => ({
          id: `tun-${t.tunnel.name}`,
          label: t.tunnel.name,
          sub: `${t.a_name} ↔ ${t.b_name}`,
          icon: <Cable />,
          run: () => open('tunnels', t.tunnel.name),
        })),
      },
      {
        heading: 'VLinks',
        items: vlinks.map((v) => ({
          id: `vl-${v.key}`,
          label: `${v.server_name} / ${v.vlink.name}`,
          sub: v.vlink.type,
          icon: <Network />,
          run: () => open('vlinks', v.key),
        })),
      },
      {
        heading: 'Ações',
        items: [
          { id: 'refresh', label: 'Atualizar', icon: <RefreshCw />, run: refresh },
          {
            id: 'reconcile-all',
            label: 'Reconciliar todos',
            icon: <Wand2 />,
            run: async () => {
              try {
                const res = await api.execCommand('all', 'reconcile', {}, 6000);
                toast.success(`Reconciliar enviado a ${res?.items?.length ?? 0} servidores`);
                void refresh();
              } catch (err) {
                toast.error(err.message);
              }
            },
          },
          { id: 'theme', label: 'Alternar tema', icon: <Moon />, run: toggleTheme },
        ],
      },
    ],
    [sections, servers, tunnels, vlinks, open, refresh, toast],
  );

  const props = { onRefresh: refresh, onOpen: open, focus: focus?.view === view ? focus : null };

  return (
    <>
      <Layout
        sections={sections}
        active={view}
        onNavigate={open}
        local={overview?.local_server}
        alerts={alerts}
        stream={stream}
        stage={view === 'topology' || view === 'map'}
        onPalette={() => setPalette(true)}
        onRefresh={refresh}
        refreshing={refreshing}
      >
        {view === 'overview' && <OverviewView overview={overview} events={events} tunnels={tunnels} {...props} />}
        {view === 'map' && <MapView servers={servers} tunnels={tunnels} {...props} />}
        {view === 'topology' && <TopologyView topology={topology} tunnels={tunnels} {...props} />}
        {view === 'servers' && <ServersView servers={servers} {...props} />}
        {view === 'vlinks' && <VLinksView vlinks={vlinks} servers={servers} {...props} />}
        {view === 'tunnels' && <TunnelsView tunnels={tunnels} {...props} />}
        {view === 'events' && <EventsView events={events} stream={stream} paused={paused} onTogglePause={() => setPaused((p) => !p)} {...props} />}
        {view === 'commands' && <CommandsView servers={servers} commands={commands} {...props} />}
      </Layout>
      <CommandPalette open={palette} onClose={() => setPalette(false)} groups={groups} />
    </>
  );
}
