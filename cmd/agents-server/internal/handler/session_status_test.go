package handler

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/zzir/agents-go/agents"
	"github.com/zzir/agents-go/agents/session"
	"github.com/zzir/agents-go/cmd/agents-server/internal/bridge"
	"github.com/zzir/agents-go/cmd/agents-server/internal/bridge/bridgetest"
	"github.com/zzir/agents-go/cmd/agents-server/internal/protocol"
	"github.com/zzir/agents-go/cmd/agents-server/internal/server"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
	"github.com/zzir/agents-go/cmd/agents-server/internal/testdb"
)

// statusRig mounts the session and approval routes over a runner that derives
// statuses from the real stores.
func statusRig(tb testing.TB) rig {
	tb.Helper()
	gin.SetMode(gin.TestMode)
	db := testdb.New(tb)
	sessions := store.NewSessionStore(db)
	tasks, approvals := store.NewTaskStore(db), store.NewPendingApprovalStore(db)
	runner := bridgetest.NewRunner(tb, db)
	s := server.New(slog.New(slog.DiscardHandler), usersByToken, nil)
	s.RegisterAPI(Handlers{
		Authz:     AuthzDeps{Sessions: sessions, Tasks: tasks, Approvals: approvals, Triggers: store.NewTriggerStore(db), Hub: runner.Hub()},
		Sessions:  NewSessionHandler(testSessionDeps(db, func(d *SessionDeps) { d.Sessions, d.Stopper, d.Statuses, d.Actions = sessions, runner, runner, runner })),
		Runs:      NewRunHandler(runner),
		Agents:    testAgentConfigHandler(db),
		Tasks:     NewTaskHandler(tasks, runner),
		Approvals: NewApprovalHandler(approvals, runner),
		Triggers:  NewTriggerHandler(store.NewTriggerStore(db), sessions, store.NewWorkflowStore(db), store.NewAgentConfigStore(db), &fakeFirer{}),
		Workflows: NewWorkflowHandler(store.NewWorkflowStore(db), store.NewAgentConfigStore(db), sessions, runner),
		Skills:    NewSkillHandler(store.NewSkillStore(db)),
	}.Register)
	return rig{engine: s.Engine, sessions: sessions, db: db, runner: runner}
}

func TestIMScheduleApprovalInbox(t *testing.T) {
	ctx := t.Context()
	r := statusRig(t)
	s := &store.Session{ID: store.NewID(), OwnerID: memberUser.ID, Origin: "im", IMKind: "schedule", IMAccountID: store.NewID(), Hidden: true, Name: "private-schedule"}
	child := &store.Session{ID: store.NewID(), OwnerID: s.OwnerID, Origin: "im", IMKind: "task", IMAccountID: s.IMAccountID, Hidden: true}
	for _, row := range []*store.Session{s, child} {
		if err := r.sessions.Create(ctx, row); err != nil {
			t.Fatal(err)
		}
	}
	pauseOn(t, r, child.ID, "unlinked")
	run, version := store.NewID(), store.NewID()
	calls, _ := json.Marshal([]store.PendingToolCall{{ApprovalID: version, ToolCallID: "write", ToolName: "memory_write", Arguments: "private-args"}})
	if err := r.runner.Deps.PendingApprovals.Save(ctx, &store.PendingApproval{
		RunID: run, SessionID: s.ID, State: `{"schema_version":"` + agents.RunStateSchemaVersion + `"}`, ToolCalls: calls, UserInput: "private-brief",
	}); err != nil {
		t.Fatal(err)
	}
	get := func(user protocol.UserInfo, path string, status int) string {
		t.Helper()
		w := serve(r.engine, as(user, http.MethodGet, "/api/v1"+path, ""))
		if w.Code != status {
			t.Fatalf("%s = %d %s", path, w.Code, w.Body)
		}
		return w.Body.String()
	}
	for _, path := range []string{"/sessions", "/sessions?q=private-schedule", "/sessions?attention=true"} {
		if got := get(memberUser, path, 200); got != "[]" {
			t.Errorf("hidden session listed: %s", got)
		}
	}
	if got := get(adminUser, "/approvals?all=true", 200); got != "[]" {
		t.Errorf("another admin's inbox = %s", got)
	}
	body := get(memberUser, "/approvals", 200)
	var inbox []bridge.PendingCall
	if err := json.Unmarshal([]byte(body), &inbox); err != nil || len(inbox) != 1 || strings.Contains(body, "private-") {
		t.Fatal("expected just the scheduled decision, without its contents", body)
	}
	c := inbox[0]
	if c.SessionID != s.ID || c.IMScheduleAccountID != s.IMAccountID || c.RunID != run || c.ToolCallID != "write" || c.ApprovalID != version || c.ExpiresAt == nil {
		t.Fatalf("inbox lost the exact decision: %+v", c)
	}
	path := "/sessions/" + c.SessionID
	get(adminUser, path, 404)
	get(adminUser, path+"/approvals", 404)
	var detail sessionDetail
	if err := json.Unmarshal([]byte(get(memberUser, path, 200)), &detail); err != nil || detail.Status != protocol.SessionRequiresAction || len(detail.Pending) != 1 || detail.Pending[0].ApprovalID != version {
		t.Fatalf("missing scheduled approval on open: %+v %v", detail, err)
	}
	batch := `{"run_id":"` + run + `","approval_id":"` + version + `","tool_call_ids":["write"]}`
	if w := serve(r.engine, as(memberUser, http.MethodPost, "/api/v1"+path+"/approvals/approve-all", batch)); w.Code != 409 {
		t.Fatalf("batch decision = %d %s", w.Code, w.Body)
	}
	if w := serve(r.engine, as(memberUser, http.MethodPost, "/api/v1/runs/"+run+"/cancel", "")); w.Code != 204 {
		t.Fatalf("owner stop = %d %s", w.Code, w.Body)
	}
	if got := get(memberUser, "/approvals", 200); got != "[]" {
		t.Errorf("stopped decision still in inbox: %s", got)
	}
}

