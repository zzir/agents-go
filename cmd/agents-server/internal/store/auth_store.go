package store

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/uptrace/bun"
	"github.com/uptrace/bun/dialect"
)

// User roles (docs/howto/workbench-auth.md).
const (
	RoleAdmin  = "admin"
	RoleMember = "member"
)

// NormalizeEmail is the one form an address is compared in: lower-cased,
// surrounding space removed.
func NormalizeEmail(s string) string { return strings.ToLower(strings.TrimSpace(s)) }

// AuthToken kinds: a browser session (sliding expiry) or a personal access
// token (optional fixed expiry).
const (
	TokenKindSession = "session"
	TokenKindPAT     = "pat"
)

// LocalUserID is the implicit account behind --auth token mode: a fixed UUID,
// as every id column is uuid-typed.
const LocalUserID = "00000000-0000-0000-0000-000000000001"

const (
	// sessionTokenTTL is the sliding window a session stays valid without use.
	sessionTokenTTL = 30 * 24 * time.Hour
	// sessionTokenMaxAge is the ceiling sliding cannot pass: a session signs
	// in again after this, however busy it was.
	sessionTokenMaxAge = 90 * 24 * time.Hour
	// tokenSlideEvery caps how often one token's use rewrites its row.
	tokenSlideEvery = time.Hour
)

// ErrLastAdmin refuses the change that would leave no enabled admin.
var ErrLastAdmin = errors.New("that would leave no admin")

// ErrDisabled is a login by an account an admin switched off.
var ErrDisabled = errors.New("account disabled")

// Token prefixes make a leaked string identifiable in a log or a paste
// without revealing anything: the secret part follows the prefix.
const (
	sessionTokenPrefix = "ags_s_"
	patTokenPrefix     = "ags_p_"
)

func newTokenSecret(kind string) string {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	s := base64.RawURLEncoding.EncodeToString(b)
	if kind == TokenKindPAT {
		return patTokenPrefix + s
	}
	return sessionTokenPrefix + s
}

// hashToken is the stored form of a token: SHA-256 hex. The plaintext is
// never written anywhere.
func hashToken(plaintext string) string {
	sum := sha256.Sum256([]byte(plaintext))
	return hex.EncodeToString(sum[:])
}

// UserStore persists accounts and their OAuth identities.
type UserStore struct{ db *bun.DB }

// NewUserStore returns a UserStore backed by db.
func NewUserStore(db *bun.DB) *UserStore { return &UserStore{db: db} }

// EnsureLocalUser upserts the implicit token-mode account and returns it.
func (s *UserStore) EnsureLocalUser(ctx context.Context) (*User, error) {
	u := &User{ID: LocalUserID, Email: "local@localhost", Name: "Local", Role: RoleAdmin}
	if _, err := s.db.NewInsert().Model(u).On("CONFLICT (id) DO NOTHING").Exec(ctx); err != nil {
		return nil, fmt.Errorf("ensuring the local user: %w", err)
	}
	return s.ByID(ctx, LocalUserID)
}

// ByID returns one user, ErrNotFound when absent.
func (s *UserStore) ByID(ctx context.Context, id string) (*User, error) {
	return getByID[User](ctx, s.db, "user", id)
}

// List returns every account, oldest first — the admin's user management view.
func (s *UserStore) List(ctx context.Context) ([]User, error) {
	var out []User
	if err := s.db.NewSelect().Model(&out).OrderExpr("created_at ASC").Scan(ctx); err != nil {
		return nil, fmt.Errorf("listing users: %w", err)
	}
	return out, nil
}

// CountReal counts the accounts people sign in as — every user but the
// token-mode local one.
func (s *UserStore) CountReal(ctx context.Context) (int, error) {
	n, err := countRows(ctx, s.db.NewSelect().Model((*User)(nil)).Where("id != ?", LocalUserID))
	if err != nil {
		return 0, fmt.Errorf("counting users: %w", err)
	}
	return n, nil
}

// UserPatch is what an admin may change about an account; a nil field is
// left alone.
type UserPatch struct {
	Actor    string
	Role     *string
	Disabled *bool
}

