package slack

import (
	"fmt"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// LegacyTopic reproduces the first topic-only names for exact comparison
// with a saved name. It recognized only contiguous leading recipients.
func LegacyTopic(raw, botUserID, agent string) string {
	rest := strings.TrimSpace(raw)
	addressed := false
	for strings.HasPrefix(rest, "<@") {
		ref, next, ok := strings.Cut(rest[2:], ">")
		if !ok || strings.ContainsAny(ref, "<\n") {
			break
		}
		id, _, _ := strings.Cut(ref, "|")
		addressed = addressed || (botUserID != "" && id == botUserID)
		rest = strings.TrimSpace(next)
	}
	if addressed && rest != "" {
		raw = rest
	}
	return firstClause(Input(raw, botUserID, nil), agent)
}

var (
	// A colon starting a shortcode belongs to the question.
	recipients = regexp.MustCompile(`^(?:<@[UW][A-Za-z0-9_-]+(?:\|[^<>\n]*)?>(?:[,，：、]|:(?:\s|$))?\s*)+`)
	// As in imText.ts, match literal spans before shortcodes. A numeric
	// shortcode like :100: can be a line number or part of an IPv6 address.
	topicCode = regexp.MustCompile("(?s:```.*?(?:```|$)|~~~.*?(?:~~~|$))|`[^`\\n]*`|" +
		`(?:\b\w+://|mailto:|www\.)[^\s<>]+|<[^<>\n]+>|\]\([^()\n]*\)|` +
		`\.\w+:\d+:|:\d+:\d+|(?:\b[\da-fA-F]{1,4}:|::)[\da-fA-F]{1,4}:[\da-fA-F:]+|` +
		`:[\w+-]+:`)
)

// Topic works on the wire text. A second assistant may be addressed later
// in the request, after the first sentence or on a different line.
func Topic(raw, botUserID, agent string) string {
	return NamedTopic(raw, botUserID, agent, nil)
}

// NamedTopic can also label real mentions in the question itself using
// the viewer's installations. Plain text, including escaped tags, stays literal.
func NamedTopic(raw, botUserID, agent string, names map[string]string) string {
	raw = strings.TrimSpace(raw)
	if botUserID != "" && (strings.Contains(raw, "<@"+botUserID+">") || strings.Contains(raw, "<@"+botUserID+"|")) {
		raw = recipients.ReplaceAllString(raw, "")
	}
	if strings.Contains(raw, ":") {
		raw = topicCode.ReplaceAllStringFunc(raw, func(token string) string {
			if symbol := commonEmoji[token]; symbol != "" {
				return symbol
			}
			return token
		})
	}
	return firstClause(input(raw, botUserID, nil, names), agent)
}

// A relay may address the recipient by plain display name.
func firstClause(text, agent string) string {
	if rest, ok := strings.CutPrefix(text, "@"+agent); agent != "" && ok {
		if r, _ := utf8.DecodeRuneInString(rest); unicode.IsSpace(r) || strings.ContainsRune(":：,，", r) {
			text = strings.TrimSpace(strings.TrimLeft(rest, ":：,，"))
		}
	}
	n := 0
	for i, r := range text {
		n++
		if i == 0 {
			continue
		}
		switch r {
		case '\r', '\n', '。', '？', '！':
		case '.', '?', '!':
			// Keep versions, domains and URL query strings intact.
			next, _ := utf8.DecodeRuneInString(text[i+1:])
			if i+1 < len(text) && !unicode.IsSpace(next) {
				continue
			}
		case '，', ',':
			// A long request often continues with output instructions.
			if n <= 8 || (r == ',' && i+1 < len(text) && text[i+1] != ' ') {
				continue
			}
		default:
			continue
		}
		text = text[:i]
		break
	}
	return strings.Join(strings.Fields(text), " ")
}

// FileTopic is the fallback for an attachment-only message. Never include
// the model's temporary attachment instructions in a workbench title.
func FileTopic(files []string, images bool) string {
	switch {
	case len(files) == 0:
		return "Slack message"
	case images && len(files) == 1:
		return "Image"
	case images:
		return fmt.Sprintf("%d images", len(files))
	case len(files) > 1:
		return fmt.Sprintf("%d attachments", len(files))
	}
	if name := strings.Join(strings.Fields(files[0]), " "); name != "" {
		return name
	}
	return "Attachment"
}
