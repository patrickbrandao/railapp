import { ArrowLeftRight, Save, Trash2, Wand2 } from 'lucide-react';
import { useState } from 'react';
import { useToast } from '../components/Toast';
import { Badge, Button, Check, Drawer, DrawerSection, EmptyRow, Field, KeyValue, SearchBar, Tabs, useConfirm } from '../components/ui';
import { api } from '../lib/api';
import { fmtMs } from '../lib/format';
import { OnOff, useAction, useSelection } from './shared';

const cost = (n) => (n ? String(n) : '—');

function Routing({ tunnel }) {
  return (
    <span className="rail-badges tight">
      {tunnel.ospfv2 && <Badge mono>v2</Badge>}
      {tunnel.ospfv3 && <Badge mono>v3</Badge>}
      {tunnel.bgp && (
        <Badge tone="accent" mono>
          bgp
        </Badge>
      )}
    </span>
  );
}

function TunnelDrawer({ tv, onClose, onRefresh }) {
  const { tunnel } = tv;
  const confirm = useConfirm();
  const [form, setForm] = useState({
    status: tunnel.status,
    ospfv2: !!tunnel.ospfv2,
    ospfv3: !!tunnel.ospfv3,
    bgp: !!tunnel.bgp,
    mtu: tunnel.mtu,
    description: tunnel.description || '',
  });
  const [busy, run] = useAction(onRefresh);

  const remove = async () => {
    if (!(await confirm({ title: `Excluir ${tunnel.name}?`, confirmLabel: 'Excluir', danger: true }))) return;
    const ok = await run(() => api.deleteTunnel(tunnel.name), `${tunnel.name} excluído`);
    if (ok) onClose();
  };

  return (
    <Drawer title={tunnel.name} onClose={onClose}>
      <div className="rail-badges">
        <OnOff status={tunnel.status} />
        <Badge tone="info" mono>
          {tunnel.type}
        </Badge>
        <Badge mono>#{tunnel.tunnel_id}</Badge>
      </div>
      <p className="rail-route">
        <span>
          {tv.a_name}
          <small>{tunnel.a_srvid}</small>
        </span>
        <ArrowLeftRight />
        <span>
          {tv.b_name}
          <small>{tunnel.b_srvid}</small>
        </span>
      </p>

      <DrawerSection>
        <KeyValue
          rows={[
            ['IPv4', `${tunnel.a_ipv4} ↔ ${tunnel.b_ipv4}`, true],
            ['IPv6', `${tunnel.a_ipv6} ↔ ${tunnel.b_ipv6}`, true],
            ['Custo', `${cost(tv.cost_ab)} → · ← ${cost(tv.cost_ba)}`, true],
            ['Latência', tv.tx_ab_ms ? `${fmtMs(tv.tx_ab_ms)} → · ← ${fmtMs(tv.tx_ba_ms)}` : '', true],
            ['RTT mínimo', tv.rtt_min_ms ? fmtMs(tv.rtt_min_ms) : '', true],
            ['Falhas', tv.fails_a || tv.fails_b ? `${tv.fails_a} / ${tv.fails_b}` : '', true],
          ]}
        />
      </DrawerSection>

      <DrawerSection title="Editar">
        <div className="form-grid cols-2">
          <Field label="Status">
            <select className="field" value={form.status} onChange={(e) => setForm({ ...form, status: e.target.value })}>
              <option value="on">on</option>
              <option value="off">off</option>
            </select>
          </Field>
          <Field label="MTU">
            <input className="field field-mono" type="number" min="576" value={form.mtu} onChange={(e) => setForm({ ...form, mtu: e.target.value })} />
          </Field>
          <Field label="Descrição" className="span-all">
            <input className="field" value={form.description} onChange={(e) => setForm({ ...form, description: e.target.value })} />
          </Field>
        </div>
        <div className="rail-checks">
          <Check label="OSPFv2" checked={form.ospfv2} onChange={(v) => setForm({ ...form, ospfv2: v })} />
          <Check label="OSPFv3" checked={form.ospfv3} onChange={(v) => setForm({ ...form, ospfv3: v })} />
          <Check label="BGP" checked={form.bgp} onChange={(v) => setForm({ ...form, bgp: v })} />
        </div>
        <div className="rail-submit">
          <Button variant="danger" disabled={busy} onClick={remove}>
            <Trash2 /> Excluir
          </Button>
          <Button
            disabled={busy}
            onClick={() => run(() => api.updateTunnel(tunnel.name, { ...form, mtu: Number(form.mtu) || tunnel.mtu }), `${tunnel.name} salvo`)}
          >
            <Save /> Salvar
          </Button>
        </div>
      </DrawerSection>
    </Drawer>
  );
}

