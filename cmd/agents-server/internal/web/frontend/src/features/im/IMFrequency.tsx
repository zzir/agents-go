import { useState } from 'react';
import { Select, Stack, TextInput } from '@primer/react';
import { CronField } from '@/features/workflows/CronField';
import { fc } from '@/lib/form';
import { choices, cron, pad, readTiming, weekdays, zonePrefix, type Frequency, type Timing } from './imTiming';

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
