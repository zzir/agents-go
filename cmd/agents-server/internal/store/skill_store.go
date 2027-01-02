package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/uptrace/bun"
	"github.com/uptrace/bun/dialect"
)

// repoLabelOf reduces an import source to the prefix its skills' names carry:
// "owner/repo" for github.com, the URL's host otherwise, "" for workbench-authored.
func repoLabelOf(sourceRepo string) string {
	if sourceRepo == "" {
		return ""
	}
	u, err := url.Parse(sourceRepo)
	if err != nil || u.Host == "" {
		return sourceRepo
	}
	host := strings.ToLower(u.Host) // a host is case-insensitive; a label is not
	if host == "github.com" {
		if parts := strings.Split(strings.Trim(u.Path, "/"), "/"); len(parts) >= 2 {
			return parts[0] + "/" + strings.TrimSuffix(parts[1], ".git")
		}
	}
	return host
}

// QualifiedName is the model-facing skill name: "<repo label>:<name>" for an
// imported skill, the bare frontmatter name for a workbench-authored one
// (decisions §5.31).
func (m *Skill) QualifiedName() string {
	if m.RepoLabel != "" {
		return m.RepoLabel + ":" + m.Name
	}
	return m.Name
}

// SkillStore persists SKILL.md documents.
type SkillStore struct {
	*CrudStore[Skill]
	db bun.IDB
}

// NewSkillStore returns a SkillStore backed by db. Names are unique per scope
// (partial indexes, decisions §5.29); a duplicate is a UNIQUE error.
func NewSkillStore(db bun.IDB) *SkillStore {
	return &SkillStore{CrudStore: NewCrudStore[Skill](db, "skill"), db: db}
}

// Create inserts the skill.
func (s *SkillStore) Create(ctx context.Context, m *Skill) error { return s.create(ctx, m) }

// DeleteOwnedBy removes the skill while it still belongs to expectOwner.
func (s *SkillStore) DeleteOwnedBy(ctx context.Context, id, expectOwner string) error {
	return removeUnreferenced(ctx, s.CrudStore, "skills", id, expectOwner)
}

// SetScope moves the skill between global and private; expectOwner is the
// owner the caller authorized against.
func (s *SkillStore) SetScope(ctx context.Context, id, scope, expectOwner string) error {
	return setScopeOf(ctx, s.CrudStore, id, scope, expectOwner)
}

// SetOwner transfers the skill to another user.
func (s *SkillStore) SetOwner(ctx context.Context, id, ownerID string) error {
	return setOwnerOf(ctx, s.CrudStore, id, ownerID)
}

// Update overwrites the skill in one transaction that reads the stored row
// (locked) and hands it to prepare, the shape every scoped entity uses.
func (s *SkillStore) Update(ctx context.Context, id string, m *Skill, prepare func(prev *Skill) error) error {
	return s.updateInTx(ctx, id, m, prepare)
}

// ListMeta returns the skills ownerID may see in scopedListOrder, without
// their content; a document body rides only on Get/GetByNameFor.
func (s *SkillStore) ListMeta(ctx context.Context, ownerID string, admin bool) ([]Skill, error) {
	var out []Skill
	q := s.db.NewSelect().Model(&out).
		ExcludeColumn("content").
		OrderExpr(scopedListOrder)
	q = visibleTo(q, ownerID, admin)
	if err := q.Scan(ctx); err != nil {
		return nil, fmt.Errorf("listing skills: %w", err)
	}
	return out, nil
}

// GetByNameFor resolves a MODEL-FACING name (QualifiedName) for ownerID,
// own-over-global (decisions §5.29); ErrNotFound-wrapping error when none matches.
func (s *SkillStore) GetByNameFor(ctx context.Context, qualified, ownerID string) (*Skill, error) {
	short := qualified
	if _, after, ok := strings.CutLast(qualified, ":"); ok {
		short = after
	}
	var rows []Skill
	err := s.db.NewSelect().Model(&rows).
		Where("name = ?", short).
		Where("(scope = ? OR owner_id = ?)", ScopeGlobal, ownerID).
		// Own-over-global is a PRIVATE row winning: owning the global one does
		// not make it the shadow (see Shadows).
		OrderExpr("CASE WHEN scope = ? AND owner_id = ? THEN 0 ELSE 1 END", ScopePrivate, ownerID).
		OrderExpr("created_at ASC").
		Scan(ctx)
	if err != nil {
		return nil, fmt.Errorf("getting skill %q: %w", qualified, err)
	}
	for i := range rows {
		if rows[i].QualifiedName() == qualified {
			return &rows[i], nil
		}
	}
	return nil, fmt.Errorf("getting skill %q: %w", qualified, ErrNotFound)
}

