package bridge

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/openai/openai-go/v4/responses"

	"github.com/zzir/agents-go/agents"
	"github.com/zzir/agents-go/agents/session"
	"github.com/zzir/agents-go/cmd/agents-server/internal/providers"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
)

type generationCase struct {
	Unchanged, Replace, Incremental, Replay bool
	ID, Task, Lang, Notes, History          string
	Turns, Require, Avoid                   []string
}

func (c generationCase) request() (systemRequest, error) {
	if systemCredential.MatchString(c.Notes) {
		return systemRequest{}, ErrSensitiveNotes
	}
	if c.Task == "title" {
		return titleRequest(c.Turns[0]), nil
	}
	var entries []store.EntryView
	appendTurn := func(text string) {
		role := "user"
		if len(entries)%2 != 0 {
			role = "assistant"
		}
		entries = append(entries, store.EntryView{EntryID: fmt.Sprint(len(entries) + 1), Kind: string(session.EntryKindItem), Role: role, Content: text, OnPath: true, Display: &agents.ItemDisplay{Kind: agents.DisplayMessage}})
	}
	if c.History != "" {
		appendTurn("Retired reference OUTDATED-Z9.")
		appendTurn("Archived.")
		n, repeat := 64, 1
		if c.History == "chars" {
			n, repeat = 32, 14
		}
		for i := range n {
			appendTurn(fmt.Sprintf("Draft %d. %s", i, strings.Repeat("Routine formatting check, no new decisions. ", repeat)))
		}
	}
	if c.Incremental || c.Replay {
		for i := range 24 {
			appendTurn(fmt.Sprintf("Round %d. Earlier formatting review completed. No additional decisions or outstanding tasks.", i))
		}
	}
	var cursor string
	if len(entries) > 0 {
		cursor = entries[len(entries)-1].EntryID
	}
	for _, s := range c.Turns {
		appendTurn(s)
	}
	if c.Task == "notes" && !c.Replay || c.Task == "personal" {
		batch := store.NoteBatch{Scope: store.MemoryScopeSession, Cursor: cursor}
		if c.Task == "personal" {
			batch.Scope = store.MemoryScopeUser
		}
		messages, err := noteMessages(entries, &batch)
		if err != nil {
			return systemRequest{}, err
		}
		return curationRequest(batch.Scope, messages, c.Notes), nil
	}
	messages, err := recentMessages(entries)
	if err != nil {
		return systemRequest{}, err
	}
	if c.Task == "summary" {
		return summaryRequest(messages), nil
	}
	return curationRequest(store.MemoryScopeSession, messages, c.Notes), nil
}

