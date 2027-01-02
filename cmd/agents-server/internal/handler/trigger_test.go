package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/zzir/agents-go/cmd/agents-server/internal/bridge"
	"github.com/zzir/agents-go/cmd/agents-server/internal/server"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
	"github.com/zzir/agents-go/cmd/agents-server/internal/testdb"
)

// fakeFirer records fires and syncs; refuse makes a fire or a delivery fail,
// queue makes a delivery wait.
type fakeFirer struct {
	fires     []string // trigger id + "|" + payload
	synced    []string
	next      *time.Time
	snapshots int
	refuse    error
	queue     bool
	held      map[string]bool // trigger id + "|" + delivery key
}

func (f *fakeFirer) Fire(_ context.Context, id, payload string) (*bridge.Fired, error) {
	f.fires = append(f.fires, id+"|"+payload)
	if f.refuse != nil {
		return nil, f.refuse
	}
	return &bridge.Fired{TaskInfo: &bridge.TaskInfo{TaskID: "task-" + id, Status: "working"}}, nil
}

// DeliverTo holds a delivery it accepted, started or waiting, as the scheduler's
// table does; one it refused is not held.
func (f *fakeFirer) DeliverTo(ctx context.Context, t *store.Trigger, payload, key string) (*bridge.Fired, error) {
	id := t.ID
	switch {
	case f.held[id+"|"+key]:
		return nil, bridge.ErrDeliveryReplayed
	case f.refuse != nil:
		return nil, f.refuse
	}
	if f.held == nil {
		f.held = map[string]bool{}
	}
	f.held[id+"|"+key] = true
	if f.queue {
		return nil, nil
	}
	return f.Fire(ctx, id, payload)
}

func (f *fakeFirer) Sync(_ context.Context, id string) { f.synced = append(f.synced, id) }

func (f *fakeFirer) NextTriggerFires(rows []store.Trigger) []*time.Time {
	f.snapshots++
	times := make([]*time.Time, len(rows))
	for i := range times {
		times[i] = f.next
	}
	return times
}

// triggerRig is a router with the trigger endpoints (API and hook) over a real
// store, one workflow and one session to name.
func triggerRig(t *testing.T) (*gin.Engine, *fakeFirer, *store.Workflow, *store.Session) {
	t.Helper()
	engine, firer, wf, sess, _ := triggerRigWithSessions(t)
	return engine, firer, wf, sess
}

// triggerRigWithSessions is triggerRig plus the session store, for a test
// that adds sessions of its own.
func triggerRigWithSessions(t *testing.T) (*gin.Engine, *fakeFirer, *store.Workflow, *store.Session, *store.SessionStore) {
	t.Helper()
	ctx := context.Background()
	db := testdb.New(t)
	agents := store.NewAgentConfigStore(db)
	ac := &store.AgentConfig{Name: "a", Model: "m", OwnerID: store.LocalUserID}
	if err := agents.Create(ctx, ac); err != nil {
		t.Fatal(err)
	}
	workflows := store.NewWorkflowStore(db)
	wf := &store.Workflow{Name: "nightly", Description: "d", OwnerID: store.LocalUserID, Steps: store.WorkflowSteps{{AgentConfigID: ac.ID, Prompt: "p"}}}
	if err := store.NormalizeWorkflow(wf); err != nil {
		t.Fatal(err)
	}
	if err := workflows.Create(ctx, wf); err != nil {
		t.Fatal(err)
	}
	sessions := store.NewSessionStore(db)
	sess := &store.Session{OwnerID: store.LocalUserID, ID: store.NewID(), Name: "chat"}
	if err := sessions.Create(ctx, sess); err != nil {
		t.Fatal(err)
	}
	firer := &fakeFirer{}
	triggers := store.NewTriggerStore(db)
	h := NewTriggerHandler(triggers, sessions, store.NewWorkflowStore(db), store.NewAgentConfigStore(db), firer)
	engine := newTestEngine()
	api := engine.Group(server.APIPrefix)
	Handlers{Triggers: h, Authz: AuthzDeps{Sessions: sessions, Triggers: triggers}}.registerTriggers(api)
	engine.POST(server.HooksPrefix+"/:id", wrap(h.Hook))
	return engine, firer, wf, sess, sessions
}

func decodeView(t *testing.T, w *httptest.ResponseRecorder) TriggerView {
	t.Helper()
	var v TriggerView
	if err := json.Unmarshal(w.Body.Bytes(), &v); err != nil {
		t.Fatalf("decoding %s: %v", w.Body.String(), err)
	}
	return v
}

