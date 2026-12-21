import { useEffect, useId, useRef, useState, type KeyboardEvent } from 'react';
import { ActionList, FormControl, TextInput } from '@primer/react';
import { ChevronDownIcon } from '@primer/octicons-react';
import { api } from '@/lib/api';
import { useApi } from '@/lib/hooks';
import type { ProviderModel } from './AgentConfigPanel';
import './model-picker.css';

interface ModelPickerProps {
  providerId: string;
  value: string;
  onChange: (name: string, model?: ProviderModel) => void;
}

// A typed ID is always valid input, even when this provider can't list models.
// Focusing an existing value shows the full catalog until the user starts typing.
export function ModelPicker({ providerId, value, onChange }: ModelPickerProps) {
  const { data, loading } = useApi<ProviderModel[]>(
    () => providerId ? (api.providers.models(providerId) as Promise<ProviderModel[]>).catch(() => []) : Promise.resolve([]),
    [providerId], providerId ? 'provider-models:' + providerId : undefined);
  const models = data ?? [];
  const listId = useId();
  const input = useRef<HTMLInputElement>(null);
  const [query, setQuery] = useState<string | null>(null);
  const [active, setActive] = useState(-1);
  const filter = query?.trim().toLowerCase();
  const matches = filter ? models.filter(m =>
    m.id.toLowerCase().includes(filter) || m.display_name?.toLowerCase().includes(filter)) : models;
  const open = query !== null && matches.length > 0;
  const activeId = open && matches[active] ? `${listId}-${active}` : undefined;
  useEffect(() => {
    if (activeId) document.getElementById(activeId)?.scrollIntoView?.({ block: 'nearest' });
  }, [activeId]);

  function search(text: string | null) {
    setQuery(text);
    setActive(-1);
  }
  function pick(model: ProviderModel) {
    onChange(model.id, model);
    search(null);
    // A list click, unlike typing, doesn't send UnsavedForm an input event.
    input.current?.dispatchEvent(new Event('input', { bubbles: true }));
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
      search(null);
    }
  }

  return (
    <div className="agent-model-picker">
      <FormControl required>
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
            onChange(name, models.find(m => m.id === name));
          }}
          trailingAction={models.length ? <TextInput.Action icon={ChevronDownIcon} aria-label={open && !query ? 'Hide models' : 'Show all models'}
            tabIndex={-1} onMouseDown={e => e.preventDefault()}
            onClick={() => {
              input.current?.focus();
              search(open && !query ? null : '');
            }} /> : undefined} />
        {providerId && !loading && !models.length && (
          <FormControl.Caption>Use the model ID from your provider.</FormControl.Caption>
        )}
      </FormControl>
      {open && (
        <div className="agent-model-options" onMouseDown={e => e.preventDefault()}>
          <ActionList id={listId} role="listbox" aria-label="Models" selectionVariant="single" disableFocusZone>
            {matches.map((m, i) => (
              <ActionList.Item key={m.id} id={`${listId}-${i}`} role="option" tabIndex={-1}
                active={i === active} selected={m.id === value} onSelect={() => pick(m)}>
                {m.display_name || m.id}
                {m.display_name && m.display_name !== m.id && (
                  <ActionList.Description variant="block">{m.id}</ActionList.Description>
                )}
              </ActionList.Item>
            ))}
          </ActionList>
        </div>
      )}
    </div>
  );
}
