package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/uptrace/bun"
	"github.com/uptrace/bun/dialect"
)

// schemaModels is every persisted model — the tables CreateSchema creates and
// verifySchema probes.
var schemaModels = []any{
	(*Session)(nil),
	(*SessionSummary)(nil),
	(*SessionNoteProposal)(nil),
	(*noteProgress)(nil),
	(*SessionOrder)(nil),
	(*IMRelay)(nil),
	(*IMApproval)(nil),
	(*IMMemoryProposal)(nil),
	(*imDMApprover)(nil),
	(*imGuardrailContact)(nil),
	(*imUnifiedReviewer)(nil),
	(*imTieredApprovals)(nil),
	(*imApprovalDM)(nil),
	(*IMCardUpdate)(nil),
	(*IMDefinition)(nil),
	(*IMAccount)(nil),
	(*imConnectionSnapshot)(nil),
	(*imAutomaticPromotion)(nil),
	(*imFileOption)(nil),
	(*imImageBinding)(nil),
	(*imImageDisclosure)(nil),
	(*imImageInput)(nil),
	(*IMPlace)(nil),
	(*imSessionTitle)(nil),
	(*IMConversation)(nil),
	(*IMRun)(nil),
	(*IMInbound)(nil),
	(*IMOutbound)(nil),
	(*IMFileDelivery)(nil),
	(*IMSchedule)(nil),
	(*imFollowup)(nil),
	(*imFollowupRequest)(nil),
	(*imChannelFollowup)(nil),
	(*imFixedReminder)(nil),
	(*imRequestZone)(nil),
	(*IMScheduleRun)(nil),
	(*entryRow)(nil),
	(*appendPointRow)(nil),
	(*AgentConfig)(nil),
	(*McpServerConfig)(nil),
	(*Skill)(nil),
	(*Memory)(nil),
	(*Setting)(nil),
	(*Provider)(nil),
	(*Workflow)(nil),
	(*Trigger)(nil),
	(*Sandbox)(nil),
	(*Workspace)(nil),
	(*TraceEvent)(nil),
	(*TraceBlob)(nil),
	(*Guardrail)(nil),
	(*PendingApproval)(nil),
	(*Task)(nil),
	(*Wakeup)(nil),
	(*ContextProfile)(nil),
	(*Attachment)(nil),
	(*User)(nil),
	(*Identity)(nil),
	(*AuthToken)(nil),
	(*AuditEvent)(nil),
}

// CreateSchema creates every table and supporting index IF NOT EXISTS, then
// verifies their shape (verifySchema, verifyIndexes) — invariant 25.
func CreateSchema(ctx context.Context, db *bun.DB) error {
	for _, model := range schemaModels {
		if _, err := db.NewCreateTable().Model(model).IfNotExists().Exec(ctx); err != nil {
			return fmt.Errorf("creating table for %T: %w", model, err)
		}
	}
	if err := verifySchema(ctx, db); err != nil {
		return err
	}
	if err := migrateGuardrailNames(ctx, db); err != nil {
		return err
	}
	if err := migrateApprovalLists(ctx, db); err != nil {
		return err
	}
	pg := db.Dialect().Name() == dialect.PG
	indexes := schemaIndexes(pg)
	for _, ix := range indexes {
		q := db.NewCreateIndex().Model(ix.model).Index(ix.name).IfNotExists()
		if ix.unique {
			q = q.Unique()
		}
		if ix.expr != "" {
			q = q.ColumnExpr(ix.expr)
		} else {
			q = q.Column(ix.columns...)
		}
		if ix.where != "" {
			q = q.Where(ix.where)
		}
		if _, err := q.Exec(ctx); err != nil {
			return fmt.Errorf("creating index %s: %w", ix.name, err)
		}
	}
	return verifyIndexes(ctx, db, indexes)
}

// schemaIndex is one supporting index, created IF NOT EXISTS and, when
// unique, probed by shape at startup (verifyIndexes).
type schemaIndex struct {
	model  any
	name   string
	unique bool
	// columns are the indexed columns in order. With expr set, creation uses
	// that raw expression and columns are the identifiers the probe expects in it.
	columns []string
	expr    string
	where   string
}