// Patch applies p to one account, refusing to leave no enabled admin
// (ErrLastAdmin; the local account does not count). ErrNotFound when absent.
func (s *UserStore) Patch(ctx context.Context, id string, p UserPatch) error {
	return s.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		// Serialize checks on different rows before either administrator is locked.
		if p.Actor != "" || p.Disabled != nil && *p.Disabled || p.Role != nil && *p.Role != RoleAdmin {
			if err := lockAdminCount(ctx, tx); err != nil {
				return err
			}
		}
		if err := checkWriter(ctx, tx); err != nil {
			return err
		}
		u := new(User)
		if err := rowLock(tx.NewSelect().Model(u).Where("id = ?", id), "UPDATE").Scan(ctx); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return ErrNotFound
			}
			return err
		}
		if p.Actor != "" {
			var actor User
			if p.Actor == id || shareRow(ctx, tx, &actor, "id=?", p.Actor) != nil || actor.Role != RoleAdmin || !actor.DisabledAt.IsZero() {
				return ErrNotFound
			}
		}
		if err := checkEdited(ctx, id, u); err != nil {
			return err
		}
		wasRole := u.Role
		wasAdmin := u.Role == RoleAdmin && u.DisabledAt.IsZero()
		wasActive := u.DisabledAt.IsZero()
		if p.Role != nil {
			u.Role = *p.Role
		}
		if p.Disabled != nil {
			if *p.Disabled && u.DisabledAt.IsZero() {
				u.DisabledAt = time.Now().UTC()
			} else if !*p.Disabled {
				u.DisabledAt = time.Time{}
			}
		}
		demoted := wasAdmin && (u.Role != RoleAdmin || !u.DisabledAt.IsZero())
		if demoted {
			n, err := tx.NewSelect().Model((*User)(nil)).
				Where("id != ? AND id != ? AND role = ? AND disabled_at IS NULL", id, LocalUserID, RoleAdmin).
				Count(ctx)
			if err != nil {
				return err
			}
			if n == 0 {
				return ErrLastAdmin
			}
		}
		if wasRole != u.Role || wasActive != u.DisabledAt.IsZero() {
			if err := bumpAuthority(ctx, tx, "user", id); err != nil {
				return err
			}
			if wasRole == RoleAdmin && u.Role != RoleAdmin {
				if err := demoteGrants(ctx, tx, id); err != nil {
					return err
				}
			}
		}
		if demoted || (wasActive && !u.DisabledAt.IsZero()) {
			if err := revokeIM(ctx, tx, "owner_id", id); err != nil {
				return err
			}
		}
		u.UpdatedAt = time.Now().UTC()
		if !u.DisabledAt.IsZero() {
			if _, err := tx.NewDelete().Model((*AuthToken)(nil)).Where("user_id=?", id).Exec(ctx); err != nil {
				return err
			}
		}
		u.EditVersion++
		_, err := tx.NewUpdate().Model(u).Column("edit_version", "role", "disabled_at", "updated_at").Where("id = ?", id).Exec(ctx)
		return err
	})
}

// OAuthIdentity is what a login provider reports about the person after a
// completed code exchange. Email must be one the provider verified.
type OAuthIdentity struct {
	Provider  string
	Subject   string
	Email     string
	Name      string
	AvatarURL string
}

// ResolveOAuthLogin finds or creates the account for one completed OAuth login:
// by (provider, subject), else by verified email, else new. A login matching
// bootstrapAdmin is an admin; with none, the first OAuth account is
// (docs/howto/workbench-auth.md). Races settle on the unique indexes (one
// retry) and firstAccountLock.
func (s *UserStore) ResolveOAuthLogin(ctx context.Context, id OAuthIdentity, bootstrapAdmin string) (*User, error) {
	u, err := s.resolveOAuthLogin(ctx, id, bootstrapAdmin)
	if _, dup := UniqueViolation(err); dup {
		u, err = s.resolveOAuthLogin(ctx, id, bootstrapAdmin)
	}
	return u, err
}

