package store

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/uptrace/bun"
)

// Task targets are opt-in even for the account's own agent. Workflow steps
// must also appear in this account's agent allowlist.
func (a *IMAccount) checkTaskTargets(ctx context.Context, tx bun.Tx) error {
	if a.TaskCommands {
		var ac AgentConfig
		if a.WorkspaceID == "" || a.AgentConfigID == "" || shareRow(ctx, tx, &ac, "id=?", a.AgentConfigID) != nil || !ac.Behavior.BackgroundCommands {
			return fmt.Errorf("%w: background commands require a workspace and an agent with background commands enabled", ErrIMAccess)
		}
	}
	names := map[string]bool{}
	for _, id := range a.TaskAgents {
		var ac AgentConfig
		if !IsID(id) || shareRow(ctx, tx, &ac, "id=?", id) != nil || !a.allowsAgent(&ac) {
			return fmt.Errorf("%w: choose visible task agents with memory tools enabled", ErrIMAccess)
		}
		key := strings.ToLower(strings.TrimSpace(ac.Name))
		if names[key] {
			return fmt.Errorf("%w: select task agents with distinct names", ErrIMAccess)
		}
		names[key] = true
	}
	names = map[string]bool{}
	for _, id := range a.TaskWorkflows {
		var wf Workflow
		if !IsID(id) || shareRow(ctx, tx, &wf, "id=?", id) != nil || !Visible(wf.Scope, wf.OwnerID, a.OwnerID, false) || len(wf.Steps) == 0 {
			return fmt.Errorf("%w: select visible workflows with at least one step", ErrIMAccess)
		}
		name := strings.ToLower(strings.TrimSpace(wf.Name))
		if names[name] {
			return fmt.Errorf("%w: select workflows with distinct names", ErrIMAccess)
		}
		names[name] = true
		for _, step := range wf.Steps {
			if !slices.Contains(a.TaskAgents, step.AgentConfigID) {
				return fmt.Errorf("%w: allow every workflow step agent", ErrIMAccess)
			}
		}
	}
	return nil
}

// createIMTask binds the task to the still-running IM parent and both
// sessions before the SDK may launch it.
func (s *TaskStore) createIMTask(ctx context.Context, t *Task) error {
	origin, err := getByID[IMRun](ctx, s.db, "IM run", t.IMParentRunID)
	if err != nil {
		return err
	}
	return s.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		a, err := lockInstallation(ctx, tx, origin.AccountID, origin.Version)
		if err != nil {
			return err
		}
		var parent, child Session
		if err := shareRow(ctx, tx, &parent, "id=?", t.ParentSessionID); err != nil {
			return err
		}
		if err := shareRow(ctx, tx, &child, "id=?", t.ChildSessionID); err != nil {
			return err
		}
		if !parent.IsIM() || parent.Detached() || parent.IMKind == "task" || !child.IsIM() || child.IMKind != "task" || !child.Hidden ||
			parent.IMAccountID != child.IMAccountID || parent.IMPlaceID != child.IMPlaceID || parent.OwnerID != child.OwnerID ||
			parent.WorkspaceID != child.WorkspaceID || parent.WorkspaceID != t.ParentWorkspaceID || t.ParentRunID != t.IMParentRunID {
			return ErrIMAccess
		}
		var root IMRun
		if err := shareRow(ctx, tx, &root, "id=?", t.IMParentRunID); err != nil {
			return err
		}
		if root.Withheld || root.Status != "running" || root.SessionID != parent.ID || root.SessionGen != parent.Gen || root.AccountID != parent.IMAccountID || root.PlaceID != parent.IMPlaceID || root.AgentConfigID != t.ParentAgentConfigID {
			return ErrIMAccess
		}
		if a.ID != root.AccountID || a.Version != root.Version || a.OwnerID != parent.OwnerID ||
			(t.Kind == TaskKindCommand && !a.TaskCommands) || (t.Kind != TaskKindCommand && !slices.Contains(a.TaskAgents, t.AgentConfigID)) {
			return ErrIMAccess
		}
		t.ParentSessionGen, t.ChildSessionGen = parent.Gen, child.Gen
		_, err = tx.NewInsert().Model(t).Exec(ctx)
		return err
	})
}

func checkIMTaskIdle(ctx context.Context, tx bun.Tx, field, id string) error {
	sessions := tx.NewSelect().Model((*Session)(nil)).Column("id")
	if field == "account_id" {
		sessions = sessions.Where("im_account_id=?", id)
	} else {
		sessions = sessions.Where("id=?", id)
	}
	live, err := tx.NewSelect().Model((*Task)(nil)).
		Where("parent_session_id IN (?) OR child_session_id IN (?)", sessions, sessions).
		Where("status NOT IN " + taskTerminalSet).Exists(ctx)
	if err != nil {
		return err
	}
	if live {
		return ErrIMConflict
	}
	owed, err := tx.NewSelect().Model((*Wakeup)(nil)).Where("session_id IN (?) AND kind=? AND state=?", sessions, WakeKindTask, WakePending).Exists(ctx)
	if err != nil {
		return err
	}
	if owed {
		return ErrIMConflict
	}
	return nil
}