// RepoGroup returns the scope of ownerID's group for repo (one scope by
// construction — decisions §5.31). ok=false means they hold no such group.
func (s *SkillStore) RepoGroup(ctx context.Context, repo, ownerID string) (scope string, ok bool, err error) {
	m := new(Skill)
	err = s.db.NewSelect().Model(m).Column("scope").
		Where("source_repo = ?", repo).
		Where("owner_id = ?", ownerID).
		Limit(1).Scan(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("finding repo group %s: %w", repo, err)
	}
	return m.Scope, true, nil
}

// ErrGroupExists marks a repo-group transfer refused because the target owner
// already holds a group for that repository. Handlers map it to 409.
var ErrGroupExists = errors.New("the new owner already has this repository")

// SetRepoOwner transfers a whole repo group to newOwner, both groups locked
// in one transaction (decisions §5.31): ErrGroupExists when newOwner already
// holds one, ErrNoSuchUser when the account is gone, a taken name a UNIQUE error.
func (s *SkillStore) SetRepoOwner(ctx context.Context, repo, ownerID, newOwner string) error {
	err := s.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		if err := requireUser(ctx, tx, newOwner); err != nil {
			return err
		}
		if err := lockReviewedRepo(ctx, tx, repo, ownerID); err != nil {
			return err
		}
		if _, held, err := lockedRepoGroup(ctx, tx, repo, ownerID); err != nil {
			return err
		} else if !held {
			return ErrNotFound
		}
		if _, taken, err := lockedRepoGroup(ctx, tx, repo, newOwner); err != nil {
			return err
		} else if taken {
			return ErrGroupExists
		}
		res, err := tx.NewUpdate().Model((*Skill)(nil)).
			Set("edit_version=edit_version+1").Set("owner_id = ?", newOwner).
			Set("updated_at = ?", time.Now().UTC()).
			Where("source_repo = ?", repo).
			Where("owner_id = ?", ownerID).
			Exec(ctx)
		if err == nil {
			err = requireRows(res)
		}
		return err
	})
	if err != nil {
		return fmt.Errorf("transferring repo %s: %w", repo, err)
	}
	return nil
}

// SetRepoScope flips a repo group (detached rows included) in one statement,
// all or nothing (decisions §5.31). Returns how many rows flipped.
func (s *SkillStore) SetRepoScope(ctx context.Context, repo, ownerID, scope string) (int, error) {
	var count int64
	err := s.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		if err := lockReviewedRepo(ctx, tx, repo, ownerID); err != nil {
			return err
		}
		res, err := tx.NewUpdate().Model((*Skill)(nil)).
			Set("edit_version=edit_version+1").Set("scope = ?", scope).
			Set("updated_at = ?", time.Now().UTC()).
			Where("source_repo = ?", repo).
			Where("owner_id = ?", ownerID).
			Where("scope != ?", scope).
			Exec(ctx)
		if err != nil {
			return fmt.Errorf("setting repo %s scope: %w", repo, err)
		}
		count, err = res.RowsAffected()
		if err != nil {
			return fmt.Errorf("setting repo %s scope: %w", repo, err)
		}
		return nil
	})
	return int(count), err
}

// ImportDoc is one fetched SKILL.md ready to land: its place in the source
// and the parsed frontmatter the row carries.
type ImportDoc struct {
	Path, SHA, Name, Description, Content string
}

// ImportOutcome names what one document did. Action is "created", "updated",
// "unchanged" or "skipped"; Reason carries the why of a skip.
type ImportOutcome struct {
	Label, Name, Action, Reason string
}

// ApplyImport lands a whole fetched import in ONE transaction against the
// group re-read under lock (decisions §5.31); a group whose shape moved since
// the caller resolved wantScope/wantExisted is ErrOwnershipChanged.
func (s *SkillStore) ApplyImport(ctx context.Context, repo, owner, wantScope string, wantExisted bool, docs []ImportDoc) ([]ImportOutcome, error) {
	var out []ImportOutcome
	err := s.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		if err := lockReviewedRepo(ctx, tx, repo, owner); err != nil {
			return err
		}
		scope, existed, err := lockedRepoGroup(ctx, tx, repo, owner)
		if err != nil {
			return err
		}
		if existed != wantExisted || (existed && scope != wantScope) {
			return ErrOwnershipChanged
		}
		if !existed {
			scope = ScopePrivate // a fresh group lands private to its importer
		}
		out = make([]ImportOutcome, 0, len(docs))
		for _, d := range docs {
			out = append(out, applyImportDoc(ctx, tx, repo, owner, scope, d))
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("importing %s: %w", repo, err)
	}
	return out, nil
}

