import { Save, Trash2 } from 'lucide-react';
import { useState } from 'react';
import { Badge, Button, Drawer, DrawerSection, EmptyRow, Field, KeyValue, SearchBar, useConfirm } from '../components/ui';
import { api } from '../lib/api';
import { OnOff, useAction, useSelection } from './shared';

function VLinkDrawer({ item, onClose, onRefresh }) {
  const { vlink } = item;
  const confirm = useConfirm();
  const [form, setForm] = useState({ ...vlink });
  const [busy, run] = useAction(onRefresh);
  const set = (key) => (e) => setForm({ ...form, [key]: e.target.value });
  const label = `${item.server_name} / ${vlink.name}`;
  const nat = vlink.type.startsWith('nat');

  const remove = async () => {
    if (!(await confirm({ title: `Excluir ${label}?`, confirmLabel: 'Excluir', danger: true }))) return;
    const ok = await run(() => api.deleteVLink(item.srvid, vlink.name), `${label} excluído`);
    if (ok) onClose();
  };

  return (
    <Drawer title={label} onClose={onClose}>
      <div className="rail-badges">
        <OnOff status={vlink.status} />
        <Badge tone="info" mono>
          {vlink.type}
        </Badge>
        <Badge mono>{vlink.direction}</Badge>
        {vlink.trusted && <Badge tone="ok">trusted</Badge>}
      </div>

      <DrawerSection>
        <KeyValue
          rows={[
            ['Interface', vlink.interface, true],
            ['Local', vlink.local, true],
            ['Gateway', vlink.gateway, true],
            ['Bind', vlink.bind, true],
            ['Group', vlink.group, true],
            ['Provedor', vlink.provider],
            ['Banda', vlink.bw_up || vlink.bw_down ? `↑ ${vlink.bw_up} · ↓ ${vlink.bw_down} Mbps` : '', true],
            ['Protocolos', (vlink.protocols || []).join(', '), true],
            ['Portas UDP', vlink.udp_dports, true],
            ['UUID', vlink.uuid, true],
          ]}
        />
      </DrawerSection>

      <DrawerSection title="Editar">
        <div className="form-grid cols-2">
          <Field label="Status">
            <select className="field" value={form.status} onChange={set('status')}>
              <option value="on">on</option>
              <option value="off">off</option>
            </select>
          </Field>
          <Field label="Direção">
            <select className="field" value={form.direction} disabled={nat} onChange={set('direction')}>
              <option value="both">both</option>
              <option value="outbound">outbound</option>
              <option value="inbound">inbound</option>
            </select>
          </Field>
          <Field label="MTU">
            <input className="field field-mono" type="number" min="576" value={form.mtu} onChange={set('mtu')} />
          </Field>
          <Field label="Network">
            <input className="field field-mono" value={form.network || ''} onChange={set('network')} />
          </Field>
          <Field label="Endpoint" className="span-all">
            <input className="field field-mono" value={form.endpoint || ''} disabled={nat} onChange={set('endpoint')} />
          </Field>
          <Field label="Descrição" className="span-all">
            <input className="field" value={form.description || ''} onChange={set('description')} />
          </Field>
        </div>
        <div className="rail-submit">
          <Button variant="danger" disabled={busy} onClick={remove}>
            <Trash2 /> Excluir
          </Button>
          <Button
            disabled={busy}
            onClick={() => run(() => api.putVLink(item.srvid, vlink.name, { ...form, mtu: Number(form.mtu) || 1500 }), `${label} salvo`)}
          >
            <Save /> Salvar
          </Button>
        </div>
      </DrawerSection>
    </Drawer>
  );
}

export function VLinksView({ vlinks = [], servers = [], onRefresh, focus }) {
  const [srvid, setSrvid] = useState('');
  const [query, setQuery] = useState('');
  const [selected, setSelected] = useSelection(focus);
  const picked = vlinks.find((v) => v.key === selected);

  const term = query.trim().toLowerCase();
  const rows = vlinks.filter((it) => {
    if (srvid && it.srvid !== srvid) return false;
    const v = it.vlink;
    return !term || `${it.srvid} ${it.server_name} ${v.name} ${v.type} ${v.interface} ${v.endpoint} ${v.local} ${v.provider}`.toLowerCase().includes(term);
  });

  return (
    <div className="page wide">
      <div className="rail-bar">
        <select className="field field-auto" value={srvid} aria-label="Servidor" onChange={(e) => setSrvid(e.target.value)}>
          <option value="">Todos os servidores</option>
          {servers.map((s) => (
            <option key={s.server.srvid} value={s.server.srvid}>
              {s.server.srvid} · {s.server.name}
            </option>
          ))}
        </select>
        <span className="grow" />
        <SearchBar value={query} onChange={setQuery} />
      </div>

      <div className="table-wrap">
        <table className="data">
          <thead>
            <tr>
              <th>VLink</th>
              <th>Servidor</th>
              <th>Tipo</th>
              <th>Status</th>
              <th>Interface</th>
              <th>Local</th>
              <th>Endpoint</th>
              <th className="num">MTU</th>
            </tr>
          </thead>
          <tbody>
            {rows.length === 0 && <EmptyRow colSpan={8}>Nenhum vlink</EmptyRow>}
            {rows.map((it) => (
              <tr
                key={it.key}
                className={`clickable${it.key === selected ? ' is-selected' : ''}${it.vlink.status === 'off' ? ' is-off' : ''}`}
                onClick={() => setSelected(it.key)}
              >
                <td>
                  <button type="button" className="row-title mono">
                    {it.vlink.name}
                  </button>
                  <span className="row-sub">{it.vlink.provider || it.vlink.network}</span>
                </td>
                <td>
                  {it.server_name}
                  <span className="row-sub">{it.srvid}</span>
                </td>
                <td>
                  <Badge tone="info" mono>
                    {it.vlink.type}
                  </Badge>
                </td>
                <td>
                  <OnOff status={it.vlink.status} />
                </td>
                <td className="mono">{it.vlink.interface}</td>
                <td className="mono">{it.vlink.local || '—'}</td>
                <td className="mono">{it.vlink.endpoint || '—'}</td>
                <td className="num mono">{it.vlink.mtu}</td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>

      {picked && <VLinkDrawer key={picked.key} item={picked} onClose={() => setSelected(null)} onRefresh={onRefresh} />}
    </div>
  );
}