// ObsoleteTasks finds revoked tasks for one account, or just the tasks
// withheld by a site-wide pause when accountID is empty.
func (s *IMStore) ObsoleteTasks(ctx context.Context, accountID string) ([]Task, error) {
	var rows []Task
	q := s.db.NewSelect().Model(&rows).ColumnExpr("t.*").
		Join("JOIN im_runs AS r ON r.id=t.im_parent_run_id").
		Where("t.status NOT IN " + taskTerminalSet)
	if accountID == "" {
		q = q.Where("r.withheld")
	} else {
		q = q.Join("JOIN im_accounts AS a ON a.id=r.account_id").
			Where("a.id=? AND (r.withheld OR NOT a.enabled OR NOT a.verified OR a.version<>r.version)", accountID)
	}
	err := q.Scan(ctx)
	return rows, err
}

// WakeSessions returns just the sessions for this installation with a
// deferred result, including a result that had to wait for a Slack receipt.
func (s *IMStore) WakeSessions(ctx context.Context, accountID string) ([]string, error) {
	var ids []string
	err := s.db.NewSelect().Model((*Wakeup)(nil)).ColumnExpr("DISTINCT wku.session_id").
		Join("JOIN sessions AS s ON s.id=wku.session_id").
		Where("s.im_account_id=? AND wku.kind=? AND wku.state=?", accountID, WakeKindTask, WakePending).
		Scan(ctx, &ids)
	return ids, err
}

// ClaimWake reserves the exact task attempts with the new IM run. Neither
// concurrent drains nor a restart can turn the same results into two posts.
func (s *IMStore) ClaimWake(ctx context.Context, run *IMRun, batch []Wakeup) error {
	if run.Source != "wake" || len(batch) == 0 || run.ParentID == "" {
		return ErrIMAccess
	}
	return s.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		a, err := lockInstallation(ctx, tx, run.AccountID, run.Version)
		if err != nil {
			return err
		}
		if err := a.checkReferences(ctx, tx); err != nil {
			return err
		}
		var root IMRun
		if err := shareRow(ctx, tx, &root, "id=?", run.ParentID); err != nil {
			return err
		}
		if root.Withheld || root.Status != "completed" || root.AccountID != a.ID || root.Version != a.Version || root.AgentConfigID != a.AgentConfigID ||
			root.SessionID != run.SessionID || root.SessionGen != run.SessionGen || root.PlaceID != run.PlaceID || root.Initiator != run.Initiator ||
			root.Generation != run.Generation || run.AgentConfigID != root.AgentConfigID || root.Source == "wake" || root.Proactive != run.Proactive {
			return ErrIMAccess
		}
		if err := checkRelay(ctx, tx, a, &root); err != nil {
			return err
		}
		var sess Session
		if err := shareRow(ctx, tx, &sess, "id=?", run.SessionID); err != nil {
			return err
		}
		if !sess.IsIM() || sess.Detached() || sess.Hidden || sess.Gen != run.SessionGen || sess.OwnerID != a.OwnerID || sess.IMAccountID != a.ID || sess.IMPlaceID != run.PlaceID {
			return ErrIMAccess
		}
		if busy, err := tx.NewSelect().Model((*IMRun)(nil)).Where("session_id=? AND status IN ('running','paused')", run.SessionID).Exists(ctx); err != nil {
			return err
		} else if busy {
			return ErrIMConflict
		}
		if root.Destination == "local" {
			if run.Destination != "local" || run.ThreadTS != "" {
				return ErrIMAccess
			}
		} else {
			if err := checkWakeThread(ctx, tx, a, &root, run); err != nil {
				return err
			}
		}
		for _, w := range batch {
			res, err := tx.NewUpdate().Model((*Wakeup)(nil)).Set("state=?", WakeDelivered).
				Where("id=? AND state=? AND attempt=? AND session_id=? AND parent_run_id=? AND kind=? AND inherit=?", w.ID, WakePending, w.Attempt, run.SessionID, root.ID, WakeKindTask, w.Inherit).Exec(ctx)
			if err != nil {
				return err
			}
			if err := requireRows(res); err != nil {
				return err
			}
		}
		run.Status = "running"
		run.CreatedAt = time.Now().UTC()
		run.UpdatedAt = run.CreatedAt
		_, err = tx.NewInsert().Model(run).Exec(ctx)
		return err
	})
}

func checkWakeThread(ctx context.Context, tx bun.Tx, a *IMAccount, root, run *IMRun) error {
	if run.Destination != "thread" || run.ThreadTS == "" || root.ChannelID != run.ChannelID {
		return ErrIMAccess
	}
	if root.Source == "schedule" || root.Source == "followup" {
		var schedule IMScheduleRun
		if err := shareRow(ctx, tx, &schedule, "id=?", root.ScheduleRunID); err != nil {
			return err
		}
		if schedule.Status != "posted" || schedule.ThreadTS != run.ThreadTS || schedule.RunID != root.ID {
			return ErrIMConflict
		}
	} else if root.Destination != "thread" || root.ThreadTS != run.ThreadTS {
		return ErrIMAccess
	}
	if busy, err := tx.NewSelect().Model((*IMOutbound)(nil)).Where("session_id=? AND status IN ('pending','sending','unknown','failed')", run.SessionID).Exists(ctx); err != nil {
		return err
	} else if busy {
		return ErrIMConflict
	}
	n, err := tx.NewSelect().Model((*IMRun)(nil)).Where("account_id=? AND destination<>'local' AND status='running'", a.ID).Count(ctx)
	if err != nil {
		return err
	}
	if n >= int64(a.Concurrency) {
		return ErrIMConflict
	}
	return nil
}
