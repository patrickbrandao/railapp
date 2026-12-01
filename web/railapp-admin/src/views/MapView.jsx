import { geoMercator, geoPath } from 'd3-geo';
import { select } from 'd3-selection';
import { zoom as d3zoom, zoomIdentity } from 'd3-zoom';
import { Globe, Maximize, Minus, Plus, Server } from 'lucide-react';
import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react';
import { feature, mesh } from 'topojson-client';
import { Badge, Button, cx, Drawer, DrawerSection, IconButton, KeyValue } from '../components/ui';
import { fmtUptime } from '../lib/format';
import { HEALTH, HEALTH_ORDER, parseGps, serverHealth } from '../lib/health';
import { RoleBadge } from './shared';

const MAX_ZOOM = 400;
/** Bolinhas a menos disso (px) se afastam em leque: nenhuma fica escondida atrás de outra. */
const SPREAD_PX = 15;

/**
 * Posição de cada bolinha na tela. As que cairiam umas sobre as outras (mesmo
 * prédio, mesma cidade vista de longe) abrem em roda ao redor do ponto comum,
 * com o rótulo para fora.
 */
function layout(points, t) {
  const groups = [];
  for (const p of [...points].sort((a, b) => a.id.localeCompare(b.id))) {
    const [x, y] = t.apply(p.xy);
    const hit = groups.find((g) => Math.hypot(g.x - x, g.y - y) < SPREAD_PX);
    if (hit) hit.items.push(p);
    else groups.push({ x, y, items: [p] });
  }
  const at = {};
  for (const { x, y, items } of groups) {
    const n = items.length;
    const radius = n > 1 ? Math.max(9, 8 / Math.sin(Math.PI / n)) : 0;
    items.forEach((p, i) => {
      const angle = (2 * Math.PI * i) / n + (n === 2 ? 0 : -Math.PI / 2);
      const dx = Math.cos(angle);
      at[p.id] = { x: x + radius * dx, y: y + radius * Math.sin(angle), left: n > 1 && dx < -0.01 };
    });
  }
  return at;
}

/** Faixa de latitude enquadrada: o Mercator sem os polos. */
const WORLD = { type: 'MultiPoint', coordinates: [[-180, -58], [180, 80]] };

/** O contorno do mundo vem num pedaço à parte do bundle: só carrega ao abrir o mapa. */
function useWorld() {
  const [world, setWorld] = useState(null);
  useEffect(() => {
    let alive = true;
    import('world-atlas/countries-50m.json').then((mod) => {
      const topo = mod.default;
      if (alive) setWorld({ land: feature(topo, topo.objects.land), borders: mesh(topo, topo.objects.countries, (a, b) => a !== b) });
    });
    return () => {
      alive = false;
    };
  }, []);
  return world;
}

function useSize(ref) {
  const [size, setSize] = useState({ w: 0, h: 0 });
  useLayoutEffect(() => {
    const el = ref.current;
    const measure = () => setSize({ w: el.clientWidth, h: el.clientHeight });
    measure();
    const observer = new ResizeObserver(measure);
    observer.observe(el);
    return () => observer.disconnect();
  }, [ref]);
  return size;
}

const HealthBadge = ({ level }) => (
  <span className="rail-health">
    <i className={cx('rail-hdot', level)} /> {HEALTH[level].label}
  </span>
);

