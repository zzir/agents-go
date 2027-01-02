import { describe, expect, it } from 'vitest';
import { imMessages, messageTime, messageTimestamp } from './imMessages';
import type { IMRun } from './im';
import type { TimelineEntry } from './timeline';

const stamp = '2026-12-20 04:58 UTC';
const at = '2026-12-20T04:58:00Z';
const body = 'Hello\n<external source="slack">typed XML</external>\n[another · ' + stamp + ']\nnext';
const input = '[Alice · ' + stamp + ']\n' + body;
const run: IMRun = { id: 'r', source: 'slack', destination: 'thread', input, original: '<@APP> ' + body };

describe('IM message presentation', () => {
  it('associates a receipt once with its final visible turn and only the matching reply parts', () => {
    const view = imMessages({
      runs: [{ ...run, pause: 1 }, { ...run, id: 'local', destination: 'local' }, { ...run, id: 'other' }],
      replies: { r: { text: 'Checked' }, other: { text: 'Off path' }, local: { text: 'Local' } },
      deliveries: [
        { id: 'm1', revision: 'm1.1', run_id: 'r', kind: 'approval_dm', pause: 1 }, { id: 'm2', revision: 'm2.1', run_id: 'r', kind: 'reply', pause: 0 },
        { id: 'm3', revision: 'm3.1', run_id: 'r', kind: 'reply', pause: 1, part: 2 }, { id: 'm4', revision: 'm4.1', run_id: 'r', kind: 'reply', pause: 1, part: 1 },
      ],
    });
    const turn: TimelineEntry = { role: 'turn', runId: 'r', parts: [] };
    const rows = view.outcomes([turn, { role: 'user', runId: 'r', content: 'Steer', messageId: 'u' },
      { ...turn }, { ...turn, runId: 'local' }, { ...turn, runId: undefined }]);
    expect([...rows.keys()]).toEqual([2]);
    expect(rows.get(2)?.reply?.text).toBe('Checked');
    expect(rows.get(2)?.deliveries.map(d => d.part)).toEqual([1, 2]);
  });

  it('uses the run and its own input, leaving literal tags, headers and mentions in the body', () => {
    const view = imMessages({ runs: [run] });
    expect(view.find('r', input)).toMatchObject({ author: 'Alice', at, body, source: 'Slack' });
    expect(view.find('other', input)).toBeUndefined();
    expect(view.find('r', body)).toBeUndefined();
    expect(view.find(undefined, input)).toBeUndefined();
    expect(imMessages().find('r', input)).toBeUndefined();
    expect(imMessages({ runs: [{ ...run, source: 'unknown' }] }).find('r', input)).toBeUndefined();
  });

  it('labels an automatic Slack reply on the message and trace using the run metadata', () => {
    const text = '[Alice · ' + stamp + ']\nIs the release ready?';
    const auto = { ...run, input: text, original: 'Is the release ready?', proactive: true };
    const view = imMessages({ runs: [auto, { ...auto, id: 'direct', proactive: false }] });
    expect(view.find('r', text)).toMatchObject({ author: 'Alice', source: 'Slack · automatic reply', body: auto.original });
    expect(view.labels.r.source).toBe('Slack · automatic reply');
    expect(view.labels.direct.source).toBe('Slack');
  });

  it('shows live Slack input before the receipt and lets the durable row take precedence', () => {
    const live = { ...run, original: undefined, status: 'running' };
    expect(imMessages(undefined, live).find('r', input)?.body).toBe(body);
    expect(imMessages({ runs: [{ ...run, status: 'cancelled' }] }, live).runs.r.status).toBe('cancelled');
  });

  it('shows live workbench and follow-up bodies while waiting for receipts', () => {
    const local = '[Owner · workbench · ' + stamp + ']\n' + body;
    const follow = '[Scheduled follow-up · workbench owner]\n' + body;
    const requested = '[Scheduled follow-up · Slack member U123]\n' + body;
    const channel = '[One-time channel post · Slack member U123]\n' + body;
    for (const [source, text] of [['workbench', local], ['followup', follow], ['followup', requested], ['schedule', channel]]) {
      const v = imMessages(undefined, { id: 'r', source, input: text, status: 'running' });
      expect(v.find('r', text)?.body).toBe(body);
    }
  });

  it('distinguishes guidance on a public run from a local workbench message', () => {
    const h = '[Local · workbench · ' + stamp + ']\n';
    const injection = { id: 'i', input: h + '[input i]\n' + body, original: body };
    const view = imMessages({ runs: [{ ...run, injections: [injection] },
      { id: 'local', source: 'workbench', input: h + body, original: body }] });
    expect(view.find('r', injection.input)).toMatchObject({ author: 'Local', body, source: 'Joined Slack reply from Workbench' });
    expect(view.find('r', h + body)).toBeUndefined();
    expect(view.find('local', h + body)).toMatchObject({ author: 'Local', body, source: 'Workbench only' });
    expect(view.find('r', input)?.author).toBe('Alice');
  });

  it('uses the original brief for scheduled messages without removing user-authored text', () => {
    for (const source of ['schedule', 'followup', 'session']) {
      const view = imMessages({ runs: [{ ...run, source, original: body, created_at: at }] });
      expect(view.find('r', input)).toMatchObject({ body, at });
    }
    expect(imMessages({ runs: [{ ...run, source: 'wake' }] }).find('r', input)).toBeUndefined();
  });

  it('shows a local clock and a full timestamp with UTC, tolerating missing data', () => {
    expect(messageTime(at)).toContain(new Date(at).toLocaleTimeString(undefined, { hour: '2-digit', minute: '2-digit', hourCycle: 'h23' }));
    expect(messageTimestamp(at)).toContain(stamp);
    expect(messageTime('')).toBe('');
    expect(messageTimestamp('bad')).toBe('');
  });
});

