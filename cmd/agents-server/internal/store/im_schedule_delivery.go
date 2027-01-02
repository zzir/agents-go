package store

import (
	"context"
	"errors"
	"time"

	"github.com/uptrace/bun"
)

// BeginSchedule reserves capacity, creates a hidden transcript and binds
// the target and execution under a single installation lock.
func (s *IMStore) BeginSchedule(ctx context.Context, t *IMScheduleRun) (*IMRun, error) {
	r := &IMRun{}
	err := s.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		a, err := lockInstallation(ctx, tx, t.AccountID, t.Version)
		if err != nil {
			return err
		}
		if reason, err := scheduleSkipReason(ctx, tx, a, t, "im_pause_proactive"); err != nil {
			return err
		} else if reason != "" {
			return ErrIMAccess
		}
		var def IMSchedule
		if err := shareRow(ctx, tx, &def, "id=?", t.ScheduleID); err != nil {
			return err
		}
		// Re-read the binding under lock. Only the label comes from the
		// supervisor's fresh Slack lookup for this exact destination.
		target, channel, user := t.TargetName, t.ChannelID, t.UserID
		if err := lockRow(ctx, tx, t, "id=?", t.ID); err != nil {
			return err
		}
		if target != "" && channel == t.ChannelID && user == t.UserID {
			t.TargetName = target
		}
		if (t.FireKey == "once") != (def.Schedule == "") || t.AccountID != a.ID || t.Version != a.Version || t.Status != "queued" || t.ChannelID == "" || a.OwnerID != t.OwnerID {
			return ErrIMAccess
		}
		now := time.Now().UTC()
		if def.AccountID != a.ID || def.ID != t.ScheduleID || !def.Enabled || def.Version != t.ScheduleVersion || (t.Deadline != nil && !now.Before(*t.Deadline)) {
			return ErrIMAccess
		}
		var requester string
		if t.FireKey == "once" {
			channel, err := isChannelFollowup(ctx, tx, def.ID)
			if err != nil {
				return err
			}
			if !channel || t.DM || t.UserID != "" || t.AllowRelay || t.Deadline == nil || t.ChannelID != def.ChannelID {
				return ErrIMAccess
			}
			var f imFollowup
			if err := shareRow(ctx, tx, &f, "schedule_id=?", def.ID); err != nil {
				return err
			}
			if t.SessionID != f.SessionID || t.SessionGen != f.SessionGen || t.ThreadTS != f.ThreadTS || f.AccountVersion != a.Version {
				return ErrIMAccess
			}
			if err := checkFollowupTarget(ctx, tx, a, t, &f.PlaceID); err != nil {
				return err
			}
			if t.ScheduleVersion == 1 {
				if err := tx.NewSelect().Model((*imFollowupRequest)(nil)).Column("requester").Where("schedule_id=?", def.ID).Scan(ctx, &requester); err != nil {
					return err
				}
				if !a.AllowsMember(requester) {
					return ErrIMAccess
				}
			}
		}
		n, err := tx.NewSelect().Model((*IMRun)(nil)).Where("account_id=? AND destination<>'local' AND status='running'", a.ID).Count(ctx)
		if err != nil {
			return err
		}
		if n >= int64(a.Concurrency) {
			return ErrIMConflict
		}
		p := &IMPlace{AccountID: a.ID, ChannelID: t.ChannelID, UserID: t.UserID, DM: t.DM, Name: t.TargetName}
		if err := ensurePlace(ctx, tx, p); err != nil {
			return err
		}
		sess, err := createIMSession(ctx, tx, a, p, t.Name, true)
		if err != nil {
			return err
		}
		if _, err := tx.NewUpdate().Model(sess).Set("im_kind='schedule'").WherePK().Exec(ctx); err != nil {
			return err
		}
		input := t.Brief
		if t.FireKey == "once" {
			t.ThreadTS = ""
			if requester != "" {
				input = "[One-time channel post · Slack member " + requester + "]\n" + t.Brief
			}
		}
		if t.Silent {
			input += "\n\nIf there is nothing to report, call reply_to_chat with exactly NOTHING_TO_REPORT."
		}
		*r = IMRun{ID: NewID(), SessionID: sess.ID, SessionGen: sess.Gen, AccountID: a.ID, PlaceID: p.ID, AgentConfigID: a.AgentConfigID, InputID: t.ID, ScheduleRunID: t.ID, Source: "schedule", Proactive: true, Destination: "root", ChannelID: t.ChannelID, Initiator: t.UserID, Status: "running", Original: t.Brief, Input: input, Version: a.Version, AllowRelay: t.AllowRelay && !t.DM, CreatedAt: now, UpdatedAt: now}
		if _, err := tx.NewInsert().Model(r).Exec(ctx); err != nil {
			return err
		}
		t.SessionID, t.SessionGen, t.RunID, t.Status, t.UpdatedAt = r.SessionID, r.SessionGen, r.ID, "running", now
		_, err = tx.NewUpdate().Model(t).WherePK().Exec(ctx)
		return err
	})
	return r, err
}