// schemaIndexes lists every supporting index; the case-insensitive workflow
// name is the one dialect-specific expression.
func schemaIndexes(pg bool) []schemaIndex {
	workflowName := "name COLLATE NOCASE"
	if pg {
		workflowName = "lower(name)"
	}
	return []schemaIndex{
		{model: (*SessionOrder)(nil), name: "idx_session_order", columns: []string{"session_id", "created_at"}},
		{model: (*IMMemoryProposal)(nil), name: "idx_im_memory_call", unique: true, columns: []string{"run_id", "call_id"}},
		{model: (*IMMemoryProposal)(nil), name: "idx_im_memory_account", columns: []string{"account_id", "expires_at"}},
		{model: (*IMApproval)(nil), name: "idx_im_approval_message", unique: true, columns: []string{"outbound_id"}},
		{model: (*IMApproval)(nil), name: "idx_im_approval_call", unique: true, columns: []string{"run_id", "pause", "call_id"}},
		{model: (*IMCardUpdate)(nil), name: "idx_im_card_updates", columns: []string{"account_id", "original_id"}},
		{model: (*imApprovalDM)(nil), name: "idx_im_approval_dm_original", unique: true, columns: []string{"original_id"}},
		{model: (*imApprovalDM)(nil), name: "idx_im_approval_dm_button", unique: true, columns: []string{"token"}},
		{model: (*IMApproval)(nil), name: "idx_im_approval_state", columns: []string{"account_id", "status"}},
		{model: (*IMOutbound)(nil), name: "idx_im_receipt", columns: []string{"account_id", "channel_id", "posted_ts"}},
		{model: (*IMDefinition)(nil), name: "idx_im_definition_name", unique: true, expr: "owner_id, " + workflowName, columns: []string{"owner_id", "name"}},
		{model: (*IMDefinition)(nil), name: "idx_im_definition_agent", columns: []string{"agent_config_id"}},
		{model: (*IMAccount)(nil), name: "idx_im_name", unique: true, expr: "owner_id, " + workflowName, columns: []string{"owner_id", "name"}},
		{model: (*IMAccount)(nil), name: "idx_im_installation", unique: true, columns: []string{"team_id", "app_id"}, where: "app_id <> ''"},
		{model: (*IMPlace)(nil), name: "idx_im_place", unique: true, columns: []string{"account_id", "channel_id"}},
		{model: (*IMConversation)(nil), name: "idx_im_thread", unique: true, columns: []string{"place_id", "thread_ts"}},
		{model: (*IMConversation)(nil), name: "idx_im_session", unique: true, columns: []string{"session_id"}},
		{model: (*IMInbound)(nil), name: "idx_im_message", unique: true, columns: []string{"account_id", "channel_id", "ts"}},
		{model: (*IMInbound)(nil), name: "idx_im_thread_input", columns: []string{"account_id", "channel_id", "thread_ts", "created_at"}},
		{model: (*imAutomaticPromotion)(nil), name: "idx_im_promoted_at", columns: []string{"promoted_at"}},
		{model: (*IMInbound)(nil), name: "idx_im_waiting", columns: []string{"status", "updated_at"}},
		{model: (*IMInbound)(nil), name: "idx_im_queue", columns: []string{"account_id", "status", "created_at"}},
		{model: (*IMRun)(nil), name: "idx_im_run_thread", columns: []string{"account_id", "channel_id", "thread_ts"}},
		{model: (*IMRun)(nil), name: "idx_im_run_session", columns: []string{"session_id", "status"}},
		{model: (*IMRun)(nil), name: "idx_im_run_first", columns: []string{"session_id", "session_gen", "created_at", "id"}},
		{model: (*imImageInput)(nil), name: "idx_im_image_run", unique: true, columns: []string{"run_id"}},
		{model: (*IMOutbound)(nil), name: "idx_im_part", unique: true, columns: []string{"run_id", "kind", "pause", "part"}},
		{model: (*IMOutbound)(nil), name: "idx_im_delivery", columns: []string{"account_id", "status", "created_at"}},
		{model: (*IMFileDelivery)(nil), name: "idx_im_file_run", unique: true, columns: []string{"run_id"}},
		{model: (*IMSchedule)(nil), name: "idx_im_schedule_owner", columns: []string{"owner_id"}},
		{model: (*IMSchedule)(nil), name: "idx_im_schedule_account", columns: []string{"account_id"}},
		{model: (*imFollowup)(nil), name: "idx_im_followup_request", unique: true, columns: []string{"owner_id", "request_id"}},
		{model: (*imFollowup)(nil), name: "idx_im_followup_session", columns: []string{"session_id"}},
		{model: (*imFollowupRequest)(nil), name: "idx_im_followup_request_schedule", unique: true, columns: []string{"schedule_id"}},
		{model: (*imFollowupRequest)(nil), name: "idx_im_followup_request_control", unique: true, columns: []string{"outbound_id"}, where: "outbound_id is not null"},
		{model: (*IMScheduleRun)(nil), name: "idx_im_schedule_tick", unique: true, columns: []string{"schedule_id", "fire_key"}},
		{model: (*IMScheduleRun)(nil), name: "idx_im_schedule_queue", columns: []string{"account_id", "status", "created_at"}},
		{model: (*IMScheduleRun)(nil), name: "idx_im_followup_deadline", columns: []string{"deadline"}, where: "fire_key='once' AND status='queued'"},
		{model: (*IMScheduleRun)(nil), name: "idx_im_schedule_history", columns: []string{"schedule_id", "created_at"}},
		// Entry rows are addressed by (session, generation); both indexes are
		// UNIQUE and load-bearing: seqs and entry ids are never issued twice
		// (spec §2.5e2).
		{model: (*entryRow)(nil), name: "idx_entries_session_seq", unique: true, columns: []string{"session_id", "gen", "seq"}},
		// Point lookups by entry id, else resolving one entry reads the session.
		{model: (*entryRow)(nil), name: "idx_entries_entry_id", unique: true, columns: []string{"session_id", "gen", "entry_id"}},
		// Trace events are read as "all spans of a session, ordered by id".
		{model: (*TraceEvent)(nil), name: "idx_trace_events_session_id", columns: []string{"session_id", "id"}},
		// Task lookups run by parent (per chat turn) and by child session (per
		// run start), generation included.
		{model: (*Task)(nil), name: "idx_tasks_parent_session_id", columns: []string{"parent_session_id", "parent_session_gen"}},
		{model: (*Task)(nil), name: "idx_tasks_child_session_id", columns: []string{"child_session_id", "child_session_gen"}},
		// Trace retention prunes by age.
		{model: (*TraceEvent)(nil), name: "idx_trace_events_created_at", columns: []string{"created_at"}},
		// Memories are read by scope; the key is unique within one (the upsert).
		{model: (*Memory)(nil), name: "idx_memories_scope", columns: []string{"scope_kind", "scope_id"}},
		{model: (*Memory)(nil), name: "idx_memories_scope_key", unique: true, columns: []string{"scope_kind", "scope_id", "gen", "key"}},
		// The session list orders by recency OF CHANGE (spec §2.5e2), per
		// owner in the sidebar; a workspace's sessions are counted before its delete.
		{model: (*Session)(nil), name: "idx_sessions_updated_at", columns: []string{"updated_at"}},
		{model: (*Session)(nil), name: "idx_sessions_owner_updated_at", columns: []string{"owner_id", "updated_at"}},
		{model: (*Session)(nil), name: "idx_sessions_sidebar", columns: []string{"owner_id", "hidden", "pinned", "updated_at", "id"}},
		{model: (*Session)(nil), name: "idx_sessions_workspace_id", columns: []string{"workspace_id"}},
		// Scoped-entity names: unique per visibility context, two partial
		// indexes per table (decisions §5.29). HITL run state names agents by name.
		{model: (*AgentConfig)(nil), name: "idx_agent_configs_name_global", unique: true, columns: []string{"name"}, where: "scope = 'global'"},
		{model: (*AgentConfig)(nil), name: "idx_agent_configs_name_private", unique: true, columns: []string{"owner_id", "name"}, where: "scope = 'private'"},
		{model: (*Provider)(nil), name: "idx_providers_name_global", unique: true, columns: []string{"name"}, where: "scope = 'global'"},
		{model: (*Provider)(nil), name: "idx_providers_name_private", unique: true, columns: []string{"owner_id", "name"}, where: "scope = 'private'"},
		{model: (*McpServerConfig)(nil), name: "idx_mcp_servers_name_global", unique: true, columns: []string{"name"}, where: "scope = 'global'"},
		{model: (*McpServerConfig)(nil), name: "idx_mcp_servers_name_private", unique: true, columns: []string{"owner_id", "name"}, where: "scope = 'private'"},
		// Skill uniqueness is per (visibility context, repo LABEL) — decisions
		// §5.31; COALESCE, since NULLs never collide in a unique index.
		{model: (*Skill)(nil), name: "idx_skills_name_global", unique: true, expr: "COALESCE(repo_label, ''), name", columns: []string{"repo_label", "name"}, where: "scope = 'global'"},
		{model: (*Skill)(nil), name: "idx_skills_name_private", unique: true, expr: "owner_id, COALESCE(repo_label, ''), name", columns: []string{"owner_id", "repo_label", "name"}, where: "scope = 'private'"},
		// Agents reference guardrails by name.
		{model: (*Guardrail)(nil), name: "idx_guardrails_name", unique: true, columns: []string{"name"}},
		// Workflow names follow the per-scope rule, case-insensitively (the
		// tool matches names with EqualFold).
		{model: (*Workflow)(nil), name: "idx_workflows_name_global", unique: true, expr: workflowName, columns: []string{"name"}, where: "scope = 'global'"},
		{model: (*Workflow)(nil), name: "idx_workflows_name_private", unique: true, expr: "owner_id, " + workflowName, columns: []string{"owner_id", "name"}, where: "scope = 'private'"},
		// Draining asks for one session's debts, the restart sweep for every
		// session owed one, the hourly prune for the settled ones by age.
		{model: (*Wakeup)(nil), name: "idx_wakeups_session_state", columns: []string{"session_id", "state"}},
		{model: (*Wakeup)(nil), name: "idx_wakeups_state_created", columns: []string{"state", "created_at"}},
		// A trigger's delivery is owed once: the replay guard, and its backlog's lookup.
		{model: (*Wakeup)(nil), name: "idx_wakeups_trigger_delivery", unique: true, columns: []string{"source_id", "attempt"}, where: "kind = 'trigger'"},
		// A workspace's name is how a person picks it per (owner, sandbox).
		{model: (*Workspace)(nil), name: "idx_workspaces_owner_sandbox_name", unique: true, columns: []string{"owner_id", "sandbox_id", "name"}},
		// Accounts merge by verified email; UNIQUE also arbitrates two first
		// logins racing to create the same account.
		{model: (*User)(nil), name: "idx_users_email", unique: true, columns: []string{"email"}},
		// One provider subject is one login; UNIQUE arbitrates concurrent logins.
		{model: (*Identity)(nil), name: "idx_identities_subject", unique: true, columns: []string{"provider", "subject"}},
		// The audit log is read newest-first and pruned by age.
		{model: (*AuditEvent)(nil), name: "idx_audit_events_created_at", columns: []string{"created_at"}},
		// Every request authenticates by hash lookup — this index IS the auth path.
		{model: (*AuthToken)(nil), name: "idx_auth_tokens_hash", unique: true, columns: []string{"token_hash"}},
	}
}

