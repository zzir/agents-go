import { Checkbox, FormControl } from '@primer/react';
import { api } from '@/lib/api';
import { useApi } from '@/lib/hooks';
import { LoadError } from '@/components/LoadError';

export function GuardrailChoices({ value: selected, onChange }: { value: string[]; onChange: (v: string[]) => void }) {
  const { data, error, reload } = useApi(api.guardrails.list, [], 'guardrails');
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
              onChange(next);
            }} />
            <FormControl.Label>{name}</FormControl.Label>
            {description && <FormControl.Caption>{description}</FormControl.Caption>}
          </FormControl>
        );
      })}
    </div>
  );
}