func scheduleOutcome(ctx context.Context, tx bun.Tx, r *IMRun, accountVersion int, status, result string, posts []IMOutbound) ([]IMOutbound, error) {
	var t IMScheduleRun
	if err := lockRow(ctx, tx, &t, "id=?", r.ScheduleRunID); err != nil {
		return nil, err
	}
	if t.RunID != r.ID || r.SessionGen != t.SessionGen || r.SessionID != t.SessionID ||
		(r.Source == "followup" && (t.FireKey != "once" || r.ThreadTS == "" || r.ThreadTS != t.ThreadTS || r.Destination != "thread")) ||
		(r.Source == "schedule" && (r.Destination != "root" || t.ThreadTS != "" || r.ThreadTS != "")) {
		return nil, ErrIMConflict
	}
	t.Status = "failed"
	switch {
	case r.Withheld && status != "paused":
		t.Status = "abandoned"
		t.Reason = "proactive messages paused"
		posts = nil
	case status == "paused":
		t.Status = "paused"
		for _, p := range posts {
			if p.Kind != "approval_dm" {
				posts = nil
				break
			}
		}
	case status == "cancelled" && t.FireKey == "once":
		t.Status = "cancelled"
		posts = nil
	case status == "completed" && r.Version != accountVersion:
		t.Reason = "configuration changed"
		posts = nil
	case status != "completed" || len(posts) == 0 || posts[0].Kind != "reply":
		t.Reason = status
		posts = nil
	case t.Silent && result == "NOTHING_TO_REPORT":
		t.Status = "silent"
		posts = nil
	default:
		t.Status = "delivering"
		for i := range posts {
			posts[i].ScheduleRunID = t.ID
			posts[i].Root = i == 0 && r.Destination == "root"
		}
		posts[0].ID = NewID()
		t.FirstPostID = posts[0].ID
	}
	t.UpdatedAt = time.Now().UTC()
	_, err := tx.NewUpdate().Model(&t).WherePK().Exec(ctx)
	return posts, err
}