// verifySchema probes every model with a zero-row SELECT, so a database of
// another shape fails at startup — invariant 25.
func verifySchema(ctx context.Context, db *bun.DB) error {
	for _, model := range schemaModels {
		// The slice destination makes zero rows a valid result (the nil model
		// itself would demand exactly one row).
		var probe []map[string]any
		if err := db.NewSelect().Model(model).Limit(0).Scan(ctx, &probe); err != nil {
			return fmt.Errorf(
				"database schema is out of date for %T (%w); this build changed the database layout and ships no migrations — back up the database if needed, delete it (or drop its tables), and restart to recreate it",
				model, err)
		}
	}
	return nil
}

// verifyIndexes checks every UNIQUE index's catalog definition for its shape:
// uniqueness, the indexed identifiers in order, the partial predicate's
// literal (IF NOT EXISTS keeps an older shape) — invariant 25.
func verifyIndexes(ctx context.Context, db *bun.DB, indexes []schemaIndex) error {
	defs, err := indexDefinitions(ctx, db)
	if err != nil {
		return fmt.Errorf("reading the index catalog: %w", err)
	}
	for _, ix := range indexes {
		if !ix.unique {
			continue
		}
		if err := ix.matches(defs[ix.name]); err != nil {
			return fmt.Errorf(
				"database schema is out of date: index %s %w; this build changed the database layout and ships no migrations — back up the database if needed, delete it (or drop its tables), and restart to recreate it",
				ix.name, err)
		}
	}
	return nil
}

