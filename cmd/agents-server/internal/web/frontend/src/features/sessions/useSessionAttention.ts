import { useEffect, useMemo, useRef, useState } from 'react';
import { api } from '@/lib/api';
import { useApi } from '@/lib/hooks';
import { attentionMessage, countWaiting, notifyAttention, waitingTitle } from '@/lib/attention';
import type { SessionStatus } from '@/lib/protocol';

interface Row {
  id: string;
  name: string;
  status?: SessionStatus;
}

// The rail and the page title share the attention list, independent of the
// sidebar's current search, scope or page (invariant 86).
export function useSessionAttention(announced: Record<string, SessionStatus>) {
  const { data: rows, loading, reload } = useApi(() => api.sessions.list({ attention: true }) as Promise<Row[]>, [], 'sessions:attention');

  const waiting = useMemo(() => countWaiting(rows, announced), [rows, announced]);
  useEffect(() => { document.title = waitingTitle(waiting); }, [waiting]);
  useEffect(() => () => { document.title = waitingTitle(0); }, []);

  // Check visibility and recover the name once on entering an alert status.
  // A status arriving during a read may be newer than its response.
  const checked = useRef<Record<string, SessionStatus>>({});
  useEffect(() => {
    if (!rows || loading) return;
    const previous = checked.current;
    checked.current = announced;
    if (Object.entries(announced).some(([id, status]) =>
      (status === 'requires_action' || status === 'failed') && previous[id] !== status && !rows.some(r => r.id === id),
    )) void reload();
  }, [announced, rows, loading, reload]);

  // What each row showed last (the announced status over the row's own); the
  // first list is never news, a row entering requires_action or failed after it is.
  const lastRef = useRef<Record<string, SessionStatus> | null>(null);
  const [spoken, setSpoken] = useState('');
  useEffect(() => {
    if (!rows) return;
    const now: Record<string, SessionStatus> = {};
    for (const r of rows) {
      const st = announced[r.id] ?? r.status;
      if (st) now[r.id] = st;
    }
    const last = lastRef.current;
    lastRef.current = now;
    if (!last) return;
    let moved = false;
    let said = '';
    for (const r of rows) {
      const next = now[r.id];
      if (!next || last[r.id] === next) continue;
      moved = true;
      const message = attentionMessage(r.name, last[r.id], next);
      if (!message) continue;
      said = message;
      notifyAttention(message, r.id);
    }
    // Emptied when conversations move on with nothing to say, so the same
    // line is spoken again the next time it applies.
    if (moved) setSpoken(said);
  }, [announced, rows]);

  return { waiting, spoken };
}
