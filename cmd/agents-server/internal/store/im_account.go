package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/uptrace/bun"
)

// IMStore owns the transitions between receipts, sessions and physical posts.
type IMStore struct{ db *bun.DB }

// ErrIMConflict refuses a stale configuration or state transition.
var ErrIMConflict = errors.New("IM state changed. Refresh before retrying")

// ErrIMAccess is a missing or revoked installation grant.
var ErrIMAccess = errors.New("IM access unavailable")

func selectAccounts(db bun.IDB, rows any) *bun.SelectQuery {
	return db.NewSelect().Model(rows).ColumnExpr("im_accounts.*").
		ColumnExpr("(SELECT d.user_id FROM im_dm_approvers d WHERE d.account_id=im_accounts.id) AS dm_approver").
		ColumnExpr("ib.account_id IS NOT NULL AS image_reading, ib.model AS image_model, ib.provider_id AS image_provider_id, ib.provider_updated_at AS image_provider_updated_at").
		Join("LEFT JOIN im_image_bindings AS ib ON ib.account_id=im_accounts.id AND ib.agent_config_id=im_accounts.agent_config_id").
		ColumnExpr("EXISTS (SELECT 1 FROM im_file_options f WHERE f.account_id=im_accounts.id AND f.feature='replies') AS file_replies")
}

func saveAccountOptions(ctx context.Context, tx bun.Tx, a *IMAccount) error {
	if err := saveDMApprover(ctx, tx, a); err != nil {
		return err
	}
	return saveFileOptions(ctx, tx, a)
}

// IMAccounts lists accounts for the supervisor and the admin overview. Tokens stay sealed.
func (s *IMStore) IMAccounts(ctx context.Context) ([]IMAccount, error) {
	var rows []IMAccount
	err := selectAccounts(s.db, &rows).OrderExpr("name ASC").Scan(ctx)
	return rows, err
}