// The first posted receipt establishes the only public root. Later fragments
// already exist but cannot be selected until this transaction gives them a root.
func scheduleReceipt(ctx context.Context, tx bun.Tx, p *IMOutbound, status, ts, reason string) error {
	var t IMScheduleRun
	if err := lockRow(ctx, tx, &t, "id=?", p.ScheduleRunID); err != nil {
		return err
	}
	if t.RunID != p.RunID || p.SessionID != t.SessionID || p.AccountID != t.AccountID || p.ChannelID != t.ChannelID {
		return ErrIMConflict
	}
	if t.FireKey == "once" && (p.Root != (t.ThreadTS == "") || t.ThreadTS != p.ThreadTS) {
		return ErrIMConflict
	}
	t.Status, t.Reason = "delivering", reason
	switch status {
	case "posted":
		if p.Root {
			if p.ID != t.FirstPostID || t.ThreadTS != "" || ts == "" {
				return ErrIMConflict
			}
			var r IMRun
			if err := lockRow(ctx, tx, &r, "id=?", p.RunID); err != nil {
				return err
			}
			// A delayed confirmation must not revive an archived access scope.
			var place IMPlace
			if err := shareRow(ctx, tx, &place, "id=?", r.PlaceID); err != nil {
				return err
			}
			attached := place.AccountID == r.AccountID && place.ChannelID == p.ChannelID
			session := tx.NewUpdate().Model((*Session)(nil)).Set("edit_version=edit_version+1").Set("hidden=FALSE").Set("updated_at=?", time.Now().UTC()).Where("id=? AND gen=?", r.SessionID, r.SessionGen)
			if attached {
				conv := &IMConversation{ID: NewID(), SessionID: r.SessionID, SessionGen: r.SessionGen, PlaceID: r.PlaceID, ThreadTS: ts, SeenTS: ts}
				if _, err := tx.NewInsert().Model(conv).Exec(ctx); err != nil {
					return err
				}
				session = session.Set("im_kind='thread'")
			} else {
				session = session.Set("im_kind='detached'").Set("im_account_id=NULL").Set("im_place_id=NULL")
			}
			if _, err := session.Exec(ctx); err != nil {
				return err
			}
			if _, err := tx.NewUpdate().Model((*IMOutbound)(nil)).Set("thread_ts=?", ts).Set("generation=?", ts).
				Where("run_id=? AND schedule_run_id=? AND kind='reply'", r.ID, t.ID).Exec(ctx); err != nil {
				return err
			}
			if _, err := tx.NewUpdate().Model(&r).Set("thread_ts=?", ts).Set("generation=?", ts).WherePK().Exec(ctx); err != nil {
				return err
			}
			if attached && r.AllowRelay {
				var a IMAccount
				if err := tx.NewSelect().Model(&a).Where("id=?", r.AccountID).Scan(ctx); err != nil {
					return err
				}
				if err := startRelay(ctx, tx, &a, p.ChannelID, ts, ts); err != nil {
					return err
				}
			}
			t.ThreadTS = ts
		}
		if p.Part == p.Parts {
			t.Status = "posted"
			t.Reason = ""
		} else {
			// A late confirmation cannot release fragments retired during archiving.
			retired, err := tx.NewSelect().Model((*IMOutbound)(nil)).
				Where("schedule_run_id=? AND kind='reply' AND part=? AND status='cancelled'", t.ID, p.Part+1).Exists(ctx)
			if err != nil {
				return err
			}
			if retired {
				t.Status, t.Reason = "abandoned", "remaining parts cancelled"
			}
		}
	case "unknown", "failed":
		t.Status = status
	case "cancelled":
		t.Status = "abandoned"
	}
	t.UpdatedAt = time.Now().UTC()
	_, err := tx.NewUpdate().Model(&t).WherePK().Exec(ctx)
	return err
}

// PendingRoot prevents follow-ups arriving before an uncertain receipt from
// creating a second conversation. Already bound roots remain independent.
func (s *IMStore) PendingRoot(ctx context.Context, account, channel, thread string) (bool, error) {
	pending, err := s.db.NewSelect().Model((*IMOutbound)(nil)).Where("account_id=? AND channel_id=? AND root AND status IN ('unknown','sending')", account, channel).
		Where("NOT " + archivedDelivery).Exists(ctx)
	if err != nil || !pending {
		return false, err
	}
	known, err := s.db.NewSelect().Model((*IMConversation)(nil)).Join("JOIN im_places AS p ON p.id=im_conversations.place_id").Where("p.account_id=? AND p.channel_id=? AND im_conversations.thread_ts=?", account, channel, thread).Exists(ctx)
	return !known, err
}

