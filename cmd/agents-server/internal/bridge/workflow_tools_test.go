package bridge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zzir/agents-go/agents"
	"github.com/zzir/agents-go/cmd/agents-server/internal/authz"
	"github.com/zzir/agents-go/cmd/agents-server/internal/management"
	"github.com/zzir/agents-go/cmd/agents-server/internal/protocol"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
)

// recordingModel answers every call with what script returns for it (the
// call's 1-based index and its raw request body), recording per call the tool
// names offered — a chat run and the background runs it starts share one
// server, so a later index is a later run's request.
type recordingModel struct {
	mu     sync.Mutex
	calls  int
	tools  [][]string
	bodies [][]byte
	script func(call int, body []byte) []any
}

func newRecordingModel(t *testing.T, script func(call int, body []byte) []any) (*recordingModel, *httptest.Server) {
	t.Helper()
	m := &recordingModel{script: script}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var req struct {
			Tools []struct {
				Name string `json:"name"`
			} `json:"tools"`
		}
		_ = json.Unmarshal(body, &req)
		names := make([]string, 0, len(req.Tools))
		for _, tool := range req.Tools {
			names = append(names, tool.Name)
		}
		m.mu.Lock()
		m.calls++
		call := m.calls
		m.tools = append(m.tools, names)
		m.bodies = append(m.bodies, body)
		m.mu.Unlock()

		send := sseWriter(w)
		sseCreated(send)
		send("response.completed", map[string]any{
			"type": "response.completed", "sequence_number": 1,
			"response": map[string]any{
				"id": "resp_1", "object": "response", "created_at": 0, "status": "completed", "model": "gpt-test",
				"output": m.script(call, body),
				"usage":  map[string]any{"input_tokens": 1, "output_tokens": 1, "total_tokens": 2},
			},
		})
	}))
	t.Cleanup(srv.Close)
	return m, srv
}

func (m *recordingModel) toolsOfCall(i int) []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	if i < 1 || i > len(m.tools) {
		return nil
	}
	return m.tools[i-1]
}

func (m *recordingModel) bodyOfCall(i int) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	if i < 1 || i > len(m.bodies) {
		return ""
	}
	return string(m.bodies[i-1])
}

