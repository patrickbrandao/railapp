import { X } from 'lucide-react';
import { createContext, useCallback, useContext, useEffect, useId, useRef, useState } from 'react';
import { createPortal } from 'react-dom';

/* Primitivos do console: todo o visual é classe de CSS (base.css/shell.css);
   estes componentes só juntam as classes e cuidam do comportamento. */

export const cx = (...parts) => parts.filter(Boolean).join(' ');

export function Button({ children, variant = 'primary', size, className = '', ...props }) {
  return (
    <button type="button" {...props} className={cx('btn', `btn-${variant}`, size && `btn-${size}`, className)}>
      {children}
    </button>
  );
}

export function IconButton({ label, children, className, ...props }) {
  return (
    <button type="button" className={cx('icon-btn', className)} title={label} aria-label={label} {...props}>
      {children}
    </button>
  );
}

export function Panel({ children, className = '', title, icon, actions }) {
  return (
    <section className={cx('panel', className)}>
      {title && (
        <div className="panel-head mb-3">
          <h2 className="!mb-0">
            {icon}
            {title}
          </h2>
          {actions}
        </div>
      )}
      {children}
    </section>
  );
}

export function Field({ label, children, className }) {
  return (
    <label className={cx('block', className)}>
      <span className="label">{label}</span>
      {children}
    </label>
  );
}

export function Check({ label, checked, onChange }) {
  return (
    <label className="check">
      <input type="checkbox" checked={!!checked} onChange={(e) => onChange(e.target.checked)} />
      {label}
    </label>
  );
}

export function Badge({ tone = 'neutral', mono, title, children, className }) {
  return (
    <span className={cx('badge', tone !== 'neutral' && tone, mono && 'mono', className)} title={title}>
      {children}
    </span>
  );
}

export function Status({ tone, pulse, children, title }) {
  return (
    <span className={`status ${tone}`} title={title}>
      <span className={cx('dot', pulse && 'pulse')} />
      {children}
    </span>
  );
}

export const Kbd = ({ children }) => <kbd className="kbd">{children}</kbd>;

export function EmptyRow({ colSpan, children }) {
  return (
    <tr>
      <td colSpan={colSpan}>
        <p className="list-empty">{children}</p>
      </td>
    </tr>
  );
}

export function SearchBar({ value, onChange, placeholder = 'Buscar', width = 240 }) {
  return (
    <label className="search-bar" style={{ width }}>
      <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" aria-hidden>
        <circle cx="11" cy="11" r="7" />
        <path d="m20 20-3.5-3.5" />
      </svg>
      <input className="field" value={value} placeholder={placeholder} aria-label={placeholder} onChange={(e) => onChange(e.target.value)} />
    </label>
  );
}

export function Segmented({ items, value, onChange, label }) {
  return (
    <div className="segmented" role="tablist" aria-label={label}>
      {items.map((item) => (
        <button
          key={item.key}
          type="button"
          role="tab"
          aria-selected={value === item.key}
          className={value === item.key ? 'active' : ''}
          title={item.title}
          onClick={() => onChange(item.key)}
        >
          {item.icon}
          {item.label}
        </button>
      ))}
    </div>
  );
}

export function Tabs({ items, value, onChange, className }) {
  return (
    <div className={cx('tabs', className)} role="tablist">
      {items.map((item) => (
        <button
          key={item.key}
          type="button"
          role="tab"
          aria-selected={value === item.key}
          className={value === item.key ? 'active' : ''}
          onClick={() => onChange(item.key)}
        >
          {item.icon}
          {item.label}
          {item.count !== undefined && <span className="count">{item.count}</span>}
        </button>
      ))}
    </div>
  );
}

/** Lista de chave/valor; cada linha é [rótulo, valor, mono?]. Linhas sem valor somem. */
export function KeyValue({ rows }) {
  return (
    <dl className="kv">
      {rows
        .filter((row) => row && row[1] !== undefined && row[1] !== null && row[1] !== '')
        .map(([label, value, mono]) => (
          <div key={label} className="contents">
            <dt>{label}</dt>
            <dd className={mono ? 'mono' : undefined}>{value}</dd>
          </div>
        ))}
    </dl>
  );
}