// SweepIM collects settled receipts and unpublished schedule transcripts.
func (s *IMStore) SweepIM(ctx context.Context, cutoff time.Time) error {
	if _, err := s.db.NewDelete().Model((*IMMemoryProposal)(nil)).Where("expires_at <= ?", time.Now().UTC()).Exec(ctx); err != nil {
		return err
	}
	if _, err := s.db.NewDelete().Model((*IMInbound)(nil)).
		Where("updated_at<? AND status IN ('deleted','rejected','cancelled','expired','interrupted','failed','completed')", cutoff).Exec(ctx); err != nil {
		return err
	}
	return s.SweepSchedules(ctx, cutoff)
}

// SweepSchedules removes only closed, unpublished transcripts. A paused,
// active or uncertain delivery keeps its transcript until resolution.
func (s *IMStore) SweepSchedules(ctx context.Context, cutoff time.Time) error {
	var ids []string
	err := s.db.NewSelect().Model((*IMScheduleRun)(nil)).Column("session_id").Where("status IN ('silent','failed','abandoned','cancelled') AND thread_ts='' AND updated_at<? AND session_id IS NOT NULL", cutoff).Limit(100).Scan(ctx, &ids)
	if err != nil {
		return err
	}
	for _, id := range ids {
		if err := s.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
			var sess Session
			if err := lockRow(ctx, tx, &sess, "id=?", id); err != nil {
				return err
			}
			if !sess.Hidden || sess.IMKind != "schedule" {
				return nil
			}
			return deleteScheduledTree(ctx, tx, id)
		}); err != nil && !errors.Is(err, ErrIMConflict) && !errors.Is(err, ErrNotFound) {
			return err
		}
	}
	return nil
}

func deleteScheduledTree(ctx context.Context, tx bun.Tx, sid string) error {
	if err := checkIMIdle(ctx, tx, "session_id", sid); err != nil {
		return err
	}
	ids, err := sessionTree(ctx, tx, sid)
	if err != nil {
		return err
	}
	for i := len(ids) - 1; i >= 0; i-- {
		if err := deleteSessionRows(ctx, tx, ids[i], false); err != nil {
			return err
		}
	}
	return nil
}

// Pausing is sticky for existing work. An in-flight HTTP request may still
// succeed, so its receipt and any unknown result remain reconcilable.
func pauseIM(ctx context.Context, db bun.IDB) error {
	now := time.Now().UTC()
	if _, err := db.NewUpdate().Model((*IMInbound)(nil)).Set("status='cancelled'").Set("reason='paused'").Set("text=''").Set("updated_at=?", now).
		Where("event_type IN ('candidate','automatic') AND status IN ('received','queued')").Exec(ctx); err != nil {
		return err
	}
	if _, err := db.NewUpdate().Model((*IMScheduleRun)(nil)).Set("status='skipped'").Set("reason='proactive messages paused'").Set("updated_at=?", now).Where("status='queued'").Exec(ctx); err != nil {
		return err
	}
	ids := db.NewSelect().Model((*IMOutbound)(nil)).Column("run_id").Where("status='pending'")
	tasks := db.NewSelect().Model((*Task)(nil)).Column("im_parent_run_id").Where("status NOT IN " + taskTerminalSet)
	wakes := db.NewSelect().Model((*Wakeup)(nil)).Column("parent_run_id").Where("kind='task' AND state='pending'")
	if _, err := db.NewUpdate().Model((*IMRun)(nil)).Set("withheld=TRUE").Where("proactive AND (status IN ('running','paused') OR id IN (?) OR id IN (?) OR id IN (?))", ids, tasks, wakes).Exec(ctx); err != nil {
		return err
	}
	_, err := db.NewDelete().Model((*IMMemoryProposal)(nil)).Where("TRUE").Exec(ctx)
	return err
}