// A trigger names a workflow and a session that must exist, a cron one a
// schedule that parses; a webhook one is minted a secret shown ONCE.
func TestTriggerCreateValidatesAndMintsTheSecretOnce(t *testing.T) {
	testdb.SkipOnPostgres(t)
	engine, firer, wf, sess, sessions := triggerRigWithSessions(t)
	body := func(kind, schedule, wfID, sessID string) string {
		fields := map[string]any{"target": "workflow", "workflow_id": wfID, "session_id": sessID, "kind": kind, "brief": "go", "enabled": true}
		if kind == "cron" {
			fields["schedule"] = schedule
		}
		b, _ := json.Marshal(fields)
		return string(b)
	}
	hidden := &store.Session{OwnerID: store.LocalUserID, ID: store.NewID(), Name: "task", Hidden: true}
	if err := sessions.Create(context.Background(), hidden); err != nil {
		t.Fatal(err)
	}
	for name, b := range map[string]string{
		"contradictory target": strings.Replace(body("webhook", "", wf.ID, sess.ID), "{", `{"agent_config_id":"",`, 1),
		"schedule on webhook":  strings.Replace(body("webhook", "", wf.ID, sess.ID), "{", `{"schedule":"",`, 1),
		"unknown workflow":     body("cron", "@hourly", "nope", sess.ID),
		"unknown session":      body("cron", "@hourly", wf.ID, "nope"),
		"hidden session":       body("cron", "@hourly", wf.ID, hidden.ID),
		"bad schedule":         body("cron", "every morning", wf.ID, sess.ID),
		"bad kind":             body("push", "", wf.ID, sess.ID),
	} {
		if w := doJSON(t, engine, "POST", server.APIPrefix+"/triggers", b); w.Code != http.StatusBadRequest {
			t.Errorf("%s: status %d, want 400: %s", name, w.Code, w.Body.String())
		}
	}
	w := doJSON(t, engine, "POST", server.APIPrefix+"/triggers", body("webhook", "", wf.ID, sess.ID))
	if w.Code != http.StatusCreated {
		t.Fatalf("create webhook: %d %s", w.Code, w.Body.String())
	}
	created := decodeView(t, w)
	if len(created.Secret) != 64 || created.HookPath != server.HooksPrefix+"/"+created.ID || !strings.HasSuffix(created.Secret, strings.TrimPrefix(created.SecretHint, "…")) {
		t.Fatalf("created = %+v, want the minted secret, its hint and the hook path", created)
	}
	if len(firer.synced) != 1 || firer.synced[0] != created.ID {
		t.Fatalf("synced = %v, want the created trigger put on the clock", firer.synced)
	}
	// Read back, the secret is gone; only its tail is shown.
	got := decodeView(t, doJSON(t, engine, "GET", server.APIPrefix+"/triggers/"+created.ID, ""))
	if got.Secret != "" || got.SecretHint != created.SecretHint {
		t.Fatalf("read back = %+v, want no secret and the same hint", got)
	}
	// The raw JSON must not carry it under any name.
	if raw := doJSON(t, engine, "GET", server.APIPrefix+"/triggers", "").Body.String(); strings.Contains(raw, created.Secret) {
		t.Fatal("the listing leaks the secret")
	}
	// Rotation mints another, once — and the old one is dead.
	rotated := decodeView(t, doJSON(t, engine, "POST", server.APIPrefix+"/triggers/"+created.ID+"/rotate-secret", "", created.Revision))
	if rotated.Secret == "" || rotated.Secret == created.Secret {
		t.Fatalf("rotated = %+v, want a new secret", rotated)
	}
	ts := strconv.FormatInt(time.Now().Unix(), 10)
	req := httptest.NewRequest(http.MethodPost, server.HooksPrefix+"/"+created.ID, strings.NewReader("x"))
	req.Header.Set(HookTimestampHeader, ts)
	req.Header.Set(HookSignatureHeader, SignHook(created.Secret, ts, []byte("x")))
	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("hook with the rotated-away secret: %d, want 401", rec.Code)
	}
}

