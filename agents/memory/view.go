package memory

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/zzir/agents-go/agents"
)

type viewArgs struct {
	Path      string `json:"path" jsonschema:"A mounted file or directory, e.g. session/ or session/notes.md. Empty lists mounts"`
	StartLine int    `json:"start_line,omitempty" jsonschema:"First line, 1-based. Negative counts back from the end"`
	EndLine   int    `json:"end_line,omitempty" jsonschema:"Last line, inclusive. Negative counts back from the end"`
	Offset    int    `json:"offset,omitempty" jsonschema:"Character offset into the selected lines"`
	Limit     int    `json:"limit,omitempty" jsonschema:"Characters to read, at most 20000"`
}

type searchArgs struct {
	Path              string `json:"path" jsonschema:"A mounted file or directory to search, e.g. session/"`
	Query             string `json:"query" jsonschema:"Literal text to find in lines"`
	CaseSensitive     bool   `json:"case_sensitive,omitempty" jsonschema:"Match case, default false"`
	MaxFiles          int    `json:"max_files,omitempty" jsonschema:"Files to report, up to 20"`
	MaxMatchesPerFile int    `json:"max_matches_per_file,omitempty" jsonschema:"Matching lines per file, up to 10"`
}

type selection struct {
	store Store
	scope Scope
	mount string
	key   string
	file  bool
	files []Info
}

// selectPath treats a bare name as a file when a legacy file and directory
// share it. The trailing slash always selects the directory.
func (t *tools) selectPath(ctx context.Context, tc *agents.ToolContext, path string) (selection, string, error) {
	mount, key, _ := strings.Cut(path, "/")
	spec, ok := t.spec(mount)
	if !ok {
		return selection{}, fmt.Sprintf("No memory scope %q. %s", mount, t.intro()), nil
	}
	if key != "" {
		if err := ValidKey(strings.TrimSuffix(key, "/")); err != nil {
			return selection{}, err.Error(), nil //nolint:nilerr // a path refusal is a tool answer
		}
	}
	store, scope, err := t.resolve(ctx, tc.RunContext, spec)
	if err != nil {
		return selection{}, "", err
	}
	all, err := store.List(ctx, scope)
	if err != nil {
		return selection{}, "", err
	}
	s := selection{store: store, scope: scope, mount: mount, key: key}
	prefix := strings.TrimSuffix(key, "/") + "/"
	for _, f := range all {
		if f.Key == key {
			s.file, s.files = true, []Info{f}
			return s, "", nil
		}
		if key == "" || strings.HasPrefix(f.Key, prefix) {
			s.files = append(s.files, f)
		}
	}
	if key != "" {
		if len(s.files) == 0 {
			return selection{}, fmt.Sprintf("No memory at %q.", path), nil
		}
		s.key = prefix
	}
	slices.SortFunc(s.files, func(a, b Info) int { return strings.Compare(a.Key, b.Key) })
	return s, "", nil
}

func (t *tools) view(ctx context.Context, tc *agents.ToolContext, a viewArgs) (string, error) {
	if a.Path == "" {
		return t.intro(), nil
	}
	s, msg, err := t.selectPath(ctx, tc, a.Path)
	if err != nil || msg != "" {
		return msg, err
	}
	if !s.file {
		return s.directory(), nil
	}
	text, err := s.store.Read(ctx, s.scope, s.key)
	if errors.Is(err, ErrNotFound) {
		return fmt.Sprintf("No memory at %q.", a.Path), nil
	}
	if err != nil {
		return "", err
	}
	return renderLines(text, a), nil
}

// directory summarizes the first two levels, counting nested bytes once at each level.
func (s selection) directory() string {
	base := s.mount + "/" + s.key
	if len(s.files) == 0 {
		return "No files in " + base
	}
	sizes := map[string]int{}
	for _, f := range s.files {
		rest := strings.TrimPrefix(f.Key, s.key)
		name := base
		for range 2 {
			part, tail, dir := strings.Cut(rest, "/")
			name += part
			if dir {
				name += "/"
			}
			sizes[name] += f.Bytes
			if !dir {
				break
			}
			rest = tail
		}
	}
	paths := make([]string, 0, len(sizes))
	for path := range sizes {
		paths = append(paths, path)
	}
	slices.Sort(paths)
	var b strings.Builder
	for _, path := range paths {
		fmt.Fprintf(&b, "- %s (%d bytes)", path, sizes[path])
		if _, clash := sizes[path+"/"]; clash {
			b.WriteString(" [also a directory, move this file to resolve]")
		}
		b.WriteByte('\n')
	}
	return b.String()
}