// pauseOn files an approval on sessionID, as a run paused there would.
func pauseOn(tb testing.TB, r rig, sessionID, callID string) string {
	tb.Helper()
	runID := store.NewID()
	calls, _ := json.Marshal([]store.PendingToolCall{{ToolCallID: callID, ToolName: "exec_command", Arguments: `{"cmd":"make"}`}})
	if err := store.NewPendingApprovalStore(r.db).Save(context.Background(), &store.PendingApproval{
		RunID: runID, SessionID: sessionID, State: "{}", ToolCalls: calls,
	}); err != nil {
		tb.Fatal(err)
	}
	return runID
}

// The title and collapsed rail need to find a pending decision even on the
// oldest conversation, beyond the first page of the sidebar.
func BenchmarkSessionAttention(b *testing.B) {
	r := statusRig(b)
	for i := range 1000 {
		s := &store.Session{ID: store.NewID(), OwnerID: memberUser.ID, Name: "Daily report"}
		if err := r.sessions.Create(b.Context(), s); err != nil {
			b.Fatal(err)
		}
		entries := store.NewEntryStoreFor(r.db, s.Ref())
		entries.SetRunID(store.NewID())
		if i == 0 {
			entries.SetRunID(pauseOn(b, r, s.ID, "review"))
		}
		if err := entries.Append(b.Context(), session.Entry{Item: json.RawMessage(`{"role":"user","content":"prompt"}`), Source: agents.Source{Type: agents.SourceUser}}); err != nil {
			b.Fatal(err)
		}
	}
	bench := func(name, query string) {
		b.Run(name, func(b *testing.B) {
			b.ReportAllocs()
			var size int
			for b.Loop() {
				rec := serve(r.engine, as(memberUser, http.MethodGet, "/api/v1/sessions"+query, ""))
				if rec.Code != http.StatusOK {
					b.Fatal(rec.Code, rec.Body)
				}
				size = rec.Body.Len()
			}
			b.ReportMetric(float64(size), "response-B/op")
		})
	}
	bench("all", "")
	bench("attention", "?attention=true")
}

