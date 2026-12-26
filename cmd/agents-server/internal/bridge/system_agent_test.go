package bridge

import (
	"errors"
	"strings"
	"testing"

	"github.com/zzir/agents-go/agents"
	"github.com/zzir/agents-go/agents/session"
	"github.com/zzir/agents-go/cmd/agents-server/internal/settings"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
)

func systemFixture(t *testing.T, script func(int, []byte) []any) (*Runner, *store.Session, *store.AgentConfig) {
	t.Helper()
	_, srv := newRecordingModel(t, script)
	t.Cleanup(srv.Close)
	ctx := t.Context()
	r, sessions, _, configs := newTaskTestRunner(t)
	if _, err := r.Deps.Users.EnsureLocalUser(ctx); err != nil {
		t.Fatal(err)
	}
	a := &store.AgentConfig{Name: "helper", OwnerID: store.LocalUserID, Scope: store.ScopeGlobal, ProviderID: testProvider(t, r.db, "primary", "k", srv.URL), Model: "gpt-test", Instructions: "private instructions"}
	if err := configs.Create(ctx, a); err != nil {
		t.Fatal(err)
	}
	s := &store.Session{ID: store.NewID(), Name: store.DefaultSessionName, OwnerID: a.OwnerID, AgentConfigID: a.ID}
	if err := sessions.Create(ctx, s); err != nil {
		t.Fatal(err)
	}
	return r, s, a
}

func addSessionText(t *testing.T, r *Runner, id, text string) string {
	t.Helper()
	es, err := r.Deps.Sessions.OpenEntries(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	item, err := session.NewItemEntry(agents.InputItemsFromText(text)[0], agents.Source{Type: agents.SourceUser})
	if err != nil {
		t.Fatal(err)
	}
	if err := es.Append(t.Context(), item); err != nil {
		t.Fatal(err)
	}
	leaf, err := es.Leaf(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return leaf
}

func TestSystemAgentIsolationAndSessionSummary(t *testing.T) {
	ctx := t.Context()
	r, s, a := systemFixture(t, func(_ int, body []byte) []any {
		if strings.Contains(string(body), "private instructions") || strings.Contains(string(body), `"tools":[{`) || !strings.Contains(string(body), "outline") {
			t.Error("unexpected context")
		}
		return sayOutput("short answer")
	})
	r.maybeGenerateTitle(ctx, s.ID, a.ID, "outline", func(string, any) {})
	if got, err := r.Deps.Sessions.Get(ctx, s.ID); err != nil || got.Name != "short answer" {
		t.Fatalf("title: %v %v", got, err)
	}
	if _, err := r.SessionSummary(ctx, s.ID, s.OwnerID, true); !errors.Is(err, ErrSystemDisabled) {
		t.Fatal(err)
	}
	if err := ValidateSystemAgent(ctx, r.Deps.Stores, settings.KeySummaryAgent, a.ID); err != nil {
		t.Fatal(err)
	}
	if err := r.Deps.Settings.Set(ctx, settings.KeySummaryAgent, a.ID); err != nil {
		t.Fatal(err)
	}
	root := addSessionText(t, r, s.ID, "outline")
	leaf := addSessionText(t, r, s.ID, "more")
	view, err := r.SessionSummary(ctx, s.ID, s.OwnerID, true)
	if err != nil || view.Summary.Text != "short answer" || view.Summary.Leaf != leaf {
		t.Fatalf("summary %v %v", view, err)
	}
	if _, err := r.SessionSummary(ctx, s.ID, "other", false); !errors.Is(err, store.ErrNotFound) {
		t.Fatal(err)
	}
	es, err := r.Deps.Sessions.OpenEntries(ctx, s.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := es.Leaf(ctx); err != nil || got != leaf {
		t.Fatal("history changed")
	}
	addSessionText(t, r, s.ID, "next")
	if v, err := r.SessionSummary(ctx, s.ID, s.OwnerID, false); err != nil || !v.Summary.Stale {
		t.Fatal("expected stale summary")
	}
	if _, err := r.Deps.Sessions.SaveSummary(ctx, s, leaf, "stale"); !errors.Is(err, store.ErrSessionChanged) {
		t.Fatal(err)
	}
	if err := es.Branch(ctx, root); err != nil {
		t.Fatal(err)
	}
	if v, err := r.SessionSummary(ctx, s.ID, s.OwnerID, false); err != nil || v.Summary != nil {
		t.Fatal("cross-branch summary")
	}
	if _, err := r.db.NewUpdate().Model(a).Set("scope=?", store.ScopePrivate).WherePK().Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := r.SessionSummary(ctx, s.ID, s.OwnerID, true); !errors.Is(err, ErrSystemUnavailable) {
		t.Fatalf("private binding: %v", err)
	}
}
