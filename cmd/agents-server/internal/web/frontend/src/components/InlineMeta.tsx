import { Children, type ComponentPropsWithoutRef } from 'react';
import './inline-meta.css';

type InlineMetaProps = ComponentPropsWithoutRef<'span'> & {
  as?: 'span' | 'div';
  mode?: 'gap' | 'dot' | 'stack';
};

// Pass each field as a child. Only short, single-line pairs need a separator.
export function InlineMeta({ as: Tag = 'span', mode = 'gap', className = '', children, ...props }: InlineMetaProps) {
  let hasField = false;
  const fields = Children.map(children, field => {
    if (field == null || (typeof field === 'string' && !field.trim())) return null;
    const separator = hasField && mode === 'dot';
    hasField = true;
    return <>
      {separator && <span className="inline-meta-dot-separator" aria-hidden="true"> · </span>}
      {typeof field === 'string' || typeof field === 'number' ? <span>{field}</span> : field}
    </>;
  });
  if (!fields?.length) return null;
  return <Tag className={`inline-meta inline-meta-${mode} ${className}`.trimEnd()} {...props}>{fields}</Tag>;
}
