package store

import (
	"context"
	"fmt"

	"github.com/uptrace/bun"
)

// imSessionTitle tracks explicit renames and the agent addressed in a topic.
type imSessionTitle struct {
	bun.BaseModel `bun:"table:im_session_titles,alias:it"`
	SessionID     string `bun:"session_id,pk,type:uuid"`
	SessionGen    string `bun:"session_gen,pk"`
	AccountID     string `bun:"account_id,type:uuid"`
	Manual        bool
	Agent         string
}

// Topic removes a leading @agent from relays. Match it with the name
// used when the topic was written even after the installation is renamed.
func rememberIMAgentName(ctx context.Context, tx bun.Tx, a *IMAccount) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO im_session_titles (session_id, session_gen, account_id, manual, agent)
		SELECT id, gen, im_account_id, FALSE, ? FROM sessions
		WHERE im_account_id=? AND owner_id=? AND origin='im' AND im_kind='thread' AND name LIKE '%@%'
		ON CONFLICT (session_id, session_gen) DO NOTHING`, a.Name, a.ID, a.OwnerID)
	return err
}

// IMSessionHead is the private input to workbench naming. It is never a wire
// type. A posted scheduled root becomes a thread, so its first run, not its
// current kind or latest follow-up, identifies the source.
type IMSessionHead struct {
	Name, TeamID                     string
	ID, Gen, Agent, Place, BotUserID string
	DM                               bool
	Source, TitleRunID, TitleAgent   string
	ScheduleName                     string
	BotNames                         map[string]string `bun:"-"`
}

func joinIMHead(q *bun.SelectQuery) *bun.SelectQuery {
	return q.Join("JOIN im_accounts AS a ON a.id=s.im_account_id AND a.owner_id=s.owner_id").
		Join("JOIN im_places AS p ON p.id=s.im_place_id AND p.account_id=a.id").
		Join("LEFT JOIN im_session_titles AS it ON it.session_id=s.id AND it.session_gen=s.gen AND it.account_id=a.id").
		Join(`LEFT JOIN im_runs AS r ON r.id=(
			SELECT r0.id FROM im_runs AS r0
			WHERE r0.session_id=s.id AND r0.session_gen=s.gen AND r0.account_id=a.id AND r0.place_id=p.id
			ORDER BY r0.created_at, r0.id LIMIT 1
		)`).
		Join(`LEFT JOIN im_schedule_runs AS t ON r.source='schedule'
			AND t.id=r.schedule_run_id AND t.run_id=r.id AND t.session_id=s.id
			AND t.session_gen=s.gen AND t.account_id=a.id AND t.owner_id=s.owner_id`).
		Where("s.origin='im' AND s.im_kind IN ('thread', 'schedule', 'derived')")
}

// IMSessionHeads resolves an authorized page as a batch.
func (s *SessionStore) IMSessionHeads(ctx context.Context, owner string, ids []string) ([]IMSessionHead, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	if owner == EveryOwner || owner == "" {
		return nil, nil
	}
	var heads []IMSessionHead
	q := joinIMHead(s.db.NewSelect().TableExpr("sessions AS s")).
		ColumnExpr("s.id, s.gen, s.name, a.team_id, a.name AS agent, p.name AS place, p.dm, a.bot_user_id, r.source, t.name AS schedule_name").
		ColumnExpr("coalesce(it.agent, a.name) AS title_agent").
		ColumnExpr(`CASE WHEN s.name LIKE '%@%' AND a.team_id <> '' AND NOT coalesce(it.manual, FALSE)
			AND s.im_kind = 'thread' AND r.source IN ('slack','peer') THEN r.id END AS title_run_id`).
		Where("s.owner_id=?", owner)
	q = q.Where("s.id IN (?)", bun.List(ids))
	if err := q.Scan(ctx, &heads); err != nil {
		return nil, fmt.Errorf("listing IM session sources: %w", err)
	}
	// Fetch labels only when a real mention could have survived in a
	// title. A Slack user ID is meaningful only inside its workspace.
	names := make(map[string]map[string]string)
	for _, h := range heads {
		if h.TitleRunID != "" && names[h.TeamID] == nil {
			names[h.TeamID] = make(map[string]string)
		}
	}
	if len(names) != 0 {
		var bots []struct{ TeamID, BotUserID, Name string }
		if err := s.db.NewSelect().Table("im_accounts").Column("team_id", "bot_user_id", "name").
			Where("owner_id=? AND bot_user_id<>''", owner).Order("id").Scan(ctx, &bots); err != nil {
			return nil, fmt.Errorf("listing IM bot names: %w", err)
		}
		for _, b := range bots {
			if team := names[b.TeamID]; team != nil {
				team[b.BotUserID] = b.Name
			}
		}
		for i := range heads {
			heads[i].BotNames = names[heads[i].TeamID]
		}
	}
	return heads, nil
}

// IMTitleCaptions reads just the original caption, without the injected thread.
func (s *SessionStore) IMTitleCaptions(ctx context.Context, owner string, runs []string) (map[string]string, error) {
	if len(runs) == 0 || owner == "" || owner == EveryOwner {
		return nil, nil
	}
	var rows []struct{ ID, Body string }
	err := s.db.NewSelect().TableExpr("im_runs AS r").Column("r.id").ColumnExpr("r.original AS body").
		Join("JOIN sessions AS s ON s.id=r.session_id AND s.gen=r.session_gen AND s.im_account_id=r.account_id AND s.im_place_id=r.place_id").
		Join("JOIN im_accounts AS a ON a.id=r.account_id AND a.owner_id=s.owner_id").
		Where("s.owner_id=? AND s.origin='im' AND r.id IN (?)", owner, bun.List(runs)).
		Scan(ctx, &rows)
	if err != nil {
		return nil, fmt.Errorf("loading IM title text: %w", err)
	}
	text := make(map[string]string, len(rows))
	for _, row := range rows {
		text[row.ID] = row.Body
	}
	return text, nil
}
