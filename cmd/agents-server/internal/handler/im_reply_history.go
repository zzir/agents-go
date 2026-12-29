package handler

import (
	"strings"

	"github.com/zzir/agents-go/cmd/agents-server/internal/im/slack"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
)

// IMReply is the answer prepared for Slack. Delivery receipts track whether it arrived.
type IMReply struct {
	// Text is the full checked answer or a server-generated follow-up receipt.
	Text string `json:"text"`
	// Truncated means the planned Slack text fragments omit part of the answer.
	Truncated bool `json:"truncated,omitempty"`
}

func imReplyHistory(sess *store.Session, runs []store.IMRun, posts []store.IMOutbound) map[string]IMReply {
	byRun := make(map[string]*store.IMRun)
	for i := range runs {
		r := &runs[i]
		if r.ID == "" || r.Withheld || r.SessionID != sess.ID || r.SessionGen != sess.Gen ||
			r.AccountID != sess.IMAccountID || r.PlaceID != sess.IMPlaceID ||
			(r.Destination != "thread" && r.Destination != "root") {
			continue
		}
		byRun[r.ID] = r
	}

	replies := make(map[string]IMReply)
	for i := range posts {
		p := &posts[i]
		// A silent run still stores its result. Require the first reply for this exact segment.
		r := byRun[p.RunID]
		if r == nil || p.Kind != "reply" || p.Part != 1 || p.Archived || p.Pause != r.Pause ||
			p.SessionID != r.SessionID || p.AccountID != r.AccountID || p.Generation != r.Generation ||
			p.ScheduleRunID != r.ScheduleRunID || p.Root != (r.Destination == "root") ||
			p.ChannelID != r.ChannelID || p.ThreadTS != r.ThreadTS || p.UserID != r.Initiator {
			continue
		}
		switch {
		case r.Status == "completed" && strings.TrimSpace(r.Result) != "":
			reply := IMReply{Text: r.Result}
			if p.Parts > 1 && (p.File == nil || p.File.Stage == "fallback") {
				_, omitted := slack.SplitWithOmission(r.Result)
				reply.Truncated = omitted > 0
			}
			replies[r.ID] = reply
		case r.Status == "failed" && r.DirectRequest() && p.Parts == 1 && p.File == nil && p.Text != "":
			// Scheduling can succeed before the model fails. Only the server's receipt is a reply.
			replies[r.ID] = IMReply{Text: p.Text}
		}
	}
	return replies
}
