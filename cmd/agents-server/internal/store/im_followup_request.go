package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/uptrace/bun"
)

// Only checks requested in Slack carry a requester and a cancellable reply.
// The original schedule and its once-only execution remain authoritative.
type imFollowupRequest struct {
	bun.BaseModel `bun:"table:im_followup_requests,alias:fr"`
	RunID         string `bun:"run_id,pk,type:uuid"`
	ScheduleID    string `bun:"schedule_id,type:uuid"`
	Requester     string
	OutboundID    string `bun:"outbound_id,type:uuid,nullzero"`
}

// A channel post keeps the original thread for approvals and cancellation.
// Presence of this immutable row selects a fresh conversation at execution.
type imChannelFollowup struct {
	bun.BaseModel `bun:"table:im_channel_followups"`
	ScheduleID    string `bun:"schedule_id,pk,type:uuid"`
}

// A relative time must keep the requester's zone throughout an approval pause.
type imRequestZone struct {
	bun.BaseModel `bun:"table:im_request_zones"`
	RunID         string `bun:"run_id,pk,type:uuid"`
	TimeZone      string
}

func deleteRequestZones(ctx context.Context, tx bun.Tx, field, id string) error {
	runs := tx.NewSelect().Model((*IMRun)(nil)).Column("id").Where("?=?", bun.Ident(field), id)
	_, err := tx.NewDelete().Model((*imRequestZone)(nil)).Where("run_id IN (?)", runs).Exec(ctx)
	return err
}

func isChannelFollowup(ctx context.Context, db bun.IDB, id string) (bool, error) {
	return db.NewSelect().Model((*imChannelFollowup)(nil)).Where("schedule_id=?", id).Exists(ctx)
}

// ChannelFollowupOrigin resolves the original thread even after a new root
// has replaced the execution's session. Recurring posts have no such origin.
func (s *IMStore) ChannelFollowupOrigin(ctx context.Context, r *IMRun) (string, error) {
	return channelFollowupOrigin(ctx, s.db, r)
}

// ChannelFollowupSession finds the attached source thread whose receipt
// changes when a one-time channel post runs in a separate session.
func (s *IMStore) ChannelFollowupSession(ctx context.Context, accountID, sessionID, tickID string) (string, error) {
	var origin string
	err := s.db.NewSelect().TableExpr("im_schedule_runs AS sr").ColumnExpr("f.session_id").
		Join("JOIN im_channel_followups AS cf ON cf.schedule_id=sr.schedule_id").
		Join("JOIN im_followups AS f ON f.schedule_id=cf.schedule_id AND f.account_version=sr.version").
		Join(`JOIN sessions AS s ON s.id=f.session_id AND s.gen=f.session_gen AND s.im_place_id=f.place_id
			AND s.im_account_id=sr.account_id AND s.owner_id=sr.owner_id`).
		Where("sr.id=? AND sr.account_id=? AND sr.session_id=? AND sr.fire_key='once'", tickID, accountID, sessionID).
		Where("s.im_kind='thread' AND NOT s.hidden AND s.id<>sr.session_id").Scan(ctx, &origin)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return origin, err
}

func channelFollowupOrigin(ctx context.Context, db bun.IDB, r *IMRun) (string, error) {
	var row struct{ FireKey, Parent, Live string }
	err := db.NewSelect().TableExpr("im_schedule_runs AS sr").
		ColumnExpr("sr.fire_key, f.thread_ts AS parent, c.thread_ts AS live").
		Join("LEFT JOIN im_channel_followups AS cf ON cf.schedule_id=sr.schedule_id").
		Join("LEFT JOIN im_followups AS f ON f.schedule_id=cf.schedule_id AND f.account_version=sr.version AND f.place_id=?", r.PlaceID).
		Join("LEFT JOIN im_conversations AS c ON c.session_id=f.session_id AND c.session_gen=f.session_gen AND c.place_id=f.place_id AND c.thread_ts=f.thread_ts").
		Where("sr.id=? AND sr.run_id=? AND sr.account_id=? AND sr.channel_id=?", r.ScheduleRunID, r.ID, r.AccountID, r.ChannelID).
		Where("sr.session_id=? AND sr.session_gen=? AND sr.version=?", r.SessionID, r.SessionGen, r.Version).Scan(ctx, &row)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrIMAccess
	}
	if err != nil || row.FireKey != "once" {
		return "", err
	}
	if row.Parent == "" || row.Live != row.Parent || r.AllowRelay || r.Initiator != "" || r.Destination != "root" || !r.Proactive {
		return "", ErrIMAccess
	}
	return row.Parent, nil
}

