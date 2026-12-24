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

// The rail and the page title share the full list, independent of the
// sidebar's current search, scope or page (invariant 86).
export function useSessionAttention(announced: Record<string, SessionStatus>) {
  const { data: rows, reload } = useApi(() => api.sessions.list() as Promise<Row[]>, [], 'sessions');

  const waiting = useMemo(() => countWaiting(rows, announced), [rows, announced]);
  useEffect(() => { document.title = waitingTitle(waiting); }, [waiting]);
  useEffect(() => () => { document.title = waitingTitle(0); }, []);

  // A status announced for a conversation the list does not hold (made in
  // another tab): relist once, so it is counted and named.
  const askedRef = useRef<Set<string>>(new Set());
  useEffect(() => {
    if (!rows) return;
    const unknown = Object.keys(announced).filter(id => !askedRef.current.has(id) && !rows.some(r => r.id === id));
    if (unknown.length === 0) return;
    for (const id of unknown) askedRef.current.add(id);
    reload();
  }, [announced, rows, reload]);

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
