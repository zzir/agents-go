// Package memorytest checks memory.Store implementations against spec §2.5i.
package memorytest

import (
	"errors"
	"testing"

	"github.com/zzir/agents-go/agents/memory"
)

// Run exercises a fresh empty, writable scope per check.
func Run(t *testing.T, open func(t *testing.T) (memory.Store, memory.Scope)) {
	t.Helper()
	for _, check := range []struct {
		name string
		run  func(*testing.T, fixture)
	}{
		{"Edit", edit},
		{"Directories", directories},
		{"Limits", limits},
		{"Conditions", conditions},
		{"DeleteSet", deleteSet},
		{"ConcurrentUpdates", concurrentUpdates},
	} {
		t.Run(check.name, func(t *testing.T) {
			s, sc := open(t)
			check.run(t, fixture{s, sc})
		})
	}
}

type fixture struct {
	s  memory.Store
	sc memory.Scope
}

func (f fixture) apply(t *testing.T, c memory.Change, want error) {
	t.Helper()
	if err := f.s.Apply(t.Context(), f.sc, c); !errors.Is(err, want) {
		t.Fatalf("%+v: got %v, want %v", c, err, want)
	}
}

func (f fixture) write(t *testing.T, key, text string) {
	t.Helper()
	if err := f.s.Write(t.Context(), f.sc, key, text); err != nil {
		t.Fatal(err)
	}
}

func (f fixture) check(t *testing.T, key, want string) {
	t.Helper()
	if v, err := f.s.Read(t.Context(), f.sc, key); err != nil || v != want {
		t.Fatalf("read %q: got %q, %v, want %q", key, v, err, want)
	}
}

func (f fixture) absent(t *testing.T, key string) {
	t.Helper()
	if _, err := f.s.Read(t.Context(), f.sc, key); !errors.Is(err, memory.ErrNotFound) {
		t.Fatalf("read %q: %v, want ErrNotFound", key, err)
	}
}

func (f fixture) pin(t *testing.T, c memory.Change) memory.Change {
	t.Helper()
	files, err := f.s.List(t.Context(), f.sc)
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range files {
		if file.Version == "" {
			t.Fatalf("missing version for %q", file.Key)
		}
	}
	c.Expected = memory.TargetVersions(c, files)
	return c
}

func edit(t *testing.T, f fixture) {
	t.Helper()
	f.write(t, "plan", "aaa 中文")
	c := memory.Change{Op: "edit", Key: "plan", Text: "go"}
	f.apply(t, c, memory.ErrInvalid)
	c.Old = "aa"
	f.apply(t, c, memory.ErrConflict)
	c.Old = "missing"
	f.apply(t, c, memory.ErrConflict)
	f.check(t, "plan", "aaa 中文")
	c.Old = "中文"
	f.apply(t, c, nil)
	f.check(t, "plan", "aaa go")
	c.Old, c.Text = "aaa ", ""
	f.apply(t, c, nil)
	f.check(t, "plan", "go")
}

func directories(t *testing.T, f fixture) {
	t.Helper()
	f.write(t, "a/b", "one")
	f.write(t, "ab", "two")
	f.apply(t, memory.Change{Op: "write", Key: "a"}, memory.ErrConflict)
	f.apply(t, memory.Change{Op: "append", Key: "a/b/c"}, memory.ErrConflict)
	f.apply(t, memory.Change{Op: "move", Key: "ab", To: "a"}, memory.ErrConflict)
	f.apply(t, memory.Change{Op: "move", Key: "ab", To: "a/b"}, memory.ErrConflict)
	f.check(t, "a/b", "one")
	f.check(t, "ab", "two")
	f.apply(t, memory.Change{Op: "move", Key: "ab", To: "a/c/d"}, nil)
	f.absent(t, "ab")
	f.check(t, "a/c/d", "two")
	for _, key := range []string{"", "/", "a//", "../b", "a/./c"} {
		f.apply(t, memory.Change{Op: "delete", Key: key}, memory.ErrInvalid)
	}
	f.apply(t, memory.Change{Op: "delete", Key: "a"}, nil)
	f.absent(t, "a/b")
	f.absent(t, "a/c/d")
	f.write(t, "a", "no empty directory remains")
	f.apply(t, memory.Change{Op: "delete", Key: "a/"}, memory.ErrNotFound)
}