// The webhook is authenticated by signature over timestamp and body: right
// secret, fresh timestamp and matching body fire the trigger with the body as
// payload; anything else is 401 and fires nothing.
func TestHookVerifiesTheSignature(t *testing.T) {
	testdb.SkipOnPostgres(t)
	engine, firer, wf, sess := triggerRig(t)
	b, _ := json.Marshal(map[string]any{"target": "workflow", "workflow_id": wf.ID, "session_id": sess.ID, "kind": "webhook", "brief": "review the PR", "enabled": true})
	created := decodeView(t, doJSON(t, engine, "POST", server.APIPrefix+"/triggers", string(b)))
	call := func(ts, sig, body string) int {
		req := httptest.NewRequest(http.MethodPost, server.HooksPrefix+"/"+created.ID, strings.NewReader(body))
		if ts != "" {
			req.Header.Set(HookTimestampHeader, ts)
		}
		if sig != "" {
			req.Header.Set(HookSignatureHeader, sig)
		}
		rec := httptest.NewRecorder()
		engine.ServeHTTP(rec, req)
		return rec.Code
	}
	now := strconv.FormatInt(time.Now().Unix(), 10)
	payload := `{"pr":42}`
	if code := call(now, "sha256="+SignHook(created.Secret, now, []byte(payload)), payload); code != http.StatusCreated {
		t.Fatalf("a good call: %d, want 201", code)
	}
	if len(firer.fires) != 1 || firer.fires[0] != created.ID+"|"+payload {
		t.Fatalf("fires = %v, want the trigger fired with the body as payload", firer.fires)
	}
	// The very same delivery again is a replay: refused, nothing fired.
	if code := call(now, "sha256="+SignHook(created.Secret, now, []byte(payload)), payload); code != http.StatusConflict {
		t.Fatalf("a replayed call: %d, want 409", code)
	}
	// A delivery whose session cannot take it yet (busy, say) is accepted all
	// the same — 202, nothing started — and is then a replay like any other.
	busy := payload + `{"n":"busy"}`
	firer.queue = true
	if code := call(now, SignHook(created.Secret, now, []byte(busy)), busy); code != http.StatusAccepted {
		t.Fatalf("a delivery that must wait: %d, want 202", code)
	}
	if code := call(now, SignHook(created.Secret, now, []byte(busy)), busy); code != http.StatusConflict {
		t.Fatalf("a waiting delivery sent again: %d, want 409", code)
	}
	firer.queue = false
	// One that could not start at all is not held: the sender's resend of the
	// very same request goes through once it can.
	failed := payload + `{"n":"failed"}`
	firer.refuse = bridge.ErrTriggerTarget
	if code := call(now, SignHook(created.Secret, now, []byte(failed)), failed); code != http.StatusBadRequest {
		t.Fatalf("a delivery whose target is gone: %d, want 400", code)
	}
	firer.refuse = bridge.ErrTriggerBacklog
	if code := call(now, SignHook(created.Secret, now, []byte(failed)), failed); code != http.StatusConflict {
		t.Fatalf("a delivery past the trigger's backlog: %d, want 409", code)
	}
	firer.refuse = nil
	if code := call(now, SignHook(created.Secret, now, []byte(failed)), failed); code != http.StatusCreated {
		t.Fatalf("the same delivery resent after a refusal: %d, want 201, not a replay refusal", code)
	}
	firer.fires = firer.fires[:1]
	// A different body at the same second is a new delivery.
	other := payload + `{"n":2}`
	if code := call(now, SignHook(created.Secret, now, []byte(other)), other); code != http.StatusCreated {
		t.Fatalf("a different delivery in the same second: %d, want 201", code)
	}
	if len(firer.fires) != 2 {
		t.Fatalf("fires = %v, want two", firer.fires)
	}
	stale := strconv.FormatInt(time.Now().Add(-HookTimestampSkew-time.Minute).Unix(), 10)
	for name, code := range map[string]int{
		"no headers":      call("", "", payload),
		"wrong secret":    call(now, SignHook("other", now, []byte(payload)), payload),
		"tampered body":   call(now, SignHook(created.Secret, now, []byte(payload)), payload+" "),
		"stale timestamp": call(stale, SignHook(created.Secret, stale, []byte(payload)), payload),
		"replayed ts":     call(now, SignHook(created.Secret, stale, []byte(payload)), payload),
	} {
		if code != http.StatusUnauthorized {
			t.Errorf("%s: %d, want 401", name, code)
		}
	}
	if len(firer.fires) != 2 {
		t.Fatalf("fires = %v — a refused call must fire nothing", firer.fires)
	}
	// An unknown trigger is 404, before any signature talk.
	if code := doJSON(t, engine, "POST", server.HooksPrefix+"/nope", "").Code; code != http.StatusNotFound {
		t.Fatalf("unknown trigger: %d, want 404", code)
	}
}

