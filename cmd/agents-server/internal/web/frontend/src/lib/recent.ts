// Keep only IDs. Resolve labels from the signed-in user's current catalogs.
export function recentKeys(userId: string): string[] {
  try {
    const keys: unknown = JSON.parse(localStorage.getItem('recent.' + userId) || '[]');
    return Array.isArray(keys) ? [...new Set(keys.filter(k => typeof k === 'string'))].slice(0, 5) : [];
  } catch {
    return [];
  }
}

export function remember(userId: string, kind: 'agent' | 'workspace' | 'workflow' | 'session', id: string) {
  if (!userId || !id) return;
  const key = kind + ':' + id;
  const next = [key, ...recentKeys(userId).filter(k => k !== key)].slice(0, 5);
  try {
    localStorage.setItem('recent.' + userId, JSON.stringify(next));
  } catch {
    // Navigation still works without browser storage.
  }
}
