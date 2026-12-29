package review

import (
	"context"
	"strings"

	"github.com/zzir/agents-go/cmd/agents-server/internal/bridge"
	"github.com/zzir/agents-go/cmd/agents-server/internal/im/slack"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
)

// ProposalPreview requires a matching approval token for any inline memory preview.
func ProposalPreview(notice *slack.Post, a *store.IMAccount, proposal *store.IMMemoryProposal) error {
	if a.TieredApprovals && proposal.Scope.Mount() != store.MemoryScopeChat {
		notice.Markdown = "Memory change · Review in the workbench."
	} else {
		notice.ChannelMemory = a.TieredApprovals && proposal.Preview.Alternative != nil && notice.ApprovalToken != ""
		setProposalNotice(notice, proposal)
	}
	if (notice.ReviewPreview != "") != (notice.ApprovalToken != "") {
		return store.ErrIMAccess
	}
	return nil
}

// ToolPreview adds only the tool details visible to this reviewer.
func ToolPreview(ctx context.Context, runner *bridge.Runner, notice *slack.Post, a *store.IMAccount, r *store.IMRun, call *store.PendingToolCall, reviewer string) error {
	path, text, ok := r.DMReview(a, *call)
	if !ok {
		return store.ErrIMAccess
	}
	if path != "" {
		notice.ChannelMemory = a.TieredApprovals && call.MemoryPreview.Alternative != nil
		setMemoryAddition(notice, call.MemoryPreview, text, slack.QuotesMessage(r.Original, a.BotUserID, text))
	}
	if followupCall(*call) {
		detail, err := followupReview(ctx, runner, a, r, *call, notice.ReviewChannel != "" || r.Initiator == reviewer)
		if err != nil {
			return err
		}
		if notice.ReviewChannel != "" {
			notice.ReviewPreview = detail
		} else {
			notice.Markdown += "\n" + detail
		}
	}
	return nil
}

func setProposalNotice(notice *slack.Post, p *store.IMMemoryProposal) {
	path, text, ok := p.SlackPreview()
	if !ok {
		notice.Markdown = "Memory change · Review in the workbench."
		return
	}
	notice.Markdown = "Memory proposal"
	if p.Preview.Alternative == nil {
		notice.Markdown += " · " + memoryAudience(path)
	}
	notice.Markdown += " · Expires " + p.ExpiresAt.UTC().Format("02 Jan 15:04 UTC")
	setMemoryAddition(notice, &p.Preview, text, false)
}

func setMemoryAddition(notice *slack.Post, p *store.MemoryPreview, text string, quoted bool) {
	destination := func(path, version string) string {
		if version == "new" {
			return "Create " + path
		}
		return "Append to " + path
	}
	label := destination(p.Path, p.Version)
	if notice.ChannelMemory {
		notice.Markdown += " Only the workbench owner can publish to Agent memory."
	} else if alt := p.Alternative; alt != nil {
		notice.MemoryChoice = true
		label = "Suggested · " + label + "\nAlternative · " + destination(alt.Path, alt.Version)
		notice.Markdown += " Choose where to save. Agent memory is shared across all current and future channels on this connection. Channel memory stays in the source channel."
	} else {
		notice.AgentMemory = strings.HasPrefix(p.Path, store.MemoryScopeAgent+"/")
	}
	source := "Agent draft"
	if quoted {
		source = "Excerpt from the request"
	}
	notice.ReviewPreview = label + "\n\n" + source + "\n" + text
}

func memoryAudience(path string) string {
	if strings.HasPrefix(path, store.MemoryScopeAgent+"/") {
		return "all current and future channels on this connection"
	}
	if strings.HasPrefix(path, store.MemoryScopeChat+"/") {
		return "all threads in this channel"
	}
	return "this thread"
}