func limits(t *testing.T, f fixture) {
	t.Helper()
	f.write(t, "a", "字")
	f.apply(t, memory.Change{Op: "append", Key: "a", Text: "!", MaxBytes: 3}, memory.ErrTooLarge)
	f.apply(t, memory.Change{Op: "write", Key: "b", MaxKeys: 1}, memory.ErrLimit)
	move := memory.Change{Op: "move", Key: "a", To: "MEMORY.md", MaxKeys: 1, MaxIndexBytes: 2}
	f.apply(t, move, memory.ErrTooLarge)
	f.check(t, "a", "字")
	move.To = "docs/MEMORY.md"
	f.apply(t, move, nil)
	f.check(t, move.To, "字")
}

func conditions(t *testing.T, f fixture) {
	t.Helper()
	c := f.pin(t, memory.Change{Op: "write", Key: "a", Text: "one"})
	if c.Expected == nil || len(c.Expected) != 0 {
		t.Fatalf("absent file: %#v", c.Expected)
	}
	f.apply(t, c, nil)
	f.apply(t, c, memory.ErrConflict)
	move := f.pin(t, memory.Change{Op: "move", Key: "a", To: "b"})
	f.write(t, "b", "raced")
	f.apply(t, move, memory.ErrConflict)
	f.apply(t, memory.Change{Op: "delete", Key: "b"}, nil)
	f.apply(t, memory.Change{Op: "delete", Key: "a"}, nil)
	f.write(t, "a", "one")
	f.apply(t, move, memory.ErrConflict)
	f.check(t, "a", "one")
}

func deleteSet(t *testing.T, f fixture) {
	t.Helper()
	f.write(t, "a/b", "one")
	f.write(t, "ab/keep", "sibling")
	del := f.pin(t, memory.Change{Op: "delete", Key: "a/"})
	f.write(t, "a/c/d", "two")
	f.apply(t, del, memory.ErrConflict)
	del = f.pin(t, del)
	f.write(t, "a/b", "changed")
	f.apply(t, del, memory.ErrConflict)
	f.check(t, "a/b", "changed")
	f.check(t, "a/c/d", "two")
	del = f.pin(t, del)
	f.write(t, "ab/keep", "updated")
	f.apply(t, del, nil)
	f.check(t, "ab/keep", "updated")
	f.absent(t, "a/b")
	f.absent(t, "a/c/d")
}

func concurrentUpdates(t *testing.T, f fixture) {
	t.Helper()
	ctx := t.Context()
	f.write(t, "notes", "a b")
	results := make(chan error, 2)
	for _, old := range []string{"a", "b"} {
		go func() {
			results <- f.s.Apply(ctx, f.sc, memory.Change{Op: "edit", Key: "notes", Old: old, Text: "!"})
		}()
	}
	if a, b := <-results, <-results; a != nil || b != nil {
		t.Fatalf("independent edits: %v, %v", a, b)
	}
	f.check(t, "notes", "! !")
	c := f.pin(t, memory.Change{Op: "append", Key: "log", Text: "x"})
	for range 2 {
		go func() { results <- f.s.Apply(ctx, f.sc, c) }()
	}
	a, b := <-results, <-results
	if a == nil {
		a, b = b, a
	}
	if b != nil || !errors.Is(a, memory.ErrConflict) {
		t.Fatalf("concurrent creates: %v, %v, want one conflict", a, b)
	}
	f.check(t, "log", "x")
	for range 2 {
		go func() { results <- f.s.Append(ctx, f.sc, "log", "x") }()
	}
	if a, b := <-results, <-results; a != nil || b != nil {
		t.Fatalf("concurrent append: %v, %v", a, b)
	}
	f.check(t, "log", "xxx")
}
