import { IconButton } from '@primer/react';
import { CheckIcon, CopyIcon } from '@primer/octicons-react';
import { useCopy } from '@/lib/hooks';

type Field = [label: string, value: string | number | undefined | null, format?: 'id' | 'code'];

// Only pass non-secret identifiers here. Copy the full value even
// when a long execution ID is shortened on screen.
export function IMMetadata({ fields }: { fields: Field[] }) {
  const { copy, copied } = useCopy();
  return (
    <dl className="im-metadata">
      {fields.map(([label, value, format]) => {
        if (value == null || value === '') return null;
        const text = String(value);
        const short = format === 'id' && text.length > 24 ? text.slice(0, 8) + '…' + text.slice(-6) : text;
        return (
          <div key={label}>
            <dt>{label}</dt>
            <dd>
              {format ? <code title={text}>{short}</code> : text}
              {format && <IconButton size="small" variant="invisible" icon={copied === label ? CheckIcon : CopyIcon}
                aria-label={copied === label ? 'Copied ' + label : 'Copy ' + label} onClick={() => void copy(text, label)} />}
            </dd>
          </div>
        );
      })}
    </dl>
  );
}
