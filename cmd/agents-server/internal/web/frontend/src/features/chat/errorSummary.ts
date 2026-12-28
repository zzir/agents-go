// Keep diagnostic blocks out of tooltips. The expanded view retains the original.
function errorSummary(message: string): string {
  const text = message.trim();
  const firstLine = text.match(/^.{0,96}/u)![0].trimEnd();
  return firstLine.length === text.length || /[.!?。！？…]$/u.test(firstLine) ? firstLine : firstLine + '…';
}

export function diagnosticTooltip(message?: string) {
  return {
    text: message ? errorSummary(message) : '',
    type: 'description', direction: 'n', delay: 'medium', className: 'diagnostic-tooltip',
  } as const;
}