// MaxTriggersPerOwner applies to both scheduling entry points.
const MaxTriggersPerOwner = 50

// Check limits under the installation lock, after handling a retried create.
// An edit or cancellation cannot reset the requester's hourly budget.
func checkMemberFollowupLimit(ctx context.Context, tx bun.Tx, r *IMRun) error {
	tiered, err := tieredApprovals(ctx, tx, r.AccountID)
	if err != nil || !tiered {
		return err
	}
	var active, recent int
	err = tx.NewSelect().Model((*imFollowupRequest)(nil)).
		ColumnExpr("COUNT(CASE WHEN s.version=1 AND s.enabled AND (s.last_tick_at IS NULL OR EXISTS (SELECT 1 FROM im_schedule_runs sr WHERE sr.schedule_id=s.id AND sr.status='queued')) THEN 1 END)").
		ColumnExpr("COUNT(CASE WHEN s.created_at>=? THEN 1 END)", time.Now().UTC().Add(-time.Hour)).
		Join("JOIN im_schedules AS s ON s.id=fr.schedule_id").
		Where("s.account_id=? AND fr.requester=?", r.AccountID, r.Initiator).Scan(ctx, &active, &recent)
	if err != nil {
		return err
	}
	if active >= 5 || recent >= 10 {
		return ErrIMFollowupLimit
	}
	return nil
}

// ErrIMFollowupLimit is the per-connection member quota for tiered scheduling.
var ErrIMFollowupLimit = errors.New("member follow-up limit reached")

// SaveRequestedFollowup binds one creation to the original member request
// across approval resumes, new tool call IDs and delivery retries.
func (s *IMStore) SaveRequestedFollowup(ctx context.Context, r *IMRun, t *IMSchedule) error {
	if !r.DirectRequest() || t.ID != "" || t.RunAt == nil || t.Brief == "" || t.Name == "" {
		return ErrIMAccess
	}
	t.RequestID = r.ID
	return s.saveSchedule(ctx, t, r.Version, MaxTriggersPerOwner, r)
}

func checkFollowupRequest(ctx context.Context, tx bun.Tx, a *IMAccount, r *IMRun, t *IMSchedule) error {
	if !t.RunAt.After(time.Now()) || a.ID != r.AccountID || t.SessionID != r.SessionID || t.SessionGen != r.SessionGen ||
		t.ThreadTS != r.ThreadTS || t.ChannelID != r.ChannelID || t.DM && t.UserID != r.Initiator {
		return ErrIMAccess
	}
	if paused, err := imProactivePaused(ctx, tx, imPauseKey); err != nil {
		return err
	} else if paused {
		return ErrIMAccess
	}
	return checkDirectRun(ctx, tx, a, r)
}

func checkDirectRun(ctx context.Context, tx bun.Tx, a *IMAccount, r *IMRun) error {
	var live IMRun
	if err := shareRow(ctx, tx, &live, "id=?", r.ID); err != nil {
		return err
	}
	if !live.DirectRequest() || live.Status != "running" || live.Withheld || !a.AllowsMember(live.Initiator) ||
		live.AccountID != a.ID || live.Version != a.Version || live.AgentConfigID != a.AgentConfigID ||
		live.Initiator != r.Initiator || live.SessionID != r.SessionID || live.SessionGen != r.SessionGen ||
		live.ChannelID != r.ChannelID || live.ThreadTS != r.ThreadTS || live.PlaceID != r.PlaceID {
		return ErrIMAccess
	}
	return nil
}

