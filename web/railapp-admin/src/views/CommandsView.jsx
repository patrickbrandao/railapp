import { Play } from 'lucide-react';
import { useState } from 'react';
import { Badge, Button, Drawer, DrawerSection, EmptyRow, Field, KeyValue, Panel, useConfirm } from '../components/ui';
import { api } from '../lib/api';
import { fmtDateTime, prettyJSON } from '../lib/format';
import { useAction } from './shared';

const ACTIONS = [
  ['reconcile', 'Reconciliar'],
  ['discover-vlinks', 'Descobrir vlinks'],
  ['mesh-plan', 'Auto-mesh'],
  ['ospf-overload', 'Overload OSPF'],
  ['service-restart', 'Reiniciar serviço'],
  ['service-reload', 'Recarregar serviço'],
];
const SERVICES = ['railapp-ospf', 'railapp-netd', 'railapp-kvsync', 'railapp-admin', 'frr'];
const ACTION_LABEL = Object.fromEntries(ACTIONS);

function state(rec) {
  if (rec.pending) return { tone: 'warn', label: 'Pendente' };
  return rec.result?.ok ? { tone: 'ok', label: 'OK' } : { tone: 'danger', label: 'Erro' };
}

export function CommandsView({ servers = [], commands = [], onRefresh }) {
  const confirm = useConfirm();
  const [target, setTarget] = useState('all');
  const [action, setAction] = useState('reconcile');
  const [service, setService] = useState('railapp-ospf');
  const [overload, setOverload] = useState('on');
  const [apply, setApply] = useState('false');
  const [selected, setSelected] = useState(null);
  const [busy, run] = useAction(onRefresh);
  const isService = action === 'service-restart' || action === 'service-reload';
  const picked = commands.find((c) => c.command.id === selected);
  const nameOf = (srvid) => servers.find((s) => s.server.srvid === srvid)?.server.name ?? srvid;

  const exec = async () => {
    const params = {};
    if (isService) params.service = service;
    if (action === 'ospf-overload') params.overload = overload;
    if (action === 'mesh-plan') params.apply = apply;
    // Em toda a malha, as ações que derrubam tráfego pedem confirmação.
    const risky = target === 'all' && (isService || (action === 'ospf-overload' && overload === 'on'));
    if (risky && !(await confirm({ title: `${ACTION_LABEL[action]} em todos os ${servers.length} servidores?`, confirmLabel: 'Executar', danger: true }))) return;
    await run(
      () => api.execCommand(target, action, params, 8000),
      (res) => {
        const list = res?.items || [];
        const ok = list.filter((i) => i.result?.ok).length;
        return `${ACTION_LABEL[action]}: ${ok}/${list.length} concluídos`;
      },
    );
  };

  return (
    <div className="page wide">
      <Panel className="rail-runner">
        <Field label="Alvo">
          <select className="field" value={target} onChange={(e) => setTarget(e.target.value)}>
            <option value="all">Todos ({servers.length})</option>
            {servers.map((s) => (
              <option key={s.server.srvid} value={s.server.srvid}>
                {s.server.srvid} · {s.server.name}
              </option>
            ))}
          </select>
        </Field>
        <Field label="Ação">
          <select className="field" value={action} onChange={(e) => setAction(e.target.value)}>
            {ACTIONS.map(([id, label]) => (
              <option key={id} value={id}>
                {label}
              </option>
            ))}
          </select>
        </Field>
        {isService && (
          <Field label="Serviço">
            <select className="field" value={service} onChange={(e) => setService(e.target.value)}>
              {SERVICES.map((s) => (
                <option key={s} value={s}>
                  {s}
                </option>
              ))}
            </select>
          </Field>
        )}
        {action === 'ospf-overload' && (
          <Field label="Overload">
            <select className="field" value={overload} onChange={(e) => setOverload(e.target.value)}>
              <option value="on">Entrar</option>
              <option value="off">Sair</option>
            </select>
          </Field>
        )}
        {action === 'mesh-plan' && (
          <Field label="Modo">
            <select className="field" value={apply} onChange={(e) => setApply(e.target.value)}>
              <option value="false">Simular</option>
              <option value="true">Aplicar</option>
            </select>
          </Field>
        )}
        <Button disabled={busy} onClick={exec}>
          <Play /> {busy ? 'Executando…' : 'Executar'}
        </Button>
      </Panel>

      <div className="table-wrap">
        <table className="data">
          <thead>
            <tr>
              <th>Data</th>
              <th>Alvo</th>
              <th>Ação</th>
              <th>Status</th>
              <th className="num">Duração</th>
              <th>Saída</th>
            </tr>
          </thead>
          <tbody>
            {commands.length === 0 && <EmptyRow colSpan={6}>Nenhum comando</EmptyRow>}
            {commands.map((rec) => {
              const st = state(rec);
              return (
                <tr
                  key={rec.command.id}
                  className={`clickable${rec.command.id === selected ? ' is-selected' : ''}`}
                  onClick={() => setSelected(rec.command.id)}
                >
                  <td className="mono">{fmtDateTime(rec.command.requested_at)}</td>
                  <td>
                    {nameOf(rec.command.target_srvid)}
                    <span className="row-sub">{rec.command.target_srvid}</span>
                  </td>
                  <td>
                    <button type="button" className="row-title">
                      {ACTION_LABEL[rec.command.action] ?? rec.command.action}
                    </button>
                  </td>
                  <td>
                    <Badge tone={st.tone}>{st.label}</Badge>
                  </td>
                  <td className="num mono">{rec.result ? `${rec.result.duration_ms} ms` : '—'}</td>
                  <td className="mono rail-clip">{rec.result?.error || rec.result?.output || '—'}</td>
                </tr>
              );
            })}
          </tbody>
        </table>
      </div>

      {picked && (
        <Drawer title={ACTION_LABEL[picked.command.action] ?? picked.command.action} onClose={() => setSelected(null)} wide>
          <div className="rail-badges">
            <Badge tone={state(picked).tone}>{state(picked).label}</Badge>
            <Badge mono>{picked.command.action}</Badge>
          </div>
          <DrawerSection>
            <KeyValue
              rows={[
                ['Alvo', `${nameOf(picked.command.target_srvid)} · ${picked.command.target_srvid}`],
                ['Pedido', fmtDateTime(picked.command.requested_at), true],
                ['Executado', picked.result ? fmtDateTime(picked.result.executed_at) : '', true],
                ['Duração', picked.result ? `${picked.result.duration_ms} ms` : '', true],
                ['ID', picked.command.id, true],
              ]}
            />
          </DrawerSection>
          {Object.keys(picked.command.params || {}).length > 0 && (
            <DrawerSection title="Parâmetros">
              <pre className="rail-code">{prettyJSON(picked.command.params)}</pre>
            </DrawerSection>
          )}
          {picked.result && (
            <DrawerSection title={picked.result.ok ? 'Saída' : 'Erro'}>
              <pre className="rail-code">{picked.result.error || picked.result.output || '—'}</pre>
            </DrawerSection>
          )}
        </Drawer>
      )}
    </div>
  );
}
