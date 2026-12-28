import type { ReactNode, RefObject } from 'react';
import { TextInput } from '@primer/react';
import { SearchIcon, XIcon } from '@primer/octicons-react';

export interface ListSearch {
  value: string;
  onChange: (value: string) => void;
  placeholder: string;
}

export function ListToolbar({ search, inputRef, children }: {
  search?: ListSearch;
  inputRef: RefObject<HTMLInputElement | null>;
  children?: ReactNode;
}) {
  function clear() {
    search?.onChange('');
    inputRef.current?.focus();
  }
  return (
    <div className="list-toolbar">
      {search && (
        <TextInput ref={inputRef} className="list-toolbar-search mobile-actions" size="small" leadingVisual={SearchIcon}
          placeholder={search.placeholder} aria-label={search.placeholder}
          value={search.value} onChange={e => search.onChange(e.target.value)}
          onKeyDown={e => {
            if (e.key !== 'Escape' || !search.value || e.nativeEvent.isComposing) return;
            e.preventDefault();
            e.stopPropagation();
            clear();
          }}
          trailingAction={search.value ? <TextInput.Action aria-label="Clear search field" icon={XIcon} onClick={clear} /> : undefined}
        />
      )}
      {children && <div className="list-toolbar-actions">{children}</div>}
    </div>
  );
}
