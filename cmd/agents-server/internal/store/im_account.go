package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/uptrace/bun"
)

// IMStore owns the transitions between receipts, sessions and physical posts.
type IMStore struct{ db bun.IDB }

// ErrIMConflict refuses a stale configuration or state transition.
var ErrIMConflict = errors.New("IM state changed. Refresh before retrying")

// Preserve the scheduler's general conflict check while classifying a
// failed REST precondition separately from an invalid lifecycle transition.
var errIMRevision = fmt.Errorf("%w: %w", ErrIMConflict, ErrRevisionConflict)

// ErrIMAccess is a missing or revoked installation grant.
var ErrIMAccess = errors.New("IM access unavailable")

// Tool availability and approval policy are independent connection settings.
type imRequestOptions struct {
	FollowupTools   bool
	TieredApprovals bool
	bun.BaseModel   `bun:"table:im_request_options"`
	AccountID       string `bun:"account_id,pk,type:uuid"`
}

func tieredApprovals(ctx context.Context, db bun.IDB, id string) (bool, error) {
	return db.NewSelect().Model((*imRequestOptions)(nil)).Where("account_id=? AND tiered_approvals", id).Exists(ctx)
}

// A contact is a display-only referral. It confers no review permissions.
type imGuardrailContact struct {
	bun.BaseModel `bun:"table:im_guardrail_contacts"`
	AccountID     string `bun:"account_id,pk,type:uuid"`
	UserID        string
}

func selectAccounts(db bun.IDB, rows any) *bun.SelectQuery {
	return db.NewSelect().Model(rows).ColumnExpr("im_accounts.*").
		ColumnExpr("snap.definition_id, snap.definition_name, snap.definition_version, snap.response_mode").
		Join("JOIN im_connection_snapshots AS snap ON snap.account_id=im_accounts.id").
		ColumnExpr("(SELECT d.user_id FROM im_dm_approvers d WHERE d.account_id=im_accounts.id) AS dm_approver").
		ColumnExpr("(SELECT g.user_id FROM im_guardrail_contacts g WHERE g.account_id=im_accounts.id) AS guardrail_contact").
		Join("LEFT JOIN im_request_options opt ON opt.account_id=im_accounts.id").
		ColumnExpr("COALESCE(opt.tiered_approvals, FALSE) AS tiered_approvals, COALESCE(opt.followup_tools, FALSE) AS followup_tools").
		ColumnExpr("EXISTS (SELECT 1 FROM im_unified_reviewers u JOIN im_dm_approvers d ON d.account_id=u.account_id AND d.user_id=u.user_id WHERE u.account_id=im_accounts.id) AS unified_approvals").
		ColumnExpr("ib.account_id IS NOT NULL AS image_reading, ib.model AS image_model, ib.provider_id AS image_provider_id, ib.provider_updated_at AS image_provider_updated_at").
		Join("LEFT JOIN im_image_bindings AS ib ON ib.account_id=im_accounts.id AND ib.agent_config_id=im_accounts.agent_config_id").
		ColumnExpr("EXISTS (SELECT 1 FROM im_file_options f WHERE f.account_id=im_accounts.id AND f.feature='replies') AS file_replies")
}

