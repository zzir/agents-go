export const choices = { hourly: 'Every hour', daily: 'Daily', weekly: 'Weekly', monthly: 'Monthly', custom: 'Custom cron' };
export const weekdays = ['Sunday', 'Monday', 'Tuesday', 'Wednesday', 'Thursday', 'Friday', 'Saturday'];
export type Frequency = keyof typeof choices;
export type Timing = { frequency: Frequency; time: string; weekday: number; day: number; prefix: string; custom?: string };
export const pad = (n: number) => String(n).padStart(2, '0');
export const zonePrefix = (value: string) => /^(?:CRON_)?TZ=\S+ +/.exec(value)?.[0] ?? '';

export function cron(t: Timing) {
  const [h, m] = t.time.split(':').map(Number);
  if (t.frequency === 'hourly') return t.prefix + (m || 0) + ' * * * *';
  if (!t.time) return '';
  const day = t.frequency === 'monthly' ? t.day : '*';
  const weekday = t.frequency === 'weekly' ? t.weekday : '*';
  return t.prefix + [m, h, day, '*', weekday].join(' ');
}

// Offer a preset only if it reproduces the original rule exactly. In particular
// @every is relative to activation, not a wall clock time.
export function readTiming(value: string): Timing {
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

// Describe wall-clock rules without predicting the next fire in the browser.
// The server handles time zones, missed ticks, deadlines and DST.
export function scheduleSummary(value: string) {
  const { frequency, time, weekday, day, prefix } = readTiming(value);
  switch (frequency) {
    case 'hourly': return time.endsWith(':00') ? 'Every hour' : 'Hourly at :' + time.slice(-2);
    case 'daily': return 'Daily at ' + time;
    case 'weekly': return weekdays[weekday] + 's at ' + time;
    case 'monthly': return 'Monthly on day ' + day + ' at ' + time;
  }
  const rule = value.slice(prefix.length);
  switch (rule) {
    case '@hourly': return 'Every hour';
    case '@daily':
    case '@midnight': return 'Daily at 00:00';
    case '@weekly': return 'Sundays at 00:00';
    case '@monthly': return 'Monthly on day 1 at 00:00';
    case '@yearly':
    case '@annually': return 'January 1 at 00:00';
  }
  const [m, h, date, month, dow] = rule.split(' ');
  if (/^\d{1,2} \d{1,2} \S+ \S+ \S+$/.test(rule) && +m < 60 && +h < 24) {
    const at = ' at ' + pad(+h) + ':' + pad(+m);
    if (date === '*' && month === '*' && dow === '1-5') return 'Weekdays' + at;
    if (dow === '*' && /^\d{1,2}$/.test(date) && /^\d{1,2}$/.test(month)
      && +date > 0 && +date <= 31 && +month > 0 && +month <= 12) {
      const months = ['Jan', 'Feb', 'Mar', 'Apr', 'May', 'Jun', 'Jul', 'Aug', 'Sep', 'Oct', 'Nov', 'Dec'];
      return 'Every ' + months[+month - 1] + ' ' + Number(date) + at;
    }
  }
  const interval = /^@every (\d+)([hm])$/.exec(rule);
  if (interval) {
    const unit = interval[2] === 'h' ? 'hour' : 'minute';
    return interval[1] === '1' ? 'Every ' + unit : 'Every ' + interval[1] + ' ' + unit + 's';
  }
  return 'Custom cron';
}
