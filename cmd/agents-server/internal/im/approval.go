package im

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/zzir/agents-go/cmd/agents-server/internal/bridge"
	"github.com/zzir/agents-go/cmd/agents-server/internal/im/slack"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
)

func (s *Service) approvalPosts(ctx context.Context, r *store.IMRun) ([]store.IMOutbound, error) {
	p, err := s.runner.Deps.PendingApprovals.Get(ctx, r.ID)
	if err != nil {
		return nil, err
	}
	a, err := s.db.GetAccount(ctx, r.AccountID)
	if err != nil {
		return nil, err
	}
	calls := p.ParsedToolCalls()
	posts := make([]store.IMOutbound, 0, len(calls))
	for i, call := range calls {
		summary, safe := approvalSummary(call)
		buttons := safe && len(a.Approvers) > 0 && (!strings.HasPrefix(r.ChannelID, "D") || slices.Contains(a.Approvers, r.Initiator))
		text := fmt.Sprintf("Approval requested (%d/%d). %s", i+1, len(calls), summary)
		if buttons {
			text += " Approve once only if you have verified the request. Details are private to the workbench owner."
		} else {
			text += " Waiting for the workbench owner to review this request."
		}
		if s.baseURL != "" {
			text += " " + s.baseURL + "/#/session/" + r.SessionID
		}
		card := &store.IMApproval{CallID: call.ToolCallID, ApprovalID: call.ApprovalID, Buttons: buttons}
		posts = append(posts, store.IMOutbound{Kind: "approval", Text: text, Part: i + 1, Parts: len(calls), Approval: card})
	}
	return posts, nil
}

// Only fixed descriptions go to the original audience. Neither command
// arguments nor model-supplied filenames or tool names are public metadata.
func approvalSummary(call store.PendingToolCall) (string, bool) {
	switch call.ToolName {
	case "exec_command":
		return "Run a shell command in the linked workspace.", true
	case "write_file":
		return "Write a file in the linked workspace.", true
	case "apply_patch":
		return "Apply a patch to the linked workspace.", true
	case "submit_plan":
		return "Review a proposed plan before allowing changes.", false
	case "memory_write", "memory_append", "memory_edit", "memory_move", "memory_delete":
		return memorySummary(call)
	default:
		return "Invoke a tool configured for this assistant.", true
	}
}

func memorySummary(call store.PendingToolCall) (string, bool) {
	p := call.MemoryPreview
	if p == nil || p.Error != "" || p.Version == "" {
		return "Review a memory change.", false
	}
	kind, _, _ := strings.Cut(p.Path, "/")
	var audience string
	switch kind {
	case "agent":
		audience = "all workbench and Slack conversations using this agent"
	case "chat":
		audience = "all threads at this location for this assistant"
	case "session":
		audience = "this conversation"
	default:
		return "Review a memory change.", false
	}
	// Only the fixed index has a public name. A single index deletion
	// has no private diff or unknown set of children to review.
	if call.ToolName == "memory_delete" && len(p.Paths) == 1 && p.Paths[0] == p.Path && p.Path == kind+"/MEMORY.md" {
		return fmt.Sprintf("Delete %s/MEMORY.md (version %s). This affects %s.", kind, p.Version, audience), true
	}
	return fmt.Sprintf("Change memory (version %s). This affects resources shared by %s.", p.Version, audience), false
}

func (s *Service) approvalAction(ctx context.Context, client *slack.Client, a *store.IMAccount, in *store.IMInbound) error {
	err := s.decide(ctx, client, a, in)
	if err == nil {
		s.Wake(a.ID)
		return nil
	}
	if e, ok := errors.AsType[*slack.Error](err); ok && !e.Retryable || errors.Is(err, store.ErrIMAccess) || errors.Is(err, store.ErrNotFound) || errors.Is(err, bridge.ErrIMBinding) {
		return s.db.Reject(ctx, *in, "invalid approval", nil)
	}
	return err
}

func (s *Service) decide(ctx context.Context, client *slack.Client, a *store.IMAccount, in *store.IMInbound) error {
	if in.Reason != "" || (in.ActionID != slack.ApproveAction && in.ActionID != slack.RejectAction) {
		return store.ErrIMAccess
	}
	card, err := s.db.ApprovalForClick(ctx, a, in)
	if err != nil {
		return err
	}
	pending, call, err := s.runner.Deps.PendingApprovals.FindCall(ctx, card.RunID, card.CallID)
	if err != nil {
		return err
	}
	if pending.SessionID != card.SessionID || call.ApprovalID != card.ApprovalID {
		return store.ErrNotFound
	}
	ch, err := client.Channel(ctx, in.ChannelID)
	if err != nil {
		return err
	}
	if !ch.Allowed(a.TeamID, in.UserID) || !ch.DM && len(a.Channels) > 0 && !slices.Contains(a.Channels, in.ChannelID) {
		return store.ErrIMAccess
	}
	user, err := client.User(ctx, in.UserID)
	if err != nil {
		return err
	}
	if !user.Member(a.TeamID) {
		return store.ErrIMAccess
	}
	if !ch.DM {
		member, err := client.IsMember(ctx, in.ChannelID, in.UserID)
		if err != nil {
			return err
		}
		if !member {
			return store.ErrIMAccess
		}
	}
	return s.runner.ResolveSlackCall(ctx, pending, call, in, in.ActionID == slack.ApproveAction)
}

// Changing an existing card is idempotent, including after a lost edit
// receipt. Never post a second approval or address a different installation.
func (s *Service) updateApprovalCards(ctx context.Context, client *slack.Client, a *store.IMAccount) {
	rows, err := s.db.CardUpdates(ctx, a)
	if err != nil {
		return
	}
	for _, u := range rows {
		if ctx.Err() != nil {
			return
		}
		ch, err := client.Channel(ctx, u.ChannelID)
		if err != nil || !ch.Allowed(a.TeamID, u.UserID) || !ch.DM && len(a.Channels) > 0 && !slices.Contains(a.Channels, u.ChannelID) {
			continue
		}
		if _, err := s.db.CheckAccount(ctx, a.ID, a.Version); err != nil {
			return
		}
		text := "This approval request is no longer active."
		switch u.Status {
		case "approved":
			text = "Approved once."
		case "rejected":
			text = "Rejected."
		case "expired":
			text = "This approval request expired."
		case "replaced":
			text = "This request has been superseded. Use the latest approval request."
		}
		if err := client.Update(ctx, u.ChannelID, u.PostedTS, text); err == nil {
			_ = s.db.CardUpdated(ctx, u)
		}
	}
}