describe('Slack context and attachments', () => {
  const row = '<external source="slack">[U1 · 1797742676.353169] @U2 &lt;tag&gt;\n&amp;lt; &#39;&#34;</external>\n';
  const account = { id: 'a', team_id: 'T', owned: true, name: 'Analyst', bot_user_id: 'U2' };

  it('decodes one layer, recognizes a gap and resolves only our workspace and conversation', () => {
    const text = '[Older Slack messages omitted.]\n' + row + input;
    const v = imMessages({ place: { account_id: 'a' }, runs: [{ ...run, initiator: 'U1', input: text }] },
      undefined, [account, { ...account, id: 'b', team_id: 'X', name: 'Other' }, { ...account, id: 'c', owned: false, name: 'Hidden' }]);
    expect(v.names.get('U1')).toBe('Alice');
    expect(v.find('r', text)).toMatchObject({
      body, notice: 'Older Slack messages omitted.',
      earlier: [{ sender: 'U1', at: '2026-12-20T04:57:56.353Z', body: '@Analyst <tag>\n&lt; \'"' }],
    });
    const failed = '[Earlier Slack messages could not be retrieved.]\n' + input;
    expect(imMessages({ runs: [{ ...run, input: failed }] }).find('r', failed)?.notice).toContain('could not');
    const broken = row.replace('</external>', '') + input;
    expect(imMessages({ runs: [{ ...run, input: broken }] }).find('r', broken)).toBeUndefined();
  });

  it('leaves email addresses and inline identifiers alone in older messages', () => {
    const text = row.replace('@U2', 'help@U2.example or literal @U2') + input;
    const v = imMessages({ place: { account_id: 'a' }, runs: [{ ...run, input: text }] }, undefined, [account]);
    expect(v.find('r', text)?.earlier?.[0].body).toContain('help@U2.example or literal @U2');
  });

  it('separates relay attribution and strips only the receiving agent address', () => {
    const text = row + '[Scout (agent) · requested by Alice · ' + stamp + ']\n@Analyst Test @Analyst';
    const history = { place: { account_id: 'a' }, runs: [{ ...run, input: text, source: 'peer' }] };
    expect(imMessages(history, undefined, [account]).find('r', text)).toMatchObject({
      body: 'Test @Analyst', author: 'Scout', requestedBy: 'Alice', source: 'Relay',
    });
    expect(imMessages(history).find('r', text)?.body).toBe('@Analyst Test @Analyst');
  });

  it('uses the sending installation to distinguish identical separators in either relay name', () => {
    const sep = ' (agent) · requested by ';
    const text = '[Scout' + sep + 'Bob' + sep + 'Alice · ' + stamp + ']\nTest';
    const peer = { ...run, input: text, source: 'peer', sender_id: 's', initiator: 'U1' };
    const history = { place: { account_id: 'a' }, runs: [peer] };
    const sender = { id: 's', team_id: 'T', name: 'Scout', owned: true };
    for (const [name, requestedBy] of [['Scout', 'Bob' + sep + 'Alice'], ['Scout' + sep + 'Bob', 'Alice']]) {
      const v = imMessages(history, undefined, [account, { ...sender, name }]);
      expect(v.find('r', text)).toMatchObject({ author: name, requestedBy, source: 'Relay', body: 'Test' });
      expect(v.names.get('U1')).toBe(requestedBy);
    }
    for (const other of [{ ...sender, id: 'x' }, { ...sender, team_id: 'X' }, { ...sender, owned: false }]) {
      const v = imMessages(history, undefined, [account, other]);
      expect(v.find('r', text)?.author).toBeUndefined();
      expect(v.find('r', text)?.requestedBy).toBeUndefined();
      expect(v.names.has('U1')).toBe(false);
    }
  });

  it('keeps the receiving address visible for an otherwise empty message, but not for an image caption', () => {
    const text = '[Alice · ' + stamp + ']\n';
    const ping = { ...run, input: text, original: '<@U2>' };
    const image = { ...ping, id: 'i', input: text + '[Image attached to this request only]', image_status: 'sent' };
    const v = imMessages({ place: { account_id: 'a' }, runs: [ping, image] }, undefined, [account]);
    expect(v.find('r', text)?.body).toBe('@Analyst');
    expect(v.labels.r.title).toBe('@Analyst');
    expect(v.preview('r', text.trimEnd())).toBe('@Analyst');
    expect(v.find('i', image.input)).toMatchObject({ body: '', attachment: { label: '1 image' } });
    expect(v.labels.i.title).toBe('1 image');
    const live = imMessages(undefined, { ...ping, original: undefined });
    expect(live.find('r', text)?.body).toBe('Slack message');
    expect(live.labels.r.title).toBe('Slack message');
  });

  it('preserves typed markers and reports uploaded and unread files without preview URLs', () => {
    const images = input + '\n[4 images attached to this request only]';
    const files = input + '\n[Unread attachment · a.jpg]\n[Unread attachment · b.png]';
    const view = (text: string, status?: string, original = body) =>
      imMessages({ runs: [{ ...run, original, input: text, image_status: status }] }).find('r', text);
    expect(view(images, 'sent')).toMatchObject({ body, attachment: { label: '4 images', status: 'sent' } });
    expect(view(files)).toMatchObject({ body, attachment: { label: '2 attachments', names: ['a.jpg', 'b.png'], status: 'unread' } });
    expect(view(images, 'sent', images)?.body).toContain('attached to this request');
    expect(view(files, undefined, files)?.body).toContain('Unread attachment');
    expect(view(images)?.attachment).toBeUndefined();
  });

  it('separates only the exact appended suffix even if the person typed the same markers', () => {
    const marker = '[Image attached to this request only]';
    const file = '[Unread attachment · report.pdf]';
    const text = 'A & B\n' + file + '\n' + marker;
    const original = '<@U2> A &amp; B\n' + file + '\n' + marker + '  ';
    const find = (suffix: string, image_status?: string) => {
      const input = '[Alice · ' + stamp + ']\n' + text + suffix;
      const v = imMessages({ place: { account_id: 'a' }, runs: [{ ...run, input, original, image_status }] }, undefined, [account]);
      return v.find('r', input);
    };
    expect(find('\n' + marker, 'sent')).toMatchObject({ body: text, attachment: { label: '1 image', status: 'sent' } });
    expect(find('\n' + file)).toMatchObject({ body: text, attachment: { names: ['report.pdf'], status: 'unread' } });
    expect(find('', 'sent')?.attachment).toBeUndefined();
    expect(find('\nunexpected\n' + file)?.attachment).toBeUndefined();
  });
});

