import { useState, type ReactNode } from 'react';
import { UnsavedForm } from './UnsavedForm';

/** Resource editors mount once per draft. Compare only editable values so a
 * button selection counts, reverting clears the flag and disclosures don't. */
export function SettingsForm({ draft, children }: { draft: object | string; children: ReactNode }) {
  const current = typeof draft === 'string' ? draft : JSON.stringify(draft);
  const [initial] = useState(current);
  return <UnsavedForm className="settings-form" dirty={current !== initial}>{children}</UnsavedForm>;
}
