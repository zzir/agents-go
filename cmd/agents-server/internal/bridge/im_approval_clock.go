package bridge

import (
	"context"
	"time"

	"github.com/zzir/agents-go/cmd/agents-server/internal/settings"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
)

// A paused batch can only resume as a whole. Never let a sibling decision
// authorize execution after the earliest follow-up is due.
func approvalDeadline(created time.Time, ttl time.Duration, calls []store.PendingToolCall) time.Time {
	var at time.Time
	if ttl > 0 {
		at = created.Add(ttl)
	}
	for _, call := range calls {
		if call.ToolName == "schedule_followup" && call.FollowupAt != nil && (at.IsZero() || call.FollowupAt.Before(at)) {
			at = *call.FollowupAt
		}
	}
	return at
}

// ReapIMApprovals closes overdue direct Slack pauses and returns the next
// deadline. The claim matches the exact pause, even if a newer one replaced it.
func (r *Runner) ReapIMApprovals(ctx context.Context) (time.Time, error) {
	rows, err := r.Deps.PendingApprovals.SlackPauses(ctx)
	if err != nil {
		return time.Time{}, err
	}
	ttl := time.Duration(r.Deps.SettingReader.Int(ctx, settings.KeyApprovalTTLMinutes)) * time.Minute
	var next time.Time
	var checkErr error
	for i := range rows {
		p := &rows[i]
		calls := p.ParsedToolCalls()
		at := approvalDeadline(p.CreatedAt, ttl, calls)
		expired := !at.IsZero() && !time.Now().Before(at)
		if !expired && len(calls) == 1 && calls[0].ToolName == "cancel_followup" {
			available, err := r.Deps.IM.CancellationAvailable(ctx, p.RunID, calls[0])
			if err != nil {
				// A failed lookup must not postpone another request's deadline.
				checkErr = err
			} else {
				expired = !available
			}
		}
		if expired {
			r.abandonApproval(ctx, p, "expired")
		} else if !at.IsZero() && (next.IsZero() || at.Before(next)) {
			next = at
		}
	}
	return next, checkErr
}
