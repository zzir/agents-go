// Package memory mounts host-scoped notes as files the model can read and
// maintain across turns, compaction and resets (spec §2.5i).
package memory

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/zzir/agents-go/agents"
)

// Scope names one memory namespace: Kind says what it belongs to, ID which one.
type Scope struct {
	Kind string
	ID   string
}

// Info describes one memory without its content.
type Info struct {
	Key       string
	Bytes     int
	UpdatedAt time.Time
	// Version changes on every mutation, even a delete followed by a recreate.
	Version string
}

// ErrNotFound reports a key with no memory behind it.
var ErrNotFound = errors.New("memory: not found")

// Store keeps files by scope and relative path. Apply atomically checks and
// commits a Change. Write and Append are unconditional and create missing files.
type Store interface {
	List(ctx context.Context, scope Scope) ([]Info, error)
	Read(ctx context.Context, scope Scope, key string) (string, error)
	Write(ctx context.Context, scope Scope, key, text string) error
	Append(ctx context.Context, scope Scope, key, text string) error
	Apply(ctx context.Context, scope Scope, c Change) error
}

// Documented defaults (spec §4).
const (
	DefaultMaxBytes  = 1_000_000
	DefaultMaxKeys   = 100
	MaxKeyChars      = 200
	MaxQueryChars    = 1000
	MaxSearchFiles   = 20
	MaxSearchMatches = 10
	MaxReadChars     = 20_000
	MaxMatchChars    = 500
)

// ScopeSpec is one scope the tools expose, under the name the model passes.
type ScopeSpec struct {
	// Scope is the concrete scope, when the host knows it at build time; a
	// Resolver may fill it per call instead.
	Scope Scope
	// Name is the first path component in a model call.
	Name string
	// Writable admits mutations. Every mounted scope can be read.
	Writable bool
	// Approve pauses a write for approval (spec §2.7).
	Approve bool
	// MaxBytes caps one key's content; 0 means DefaultMaxBytes. MaxKeys caps
	// the keys a scope holds; 0 means DefaultMaxKeys.
	MaxBytes int
	MaxKeys  int
	// MaxIndexBytes optionally lowers MaxBytes for the root MEMORY.md.
	MaxIndexBytes int
	// Describe says what the scope is for, one line in the tool descriptions.
	Describe string
}

// Resolver opens the store and concrete scope a call works on. An error
// reaches the model as the tool's failure.
type Resolver func(ctx context.Context, rc *agents.RunContext, spec ScopeSpec) (Store, Scope, error)

// Static resolves every spec to store and its declared Scope.
func Static(store Store) Resolver {
	return func(_ context.Context, _ *agents.RunContext, spec ScopeSpec) (Store, Scope, error) {
		return store, spec.Scope, nil
	}
}

// ValidKey checks a memory key: path-like, no empty segments, no . or ..,
// printable, at most MaxKeyChars characters.
func ValidKey(key string) error {
	if key == "" {
		return errors.New("a memory key is required")
	}
	if len([]rune(key)) > MaxKeyChars {
		return fmt.Errorf("the key %q is longer than %d characters", key, MaxKeyChars)
	}
	for _, r := range key {
		if unicode.IsControl(r) {
			return fmt.Errorf("the key %q contains a control character", key)
		}
	}
	if strings.HasPrefix(key, "/") {
		return fmt.Errorf("the key %q must be relative", key)
	}
	for _, seg := range strings.Split(key, "/") {
		switch strings.TrimSpace(seg) {
		case "", ".", "..":
			return fmt.Errorf("the key %q has an empty, . or .. segment", key)
		}
	}
	return nil
}

// Snapshot renders a scope's memories as one text of at most maxChars bytes
// (0 for no bound): every memory in full while they fit, then the rest as a
// list of keys and sizes, itself cut to what fits. Empty when the scope holds
// nothing.
func Snapshot(ctx context.Context, store Store, scope Scope, maxChars int) (string, error) {
	infos, err := store.List(ctx, scope)
	if err != nil {
		return "", err
	}
	if len(infos) == 0 {
		return "", nil
	}
	sort.Slice(infos, func(i, j int) bool { return infos[i].Key < infos[j].Key })
	fits := func(b *strings.Builder, more string) bool { return maxChars <= 0 || b.Len()+len(more) <= maxChars }
	var b strings.Builder
	var rest []Info
	for i, in := range infos {
		text, err := store.Read(ctx, scope, in.Key)
		if err != nil {
			return "", err
		}
		section := fmt.Sprintf("## %s\n%s\n\n", in.Key, text)
		if !fits(&b, section) {
			rest = infos[i:]
			break
		}
		b.WriteString(section)
	}
	if len(rest) > 0 {
		b.WriteString("## Not shown (read with memory_view)\n")
		for i, in := range rest {
			line := fmt.Sprintf("- %s (%d bytes)\n", in.Key, in.Bytes)
			tail := fmt.Sprintf("- and %d more\n", len(rest)-i)
			// The last line needs no room left for a tail after it.
			need := line
			if i < len(rest)-1 {
				need += tail
			}
			if !fits(&b, need) {
				b.WriteString(tail)
				break
			}
			b.WriteString(line)
		}
	}
	return capBytes(strings.TrimRight(b.String(), "\n"), maxChars), nil
}

// clipRunes cuts a line to n runes, marking the cut.
func clipRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + fmt.Sprintf("… (%d more characters; memory_view shows the rest)", len(r)-n)
}

// capBytes cuts s to at most n bytes on a rune boundary; n <= 0 leaves it.
func capBytes(s string, n int) string {
	if n <= 0 || len(s) <= n {
		return s
	}
	cut := n
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
}
