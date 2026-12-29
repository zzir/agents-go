import { memo } from 'react';
import { IconButton } from '@primer/react';
import { CheckIcon, CopyIcon } from '@primer/octicons-react';
import { useCopy } from '@/lib/hooks';

export const MessageCopyButton = memo(function MessageCopyButton({ text }: { text: string }) {
  const { copied, copy } = useCopy();
  return (
    <IconButton
      icon={copied ? CheckIcon : CopyIcon}
      variant="invisible"
      size="small"
      aria-label={copied ? 'Copied!' : 'Copy'}
      onClick={() => void copy(text)}
      style={copied ? { color: 'var(--fgColor-success)' } : undefined}
    />
  );
});
