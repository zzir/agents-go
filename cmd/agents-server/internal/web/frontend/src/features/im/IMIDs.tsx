import { useState } from 'react';
import { TextInputWithTokens } from '@primer/react';
import { isComposing } from '@/lib/keyboard';

export function slackIDs(text: string) {
  return [...new Set(text.split(/[\s,]+/).filter(Boolean))];
}

// Keep the in-progress ID in the form value too. Saving and navigating
// away both need to see the edit before the input has blurred.
export function IMIDs({ id, value, onChange, label, placeholder }: {
  id?: string; value: string; onChange: (value: string) => void; label: string; placeholder: string;
}) {
  const [editing, setEditing] = useState('');
  const draft = value.endsWith(editing) ? editing : '';
  const ids = slackIDs(value.slice(0, value.length - draft.length));
  const update = (tokens: string[], text = '') => {
    setEditing(text);
    onChange([...tokens, text].filter(Boolean).join(', '));
  };
  const commit = (text: string) => update(slackIDs([...ids, text].join(' ')));
  return (
    <TextInputWithTokens
      block size="large" id={id} aria-label={label} aria-describedby={id && id + '-caption'} autoComplete="off" spellCheck={false}
      placeholder={ids.length ? undefined : placeholder}
      tokens={ids.map(text => ({ id: text, text }))}
      onTokenRemove={id => update(ids.filter(text => text !== id), draft)}
      value={draft}
      onChange={e => {
        const text = e.target.value;
        if (!(e.nativeEvent as InputEvent).isComposing && /[\s,]/.test(text)) commit(text);
        else update(ids, text);
      }}
      onKeyDown={e => {
        if (isComposing(e.nativeEvent)) return;
        if (e.key === 'Enter' || e.key === ',' || e.key === ' ') {
          e.preventDefault();
          commit(draft);
        }
      }}
      onPaste={e => {
        // A single-line input would silently concatenate newline-separated IDs.
        const text = e.clipboardData.getData('text/plain');
        if (!/[\s,]/.test(text)) return;
        e.preventDefault();
        const { selectionStart, selectionEnd } = e.currentTarget;
        commit([draft.slice(0, selectionStart ?? draft.length), text, draft.slice(selectionEnd ?? draft.length)].join(' '));
      }}
      onBlur={() => { if (draft) commit(draft); }}
    />
  );
}
