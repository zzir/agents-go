package memory

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/zzir/agents-go/agents"
)

type writeArgs struct {
	Path string `json:"path" jsonschema:"A file under a mount, e.g. session/findings/auth.md"`
	Text string `json:"text" jsonschema:"The text to store"`
}

type editArgs struct {
	Path string `json:"path" jsonschema:"The file path, including the mount"`
	Old  string `json:"old_text" jsonschema:"Exact nonempty text that occurs once"`
	New  string `json:"new_text" jsonschema:"Replacement text, empty to remove the match"`
}

type moveArgs struct {
	Path string `json:"path" jsonschema:"The file to move, including its mount"`
	To   string `json:"to" jsonschema:"A new file path under the same mount"`
}

type deleteArgs struct {
	Path string `json:"path" jsonschema:"A file or directory under a mount. A trailing slash selects only a directory"`
}

type tools struct {
	scopes  []ScopeSpec
	resolve Resolver
}

// Tools mounts each scope at Name/ and builds two read-only tools and five
// mutation tools. Every mutation goes through the selected store's Apply.
func Tools(scopes []ScopeSpec, resolve Resolver) []*agents.Tool {
	if len(scopes) == 0 {
		panic("memory.Tools: at least one scope is required")
	}
	t := &tools{scopes: scopes, resolve: resolve}
	intro := t.intro()
	view := agents.NewToolNonStrict("memory_view",
		"List a directory two levels deep with sizes or read numbered lines of a file. An empty path lists mounts. "+intro, t.view)
	search := agents.NewToolNonStrict("memory_search",
		"Find literal text in a file or under a directory. "+intro, t.search)
	view.ReadOnly, search.ReadOnly = true, true
	write := agents.NewTool("memory_write", "Create or replace one file. "+intro,
		func(ctx context.Context, tc *agents.ToolContext, a writeArgs) (string, error) {
			return t.apply(ctx, tc, Change{Op: "write", Key: a.Path, Text: a.Text})
		})
	appendTool := agents.NewTool("memory_append", "Append to a file, creating it if missing. "+intro,
		func(ctx context.Context, tc *agents.ToolContext, a writeArgs) (string, error) {
			return t.apply(ctx, tc, Change{Op: "append", Key: a.Path, Text: a.Text})
		})
	edit := agents.NewTool("memory_edit", "Replace one unique, exact occurrence of text in a file. "+intro,
		func(ctx context.Context, tc *agents.ToolContext, a editArgs) (string, error) {
			return t.apply(ctx, tc, Change{Op: "edit", Key: a.Path, Old: a.Old, Text: a.New})
		})
	move := agents.NewTool("memory_move", "Rename one file within a mount. Destination must be vacant. "+intro,
		func(ctx context.Context, tc *agents.ToolContext, a moveArgs) (string, error) {
			return t.apply(ctx, tc, Change{Op: "move", Key: a.Path, To: a.To})
		})
	remove := agents.NewTool("memory_delete", "Delete a file or every file under a directory. Cannot delete a mount. "+intro,
		func(ctx context.Context, tc *agents.ToolContext, a deleteArgs) (string, error) {
			return t.apply(ctx, tc, Change{Op: "delete", Key: a.Path})
		})
	all := []*agents.Tool{view, search, write, appendTool, edit, move, remove}
	for _, tool := range all[2:] {
		tool.NeedsApproval = true
		tool.NeedsApprovalFunc = func(_ context.Context, _ *agents.RunContext, argsJSON, _ string) (bool, error) {
			mount, _, err := ParseChange(tool.Name, argsJSON)
			if err != nil {
				return false, nil //nolint:nilerr // invalid calls cannot write or need approval
			}
			spec, ok := t.spec(mount)
			return ok && spec.Writable && spec.Approve, nil
		}
	}
	return all
}

