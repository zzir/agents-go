// Display only. Keep Slack's original wire text and the exact input that
// identifies a transcript entry separate from its human-readable caption.
type Names = ReadonlyMap<string, string>;
type Emoji = Readonly<Record<string, string>>;

export function senderLabel(id: string) {
  if (id === 'unknown' || !id) return 'Unknown sender';
  return (id.startsWith('B') ? 'Bot …' : 'Member …') + id.slice(-4);
}

// Match literal spans before shortcodes, as in slack.NamedTopic. A numeric
// shortcode like :100: can also be a line number or part of an IPv6 address.
const tokens = new RegExp([
  /```[\s\S]*?(?:```|$)|~~~[\s\S]*?(?:~~~|$)|`[^`\n]*`/,
  /(?:\b\w+:\/\/|mailto:|www\.)[^\s<>]+|<[^<>\n]+>|\]\([^()\n]*\)/,
  /\.\w+:\d+:|:\d+:\d+|(?:\b[\da-fA-F]{1,4}:|::)[\da-fA-F]{1,4}:[\da-fA-F:]+/,
  /&(?:lt|gt|amp);|:[\w+-]+:/,
  // Match whole identifiers even next to CJK, but leave emails alone.
  /(?<![a-zA-Z0-9_.+@-])@[UWB][A-Z0-9]+(?![\w-]|\.[a-zA-Z])/,
].map(re => re.source).join('|'), 'g');
const mention = /^<@([UW][A-Z0-9]+)(?:\|([^<>\n]+))?>$/;
const entity: Record<string, string> = { '&lt;': '<', '&gt;': '>', '&amp;': '&' };
const decode = (s: string) => s.replace(/&(lt|gt|amp);/g, key => entity[key]);

const cjk = /[\p{Script=Han}\p{Script=Hiragana}\p{Script=Katakana}\p{Script=Hangul}]/u;
function address(name: string, text: string, at: number, token: string) {
  return (cjk.test(text[at - 1]) ? ' ' : '') + '@' + name + (cjk.test(text[at + token.length]) ? ' ' : '');
}

// Reproduce slack.Input before the server appends any attachment lines.
export function slackInput(original: string, self?: string): string {
  const flat = original.replace(/<([@#!])([^<>\n]+)>/g, (_token, tag, ref: string) => {
    const [id, ...parts] = ref.split('|');
    if (tag === '@' && id === self) return '';
    const label = parts.join('|');
    return (tag === '!' ? '@' : tag) + (label ? label.replace(/^[@#]+/, '') : id);
  });
  return decode(flat).trim();
}

// Only trust the wire caption if it reproduces this exact message. Slack
// removes the receiving bot everywhere in the model input, even mid-sentence.
// Restore it there, leaving just the initial salutation out.
function caption(original: string, body: string, self?: string) {
  if (slackInput(original, self) !== body) return;
  return original.trim().replace(/^(?:<@[UW][A-Z0-9]+(?:\|[^<>\n]+)?>\s*)+/, group =>
    group.replace(/<@([UW][A-Z0-9]+)(?:\|[^<>\n]+)?>\s*/g, (token, id) => id === self ? '' : token));
}

export function slackText(names: Names, emoji: Emoji = {}) {
  function plain(text: string, earlier = false) {
    return text.replace(tokens, (token, at) => {
      if (token.startsWith(':')) return emoji[token] ?? token;
      const id = token.startsWith('@') ? token.slice(1) : !earlier && mention.exec(token)?.[1];
      if (!id) return token;
      let name = names.get(id);
      if (earlier) {
        // Earlier context has already been flattened. Keep ambiguous short
        // literals, and don't guess whether a long unknown ID is an app or person.
        const fullID = /^[UWB][A-Z0-9]{8,}$/.test(id) && /\d/.test(id);
        if (at !== 0 && !fullID) return token;
        if (!name && fullID) name = '…' + id.slice(-4);
      }
      return name ? address(name, text, at, token) : token;
    });
  }

  function message(body: string, original?: string, self?: string) {
    if (original === undefined) return plain(body);
    const raw = original.includes('<@') ? caption(original, body, self) : undefined;
    if (raw === undefined) return body.replace(tokens, token => emoji[token] ?? token);
    return raw.replace(tokens, (token, at) => {
      const ref = mention.exec(token);
      if (ref) {
        const [, id, label] = ref;
        const name = names.get(id) || (label && decode(label.replace(/^@/, ''))) || senderLabel(id);
        return address(name, raw, at, token);
      }
      if (token.startsWith('<#') || token.startsWith('<!')) {
        const [id, ...parts] = token.slice(2, -1).split('|');
        return (token[1] === '#' ? '#' : '@') + decode(parts.join('|').replace(/^[@#]+/, '') || id);
      }
      return emoji[token] ?? decode(token);
    });
  }
  return { message, plain };
}
