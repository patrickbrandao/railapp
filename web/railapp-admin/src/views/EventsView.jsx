import { Pause, Play } from 'lucide-react';
import { useState } from 'react';
import { Badge, Button, Drawer, DrawerSection, EmptyRow, KeyValue, SearchBar, Tabs } from '../components/ui';
import { fmtDateTime, fmtTime, prettyJSON } from '../lib/format';
import { OpBadge } from './shared';

const PREFIXES = [
  ['', 'Todos'],
  ['servers/', 'Servidores'],
  ['vlinks/', 'VLinks'],
  ['tunnels/', 'Túneis'],
  ['ospf', 'OSPF'],
  ['command', 'Comandos'],
];

export function EventsView({ events = [], paused, onTogglePause }) {
  const [prefix, setPrefix] = useState('');
  const [query, setQuery] = useState('');
  const [selected, setSelected] = useState(null);

  const term = query.trim().toLowerCase();
  const rows = events.filter((ev) => {
    if (prefix && !ev.key.startsWith(prefix)) return false;
    return !term || `${ev.key} ${ev.type} ${ev.version} ${ev.from}`.toLowerCase().includes(term);
  });
  const picked = events.find((e) => e.version === selected);

  return (
    <div className="page wide">
      <div className="rail-bar">
        <Tabs
          value={prefix}
          onChange={setPrefix}
          items={PREFIXES.map(([key, label]) => ({ key, label, count: events.filter((ev) => !key || ev.key.startsWith(key)).length }))}
        />
        <SearchBar value={query} onChange={setQuery} />
        <Button variant="ghost" onClick={onTogglePause}>
          {paused ? <Play /> : <Pause />} {paused ? 'Retomar' : 'Pausar'}
        </Button>
      </div>

      <div className="table-wrap">
        <table className="data">
          <thead>
            <tr>
              <th>Hora</th>
              <th>Op</th>
              <th>Chave</th>
              <th>Tipo</th>
              <th className="num">Step</th>
              <th>Versão</th>
            </tr>
          </thead>
          <tbody>
            {rows.length === 0 && <EmptyRow colSpan={6}>Nenhum evento</EmptyRow>}
            {rows.map((ev) => (
              <tr key={ev.version} className={`clickable${ev.version === selected ? ' is-selected' : ''}`} onClick={() => setSelected(ev.version)}>
                <td className="mono">{fmtTime(ev.timestamp)}</td>
                <td>
                  <OpBadge status={ev.status} />
                </td>
                <td>
                  <button type="button" className="row-title mono">
                    {ev.key}
                  </button>
                </td>
                <td>
                  <Badge tone="outline" mono>
                    {ev.type || 'kvsync'}
                  </Badge>
                </td>
                <td className="num mono">{ev.step}</td>
                <td className="mono faint">{ev.version}</td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>

      {picked && (
        <Drawer title={picked.key} onClose={() => setSelected(null)} wide>
          <div className="rail-badges">
            <OpBadge status={picked.status} />
            <Badge tone="outline" mono>
              {picked.type}
            </Badge>
          </div>
          <DrawerSection>
            <KeyValue
              rows={[
                ['Data', fmtDateTime(picked.timestamp), true],
                ['Versão', picked.version, true],
                ['Workspace', picked.space, true],
                ['From', picked.from, true],
                ['Step', String(picked.step), true],
                ['SID', String(picked.sid), true],
              ]}
            />
          </DrawerSection>
          <DrawerSection title="Payload">
            <pre className="rail-code">{prettyJSON(picked.value)}</pre>
          </DrawerSection>
        </Drawer>
      )}
    </div>
  );
}