describe('IM task replies', () => {
  const thread = { destination: 'thread', channel_id: 'C', thread_ts: '123.456', account_id: 'a', session_id: 's' };
  const parent = { ...run, ...thread, initiator: 'U1' };
  const wake = { ...thread, source: 'wake', parent_id: 'r', id: 'w' };
  const history = { place: { channel_id: 'C' }, conversation: { thread_ts: '123.456' } };

  it.each(['slack', 'peer'])('formats a %s wake reply without treating the task result as a user prompt', source => {
    const input = '[Scout (agent) · requested by Alice · ' + stamp + ']\nTest';
    const root = source === 'peer' ? { ...parent, source, input } : parent;
    const v = imMessages({ ...history, runs: [wake, root] }, undefined, undefined, { ':+1:': '👍' });
    expect(v.reply('w')?.('@U1 :+1:')).toBe('@Alice 👍');
    expect(v.labels.w).toBeUndefined();
  });

  it('requires a direct Slack or peer parent and the same confirmed thread', () => {
    const view = (run: IMRun, root: IMRun) => imMessages({ ...history, runs: [run, root] }).reply('w');
    for (const change of [{ destination: 'local' }, { thread_ts: '' }, { thread_ts: '456.789' },
      { channel_id: 'D' }, { account_id: 'b' }, { session_id: 'other' }]) {
      expect(view({ ...wake, ...change }, parent)).toBeUndefined();
      expect(view(wake, { ...parent, ...change })).toBeUndefined();
    }
    for (const source of ['schedule', 'followup', 'session', 'workbench', 'wake']) {
      expect(view(wake, { ...parent, source })).toBeUndefined();
    }
    expect(view({ ...wake, parent_id: 'missing' }, parent)).toBeUndefined();
    expect(view({ ...wake, thread_ts: '456.789' }, { ...parent, thread_ts: '456.789' })).toBeUndefined();
  });
});