func TestSessionAttention(t *testing.T) {
	r := statusRig(t)
	ctx := t.Context()
	create := func(owner, origin string, hidden bool) *store.Session {
		t.Helper()
		s := &store.Session{ID: store.NewID(), OwnerID: owner, Origin: origin, Hidden: hidden}
		if err := r.sessions.Create(ctx, s); err != nil {
			t.Fatal(err)
		}
		return s
	}
	check := func(user protocol.UserInfo, query string, want map[string]string) {
		t.Helper()
		rec := serve(r.engine, as(user, http.MethodGet, "/api/v1/sessions?attention=true"+query, ""))
		var rows []sessionView
		if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &rows) != nil || rows == nil || len(rows) != len(want) {
			t.Fatalf("%s: got %d %s, want %v", query, rec.Code, rec.Body, want)
		}
		for _, row := range rows {
			if row.Status != want[row.ID] {
				t.Errorf("unexpected session %s: %q, want %v", row.ID, row.Status, want)
			}
		}
	}
	create(memberUser.ID, "chat", false)
	check(memberUser, "", nil)
	parent := create(memberUser.ID, "chat", false)
	child := create(memberUser.ID, "chat", true)
	task := &store.Task{ID: store.NewID(), RunID: store.NewID(), ParentSessionID: parent.ID, ChildSessionID: child.ID, Label: "audit", Status: protocol.TaskInputRequired}
	if err := store.NewTaskStore(r.db).Create(ctx, task); err != nil {
		t.Fatal(err)
	}
	other := create(otherUser.ID, "chat", false)
	pauseOn(t, r, other.ID, "review")
	paused := create(memberUser.ID, "im", false)
	pauseOn(t, r, paused.ID, "review")
	requester := create(memberUser.ID, "im", false)
	if err := r.runner.Deps.PendingApprovals.Save(ctx, &store.PendingApproval{
		RunID: store.NewID(), SessionID: requester.ID, State: "{}", ToolCalls: json.RawMessage(`[{"tool_call_id":"review","requester_confirmation":true}]`),
	}); err != nil {
		t.Fatal(err)
	}
	failed := create(memberUser.ID, "chat", false)
	if err := store.NewEntryStoreFor(r.db, failed.Ref()).AppendAnnotation(ctx, store.NewID(), "failed"); err != nil {
		t.Fatal(err)
	}
	check(memberUser, "", map[string]string{parent.ID: protocol.SessionRequiresAction, paused.ID: protocol.SessionRequiresAction, failed.ID: protocol.SessionFailed})
	check(memberUser, "&origin=im", map[string]string{paused.ID: protocol.SessionRequiresAction})
	check(adminUser, "&all=true", map[string]string{parent.ID: protocol.SessionRequiresAction, other.ID: protocol.SessionRequiresAction, failed.ID: protocol.SessionFailed})
	states, err := r.runner.SessionStatuses(ctx, store.EveryOwner, nil)
	if err != nil || len(states.Of(paused.ID).Pending) > 0 {
		t.Fatalf("admin listing read IM approvals: %v, %v", states.Of(paused.ID), err)
	}
}

// GET /approvals is the caller's own inbox: it lists what the caller's
// conversations and their tasks wait on, and nothing of anyone else's — the
// admin included, who manages and never reads.
func TestApprovalsInboxIsOwnerScoped(t *testing.T) {
	r := statusRig(t)
	ctx := context.Background()
	mine := &store.Session{OwnerID: memberUser.ID, ID: store.NewID(), Name: "mine"}
	theirs := &store.Session{OwnerID: otherUser.ID, ID: store.NewID(), Name: "theirs"}
	child := &store.Session{OwnerID: memberUser.ID, ID: store.NewID(), Name: "task", Hidden: true}
	for _, s := range []*store.Session{mine, theirs, child} {
		if err := r.sessions.Create(ctx, s); err != nil {
			t.Fatal(err)
		}
	}
	task := &store.Task{ID: store.NewID(), RunID: store.NewID(), ParentSessionID: mine.ID, ChildSessionID: child.ID, Label: "audit", Status: protocol.TaskInputRequired}
	if err := store.NewTaskStore(r.db).Create(ctx, task); err != nil {
		t.Fatal(err)
	}
	pauseOn(t, r, mine.ID, "call_mine")
	pauseOn(t, r, child.ID, "call_task")
	pauseOn(t, r, theirs.ID, "call_theirs")

	inbox := func(u protocol.UserInfo) []bridge.PendingCall {
		t.Helper()
		rec := serve(r.engine, as(u, http.MethodGet, "/api/v1/approvals", ""))
		if rec.Code != http.StatusOK {
			t.Fatalf("GET /approvals as %s = %d %s", u.Email, rec.Code, rec.Body.String())
		}
		var out []bridge.PendingCall
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}

	got := inbox(memberUser)
	if len(got) != 2 {
		t.Fatalf("member inbox = %+v, want the conversation's call and its task's", got)
	}
	byCall := map[string]bridge.PendingCall{}
	for _, c := range got {
		byCall[c.ToolCallID] = c
	}
	if c := byCall["call_mine"]; c.SessionID != mine.ID || c.TaskID != "" {
		t.Errorf("own call = %+v, want it on the conversation itself", c)
	}
	// A task's call opens through the parent conversation, never the hidden transcript.
	if c := byCall["call_task"]; c.SessionID != mine.ID || c.TaskID != task.ID || c.TaskLabel != "audit" {
		t.Errorf("task call = %+v, want it on the parent conversation with its task", c)
	}
	if got := inbox(otherUser); len(got) != 1 || got[0].ToolCallID != "call_theirs" {
		t.Errorf("other inbox = %+v, want their one call", got)
	}
	// An empty inbox is a list, and all=true widens nothing.
	rec := serve(r.engine, as(adminUser, http.MethodGet, "/api/v1/approvals?all=true", ""))
	if rec.Code != http.StatusOK || rec.Body.String() != "[]" {
		t.Errorf("admin inbox = %d %s, want an empty list", rec.Code, rec.Body.String())
	}
}

