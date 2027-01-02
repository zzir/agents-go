package handler

import (
	"context"
	"encoding/json"
	"io"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/uptrace/bun"

	"github.com/zzir/agents-go/cmd/agents-server/internal/bridge"
	"github.com/zzir/agents-go/cmd/agents-server/internal/guardrails"
	"github.com/zzir/agents-go/cmd/agents-server/internal/protocol"
	"github.com/zzir/agents-go/cmd/agents-server/internal/sandboxes"
	"github.com/zzir/agents-go/cmd/agents-server/internal/server"
	"github.com/zzir/agents-go/cmd/agents-server/internal/settings"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
)

// newTestDB opens an isolated in-memory SQLite database with the full schema
// created, mirroring the store package's test helper. Each call gets its own
// database (unique shared-cache name), closed via t.Cleanup.
// newTestEngine is gin.New() with the local admin signed in, as the auth
// middleware would have done — every handler reads the caller.
func newTestEngine() *gin.Engine {
	e := gin.New()
	e.Use(func(c *gin.Context) {
		server.SetCurrentUser(c, protocol.UserInfo{ID: store.LocalUserID, Email: "local@localhost", Role: store.RoleAdmin})
		c.Next()
	})
	return e
}

// testAuthFunc is the tests' stand-in for authn's token mode.
func testAuthFunc(tok string) server.AuthFunc {
	return func(_ context.Context, bearer string) (protocol.UserInfo, error) {
		if bearer != tok {
			return protocol.UserInfo{}, server.ErrUnauthorized
		}
		return protocol.UserInfo{ID: store.LocalUserID, Email: "local@localhost", Role: "admin"}, nil
	}
}

// doJSON performs an in-process HTTP request with an optional JSON body
// against engine and returns the recorded response.
func doJSON(t *testing.T, engine *gin.Engine, method, path, body string, versions ...string) *httptest.ResponseRecorder {
	t.Helper()
	var rdr io.Reader
	if body != "" {
		rdr = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, path, rdr)
	if len(versions) > 0 {
		req.Header.Set("Expected-Revision", versions[0])
	}
	if len(versions) > 1 {
		req.Header.Set("Expected-Set-Revision", versions[1])
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	w := httptest.NewRecorder()
	engine.ServeHTTP(w, req)
	return w
}

// noopStopper is a RunStopper for handler tests that never start a run.
type noopStopper struct{}

func (noopStopper) StopSessionTree(string)       {}
func (noopStopper) EndSessionDelete(string)      {}
func (noopStopper) ReleaseSessionBinding(string) {}
func (noopStopper) ForgetSessionTrust(string)    {}
func (noopStopper) WithSessionTreeFenced(_ context.Context, _ string, fn func() error) error {
	return fn()
}

// noStatuses is a SessionStatuser under which every session is idle.
type noStatuses struct{}

func (noStatuses) SessionStatuses(context.Context, string, []string) (bridge.SessionStates, error) {
	return bridge.SessionStates{}, nil
}
func (noStatuses) PublishBranchChange(context.Context, string, string) {}

// noopActions covers a SessionActions that finds nothing to fold.
type noopCompactor struct{}

func (noopCompactor) CompactSession(context.Context, string) (bool, int, int, error) {
	return false, 0, 0, nil
}

// testSessionDeps wires a SessionHandler over db with every store real and
// the runner-side seams stubbed; tune adjusts the deps before construction.
func testSessionDeps(db *bun.DB, tune ...func(*SessionDeps)) SessionDeps {
	d := SessionDeps{
		Sessions: store.NewSessionStore(db), Traces: store.NewTraceStore(db),
		Agents: store.NewAgentConfigStore(db), Profiles: store.NewContextProfileStore(db),
		Users:      store.NewUserStore(db),
		Workspaces: store.NewWorkspaceStore(db), Stopper: noopStopper{}, Actions: noopCompactor{}, Statuses: noStatuses{},
		Settings: settings.NewReader(store.NewSettingStore(db)), IMChanged: func(string, string) {},
	}
	for _, f := range tune {
		f(&d)
	}
	return d
}

// testAgentConfigHandler wires an AgentConfigHandler over db with every store real.
func testAgentConfigHandler(db *bun.DB) *AgentConfigHandler {
	return NewAgentConfigHandler(store.NewAgentConfigStore(db), store.NewMcpServerStore(db), store.NewProviderStore(db), store.NewSkillStore(db),
		guardrails.NewResolver(store.NewGuardrailStore(db)))
}

// testSandboxHandler wires a SandboxHandler over a database, with a terminal
// registry over the same stores.
func testSandboxHandler(db *bun.DB, manager *sandboxes.Manager) *SandboxHandler {
	sbs, workspaces := store.NewSandboxStore(db), store.NewWorkspaceStore(db)
	terminals := NewTerminalHandler(sbs, workspaces, manager, settings.NewReader(nil))
	return NewSandboxHandler(sbs, workspaces, manager, terminals)
}

// mkSandboxRow persists a docker sandbox and returns its id — what every
// workspace needs.
func mkSandboxRow(t *testing.T, db *bun.DB) string {
	t.Helper()
	sb := &store.Sandbox{ID: store.NewID(), Name: "sb-" + store.NewID(), Type: "docker", Config: json.RawMessage(`{"image":"i"}`)}
	if err := store.NewSandboxStore(db).Create(context.Background(), sb); err != nil {
		t.Fatalf("create sandbox: %v", err)
	}
	return sb.ID
}

func (noopCompactor) SessionSummary(context.Context, string, string, bool) (bridge.SummaryView, error) {
	return bridge.SummaryView{}, nil
}

func (noopCompactor) SessionNotes(context.Context, string, string, string) (bridge.NoteReview, error) {
	return bridge.NoteReview{}, nil
}
func (noopCompactor) DecideNotes(context.Context, string, string, string, string, bool) error {
	return nil
}
