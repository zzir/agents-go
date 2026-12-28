import { createContext, useContext, useState } from 'react';

// Only the destination tab is seeded. Subsequent changes belong to its list.
export const InitialSearch = createContext('');

export function usePanelSearch() {
  return useState(useContext(InitialSearch));
}