func TestApprovalsInboxBatchesBranchReads(t *testing.T) {
	r := statusRig(t)
	ctx := t.Context()
	inbox := func(want int) uint32 {
		t.Helper()
		before := r.db.DBStats().Queries
		rec := serve(r.engine, as(memberUser, http.MethodGet, "/api/v1/approvals", ""))
		queries := r.db.DBStats().Queries - before
		var calls []bridge.PendingCall
		if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &calls) != nil || len(calls) != want {
			t.Fatalf("inbox = %d %s, want %d calls", rec.Code, rec.Body, want)
		}
		t.Logf("%d visible approvals, %d queries", want, queries)
		return queries
	}
	var first uint32
	var firstRun, lastRun string
	var last *store.EntryStore
	for i := 1; i <= 20; i++ {
		s := &store.Session{ID: store.NewID(), OwnerID: memberUser.ID}
		if err := r.sessions.Create(ctx, s); err != nil {
			t.Fatal(err)
		}
		last = store.NewEntryStoreFor(r.db, s.Ref())
		lastRun = pauseOn(t, r, s.ID, "review")
		if err := last.AppendAnnotation(ctx, lastRun, "paused turn"); err != nil {
			t.Fatal(err)
		}
		if i == 1 {
			firstRun = lastRun
			first = inbox(1)
		}
	}
	if got := inbox(20); got != first || got > 4 {
		t.Fatalf("queries for 1 and 20 approvals = %d and %d, want a fixed batch of at most 4", first, got)
	}
	// Branch away from part of the last run and a copy of the first run.
	// Only the last session loses its pause.
	tip, err := last.Leaf(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := last.AppendAnnotation(ctx, firstRun, "copied turn"); err != nil {
		t.Fatal(err)
	}
	if err := last.AppendAnnotation(ctx, lastRun, "more of the paused turn"); err != nil {
		t.Fatal(err)
	}
	if err := last.Branch(ctx, tip); err != nil {
		t.Fatal(err)
	}
	inbox(19)
}