// A workbench edit transfers management back to the owner. Never let a
// pending Slack decision apply to a revised instruction or another thread.
func pendingRequests(db bun.IDB, model any, r *IMRun) *bun.SelectQuery {
	return joinFollowups(db, model).
		Join("JOIN im_followup_requests AS fr ON fr.schedule_id=im_schedules.id").
		Where("im_schedules.account_id=? AND im_schedules.channel_id=? AND fr.requester=?", r.AccountID, r.ChannelID, r.Initiator).
		Where("f.account_version=? AND f.place_id=? AND f.thread_ts=?", r.Version, r.PlaceID, r.ThreadTS).
		Where("c.session_id=? AND c.session_gen=?", r.SessionID, r.SessionGen).
		Where("im_schedules.enabled AND im_schedules.version=1").
		Where("im_schedules.last_tick_at IS NULL OR EXISTS (SELECT 1 FROM im_schedule_runs sr WHERE sr.schedule_id=im_schedules.id AND sr.status='queued')")
}

// RequestedFollowups returns just the requester's cancellable checks in this thread.
func (s *IMStore) RequestedFollowups(ctx context.Context, r *IMRun) ([]IMSchedule, error) {
	if !r.DirectRequest() {
		return nil, ErrIMAccess
	}
	var rows []IMSchedule
	err := pendingRequests(s.db, &rows, r).ColumnExpr("im_schedules.id, im_schedules.name, f.run_at, f.time_zone, cf.schedule_id IS NOT NULL AS post_to_channel, fm.schedule_id IS NOT NULL AS fixed_message, CASE WHEN fm.schedule_id IS NOT NULL THEN im_schedules.brief ELSE '' END AS brief").OrderExpr("f.run_at, im_schedules.id").Scan(ctx)
	return rows, err
}