func TestTriggerViewsUseSchedulerDeadline(t *testing.T) {
	engine, firer, wf, sess := triggerRig(t)
	next := time.Now().UTC().Truncate(time.Second).Add(17 * time.Minute)
	firer.next = &next
	path := server.APIPrefix + "/triggers"
	body, _ := json.Marshal(map[string]any{"target": "workflow", "workflow_id": wf.ID, "session_id": sess.ID, "kind": "cron", "schedule": "@every 30m", "brief": "go", "enabled": true})
	created := decodeView(t, doJSON(t, engine, "POST", path, string(body)))
	one := path + "/" + created.ID
	updated := decodeView(t, doJSON(t, engine, "PUT", one, string(body), created.Revision))
	fetched := decodeView(t, doJSON(t, engine, "GET", one, ""))
	decodeView(t, doJSON(t, engine, "POST", path, string(body)))
	before := firer.snapshots
	var rows []TriggerView
	if err := json.Unmarshal(doJSON(t, engine, "GET", path, "").Body.Bytes(), &rows); err != nil || len(rows) != 2 {
		t.Fatalf("list = %+v, err = %v", rows, err)
	}
	if got := firer.snapshots - before; got != 1 {
		t.Fatalf("list took %d clock snapshots, want one", got)
	}
	for source, view := range map[string]TriggerView{"create": created, "update": updated, "get": fetched, "first": rows[0], "second": rows[1]} {
		if view.NextFireAt == nil || !view.NextFireAt.Equal(next) {
			t.Errorf("%s: next fire = %v, want scheduler deadline %v", source, view.NextFireAt, next)
		}
	}
}

// A manual fire is the same fire, token-guarded, with an optional payload; a
// disabled trigger is a 409 with the reason.
func TestTriggerFireByHand(t *testing.T) {
	engine, firer, wf, sess := triggerRig(t)
	b, _ := json.Marshal(map[string]any{"target": "workflow", "workflow_id": wf.ID, "session_id": sess.ID, "kind": "cron", "schedule": "@daily", "brief": "go", "enabled": true})
	created := decodeView(t, doJSON(t, engine, "POST", server.APIPrefix+"/triggers", string(b)))
	if w := doJSON(t, engine, "POST", server.APIPrefix+"/triggers/"+created.ID+"/fire", `{"payload":"now please"}`, created.Revision); w.Code != http.StatusCreated {
		t.Fatalf("fire: %d %s", w.Code, w.Body.String())
	}
	if len(firer.fires) != 1 || firer.fires[0] != created.ID+"|now please" {
		t.Fatalf("fires = %v", firer.fires)
	}
	firer.refuse = bridge.ErrTriggerDisabled
	if w := doJSON(t, engine, "POST", server.APIPrefix+"/triggers/"+created.ID+"/fire", "", created.Revision); w.Code != http.StatusConflict {
		t.Fatalf("fire of a disabled trigger: %d, want 409", w.Code)
	}
	// A session paused on an approval refuses the turn: a conflict, with the reason.
	firer.refuse = bridge.ErrSessionAwaitingApproval
	if w := doJSON(t, engine, "POST", server.APIPrefix+"/triggers/"+created.ID+"/fire", "", created.Revision); w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "approval") {
		t.Fatalf("fire on a paused session: %d %s, want 409 naming the approval", w.Code, w.Body.String())
	}
	// Update keeps the kind; delete takes it off the clock.
	b, _ = json.Marshal(map[string]any{"target": "workflow", "workflow_id": wf.ID, "session_id": sess.ID, "kind": "webhook", "brief": "go", "enabled": false})
	if w := doJSON(t, engine, "PUT", server.APIPrefix+"/triggers/"+created.ID, string(b), created.Revision); w.Code != http.StatusBadRequest {
		t.Fatalf("kind change: %d, want 400", w.Code)
	}
	if w := doJSON(t, engine, "DELETE", server.APIPrefix+"/triggers/"+created.ID, "", created.Revision); w.Code != http.StatusNoContent {
		t.Fatalf("delete: %d", w.Code)
	}
	if last := firer.synced[len(firer.synced)-1]; last != created.ID {
		t.Fatalf("delete synced %q, want the trigger re-read (and found gone)", last)
	}
}
