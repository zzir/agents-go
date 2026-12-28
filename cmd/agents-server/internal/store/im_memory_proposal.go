package store

import (
	"context"
	"time"

	"github.com/uptrace/bun"

	"github.com/zzir/agents-go/agents/memory"
)

// IMMemoryProposal is an independent, single-use review for a delivered automatic reply.
type IMMemoryProposal struct {
	bun.BaseModel `bun:"table:im_memory_proposals,alias:mp"`

	ID        string        `bun:"id,pk,type:uuid" json:"id"`
	AccountID string        `bun:"account_id,type:uuid" json:"account_id"`
	SessionID string        `bun:"session_id,type:uuid" json:"session_id"`
	RunID     string        `bun:"run_id,type:uuid" json:"run_id"`
	ToolName  string        `json:"tool_name"`
	Preview   MemoryPreview `bun:"preview,type:text" json:"preview"`
	CreatedAt time.Time     `json:"created_at"`
	ExpiresAt time.Time     `json:"expires_at"`

	// ChannelID and ChannelName identify the source of the proposed addition.
	ChannelID   string `bun:"channel_id,scanonly" json:"channel_id"`
	ChannelName string `bun:"channel_name,scanonly" json:"channel_name"`
	PlaceID     string `bun:"place_id,scanonly" json:"-"`

	CallID  string        `json:"-"`
	Version int           `json:"-"`
	Scope   MemoryScope   `bun:"scope,type:text" json:"-"`
	Change  memory.Change `bun:"mutation,type:text" json:"-"`
}

// AutomaticChannelTurn includes task results returning to an automatic Slack turn.
// Scheduled posts and their wakes also carry Proactive, but have a different parent.
func (r *IMRun) AutomaticChannelTurn(parent *IMRun) bool {
	if !r.Proactive || r.Withheld || r.Destination != "thread" {
		return false
	}
	if r.Source == "slack" {
		return true
	}
	return r.Source == "wake" && parent != nil && parent.ID == r.ParentID &&
		parent.Source == "slack" && parent.Proactive && !parent.Withheld && parent.Status == "completed" &&
		parent.Destination == "thread" && parent.ChannelID == r.ChannelID && parent.ThreadTS == r.ThreadTS &&
		parent.AccountID == r.AccountID && parent.Version == r.Version && parent.AgentConfigID == r.AgentConfigID &&
		parent.SessionID == r.SessionID && parent.SessionGen == r.SessionGen && parent.PlaceID == r.PlaceID &&
		parent.Initiator == r.Initiator
}

func proposalScope(r *IMRun, kind string) (MemoryScope, error) {
	switch kind {
	case MemoryScopeAgent:
		return MemoryScope{Kind: MemoryScopeIMAgent, ID: r.AccountID}, nil
	case MemoryScopeChat:
		return MemoryScope{Kind: kind, ID: r.PlaceID}, nil
	case MemoryScopeSession:
		return MemoryScope{Kind: kind, ID: r.SessionID, Gen: r.SessionGen}, nil
	}
	return MemoryScope{}, ErrMemoryForbidden
}

// ProposeMemory stages a preview without pausing the run or mutating files.
func (s *IMStore) ProposeMemory(ctx context.Context, r *IMRun, callID, tool, args string) error {
	if r == nil || callID == "" || len(callID) > 512 || !r.Proactive || r.Destination != "thread" {
		return ErrIMAccess
	}
	kind, change, err := memory.ParseChange(tool, args)
	if err != nil {
		return err
	}
	sc, err := proposalScope(r, kind)
	if err != nil {
		return err
	}
	if kind == MemoryScopeSession {
		if err := checkSessionMemoryPath(change); err != nil {
			return err
		}
	}
	now := time.Now().UTC()
	p := &IMMemoryProposal{ID: NewID(), RunID: r.ID, SessionID: r.SessionID, AccountID: r.AccountID,
		Version: r.Version, CallID: callID, ToolName: tool, Scope: sc, Change: change, CreatedAt: now, ExpiresAt: now.Add(24 * time.Hour)}
	if err := NewMemoryStore(s.db).PreviewChannelChange(ctx, r.AccountID, r.PlaceID, sc, &p.Change, &p.Preview); err != nil {
		return err
	}
	return s.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		if err := p.checkRun(ctx, tx, "", "running"); err != nil {
			return err
		}
		_, err := tx.NewInsert().Model(p).Exec(ctx)
		return err
	})
}

