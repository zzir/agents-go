import { describe, expect, it } from 'vitest';
import { scheduleSummary } from './imTiming';

describe('Slack schedule summaries', () => {
  it.each([
    ['0 * * * *', 'Every hour'],
    ['5 * * * *', 'Hourly at :05'],
    ['TZ=UTC 15 7 * * 6', 'Saturdays at 07:15'],
    ['CRON_TZ=Asia/Shanghai  30 9 * * *', 'Daily at 09:30'],
    ['45 23 31 * *', 'Monthly on day 31 at 23:45'],
    ['@daily', 'Daily at 00:00'],
    ['@weekly', 'Sundays at 00:00'],
    ['@every 90m', 'Every 90 minutes'],
    ['@every 1h', 'Every hour'],
    ['@every 1h30m', 'Custom cron'],
    ['0 9 * * 1-5', 'Weekdays at 09:00'],
    ['CRON_TZ=UTC 0 0 1 1 *', 'Every Jan 1 at 00:00'],
    ['CRON_TZ=UTC 6,07 21 19 12 *', 'Custom cron'],
    ['0 9 * 4 5', 'Custom cron'],
    ['0 9 1 * 3', 'Custom cron'],
    ['', 'Custom cron'],
  ])('describes %s without discarding constraints', (rule, expected) => {
    expect(scheduleSummary(rule)).toBe(expected);
  });
});