/* ---- pilha de camadas do Esc: fecha só a de cima ---- */
const escapeStack = [];
if (typeof document !== 'undefined') {
  document.addEventListener('keydown', (event) => {
    if (event.key !== 'Escape' || event.defaultPrevented) return;
    const top = escapeStack[escapeStack.length - 1];
    if (!top) return;
    event.preventDefault();
    top.run();
  });
}

export function useEscapeLayer(active, onEscape) {
  const handler = useRef(onEscape);
  handler.current = onEscape;
  useEffect(() => {
    if (!active) return;
    const layer = { run: () => handler.current() };
    escapeStack.push(layer);
    return () => {
      const index = escapeStack.lastIndexOf(layer);
      if (index >= 0) escapeStack.splice(index, 1);
    };
  }, [active]);
}

export function useClickOutside(ref, onOutside, active = true) {
  useEffect(() => {
    if (!active) return;
    const handler = (event) => {
      if (ref.current && !ref.current.contains(event.target)) onOutside();
    };
    document.addEventListener('mousedown', handler);
    return () => document.removeEventListener('mousedown', handler);
  }, [ref, onOutside, active]);
  useEscapeLayer(active, onOutside);
}

/**
 * Gaveta à direita. `stage` = presa ao palco (canvas); sem ele, flutua sobre a página.
 * `head` vai logo abaixo do título (selos, abas) e não rola com o corpo.
 */
export function Drawer({ title, icon, onClose, children, stage, wide }) {
  useEscapeLayer(true, onClose);
  return (
    <aside className={cx('drawer', !stage && 'page-drawer', wide && 'wide')} aria-label={typeof title === 'string' ? title : undefined}>
      <div className="dh">
        {icon}
        <span className="t">{title}</span>
        <IconButton label="Fechar (Esc)" onClick={onClose}>
          <X />
        </IconButton>
      </div>
      <div className="db">{children}</div>
    </aside>
  );
}

export function DrawerSection({ title, children }) {
  return (
    <div className="sec">
      {title && <div className="eyebrow">{title}</div>}
      {children}
    </div>
  );
}

/* ---- modal e confirmação ---- */
export function Modal({ open, title, onClose, children, wide }) {
  const titleId = useId();
  useEscapeLayer(open, onClose);
  if (!open) return null;
  return createPortal(
    <>
      <div className="overlay" style={{ zIndex: 58 }} onClick={onClose} />
      <div
        className="modal"
        role="dialog"
        aria-modal="true"
        aria-labelledby={titleId}
        style={wide ? { width: 'min(640px, calc(100vw - 2rem))' } : undefined}
      >
        <h2 id={titleId}>{title}</h2>
        {children}
      </div>
    </>,
    document.body,
  );
}

const ConfirmContext = createContext(async () => true);
export const useConfirm = () => useContext(ConfirmContext);

export function ConfirmProvider({ children }) {
  const [pending, setPending] = useState(null);
  const confirm = useCallback((options) => new Promise((resolve) => setPending({ options, resolve })), []);
  const settle = useCallback(
    (ok) => {
      pending?.resolve(ok);
      setPending(null);
    },
    [pending],
  );
  useEscapeLayer(pending !== null, () => settle(false));

  return (
    <ConfirmContext.Provider value={confirm}>
      {children}
      {pending &&
        createPortal(
          <>
            <div className="overlay" style={{ zIndex: 62 }} onClick={() => settle(false)} />
            <div className="modal" role="dialog" aria-modal="true" aria-labelledby="confirm-title" style={{ zIndex: 63 }}>
              <h2 id="confirm-title">{pending.options.title}</h2>
              {pending.options.description && <p className="d">{pending.options.description}</p>}
              <div className="actions">
                <Button variant="ghost" onClick={() => settle(false)} autoFocus>
                  Cancelar
                </Button>
                <Button variant={pending.options.danger ? 'danger' : 'primary'} onClick={() => settle(true)}>
                  {pending.options.confirmLabel ?? 'Confirmar'}
                </Button>
              </div>
            </div>
          </>,
          document.body,
        )}
    </ConfirmContext.Provider>
  );
}
