import { useEffect, useState } from 'react';
import { shortcut } from './commands';

export function useCommands() {
  const [view, setView] = useState<'search' | 'help' | null>(null);
  useEffect(() => {
    const handle = (e: KeyboardEvent) => {
      const next = shortcut(e);
      if (!next || document.querySelector('[aria-modal="true"], [role="menu"], [role="dialog"]')) return;
      e.preventDefault();
      setView(next);
    };
    window.addEventListener('keydown', handle);
    return () => window.removeEventListener('keydown', handle);
  }, []);
  return { view, setView };
}
