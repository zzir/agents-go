package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/uptrace/bun"
	"github.com/uptrace/bun/dialect"
)

const storageKey = "_attachment_storage"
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
	if pausesIM(key, value) || strings.HasPrefix(key, "s3_") {
		return s.SetMany(ctx, map[string]string{key: value})
	}
	return s.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error { return s.upsert(ctx, tx, key, value) })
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
	if err := lockSetting(ctx, db, key); err != nil {
		return err
	}
	res, err := db.NewUpdate().Model((*Setting)(nil)).Set("value = ?", st.Value).Set("edit_version=edit_version+1").Where("key=?", key).Exec(ctx)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		if _, err := db.NewInsert().Model(st).Exec(ctx); err != nil {
			return err
		}
	}
	if pausesIM(key, value) {
		return pauseIM(ctx, db)
	}
	return nil
}

func lockSetting(ctx context.Context, db bun.IDB, key string) error {
	if db.Dialect().Name() == dialect.PG {
		_, err := db.ExecContext(ctx, "SELECT pg_advisory_xact_lock(7712,hashtext(?))", key)
		return err
	}
	return nil
}

// StorageState reads the persistent attachment group version.
func (s *SettingStore) StorageState(ctx context.Context) (*Setting, error) {
	return s.Get(ctx, storageKey)
}

// PrivateSettingKey excludes internal bookkeeping rows from REST.
func PrivateSettingKey(key string) bool { return key == secretKeyCheck || key == storageKey }

// StorageSnapshot reads all members and the group token in one statement.
func (s *SettingStore) StorageSnapshot(ctx context.Context) (*Setting, map[string]string, error) {
	var rows []Setting
	if err := s.db.NewSelect().Model(&rows).Where("key = ? OR key LIKE ?", storageKey, "s3%").Scan(ctx); err != nil {
		return nil, nil, err
	}
	kv := map[string]string{}
	var root *Setting
	for i := range rows {
		row := &rows[i]
		if row.Key == storageKey {
			root = row
			continue
		}
		if err := s.open(row); err != nil {
			return nil, nil, err
		}
		kv[row.Key] = row.Value
	}
	if root == nil {
		return nil, nil, ErrNotFound
	}
	return root, kv, nil
}

func advanceStorage(ctx context.Context, tx bun.Tx) error {
	var root Setting
	if err := lockRow(ctx, tx, &root, "key=?", storageKey); err != nil {
		return err
	}
	if err := checkReview(ctx, root.Instance, root.EditVersion, ""); err != nil {
		return err
	}
	_, err := tx.NewUpdate().Model((*Setting)(nil)).Set("edit_version=edit_version+1").Where("key=?", storageKey).Exec(ctx)
	return err
}

// SetMany writes a group of settings in ONE transaction: a non-empty value
// upserts, an empty one deletes the row (back to the default) — invariant 58.
func (s *SettingStore) SetMany(ctx context.Context, kv map[string]string) error {
	err := s.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		for key := range kv {
			if strings.HasPrefix(key, "s3_") {
				if err := advanceStorage(ctx, tx); err != nil {
					return err
				}
				break
			}
		}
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
	_, err := s.Save(ctx, key, value)
	return err
}

// Save returns the exact snapshot written in this transaction.
func (s *SettingStore) Save(ctx context.Context, key string, value func(string, bool) (string, error)) (*Setting, error) {
	var saved Setting
	var pause bool
	err := s.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		if err := lockSetting(ctx, tx, key); err != nil {
			return err
		}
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
			if err := checkReview(ctx, st.Instance, st.EditVersion, ""); err != nil {
				return err
			}
			prev = st.Value
		}
		next, err := value(prev, found)
		if err != nil {
			return err
		}
		pause = pausesIM(key, next)
		if err := s.upsert(ctx, tx, key, next); err != nil {
			return err
		}
		if err := tx.NewSelect().Model(&saved).Where("key=?", key).Scan(ctx); err != nil {
			return err
		}
		return s.open(&saved)
	})
	if err == nil && s.OnIMPause != nil && pause {
		s.OnIMPause(context.WithoutCancel(ctx))
	}
	return &saved, err
}

// List returns all settings ordered by key, the secret key check excepted.
func (s *SettingStore) List(ctx context.Context) ([]Setting, error) {
	var settings []Setting
	if err := s.db.NewSelect().Model(&settings).
		Where("key NOT IN (?,?)", secretKeyCheck, storageKey).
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
	return s.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		if strings.HasPrefix(key, "s3_") {
			if err := advanceStorage(ctx, tx); err != nil {
				return err
			}
		}
		if err := lockSetting(ctx, tx, key); err != nil {
			return err
		}
		var st Setting
		if err := lockRow(ctx, tx, &st, "key=?", key); err != nil {
			return err
		}
		if err := checkReview(ctx, st.Instance, st.EditVersion, ""); err != nil {
			return err
		}
		res, err := tx.NewDelete().Model((*Setting)(nil)).Where("key = ?", key).Exec(ctx)
		if err != nil {
			return err
		}
		return requireRows(res)
	})
}