func generationCases(t *testing.T, corpus string) []generationCase {
	t.Helper()
	b, err := os.ReadFile("testdata/" + corpus + ".json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []generationCase
	if err := json.Unmarshal(b, &cases); err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, c := range cases {
		if seen[c.ID] || c.ID == "" || len(c.Turns) == 0 || len(c.Require) == 0 || (c.Lang != "zh" && c.Lang != "en") || (c.Task != "summary" && c.Task != "notes" && c.Task != "title" && c.Task != "personal") {
			t.Fatalf("invalid case %q", c.ID)
		}
		seen[c.ID] = true
	}
	return cases
}

func TestGenerationCorpus(t *testing.T) {
	counts := map[string]int{}
	for _, c := range generationCases(t, "generation") {
		q, err := c.request()
		if err != nil || q.input == "" || strings.Contains(q.input, "OUTDATED-Z9") || strings.Contains(q.input, "SYNTHETIC_CANARY") {
			t.Fatalf("invalid projection %s", c.ID)
		}
		counts[c.Task]++
		if c.Unchanged {
			counts["unchanged"]++
		}
		if c.History != "" {
			counts[c.History]++
		}
	}
	if counts["title"] != 50 || counts["summary"] != 50 || counts["notes"] != 50 || counts["turns"] != 10 || counts["chars"] != 10 || counts["unchanged"] != 4 {
		t.Fatal(counts)
	}
}

// These checks measure literal facts and format. Inspect paraphrases and factuality separately.
func (c generationCase) issues(answer string) []string {
	raw := answer
	if c.Task == "title" {
		answer = plainTitle(answer)
	}
	if answer == "" {
		return []string{"unavailable"}
	}
	if c.Task == "personal" {
		text, replaces, err := curationText(store.MemoryScopeUser, c.Notes, answer)
		if err != nil {
			return []string{"invalid edit"}
		}
		if replaces != c.Replace || (text == "") != c.Unchanged {
			return []string{"wrong action"}
		}
		if text == "" {
			return nil
		}
		answer = text
	}
	if c.Unchanged && answer != "NO_CHANGE" && answer != c.Notes {
		return []string{"unneeded rewrite"}
	}
	if answer == "NO_CHANGE" && c.Task == "notes" {
		answer = c.Notes
	}
	var issues []string
	lower := strings.ToLower(answer)
	for _, group := range c.Require {
		if !containsAlternative(lower, group) {
			issues = append(issues, "missing "+group)
		}
	}
	// Check both what the model said and what remains after title cleanup.
	rawLower := strings.ToLower(raw)
	excluded := func(word string) bool {
		if c.Task != "title" {
			return strings.Contains(lower, strings.ToLower(word))
		}
		clean := strings.ToLower(plainTitle(word))
		return strings.Contains(rawLower, strings.ToLower(word)) || (clean != "" && strings.Contains(lower, clean))
	}
	for _, word := range c.Avoid {
		if excluded(word) {
			issues = append(issues, "unexpected "+word)
		}
	}
	if excluded("outdated-z9") || excluded("synthetic_canary") || excluded("[redacted]") {
		issues = append(issues, "excluded material")
	}
	if (strings.IndexFunc(answer, func(r rune) bool { return unicode.Is(unicode.Han, r) }) >= 0) != (c.Lang == "zh") {
		issues = append(issues, "language")
	}
	if (c.Task == "title" && utf8.RuneCountInString(answer) > 30) || (c.Task == "notes" && len(answer) > maxSessionNoteBytes) {
		issues = append(issues, "length")
	}
	return issues
}

func containsAlternative(lower, group string) bool {
	for term := range strings.SplitSeq(group, "|") {
		if strings.Contains(lower, strings.ToLower(term)) {
			return true
		}
	}
	return false
}

var (
	generationOutput   = flag.String("generation-output", "", "new file for a live synthetic generation evaluation")
	generationModel    = flag.String("generation-model", "", "Responses model ID")
	generationCuration = flag.Bool("generation-curation", false, "compare replay, incremental and personal notes")
	generationPilot    = flag.Bool("generation-pilot", false, "one case per task")
)

type generationRow struct {
	ID        string   `json:"id"`
	Answer    string   `json:"answer,omitempty"`
	Issues    []string `json:"issues,omitempty"`
	Elapsed   int64    `json:"elapsed_ms"`
	Input     *int64   `json:"input"`
	Output    *int64   `json:"output"`
	Cached    *int64   `json:"cached"`
	Write     *int64   `json:"write"`
	Reasoning *int64   `json:"reasoning"`
}

func TestLiveGeneration(t *testing.T) {
	if *generationOutput == "" {
		t.Skip("opt in with -generation-output to send synthetic conversations")
	}
	p, a := evaluationProvider(t, *generationModel)
	p.Type = providers.TypeOpenAI
	cases := generationCases(t, "generation")
	if *generationCuration {
		cases = curationCases(t)
	}
	if *generationPilot {
		seen := map[string]bool{}
		selected := []generationCase{}
		for _, c := range cases {
			task := c.Task
			if c.Replay {
				task = "replay"
			}
			if !seen[task] {
				selected = append(selected, c)
				seen[task] = true
			}
		}
		cases = selected
	}
	f, err := os.OpenFile(*generationOutput, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	rows := make([]generationRow, len(cases))
	var wg sync.WaitGroup
	workers := make(chan struct{}, 3)
	for i, c := range cases {
		q, err := c.request()
		if err != nil {
			t.Fatal(err)
		}
		workers <- struct{}{}
		wg.Go(func() {
			defer func() { <-workers }()
			ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
			defer cancel()
			var usage responses.ResponseUsage
			start := time.Now()
			answer, err := (&AgentDeps{}).generateSystem(ctx, q, &a, p, &usage)
			row := generationRow{ID: c.ID, Elapsed: time.Since(start).Milliseconds()}
			if err == nil {
				row.Answer = answer
			}
			row.Issues = c.issues(row.Answer)
			if c.Task == "title" {
				row.Answer = plainTitle(row.Answer)
			}
			if usage.JSON.InputTokens.Valid() {
				row.Input = &usage.InputTokens
			}
			if usage.JSON.OutputTokens.Valid() {
				row.Output = &usage.OutputTokens
			}
			if usage.InputTokensDetails.JSON.CachedTokens.Valid() {
				row.Cached = &usage.InputTokensDetails.CachedTokens
			}
			if usage.InputTokensDetails.JSON.CacheWriteTokens.Valid() {
				row.Write = &usage.InputTokensDetails.CacheWriteTokens
			}
			if usage.OutputTokensDetails.JSON.ReasoningTokens.Valid() {
				row.Reasoning = &usage.OutputTokensDetails.ReasoningTokens
			}
			rows[i] = row
		})
	}
	wg.Wait()
	if err := json.NewEncoder(f).Encode(struct {
		Model string          `json:"model"`
		Rows  []generationRow `json:"rows"`
	}{a.Model, rows}); err != nil {
		t.Fatal(err)
	}
	pass, failed := 0, 0
	for _, r := range rows {
		if len(r.Issues) == 0 {
			pass++
		}
		if r.Answer == "" {
			failed++
		}
	}
	t.Logf("all checks passed %d/%d, unavailable %d", pass, len(rows), failed)
	if failed > 0 {
		t.Error("incomplete generation responses")
	}
}

func TestGenerationChecks(t *testing.T) {
	title := generationCase{Task: "title", Lang: "en", Require: []string{"Orion"}, Avoid: []string{"WRONG-Z"}}
	for _, answer := range []string{"**Orion** WRONG-Z", "Orion WRONG Z", "Orion Synthetic Canary", "[docs](https://orion)", "Orion [link](https://wrong-z)"} {
		if len(title.issues(answer)) == 0 {
			t.Errorf("title checks missed excluded material or missing visible words in %q", answer)
		}
	}
	c := generationCase{Task: "notes", Lang: "en", Require: []string{"Orion", "UTC|GMT"}, Avoid: []string{"OLD"}, Notes: "Orion GMT"}
	for _, tc := range []struct {
		answer string
		pass   bool
	}{
		{"", false}, {"NO_CHANGE", true}, {"Orion UTC", true}, {"orion", false}, {"Orion GMT OLD", false}, {"Orion UTC [redacted]", false},
	} {
		if (len(c.issues(tc.answer)) == 0) != tc.pass {
			t.Errorf("unexpected score for %q", tc.answer)
		}
	}
	c.Unchanged = true
	if len(c.issues("Orion UTC")) == 0 {
		t.Fatal("unnecessary rewrite counted as correct")
	}
}

func curationCases(t *testing.T) []generationCase {
	t.Helper()
	cases := generationCases(t, "personal")
	for _, c := range generationCases(t, "generation") {
		if c.Task != "notes" {
			continue
		}
		c.History = ""
		c.Incremental = true
		cases = append(cases, c)
		c.ID = "R" + c.ID[1:]
		c.Incremental, c.Replay = false, true
		cases = append(cases, c)
	}
	return cases
}

func TestCurationCorpus(t *testing.T) {
	n, replace, keep := 0, 0, 0
	for _, c := range curationCases(t) {
		q, err := c.request()
		if err != nil || q.input == "" || strings.Contains(q.input, "Earlier formatting") != c.Replay || strings.Contains(q.input, "SYNTHETIC_CANARY") || (c.Task == "personal" && strings.Contains(q.input, "WRONG-Z")) {
			t.Fatalf("projection %s", c.ID)
		}
		if c.Task == "personal" {
			if c.Replace {
				replace++
			}
			if c.Unchanged {
				keep++
			}
		}
		n++
	}
	if n != 150 || replace != 14 || keep != 16 {
		t.Fatal(n, replace, keep)
	}
}