// indexDefinitions returns the catalog's CREATE INDEX statement per index
// name, for the current schema.
func indexDefinitions(ctx context.Context, db *bun.DB) (map[string]string, error) {
	query := `SELECT name, sql FROM sqlite_master WHERE type = 'index' AND sql IS NOT NULL`
	if db.Dialect().Name() == dialect.PG {
		query = `SELECT indexname, indexdef FROM pg_indexes WHERE schemaname = current_schema()`
	}
	rows, err := db.QueryContext(ctx, query)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	defs := map[string]string{}
	for rows.Next() {
		var name, def string
		if err := rows.Scan(&name, &def); err != nil {
			return nil, err
		}
		defs[name] = def
	}
	return defs, rows.Err()
}

// matches reports why def is not this index's shape, nil when it is.
func (ix schemaIndex) matches(def string) error {
	if def == "" {
		return errors.New("is missing")
	}
	d := strings.ToLower(def)
	if !strings.Contains(d, "unique") {
		return errors.New("is not unique")
	}
	// The indexed list starts at the first parenthesis after the table name.
	body := d
	if i := strings.Index(d, "("); i >= 0 {
		body = d[i:]
	}
	pos := 0
	for _, col := range ix.columns {
		i := identIndex(body[pos:], col)
		if i < 0 {
			return fmt.Errorf("does not index %s in (%s)", col, strings.Join(ix.columns, ", "))
		}
		pos += i + len(col)
	}
	if ix.where != "" {
		// The clause's literal part (from its first quote) is what survives
		// the dialects' rewriting; a clause without one is matched whole.
		lit := ix.where
		if q := strings.Index(ix.where, "'"); q >= 0 {
			lit = ix.where[q:]
		}
		if !strings.Contains(body, lit) {
			return fmt.Errorf("is not partial on %s", ix.where)
		}
	}
	return nil
}

