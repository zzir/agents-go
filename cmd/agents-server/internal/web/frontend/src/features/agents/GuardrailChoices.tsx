import { Checkbox, FormControl } from '@primer/react';
import { api } from '@/lib/api';
import { useApi } from '@/lib/hooks';
import { LoadError } from '@/components/LoadError';

// The JSON draft stays authoritative. Don't normalize custom values just
// because someone opened the picker or a rule has since been removed.
function names(value: string): string[] | null {
  if (!value.trim()) return [];
  try {
    const list: unknown = JSON.parse(value);
    if (Array.isArray(list) && list.every(name => typeof name === 'string')) return list;
  } catch { /* The JSON field reports syntax errors. */ }
  return null;
}

export function GuardrailChoices({ value, onChange }: { value: string; onChange: (v: string) => void }) {
  const { data, error, reload } = useApi(api.guardrails.list, [], 'guardrails');
  const selected = names(value);
  if (!selected) return <div className="agent-setting-warning">Edit the JSON to enter a list of guardrail names.</div>;
  if (error) return <LoadError what="guardrails" error={error} onRetry={reload} />;
  if (!data) return <span className="FormControl-caption">Loading guardrails…</span>;
  const available = new Map(data.flatMap(rule => rule.name ? [[rule.name, rule.description] as const] : []));
  const all = new Set([...available.keys(), ...selected]);
  return (
    <div className="form-checkbox-group" role="group" aria-label="Guardrails">
      {[...all].map(name => {
        const checked = selected.includes(name);
        const description = available.has(name) ? available.get(name) : 'Unavailable. Kept until you remove it.';
        return (
          <FormControl key={name}>
            <Checkbox checked={checked} onChange={() => {
              const next = checked ? selected.filter(item => item !== name) : [...selected, name];
              onChange(next.length ? JSON.stringify(next) : '');
            }} />
            <FormControl.Label>{name}</FormControl.Label>
            {description && <FormControl.Caption>{description}</FormControl.Caption>}
          </FormControl>
        );
      })}
    </div>
  );
}