// GET /sessions and GET /sessions/:id carry the derived status, so a tab that
// never opened a conversation still shows what it waits on.
func TestSessionsCarryDerivedStatus(t *testing.T) {
	r := statusRig(t)
	ctx := context.Background()
	waiting := &store.Session{OwnerID: memberUser.ID, ID: store.NewID(), Name: "waiting"}
	quiet := &store.Session{OwnerID: memberUser.ID, ID: store.NewID(), Name: "quiet"}
	for _, s := range []*store.Session{waiting, quiet} {
		if err := r.sessions.Create(ctx, s); err != nil {
			t.Fatal(err)
		}
	}
	pauseOn(t, r, waiting.ID, "call_1")

	rec := serve(r.engine, as(memberUser, http.MethodGet, "/api/v1/sessions", ""))
	if rec.Code != http.StatusOK {
		t.Fatalf("list = %d %s", rec.Code, rec.Body.String())
	}
	var list []struct {
		ID              string  `json:"id"`
		Status          string  `json:"status"`
		PendingCount    int     `json:"pending_count"`
		OldestPendingAt *string `json:"oldest_pending_at"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	seen := map[string]string{}
	for _, s := range list {
		seen[s.ID] = s.Status
		if s.ID == waiting.ID && (s.PendingCount != 1 || s.OldestPendingAt == nil) {
			t.Errorf("waiting row = %+v, want one pending call with its age", s)
		}
	}
	if seen[waiting.ID] != protocol.SessionRequiresAction || seen[quiet.ID] != protocol.SessionIdle {
		t.Errorf("statuses = %v, want requires_action and idle", seen)
	}

	rec = serve(r.engine, as(memberUser, http.MethodGet, "/api/v1/sessions/"+waiting.ID, ""))
	if rec.Code != http.StatusOK {
		t.Fatalf("get = %d %s", rec.Code, rec.Body.String())
	}
	var detail struct {
		Name    string               `json:"name"`
		Status  string               `json:"status"`
		Pending []bridge.PendingCall `json:"pending"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &detail); err != nil {
		t.Fatal(err)
	}
	if detail.Name != "waiting" || detail.Status != protocol.SessionRequiresAction || len(detail.Pending) != 1 || detail.Pending[0].ToolCallID != "call_1" {
		t.Errorf("detail = %+v, want the session with its one pending call", detail)
	}

	// A live run of the conversation's own is named; a session with nothing
	// pending says so with an empty list, not null.
	srv := slowModel(t, time.Second)
	t.Cleanup(srv.Close)
	pv := &store.Provider{Name: "endpoint", APIKey: "k", BaseURL: srv.URL, OwnerID: memberUser.ID}
	if err := store.NewProviderStore(r.db).Create(ctx, pv); err != nil {
		t.Fatal(err)
	}
	ac := &store.AgentConfig{Name: "a", Model: "gpt-test", ProviderID: pv.ID, OwnerID: memberUser.ID}
	if err := store.NewAgentConfigStore(r.db).Create(ctx, ac); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	runID, err := r.runner.StartRun(quiet.ID, ac.ID, "", bridge.TextInput("hi"), func(*bridge.RunOutcome) { close(done) })
	if err != nil {
		t.Fatal(err)
	}
	rec = serve(r.engine, as(memberUser, http.MethodGet, "/api/v1/sessions/"+quiet.ID, ""))
	var live struct {
		Status    string          `json:"status"`
		LiveRunID string          `json:"live_run_id"`
		Pending   json.RawMessage `json:"pending"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &live); err != nil {
		t.Fatal(err)
	}
	if live.Status != protocol.SessionRunning || live.LiveRunID != runID || string(live.Pending) != "[]" {
		t.Errorf("live detail = %+v, want running on %s with an empty pending list", live, runID)
	}
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("the run never finished")
	}
}

func TestSessionNoteProposalAccess(t *testing.T) {
	r := statusRig(t)
	ctx := t.Context()
	if err := r.runner.Deps.Settings.Set(ctx, "system_memory_agent", store.NewID()); err != nil {
		t.Fatal(err)
	}
	check := func(u protocol.UserInfo, method, path, body string, status int) {
		t.Helper()
		w := serve(r.engine, as(u, method, "/api/v1/sessions/"+path, body))
		if w.Code != status {
			t.Fatalf("%s %s: %d %s", method, path, w.Code, w.Body)
		}
		if method == http.MethodGet && status == 200 && w.Header().Get("Cache-Control") != "no-store" {
			t.Fatal("cached proposal")
		}
	}
	s := &store.Session{ID: store.NewID(), OwnerID: memberUser.ID, Name: "personal"}
	for _, row := range []*store.Session{s, {ID: store.NewID(), OwnerID: s.OwnerID, Hidden: true}, {ID: store.NewID(), OwnerID: s.OwnerID, Origin: "im"}} {
		if err := r.sessions.Create(ctx, row); err != nil {
			t.Fatal(err)
		}
		if row != s {
			check(memberUser, http.MethodPost, row.ID+"/memory-proposal?scope=user", "", 404)
		}
	}
	path := s.ID + "/memory-proposal"
	check(adminUser, http.MethodGet, path, "", 404)
	check(memberUser, http.MethodGet, path, "", 200)
	check(memberUser, http.MethodPost, path+"?scope=agent", "", 400)
	check(memberUser, http.MethodPost, path+"?scope=user", "", 403)
	check(memberUser, http.MethodPost, path+"/"+store.NewID()+"/decision", `{"scope":"user"}`, 400)
	pauseOn(t, r, s.ID, "review")
	check(memberUser, http.MethodPost, path, "", 409)
}