// Lock in the same order as IM execution. A preview never grants write access.
func (p *IMMemoryProposal) checkRun(ctx context.Context, tx bun.Tx, owner, status string) error {
	a, err := lockInstallation(ctx, tx, p.AccountID, p.Version)
	if err != nil {
		return err
	}
	if owner != "" && a.OwnerID != owner {
		return ErrNotFound
	}
	if err := a.checkReferences(ctx, tx); err != nil {
		return err
	}
	var snap imConnectionSnapshot
	if err := shareRow(ctx, tx, &snap, "account_id=?", a.ID); err != nil {
		return err
	}
	var sess Session
	if err := shareRow(ctx, tx, &sess, "id=?", p.SessionID); err != nil {
		return err
	}
	var r IMRun
	if err := shareRow(ctx, tx, &r, "id=?", p.RunID); err != nil {
		return err
	}
	var parent IMRun
	if r.Source == "wake" {
		if err := shareRow(ctx, tx, &parent, "id=?", r.ParentID); err != nil {
			return err
		}
	}
	sc, err := proposalScope(&r, p.Scope.Mount())
	if err != nil || sc != p.Scope || r.AccountID != a.ID || r.Version != a.Version || r.AgentConfigID != a.AgentConfigID ||
		r.SessionID != p.SessionID || r.Status != status || !r.AutomaticChannelTurn(&parent) ||
		snap.ResponseMode != "active" || !a.AllowsChannel(r.ChannelID) || !a.AllowsMember(r.Initiator) {
		return ErrIMAccess
	}
	var place IMPlace
	if err := shareRow(ctx, tx, &place, "id=?", r.PlaceID); err != nil {
		return err
	}
	if place.DM || place.ChannelID != r.ChannelID || place.AccountID != a.ID {
		return ErrIMAccess
	}
	if sess.OwnerID != a.OwnerID || sess.Gen != r.SessionGen || sess.Hidden || sess.IMKind != "thread" ||
		sess.IMAccountID != a.ID || sess.IMPlaceID != r.PlaceID {
		return ErrIMAccess
	}
	return nil
}

func reviewableMemory(db bun.IDB, rows any, owner string) *bun.SelectQuery {
	return db.NewSelect().Model(rows).
		Join("JOIN im_accounts a ON a.id=mp.account_id AND a.version=mp.version").
		Join("JOIN im_runs r ON r.id=mp.run_id AND r.session_id=mp.session_id AND r.account_id=a.id AND r.version=a.version").
		Join("JOIN sessions s ON s.id=r.session_id AND s.gen=r.session_gen AND s.im_account_id=a.id AND s.im_place_id=r.place_id AND s.owner_id=a.owner_id").
		Join("JOIN im_conversations c ON c.session_id=s.id AND c.session_gen=s.gen AND c.thread_ts=r.thread_ts AND c.place_id=r.place_id").
		Join("JOIN im_places l ON l.id=c.place_id AND l.account_id=a.id AND l.channel_id=r.channel_id AND NOT l.dm").
		Where("a.owner_id=? AND a.enabled AND a.verified AND NOT s.hidden AND s.im_kind='thread'", owner).
		Where("r.status='completed' AND NOT r.withheld AND mp.expires_at>?", time.Now().UTC()).
		Where(`EXISTS (SELECT 1 FROM im_outbound o WHERE o.run_id=r.id AND o.pause=r.pause
			AND o.kind='reply' AND o.status='posted' AND o.posted_ts<>''
			GROUP BY o.parts HAVING count(*)=o.parts AND min(o.part)=1 AND max(o.part)=o.parts)`)
}

// MemoryReviewSummary counts every actionable proposal without loading its preview.
func (s *IMStore) MemoryReviewSummary(ctx context.Context, owner, account string) (int, *time.Time, error) {
	var count int
	var first *time.Time
	err := reviewableMemory(s.db, (*IMMemoryProposal)(nil), owner).
		ColumnExpr("count(*), min(mp.expires_at)").Where("mp.account_id=?", account).Scan(ctx, &count, &first)
	return count, first, err
}

// MemoryProposals returns the oldest pending reviews for this installation owner.
func (s *IMStore) MemoryProposals(ctx context.Context, owner string) ([]IMMemoryProposal, error) {
	var rows []IMMemoryProposal
	err := reviewableMemory(s.db, &rows, owner).ColumnExpr("mp.*, l.channel_id, l.name AS channel_name").
		OrderExpr("mp.created_at,mp.id").Limit(10).Scan(ctx)
	return rows, err
}

// DecideMemoryProposal consumes the proposal in the write transaction. No run resumes.
func (s *IMStore) DecideMemoryProposal(ctx context.Context, owner, id string, approve bool, target string) error {
	return s.decideMemory(ctx, owner, id, approve, target, nil)
}

func (s *IMStore) decideMemory(ctx context.Context, owner, id string, approve bool, target string, in *IMInbound) error {
	if !IsID(id) || !IsID(owner) {
		return ErrNotFound
	}
	p, err := reviewProposal(ctx, s.db, owner, id, "")
	if err != nil {
		return err
	}
	claim := func(ctx context.Context, tx bun.Tx) error {
		if approve || in != nil {
			if err := p.checkRun(ctx, tx, owner, "completed"); err != nil {
				return err
			}
		}
		res, err := tx.NewDelete().Model(p).WherePK().Where("expires_at>?", time.Now().UTC()).Exec(ctx)
		if err != nil {
			return err
		}
		if err := requireRows(res); err != nil {
			return err
		}
		return p.decideCard(ctx, tx, owner, approve, in)
	}
	if !approve {
		if target != "" {
			return ErrIMAccess
		}
		return s.db.RunInTx(ctx, nil, claim)
	}
	sc, c, err := p.Preview.SelectIMMemory(p.AccountID, p.PlaceID, p.Scope, p.Change, target)
	if err != nil {
		return err
	}
	m := &Memory{ScopeKind: sc.Kind, ScopeID: sc.ID, Gen: sc.Gen, WrittenBy: MemoryWrittenByModel, OwnerID: owner}
	return NewMemoryStore(s.db).applyAs(ctx, m, false, c, claim)
}
