package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/uptrace/bun"
)

const imPauseKey = "im_pause_proactive"

// SettingStore persists key/value server settings.
type SettingStore struct {
	db *bun.DB
	// isSecret says which keys hold credentials, sealed at rest (SealIf);
	// handed in, since the settings registry imports this package.
	isSecret func(key string) bool
	// OnIMPause runs after the transaction withholding proactive work commits.
	OnIMPause func(context.Context)
}

// NewSettingStore returns a SettingStore backed by db.
func NewSettingStore(db *bun.DB) *SettingStore {
	return &SettingStore{db: db}
}

// SealIf names the keys whose values are sealed at rest.
func (s *SettingStore) SealIf(isSecret func(key string) bool) { s.isSecret = isSecret }

func (s *SettingStore) seal(key, value string) string {
	if s.isSecret != nil && s.isSecret(key) {
		return sealSecret(labelSetting, value)
	}
	return value
}

func (s *SettingStore) open(st *Setting) (err error) {
	st.Value, err = openSecret(labelSetting, st.Value)
	return err
}

// Get returns the setting with the given key, or an ErrNotFound-wrapping
// error when it doesn't exist.
func (s *SettingStore) Get(ctx context.Context, key string) (*Setting, error) {
	st := new(Setting)
	if err := s.db.NewSelect().Model(st).
		Where("key = ?", key).
		Scan(ctx); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			err = ErrNotFound
		}
		return nil, fmt.Errorf("getting setting %s: %w", key, err)
	}
	if err := s.open(st); err != nil {
		return nil, fmt.Errorf("getting setting %s: %w", key, err)
	}
	return st, nil
}

// Set inserts or updates the value for key (upsert on key conflict).
func (s *SettingStore) Set(ctx context.Context, key, value string) error {
	if pausesIM(key, value) {
		return s.SetMany(ctx, map[string]string{key: value})
	}
	return s.upsert(ctx, s.db, key, value)
}

func pausesIM(key, value string) bool {
	if key != imPauseKey {
		return false
	}
	paused, _ := strconv.ParseBool(strings.TrimSpace(value))
	return paused
}

// upsert writes key's value, sealed when the key holds a credential.
func (s *SettingStore) upsert(ctx context.Context, db bun.IDB, key, value string) error {
	st := &Setting{Key: key, Value: s.seal(key, value)}
	if _, err := db.NewInsert().Model(st).
		On("CONFLICT (key) DO UPDATE").
		Set("value = EXCLUDED.value").
		Exec(ctx); err != nil {
		return fmt.Errorf("setting %s: %w", key, err)
	}
	if pausesIM(key, value) {
		return pauseIM(ctx, db)
	}
	return nil
}

// SetMany writes a group of settings in ONE transaction: a non-empty value
// upserts, an empty one deletes the row (back to the default) — invariant 58.
func (s *SettingStore) SetMany(ctx context.Context, kv map[string]string) error {
	err := s.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		for key, value := range kv {
			if value == "" {
				if _, err := tx.NewDelete().Model((*Setting)(nil)).Where("key = ?", key).Exec(ctx); err != nil {
					return fmt.Errorf("clearing %s: %w", key, err)
				}
				continue
			}
			if err := s.upsert(ctx, tx, key, value); err != nil {
				return err
			}
		}
		return nil
	})
	if err == nil && s.OnIMPause != nil && pausesIM(imPauseKey, kv[imPauseKey]) {
		s.OnIMPause(context.WithoutCancel(ctx))
	}
	return err
}

// Modify sets key from its stored value in one transaction: read locked (found
// is false when none), ask value for the new one, upsert. value's error comes
// back as given.
func (s *SettingStore) Modify(ctx context.Context, key string, value func(prev string, found bool) (string, error)) error {
	var pause bool
	err := s.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		var prev string
		st := new(Setting)
		err := lockRow(ctx, tx, st, "key = ?", key)
		found := err == nil
		switch {
		case errors.Is(err, ErrNotFound):
		case err != nil:
			return fmt.Errorf("getting setting %s: %w", key, err)
		default:
			if err := s.open(st); err != nil {
				return fmt.Errorf("getting setting %s: %w", key, err)
			}
			prev = st.Value
		}
		next, err := value(prev, found)
		if err != nil {
			return err
		}
		pause = pausesIM(key, next)
		return s.upsert(ctx, tx, key, next)
	})
	if err == nil && s.OnIMPause != nil && pause {
		s.OnIMPause(context.WithoutCancel(ctx))
	}
	return err
}

// List returns all settings ordered by key, the secret key check excepted.
func (s *SettingStore) List(ctx context.Context) ([]Setting, error) {
	var settings []Setting
	if err := s.db.NewSelect().Model(&settings).
		Where("key != ?", secretKeyCheck).
		OrderExpr("key ASC").
		Scan(ctx); err != nil {
		return nil, fmt.Errorf("listing settings: %w", err)
	}
	for i := range settings {
		if err := s.open(&settings[i]); err != nil {
			return nil, fmt.Errorf("listing settings: %w", err)
		}
	}
	return settings, nil
}

// Delete removes the setting with the given key. Returns an
// ErrNotFound-wrapping error when it doesn't exist.
func (s *SettingStore) Delete(ctx context.Context, key string) error {
	res, err := s.db.NewDelete().Model((*Setting)(nil)).
		Where("key = ?", key).
		Exec(ctx)
	if err == nil {
		err = requireRows(res)
	}
	if err != nil {
		return fmt.Errorf("deleting setting %s: %w", key, err)
	}
	return nil
}
