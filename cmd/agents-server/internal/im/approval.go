package im

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/zzir/agents-go/agents/memory"
	"github.com/zzir/agents-go/cmd/agents-server/internal/bridge"
	"github.com/zzir/agents-go/cmd/agents-server/internal/im/slack"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
)

func (s *Service) approvalPosts(ctx context.Context, r *store.IMRun) ([]store.IMOutbound, error) {
	a, err := s.db.GetAccount(ctx, r.AccountID)
	if err != nil {
		return nil, err
	}
	private := r.PrivateReview(a)
	if !private && (r.Destination != "thread" || r.Source == "followup" || s.automaticReply(ctx, r)) {
		return nil, nil
	}
	p, err := s.runner.Deps.PendingApprovals.Get(ctx, r.ID)
	if err != nil {
		return nil, err
	}
	calls := p.ParsedToolCalls()
	if !private && !strings.HasPrefix(r.ChannelID, "D") {
		// Count only visible calls. The owner can still decide all calls in the workbench.
		calls = slices.DeleteFunc(calls, store.PendingToolCall.MemoryTool)
	}
	posts := make([]store.IMOutbound, 0, len(calls))
	for i, call := range calls {
		if private {
			text, buttons := reviewerNotice(call, i+1, len(calls))
			card := &store.IMApproval{CallID: call.ToolCallID, ApprovalID: call.ApprovalID, DMButtons: buttons}
			posts = append(posts, store.IMOutbound{Kind: "approval_dm", Text: text, Part: i + 1, Parts: len(calls), Approval: card})
			continue
		}
		summary, safe := approvalSummary(call)
		buttons := !a.UnifiedApprovals && safe && len(a.Approvers) > 0 && (!strings.HasPrefix(r.ChannelID, "D") || slices.Contains(a.Approvers, r.Initiator))
		text := fmt.Sprintf("Approval requested (%d/%d). %s", i+1, len(calls), summary)
		card := &store.IMApproval{CallID: call.ToolCallID, ApprovalID: call.ApprovalID, Buttons: buttons}
		if r.CanNotifyDM(a.DMApprover) {
			card.DMText, card.DMButtons = reviewerNotice(call, i+1, len(calls))
			text += " A designated reviewer can see your Slack identity and the type of operation."
		}
		switch {
		case buttons:
			text += " Approve once only if you have verified the request. Details are private to the workbench owner."
		case card.DMButtons:
			text += " Waiting for approval."
		default:
			text += " Waiting for the workbench owner to review this request."
		}
		if s.baseURL != "" {
			text += " " + s.baseURL + "/#/session/" + r.SessionID
		}
		posts = append(posts, store.IMOutbound{Kind: "approval", Text: text, Part: i + 1, Parts: len(calls), Approval: card})
	}
	return posts, nil
}

// A reviewer outside the conversation gets only the operation category.
// Even the version and scope of a private memory change stay in the original DM.
func reviewerNotice(call store.PendingToolCall, part, parts int) (string, bool) {
	summary, _ := approvalSummary(call)
	var allow bool
	switch call.ToolName {
	case "memory_view", "memory_search", "read_file", "list_files":
		allow = true
	default:
		if strings.HasPrefix(call.ToolName, "memory_") {
			summary = "Review a private memory change."
		}
	}
	text := fmt.Sprintf("Approval requested (%d/%d). %s", part, parts, summary)
	if !allow {
		return text + " The workbench owner must review the details and decide there.", false
	}
	return text + " Approve once only if you have verified the request. Only the workbench owner can see the full details.", true
}

