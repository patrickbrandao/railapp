import { Bell, ChevronRight, Moon, PanelLeftClose, PanelLeftOpen, RefreshCw, Search, Sun } from 'lucide-react';
import { useEffect, useRef, useState } from 'react';
import { MOCK } from '../../lib/api';
import { store, stored } from '../../lib/route';
import { useTheme } from '../../lib/theme';
import { Badge, cx, IconButton, Kbd, Status, useClickOutside } from '../ui';

/** Mesma quebra do CSS: abaixo dela a sidebar é gaveta, não coluna. */
const NARROW = '(max-width: 900px)';

const isTyping = (target) => target instanceof HTMLElement && (target.isContentEditable || /^(INPUT|TEXTAREA|SELECT)$/.test(target.tagName));

function Sidebar({ sections, active, onNavigate, local, open, onCollapse }) {
  return (
    <aside className={cx('sidebar', open && 'open')}>
      <div className="sidebar-inner">
        <div className="sidebar-head">
          <button type="button" className="sidebar-brand" onClick={() => onNavigate('overview')}>
            <img src="/logo.svg" alt="" />
            <span className="nm">RailApp</span>
          </button>
          <IconButton label="Recolher menu" className="sidebar-collapse" onClick={onCollapse}>
            <PanelLeftClose />
          </IconButton>
        </div>

        <nav className="nav" aria-label="Navegação">
          {sections.map((section, index) => (
            <div key={index} className="contents">
              {index > 0 && <div className="nav-sep" />}
              {section.map((item) => (
                <button
                  key={item.id}
                  type="button"
                  className={cx('nav-item', active === item.id && 'active')}
                  aria-current={active === item.id ? 'page' : undefined}
                  onClick={() => onNavigate(item.id)}
                >
                  {item.icon} {item.label}
                  {item.count !== undefined && <span className="count">{item.count}</span>}
                </button>
              ))}
            </div>
          ))}
        </nav>

        {local && (
          <div className="sidebar-foot">
            <div className="sidebar-account" title={local.hostname}>
              <span className="avatar" aria-hidden>
                {local.srvid}
              </span>
              <span className="min-w-0 flex-1">
                <span className="nm">{local.name}</span>
                <span className="role">{local.role}</span>
              </span>
            </div>
          </div>
        )}
      </div>
    </aside>
  );
}

function Notifications({ alerts, onNavigate }) {
  const [open, setOpen] = useState(false);
  const ref = useRef(null);
  useClickOutside(ref, () => setOpen(false), open);
  return (
    <div ref={ref}>
      <IconButton label="Alertas" className="bell-btn" aria-expanded={open} onClick={() => setOpen((o) => !o)}>
        <Bell />
        {alerts.length > 0 && <span className="n">{alerts.length}</span>}
      </IconButton>
      {open && (
        <div className="notif" role="dialog" aria-label="Alertas">
          <div className="nh">Alertas</div>
          <div className="nb">
            {alerts.length === 0 && <p className="list-empty">Tudo em ordem</p>}
            {alerts.map((alert) => (
              <button
                key={alert.id}
                type="button"
                className="ni unread"
                onClick={() => {
                  setOpen(false);
                  onNavigate(alert.view);
                }}
              >
                <span className={cx('rail-alert-dot', alert.tone)} />
                <span className="min-w-0">
                  <span className="act">{alert.title}</span>
                  {alert.text && <span className="w">{alert.text}</span>}
                </span>
              </button>
            ))}
          </div>
        </div>
      )}
    </div>
  );
}

/**
 * O shell: sidebar | (topbar / palco). `stage` = a tela é um palco (canvas):
 * o painel central não rola nem tem padding, e a tela ocupa tudo.
 */
export function Layout({ sections, active, onNavigate, local, alerts, stream, stage, onPalette, onRefresh, refreshing, children }) {
  const [menuOpen, setMenuOpen] = useState(false);
  const [collapsed, setCollapsed] = useState(() => stored('sidebar-collapsed', false));
  const [theme, toggleTheme] = useTheme();
  const links = sections.flat();
  const current = links.find((link) => link.id === active);

  useEffect(() => store('sidebar-collapsed', collapsed), [collapsed]);
  useEffect(() => setMenuOpen(false), [active]);

  // ⌘K abre a paleta; "g + tecla" navega (o atalho de cada item do menu).
  useEffect(() => {
    let armed = 0;
    const down = (event) => {
      if ((event.metaKey || event.ctrlKey) && event.key.toLowerCase() === 'k') {
        event.preventDefault();
        onPalette();
        return;
      }
      if (isTyping(event.target) || event.metaKey || event.ctrlKey || event.altKey) return;
      if (event.key === 'g') {
        armed = Date.now();
        return;
      }
      if (Date.now() - armed > 1200) return;
      armed = 0;
      const hit = links.find((link) => link.shortcut === event.key.toLowerCase());
      if (hit) {
        event.preventDefault();
        onNavigate(hit.id);
      }
    };
    document.addEventListener('keydown', down);
    return () => document.removeEventListener('keydown', down);
  }, [links, onNavigate, onPalette]);

  const narrow = () => window.matchMedia(NARROW).matches;

  return (
    <div className={cx('shell', collapsed && 'sidebar-collapsed')}>
      <Sidebar
        sections={sections}
        active={active}
        onNavigate={onNavigate}
        local={local}
        open={menuOpen}
        onCollapse={() => (narrow() ? setMenuOpen(false) : setCollapsed(true))}
      />
      {menuOpen && <div className="overlay" style={{ zIndex: 45 }} onClick={() => setMenuOpen(false)} />}

      <header className="topbar">
        <IconButton label="Mostrar menu" className="menu-btn" onClick={() => (narrow() ? setMenuOpen(true) : setCollapsed(false))}>
          <PanelLeftOpen />
        </IconButton>
        <nav className="crumbs" aria-label="Trilha">
          <span>RailApp</span>
          <ChevronRight />
          <span className="cur">{current?.label}</span>
        </nav>
        {MOCK && <Badge tone="warn">mock</Badge>}
        <span className="rail-stream">
          <Status tone={stream === 'live' ? 'ok' : stream === 'connecting' ? 'warn' : 'danger'} pulse={stream === 'live'}>
            {stream === 'live' ? 'Ao vivo' : stream === 'connecting' ? 'Conectando' : 'Sem conexão'}
          </Status>
        </span>
        <IconButton label="Atualizar" onClick={onRefresh} className={refreshing ? 'is-spinning' : undefined}>
          <RefreshCw />
        </IconButton>
        <IconButton label="Buscar (⌘K)" onClick={onPalette}>
          <Search />
        </IconButton>
        <span className="hidden items-center gap-1 pr-1 md:inline-flex" aria-hidden>
          <Kbd>⌘</Kbd>
          <Kbd>K</Kbd>
        </span>
        <IconButton label={theme === 'dark' ? 'Tema claro' : 'Tema escuro'} onClick={toggleTheme}>
          {theme === 'dark' ? <Sun /> : <Moon />}
        </IconButton>
        <Notifications alerts={alerts} onNavigate={onNavigate} />
      </header>

      <main className="main">
        <div className={cx('main-panel', stage && 'stage')}>{children}</div>
      </main>
    </div>
  );
}