// PendingFollowupForRun returns only the time and delivery mode needed for
// a receipt if the original request failed after committing its schedule.
func (s *IMStore) PendingFollowupForRun(ctx context.Context, r *IMRun) (*IMSchedule, error) {
	if !r.DirectRequest() {
		return nil, ErrIMAccess
	}
	var t IMSchedule
	err := pendingRequests(s.db, &t, r).
		ColumnExpr("f.run_at, f.time_zone, cf.schedule_id IS NOT NULL AS post_to_channel, fm.schedule_id IS NOT NULL AS fixed_message").
		Where("fr.run_id=?", r.ID).Scan(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return &t, err
}

// IMFollowupReceipt describes a committed one-time request at its current revision.
type IMFollowupReceipt struct {
	// RunAt is when the check becomes eligible, expressed in UTC.
	RunAt    time.Time `json:"run_at"`
	TimeZone string    `json:"time_zone"`
	// PostToChannel starts a new channel post instead of replying in the source thread.
	PostToChannel bool `json:"post_to_channel"`
	FixedMessage  bool `json:"fixed_message"`
	// Message is the original fixed reminder, omitted for revised or dynamic tasks.
	Message string `json:"message,omitempty"`
	// Status tracks the scheduled execution. Only posted confirms delivery of the follow-up.
	Status string `json:"status"`
}

// FollowupReceipts indexes one-time requests by the originating Slack run.
// The member request link excludes rules created separately by the owner.
func (s *IMStore) FollowupReceipts(ctx context.Context, sess *Session, runs []IMRun) (map[string]IMFollowupReceipt, error) {
	if !sess.IsIM() || sess.IMKind != "thread" || sess.Hidden {
		return nil, nil
	}
	var ids []string
	for i := range runs {
		r := &runs[i]
		if r.DirectRequest() && r.SessionID == sess.ID && r.SessionGen == sess.Gen &&
			r.AccountID == sess.IMAccountID && r.PlaceID == sess.IMPlaceID {
			ids = append(ids, r.ID)
		}
	}
	if len(ids) == 0 {
		return nil, nil
	}
	var rows []struct {
		RunID string
		IMFollowupReceipt
	}
	// Cancellation bumps the rule version but preserves the revision in the tick.
	err := joinFollowups(s.db, (*IMSchedule)(nil)).
		ColumnExpr("fr.run_id, f.run_at, f.time_zone, cf.schedule_id IS NOT NULL AS post_to_channel, fm.schedule_id IS NOT NULL AS fixed_message").
		ColumnExpr(`CASE WHEN fm.schedule_id IS NOT NULL AND COALESCE(sr.schedule_version, im_schedules.version)=1
			THEN im_schedules.brief ELSE '' END AS message`).
		ColumnExpr(`CASE WHEN sr.status IS NOT NULL THEN sr.status WHEN NOT im_schedules.enabled THEN 'disabled'
			WHEN im_schedules.last_tick_at IS NULL THEN 'scheduled' ELSE 'unknown' END AS status`).
		Join("JOIN im_followup_requests AS fr ON fr.schedule_id=im_schedules.id").
		Join(`LEFT JOIN im_schedule_runs AS sr ON sr.schedule_id=im_schedules.id AND sr.fire_key='once'
			AND sr.owner_id=im_schedules.owner_id AND sr.account_id=im_schedules.account_id`).
		Where("im_schedules.owner_id=? AND im_schedules.account_id=?", sess.OwnerID, sess.IMAccountID).
		Where("c.session_id=? AND c.session_gen=? AND c.place_id=?", sess.ID, sess.Gen, sess.IMPlaceID).
		Where("fr.run_id IN (?)", bun.List(ids)).Scan(ctx, &rows)
	if err != nil {
		return nil, err
	}
	receipts := make(map[string]IMFollowupReceipt, len(rows))
	for _, row := range rows {
		row.RunAt = row.RunAt.UTC()
		receipts[row.RunID] = row.IMFollowupReceipt
	}
	return receipts, nil
}

// FollowupRequester distinguishes a member's check from an owner's instruction.
func (s *IMStore) FollowupRequester(ctx context.Context, tickID string) (string, error) {
	var requester string
	err := s.db.NewSelect().Model((*imFollowupRequest)(nil)).ColumnExpr("fr.requester").
		Join("JOIN im_schedule_runs AS sr ON sr.schedule_id=fr.schedule_id").
		Where("sr.id=? AND sr.schedule_version=1", tickID).Scan(ctx, &requester)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return requester, err
}

// A requester can click the original receipt while a separate request
// to cancel the same check is waiting for approval.
func cancellationAvailable(ctx context.Context, db bun.IDB, r *IMRun, call PendingToolCall) (bool, error) {
	var args struct{ ID string }
	if err := json.Unmarshal([]byte(call.Arguments), &args); err != nil {
		return false, err
	}
	if !r.DirectRequest() || call.ToolName != "cancel_followup" || !IsID(args.ID) {
		return false, nil
	}
	return pendingRequests(db, (*IMSchedule)(nil), r).Where("im_schedules.id=?", args.ID).Exists(ctx)
}

// CancellationAvailable checks whether a waiting cancellation still has a target.
func (s *IMStore) CancellationAvailable(ctx context.Context, runID string, call PendingToolCall) (bool, error) {
	r, err := s.GetRun(ctx, runID)
	if err != nil {
		return false, err
	}
	return cancellationAvailable(ctx, s.db, r, call)
}

// CancelRequestedFollowup is used by a later direct request in the same thread.
func (s *IMStore) CancelRequestedFollowup(ctx context.Context, r *IMRun, id string) error {
	if !r.DirectRequest() || !IsID(id) {
		return ErrIMAccess
	}
	return s.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		a, err := lockInstallation(ctx, tx, r.AccountID, r.Version)
		if err != nil {
			return err
		}
		if err = checkDirectRun(ctx, tx, a, r); err != nil {
			return err
		}
		return cancelRequest(ctx, tx, a, r, id)
	})
}

func cancelRequest(ctx context.Context, tx bun.Tx, a *IMAccount, r *IMRun, id string) error {
	var t IMSchedule
	if err := pendingRequests(tx, &t, r).ColumnExpr("im_schedules.*").Where("im_schedules.id=? AND im_schedules.owner_id=?", id, a.OwnerID).Scan(ctx); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrIMAccess
		}
		return err
	}
	return finishFollowup(ctx, tx, &t, "cancelled", "cancelled by requester")
}

