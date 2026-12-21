import { useRef, useState, type KeyboardEvent } from 'react';
import { Dialog } from '@primer/react';
import { CheckCircleFillIcon, PencilIcon } from '@primer/octicons-react';
import { AgentAvatar } from '@/components/AgentAvatar';
import { AVATARS } from '@/lib/avatars';
import './avatar-picker.css';

const choices = [{ path: '', label: 'Use initial' }, ...AVATARS];

// Move focus through the actual rows, including after a resize. Only a
// click or Enter/Space changes the draft. Escape keeps the current avatar.
function navigate(event: KeyboardEvent<HTMLDivElement>, index: number) {
  const grid = event.currentTarget;
  let next = index;
  switch (event.key) {
    case 'Home': next = 0; break;
    case 'End': next = choices.length - 1; break;
    case 'ArrowLeft': next--; break;
    case 'ArrowRight': next++; break;
    case 'ArrowUp':
    case 'ArrowDown': {
      const columns = getComputedStyle(grid).gridTemplateColumns.split(' ').length;
      next += event.key === 'ArrowUp' ? -columns : columns;
      break;
    }
    default: return;
  }
  event.preventDefault();
  (grid.children[next] as HTMLButtonElement | undefined)?.focus();
}

export function AvatarPicker({ name, value, onChange }: { name: string; value: string; onChange: (path: string) => void }) {
  const trigger = useRef<HTMLButtonElement>(null);
  const active = useRef<HTMLButtonElement>(null);
  const [cursor, setCursor] = useState<number | null>(null);
  const selected = choices.findIndex(a => a.path === value);
  const pick = (path: string) => {
    if (path !== value) {
      onChange(path);
      // A button click alone doesn't mark the surrounding UnsavedForm dirty.
      trigger.current?.dispatchEvent(new Event('input', { bubbles: true }));
    }
    setCursor(null);
  };
  return (
    <>
      <button type="button" ref={trigger} className="avatar-picker-anchor"
        aria-label="Choose avatar" aria-haspopup="dialog" aria-expanded={cursor !== null}
        title={value ? choices[selected]?.label : 'Choose avatar'}
        onClick={() => setCursor(Math.max(0, selected))}>
        <AgentAvatar name={name} avatar={value} size={80} />
        <span className="avatar-picker-edit" aria-hidden><PencilIcon size={14} /></span>
      </button>
      {cursor !== null && (
        <Dialog title="Choose avatar" width={720} position={{ narrow: 'fullscreen', regular: 'center' }}
          initialFocusRef={active} returnFocusRef={trigger} onClose={() => setCursor(null)}>
          <div className="avatar-grid" role="listbox" aria-label="Built-in avatars" onKeyDown={e => navigate(e, cursor)}>
            {choices.map(({ path, label }, i) => (
              <button key={path} type="button" className="avatar-grid-cell" role="option"
                aria-selected={selected === i} ref={cursor === i ? active : undefined}
                tabIndex={cursor === i ? 0 : -1} onFocus={() => setCursor(i)} onClick={() => pick(path)}>
                <AgentAvatar name={path ? label : name} avatar={path} size="fill" />
                <span className="avatar-grid-label">{label}</span>
                {selected === i && <CheckCircleFillIcon className="avatar-grid-check" size={20} />}
              </button>
            ))}
          </div>
        </Dialog>
      )}
    </>
  );
}
