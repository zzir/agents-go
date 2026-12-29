package handler

import (
	"encoding/json"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"

	"github.com/zzir/agents-go/cmd/agents-server/internal/bridge/bridgetest"
	"github.com/zzir/agents-go/cmd/agents-server/internal/protocol"
	"github.com/zzir/agents-go/cmd/agents-server/internal/server"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
	"github.com/zzir/agents-go/cmd/agents-server/internal/testdb"
)

const testWSToken = "t"

// dialWS connects and authenticates one WebSocket client against srv.
func dialWS(t *testing.T, srv *httptest.Server) *websocket.Conn {
	t.Helper()
	url := "ws" + strings.TrimPrefix(srv.URL, "http") + "/ws"
	conn, resp, err := websocket.DefaultDialer.Dial(url, nil)
	if err != nil {
		t.Fatalf("dial ws: %v", err)
	}
	defer resp.Body.Close()
	t.Cleanup(func() { _ = conn.Close() })
	if err := conn.WriteJSON(map[string]string{"type": protocol.EventAuth, "token": testWSToken}); err != nil {
		t.Fatalf("send auth: %v", err)
	}
	var ack protocol.Envelope
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	if err := conn.ReadJSON(&ack); err != nil || ack.Type != protocol.EventAuthOK {
		t.Fatalf("auth ack: type=%q err=%v", ack.Type, err)
	}
	return conn
}

// readUntil reads envelopes until one of the wanted type arrives, failing the
// test on timeout. Other event types are skipped.
func readUntil(t *testing.T, conn *websocket.Conn, typ string) protocol.Envelope {
	t.Helper()
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	for {
		var env protocol.Envelope
		if err := conn.ReadJSON(&env); err != nil {
			t.Fatalf("waiting for %s: %v", typ, err)
		}
		if env.Type == typ {
			return env
		}
	}
}