func (s *UserStore) resolveOAuthLogin(ctx context.Context, id OAuthIdentity, bootstrapAdmin string) (*User, error) {
	email := NormalizeEmail(id.Email)
	bootstrapAdmin = NormalizeEmail(bootstrapAdmin)
	if email == "" {
		return nil, errors.New("the provider reported no verified email")
	}
	var out *User
	err := s.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		u, err := userForIdentity(ctx, tx, id, email, bootstrapAdmin == "")
		if err != nil {
			return err
		}
		if !u.DisabledAt.IsZero() {
			return ErrDisabled
		}
		// The provider's view of the person refreshes on every login; the email
		// (the merge key) does not.
		u.Name = id.Name
		u.AvatarURL = id.AvatarURL
		u.LastLoginAt = time.Now().UTC()
		if email == bootstrapAdmin && u.Role != RoleAdmin {
			u.Role = RoleAdmin
			u.EditVersion++
			if err := bumpAuthority(ctx, tx, "user", u.ID); err != nil {
				return err
			}
		}
		if _, err := tx.NewUpdate().Model(u).
			Column("name", "avatar_url", "last_login_at", "role", "edit_version", "updated_at").
			Where("id = ?", u.ID).Exec(ctx); err != nil {
			return err
		}
		out = u
		return nil
	})
	return out, err
}

// userForIdentity resolves the account inside the login transaction, creating
// rows as the merge order requires; firstIsAdmin makes the first real account
// the admin.
func userForIdentity(ctx context.Context, tx bun.Tx, id OAuthIdentity, email string, firstIsAdmin bool) (*User, error) {
	idn := new(Identity)
	err := tx.NewSelect().Model(idn).
		Where("provider = ? AND subject = ?", id.Provider, id.Subject).Scan(ctx)
	if err == nil {
		u := new(User)
		if err := lockRow(ctx, tx, u, "id = ?", idn.UserID); err != nil {
			return nil, err
		}
		return u, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}

	u := new(User)
	err = rowLock(tx.NewSelect().Model(u).Where("email = ?", email), "UPDATE").Scan(ctx)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		u = &User{Email: email, Role: RoleMember}
		if firstIsAdmin {
			if err := lockAdminCount(ctx, tx); err != nil {
				return nil, err
			}
			n, cerr := tx.NewSelect().Model((*User)(nil)).Where("id != ?", LocalUserID).Count(ctx)
			if cerr != nil {
				return nil, cerr
			}
			if n == 0 {
				u.Role = RoleAdmin
			}
		}
		if _, err := tx.NewInsert().Model(u).Exec(ctx); err != nil {
			return nil, err
		}
	case err != nil:
		return nil, err
	}
	link := &Identity{UserID: u.ID, Provider: id.Provider, Subject: id.Subject}
	if _, err := tx.NewInsert().Model(link).Exec(ctx); err != nil {
		return nil, err
	}
	return u, nil
}

func lockAdminCount(ctx context.Context, tx bun.Tx) error {
	if tx.Dialect().Name() != dialect.PG {
		return nil
	}
	_, err := tx.ExecContext(ctx, "SELECT pg_advisory_xact_lock(?)", firstAccountLock)
	return err
}

const firstAccountLock int64 = 0x6167656e7473 // "agents"

// AuthTokenStore persists session tokens and PATs, hashed.
type AuthTokenStore struct{ db *bun.DB }

// NewAuthTokenStore returns an AuthTokenStore backed by db.
func NewAuthTokenStore(db *bun.DB) *AuthTokenStore { return &AuthTokenStore{db: db} }

// Mint creates a token and returns its plaintext — the only moment it exists.
// A session gets the sliding TTL; a PAT keeps expiresAt as given (zero = never).
func (s *AuthTokenStore) Mint(ctx context.Context, userID, kind, name string, expiresAt time.Time) (string, *AuthToken, error) {
	secret := newTokenSecret(kind)
	t := &AuthToken{UserID: userID, Kind: kind, TokenHash: hashToken(secret), Name: name, ExpiresAt: expiresAt}
	if kind == TokenKindSession {
		t.ExpiresAt = time.Now().UTC().Truncate(time.Microsecond).Add(sessionTokenTTL)
	}
	err := writeTx(ctx, s.db, func(ctx context.Context, tx bun.Tx) error {
		var u User
		if err := shareRow(ctx, tx, &u, "id=?", userID); err != nil {
			return err
		}
		if !u.DisabledAt.IsZero() {
			return ErrNotFound
		}
		_, err := tx.NewInsert().Model(t).Exec(ctx)
		return err
	})
	if err != nil {
		return "", nil, fmt.Errorf("minting a %s token: %w", kind, err)
	}
	return secret, t, nil
}

func (t *AuthToken) expired(now time.Time) bool {
	return !t.ExpiresAt.IsZero() && !now.Before(t.ExpiresAt) ||
		t.Kind == TokenKindSession && now.Sub(t.CreatedAt) >= sessionTokenMaxAge
}

