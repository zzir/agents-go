// Explain why a list is empty (invariant 74).
// Use the toolbar's exact label when explaining how to create the first item.
export function listEmpty(opts: {
  // Plural noun as the list titles it ("agents", "MCP servers").
  noun: string;
  addLabel: string;
  total: number;
  query: string;
  mine: boolean;
  // What the thing is, for a list with nothing in it yet.
  hint: string;
  addHint?: string;
}): { noun: string; addLabel: string; empty: string; emptyHint?: string; emptyReason?: 'search' | 'mine' } {
  const { noun, addLabel, total, query, mine, hint, addHint = `Select ${addLabel} to get started.` } = opts;
  const labels = { noun, addLabel };
  if (total === 0) return { ...labels, empty: `No ${noun} yet.`, emptyHint: addHint ? `${hint} ${addHint}` : hint };
  const q = query.trim();
  if (q) return { ...labels, emptyReason: 'search', empty: `No matching ${noun}`, emptyHint: 'Try another search or clear the search field.' };
  if (mine) return { ...labels, emptyReason: 'mine', empty: `None of the ${noun} are yours.`, emptyHint: `Switch to All to see every member’s ${noun}.` };
  return { ...labels, empty: `No ${noun} to show.` };
}
