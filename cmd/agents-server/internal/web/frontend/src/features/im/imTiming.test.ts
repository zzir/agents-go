import { describe, expect, it } from 'vitest';
import { scheduleSummary, wallTime, wallTimeChoices } from './imTiming';

describe('One-time Slack follow-ups', () => {
  it('retains the chosen zone and handles a fractional UTC offset', () => {
    const at = Date.parse('2027-05-13T21:50Z');
    const zone = 'Asia/Kathmandu';
    expect(wallTime(at, zone)).toBe('2027-05-14T03:35');
    expect(wallTimeChoices('2027-05-14T03:35', zone)).toEqual([{ at, label: 'UTC+05:45' }]);
  });

  it('keeps seconds in both occurrences of a repeated time and accepts an omitted zero', () => {
    const zone = 'America/New_York';
    expect(wallTimeChoices('2027-11-07T01:15:42', zone).map(o => o.at)).toEqual([
      Date.parse('2027-11-07T05:15:42Z'), Date.parse('2027-11-07T06:15:42Z'),
    ]);
    expect(wallTimeChoices('2027-11-07T01:15:00', zone)).toEqual(wallTimeChoices('2027-11-07T01:15', zone));
    expect(wallTimeChoices('2027-11-07T01:15:01.1', zone)).toEqual([]);
  });

  it('rejects a skipped wall time and offers both offsets when clocks go back', () => {
    const zone = 'America/New_York';
    expect(wallTimeChoices('', zone)).toEqual([]);
    expect(wallTimeChoices('2027-03-14T02:15', zone)).toEqual([]);
    expect(wallTimeChoices('2027-11-07T01:15', zone)).toEqual([
      { at: Date.parse('2027-11-07T05:15Z'), label: 'UTC−04:00' },
      { at: Date.parse('2027-11-07T06:15Z'), label: 'UTC−05:00' },
    ]);
  });
});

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
