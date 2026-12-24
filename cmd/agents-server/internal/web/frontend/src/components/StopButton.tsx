import { IconButton } from '@primer/react';
import { SquareCircleIcon } from '@primer/octicons-react';

interface StopButtonProps {
  label: string;
  onClick: () => void;
  disabled?: boolean;
  className?: string;
}

export function StopButton({ label, onClick, disabled, className }: StopButtonProps) {
  return (
    <IconButton icon={SquareCircleIcon} variant="invisible" size="small" aria-label={label}
      tooltipDirection="sw" className={className} disabled={disabled} onClick={onClick}
      style={{ color: 'var(--fgColor-danger)' }} />
  );
}
