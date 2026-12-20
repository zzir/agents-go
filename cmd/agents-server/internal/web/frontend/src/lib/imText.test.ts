// @vitest-environment jsdom
import { describe, expect, it } from 'vitest';
import { imMessages } from './imMessages';
import { slackText } from './imText';
import { displayMarkdownText } from './markdown';

const account = { id: 'a', team_id: 'T', owned: true, name: 'Analyst', bot_user_id: 'U2' };
const researcher = { ...account, id: 'b', name: 'Researcher', bot_user_id: 'U1', bot_id: 'B1' };
const place = { account_id: 'a' };
const emoji = { ':crescent_moon:': '🌙', ':+1:': '👍', ':skin-tone-3:': '🏼', ':100:': '💯' };
const header = '[Alice · 2026-12-20 04:58 UTC]\n';

describe('Slack display text', () => {
  it('leaves native emoji and unlisted shortcodes intact in messages, replies and traces', () => {
    const original = '🧮 :abacus: :zzz_custom: :+1::skin-tone-3: :crescent_moon:';
    const input = header + original;
    const history = { place, runs: [{ id: 'r', source: 'slack', input, original }] };
    const view = imMessages(history, undefined, [account], emoji);
    const expected = '🧮 :abacus: :zzz_custom: 👍🏼 🌙';
    expect(view.find('r', input)?.body).toBe(expected);
    expect(view.labels.r.title).toBe(expected);
    expect(view.reply('r')?.(original)).toBe(expected);
    expect(imMessages(history).labels.r.title).toBe(original);
  });

  it('keeps inline addressees and uses the same caption for the message, outline and trace', () => {
    const original = '<@U1> :crescent_moon: 也请<@U2>独立算一下，问问<@W3>。';
    const input = header + '@U1 :crescent_moon: 也请独立算一下，问问@W3。\n[2 images attached to this request only]';
    const expected = '@Researcher 🌙 也请 @Analyst 独立算一下，问问 @Bob。';
    const runs = [
      { id: 'r', source: 'slack', input, original, image_status: 'sent' },
      { id: 's', source: 'slack', input: header.replace('Alice', 'Bob') + 'Hi', initiator: 'W3' },
    ];
    const view = imMessages({ place, runs }, undefined, [account, researcher,
      { ...researcher, id: 'private', name: 'Private', owned: false },
      { ...researcher, id: 'other', name: 'Other', team_id: 'X' }], emoji);
    expect(view.find('r', input)).toMatchObject({ body: expected, attachment: { label: '2 images' } });
    expect(view.preview('r', input)).toBe(expected);
    expect(view.labels.r.title).toBe(expected);
    expect(view.runs.r).toMatchObject({ input, original });
    expect(view.find('r', expected)).toBeUndefined();
  });

  it('distinguishes genuine references, escaped references and typed IDs', () => {
    const { message } = slackText(new Map([['U1', 'Scout']]), emoji);
    const original = '<@U2> <@U1> @U1 &lt;@U1&gt; <@W00001234> <@U5|@Sam> <#C|news> <!here> &amp;lt;';
    const input = '@U1 @U1 <@U1> @W00001234 @Sam #news @here &lt;';
    expect(message(input, original, 'U2')).toBe('@Scout @U1 <@U1> @Member …1234 @Sam #news @here &lt;');
    expect(message('@U1 :+1:', 'different <@U1>', 'U2')).toBe('@U1 👍');
    expect(message('literal @U1', 'literal @U1', 'U2')).toBe('literal @U1');
    expect(slackText(new Map([['U1', 'R &lt; D']])).message('@U1 &', '<@U1> &amp;')).toBe('@R &lt; D &');
  });

  it('protects links, email addresses, code, custom emoji and longer identifiers', () => {
    const { plain } = slackText(new Map([['U1', 'Scout']]), emoji);
    const keep = 'help@U1.example @U12 @U1_x `@U1 :+1:` https://test.com/@U1/:+1: <https://example.org|:+1:> :custom: \n```\n@U1 :+1:\n```';
    expect(plain(':+1::skin-tone-3:请@U1核对 ' + keep)).toBe('👍🏼请 @Scout 核对 ' + keep);
  });

  it('keeps line numbers and IPv6 literal across wire, flattened and reply text', () => {
    const { plain, message } = slackText(new Map([['U1', 'Scout']]), emoji);
    const keep = 'src/main.go:100:4 main.ts:100: 2001:db8::100:1 [::100:abcd] fe80:1:2:100::3 ' +
      '`:100:` <https://example.org/:100:> https://example.org/:100: [docs](/:100:)';
    const body = keep + ' 得分:100:分 :100::+1::skin-tone-3::100:';
    const expected = keep + ' 得分💯分 💯👍🏼💯';
    expect(plain(body)).toBe(expected);
    expect(plain(body, true)).toBe(expected);
    expect(message(body, body)).toBe(expected);
    expect(message('@U1 ' + body, '<@U1> ' + body)).toBe('@Scout ' + expected);
  });

  it('shortens unrecognized IDs in earlier context without inventing an identity', () => {
    const { plain } = slackText(new Map([['U0123456789', 'Scout']]));
    expect(plain('请@U0123456789确认。 *Sent using* @U0ABC123456', true))
      .toBe('请 @Scout 确认。 *Sent using* @…3456');
    const literal = 'literal @U2 @UNDEFINED help@U0ABC123456.example `@U0ABC123456`';
    expect(plain(literal, true)).toBe(literal);
  });

  it('formats relay, earlier context and replies without changing workbench or scheduled input', () => {
    const raw = '@B1 :+1: @W3';
    const context = '<external source="slack">[W3 · 1797742676.35] @U1 :+1:</external>\n';
    const input = context + header.replace('Alice', 'Scout (agent) · requested by Bob') + '@Analyst ' + raw;
    const local = header.replace('Alice', 'Owner · workbench') + raw;
    const history = { place: { ...place, dm: true, user_id: 'W3', name: 'Bob' }, runs: [
      { id: 'r', source: 'peer', input },
      { id: 'w', source: 'workbench', input: local, original: raw },
      { id: 's', source: 'schedule', input: raw, original: raw },
    ] };
    const view = imMessages(history, undefined, [account, researcher], emoji);
    expect(view.find('r', input)).toMatchObject({ body: '@Researcher 👍 @Bob', earlier: [{ body: '@Researcher 👍' }] });
    expect(view.reply('r')?.(':+1: <@U1>')).toBe('👍 @Researcher');
    expect(view.reply('w')).toBeUndefined();
    expect(view.reply('s')).toBeUndefined();
    expect(view.labels.w.title).toBe(raw);
    expect(view.labels.s.title).toBe(raw);
  });

  it('keeps names as inert text, skips protected Markdown nodes and restores text on cleanup', () => {
    const { plain } = slackText(new Map([['U1', '<img src=x>']]), emoji);
    const root = document.createElement('div');
    root.innerHTML = '<p>@U1 :+1:</p><code>:+1:</code><a href="/@U1">@U1</a><pre>@U1</pre><i class="katex">:+1:</i>';
    const html = root.innerHTML;
    const update = displayMarkdownText(root, slackText(new Map()).plain);
    expect(root.innerHTML).toBe(html);
    update(plain);
    expect(root.textContent).toBe('@<img src=x> 👍:+1:@U1@U1:+1:');
    expect(root.querySelector('img')).toBeNull();
    expect(root.querySelector('a')?.getAttribute('href')).toBe('/@U1');
    update();
    expect(root.innerHTML).toBe(html);
  });
});