func saveAccountOptions(ctx context.Context, tx bun.Tx, a *IMAccount) error {
	options := &imRequestOptions{AccountID: a.ID, FollowupTools: a.FollowupTools, TieredApprovals: a.TieredApprovals}
	if _, err := tx.NewDelete().Model(options).WherePK().Exec(ctx); err != nil {
		return err
	}
	if options.FollowupTools || options.TieredApprovals {
		if _, err := tx.NewInsert().Model(options).Exec(ctx); err != nil {
			return err
		}
	}
	contact := &imGuardrailContact{AccountID: a.ID, UserID: a.GuardrailContact}
	if _, err := tx.NewDelete().Model(contact).WherePK().Exec(ctx); err != nil {
		return err
	}
	if contact.UserID != "" {
		if _, err := tx.NewInsert().Model(contact).Exec(ctx); err != nil {
			return err
		}
	}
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

// OwnedAccounts scopes the query before loading any connection data.
func (s *IMStore) OwnedAccounts(ctx context.Context, owner string) ([]IMAccount, error) {
	var rows []IMAccount
	err := selectAccounts(s.db, &rows).Where("im_accounts.owner_id=?", owner).OrderExpr("name ASC").Scan(ctx)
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
	a, err := s.connectionAccount(ctx, id, version)
	if err != nil {
		return nil, err
	}
	if err := a.openTokens(); err != nil {
		return nil, err
	}
	return a, nil
}

// ConnectionAccess checks the current installation before each socket attempt.
func (s *IMStore) ConnectionAccess(ctx context.Context, id string, version int) error {
	_, err := s.connectionAccount(ctx, id, version)
	return err
}

func (s *IMStore) connectionAccount(ctx context.Context, id string, version int) (*IMAccount, error) {
	a, err := s.GetAccount(ctx, id)
	if err != nil {
		return nil, err
	}
	if !a.Enabled || a.Version != version || !a.ValidAccess() || a.DefinitionID == "" {
		return nil, ErrIMAccess
	}
	if err := installationAccess(ctx, s.db, a); err != nil {
		return nil, err
	}
	return a, nil
}

// CheckAccount rechecks the grants required for every launch and post.
func (s *IMStore) CheckAccount(ctx context.Context, id string, version int) (*IMAccount, error) {
	a, _, err := s.checkAccount(ctx, id, version)
	return a, err
}

// CheckMCPAccount rechecks the executing agent's selection, including for delegated work.
func (s *IMStore) CheckMCPAccount(ctx context.Context, run *IMRun, serverID string) (*IMAccount, error) {
	a, agent, err := s.checkAccount(ctx, run.AccountID, run.Version)
	if err != nil {
		return nil, err
	}
	if run.AgentConfigID != agent.ID {
		if run.Source != "task" || !slices.Contains(a.TaskAgents, run.AgentConfigID) {
			return nil, ErrIMAccess
		}
		agent, err = getByID[AgentConfig](ctx, s.db, "agent", run.AgentConfigID)
		if err != nil {
			return nil, err
		}
		if !allowsIMAgent(a.OwnerID, agent) {
			return nil, ErrIMAccess
		}
	}
	if !slices.Contains(agent.Tools, serverID) || !slices.Contains(a.MCPServers, serverID) {
		return nil, ErrIMAccess
	}
	return a, nil
}

func (s *IMStore) checkAccount(ctx context.Context, id string, version int) (*IMAccount, *AgentConfig, error) {
	a, err := s.GetAccount(ctx, id)
	if err != nil {
		return nil, nil, err
	}
	if !a.Enabled || !a.Verified || a.Version != version || !a.ValidAccess() {
		return nil, nil, ErrIMAccess
	}
	if err := installationAccess(ctx, s.db, a); err != nil {
		return nil, nil, err
	}
	agent, err := getByID[AgentConfig](ctx, s.db, "agent", a.AgentConfigID)
	if err != nil {
		return nil, nil, err
	}
	if !allowsIMAgent(a.OwnerID, agent) {
		return nil, nil, ErrIMAccess
	}
	return a, agent, nil
}

func allowsIMAgent(owner string, agent *AgentConfig) bool {
	return agent.SupportsIM() && Visible(agent.Scope, agent.OwnerID, owner, false)
}

// SupportsIM reports whether an agent can retain Slack bindings.
func (agent *AgentConfig) SupportsIM() bool {
	return agent.Behavior.Purpose == "" && (agent.Memory.Tools || (agent.Compaction.Enabled && agent.Compaction.ResetMode()))
}

// ValidAccess admits only the explicit member and workspace policies.
func (a *IMAccount) ValidAccess() bool {
	return a.Access == "listed" || a.Access == "members"
}

// AllowsMCP checks the team's explicit grant. Private servers never enter IM.
func (a *IMAccount) AllowsMCP(m *McpServerConfig) bool {
	return m.Enabled && m.Scope == ScopeGlobal && slices.Contains(a.MCPServers, m.ID) && m.CheckScope() == nil
}

func (a *IMAccount) checkReferences(ctx context.Context, tx bun.Tx) error {
	if !a.ValidAccess() {
		return ErrIMAccess
	}
	var u User
	if err := shareRow(ctx, tx, &u, "id = ?", a.OwnerID); err != nil {
		return err
	}
	if !activeOwner(&u) {
		return ErrIMAccess
	}
	var agent AgentConfig
	if a.AgentConfigID != "" {
		if !IsID(a.AgentConfigID) || shareRow(ctx, tx, &agent, "id = ?", a.AgentConfigID) != nil || !allowsIMAgent(a.OwnerID, &agent) {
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
		if !IsID(id) || shareRow(ctx, tx, &m, "id = ?", id) != nil || !a.AllowsMCP(&m) {
			return fmt.Errorf("%w: only enabled non-Slack shared MCP servers can be selected", ErrIMAccess)
		}
	}
	return nil
}

// SaveAccount resolves masked values under the same lock that advances the version.
func (s *IMStore) SaveAccount(ctx context.Context, a *IMAccount, mask string) error {
	a.Name = strings.TrimSpace(a.Name)
	a.Description = strings.TrimSpace(a.Description)
	if err := validateIMBehavior(a.Name, a.Description, a.ResponseMode); err != nil {
		return err
	}
	a.DMApprover = strings.TrimSpace(a.DMApprover)
	a.GuardrailContact = strings.TrimSpace(a.GuardrailContact)
	if a.GuardrailContact != "" && !imMemberID.MatchString(a.GuardrailContact) {
		return fmt.Errorf("%w: enter one Slack member ID for the guardrail contact", ErrIMAccess)
	}
	if (a.DMApprover != "" || a.UnifiedApprovals) && !imMemberID.MatchString(a.DMApprover) {
		return fmt.Errorf("%w: enter one Slack member ID for DM approvals", ErrIMAccess)
	}
	if a.Access == "" {
		a.Access = "listed"
	}
	if a.Concurrency == 0 {
		a.Concurrency = 4
	}
	if a.Concurrency < 1 || a.Concurrency > 32 || !a.ValidAccess() {
		return fmt.Errorf("%w: check access and concurrency (1–32)", ErrIMAccess)
	}
	if !IsID(a.ID) || !IsID(a.DefinitionID) {
		return ErrIMAccess
	}
	return writeTx(ctx, s.db, func(ctx context.Context, tx bun.Tx) error {
		prev, err := lockConnection(ctx, tx, a.ID, a.OwnerID, a.Version)
		if err != nil {
			return err
		}
		if !a.sameDefinition(prev) {
			return fmt.Errorf("%w: review and apply definition changes separately", ErrIMAccess)
		}
		if err := prev.checkPeers(ctx, tx, a.Peers); err != nil {
			return err
		}
		if err := a.checkReferences(ctx, tx); err != nil {
			return err
		}
		if a.Enabled {
			if err := installationAccess(ctx, tx, prev); err != nil {
				return err
			}
		}
		if err := prev.openTokens(); err != nil {
			return err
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
		if err := a.checkTaskTargets(ctx, tx); err != nil {
			return err
		}
		a.TeamID, a.AppID, a.BotID, a.BotUserID = prev.TeamID, prev.AppID, prev.BotID, prev.BotUserID
		a.Verified = false
		a.Version = prev.Version + 1
		a.UpdatedAt = time.Now().UTC()
		a.BotToken = sealSecret("im_accounts.bot_token/"+a.ID, a.BotToken)
		a.AppToken = sealSecret("im_accounts.app_token/"+a.ID, a.AppToken)
		a.CreatedAt = prev.CreatedAt
		if a.Name != prev.Name {
			if err := rememberIMAgentName(ctx, tx, prev); err != nil {
				return err
			}
		}
		if _, err := tx.NewUpdate().Model(a).WherePK().Exec(ctx); err != nil {
			return err
		}
		if err := saveAccountOptions(ctx, tx, a); err != nil {
			return err
		}
		if err := fenceIMVersion(ctx, tx, a.ID); err != nil {
			return err
		}
		return archiveRestrictedPlaces(ctx, tx, prev, a)
	})
}

// Disable invalidates pending work on an internal stop.
func (s *IMStore) Disable(ctx context.Context, id string) error {
	return writeTx(ctx, s.db, func(ctx context.Context, tx bun.Tx) error {
		var a IMAccount
		if err := lockRow(ctx, tx, &a, "id=?", id); err != nil {
			return err
		}
		if err := checkReview(ctx, id, int64(a.Version), ""); err != nil {
			return err
		}
		return disableConnection(ctx, tx, id)
	})
}

// DisableVersion stops a stale installation without touching a concurrent reconfiguration.
func (s *IMStore) DisableVersion(ctx context.Context, id string, version int) error {
	return writeTx(ctx, s.db, func(ctx context.Context, tx bun.Tx) error {
		var a IMAccount
		err := lockRow(ctx, tx, &a, "id=?", id)
		if errors.Is(err, ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		if !a.Enabled || a.Version != version {
			return nil
		}
		return disableConnection(ctx, tx, id)
	})
}

func disableConnection(ctx context.Context, tx bun.Tx, id string) error {
	res, err := tx.NewUpdate().Model((*IMAccount)(nil)).Set("enabled = FALSE").Set("verified = FALSE").Set("version = version + 1").Set("updated_at = ?", time.Now().UTC()).Where("id = ?", id).Exec(ctx)
	if err != nil {
		return err
	}
	if err := requireRows(res); err != nil {
		return err
	}
	return fenceIMVersion(ctx, tx, id)
}

func fenceIMVersion(ctx context.Context, tx bun.Tx, id string) error {
	if _, err := tx.NewDelete().Model((*IMMemoryProposal)(nil)).Where("account_id=?", id).Exec(ctx); err != nil {
		return err
	}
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
	denied := false
	err := s.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		var row IMAccount
		if err := lockRow(ctx, tx, &row, "id=?", a.ID); err != nil {
			return err
		}
		if !row.Enabled || row.Version != a.Version || row.AppID != "" && (row.TeamID != a.TeamID || row.AppID != a.AppID || row.BotID != a.BotID || row.BotUserID != a.BotUserID) {
			return ErrIMAccess
		}
		row.TeamID, row.AppID = a.TeamID, a.AppID
		if err := installationAccess(ctx, tx, &row); err != nil {
			if !errors.Is(err, ErrIMAccess) {
				return err
			}
			// Commit the fence before reporting a denied first installation.
			denied = true
			return disableConnection(ctx, tx, row.ID)
		}
		row.Verified, row.BotID, row.BotUserID = true, a.BotID, a.BotUserID
		_, err := tx.NewUpdate().Model(&row).Column("verified", "team_id", "app_id", "bot_id", "bot_user_id").WherePK().Exec(ctx)
		return err
	})
	if err != nil {
		return err
	}
	if denied {
		return ErrIMAccess
	}
	a.Verified = true
	return nil
}

// revokeIM fences outstanding work in the same transaction as removing
// the user's role or the referenced agent.
func revokeIM(ctx context.Context, tx bun.Tx, field, id string) error {
	return revokeIMExcept(ctx, tx, field, id, "")
}

func revokeIMExcept(ctx context.Context, tx bun.Tx, field, id, keepOwner string) error {
	if field == "agent_config_id" {
		// An author cannot keep an agent public by referencing it in a definition.
		q := tx.NewUpdate().Model((*IMDefinition)(nil)).Where("agent_config_id=?", id).
			Set("scope=?", ScopePrivate).Set("agent_config_id=NULL").Set("version=version+1").Set("updated_at=?", time.Now().UTC())
		if keepOwner != "" {
			q = q.Where("(owner_id<>? OR scope=?)", keepOwner, ScopeGlobal)
		}
		if _, err := q.Exec(ctx); err != nil {
			return err
		}
	}
	accounts := tx.NewSelect().Model((*IMAccount)(nil)).Column("id").Where("?=?", bun.Ident(field), id)
	if keepOwner != "" {
		accounts = accounts.Where("owner_id<>?", keepOwner)
	}
	var ids []string
	if err := rowLock(accounts, "UPDATE").Scan(ctx, &ids); err != nil {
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
