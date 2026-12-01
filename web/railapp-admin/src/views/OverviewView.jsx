import { Activity, Cable, History, Network, Server } from 'lucide-react';
import { Badge, EmptyRow, Panel, Status } from '../components/ui';
import { fmtMs, fmtTime, fmtUptime, serverState } from '../lib/format';
import { OpBadge, RoleBadge, Services } from './shared';

export function OverviewView({ overview, events, onOpen }) {
  const servers = overview?.servers || [];
  const recent = (events.length > 0 ? events : overview?.recent_events || []).slice(0, 12);
  const tiles = [
    ['servers', `${overview?.servers_online ?? '—'}/${overview?.servers_total ?? '—'}`, 'servidores online', <Server key="i" />],
    ['tunnels', `${overview?.tunnels_active ?? '—'}/${overview?.tunnels_total ?? '—'}`, 'túneis ativos', <Cable key="i" />],
    ['vlinks', overview?.vlinks_total ?? '—', 'vlinks', <Network key="i" />],
    ['topology', overview?.avg_latency_ms ? fmtMs(overview.avg_latency_ms) : '—', 'latência média', <Activity key="i" />],
    ['events', overview?.workspace?.log_count ?? '—', 'eventos', <History key="i" />],
  ];

  return (
    <div className="page wide">
      <div className="stat-tiles">
        {tiles.map(([view, value, label, icon]) => (
          <a key={view} href={`#/${view}`} className="stat-tile">
            <div className="v">{value}</div>
            <div className="k">
              {icon} {label}
            </div>
          </a>
        ))}
      </div>

      <div className="grid items-start gap-4 xl:grid-cols-[minmax(0,3fr)_minmax(0,2fr)]">
        <Panel title="Servidores" icon={<Server />}>
          <div className="table-wrap">
            <table className="data">
              <thead>
                <tr>
                  <th>Servidor</th>
                  <th>Estado</th>
                  <th>Papel</th>
                  <th>Serviços</th>
                  <th className="num">Load</th>
                  <th className="num">Uptime</th>
                </tr>
              </thead>
              <tbody>
                {servers.length === 0 && <EmptyRow colSpan={6}>Nenhum servidor</EmptyRow>}
                {servers.map((sv) => {
                  const st = serverState(sv);
                  return (
                    <tr key={sv.server.srvid} className="clickable" onClick={() => onOpen('servers', sv.server.srvid)}>
                      <td>
                        <button type="button" className="row-title">
                          {sv.server.name}
                        </button>
                        <span className="row-sub">
                          {sv.server.srvid} · {sv.server.lo4}
                        </span>
                      </td>
                      <td>
                        <Status tone={st.tone}>{st.label}</Status>
                      </td>
                      <td>
                        <RoleBadge role={sv.server.role} />
                      </td>
                      <td>
                        <Services services={sv.telemetry?.services} />
                      </td>
                      <td className="num mono">{sv.online ? sv.telemetry.host.load1.toFixed(2) : '—'}</td>
                      <td className="num mono">{sv.online ? fmtUptime(sv.telemetry.host.uptime_sec) : '—'}</td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
          </div>
        </Panel>

        <Panel
          title="Eventos"
          icon={<History />}
          actions={
            <a href="#/events" className="link-action">
              Ver todos
            </a>
          }
        >
          <ul className="rail-feed">
            {recent.length === 0 && <li className="list-empty">Nenhum evento</li>}
            {recent.map((ev) => (
              <li key={ev.version}>
                <OpBadge status={ev.status} />
                <span className="key">{ev.key}</span>
                <time>{fmtTime(ev.timestamp)}</time>
              </li>
            ))}
          </ul>
        </Panel>
      </div>

      {overview?.hash?.hash && (
        <p className="rail-foot">
          <Badge tone="outline" mono title="Hash de sincronia do workspace">
            {overview.workspace?.workspace} · {overview.hash.hash.slice(0, 12)}
          </Badge>
          <Badge tone="outline" mono>
            {overview.workspace?.keys_active} chaves
          </Badge>
          <Badge tone="outline" mono>
            {overview.active_streams} streams
          </Badge>
        </p>
      )}
    </div>
  );
}
