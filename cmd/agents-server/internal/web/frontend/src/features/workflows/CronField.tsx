import { TextInput } from '@primer/react';
import { fc } from '@/lib/form';

const SCHEDULE_HINT = 'Five fields (0 9 * * 1-5), or @hourly / @daily / @every 30m (a minute at least). A tick missed while down runs once at startup.';

export function CronField({ value, timezone, onChange }: { value: string; timezone?: string; onChange: (value: string) => void }) {
  return fc('Schedule', <TextInput block value={value} placeholder="0 9 * * 1-5" onChange={e => onChange(e.target.value)} />,
    SCHEDULE_HINT + (timezone ? ` In server time (${timezone}) unless prefixed CRON_TZ=<zone>.` : ' In server time unless prefixed CRON_TZ=<zone>.'),
    { missing: !value.trim() });
}
