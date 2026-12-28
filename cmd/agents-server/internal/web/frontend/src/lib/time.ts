// Local-time renderings of an RFC 3339 stamp; '' for none or unparseable.

function parse(iso: string | undefined): Date | null {
  if (!iso) return null;
  const d = new Date(iso);
  return isNaN(d.getTime()) ? null : d;
}

// formatTime is the one date-time format every list and label uses: "Sep 1,
// 07:19" (short) or "Sep 1, 07:19:42" (long) in the viewer's locale, the year
// only when not current.
export function formatTime(iso: string, style: 'short' | 'long' = 'short'): string {
  const d = parse(iso);
  if (!d) return '';
  const opts: Intl.DateTimeFormatOptions = {
    month: 'short', day: 'numeric', hour: '2-digit', minute: '2-digit', hourCycle: 'h23',
  };
  if (style === 'long') opts.second = '2-digit';
  if (d.getFullYear() !== new Date().getFullYear()) opts.year = 'numeric';
  return d.toLocaleString(undefined, opts);
}

// fmtDuration renders a millisecond span as a compact duration (0.9s, 12.3s,
// 4m32s, 1h03m); under a minute it keeps a decimal.
export function fmtDuration(ms: number): string {
  if (!isFinite(ms) || ms < 0) return '';
  if (ms < 59_950) return (ms / 1000).toFixed(1) + 's';
  const s = Math.floor(ms / 1000);
  const m = Math.floor(s / 60);
  if (m < 60) return m + 'm' + String(s % 60).padStart(2, '0') + 's';
  return Math.floor(m / 60) + 'h' + String(m % 60).padStart(2, '0') + 'm';
}
