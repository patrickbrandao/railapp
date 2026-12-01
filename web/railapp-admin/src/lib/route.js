import { useCallback, useSyncExternalStore } from 'react';

/* A tela atual mora no hash (#/topology): recarregar ou voltar no navegador mantém o lugar. */
const read = () => window.location.hash.replace(/^#\/?/, '').split('?')[0] || 'overview';

function subscribe(listener) {
  window.addEventListener('hashchange', listener);
  return () => window.removeEventListener('hashchange', listener);
}

export function useRoute() {
  const view = useSyncExternalStore(subscribe, read);
  const go = useCallback((next) => {
    window.location.hash = `/${next}`;
  }, []);
  return [view, go];
}

/** Preferência por navegador (nunca dado que precise ser confiável). */
export function stored(key, fallback) {
  try {
    const raw = localStorage.getItem(`railapp:${key}`);
    return raw == null ? fallback : JSON.parse(raw);
  } catch {
    return fallback;
  }
}
export function store(key, value) {
  try {
    localStorage.setItem(`railapp:${key}`, JSON.stringify(value));
  } catch {
    // storage bloqueado
  }
}
