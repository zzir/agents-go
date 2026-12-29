const stylesheets = new Map<string, Promise<boolean>>();

// Vite remembers failed CSS imports. A fresh link gives retries a real load event.
export function loadStylesheet(url: string): Promise<boolean> {
  const existing = stylesheets.get(url);
  if (existing) return existing;
  const loaded = new Promise<boolean>(resolve => {
    const link = document.createElement('link');
    link.rel = 'stylesheet';
    link.href = url;
    link.onload = () => resolve(true);
    link.onerror = () => {
      stylesheets.delete(url);
      link.remove();
      resolve(false);
    };
    document.head.append(link);
  });
  stylesheets.set(url, loaded);
  return loaded;
}
