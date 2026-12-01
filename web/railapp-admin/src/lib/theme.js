import { useSyncExternalStore } from 'react';

/* O tema com UM estado para a página inteira (topbar, paleta e canvas leem o mesmo valor). */
const KEY = 'railapp:theme';
const listeners = new Set();
let current = null;

const read = () => (document.documentElement.getAttribute('data-theme') === 'light' ? 'light' : 'dark');
const get = () => (current ??= read());

export function setTheme(theme) {
  current = theme;
  const root = document.documentElement;
  root.setAttribute('data-theme', theme);
  root.style.colorScheme = theme;
  try {
    localStorage.setItem(KEY, theme);
  } catch {
    // storage bloqueado: vale só nesta sessão
  }
  for (const listener of listeners) listener();
}

export const toggleTheme = () => setTheme(get() === 'dark' ? 'light' : 'dark');

function subscribe(listener) {
  listeners.add(listener);
  return () => listeners.delete(listener);
}

export const useTheme = () => [useSyncExternalStore(subscribe, get), toggleTheme];