func (t *tools) intro() string {
	var b strings.Builder
	b.WriteString("Mounts:")
	seen := make(map[string]bool)
	for _, s := range t.scopes {
		if ValidKey(s.Name) != nil || strings.Contains(s.Name, "/") || seen[s.Name] {
			panic(fmt.Sprintf("memory.Tools: invalid or duplicate mount %q", s.Name))
		}
		seen[s.Name] = true
		fmt.Fprintf(&b, " %s/ %s", s.Name, s.Describe)
		switch {
		case !s.Writable:
			b.WriteString(" Read-only.")
		case s.Approve:
			b.WriteString(" Changes need approval.")
		}
	}
	return b.String()
}

func (t *tools) spec(name string) (ScopeSpec, bool) {
	for _, s := range t.scopes {
		if s.Name == name {
			return s, true
		}
	}
	return ScopeSpec{}, false
}

// ParseChange decodes a mutation tool's model arguments for host review. It
// returns the mount name and a relative change without limits or preconditions.
func ParseChange(toolName, argsJSON string) (string, Change, error) {
	var a struct {
		Path *string `json:"path"`
		Text *string `json:"text"`
		Old  *string `json:"old_text"`
		New  *string `json:"new_text"`
		To   *string `json:"to"`
	}
	if err := json.Unmarshal([]byte(argsJSON), &a); err != nil || a.Path == nil {
		return "", Change{}, fmt.Errorf("%w: a mounted path is required", ErrInvalid)
	}
	c := Change{Op: strings.TrimPrefix(toolName, "memory_"), Key: *a.Path}
	switch {
	case (toolName == "memory_write" || toolName == "memory_append") && a.Text != nil:
		c.Text = *a.Text
	case toolName == "memory_edit" && a.Old != nil && a.New != nil:
		c.Old, c.Text = *a.Old, *a.New
	case toolName == "memory_move" && a.To != nil:
		c.To = *a.To
	case toolName == "memory_delete":
	default:
		return "", Change{}, fmt.Errorf("%w: invalid arguments for %q", ErrInvalid, toolName)
	}
	return splitChange(c)
}

func splitChange(c Change) (string, Change, error) {
	mount, key, _ := strings.Cut(c.Key, "/")
	if err := ValidKey(mount); err != nil || key == "" {
		return "", Change{}, fmt.Errorf("%w: give a path under a mount", ErrInvalid)
	}
	c.Key = key
	if c.Op == "move" {
		to, dest, _ := strings.Cut(c.To, "/")
		if to != mount {
			return "", Change{}, fmt.Errorf("%w: cannot move across mounts", ErrInvalid)
		}
		c.To = dest
	}
	if err := c.validate(); err != nil {
		return "", Change{}, err
	}
	return mount, c, nil
}

func (t *tools) apply(ctx context.Context, tc *agents.ToolContext, raw Change) (string, error) {
	mount, c, err := splitChange(raw)
	if err != nil {
		return err.Error(), nil //nolint:nilerr // a path refusal is a tool answer
	}
	spec, ok := t.spec(mount)
	if !ok {
		return fmt.Sprintf("No memory scope %q. %s", mount, t.intro()), nil
	}
	if !spec.Writable {
		return fmt.Sprintf("%s/ is read-only for you. %s", mount, spec.Describe), nil
	}
	store, scope, err := t.resolve(ctx, tc.RunContext, spec)
	if err != nil {
		return "", err
	}
	c.MaxBytes, c.MaxKeys, c.MaxIndexBytes = spec.MaxBytes, spec.MaxKeys, spec.MaxIndexBytes
	if err := store.Apply(ctx, scope, c); err != nil {
		if errors.Is(err, ErrInvalid) || errors.Is(err, ErrConflict) || errors.Is(err, ErrNotFound) || errors.Is(err, ErrTooLarge) || errors.Is(err, ErrLimit) {
			return err.Error(), nil
		}
		return "", err
	}
	switch c.Op {
	case "write":
		return "Wrote " + raw.Key, nil
	case "append":
		return "Appended to " + raw.Key, nil
	case "edit":
		return "Edited " + raw.Key, nil
	case "move":
		return "Moved " + raw.Key + " to " + raw.To, nil
	default:
		return "Deleted " + raw.Key, nil
	}
}
