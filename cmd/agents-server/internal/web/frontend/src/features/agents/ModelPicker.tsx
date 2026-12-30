import { useEffect, useId, useRef, useState, type KeyboardEvent } from 'react';
import { ActionList, FormControl, TextInput } from '@primer/react';
import { ChevronDownIcon } from '@primer/octicons-react';
import { api } from '@/lib/api';
import { useApi } from '@/lib/hooks';
import { LoadError } from '@/components/LoadError';
import './model-picker.css';

interface ModelPickerProps {
  providerId: string;
  manual?: boolean;
  value: string;
  onChange: (name: string) => void;
}

// A typed ID is always valid input, even when this provider can't list models.
// Focusing an existing value shows the full catalog until the user starts typing.
export function ModelPicker({ providerId, value, onChange, manual }: ModelPickerProps) {
  const catalog = providerId && !manual;
  const { data, loading, error, reload } = useApi(!catalog ? null : async () => {
    const models = await api.providers.models(providerId);
    return models.flatMap(m => m.id ? [m.id] : []);
  }, [providerId], catalog ? 'provider-models:' + providerId : undefined);
  const models = data ?? [];
  const listId = useId();
  const input = useRef<HTMLInputElement>(null);
  const [query, setQuery] = useState<string | null>(null);
  const [active, setActive] = useState(-1);
  const filter = query?.trim().toLowerCase();
  const matches = filter ? models.filter(id => id.toLowerCase().includes(filter)) : models;
  const open = query !== null && matches.length > 0;
  const activeId = open && matches[active] ? `${listId}-${active}` : undefined;
  useEffect(() => {
    if (activeId) document.getElementById(activeId)?.scrollIntoView?.({ block: 'nearest' });
  }, [activeId]);

  function search(text: string | null) {
    setQuery(text);
    setActive(-1);
  }
  function pick(model: string) {
    onChange(model);
    search(null);
  }
  function navigate(e: KeyboardEvent<HTMLInputElement>) {
    if (e.nativeEvent.isComposing || !models.length) return;
    if (e.key === 'ArrowDown' || e.key === 'ArrowUp') {
      e.preventDefault();
      if (!open) setQuery('');
      const n = open ? matches.length : models.length;
      setActive(e.key === 'ArrowDown' ? (active + 1) % n : active <= 0 ? n - 1 : active - 1);
    } else if (open && e.key === 'Enter' && matches[active]) {
      e.preventDefault();
      pick(matches[active]);
    } else if (open && e.key === 'Escape') {
      e.preventDefault();
      e.stopPropagation();
      search(null);
    }
  }

  return (
    <div className="agent-model-picker">
      <FormControl required className={!value.trim() ? 'form-field-invalid' : undefined}>
        <FormControl.Label>Model</FormControl.Label>
        <TextInput ref={input} name="model" block value={value} autoComplete="off" spellCheck={false}
          placeholder={models.length ? 'Search or enter a model ID' : 'Enter a model ID'}
          loading={!!providerId && loading} loaderText="Loading models"
          role={models.length ? 'combobox' : undefined}
          aria-autocomplete={models.length ? 'list' : undefined} aria-expanded={models.length ? open : undefined}
          aria-controls={open ? listId : undefined} aria-activedescendant={activeId}
          onFocus={() => search('')} onClick={() => { if (!open) search(''); }} onBlur={() => search(null)}
          onKeyDown={navigate}
          onChange={e => {
            const name = e.target.value;
            search(name);
            onChange(name);
          }}
          trailingAction={models.length ? <TextInput.Action icon={ChevronDownIcon} aria-label={open && !query ? 'Hide models' : 'Show all models'}
            tabIndex={-1} onMouseDown={e => e.preventDefault()}
            onClick={() => {
              input.current?.focus();
              search(open && !query ? null : '');
            }} /> : undefined} />
        {providerId && !error && !loading && !models.length && (
          <FormControl.Caption>Use the model ID from your provider.</FormControl.Caption>
        )}
      </FormControl>
      {error && <LoadError what="models" error={error + ' You can still enter a model ID manually.'} onRetry={reload} />}
      {open && (
        <div className="agent-model-options" onMouseDown={e => e.preventDefault()}>
          <ActionList id={listId} role="listbox" aria-label="Models" selectionVariant="single" disableFocusZone>
            {matches.map((id, i) => (
              <ActionList.Item key={id} id={`${listId}-${i}`} role="option" tabIndex={-1}
                active={i === active} selected={id === value} onSelect={() => pick(id)}>
                {id}
              </ActionList.Item>
            ))}
          </ActionList>
        </div>
      )}
    </div>
  );
}