// lockedRepoGroup reads the group's scope with its rows locked (PostgreSQL;
// SQLite's single writer serializes).
func lockedRepoGroup(ctx context.Context, tx bun.Tx, repo, owner string) (scope string, existed bool, err error) {
	m := new(Skill)
	q := rowLock(tx.NewSelect().Model(m).Column("scope").
		Where("source_repo = ?", repo).
		Where("owner_id = ?", owner).
		Limit(1), "UPDATE")
	if err := q.Scan(ctx); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return "", false, nil
		}
		return "", false, err
	}
	return m.Scope, true, nil
}

// applyImportDoc lands one document in a savepoint: a store fault skips the
// document, not the transaction (invariant 60).
func applyImportDoc(ctx context.Context, tx bun.Tx, repo, owner, scope string, d ImportDoc) ImportOutcome {
	label := d.Path
	if label == "" {
		label = repo
	}
	res := ImportOutcome{Label: label, Name: d.Name}
	err := tx.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		var err error
		res.Action, res.Reason, err = importDoc(ctx, tx, repo, owner, scope, d)
		return err
	})
	if err != nil {
		res.Action, res.Reason = "skipped", importWriteReason(err, d.Name)
	}
	return res
}

// importDoc creates, refreshes or leaves the row for d, answering the action
// and a skip's reason; a store fault comes back as the error instead.
func importDoc(ctx context.Context, tx bun.Tx, repo, owner, scope string, d ImportDoc) (action, reason string, err error) {
	prev := new(Skill)
	err = tx.NewSelect().Model(prev).
		Where("source_repo = ?", repo).
		Where("COALESCE(source_path, '') = ?", d.Path).
		Where("owner_id = ?", owner).
		Limit(1).Scan(ctx)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		sk := &Skill{
			Name: d.Name, Description: d.Description, Content: d.Content,
			Scope: scope, OwnerID: owner,
			SourceRepo: repo, SourcePath: d.Path, SourceSHA: d.SHA,
		}
		if _, err := tx.NewInsert().Model(sk).Exec(ctx); err != nil {
			return "", "", err
		}
		return "created", "", nil
	case err != nil:
		return "", "", err
	case prev.Detached:
		return "skipped", "edited locally (detached)", nil
	case prev.Content == d.Content:
		return "unchanged", "", nil
	}
	upd := *prev
	upd.EditVersion++
	upd.Name, upd.Description, upd.Content, upd.SourceSHA = d.Name, d.Description, d.Content, d.SHA
	if _, err := tx.NewUpdate().Model(&upd).
		ExcludeColumn("id", "created_at").
		Where("id = ?", prev.ID).
		Exec(ctx); err != nil {
		return "", "", err
	}
	return "updated", "", nil
}

// importWriteReason words a failed document write (a name collision by name).
func importWriteReason(err error, name string) string {
	if _, dup := UniqueViolation(err); dup {
		return "name " + name + " already in use"
	}
	return err.Error()
}

// SkillReview identifies one member of a reviewed repository group.
type SkillReview struct {
	ID       string `json:"id"`
	Revision string `json:"revision"`
}
type skillReviewKey struct{}

// WithSkillReview pins the entire group. An empty slice requires a new group.
func WithSkillReview(ctx context.Context, expected []SkillReview) (context.Context, error) {
	seen := make(map[string]string, len(expected))
	for _, item := range expected {
		rev, err := ParseRevision([]string{item.Revision})
		if err != nil || rev.ID != item.ID || seen[item.ID] != "" {
			return nil, ErrInvalidRevision
		}
		seen[item.ID] = item.Revision
	}
	return context.WithValue(ctx, skillReviewKey{}, seen), nil
}

func lockReviewedRepo(ctx context.Context, tx bun.Tx, repo, owner string) error {
	// Serialize even the first import and both sides of a transfer. All network
	// work has already finished. Lock individual rows against local edits.
	if tx.Dialect().Name() == dialect.PG {
		if _, err := tx.ExecContext(ctx, "SELECT pg_advisory_xact_lock(7711,hashtext(?))", repo); err != nil {
			return err
		}
	}
	expected, ok := ctx.Value(skillReviewKey{}).(map[string]string)
	if !ok {
		return nil
	}
	var rows []Skill
	q := tx.NewSelect().Model(&rows).Column("id", "edit_version").Where("source_repo = ? AND owner_id = ?", repo, owner).Order("id")
	if err := rowLock(q, "UPDATE").Scan(ctx); err != nil {
		return err
	}
	if len(rows) != len(expected) {
		return ErrRevisionConflict
	}
	for _, r := range rows {
		if expected[r.ID] != r.Revision {
			return ErrRevisionConflict
		}
	}
	if root, ok := ctx.Value(reviewKey{}).(Review); ok && expected[root.Target.ID] != root.Target.String() {
		return ErrRevisionConflict
	}
	return nil
}
