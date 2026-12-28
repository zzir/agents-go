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
		if call.RequesterConfirmation {
			if !a.TieredApprovals || !r.DirectRequest() || call.ToolName != "schedule_followup" || call.FollowupAt == nil {
				return nil, store.ErrIMAccess
			}
			detail, err := s.followupReview(ctx, a, r, call, true)
			if err != nil {
				return nil, err
			}
			text := "Confirm this one-time channel post? Only the requester can decide in Slack.\n" + detail
			card := &store.IMApproval{CallID: call.ToolCallID, ApprovalID: call.ApprovalID, Buttons: true}
			posts = append(posts, store.IMOutbound{Kind: "approval", Text: text, Part: i + 1, Parts: len(calls), Approval: card})
			continue
		}
		if private {
			text, buttons := reviewerNotice(r, a, call, i+1, len(calls))
			card := &store.IMApproval{CallID: call.ToolCallID, ApprovalID: call.ApprovalID, DMButtons: buttons}
			posts = append(posts, store.IMOutbound{Kind: "approval_dm", Text: text, Part: i + 1, Parts: len(calls), Approval: card})
			continue
		}
		summary, safe := approvalSummary(call)
		if followupCall(call) {
			detail, err := s.followupReview(ctx, a, r, call, true)
			if err != nil {
				return nil, err
			}
			summary += "\n" + detail + "\n"
		}
		buttons := !a.TieredApprovals && !a.UnifiedApprovals && safe && len(a.Approvers) > 0 && (!strings.HasPrefix(r.ChannelID, "D") || slices.Contains(a.Approvers, r.Initiator))
		text := fmt.Sprintf("Approval requested (%d/%d). %s", i+1, len(calls), summary)
		card := &store.IMApproval{CallID: call.ToolCallID, ApprovalID: call.ApprovalID, Buttons: buttons}
		if r.CanNotifyDM(a.DMApprover) {
			card.DMText, card.DMButtons = reviewerNotice(r, a, call, i+1, len(calls))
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

// Keep the preview out of delivery history and Slack's notification fallback.
func reviewerNotice(r *store.IMRun, a *store.IMAccount, call store.PendingToolCall, part, parts int) (string, bool) {
	prefix := fmt.Sprintf("Approval requested (%d/%d). ", part, parts)
	path, _, allow := r.DMReview(a, call)
	if path != "" {
		if a.TieredApprovals {
			return prefix + "Save this addition to this channel only?", true
		}
		if call.MemoryPreview.Alternative != nil {
			return prefix + "Review this memory addition.", true
		}
		return prefix + "Add to memory for " + memoryAudience(path) + "?", true
	}
	summary, _ := approvalSummary(call)
	if allow {
		return prefix + summary + " Approve once only if you have verified the request. Only the workbench owner can see the full details.", true
	}
	if strings.HasPrefix(call.ToolName, "memory_") {
		switch {
		case r.Source != "slack" || strings.HasPrefix(r.ChannelID, "D"):
			summary = "Review a private memory change."
		case a.TieredApprovals && call.MemoryPreview != nil && strings.HasPrefix(call.MemoryPreview.Path, store.MemoryScopeAgent+"/"):
			summary = "Review a change to memory shared by this connection."
		case !a.AllowsMember(a.DMApprover):
			summary = "Reviewing memory here requires permission to ask this bot."
		default:
			summary = "Only new notes and additions shown in full can be approved here."
		}
	}
	return prefix + summary + " The workbench owner must review this request.", false
}

func followupCall(call store.PendingToolCall) bool {
	return call.ToolName == "schedule_followup" || call.ToolName == "cancel_followup"
}

// The preview uses a checked excerpt or a saved task name. A separate
// reviewer of another member's DM cannot see that member's message.
func (s *Service) followupReview(ctx context.Context, a *store.IMAccount, r *store.IMRun, call store.PendingToolCall, showTask bool) (string, error) {
	t, quote, err := s.runner.FollowupReview(ctx, r, a.BotUserID, call)
	if err != nil {
		return "", err
	}
	detail := bridge.FollowupKind(t.FixedMessage) + " · " + bridge.FollowupDestination(t.PostToChannel) + "\n" + bridge.FollowupTime(t, r.RequestZone)
	if !showTask {
		return detail + "\nPrivate task · Review the details in the workbench.", nil
	}
	if call.RequesterConfirmation && (!t.PostToChannel || !t.RunAt.Equal(*call.FollowupAt)) {
		return "", store.ErrIMAccess
	}
	switch {
	case t.FixedMessage:
		detail += "\nMessage · " + t.Brief
	case call.RequesterConfirmation:
		detail += "\nTask at the scheduled time · " + t.Brief
		if t.Silent {
			detail += "\nSkip empty reports."
		}
	default:
		detail += "\nTask · " + t.Name
	}
	if quote != "" {
		excerpt := []rune(strings.Join(strings.Fields(quote), " "))
		detail += "\nChannel request · " + string(excerpt[:min(220, len(excerpt))])
		if len(excerpt) > 220 {
			detail += "…"
		}
	}
	return detail, nil
}

// Fixed descriptions keep command arguments and filenames private.
func approvalSummary(call store.PendingToolCall) (string, bool) {
	switch call.ToolName {
	case "schedule_followup":
		return "Schedule a one-time follow-up.", true
	case "cancel_followup":
		return "Cancel the requester's pending follow-up.", true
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
	if errors.Is(err, store.ErrIMRequesterOnly) {
		if err := s.db.Reject(ctx, *in, "requester confirmation only", nil); err != nil {
			return err
		}
		return client.Ephemeral(ctx, in.ChannelID, in.ThreadTS, in.UserID, "Only the requester can confirm or decline this channel post.")
	}
	if e, ok := errors.AsType[*slack.Error](err); ok && !e.Retryable || errors.Is(err, store.ErrIMAccess) || errors.Is(err, store.ErrNotFound) || errors.Is(err, bridge.ErrIMBinding) {
		return s.db.Reject(ctx, *in, "invalid approval", nil)
	}
	return err
}

func (s *Service) decide(ctx context.Context, client *slack.Client, a *store.IMAccount, in *store.IMInbound) error {
	if in.Reason != "" || !slack.ReviewAction(in.ActionID) {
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
	if err := checkChannelMember(ctx, client, ch, in.UserID); err != nil {
		return err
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
			err = s.db.DecideSlackMemory(ctx, a, card, in, in.ActionID != slack.RejectAction)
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
	return s.runner.ResolveSlackCall(ctx, pending, call, in, in.ActionID != slack.RejectAction)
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
		text := "This approval request is no longer active."
		var token string
		if strings.HasPrefix(u.Status, "request_") {
			text, token = s.requestEdit(ctx, client, a, u)
			if text == "" {
				continue
			}
		}
		switch u.Status {
		case "approved":
			text = "Approved once."
		case "confirmed":
			text = "Channel post confirmed by the requester."
		case "declined":
			text = "Channel post declined."
		case "saved":
			text = requestNotice(ctx, client, a, store.RequestSaved)
		case "unchanged":
			text = requestNotice(ctx, client, a, store.RequestSaveFailed)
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
		if _, err := s.db.CheckAccount(ctx, a.ID, a.Version); err != nil {
			return
		}
		if err := client.UpdateApproval(ctx, u.ChannelID, u.PostedTS, text, token); err == nil {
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
	button, call, err := s.db.DMApprovalForPost(ctx, p)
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
		if a.TieredApprovals && proposal.Scope.Mount() != store.MemoryScopeChat {
			notice.Markdown = "Memory change · Review in the workbench."
		} else {
			notice.ChannelMemory = a.TieredApprovals && proposal.Preview.Alternative != nil && button != ""
			setProposalNotice(&notice, proposal)
		}
		if (notice.ReviewPreview != "") != (button != "") {
			return store.ErrIMAccess
		}
		link = "/#/im"
	} else if call != nil {
		path, text, ok := r.DMReview(a, *call)
		if !ok {
			return s.db.Receipt(ctx, p, "cancelled", "", "expired", 0)
		}
		if path != "" {
			notice.ChannelMemory = a.TieredApprovals && call.MemoryPreview.Alternative != nil
			setMemoryAddition(&notice, call.MemoryPreview, text, slack.QuotesMessage(r.Original, a.BotUserID, text))
		}
		if followupCall(*call) {
			detail, err := s.followupReview(ctx, a, r, *call, notice.ReviewChannel != "" || r.Initiator == p.UserID)
			if errors.Is(err, store.ErrNotFound) || errors.Is(err, store.ErrIMAccess) {
				return s.db.Receipt(ctx, p, "cancelled", "", "expired", 0)
			}
			if err != nil {
				return err
			}
			if notice.ReviewChannel != "" {
				notice.ReviewPreview = detail
			} else {
				notice.Markdown += "\n" + detail
			}
		}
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
