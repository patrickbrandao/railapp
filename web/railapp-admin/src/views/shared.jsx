import { useEffect, useState } from 'react';
import { useToast } from '../components/Toast';
import { Badge } from '../components/ui';
import { ROLE_TONE } from '../lib/format';

/** O registro aberto na gaveta; `focus` (paleta, alerta, outra tela) abre um de fora. */
export function useSelection(focus) {
  const [selected, setSelected] = useState(null);
  useEffect(() => {
    if (focus?.id) setSelected(focus.id);
  }, [focus?.id, focus?.at]);
  return [selected, setSelected];
}

/** Executa uma ação da API com o botão travado e o resultado num aviso. */
export function useAction(onRefresh) {
  const toast = useToast();
  const [busy, setBusy] = useState(false);
  const run = async (fn, done) => {
    setBusy(true);
    try {
      const result = await fn();
      const message = typeof done === 'function' ? done(result) : done;
      if (message) toast.success(message);
      await onRefresh?.();
      return result;
    } catch (err) {
      toast.error(err.message);
      return undefined;
    } finally {
      setBusy(false);
    }
  };
  return [busy, run];
}

export const RoleBadge = ({ role }) => (
  <Badge tone={ROLE_TONE[role] ?? 'neutral'} mono>
    {role}
  </Badge>
);

export const OnOff = ({ status }) => <Badge tone={status === 'on' ? 'ok' : 'outline'}>{status}</Badge>;

const SERVICES = [
  ['railapp-kvsync', 'kvsync'],
  ['railapp-netd', 'netd'],
  ['railapp-ospf', 'ospf'],
  ['frr', 'frr'],
];

export function Services({ services = {} }) {
  return (
    <span className="rail-svcs">
      {SERVICES.map(([key, label]) => {
        const st = services[key];
        return (
          <span key={key} className={`rail-svc ${st === 'active' ? 'ok' : st ? 'bad' : ''}`} title={`${key}: ${st || '—'}`}>
            {label}
          </span>
        );
      })}
    </span>
  );
}

export function OpBadge({ status }) {
  return (
    <Badge tone={status === 0 ? 'danger' : 'ok'} mono>
      {status === 0 ? 'DEL' : 'PUT'}
    </Badge>
  );
}