func renderLines(text string, a viewArgs) string {
	lines := strings.Split(text, "\n")
	start, end := lineRange(a.StartLine, a.EndLine, len(lines))
	if start > end {
		return fmt.Sprintf("%s has %d lines. The range selects none.", a.Path, len(lines))
	}
	selected := []rune(strings.Join(lines[start-1:end], "\n"))
	offset := min(max(a.Offset, 0), len(selected))
	limit := a.Limit
	if limit <= 0 || limit > MaxReadChars {
		limit = MaxReadChars
	}
	stop := min(offset+limit, len(selected))
	line := start + strings.Count(string(selected[:offset]), "\n")
	var b strings.Builder
	if start != 1 || end != len(lines) {
		fmt.Fprintf(&b, "Lines %d-%d of %d:\n", start, end, len(lines))
	}
	// Offsets count file characters. Bound added line numbers on newline-heavy files.
	fmt.Fprintf(&b, "%d: ", line)
	used := 0
	for i, r := range selected[offset:stop] {
		if used >= MaxReadChars {
			stop = offset + i
			break
		}
		b.WriteRune(r)
		used++
		if r == '\n' {
			line++
			n, _ := fmt.Fprintf(&b, "%d: ", line)
			used += n
		}
	}
	if stop < len(selected) {
		fmt.Fprintf(&b, "\n(%d more characters after offset %d. Pass offset=%d to continue)", len(selected)-stop, stop, stop)
	}
	return b.String()
}

// lineRange resolves a 1-based inclusive range. A negative counts from the end.
func lineRange(startLine, endLine, n int) (start, end int) {
	resolve := func(v, edge int) int {
		switch {
		case v == 0:
			return edge
		case v < 0:
			return n + v + 1
		}
		return v
	}
	start = max(resolve(startLine, 1), 1)
	end = min(resolve(endLine, n), n)
	return start, end
}

func (t *tools) search(ctx context.Context, tc *agents.ToolContext, a searchArgs) (string, error) {
	if a.Query == "" {
		return "Pass the text to search for.", nil
	}
	if utf8.RuneCountInString(a.Query) > MaxQueryChars {
		return fmt.Sprintf("The query is longer than %d characters. Search for a shorter piece of it.", MaxQueryChars), nil
	}
	s, msg, err := t.selectPath(ctx, tc, a.Path)
	if err != nil || msg != "" {
		return msg, err
	}
	maxFiles := a.MaxFiles
	if maxFiles <= 0 || maxFiles > MaxSearchFiles {
		maxFiles = MaxSearchFiles
	}
	maxMatches := a.MaxMatchesPerFile
	if maxMatches <= 0 || maxMatches > MaxSearchMatches {
		maxMatches = MaxSearchMatches
	}
	fold := func(v string) string {
		if a.CaseSensitive {
			return v
		}
		return strings.ToLower(v)
	}
	needle := fold(a.Query)
	var b strings.Builder
	files := 0
	for _, in := range s.files {
		text, err := s.store.Read(ctx, s.scope, in.Key)
		if errors.Is(err, ErrNotFound) {
			continue
		}
		if err != nil {
			return "", err
		}
		var matches []string
		for i, line := range strings.Split(text, "\n") {
			if strings.Contains(fold(line), needle) {
				matches = append(matches, fmt.Sprintf("  %d: %s", i+1, clipRunes(line, MaxMatchChars)))
				if len(matches) == maxMatches {
					break
				}
			}
		}
		if len(matches) == 0 {
			continue
		}
		if files == maxFiles {
			b.WriteString("More files match. Narrow the query or path.\n")
			break
		}
		files++
		fmt.Fprintf(&b, "%s/%s:\n%s\n", s.mount, in.Key, strings.Join(matches, "\n"))
	}
	if files == 0 {
		return fmt.Sprintf("Nothing in %s contains %q.", a.Path, a.Query), nil
	}
	return b.String(), nil
}