// toolsOfBody waits for the first request whose body contains needle and
// returns the tools it offered — how a background run's request is told apart
// from the chat run's turns.
func (m *recordingModel) toolsOfBody(t *testing.T, needle string, wait time.Duration) []string {
	t.Helper()
	deadline := time.Now().Add(wait)
	for {
		m.mu.Lock()
		for i, body := range m.bodies {
			if strings.Contains(string(body), needle) {
				tools := m.tools[i]
				m.mu.Unlock()
				return tools
			}
		}
		m.mu.Unlock()
		if time.Now().After(deadline) {
			t.Fatalf("no model request carried %q", needle)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func sayOutput(text string) []any {
	return []any{map[string]any{
		"type": "message", "id": "msg_1", "status": "completed", "role": "assistant",
		"content": []any{map[string]any{"type": "output_text", "text": text, "annotations": []any{}}},
	}}
}

func callOutput(callID, name, args string) []any {
	return []any{map[string]any{
		"type": "function_call", "id": "fc_" + callID, "call_id": callID,
		"name": name, "arguments": args, "status": "completed",
	}}
}

// workflowToolsFixture is a runner with the workflow store, three agents
// (planner / coder / reviewer, coder with tasks) on the given model
// endpoint, and a chat session.
func workflowToolsFixture(t *testing.T, modelURL string) (runner *Runner, sess *store.Session, coder *store.AgentConfig) {
	t.Helper()
	ctx := context.Background()
	var sessions *store.SessionStore
	var agentConfigs *store.AgentConfigStore
	runner, sessions, _, agentConfigs = newTaskTestRunner(t)
	runner.Deps.Workflows = store.NewWorkflowStore(runner.db)
	pid := testProvider(t, runner.db, "endpoint", "k", modelURL)
	for _, name := range []string{"planner", "coder", "reviewer"} {
		ac := &store.AgentConfig{OwnerID: store.LocalUserID, Scope: store.ScopeGlobal, Name: name, Model: "gpt-test", ProviderID: pid}
		if name == "coder" {
			ac.Behavior.Subagents = true
			coder = ac
		}
		if err := agentConfigs.Create(ctx, ac); err != nil {
			t.Fatal(err)
		}
	}
	sess = &store.Session{OwnerID: store.LocalUserID, ID: store.NewID(), Name: "chat"}
	if err := sessions.Create(ctx, sess); err != nil {
		t.Fatal(err)
	}
	return runner, sess, coder
}

func TestPGManagement(t *testing.T) {
	if os.Getenv("AGENTS_PG_TEST_DSN") == "" {
		t.Skip("PostgreSQL not configured")
	}
	t.Run("workflow", TestManagementWorkflow)
	t.Run("siblings", TestManagementSiblingDecisions)
	t.Run("discard", TestDiscardManagement)
}

func TestDiscardManagement(t *testing.T) {
	ctx := t.Context()
	r, sess, a := workflowToolsFixture(t, "https://example.test")
	for _, status := range []string{"expired", "invalidated", "cancelled"} {
		run := store.NewID()
		m := management.Run{RunID: run, Binding: &store.ManagementBinding{Owner: sess.OwnerID, Agent: a.ID, SessionID: sess.ID, Gen: sess.Gen}, Reviews: map[string]*management.Review{}}
		for _, call := range []string{"pending", "approved", "committed"} {
			rev := &management.Review{Digest: "digest", ApprovalID: store.NewID(), Preview: store.ManagementPreview{ID: store.NewID(), Resource: "workflows", Action: "create"}}
			m.Reviews[call] = rev
			if call != "pending" {
				op := rev.Operation(m.Binding, run, call, true)
				op.Status = call
				if _, err := r.db.NewInsert().Model(op).Exec(ctx); err != nil {
					t.Fatal(err)
				}
			}
		}
		state, err := json.Marshal(map[string]any{"extra": map[string]any{managementKey: &m}})
		if err != nil {
			t.Fatal(err)
		}
		p := &store.PendingApproval{RunID: run, SessionID: sess.ID, AgentConfigID: a.ID, State: string(state)}
		if err := r.Deps.PendingApprovals.Save(ctx, p); err != nil {
			t.Fatal(err)
		}
		p, err = r.Deps.PendingApprovals.Get(ctx, run)
		if err != nil {
			t.Fatal(err)
		}
		if err := r.discardPause(ctx, p, status); err != nil {
			t.Fatal(err)
		}
		if err := r.discardPause(ctx, p, status); !errors.Is(err, store.ErrNotFound) {
			t.Fatal("second claim", err)
		}
		for call, rev := range m.Reviews {
			op := store.ManagementOperation{ID: rev.Preview.ID}
			if err := r.db.NewSelect().Model(&op).WherePK().Scan(ctx); err != nil {
				t.Fatal(err)
			}
			want := status
			if call == "committed" {
				want = call
			}
			if op.Status != want {
				t.Fatalf("%s: got %q want %q", call, op.Status, want)
			}
		}
	}
}

func TestManagementSiblingDecisions(t *testing.T) {
	ctx := t.Context()
	const key = "fake-credential-sibling"
	model, srv := newRecordingModel(t, func(n int, _ []byte) []any {
		if n == 1 {
			return append(callOutput("sandbox", "configure_sandbox", `{"operation":"create","config":{"name":"external","type":"e2b","e2b":{"template_id":"workbench","auto_pause":true}}}`), callOutput("provider", "configure_provider", `{"operation":"create","config":{"name":"target","type":"chat_completions","base_url":"https://example.invalid"}}`)...)
		}
		return sayOutput("done")
	})
	r, sess, a := workflowToolsFixture(t, srv.URL)
	if err := r.Deps.AgentConfigs.SetScope(ctx, a.ID, store.ScopePrivate, a.OwnerID); err != nil {
		t.Fatal(err)
	}
	a.Scope = store.ScopePrivate
	a.Skills = store.StringList{}
	a.Behavior.Management = &authz.Grants{Enabled: true, Providers: []authz.Action{authz.Create}, Sandboxes: []authz.Action{authz.Create}}
	if err := r.Deps.AgentConfigs.Update(ctx, a.ID, a, nil); err != nil {
		t.Fatal(err)
	}
	done := make(chan *RunOutcome, 3)
	finish := func(o *RunOutcome) { done <- o }
	wait := func(pause bool) {
		t.Helper()
		select {
		case o := <-done:
			if o.Interrupted != pause || o.ErrCode != "" {
				t.Fatal("unexpected segment", o.ErrCode, o.ErrMessage)
			}
		case <-time.After(10 * time.Second):
			t.Fatal("no outcome")
		}
	}
	run, err := r.StartRun(sess.ID, a.ID, "", RunInput{Direct: true, Text: "configure both"}, finish)
	if err != nil {
		t.Fatal(err)
	}
	wait(true)
	decide := func(id, secret string) (*store.PendingApproval, error) {
		t.Helper()
		p, call, err := r.Deps.PendingApprovals.FindCall(ctx, run, id)
		if err != nil || call.ManagementPreview == nil || strings.Contains(p.State, key) {
			t.Fatal("invalid saved pause", err)
		}
		owner := WithDecisionActor(ctx, protocol.UserInfo{ID: sess.OwnerID, Credential: "session"})
		_, _, err = r.ResolveOwnedCall(WithManagementCredential(owner, secret), p, call, true, ApprovalOnce, "", finish)
		return p, err
	}
	first, err := decide("sandbox", key)
	if !errors.Is(err, ErrCredentialOrder) {
		t.Fatal("lost a credential on a partial decision", err)
	}
	if _, err := decide("provider", ""); err != nil {
		t.Fatal(err)
	}
	wait(true)
	again, err := decide("sandbox", key)
	if err != nil || !first.CreatedAt.Equal(again.CreatedAt) {
		t.Fatal("sibling changed the expiry", err)
	}
	wait(false)
	if strings.Contains(model.bodyOfCall(2), key) {
		t.Fatal("credential reached the model")
	}
	n, err := r.db.NewSelect().Model((*store.ManagementOperation)(nil)).Where("run_id=? AND status='committed'", run).Count(ctx)
	if err != nil || n != 2 {
		t.Fatal("committed siblings", n, err)
	}
}

func TestManagementWorkflow(t *testing.T) {
	ctx := t.Context()
	var actorID string
	model, srv := newRecordingModel(t, func(n int, body []byte) []any {
		if n == 1 {
			return callOutput("call-workflow", "configure_workflow", fmt.Sprintf(`{"operation":"create","config":{"name":"review","description":"Inspect","steps":[{"agent_config_id":"%s","prompt":"inspect"}]}}`, actorID))
		}
		return sayOutput("done")
	})
	defer srv.Close()
	r, sess, a := workflowToolsFixture(t, srv.URL)
	actorID = a.ID
	if err := r.Deps.AgentConfigs.SetScope(ctx, a.ID, store.ScopePrivate, a.OwnerID); err != nil {
		t.Fatal(err)
	}
	a.Scope = store.ScopePrivate
	a.Skills = store.StringList{}
	a.Behavior.Management = &authz.Grants{Enabled: true, Workflows: []authz.Action{authz.Create}}
	if err := r.Deps.AgentConfigs.Update(ctx, a.ID, a, nil); err != nil {
		t.Fatal(err)
	}
	input := TextInput("create workflow")
	input.Direct = true
	done := make(chan *RunOutcome, 2)
	run, err := r.StartRun(sess.ID, a.ID, "", input, func(o *RunOutcome) { done <- o })
	if err != nil {
		t.Fatal(err)
	}
	select {
	case outcome := <-done:
		if !outcome.Interrupted {
			t.Fatalf("expected interruption, got %+v tools %q", outcome, model.toolsOfCall(1))
		}
	case <-time.After(10 * time.Second):
		t.Fatal("no pause")
	}
	if slices.Contains(model.toolsOfCall(1), "workbench_list") {
		t.Fatal("unexpected list")
	}
	p, call, err := r.Deps.PendingApprovals.FindCall(ctx, run, "call-workflow")
	if err != nil || call.ManagementPreview == nil {
		t.Fatal("review", err)
	}
	if rows, err := r.Deps.Workflows.List(ctx); err != nil || len(rows) != 0 {
		t.Fatal("preview wrote a definition", err)
	}
	if err := r.Deps.AgentConfigs.SetScope(ctx, a.ID, store.ScopeGlobal, a.OwnerID); !errors.Is(err, store.ErrManagementAccess) {
		t.Fatal(err)
	}
	decide := func(kind string) error {
		u := protocol.UserInfo{ID: store.LocalUserID, Role: store.RoleAdmin, Credential: kind}
		_, _, err := r.ResolveOwnedCall(WithDecisionActor(ctx, u), p, call, true, ApprovalOnce, "", func(o *RunOutcome) { done <- o })
		return err
	}
	if err := decide("pat"); !errors.Is(err, store.ErrManagementAccess) {
		t.Fatal(err)
	}
	original := call.ManagementPreview
	changed := *original
	changed.After = json.RawMessage(`{"name":"different"}`)
	call.ManagementPreview = &changed
	if err := decide("static"); !errors.Is(err, store.ErrManagementAccess) {
		t.Fatal("approved a different preview with the same ID", err)
	}
	call.ManagementPreview = original
	if _, _, err := r.ResolveOwnedCall(WithDecisionActor(ctx, protocol.UserInfo{ID: store.LocalUserID, Credential: "static"}), p, call, true, ApprovalAll, "", nil); !errors.Is(err, store.ErrManagementAccess) {
		t.Fatal("standing approval", err)
	}
	if err := decide("static"); err != nil {
		t.Fatal(err)
	}
	select {
	case outcome := <-done:
		if outcome.FinalText != "done" {
			t.Fatalf("%+v", outcome)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("no resume")
	}
	rows, err := r.Deps.Workflows.List(ctx)
	if err != nil || len(rows) != 1 || rows[0].Scope != store.ScopePrivate {
		t.Fatalf("rows=%+v err=%v body=%s", rows, err, model.bodyOfCall(2))
	}
	if _, err := r.SessionSummary(ctx, sess.ID, sess.OwnerID, true); !errors.Is(err, store.ErrPrivateContext) {
		t.Fatal("summary escaped the authorized chat", err)
	}
	if _, err := r.SessionNotes(ctx, sess.ID, sess.OwnerID, store.MemoryScopeUser); !errors.Is(err, store.ErrPrivateContext) {
		t.Fatal("note generation copied protected data", err)
	}
	if _, err := r.DraftSkill(ctx, sess.OwnerID, a.ID, sess.ID, "draft"); !errors.Is(err, store.ErrPrivateContext) {
		t.Fatal("draft used protected history", err)
	}
	if _, _, _, err := r.CompactSession(ctx, sess.ID); !errors.Is(err, store.ErrPrivateContext) {
		t.Fatal("manual compaction used an unverified route", err)
	}
	if err := decide("static"); err == nil {
		t.Fatal("approved twice")
	}
	if !store.Protected(ctx, r.db, sess.ID) {
		t.Fatal("conversation unprotected")
	}
	if err := r.Deps.Sessions.SetOwner(ctx, sess.ID, store.LocalUserID); !errors.Is(err, store.ErrPrivateContext) {
		t.Fatal(err)
	}
}

func toolNamed(t *testing.T, tools []*agents.Tool, name string) *agents.Tool {
	t.Helper()
	for _, tool := range tools {
		if tool.Name == name {
			return tool
		}
	}
	t.Fatalf("no tool %q among %d", name, len(tools))
	return nil
}

func invokeText(t *testing.T, tool *agents.Tool, args string) string {
	t.Helper()
	out, err := tool.OnInvoke(context.Background(), &agents.ToolContext{}, args)
	if err != nil {
		t.Fatalf("%s(%s): %v", tool.Name, args, err)
	}
	s, _ := out.ModelOutput().(string)
	return s
}

func runChat(t *testing.T, runner *Runner, sess *store.Session, ac *store.AgentConfig, input string) *RunOutcome {
	t.Helper()
	done := make(chan *RunOutcome, 1)
	if _, err := runner.StartRun(sess.ID, ac.ID, "", TextInput(input), func(o *RunOutcome) { done <- o }); err != nil {
		t.Fatalf("StartRun: %v", err)
	}
	select {
	case o := <-done:
		return o
	case <-time.After(15 * time.Second):
		t.Fatal("the chat run never finished")
		return nil
	}
}
