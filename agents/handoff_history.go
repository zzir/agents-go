package agents

import (
	"strconv"
	"strings"

	"github.com/openai/openai-go/v4/responses"

	"github.com/zzir/agents-go/agents/session"
)

const (
	defaultHistoryStartMarker = "<CONVERSATION HISTORY>"
	defaultHistoryEndMarker   = "</CONVERSATION HISTORY>"

	// historySummaryLeadIn is the fixed first line of every summaryMessage;
	// flattenNestedHistory expands only messages that begin with it.
	historySummaryLeadIn = "For context, here is the conversation so far between the user and the previous agent:"
	// historyEmptyPlaceholder is the summary body emitted for an empty
	// transcript; flattening recognizes it and yields an empty transcript.
	historyEmptyPlaceholder = "(no previous turns recorded)"
)

// NestHandoffHistory is a Handoff InputFilter that summarizes the prior
// conversation for the next agent as one assistant message; an earlier
// handoff's summary is flattened back first, so a chain yields one flat summary.
func NestHandoffHistory(data HandoffInputData) HandoffInputData {
	transcript := flattenNestedHistory(data.InputHistory)
	return HandoffInputData{InputHistory: []InputItem{summaryMessage(transcript)}}
}

// summaryMessage renders the transcript as a numbered, marker-wrapped assistant
// message. Each transcript item is one compact JSON line.
func summaryMessage(transcript []InputItem) InputItem {
	lines := make([]string, 0, len(transcript)+4)
	lines = append(lines,
		historySummaryLeadIn,
		defaultHistoryStartMarker,
	)
	// Reasoning rendered as text would bypass the target model's replay rules.
	n := 0
	for _, item := range transcript {
		data, err := session.MarshalInputItem(item)
		if err != nil || session.ProbeItem(data).Type == "reasoning" {
			continue
		}
		n++
		lines = append(lines, strconv.Itoa(n)+". "+string(data))
	}
	if n == 0 {
		lines = append(lines, historyEmptyPlaceholder)
	}
	lines = append(lines, defaultHistoryEndMarker)
	return responses.ResponseInputItemParamOfMessage(strings.Join(lines, "\n"), responses.EasyInputMessageRoleAssistant)
}

// flattenNestedHistory expands any prior nested-history summary message back into
// its underlying transcript, leaving all other items untouched.
func flattenNestedHistory(items []InputItem) []InputItem {
	out := make([]InputItem, 0, len(items))
	for _, item := range items {
		if nested, ok := extractNestedTranscript(item); ok {
			out = append(out, nested...)
			continue
		}
		out = append(out, item)
	}
	return out
}

// extractNestedTranscript parses a marker-wrapped summary back into its items.
// Only the SDK's own summary shape expands; arbitrary marker text could inject history.
func extractNestedTranscript(item InputItem) ([]InputItem, bool) {
	m := item.OfMessage
	if m == nil || m.Role != responses.EasyInputMessageRoleAssistant {
		return nil, false
	}
	content := m.Content.OfString.Or("")
	if !strings.HasPrefix(content, historySummaryLeadIn) {
		return nil, false
	}
	_, rest, foundStart := strings.Cut(content, defaultHistoryStartMarker)
	body, _, foundEnd := strings.CutLast(rest, defaultHistoryEndMarker)
	if !foundStart || !foundEnd {
		return nil, false
	}
	var parsed []InputItem
	sawUnparsable := false
	for line := range strings.SplitSeq(body, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || line == historyEmptyPlaceholder {
			continue
		}
		line = stripLineNumber(line)
		it, err := session.UnmarshalInputItem([]byte(line))
		if err != nil {
			sawUnparsable = true
			continue
		}
		parsed = append(parsed, it)
	}
	if sawUnparsable {
		// One loss policy: a transcript with ANY undecodable line is kept verbatim,
		// rather than flattening the readable subset and silently dropping the rest.
		return nil, false
	}
	return parsed, true
}

// stripLineNumber removes a leading "N. " prefix produced by summaryMessage.
func stripLineNumber(line string) string {
	if dot := strings.Index(line, ". "); dot > 0 {
		if _, err := strconv.Atoi(line[:dot]); err == nil {
			return line[dot+2:]
		}
	}
	return line
}
