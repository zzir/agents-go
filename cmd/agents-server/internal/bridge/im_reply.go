package bridge

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/zzir/agents-go/agents"
)

const chatReplyGuidance = `Only reply_to_chat sends a Slack answer. Ordinary assistant text stays in the workbench.
After all other tools finish, call reply_to_chat once, alone, with the complete answer. Keep memory operations, internal memory paths, review decisions and reviewer details out of the message.
When organizing action items, preserve the supplied deadlines and weekdays. Omit unsolicited advice and inferred dates or dependencies unless asked.`

func (im *imExecution) canReply() bool {
	return im != nil && im.run != nil && im.run.Source != "task" &&
		(im.run.Destination == "thread" || im.run.Destination == "root")
}

const chatReplyTool = "reply_to_chat"

type chatReplyArgs struct {
	Message string `json:"message" jsonschema:"The complete Slack answer in Markdown for the current conversation."`
}

// Reject an attempted audience override even when the provider ignores strict schemas.
func (a *chatReplyArgs) UnmarshalJSON(data []byte) error {
	type args chatReplyArgs
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	return dec.Decode((*args)(a))
}

// No network I/O here. The runner still has to check the output and commit the turn.
func replyToChatTool() *agents.Tool {
	return agents.NewTool(chatReplyTool, "Finish with one Slack answer. Call alone after all other work. Never include memory or approval receipts.",
		func(_ context.Context, _ *agents.ToolContext, args chatReplyArgs) (agents.ToolResult, error) {
			if strings.TrimSpace(args.Message) == "" {
				return agents.ToolResult{}, errors.New("a Slack reply needs a non-empty message")
			}
			out := agents.TextResult(args.Message).WithDisplay("markdown")
			out.Terminate = true
			return out, nil
		})
}

// A mixed batch can continue, and a later turn can supersede a terminal call.
// Use only the checked final output, never the arguments or raw tool output.
func chatReply(res *agents.RunResult) string {
	if len(res.TerminalTools) != 1 || res.TerminalTools[0] != chatReplyTool {
		return ""
	}
	return res.FinalOutputString()
}