// Only fixed descriptions go to the original audience. Neither command
// arguments nor model-supplied filenames or tool names are public metadata.
func approvalSummary(call store.PendingToolCall) (string, bool) {
	switch call.ToolName {
	case "memory_view":
		return "Read memory available to this assistant.", true
	case "memory_search":
		return "Search memory available to this assistant.", true
	case "read_file":
		return "Read a file in the linked workspace.", true
	case "list_files":
		return "List files in the linked workspace.", true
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
	ch, err := client.Channel(ctx, in.ChannelID)
	if err != nil {
		return err
	}
	if in.ThreadTS == in.MessageTS && !ch.DM || !allowedConversation(a, ch, in.UserID) {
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
	if in.ThreadTS == in.MessageTS {
		run, err := s.db.GetRun(ctx, card.RunID)
		if err != nil {
			return err
		}
		if a.DMApprover != in.UserID || run.SessionGen != card.SessionGen || run.Version != a.Version || run.AccountID != a.ID ||
			(!run.CanNotifyDM(in.UserID) && !run.PrivateReview(a)) {
			return store.ErrIMAccess
		}
		if err := s.checkReviewSource(ctx, client, run, in.UserID); err != nil {
			return err
		}
		if card.MemoryReview() {
			err = s.db.DecideSlackMemory(ctx, a, card, in, in.ActionID == slack.ApproveAction)
			if err == nil {
				s.MemoryProposalsChanged(a.OwnerID)
			} else if errors.Is(err, memory.ErrConflict) || errors.Is(err, memory.ErrNotFound) || errors.Is(err, memory.ErrInvalid) || errors.Is(err, store.ErrMemoryLimit) || errors.Is(err, store.ErrMemoryTooLarge) {
				_ = client.Ephemeral(ctx, in.ChannelID, in.ThreadTS, in.UserID, "Memory was not changed. Reject this proposal or review it in the workbench.")
				return store.ErrIMAccess
			}
			return err
		}
	}
	pending, call, err := s.runner.Deps.PendingApprovals.FindCall(ctx, card.RunID, card.CallID)
	if err != nil {
		return err
	}
	if pending.SessionID != card.SessionID || call.ApprovalID != card.ApprovalID {
		return store.ErrNotFound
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
		if err != nil || u.Direct && !ch.DM || !allowedConversation(a, ch, u.UserID) {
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
		if u.Memory && u.Status == "approved" {
			text = "Memory updated."
		} else if u.Memory && u.Status == "rejected" {
			text = "Memory proposal rejected."
		}
		if err := client.Update(ctx, u.ChannelID, u.PostedTS, text); err == nil {
			_ = s.db.CardUpdated(ctx, u)
		}
	}
}

// sendApprovalDM sends an independent notice. Neither the requester nor
// their transcript, session binding or reply destination changes.
func (s *Service) sendApprovalDM(ctx context.Context, client *slack.Client, a *store.IMAccount, r *store.IMRun, p *store.IMOutbound) error {
	memoryCard := p.Pause == 0
	if (!r.CanNotifyDM(a.DMApprover) && !r.PrivateReview(a)) || p.UserID != a.DMApprover || r.Version != a.Version ||
		p.SessionID != r.SessionID || memoryCard && r.Status != "completed" || !memoryCard && (r.Status != "paused" || r.Pause != p.Pause) {
		return s.db.Receipt(ctx, p, "cancelled", "", "expired", 0)
	}
	channel, err := s.reviewerChannel(ctx, client, a, r, p)
	if err != nil {
		if e, ok := errors.AsType[*slack.Error](err); ok && e.Retryable {
			return err
		}
		return s.db.Receipt(ctx, p, "failed", "", "reviewer DM unavailable", 0)
	}
	if _, err := s.db.CheckAccount(ctx, a.ID, a.Version); err != nil {
		return err
	}
	button, err := s.db.ApprovalToken(ctx, p)
	if errors.Is(err, store.ErrNotFound) {
		return s.db.Receipt(ctx, p, "cancelled", "", "expired", 0)
	}
	if err != nil {
		return err
	}
	notice := slack.Post{ChannelID: channel, Requester: r.Initiator, ApprovalToken: button, Markdown: p.Text, Ref: p.ID}
	link := "/#/session/" + r.SessionID
	if !strings.HasPrefix(r.ChannelID, "D") {
		notice.ReviewChannel = r.ChannelID
	}
	if r.Source == "schedule" || r.Source == "followup" || r.Initiator == "" || r.Source == "wake" && r.Proactive && !s.automaticReply(ctx, r) {
		notice.ScheduledReview, notice.Requester = true, ""
		link = "/#/im/scheduled"
	}
	if memoryCard {
		proposal, err := s.db.MemoryReviewForPost(ctx, a, p)
		if errors.Is(err, store.ErrNotFound) || errors.Is(err, store.ErrIMAccess) {
			return s.db.Receipt(ctx, p, "cancelled", "", "expired", 0)
		}
		if err != nil {
			return err
		}
		notice.Markdown, notice.ReviewPreview = memoryNotice(proposal)
		if (notice.ReviewPreview != "") != (button != "") {
			return store.ErrIMAccess
		}
		link = "/#/im"
	}
	if s.baseURL != "" {
		notice.WorkbenchURL = s.baseURL + link
	}
	p.ChannelID = channel
	if err := s.db.Sending(ctx, p, a.Version); err != nil {
		return err
	}
	ts, err := client.PostApprovalDM(ctx, notice)
	status, code, delay := deliveryResult(err, p.Attempts)
	return s.recordReceipt(ctx, p, status, ts, code, delay)
}

func memoryNotice(p *store.IMMemoryProposal) (string, string) {
	path, text, ok := p.SlackPreview()
	if !ok {
		return "Memory change · Review in the workbench.", ""
	}
	scope := "this thread"
	if p.Scope.Kind == store.MemoryScopeChat {
		scope = "all threads in this channel"
	}
	verb := "Create"
	if p.Change.Op == "append" {
		verb = "Append to"
	}
	return "Memory proposal · " + scope + " · Expires " + p.ExpiresAt.UTC().Format("02 Jan 15:04 UTC"),
		verb + " " + path + "\n\n" + text
}

func (s *Service) checkReviewSource(ctx context.Context, client *slack.Client, r *store.IMRun, reviewer string) error {
	if err := s.checkRun(ctx, r); err != nil {
		return err
	}
	if !strings.HasPrefix(r.ChannelID, "D") {
		member, err := client.IsMember(ctx, r.ChannelID, reviewer)
		if err != nil {
			return err
		}
		if !member {
			return store.ErrIMAccess
		}
	}
	return nil
}

func (s *Service) reviewerChannel(ctx context.Context, client *slack.Client, a *store.IMAccount, r *store.IMRun, p *store.IMOutbound) (string, error) {
	if err := s.checkReviewSource(ctx, client, r, p.UserID); err != nil {
		return "", err
	}
	user, err := client.User(ctx, p.UserID)
	if err != nil {
		return "", err
	}
	if !user.Member(a.TeamID) {
		return "", store.ErrIMAccess
	}
	channel := p.ChannelID
	if channel == "" {
		channel, err = client.OpenDM(ctx, user.ID)
		if err != nil {
			return "", err
		}
	}
	ch, err := client.Channel(ctx, channel)
	if err != nil {
		return "", err
	}
	if !ch.DM || !ch.Allowed(a.TeamID, user.ID) || !strings.HasPrefix(channel, "D") || (channel == r.ChannelID && r.Initiator != user.ID) {
		return "", store.ErrIMAccess
	}
	return channel, nil
}
