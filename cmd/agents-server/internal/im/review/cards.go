// Package review plans Slack approval cards, private previews and status edits.
package review

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/zzir/agents-go/cmd/agents-server/internal/bridge"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
)

// Posts plans one approval card for each call visible to the selected audience.
func Posts(ctx context.Context, runner *bridge.Runner, baseURL string, a *store.IMAccount, r *store.IMRun) ([]store.IMOutbound, error) {
	private := r.PrivateReview(a)
	p, err := runner.Deps.PendingApprovals.Get(ctx, r.ID)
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
			detail, err := followupReview(ctx, runner, a, r, call, true)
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
			detail, err := followupReview(ctx, runner, a, r, call, true)
			if err != nil {
				return nil, err
			}
			summary += "\n" + detail + "\n"
		}
		buttons := !a.TieredApprovals && !a.UnifiedApprovals && safe && call.SlackReviewable() && len(a.Approvers) > 0 && (!strings.HasPrefix(r.ChannelID, "D") || slices.Contains(a.Approvers, r.Initiator))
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
		if baseURL != "" {
			text += " " + baseURL + "/#/session/" + r.SessionID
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
func followupReview(ctx context.Context, runner *bridge.Runner, a *store.IMAccount, r *store.IMRun, call store.PendingToolCall, showTask bool) (string, error) {
	t, quote, err := runner.FollowupReview(ctx, r, a.BotUserID, call)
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
	case "apply_patch":
		return "Apply a patch to the linked workspace.", true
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
