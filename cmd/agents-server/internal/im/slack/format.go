package slack

import (
	"regexp"
	"strings"
	"unicode/utf8"
)

var (
	reference = regexp.MustCompile(`<[@#!][^<>\n]+>`)
	entities  = strings.NewReplacer("&lt;", "<", "&gt;", ">", "&amp;", "&")
)

// Input decodes only Slack's three entities, after handling actual references.
func Input(text, botUserID string, files []string) string {
	return input(text, botUserID, files, nil)
}

// QuotesMessage excludes the sender label, thread history and attachment names.
// A note may add whitespace to keep appended facts on separate lines.
func QuotesMessage(text, botUserID, note string) bool {
	fact := strings.TrimSpace(note)
	return fact != "" && strings.Contains(Input(text, botUserID, nil), fact)
}

func input(text, botUserID string, files []string, names map[string]string) string {
	text = reference.ReplaceAllStringFunc(text, func(token string) string {
		id, label, _ := strings.Cut(token[1:len(token)-1], "|")
		if botUserID != "" && id == "@"+botUserID {
			return ""
		}
		if id[0] == '@' && label == "" && names[id[1:]] != "" {
			return "@" + names[id[1:]]
		}
		if id[0] == '!' {
			id = "@" + id[1:]
		}
		if label != "" {
			return id[:1] + strings.TrimLeft(label, "@#")
		}
		return id
	})
	var b strings.Builder
	b.WriteString(strings.TrimSpace(entities.Replace(text)))
	for _, name := range files {
		if b.Len() > 0 {
			b.WriteByte('\n')
		}
		b.WriteString("[Unread attachment · ")
		b.WriteString(strings.Join(strings.Fields(name), " "))
		b.WriteByte(']')
	}
	return b.String()
}

var notifications = strings.NewReplacer("<@", "＜＠", "<!", "＜！", "@here", "＠here", "@channel", "＠channel", "@everyone", "＠everyone")

func inert(text string) string { return notifications.Replace(text) }

var (
	previewLink    = regexp.MustCompile(`(?i)<(?:[a-z][a-z0-9+.-]*:|www\.)[^<>\r\n]*>?|(?:\b[a-z][a-z0-9+.-]*://|\bmailto:|\b(?:[a-z0-9-]+\.)+[a-z]{2,}\b)[^\s<>]*`)
	previewSymbols = strings.NewReplacer("@", "＠", "#", "＃", "<", "＜", ">", "＞", "&", "＆",
		"*", "＊", "_", "＿", "~", "～", "`", "｀")
)

// FilePreview builds a short, inert initial_comment without expanding
// links or pinging anyone. The Markdown attachment retains the original.
func FilePreview(text string) string {
	const limit = 300
	text = strings.TrimSpace(text)
	n := 0
	truncated := false
	for i := range text {
		if n == limit {
			text, truncated = text[:i], true
			break
		}
		n++
	}
	text = strings.Join(strings.Fields(text), " ")
	text = previewLink.ReplaceAllString(text, "[link]")
	runes := []rune(previewSymbols.Replace(text))
	if len(runes) > limit || truncated {
		return string(runes[:min(len(runes), limit-1)]) + "…"
	}
	return string(runes)
}

const maxChars = 12_000

// Split prepares at most four Slack markdown_text messages. Reopen a split
// code fence with its language on the next message.
func Split(text string) []string {
	parts, _ := SplitWithOmission(text)
	return parts
}

// SplitWithOmission also reports how many source runes the four-post cap hid.
func SplitWithOmission(text string) ([]string, int) {
	const truncated = "\n\n[Reply truncated]"
	rest := []rune(inert(strings.TrimSpace(text)))
	var parts []string
	prefix := ""
	for len(rest) > 0 {
		limit := maxChars - utf8.RuneCountInString(prefix)
		n := min(len(rest), limit)
		chunk := prefix + string(rest[:n])
		opened := openFence(chunk)
		if n == len(rest) && (opened == "" || n+4 <= limit) {
			if opened != "" {
				chunk += "\n```"
			}
			return append(parts, chunk), 0
		}
		last := len(parts) == 3
		if last {
			limit -= len(truncated)
		}
		n = breakAt(rest, min(len(rest), limit))
		if n+4 > limit && openFence(prefix+string(rest[:n])) != "" {
			n = breakAt(rest, limit-4)
		}
		chunk = prefix + string(rest[:n])
		prefix = ""
		if opened = openFence(chunk); opened != "" {
			chunk += "\n```"
			prefix = opened + "\n"
		}
		if last {
			return append(parts, chunk+truncated), len(rest) - n
		}
		parts = append(parts, chunk)
		rest = rest[n:]
	}
	return parts, 0
}

func breakAt(text []rune, n int) int {
	line := 0
	for i := n - 1; i >= n/2; i-- {
		if text[i] == '\n' {
			if i > 0 && text[i-1] == '\n' {
				return i + 1
			}
			if line == 0 {
				line = i + 1
			}
		}
	}
	if line > 0 {
		return line
	}
	return n
}

func openFence(text string) string {
	open := ""
	for line := range strings.SplitSeq(text, "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "```") {
			continue
		}
		if open != "" {
			if line == "```" {
				open = ""
			}
		} else if !strings.Contains(line[3:], "`") {
			open = line
			if len(open) > 80 {
				open = "```"
			}
		}
	}
	return open
}