// identIndex is strings.Index for an identifier: the match may not touch
// another identifier character on either side.
func identIndex(s, ident string) int {
	isIdent := func(c byte) bool {
		return c == '_' || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9')
	}
	for from := 0; from < len(s); {
		i := strings.Index(s[from:], ident)
		if i < 0 {
			return -1
		}
		i += from
		end := i + len(ident)
		if (i == 0 || !isIdent(s[i-1])) && (end == len(s) || !isIdent(s[end])) {
			return i
		}
		from = i + 1
	}
	return -1
}

// Convert old wildcard rows once so live approval policies have one meaning.
func migrateApprovalLists(ctx context.Context, db *bun.DB) error {
	var rows []AgentConfig
	if err := db.NewSelect().Model(&rows).Column("id", "approval").Where("approval LIKE ?", `%"*"%`).Scan(ctx); err != nil {
		return err
	}
	for i := range rows {
		ac := &rows[i]
		if !slices.Contains(ac.Approval.ApproveTools, "*") {
			continue
		}
		ac.Approval.Mode = ApprovalModeAlways
		ac.Approval.ApproveTools = slices.DeleteFunc(ac.Approval.ApproveTools, func(v string) bool { return v == "*" })
		if _, err := db.NewUpdate().Model(ac).WherePK().Column("approval").Where("approval LIKE ?", `%"*"%`).Exec(ctx); err != nil {
			return err
		}
	}
	return nil
}

// Rewrite double-encoded lists at startup. The API accepts only native lists.
func migrateGuardrailNames(ctx context.Context, db *bun.DB) error {
	var rows []struct{ ID, Guardrails string }
	if err := db.NewSelect().Table("agent_configs").Column("id", "guardrails").Where("guardrails LIKE ?", `%"guardrails"%`).Scan(ctx, &rows); err != nil {
		return err
	}
	for _, row := range rows {
		var fields map[string]json.RawMessage
		if err := json.Unmarshal([]byte(row.Guardrails), &fields); err != nil {
			return err
		}
		raw := fields["guardrails"]
		if len(raw) == 0 || raw[0] != '"' {
			continue
		}
		var encoded string
		if err := json.Unmarshal(raw, &encoded); err != nil {
			return err
		}
		var names []string
		if encoded != "" && json.Unmarshal([]byte(encoded), &names) != nil {
			return fmt.Errorf("invalid guardrail list on agent %s", row.ID)
		}
		fields["guardrails"], _ = json.Marshal(names)
		data, err := json.Marshal(fields)
		if err != nil {
			return err
		}
		if _, err := db.NewUpdate().Table("agent_configs").Set("guardrails=?", string(data)).Where("id=? AND guardrails=?", row.ID, row.Guardrails).Exec(ctx); err != nil {
			return err
		}
	}
	return nil
}