// GetAccount loads policy only. Credentials are available to the connector separately.
func (s *IMStore) GetAccount(ctx context.Context, id string) (*IMAccount, error) {
	if !IsID(id) {
		return nil, ErrNotFound
	}
	var a IMAccount
	err := selectAccounts(s.db, &a).Where("id=?", id).Scan(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return &a, err
}

// GetPlace loads the stable memory and audience binding.
func (s *IMStore) GetPlace(ctx context.Context, id string) (*IMPlace, error) {
	return getByID[IMPlace](ctx, s.db, "IM place", id)
}

// GetRun loads one recorded run by hub id.
func (s *IMStore) GetRun(ctx context.Context, id string) (*IMRun, error) {
	if !IsID(id) {
		return nil, ErrNotFound
	}
	var r IMRun
	err := selectIMRuns(s.db, &r).Where("im_runs.id=?", id).Scan(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return &r, err
}

// Conversation looks up an attached thread.
func (s *IMStore) Conversation(ctx context.Context, sid string) (*IMConversation, error) {
	var row IMConversation
	err := s.db.NewSelect().Model(&row).Where("session_id = ?", sid).Scan(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return &row, err
}

func (a *IMAccount) openTokens() error {
	var err error
	if a.BotToken, err = openSecret("im_accounts.bot_token/"+a.ID, a.BotToken); err != nil {
		return err
	}
	a.AppToken, err = openSecret("im_accounts.app_token/"+a.ID, a.AppToken)
	return err
}

// Credentials opens the two tokens only for the current connection.
func (s *IMStore) Credentials(ctx context.Context, id string, version int) (*IMAccount, error) {
	a, err := s.GetAccount(ctx, id)
	if err != nil {
		return nil, err
	}
	if !a.Enabled || a.Version != version {
		return nil, ErrIMAccess
	}
	if err := a.openTokens(); err != nil {
		return nil, err
	}
	return a, nil
}

// CheckAccount rechecks the grants required for every launch and post.
func (s *IMStore) CheckAccount(ctx context.Context, id string, version int) (*IMAccount, error) {
	a, err := s.GetAccount(ctx, id)
	if err != nil {
		return nil, err
	}
	if !a.Enabled || !a.Verified || a.Version != version {
		return nil, ErrIMAccess
	}
	u, err := getByID[User](ctx, s.db, "user", a.OwnerID)
	if err != nil {
		return nil, err
	}
	if u.Role != RoleAdmin || !u.DisabledAt.IsZero() {
		return nil, ErrIMAccess
	}
	agent, err := getByID[AgentConfig](ctx, s.db, "agent", a.AgentConfigID)
	if err != nil {
		return nil, err
	}
	if !a.allowsAgent(agent) {
		return nil, ErrIMAccess
	}
	return a, nil
}

func (a *IMAccount) allowsAgent(agent *AgentConfig) bool {
	return Visible(agent.Scope, agent.OwnerID, a.OwnerID, false) && (agent.Memory.Tools || (agent.Compaction.Enabled && agent.Compaction.ResetMode()))
}

func (a *IMAccount) checkReferences(ctx context.Context, tx bun.Tx) error {
	var u User
	if err := shareRow(ctx, tx, &u, "id = ?", a.OwnerID); err != nil {
		return err
	}
	if u.Role != RoleAdmin || !u.DisabledAt.IsZero() {
		return ErrIMAccess
	}
	if a.AgentConfigID != "" {
		var agent AgentConfig
		if !IsID(a.AgentConfigID) || shareRow(ctx, tx, &agent, "id = ?", a.AgentConfigID) != nil || !a.allowsAgent(&agent) {
			return fmt.Errorf("%w: choose a visible agent with memory tools enabled", ErrIMAccess)
		}
	}
	if a.WorkspaceID != "" {
		var ws Workspace
		if !IsID(a.WorkspaceID) || shareRow(ctx, tx, &ws, "id = ?", a.WorkspaceID) != nil || ws.OwnerID != a.OwnerID {
			return fmt.Errorf("%w: select your own workspace", ErrIMAccess)
		}
	}
	for _, id := range a.MCPServers {
		var m McpServerConfig
		if !IsID(id) || shareRow(ctx, tx, &m, "id = ?", id) != nil || m.Scope != ScopeGlobal || !m.Enabled {
			return fmt.Errorf("%w: only enabled team MCP servers can be selected", ErrIMAccess)
		}
	}
	return nil
}

// SaveAccount resolves masked values under the same lock that advances the version.
func (s *IMStore) SaveAccount(ctx context.Context, a *IMAccount, mask string) error {
	a.Name = strings.TrimSpace(a.Name)
	a.DMApprover = strings.TrimSpace(a.DMApprover)
	if a.DMApprover != "" && !dmApproverID.MatchString(a.DMApprover) {
		return fmt.Errorf("%w: enter one Slack member ID for DM approvals", ErrIMAccess)
	}
	if a.Access == "" {
		a.Access = "listed"
	}
	if a.Concurrency == 0 {
		a.Concurrency = 4
	}
	if a.Name == "" || len([]rune(a.Name)) > 80 || a.Concurrency < 1 || a.Concurrency > 32 || (a.Access != "listed" && a.Access != "members") {
		return fmt.Errorf("%w: check name, access and concurrency (1–32)", ErrIMAccess)
	}
	creating := a.ID == ""
	return s.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		var prev IMAccount
		if creating {
			a.ID = NewID()
		} else {
			if err := lockRow(ctx, tx, &prev, "id = ?", a.ID); err != nil {
				return err
			}
			if prev.OwnerID != a.OwnerID {
				return ErrNotFound
			}
			if a.Version != prev.Version {
				return ErrIMConflict
			}
			if err := prev.openTokens(); err != nil {
				return err
			}
		}
		if a.BotToken == mask {
			a.BotToken = prev.BotToken
		}
		if a.AppToken == mask {
			a.AppToken = prev.AppToken
		}
		if a.Enabled && (a.AgentConfigID == "" || a.BotToken == "" || a.AppToken == "") {
			return fmt.Errorf("%w: both tokens and an agent are required to connect", ErrIMAccess)
		}
		if err := a.checkReferences(ctx, tx); err != nil {
			return err
		}
		if err := a.checkTaskTargets(ctx, tx); err != nil {
			return err
		}
		a.TeamID, a.AppID, a.BotID, a.BotUserID = prev.TeamID, prev.AppID, prev.BotID, prev.BotUserID
		a.Verified = false
		a.Version = prev.Version + 1
		a.UpdatedAt = time.Now().UTC()
		a.BotToken = sealSecret("im_accounts.bot_token/"+a.ID, a.BotToken)
		a.AppToken = sealSecret("im_accounts.app_token/"+a.ID, a.AppToken)
		if creating {
			a.CreatedAt = a.UpdatedAt
			if _, err := tx.NewInsert().Model(a).Exec(ctx); err != nil {
				return err
			}
			return saveAccountOptions(ctx, tx, a)
		}
		a.CreatedAt = prev.CreatedAt
		if a.Name != prev.Name {
			if err := rememberIMLabels(ctx, tx, a.ID, ""); err != nil {
				return err
			}
		}
		if _, err := tx.NewUpdate().Model(a).WherePK().Exec(ctx); err != nil {
			return err
		}
		if err := saveAccountOptions(ctx, tx, a); err != nil {
			return err
		}
		if a.AgentConfigID != "" {
			if _, err := tx.NewUpdate().Model((*Session)(nil)).Set("agent_config_id = ?", a.AgentConfigID).Where("im_account_id = ? AND im_kind IN ('thread','derived')", a.ID).Exec(ctx); err != nil {
				return err
			}
		}
		return fenceIMVersion(ctx, tx, a.ID)
	})
}

// Disable is also the emergency stop available to other administrators.
func (s *IMStore) Disable(ctx context.Context, id string) error {
	return s.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		res, err := tx.NewUpdate().Model((*IMAccount)(nil)).Set("enabled = FALSE").Set("verified = FALSE").Set("version = version + 1").Set("updated_at = ?", time.Now().UTC()).Where("id = ?", id).Exec(ctx)
		if err != nil {
			return err
		}
		if err := requireRows(res); err != nil {
			return err
		}
		return fenceIMVersion(ctx, tx, id)
	})
}

