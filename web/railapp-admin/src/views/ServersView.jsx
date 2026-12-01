import { Radar, RefreshCw, RotateCw, Save, ShieldAlert, ShieldCheck } from 'lucide-react';
import { useState } from 'react';
import { Badge, Button, Check, Drawer, DrawerSection, EmptyRow, Field, KeyValue, SearchBar, Segmented, Status, Tabs } from '../components/ui';
import { api } from '../lib/api';
import { fmtUptime, serverState } from '../lib/format';
import { RoleBadge, Services, useAction, useSelection } from './shared';

const RESTARTABLE = ['railapp-netd', 'railapp-ospf', 'frr'];

/** A gaveta do servidor. Montada com `key` = srvid: os formulários nascem do registro aberto. */
function ServerDrawer({ sv, onClose, onRefresh }) {
  const { server, telemetry } = sv;
  const [tab, setTab] = useState('summary');
  const [form, setForm] = useState({ ...server });
  const [ospf, setOspf] = useState({ ...sv.ospf_config });
  const [busy, run] = useAction(onRefresh);
  const st = serverState(sv);
  const set = (key) => (e) => setForm({ ...form, [key]: e.target.value });
  const setO = (key) => (e) => setOspf({ ...ospf, [key]: e.target.value });

  const command = (action, params, label) =>
    run(
      () => api.execCommand(server.srvid, action, params, 8000),
      (res) => {
        const result = res?.items?.[0]?.result;
        if (result && !result.ok) throw new Error(result.error || `${label} falhou`);
        return result ? `${label}: ${result.output || 'ok'}` : `${label} enviado`;
      },
    );

  return (
    <Drawer title={server.name} onClose={onClose}>
      <div className="rail-badges">
        <Status tone={st.tone}>{st.label}</Status>
        <RoleBadge role={server.role} />
        <Badge mono>{server.srvid}</Badge>
      </div>
      <Segmented
        label="Seção"
        value={tab}
        onChange={setTab}
        items={[
          { key: 'summary', label: 'Resumo' },
          { key: 'config', label: 'Cadastro' },
          { key: 'ospf', label: 'OSPF' },
        ]}
      />

      {tab === 'summary' && (
        <>
          <DrawerSection>
            <KeyValue
              rows={[
                ['Hostname', server.hostname, true],
                ['lo4', server.lo4, true],
                ['lo6', server.lo6, true],
                ['CRID', server.crid, true],
                ['GPS', server.gps, true],
                ['Address', server.address, true],
                ['ASN', server.asn > 0 ? String(server.asn) : '', true],
                ['Serviços', sv.online ? <Services key="s" services={telemetry?.services} /> : ''],
                ['Uptime', sv.online ? fmtUptime(telemetry.host.uptime_sec) : ''],
                ['Load', sv.online ? `${telemetry.host.load1.toFixed(2)} · ${telemetry.host.load5.toFixed(2)} · ${telemetry.host.load15.toFixed(2)}` : '', true],
                ['Memória livre', sv.online ? `${telemetry.host.mem_avail_mb} / ${telemetry.host.mem_total_mb} MB` : '', true],
                ['Relógio', telemetry?.ospf_state_available ? (telemetry.ospf_state.clock_synced ? `sincronizado · ${telemetry.ospf_state.clock_esterror_us} µs` : 'fora de sincronia') : ''],
                ['Erro', sv.online ? '' : telemetry?.error],
              ]}
            />
          </DrawerSection>
          <DrawerSection title="Ações">
            <div className="rail-actions">
              <Button size="sm" variant="ghost" disabled={busy} onClick={() => command('reconcile', {}, 'Reconciliar')}>
                <RefreshCw /> Reconciliar
              </Button>
              <Button size="sm" variant="ghost" disabled={busy} onClick={() => command('discover-vlinks', {}, 'Descobrir vlinks')}>
                <Radar /> Descobrir vlinks
              </Button>
              <Button
                size="sm"
                variant="ghost"
                disabled={busy}
                onClick={async () => {
                  const next = !sv.ospf_config?.overload;
                  await command('ospf-overload', { overload: next ? 'on' : 'off' }, 'Overload');
                  // O formulário da guia OSPF acompanha o que o comando acabou de mudar.
                  setOspf((current) => ({ ...current, overload: next }));
                }}
              >
                {sv.ospf_config?.overload ? <ShieldCheck /> : <ShieldAlert />} {sv.ospf_config?.overload ? 'Sair do overload' : 'Entrar em overload'}
              </Button>
            </div>
          </DrawerSection>
          <DrawerSection title="Reiniciar">
            <div className="rail-actions">
              {RESTARTABLE.map((service) => (
                <Button key={service} size="sm" variant="ghost" disabled={busy} onClick={() => command('service-restart', { service }, service)}>
                  <RotateCw /> {service.replace('railapp-', '')}
                </Button>
              ))}
            </div>
          </DrawerSection>
        </>
      )}

      {tab === 'config' && (
        <DrawerSection>
          <div className="form-grid cols-2">
            <Field label="Nome">
              <input className="field" value={form.name} onChange={set('name')} />
            </Field>
            <Field label="ASN">
              <input className="field field-mono" type="number" min="0" value={form.asn} onChange={set('asn')} />
            </Field>
            <Field label="Status">
              <select className="field" value={form.status} onChange={set('status')}>
                <option value="on">on</option>
                <option value="off">off</option>
              </select>
            </Field>
            <Field label="Papel">
              <select className="field" value={form.role} onChange={set('role')}>
                <option value="core">core</option>
                <option value="edge">edge</option>
                <option value="satellite">satellite</option>
              </select>
            </Field>
            <Field label="Address" className="span-all">
              <input className="field field-mono" value={form.address} onChange={set('address')} />
            </Field>
            <Field label="Descrição" className="span-all">
              <input className="field" value={form.description} onChange={set('description')} />
            </Field>
          </div>
          <div className="rail-submit">
            <Button
              disabled={busy}
              onClick={() => run(() => api.updateServer(server.srvid, { ...form, asn: Number(form.asn) || 0 }), `${form.name} salvo`)}
            >
              <Save /> Salvar
            </Button>
          </div>
        </DrawerSection>
      )}

      {tab === 'ospf' && (
        <DrawerSection>
          <div className="rail-checks">
            <Check label="OSPFv2" checked={ospf.ospfv2} onChange={(v) => setOspf({ ...ospf, ospfv2: v })} />
            <Check label="OSPFv3" checked={ospf.ospfv3} onChange={(v) => setOspf({ ...ospf, ospfv3: v })} />
            <Check label="BFD" checked={ospf.bfd} onChange={(v) => setOspf({ ...ospf, bfd: v })} />
            <Check label="MSS clamp" checked={ospf.mss_clamp} onChange={(v) => setOspf({ ...ospf, mss_clamp: v })} />
            <Check label="Overload" checked={ospf.overload} onChange={(v) => setOspf({ ...ospf, overload: v })} />
          </div>
          <div className="form-grid cols-3">
            <Field label="Sonda (s)">
              <input className="field field-mono" type="number" min="1" value={ospf.probe_interval} onChange={setO('probe_interval')} />
            </Field>
            <Field label="Hello (s)">
              <input className="field field-mono" type="number" min="1" value={ospf.hello_interval} onChange={setO('hello_interval')} />
            </Field>
            <Field label="Dead (s)">
              <input className="field field-mono" type="number" min="1" value={ospf.dead_interval} onChange={setO('dead_interval')} />
            </Field>
          </div>
          <div className="rail-submit">
            <Button
              disabled={busy}
              onClick={() =>
                run(
                  () =>
                    api.updateOSPF(server.srvid, {
                      ...ospf,
                      probe_interval: Number(ospf.probe_interval) || 15,
                      hello_interval: Number(ospf.hello_interval) || 5,
                      dead_interval: Number(ospf.dead_interval) || 20,
                    }),
                  `OSPF de ${server.name} aplicado`,
                )
              }
            >
              <Save /> Aplicar
            </Button>
          </div>
        </DrawerSection>
      )}
    </Drawer>
  );
}