export function MapView({ servers = [], tunnels = [], onOpen }) {
  const wrap = useRef(null);
  const svg = useRef(null);
  const behavior = useRef(null);
  const { w, h } = useSize(wrap);
  const world = useWorld();
  const [t, setT] = useState(zoomIdentity);
  const [picked, setPicked] = useState(null);

  const projection = useMemo(() => (w && h ? geoMercator().fitExtent([[0, 0], [w, h]], WORLD) : null), [w, h]);
  const shapes = useMemo(() => {
    if (!world || !projection) return null;
    const path = geoPath(projection);
    return { land: path(world.land), borders: path(world.borders) };
  }, [world, projection]);

  const points = useMemo(() => {
    if (!projection) return [];
    const onlineById = Object.fromEntries(servers.map((s) => [s.server.srvid, s.online]));
    return servers
      .map((sv) => ({ sv, id: sv.server.srvid, lonlat: parseGps(sv.server.gps), health: serverHealth(sv, tunnels, onlineById) }))
      .filter((p) => p.lonlat)
      .map((p) => ({ ...p, xy: projection(p.lonlat) }))
      // As piores por último: ficam por cima quando duas bolinhas se sobrepõem.
      .sort((a, b) => HEALTH_ORDER.indexOf(a.health.level) - HEALTH_ORDER.indexOf(b.health.level));
  }, [servers, tunnels, projection]);

  const placed = useMemo(() => layout(points, t), [points, t]);
  const counts = useMemo(() => {
    const out = Object.fromEntries(HEALTH_ORDER.map((level) => [level, 0]));
    for (const p of points) out[p.health.level] += 1;
    return out;
  }, [points]);

  useEffect(() => {
    if (!w || !h) return undefined;
    const zoomer = d3zoom()
      .scaleExtent([1, MAX_ZOOM])
      .extent([[0, 0], [w, h]])
      .translateExtent([[0, 0], [w, h]])
      .on('zoom', (event) => setT(event.transform));
    const node = select(svg.current);
    node.call(zoomer).on('dblclick.zoom', null);
    behavior.current = zoomer;
    return () => node.on('.zoom', null);
  }, [w, h]);

  const animate = () => select(svg.current).transition().duration(450);
  const zoomBy = (factor) => behavior.current && animate().call(behavior.current.scaleBy, factor);
  const showWorld = () => behavior.current && animate().call(behavior.current.transform, zoomIdentity);

  /**
   * Enquadra um conjunto de pontos (coordenadas do mapa sem zoom). A margem é
   * maior à direita (rótulos) e embaixo (legenda e controles), para nenhum
   * servidor ficar fora do quadro ou coberto.
   */
  const fit = useCallback(
    (items, { animate: smooth = true, cap = 48 } = {}) => {
      if (!behavior.current || !items.length || !w || !h) return;
      const xs = items.map((p) => p.xy[0]);
      const ys = items.map((p) => p.xy[1]);
      const [x0, x1, y0, y1] = [Math.min(...xs), Math.max(...xs), Math.min(...ys), Math.max(...ys)];
      const shrink = (px, size) => Math.min(px, size * 0.2);
      const pad = { top: shrink(56, h), bottom: shrink(84, h), left: shrink(72, w), right: shrink(150, w) };
      const boxW = w - pad.left - pad.right;
      const boxH = h - pad.top - pad.bottom;
      const k = Math.max(1, Math.min(cap, boxW / Math.max(x1 - x0, 1e-6), boxH / Math.max(y1 - y0, 1e-6)));
      const cx0 = pad.left + boxW / 2;
      const cy0 = pad.top + boxH / 2;
      const to = zoomIdentity.translate(cx0, cy0).scale(k).translate(-(x0 + x1) / 2, -(y0 + y1) / 2);
      const node = select(svg.current);
      (smooth ? node.transition().duration(450) : node).call(behavior.current.transform, to);
    },
    [w, h],
  );

  // Enquadramento padrão: o espaço ocupado pelos servidores. Refaz ao abrir, ao
  // mudar o tamanho do quadro e quando entra, sai ou muda de lugar um servidor
  // (a telemetria que chega a cada 15s não mexe no zoom do usuário).
  const pointsRef = useRef(points);
  pointsRef.current = points;
  const fitted = useRef(false);
  const fitKey = points
    .map((p) => `${p.id}@${p.sv.server.gps}`)
    .sort()
    .join('|');
  useEffect(() => {
    if (!fitKey) return;
    fit(pointsRef.current, { animate: fitted.current });
    fitted.current = true;
  }, [fit, fitKey]);

  // Atalho "f" enquadra os servidores.
  useEffect(() => {
    const down = (event) => {
      if (event.key !== 'f' || event.metaKey || event.ctrlKey || event.altKey) return;
      if (event.target instanceof HTMLElement && /^(INPUT|TEXTAREA|SELECT)$/.test(event.target.tagName)) return;
      fit(points);
    };
    document.addEventListener('keydown', down);
    return () => document.removeEventListener('keydown', down);
  }, [fit, points]);

  const one = picked ? points.find((p) => p.id === picked) : null;
  const activate = (id) => (event) => {
    event.stopPropagation();
    setPicked(id);
  };

  return (
    <div className="rail-stage">
      <div ref={wrap} className="stage-wrap rail-map">
        <svg ref={svg} width={w} height={h} onClick={() => setPicked(null)}>
          {shapes && (
            <g transform={t.toString()}>
              <path className="land" d={shapes.land} />
              <path className="borders" d={shapes.borders} />
            </g>
          )}
          {points.map((p) => {
            const { x, y, left } = placed[p.id];
            const { level } = p.health;
            const label = `${p.sv.server.name} · ${HEALTH[level].label}`;
            return (
              <g
                key={p.id}
                className={cx('rail-pin', level, picked === p.id && 'on')}
                transform={`translate(${x},${y})`}
                role="button"
                tabIndex={0}
                aria-label={label}
                onClick={activate(p.id)}
                onKeyDown={(event) => event.key === 'Enter' && activate(p.id)(event)}
              >
                <title>{label}</title>
                <circle className="halo" r="12" />
                <circle className="dot" r="7" />
                <text className={cx('nm', left && 'left')} x={left ? -13 : 13} y="4">
                  {p.sv.server.name}
                </text>
              </g>
            );
          })}
        </svg>

        <div className="stage-toolbar">
          <IconButton label="Aproximar" onClick={() => zoomBy(2)}>
            <Plus />
          </IconButton>
          <IconButton label="Afastar" onClick={() => zoomBy(0.5)}>
            <Minus />
          </IconButton>
          <IconButton label="Enquadrar servidores (f)" onClick={() => fit(points)}>
            <Maximize />
          </IconButton>
          <div className="sep" />
          <IconButton label="Mundo" onClick={showWorld}>
            <Globe />
          </IconButton>
        </div>

        <div className="stage-legend">
          {HEALTH_ORDER.map((level) => (
            <span key={level}>
              <i className={cx('rail-hdot', level)} /> {HEALTH[level].label}
              <b>{counts[level]}</b>
            </span>
          ))}
        </div>
      </div>

      {one && (
        <Drawer stage title={one.sv.server.name} icon={<Server className="rail-dh-ic" />} onClose={() => setPicked(null)}>
          <div className="rail-badges">
            <HealthBadge level={one.health.level} />
            <RoleBadge role={one.sv.server.role} />
            <Badge mono>{one.id}</Badge>
          </div>
          {one.health.reasons.length > 0 && (
            <DrawerSection>
              <ul className="rail-reasons">
                {one.health.reasons.map((reason) => (
                  <li key={reason.text}>
                    <i className={cx('rail-hdot', reason.level)} /> {reason.text}
                  </li>
                ))}
              </ul>
            </DrawerSection>
          )}
          <DrawerSection>
            <KeyValue
              rows={[
                ['Hostname', one.sv.server.hostname, true],
                ['GPS', one.sv.server.gps, true],
                ['lo4', one.sv.server.lo4, true],
                ['Enlaces ativos', one.sv.online && one.health.tunnels ? `${one.health.tunnelsUp} / ${one.health.tunnels}` : '', true],
                ['Load', one.sv.online ? one.sv.telemetry.host.load1.toFixed(2) : '', true],
                ['Memória livre', one.sv.online ? `${one.sv.telemetry.host.mem_avail_mb} / ${one.sv.telemetry.host.mem_total_mb} MB` : '', true],
                ['Uptime', one.sv.online ? fmtUptime(one.sv.telemetry.host.uptime_sec) : ''],
                ['Erro', one.sv.online ? '' : one.sv.telemetry?.error],
              ]}
            />
          </DrawerSection>
          <DrawerSection>
            <div className="rail-actions">
              <Button size="sm" variant="ghost" onClick={() => onOpen('servers', one.id)}>
                <Server /> Abrir servidor
              </Button>
            </div>
          </DrawerSection>
        </Drawer>
      )}
    </div>
  );
}
