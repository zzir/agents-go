import { useState, type ReactNode } from 'react';
import { Select, TextInput } from '@primer/react';
import { ClockIcon } from '@primer/octicons-react';
import { InlineMeta } from '@/components/InlineMeta';
import { CronField } from '@/features/workflows/CronField';
import { fc } from '@/lib/form';
import { useNowTicker } from '@/lib/hooks';
import { formatTime } from '@/lib/time';
import { choices, cron, pad, readTiming, scheduleSummary, weekdays, zonePrefix, type Frequency, type Timing } from './imTiming';

function NextRun({ when, deadline }: { when: string; deadline?: string }) {
  const now = useNowTicker(true);
  const tick = Date.parse(when);
  if (!(tick > now)) return null;
  if (deadline && tick >= Date.parse(deadline)) return <span>No scheduled run before the deadline</span>;
  return <time dateTime={when}>Next run {formatTime(when, 'long')} local</time>;
}

export function IMFrequency({ value, timezone, nextFireAt, deadline, onChange, children, weekdayPreset }: {
  value: string; timezone?: string; nextFireAt?: string; deadline?: string; onChange: (value: string) => void;
  children: ReactNode; weekdayPreset?: boolean;
}) {
  const [timing, setTiming] = useState(() => readTiming(value, weekdayPreset));
  const { frequency, time, weekday, day, prefix } = timing;
  const zone = prefix.split('=')[1]?.trim() || timezone || 'Server time';
  const summary = scheduleSummary(value);
  const change = (patch: Partial<Timing>) => {
    const next = { ...timing, ...patch };
    setTiming(next);
    // Keep a hand-written expression while trying presets. Otherwise show the
    // current preset's expression on entry to the custom editor.
    onChange(next.frequency === 'custom' ? next.custom ?? value : cron(next));
  };
  return (
    <>
      <div className="hub-field-pair">
        {fc('Frequency', <Select block value={frequency} onChange={e => change({ frequency: e.target.value as Frequency })}>
          {Object.entries(choices).map(([key, label]) =>
            (key !== 'weekdays' || weekdayPreset) && <Select.Option key={key} value={key}>{label}</Select.Option>)}
        </Select>)}
        {frequency === 'hourly' && fc('Minute', <Select block value={Number(time.slice(-2))}
          onChange={e => change({ time: (time.slice(0, 2) || '09') + ':' + pad(Number(e.target.value)) })}>
          {Array.from({ length: 60 }, (_, i) => <Select.Option key={i} value={String(i)}>{pad(i)}</Select.Option>)}
        </Select>)}
        {frequency !== 'hourly' && frequency !== 'custom' &&
          fc('Time', <TextInput type="time" block value={time} onChange={e => change({ time: e.target.value })} />)}
        {frequency === 'custom' && <div className="im-cron">
          <CronField value={value} onChange={custom => change({ custom, prefix: zonePrefix(custom) })} />
        </div>}
      </div>
      <div className="hub-field-pair">
        {frequency === 'weekly' && fc('Day of week', <Select block value={weekday} onChange={e => change({ weekday: Number(e.target.value) })}>
          {weekdays.map((label, i) => <Select.Option key={label} value={String(i)}>{label}</Select.Option>)}
        </Select>)}
        {frequency === 'monthly' && fc('Day of month', <Select block value={day} onChange={e => change({ day: Number(e.target.value) })}>
          {Array.from({ length: 31 }, (_, i) => <Select.Option key={i} value={String(i + 1)}>{i + 1}</Select.Option>)}
        </Select>, day > 28 ? 'Months without this day are skipped.' : null)}
        {children}
      </div>
      <InlineMeta as="div" className="im-caption im-timing-summary" role="status">
        <span><ClockIcon /> <strong>{summary}</strong> ({zone})</span>
        {nextFireAt && <NextRun when={nextFireAt} deadline={deadline} />}
      </InlineMeta>
    </>
  );
}
