import { useState } from 'react';
import { Select, Stack, TextInput } from '@primer/react';
import { CronField } from '@/features/workflows/CronField';
import { fc } from '@/lib/form';

const choices = { hourly: 'Every hour', daily: 'Daily', weekly: 'Weekly', monthly: 'Monthly', custom: 'Custom cron' };
const weekdays = ['Sunday', 'Monday', 'Tuesday', 'Wednesday', 'Thursday', 'Friday', 'Saturday'];
type Frequency = keyof typeof choices;
type Timing = { frequency: Frequency; time: string; weekday: number; day: number; prefix: string; custom?: string };
const pad = (n: number) => String(n).padStart(2, '0');
const zonePrefix = (value: string) => /^(?:CRON_)?TZ=\S+ +/.exec(value)?.[0] ?? '';

function cron(t: Timing) {
  const [h, m] = t.time.split(':').map(Number);
  if (t.frequency === 'hourly') return t.prefix + (m || 0) + ' * * * *';
  if (!t.time) return '';
  const day = t.frequency === 'monthly' ? t.day : '*';
  const weekday = t.frequency === 'weekly' ? t.weekday : '*';
  return t.prefix + [m, h, day, '*', weekday].join(' ');
}

// Offer a preset only if it reproduces the original rule exactly. In particular
// @every is relative to activation, not a wall clock time.
function readTiming(value: string): Timing {
  const prefix = zonePrefix(value);
  const [m, h, day, , weekday] = value.slice(prefix.length).split(' ');
  const t: Timing = {
    frequency: h === '*' ? 'hourly' : day !== '*' ? 'monthly' : weekday !== '*' ? 'weekly' : 'daily',
    time: pad(h === '*' ? 9 : Number(h)) + ':' + pad(Number(m)),
    weekday: weekday === '*' ? 1 : Number(weekday), day: day === '*' ? 1 : Number(day), prefix,
  };
  if (/^([01]\d|2[0-3]):[0-5]\d$/.test(t.time) && weekdays[t.weekday] && Number.isInteger(t.day)
    && t.day >= 1 && t.day <= 31 && cron(t) === value) return t;
  return { frequency: 'custom', time: '09:00', weekday: 1, day: 1, prefix, custom: value };
}

export function IMFrequency({ value, timezone, onChange }: {
  value: string; timezone?: string; onChange: (value: string) => void;
}) {
  const [timing, setTiming] = useState(() => readTiming(value));
  const { frequency, time, weekday, day, prefix } = timing;
  const zone = prefix.split('=')[1]?.trim() || timezone || 'Server time';
  const change = (patch: Partial<Timing>) => {
    const next = { ...timing, ...patch };
    setTiming(next);
    // Keep a hand-written expression while trying presets. Otherwise show the
    // current preset's expression on entry to the custom editor.
    onChange(next.frequency === 'custom' ? next.custom ?? value : cron(next));
  };
  return (
    <>
      <Stack className="im-frequency" direction={{ narrow: 'vertical', regular: 'horizontal' }} gap="normal" wrap="wrap">
        {fc('Frequency', <Select block value={frequency} onChange={e => change({ frequency: e.target.value as Frequency })}>
          {Object.entries(choices).map(([key, label]) => <Select.Option key={key} value={key}>{label}</Select.Option>)}
        </Select>, 'Schedule zone · ' + zone)}
        {frequency === 'weekly' && fc('Day of week', <Select block value={weekday} onChange={e => change({ weekday: Number(e.target.value) })}>
          {weekdays.map((label, i) => <Select.Option key={label} value={String(i)}>{label}</Select.Option>)}
        </Select>)}
        {frequency === 'monthly' && fc('Day of month', <Select block value={day} onChange={e => change({ day: Number(e.target.value) })}>
          {Array.from({ length: 31 }, (_, i) => <Select.Option key={i} value={String(i + 1)}>{i + 1}</Select.Option>)}
        </Select>, day > 28 ? 'Months without this day are skipped.' : null)}
        {frequency === 'hourly' && fc('Minute', <Select block value={Number(time.slice(-2))}
          onChange={e => change({ time: (time.slice(0, 2) || '09') + ':' + pad(Number(e.target.value)) })}>
          {Array.from({ length: 60 }, (_, i) => <Select.Option key={i} value={String(i)}>{pad(i)}</Select.Option>)}
        </Select>)}
        {frequency !== 'hourly' && frequency !== 'custom' &&
          fc('Time', <TextInput type="time" block value={time} onChange={e => change({ time: e.target.value })} />)}
      </Stack>
      {frequency === 'custom' && <CronField value={value} timezone={timezone}
        onChange={custom => change({ custom, prefix: zonePrefix(custom) })} />}
    </>
  );
}