func fenceIMVersion(ctx context.Context, tx bun.Tx, id string) error {
	if err := invalidateFollowups(ctx, tx, id); err != nil {
		return err
	}
	if err := retireImageInputs(ctx, tx, id); err != nil {
		return err
	}
	sessions := tx.NewSelect().Model((*Session)(nil)).Column("id").Where("im_account_id=?", id)
	if _, err := tx.NewUpdate().Model((*Wakeup)(nil)).Set("state=?", WakeCancelled).
		Where("kind=? AND state=? AND session_id IN (?)", WakeKindTask, WakePending, sessions).Exec(ctx); err != nil {
		return err
	}
	if _, err := tx.NewDelete().Model((*SessionOrder)(nil)).Where("parent_id IN (?)", sessions).Exec(ctx); err != nil {
		return err
	}
	if _, err := tx.NewUpdate().Model((*IMScheduleRun)(nil)).Set("status='skipped'").Set("reason='configuration changed'").Set("updated_at=?", time.Now().UTC()).Where("account_id=? AND status='queued'", id).Exec(ctx); err != nil {
		return err
	}
	if _, err := tx.NewUpdate().Model((*IMScheduleRun)(nil)).Set("status='failed'").Set("reason='configuration changed'").Set("updated_at=?", time.Now().UTC()).Where("account_id=? AND status='delivering'", id).Exec(ctx); err != nil {
		return err
	}
	if _, err := tx.NewUpdate().Model((*IMInbound)(nil)).Set("status='cancelled'").Set("updated_at=?", time.Now().UTC()).Set("text=''").Set("files=NULL").Set("reason='configuration changed'").Where("account_id=? AND status IN ('received','queued')", id).Exec(ctx); err != nil {
		return err
	}
	_, err := tx.NewUpdate().Model((*IMOutbound)(nil)).Set("status='failed'").Set("error='configuration changed'").Set("version=version+1").Where("account_id=? AND status='pending'", id).Exec(ctx)
	return err
}

// Verify pins the first installation forever. A replacement token must prove the same identity.
func (s *IMStore) Verify(ctx context.Context, a *IMAccount) error {
	if a.TeamID == "" || a.AppID == "" || a.BotID == "" || a.BotUserID == "" {
		return ErrIMAccess
	}
	res, err := s.db.NewUpdate().Model(a).Set("verified = TRUE").Set("team_id = ?", a.TeamID).Set("app_id = ?", a.AppID).Set("bot_id = ?", a.BotID).Set("bot_user_id = ?", a.BotUserID).
		Where("id = ? AND version = ? AND enabled = TRUE", a.ID, a.Version).
		Where("(app_id = '' OR (app_id = ? AND team_id = ? AND bot_id = ? AND bot_user_id = ?))", a.AppID, a.TeamID, a.BotID, a.BotUserID).Exec(ctx)
	if err != nil {
		return err
	}
	if err := requireRows(res); err != nil {
		return ErrIMAccess
	}
	a.Verified = true
	return nil
}

// revokeIM fences outstanding work in the same transaction as removing
// the user's role or the referenced agent.
func revokeIM(ctx context.Context, tx bun.Tx, field, id string) error {
	var ids []string
	if err := rowLock(tx.NewSelect().Model((*IMAccount)(nil)).Column("id").Where("?=?", bun.Ident(field), id), "UPDATE").Scan(ctx, &ids); err != nil {
		return err
	}
	for _, account := range ids {
		q := tx.NewUpdate().Model((*IMAccount)(nil)).Set("enabled=FALSE").Set("verified=FALSE").Set("version=version+1").Set("updated_at=?", time.Now().UTC()).Where("id=?", account)
		if field == "agent_config_id" {
			q = q.Set("agent_config_id=NULL")
		}
		if _, err := q.Exec(ctx); err != nil {
			return err
		}
		if err := fenceIMVersion(ctx, tx, account); err != nil {
			return err
		}
	}
	return nil
}
