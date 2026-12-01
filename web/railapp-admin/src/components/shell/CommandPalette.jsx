import { Command } from 'cmdk';
import { Kbd } from '../ui';

/**
 * A paleta (⌘K): telas ("Ir para"), registros da malha (servidores, vlinks,
 * túneis) e ações. A filtragem é a do cmdk, pelo `value` de cada item.
 */
export function CommandPalette({ open, onClose, groups }) {
  const run = (action) => {
    onClose();
    void action();
  };
  return (
    <Command.Dialog
      open={open}
      onOpenChange={(next) => {
        if (!next) onClose();
      }}
      label="Buscar"
      loop
      overlayClassName="overlay"
      contentClassName="palette"
    >
      <Command.Input placeholder="Buscar" autoFocus />
      <div className="trail">
        <span className="hint-k">
          <span>
            <Kbd>↑↓</Kbd> navegar
          </span>
          <span>
            <Kbd>↵</Kbd> abrir
          </span>
          <span>
            <Kbd>esc</Kbd> fechar
          </span>
        </span>
      </div>
      <Command.List>
        <Command.Empty>Nada encontrado</Command.Empty>
        {groups.map((group) => (
          <Command.Group key={group.heading} heading={group.heading}>
            {group.items.map((item) => (
              <Command.Item key={item.id} value={`${item.label} ${item.sub ?? ''} ${item.id}`} onSelect={() => run(item.run)}>
                {item.icon}
                <span className="lbl">{item.label}</span>
                {item.sub && <span className="sub">{item.sub}</span>}
                {item.shortcut && (
                  <span className="sc">
                    <Kbd>g</Kbd>
                    <Kbd>{item.shortcut}</Kbd>
                  </span>
                )}
              </Command.Item>
            ))}
          </Command.Group>
        ))}
      </Command.List>
    </Command.Dialog>
  );
}