// Authenticate resolves a presented plaintext to its user and token row, or
// ErrNotFound (expired counts as absent and is deleted in passing). A hit
// slides a session's expiry at most once per tokenSlideEvery.
func (s *AuthTokenStore) Authenticate(ctx context.Context, plaintext string) (*User, *AuthToken, error) {
	// Microseconds is the column precision; the returned token must equal the row.
	now := time.Now().UTC().Truncate(time.Microsecond)
	t := new(AuthToken)
	if err := s.db.NewSelect().Model(t).Where("token_hash = ?", hashToken(plaintext)).Scan(ctx); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil, ErrNotFound
		}
		return nil, nil, err
	}
	if t.expired(now) {
		_, _ = s.db.NewDelete().Model((*AuthToken)(nil)).Where("id = ?", t.ID).Exec(ctx)
		return nil, nil, ErrNotFound
	}
	if t.LastUsedAt.IsZero() || now.Sub(t.LastUsedAt) > tokenSlideEvery {
		t.LastUsedAt = now
		cols := []string{"last_used_at", "updated_at"}
		if t.Kind == TokenKindSession {
			t.ExpiresAt = now.Add(sessionTokenTTL)
			cols = append(cols, "expires_at")
		}
		if _, err := s.db.NewUpdate().Model(t).Column(cols...).Where("id = ?", t.ID).Exec(ctx); err != nil {
			return nil, nil, err
		}
	}
	u := new(User)
	if err := s.db.NewSelect().Model(u).Where("id = ?", t.UserID).Scan(ctx); err != nil {
		return nil, nil, fmt.Errorf("user for token: %w", err)
	}
	if !u.DisabledAt.IsZero() {
		return nil, nil, ErrNotFound
	}
	return u, t, nil
}

// RevokeAllForUser deletes every token — sessions and PATs — of one user:
// the admin's "sign them out everywhere".
func (s *AuthTokenStore) RevokeAllForUser(ctx context.Context, userID string) (int64, error) {
	var n int64
	err := s.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		// As in Patch, order opposing administrators before locking accounts.
		if err := lockAdminCount(ctx, tx); err != nil {
			return err
		}
		if err := checkWriter(ctx, tx); err != nil {
			return err
		}
		if err := lockRow(ctx, tx, new(User), "id = ?", userID); err != nil {
			return err
		}
		res, err := tx.NewDelete().Model((*AuthToken)(nil)).Where("user_id = ?", userID).Exec(ctx)
		if err != nil {
			return fmt.Errorf("revoking tokens of user %s: %w", userID, err)
		}
		n, err = res.RowsAffected()
		return err
	})
	return n, err
}

// ListByUser returns one user's tokens of the given kind, newest first.
func (s *AuthTokenStore) ListByUser(ctx context.Context, userID, kind string) ([]AuthToken, error) {
	var out []AuthToken
	err := s.db.NewSelect().Model(&out).
		Where("user_id = ? AND kind = ?", userID, kind).
		Order("created_at DESC").Scan(ctx)
	return out, err
}

// Revoke deletes one token the user owns; ErrNotFound covers both a wrong id
// and someone else's token, indistinguishably.
func (s *AuthTokenStore) Revoke(ctx context.Context, id, userID string) error {
	return writeTx(ctx, s.db, func(ctx context.Context, tx bun.Tx) error {
		res, err := tx.NewDelete().Model((*AuthToken)(nil)).
			Where("id = ? AND user_id = ?", id, userID).Exec(ctx)
		if err != nil {
			return err
		}
		return requireRows(res)
	})
}

// RevokeByPlaintext deletes the presented token — logout.
func (s *AuthTokenStore) RevokeByPlaintext(ctx context.Context, plaintext string) error {
	res, err := s.db.NewDelete().Model((*AuthToken)(nil)).
		Where("token_hash = ?", hashToken(plaintext)).Exec(ctx)
	if err != nil {
		return err
	}
	return requireRows(res)
}

// DeleteExpired removes every token past its expiry; the maintenance loop's
// half of the lazy cleanup Authenticate does in passing.
func (s *AuthTokenStore) DeleteExpired(ctx context.Context) (int64, error) {
	res, err := s.db.NewDelete().Model((*AuthToken)(nil)).
		Where("expires_at IS NOT NULL AND expires_at < ?", time.Now().UTC()).Exec(ctx)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return n, nil
}
