package slack

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

var (
	directAsk     = regexp.MustCompile(`(?i)^(?:请|麻烦|please[ \t]+|(?:can|could|would) you[ \t]+)\s*`)
	codeDelimiter = regexp.MustCompile("^`{3,}|^~{3,}")
)

// RequestedPeers finds one explicit request per unquoted line. The caller still
// has to authorize the sender, recipients, destination and relay generation.
func RequestedPeers(text string, names []string) []string {
	if len(names) == 0 {
		return nil
	}
	if utf8.RuneCountInString(text) > maxChars {
		if _, omitted := SplitWithOmission(text); omitted > 0 {
			// A partially visible line is not a complete request.
			body := []rune(strings.TrimRightFunc(text, unicode.IsSpace))
			text = string(body[:len(body)-omitted])
			text = text[:strings.LastIndexByte(text, '\n')+1]
		}
	}
	return requestedPeers(text, names)
}

// ContainsPeerRequest checks the entire reply, including lines that would
// be truncated in Slack. It must not grant delivery to a hidden mention.
func ContainsPeerRequest(text string, names []string) bool {
	return len(names) > 0 && strings.Contains(text, "@") && len(requestedPeers(text, names)) > 0
}

func requestedPeers(text string, names []string) []string {
	var peers []string
	seen := make(map[string]bool)
	fence := ""
	quote := false
	for raw := range strings.SplitSeq(text, "\n") {
		line := strings.TrimSpace(raw)
		if fence != "" {
			if strings.HasPrefix(line, fence) && strings.Trim(line, fence[:1]) == "" {
				fence = ""
			}
			continue
		}
		if line == "" {
			quote = false
			continue
		}
		if strings.HasPrefix(line, ">") {
			quote = true
		}
		if quote || strings.HasPrefix(raw, "    ") || strings.HasPrefix(raw, "\t") {
			continue
		}
		if fence = codeDelimiter.FindString(line); fence != "" {
			continue
		}
		name := requestedName(line, names)
		if name != "" && !seen[name] {
			peers = append(peers, name)
			seen[name] = true
		}
	}
	return peers
}

func requestedName(line string, names []string) string {
	before := directAsk.FindString(line)
	line, ok := strings.CutPrefix(line[len(before):], "@")
	if !ok {
		return ""
	}
	match := ""
	for _, name := range names {
		if name == "" || strings.ContainsAny(name, "\r\n@<>`") {
			continue
		}
		rest, ok := strings.CutPrefix(line, name)
		if !ok {
			continue
		}
		request := strings.TrimLeft(rest, " \t,，:：")
		if request == rest {
			continue
		}
		if before == "" {
			ask := directAsk.FindString(request)
			if ask == "" {
				continue
			}
			request = request[len(ask):]
		}
		if strings.IndexFunc(request, unicode.IsLetter) < 0 {
			continue
		}
		if match != "" {
			return ""
		}
		match = name
	}
	return match
}
