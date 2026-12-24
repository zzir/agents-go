package compaction

import (
	"context"
	"fmt"
	"strings"

	"github.com/zzir/agents-go/agents"
	"github.com/zzir/agents-go/agents/session"
)

// Strategy shrinks an index and reports whether it changed anything. It never
// deletes: it marks groups excluded, optionally leaving a replacement (spec §2.5f).
type Strategy interface {
	Compact(ctx context.Context, idx *Index) (bool, error)
}

// PipelineStrategy runs strategies in order, stopping at the first one that
// brings the index under budget; order cheap and lossless first, lossy last.
type PipelineStrategy struct {
	Strategies []Strategy
}

// Compact implements Strategy.
func (p *PipelineStrategy) Compact(ctx context.Context, idx *Index) (bool, error) {
	changed := false
	for _, s := range p.Strategies {
		if s == nil {
			continue
		}
		did, err := s.Compact(ctx, idx)
		if err != nil {
			return changed, err
		}
		changed = changed || did
	}
	return changed, nil
}

// ToolResultStrategy folds old tool-call groups into a compact summary of what
// was called, without a model call; user messages and assistant prose are untouched.
type ToolResultStrategy struct {
	// Trigger decides when to start; nil never runs.
	Trigger Trigger
	// Target decides when to stop; nil means once Trigger stops firing.
	Target Trigger
	// MinimumPreservedGroups keeps this many groups at the end untouched.
	// Defaults to 2.
	MinimumPreservedGroups int
}

// Compact implements Strategy.
func (s *ToolResultStrategy) Compact(_ context.Context, idx *Index) (bool, error) {
	if !fires(s.Trigger, idx) {
		return false, nil
	}
	preserve := s.MinimumPreservedGroups
	if preserve <= 0 {
		preserve = 2
	}

	changed := false
	limit := len(idx.Groups) - preserve
	for i, g := range idx.Groups {
		if i >= limit {
			break
		}
		if g.Excluded || g.Kind != GroupToolCall {
			continue
		}
		if reachedTarget(s.Target, s.Trigger, idx) {
			break
		}
		// Chat may stream assistant prose before or after the calls.
		var replacement []session.Entry
		for _, e := range g.Entries {
			if kind, _, _, thought := classify(e); kind == GroupAssistantText && !thought {
				replacement = append(replacement, e)
			}
		}
		if summary := formatToolCalls(g); summary != "" {
			e, err := foldedEntry(summary)
			if err != nil {
				return changed, err
			}
			replacement = append(replacement, e)
		}
		g.Excluded = true
		g.ExcludeReason = "tool_result"
		g.Replacement = replacement
		changed = true
	}
	return changed, nil
}

// formatToolCalls renders a tool-call group as one line per tool with its
// results beneath, keeping the tool names and dropping the payloads.
func formatToolCalls(g *Group) string {
	byTool := map[string][]string{}
	var order []string
	for _, e := range g.Entries {
		p := session.ProbeItem(e.Item)
		switch p.Type {
		case "function_call":
			if _, seen := byTool[p.Name]; !seen {
				byTool[p.Name] = nil
				order = append(order, p.Name)
			}
		case "function_call_output":
			// An output goes to its call's tool by call id, else to the last tool seen.
			name := toolNameForCall(g, p.CallID)
			if name == "" && len(order) > 0 {
				name = order[len(order)-1]
			}
			if name == "" {
				continue
			}
			if _, seen := byTool[name]; !seen {
				order = append(order, name)
			}
			byTool[name] = append(byTool[name], summarizeOutput(p.Output))
		}
	}
	if len(order) == 0 {
		return ""
	}

	var b strings.Builder
	b.WriteString("[Tool calls, results elided]\n")
	for _, name := range order {
		fmt.Fprintf(&b, "%s:\n", name)
		results := dedupe(byTool[name])
		if len(results) == 0 {
			b.WriteString("  - (no output recorded)\n")
			continue
		}
		for _, r := range results {
			fmt.Fprintf(&b, "  - %s\n", r)
		}
	}
	return strings.TrimRight(b.String(), "\n")
}

func toolNameForCall(g *Group, callID string) string {
	for _, e := range g.Entries {
		p := session.ProbeItem(e.Item)
		if p.Type == "function_call" && p.CallID == callID {
			return p.Name
		}
	}
	return ""
}

// summarizeOutput reduces a tool result to a single short line.
func summarizeOutput(raw []byte) string {
	const maxChars = 120
	s := strings.TrimSpace(string(raw))
	s = strings.Trim(s, `"`)
	s = strings.ReplaceAll(s, "\n", " ")
	if s == "" {
		return "(empty)"
	}
	if len(s) <= maxChars {
		return s
	}
	return s[:maxChars] + fmt.Sprintf("… (%d chars elided)", len(s)-maxChars)
}

func dedupe(in []string) []string {
	seen := map[string]bool{}
	out := in[:0:0]
	for _, s := range in {
		if seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	return out
}

// foldedEntry wraps folded text as a system message: the runtime is saying
// what happened (spec §2.5b).
func foldedEntry(text string) (session.Entry, error) {
	items := agents.InputItemsFromSystemText(text)
	if len(items) == 0 {
		return session.Entry{}, fmt.Errorf("compaction: empty folded entry")
	}
	return session.NewItemEntry(items[0], agents.Source{Type: agents.SourceCompaction})
}

// TruncationStrategy drops whole groups from the oldest end; lossy, so it
// belongs after tool folding in a pipeline.
type TruncationStrategy struct {
	Trigger Trigger
	Target  Trigger
	// MinimumPreservedGroups keeps this many groups at the end. Defaults to 2.
	MinimumPreservedGroups int
	// DropSystem lets truncation drop system groups too; the zero value keeps
	// them regardless of age.
	DropSystem bool
}

// Compact implements Strategy.
func (s *TruncationStrategy) Compact(_ context.Context, idx *Index) (bool, error) {
	if !fires(s.Trigger, idx) {
		return false, nil
	}
	preserve := s.MinimumPreservedGroups
	if preserve <= 0 {
		preserve = 2
	}
	keepSystem := !s.DropSystem

	changed := false
	limit := len(idx.Groups) - preserve
	for i, g := range idx.Groups {
		if i >= limit || reachedTarget(s.Target, s.Trigger, idx) {
			break
		}
		if g.Excluded {
			continue
		}
		if keepSystem && g.Kind == GroupSystem {
			continue
		}
		g.Excluded = true
		g.ExcludeReason = "truncation"
		changed = true
	}
	return changed, nil
}