// CancelFollowupClick requires a confirmed delivery and the exact requesting member.
// The same installation lock serializes withdrawal with the scheduler's claim.
func (s *IMStore) CancelFollowupClick(ctx context.Context, in *IMInbound) error {
	if in.EventType != "action" || in.ActionID != "cancel_followup" || !IsID(in.ActionValue) || in.MessageTS == "" || in.Reason != "" {
		return ErrIMAccess
	}
	return s.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		a, err := lockInstallation(ctx, tx, in.AccountID, in.Version)
		if err != nil {
			return err
		}
		var post IMOutbound
		err = tx.NewSelect().Model(&post).Column("run_id", "status", "posted_ts", "error").
			Join("JOIN im_followup_requests AS fr ON fr.outbound_id=im_outbound.id AND fr.run_id=im_outbound.run_id").
			Where("fr.schedule_id=? AND fr.requester=?", in.ActionValue, in.UserID).
			Where("kind='reply' AND account_id=? AND channel_id=? AND thread_ts=?", a.ID, in.ChannelID, in.ThreadTS).
			Where("NOT " + archivedDelivery).Scan(ctx)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrIMAccess
		}
		if err != nil {
			return err
		}
		if post.Status == "sending" || post.Status == "unknown" {
			return ErrIMConflict
		}
		if post.Status != "posted" || post.PostedTS != in.MessageTS || post.Error == "confirmed" {
			return ErrIMAccess
		}
		var r IMRun
		if err := shareRow(ctx, tx, &r, "id=?", post.RunID); err != nil {
			return err
		}
		if !r.DirectRequest() || r.Version != a.Version || r.AccountID != a.ID || r.Initiator != in.UserID ||
			!a.AllowsMember(r.Initiator) || r.ChannelID != in.ChannelID || r.ThreadTS != in.ThreadTS {
			return ErrIMAccess
		}
		res, err := tx.NewUpdate().Model((*IMInbound)(nil)).Set("status='completed'").Set("action_value=''").
			Set("session_id=?", r.SessionID).Set("run_id=?", r.ID).
			Set("reason='follow-up cancelled'").Set("updated_at=?", time.Now().UTC()).
			Where("id=? AND account_id=? AND version=? AND status='received' AND event_type='action'", in.ID, a.ID, a.Version).
			Where("action_id=? AND action_value=? AND user_id=?", in.ActionID, in.ActionValue, in.UserID).
			Where("channel_id=? AND thread_ts=? AND message_ts=?", in.ChannelID, in.ThreadTS, in.MessageTS).Exec(ctx)
		if err != nil {
			return err
		}
		if err = requireRows(res); err != nil {
			return err
		}
		return cancelRequest(ctx, tx, a, &r, in.ActionValue)
	})
}

// FollowupControl is a verified reply whose button can now be removed.
type FollowupControl struct {
	OutboundID string
	ChannelID  string
	UserID     string
	PostedTS   string
	Text       string
	Status     string
}

// FinishedFollowupControls returns confirmed buttons ready to retire on this connection.
func (s *IMStore) FinishedFollowupControls(ctx context.Context, a *IMAccount) ([]FollowupControl, error) {
	var rows []FollowupControl
	// Verify pins the Slack installation across revisions. A revision can
	// invalidate a check while its original receipt still needs an edit.
	err := s.db.NewSelect().TableExpr("im_outbound").
		ColumnExpr("fr.outbound_id, im_outbound.channel_id, im_outbound.user_id, im_outbound.posted_ts, im_outbound.text, COALESCE(sr.status,'changed') AS status").
		Join("JOIN im_followup_requests AS fr ON fr.outbound_id=im_outbound.id AND fr.run_id=im_outbound.run_id").
		Join("JOIN im_schedules AS s ON s.id=fr.schedule_id AND s.account_id=im_outbound.account_id").
		Join("LEFT JOIN im_schedule_runs AS sr ON sr.schedule_id=s.id AND sr.fire_key='once'").
		Where("im_outbound.account_id=? AND im_outbound.status='posted' AND im_outbound.error<>'confirmed'", a.ID).
		Where("NOT "+archivedDelivery).
		Where("s.version<>1 OR sr.status<>'queued'").Scan(ctx, &rows)
	return rows, err
}

// RetireFollowupControl clears the receipt after Slack confirms the edit.
func (s *IMStore) RetireFollowupControl(ctx context.Context, id string) error {
	_, err := s.db.NewUpdate().Model((*imFollowupRequest)(nil)).Set("outbound_id=NULL").Where("outbound_id=?", id).Exec(ctx)
	return err
}