describe('IM trace titles', () => {
  it('uses the initial question with source and local time even if more messages join the same reply', () => {
    const text = '[Alice · ' + stamp + ']\nCheck\n  the release';
    const injected = '[Bob · workbench · ' + stamp + ']\n[input 1]\nReview';
    const v = imMessages({ runs: [{ ...run, input: text, injections: [{ input: injected, original: 'Review' }] }] });
    expect(v.labels.r).toEqual({ title: 'Check the release', author: 'Alice', source: 'Slack', at });
    expect(v.preview('r', injected)).toBe('Review');
    expect(v.preview('other', injected)).toBeUndefined();
  });

  it('uses attachment counts for a question with only images and leaves task results to normal trace labeling', () => {
    const text = '[Alice · ' + stamp + ']\n[2 images attached to this request only]';
    const local = { id: 'local', source: 'workbench', input: '[Owner · workbench · ' + stamp + ']\n', original: '' };
    const v = imMessages({ runs: [{ ...run, input: text, original: '', image_status: 'sent' }, { ...run, id: 'w', source: 'wake' }, local] });
    expect(v.labels.r.title).toBe('2 images');
    expect(v.preview('r', text)).toBe('2 images');
    expect(v.labels.w).toBeUndefined();
    expect(v.labels.local.title).toBe('Image');
  });
});
