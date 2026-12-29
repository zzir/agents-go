package participation

import (
	"strings"
	"testing"

	"github.com/zzir/agents-go/cmd/agents-server/internal/im/slack"
)

func TestDecisionContextBounds(t *testing.T) {
	messages := []slack.Message{{Text: "older"}}
	for range 7 {
		messages = append(messages, slack.Message{Text: "question", Files: []string{"private.md"}})
	}
	messages = append(messages, slack.Message{BotID: "B", Text: strings.Repeat("界", 601)})
	want := strings.Repeat("member: [Unread attachment]\nquestion\n", 7) + "assistant: " + strings.Repeat("界", 600)
	if got := DecisionContext(slack.History{Messages: messages}); got != want {
		t.Fatalf("unexpected classifier input: %q", got)
	}
}
