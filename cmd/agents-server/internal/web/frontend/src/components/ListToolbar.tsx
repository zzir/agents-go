import type { ReactNode, Ref } from 'react';
import { TextInput } from '@primer/react';
import { SearchIcon } from '@primer/octicons-react';

export interface ListSearch {
  value: string;
  onChange: (value: string) => void;
  placeholder: string;
}

export function ListToolbar({ search, inputRef, children }: {
  search?: ListSearch;
  inputRef?: Ref<HTMLInputElement>;
  children?: ReactNode;
}) {
  return (
    <div className="list-toolbar">
      {search && (
        <TextInput ref={inputRef} className="list-toolbar-search" size="small" leadingVisual={SearchIcon}
          placeholder={search.placeholder} aria-label={search.placeholder}
          value={search.value} onChange={e => search.onChange(e.target.value)} />
      )}
      {children && <div className="list-toolbar-actions">{children}</div>}
    </div>
  );
}