export function TunnelsView({ tunnels = [], onRefresh, focus }) {
  const toast = useToast();
  const confirm = useConfirm();
  const [tab, setTab] = useState('all');
  const [query, setQuery] = useState('');
  const [selected, setSelected] = useSelection(focus);
  const [busy, run] = useAction(onRefresh);
  const picked = tunnels.find((t) => t.tunnel.name === selected);

  const term = query.trim().toLowerCase();
  const rows = tunnels.filter((tv) => {
    if (tab !== 'all' && tv.tunnel.status !== tab) return false;
    const t = tv.tunnel;
    return !term || `${t.name} ${t.type} ${tv.a_name} ${tv.b_name} ${t.a_srvid} ${t.b_srvid}`.toLowerCase().includes(term);
  });

  // Auto-mesh: primeiro o plano (dry-run), depois a confirmação com a contagem.
  const autoMesh = async () => {
    const plan = await run(() => api.planMesh(false));
    if (!plan) return;
    if (!plan.count) {
      toast.success('Malha completa: nenhum túnel a criar');
      return;
    }
    if (!(await confirm({ title: `Criar ${plan.count} ${plan.count === 1 ? 'túnel' : 'túneis'}?`, confirmLabel: 'Criar' }))) return;
    await run(() => api.planMesh(true), (res) => `${res?.count ?? plan.count} túneis criados`);
  };

  return (
    <div className="page wide">
      <div className="rail-bar">
        <Tabs
          value={tab}
          onChange={setTab}
          items={[
            { key: 'all', label: 'Todos', count: tunnels.length },
            { key: 'on', label: 'Ativos', count: tunnels.filter((t) => t.tunnel.status === 'on').length },
            { key: 'off', label: 'Desativados', count: tunnels.filter((t) => t.tunnel.status === 'off').length },
          ]}
        />
        <SearchBar value={query} onChange={setQuery} />
        <Button variant="ghost" disabled={busy} onClick={autoMesh}>
          <Wand2 /> Auto-mesh
        </Button>
      </div>

      <div className="table-wrap">
        <table className="data">
          <thead>
            <tr>
              <th>Túnel</th>
              <th>Ponta A</th>
              <th>Ponta B</th>
              <th>Tipo</th>
              <th>Status</th>
              <th className="num">Custo A→B</th>
              <th className="num">Custo B→A</th>
              <th className="num">RTT</th>
              <th className="num">MTU</th>
              <th>Roteamento</th>
            </tr>
          </thead>
          <tbody>
            {rows.length === 0 && <EmptyRow colSpan={10}>Nenhum túnel</EmptyRow>}
            {rows.map((tv) => (
              <tr
                key={tv.tunnel.name}
                className={`clickable${tv.tunnel.name === selected ? ' is-selected' : ''}${tv.tunnel.status === 'off' ? ' is-off' : ''}`}
                onClick={() => setSelected(tv.tunnel.name)}
              >
                <td>
                  <button type="button" className="row-title mono">
                    {tv.tunnel.name}
                  </button>
                </td>
                <td>
                  {tv.a_name || '—'}
                  <span className="row-sub">{tv.tunnel.a_srvid}</span>
                </td>
                <td>
                  {tv.b_name || '—'}
                  <span className="row-sub">{tv.tunnel.b_srvid}</span>
                </td>
                <td>
                  <Badge tone="info" mono>
                    {tv.tunnel.type}
                  </Badge>
                </td>
                <td>
                  <OnOff status={tv.tunnel.status} />
                </td>
                <td className="num mono">{cost(tv.cost_ab)}</td>
                <td className="num mono">{cost(tv.cost_ba)}</td>
                <td className="num mono">{tv.rtt_min_ms ? fmtMs(tv.rtt_min_ms) : '—'}</td>
                <td className="num mono">{tv.tunnel.mtu}</td>
                <td>
                  <Routing tunnel={tv.tunnel} />
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>

      {picked && <TunnelDrawer key={picked.tunnel.name} tv={picked} onClose={() => setSelected(null)} onRefresh={onRefresh} />}
    </div>
  );
}