export function ServersView({ servers = [], onRefresh, focus }) {
  const [tab, setTab] = useState('all');
  const [query, setQuery] = useState('');
  const [selected, setSelected] = useSelection(focus);
  const picked = servers.find((s) => s.server.srvid === selected);

  const term = query.trim().toLowerCase();
  const rows = servers.filter((sv) => {
    if (tab === 'online' && !sv.online) return false;
    if (tab === 'offline' && sv.online) return false;
    const s = sv.server;
    return !term || `${s.srvid} ${s.name} ${s.hostname} ${s.lo4} ${s.role}`.toLowerCase().includes(term);
  });

  return (
    <div className="page wide">
      <div className="rail-bar">
        <Tabs
          value={tab}
          onChange={setTab}
          items={[
            { key: 'all', label: 'Todos', count: servers.length },
            { key: 'online', label: 'Online', count: servers.filter((s) => s.online).length },
            { key: 'offline', label: 'Offline', count: servers.filter((s) => !s.online).length },
          ]}
        />
        <SearchBar value={query} onChange={setQuery} />
      </div>

      <div className="table-wrap">
        <table className="data">
          <thead>
            <tr>
              <th>Servidor</th>
              <th>Estado</th>
              <th>Papel</th>
              <th>lo4</th>
              <th>Serviços</th>
              <th className="num">Load</th>
              <th className="num">Uptime</th>
              <th className="num">VLinks</th>
              <th className="num">Túneis</th>
            </tr>
          </thead>
          <tbody>
            {rows.length === 0 && <EmptyRow colSpan={9}>Nenhum servidor</EmptyRow>}
            {rows.map((sv) => {
              const st = serverState(sv);
              return (
                <tr
                  key={sv.server.srvid}
                  className={`clickable${sv.server.srvid === selected ? ' is-selected' : ''}${sv.server.status === 'off' ? ' is-off' : ''}`}
                  onClick={() => setSelected(sv.server.srvid)}
                >
                  <td>
                    <button type="button" className="row-title">
                      {sv.server.name}
                    </button>
                    <span className="row-sub">
                      {sv.server.srvid} · {sv.server.hostname}
                    </span>
                  </td>
                  <td>
                    <Status tone={st.tone}>{st.label}</Status>
                  </td>
                  <td>
                    <RoleBadge role={sv.server.role} />
                  </td>
                  <td className="mono">{sv.server.lo4}</td>
                  <td>
                    <Services services={sv.telemetry?.services} />
                  </td>
                  <td className="num mono">{sv.online ? sv.telemetry.host.load1.toFixed(2) : '—'}</td>
                  <td className="num mono">{sv.online ? fmtUptime(sv.telemetry.host.uptime_sec) : '—'}</td>
                  <td className="num mono">{sv.vlinks_count}</td>
                  <td className="num mono">{sv.tunnels_count}</td>
                </tr>
              );
            })}
          </tbody>
        </table>
      </div>

      {picked && <ServerDrawer key={picked.server.srvid} sv={picked} onClose={() => setSelected(null)} onRefresh={onRefresh} />}
    </div>
  );
}