// Run events are a broadcast bus: a run started by one connection must stream
// to EVERY authenticated connection — a watcher that never sent run.create
// (browser B), including its user prompt via run.started's input — and a
// connection that joins mid-run must be attached with a replay. This is the
// contract that lets two browsers watch the same session live.
func TestRunEventsBroadcastToAllConnections(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := testdb.New(t)
	sessions := store.NewSessionStore(db)
	sess := &store.Session{OwnerID: store.LocalUserID, ID: store.NewID(), Name: "s"}
	if err := sessions.Create(t.Context(), sess); err != nil {
		t.Fatal(err)
	}
	runner := bridgetest.NewRunner(t, db)
	wsh := NewWSHandler(runner, sessions, store.NewPendingApprovalStore(db))
	engine := newTestEngine()
	engine.GET("/ws", server.HandleWSWithAuth(wsh.Handle, testAuthFunc(testWSToken), nil, nil))
	srv := httptest.NewServer(engine)
	t.Cleanup(srv.Close)

	// The auth acknowledgement precedes registration on the broadcast bus.
	join := func(want int) *websocket.Conn {
		t.Helper()
		conn := dialWS(t, srv)
		deadline := time.Now().Add(5 * time.Second)
		for {
			wsh.registry.mu.Lock()
			n := len(wsh.registry.conns)
			wsh.registry.mu.Unlock()
			if n == want {
				return conn
			}
			if time.Now().After(deadline) {
				t.Fatalf("registry holds %d connections, want %d", n, want)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	// run.error can reach a client before finish releases the session.
	waitForExit := func(runID string) {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for slices.Contains(runner.Hub().LiveRunIDs(), runID) {
			if time.Now().After(deadline) {
				t.Fatalf("run %s never left the live set", runID)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	watcher := join(1) // browser B: never sends run.create
	sender := join(2)  // browser A

	// The TLS fixture rejects generation after a valid start.
	api := fakeModelsAPI(t, "test", new(atomic.Int32))
	defer api.Close()
	pv := &store.Provider{OwnerID: sess.OwnerID, Name: "endpoint", BaseURL: api.URL + "/v1", APIKey: "test"}
	if err := runner.Deps.Providers.Create(t.Context(), pv); err != nil {
		t.Fatal(err)
	}
	agent := &store.AgentConfig{OwnerID: sess.OwnerID, Name: "agent", Model: "gpt-test", ProviderID: pv.ID, Behavior: store.BehaviorGroup{Vision: true}}
	if err := runner.Deps.AgentConfigs.Create(t.Context(), agent); err != nil {
		t.Fatal(err)
	}
	bucket := newFakeS3(t)
	storageSettings(t, runner.Deps.Settings, bucket)
	a := &store.Attachment{OwnerID: sess.OwnerID, Key: "images/a.png", Mime: "image/png", Size: 1}
	if err := runner.Deps.Attachments.Create(t.Context(), a); err != nil {
		t.Fatal(err)
	}
	create, _ := json.Marshal(protocol.RunCreate{SessionID: sess.ID, AgentConfigID: agent.ID, Input: "hello from A", InputID: "send-a", AttachmentIDs: []string{a.ID}})
	// A refused start replies only to the sender and identifies the unsent draft.
	if err := runner.WithSessionTreeFenced(t.Context(), sess.ID, func() error {
		if err := sender.WriteJSON(protocol.Envelope{Type: protocol.EventRunCreate, Payload: create}); err != nil {
			return err
		}
		var refused protocol.RunError
		if err := json.Unmarshal(readUntil(t, sender, protocol.EventRunError).Payload, &refused); err != nil {
			return err
		}
		if refused.SessionID != sess.ID || refused.InputID != "send-a" || refused.Code != protocol.CodeSessionBusy {
			t.Fatalf("refusal = %+v", refused)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	if err := sender.WriteJSON(protocol.Envelope{Type: protocol.EventRunCreate, Payload: create}); err != nil {
		t.Fatal(err)
	}

	started := readUntil(t, watcher, protocol.EventRunStarted)
	var sp protocol.RunStarted
	if err := json.Unmarshal(started.Payload, &sp); err != nil {
		t.Fatal(err)
	}
	if sp.SessionID != sess.ID || sp.Input != "hello from A" || sp.InputID != "send-a" {
		t.Fatalf("watcher run.started = %+v, want session %s with the sender's input", sp, sess.ID)
	}
	if len(sp.Attachments) != 1 || sp.Attachments[0].ID != a.ID || sp.Attachments[0].URL != bucket.public.URL+"/"+a.Key {
		t.Fatalf("wrong attachment acknowledgement: %+v", sp.Attachments)
	}
	readUntil(t, watcher, protocol.EventRunError)
	// The sender sees its own run too, via the same broadcast path.
	if got := readUntil(t, sender, protocol.EventRunStarted); string(got.Payload) != string(started.Payload) {
		t.Fatalf("sender and watcher saw different starts: %s vs %s", got.Payload, started.Payload)
	}

	// Joining a still-live run would legitimately replay the first prompt.
	waitForExit(sp.RunID)
	watcher2 := join(3)
	create2, _ := json.Marshal(protocol.RunCreate{SessionID: sess.ID, Input: "second"})
	if err := sender.WriteJSON(protocol.Envelope{Type: protocol.EventRunCreate, Payload: create2}); err != nil {
		t.Fatal(err)
	}
	started2 := readUntil(t, watcher2, protocol.EventRunStarted)
	var sp2 protocol.RunStarted
	_ = json.Unmarshal(started2.Payload, &sp2)
	if sp2.Input != "second" || sp2.InputID != "" {
		t.Fatalf("late-joining watcher got %+v, want the second run", sp2)
	}
	// The mid-run attach itself (register → LiveRunIDs → Subscribe-with-replay)
	// is covered by TestRunHubLiveRunIDs plus the hub's replay contract that
	// the SSE handler already depends on.

	// The broadcast reaches a connection that joined after the run (never
	// attached), not one attached to it (which already carried the event); a
	// connection dialing after the run left the live set is not attached to it.
	readUntil(t, watcher2, protocol.EventRunError)
	waitForExit(sp2.RunID)
	late := join(4)
	upd, _ := json.Marshal(protocol.TaskUpdated{TaskID: "t1", ParentSessionID: sess.ID, Status: "cancelled"})
	runner.OnBroadcast(t.Context(), &protocol.Envelope{Type: protocol.EventTaskUpdated, Payload: upd}, sp2.RunID, sess.ID)
	got := readUntil(t, late, protocol.EventTaskUpdated)
	var tu protocol.TaskUpdated
	_ = json.Unmarshal(got.Payload, &tu)
	if tu.TaskID != "t1" {
		t.Fatalf("late connection got %+v, want the broadcast task update", tu)
	}
	_ = watcher2.SetReadDeadline(time.Now().Add(400 * time.Millisecond))
	for {
		var env protocol.Envelope
		if err := watcher2.ReadJSON(&env); err != nil {
			break // timed out: nothing more — the attached connection was skipped
		}
		if env.Type == protocol.EventTaskUpdated {
			t.Fatal("a connection attached to the run must not hear the broadcast as well")
		}
	}
}
