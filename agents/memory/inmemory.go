package memory

import (
	"context"
	"sort"
	"strconv"
	"sync"
	"time"
)

// InMemoryStore is a goroutine-safe Store for tests and short-lived programs.
type InMemoryStore struct {
	mu   sync.Mutex
	data map[Scope]map[string]entry
	next uint64
}

type entry struct {
	text    string
	updated time.Time
	version string
}

// NewInMemoryStore returns an empty store.
func NewInMemoryStore() *InMemoryStore {
	return &InMemoryStore{data: make(map[Scope]map[string]entry)}
}

// List implements Store.
func (s *InMemoryStore) List(_ context.Context, scope Scope) ([]Info, error) {
	s.mu.Lock()
	out := s.listLocked(scope)
	s.mu.Unlock()
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	return out, nil
}

func (s *InMemoryStore) listLocked(scope Scope) []Info {
	out := make([]Info, 0, len(s.data[scope]))
	for key, e := range s.data[scope] {
		out = append(out, Info{Key: key, Bytes: len(e.text), UpdatedAt: e.updated, Version: e.version})
	}
	return out
}

// Read implements Store.
func (s *InMemoryStore) Read(_ context.Context, scope Scope, key string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.data[scope][key]
	if !ok {
		return "", ErrNotFound
	}
	return e.text, nil
}

// Write implements Store.
func (s *InMemoryStore) Write(ctx context.Context, scope Scope, key, text string) error {
	return s.Apply(ctx, scope, Change{Op: "write", Key: key, Text: text})
}

// Append implements Store.
func (s *InMemoryStore) Append(ctx context.Context, scope Scope, key, text string) error {
	return s.Apply(ctx, scope, Change{Op: "append", Key: key, Text: text})
}

// Apply implements Store.
func (s *InMemoryStore) Apply(ctx context.Context, scope Scope, c Change) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	m, err := Plan(c, s.listLocked(scope), s.data[scope][c.Key].text)
	if err != nil {
		return err
	}
	for _, key := range m.Delete {
		delete(s.data[scope], key)
	}
	if m.Key != "" {
		if s.data == nil {
			s.data = make(map[Scope]map[string]entry)
		}
		if s.data[scope] == nil {
			s.data[scope] = make(map[string]entry)
		}
		s.next++
		s.data[scope][m.Key] = entry{text: m.Text, updated: time.Now().UTC(), version: strconv.FormatUint(s.next, 10)}
	}
	return nil
}
