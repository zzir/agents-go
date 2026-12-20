package handler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/zzir/agents-go/cmd/agents-server/internal/bridge"
	"github.com/zzir/agents-go/cmd/agents-server/internal/bridge/bridgetest"
	"github.com/zzir/agents-go/cmd/agents-server/internal/im/slack"
	"github.com/zzir/agents-go/cmd/agents-server/internal/protocol"
	"github.com/zzir/agents-go/cmd/agents-server/internal/server"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
	"github.com/zzir/agents-go/cmd/agents-server/internal/testdb"
)

type scheduleDestination struct {
	checks int
	err    error
}

func (d *scheduleDestination) ValidateSchedule(_ context.Context, a *store.IMAccount, t *store.IMSchedule) error {
	d.checks++
	if d.err != nil {
		return d.err
	}
	if a.ID != t.AccountID || a.OwnerID != t.OwnerID || t.TargetName != "" {
		return errors.New("untrusted owner or target")
	}
	if t.DM {
		if t.ChannelID != "" || t.UserID != "U1" || t.AllowRelay {
			return errors.New("DM channel supplied by caller")
		}
		t.ChannelID, t.TargetName = "D1", "Alice"
	} else {
		t.TargetName = "#project"
	}
	return nil
}

func TestIMScheduleRoutes(t *testing.T) {
	gin.SetMode(gin.TestMode)
	ctx := t.Context()
	r := bridgetest.NewRunner(t, testdb.New(t))
	st := r.Deps.Stores
	local, err := st.Users.EnsureLocalUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	agent := &store.AgentConfig{OwnerID: local.ID, Name: "S", Memory: store.MemoryGroup{Tools: true}}
	if err := st.AgentConfigs.Create(ctx, agent); err != nil {
		t.Fatal(err)
	}
	a := &store.IMAccount{Name: "Slack app", OwnerID: local.ID, Enabled: true, AgentConfigID: agent.ID, BotToken: "bot-secret", AppToken: "app-secret"}
	if err := st.IM.SaveAccount(ctx, a, SecretMask); err != nil {
		t.Fatal(err)
	}
	a.TeamID, a.AppID, a.BotID, a.BotUserID = "T", "A", "B", "U"
	if err := st.IM.Verify(ctx, a); err != nil {
		t.Fatal(err)
	}
	d := &scheduleDestination{}
	clock := bridge.NewTriggerScheduler(r, st.Triggers)
	defer clock.Stop()
	changed, wakes := 0, 0
	clock.EnableIMSchedules(func(owner, account string) {
		if owner != local.ID || account != a.ID {
			t.Error("wrong owner notification")
		}
		changed++
	}, func(account string) {
		if account != a.ID {
			t.Error("wrong wake target")
		}
		wakes++
	})
	api := Handlers{IMSchedules: NewIMScheduleHandler(st.IM, d, clock), Triggers: NewTriggerHandler(st.Triggers, st.Sessions, st.Workflows, st.AgentConfigs, clock)}
	engine := func(u protocol.UserInfo) *gin.Engine {
		e := gin.New()
		e.Use(func(c *gin.Context) { server.SetCurrentUser(c, u); c.Next() })
		api.Register(e.Group(server.APIPrefix))
		return e
	}
	owner := engine(protocol.UserInfo{ID: local.ID, Role: store.RoleAdmin})
	foreign, member := engine(adminUser), engine(memberUser)
	call := func(e *gin.Engine, method, suffix, body string, status int) string {
		t.Helper()
		w := doJSON(t, e, method, server.APIPrefix+"/triggers/im"+suffix, body)
		if w.Code != status || strings.Contains(w.Body.String(), "secret") {
			t.Fatalf("%s %s got %d, want %d (%s)", method, suffix, w.Code, status, w.Body.String())
		}
		return w.Body.String()
	}
	const rule = `{"id":"fake","owner_id":"fake","name":" Check ","account_id":%q,"schedule":"@hourly","brief":"report","dm":true,"channel_id":"D_other","user_id":"U1","target_name":"spoof","allow_relay":true,"enabled":true,"version":20,"last_tick_at":"2099-01-01T12:00:00Z"}`
	body := fmt.Sprintf(rule, a.ID)
	call(member, "GET", "", "", 403)
	call(member, "POST", "", body, 403)
	call(foreign, "POST", "", body, 404)
	for _, bad := range []string{"null", "{}", strings.Replace(body, "@hourly", "@every 1s", 1), strings.Replace(body, "U1", "", 1), strings.Replace(body, "report", strings.Repeat("x", bridge.FirePayloadLimit+1), 1)} {
		call(owner, "POST", "", bad, 400)
	}
	if d.checks != 0 {
		t.Fatal("contacted Slack before authorization or validation")
	}
	d.err = &slack.Error{Code: "secret"}
	call(owner, "POST", "", body, 400)
	d.err = &slack.Error{Code: "secret", Retryable: true}
	call(owner, "POST", "", body, 503)
	d.err = store.ErrIMAccess
	call(owner, "POST", "", body, 403)
	d.err = nil
	row := call(owner, "POST", "", body, 201)
	var out IMScheduleView
	if err := json.Unmarshal([]byte(row), &out); err != nil || out.IMSchedule == nil || out.OwnerID != local.ID || out.ID == "fake" || out.Name != "Check" || out.ChannelID != "D1" || out.AllowRelay || out.TargetName != "Alice" || out.Version != 1 || !out.LastTickAt.IsZero() || out.NextFireAt == nil {
		t.Fatal("bad creation response", row, err)
	}
	if ordinary := doJSON(t, owner, http.MethodGet, server.APIPrefix+"/triggers", ""); ordinary.Code != 200 || ordinary.Body.String() != "[]" {
		t.Fatal("ordinary triggers leaked schedule", ordinary.Body)
	}
	if list := call(foreign, "GET", "", "", 200); list != "[]" {
		t.Fatal("foreign list", list)
	}
	if list := call(owner, "GET", "", "", 200); !strings.Contains(list, out.ID) || strings.Contains(list, "last_run_") {
		t.Fatal("expected an owned rule without runs", list)
	}
	path := "/" + out.ID
	for _, q := range []struct{ method, suffix string }{{"GET", ""}, {"PUT", ""}, {"DELETE", "?version=1"}, {"GET", "/runs"}, {"POST", "/fire"}} {
		call(foreign, q.method, path+q.suffix, row, 404)
		call(member, q.method, path+q.suffix, row, 403)
	}
	call(owner, "GET", "/bad", "", 404)
	call(owner, "GET", path, "", 200)
	call(owner, "PUT", path, strings.Replace(row, a.ID, store.NewID(), 1), 400)
	call(owner, "DELETE", path+"?version=2", "", 409)
	call(owner, "DELETE", path+"?version=x", "", 400)
	call(owner, "POST", path+"/fire", `{"version":1}`, 400)
	request := fmt.Sprintf(`{"version":1,"request_id":%q,"channel_id":"C_bad","brief":"spoof"}`, store.NewID())
	posted := call(owner, "POST", path+"/fire", request, 200)
	if again := call(owner, "POST", path+"/fire", request, 200); again != posted || wakes != 1 || changed != 2 {
		t.Fatal("duplicated manual fire", again, posted, wakes, changed)
	}
	var run store.IMScheduleRun
	if err := json.Unmarshal([]byte(posted), &run); err != nil || !run.Manual || run.ChannelID != "D1" || run.Brief != "report" || run.Status != "queued" {
		t.Fatal("bad manual fire", run, err)
	}
	call(owner, "GET", path+"/runs?before=not-an-id", "", 400)
	call(owner, "GET", path+"/runs?limit=101", "", 400)
	call(owner, "GET", path+"/runs?limit=0", "", 400)
	call(owner, "GET", path+"/runs?before="+store.NewID(), "", 404)
	if last := call(owner, "GET", path+"/runs?before="+run.ID+"&limit=51", "", 200); last != "[]" {
		t.Fatal("expected empty page", last)
	}
	if err := st.IM.Disable(ctx, a.ID); err != nil {
		t.Fatal(err)
	}
	before := d.checks
	disabled := call(owner, "PUT", path, strings.Replace(row, `"enabled":true`, `"enabled":false`, 1), 200)
	if d.checks != before || strings.Contains(disabled, "next_fire_at") {
		t.Fatal("offline disable failed")
	}
	call(owner, "PUT", path, row, 409)
	if got := call(owner, "POST", path+"/fire", request, 200); !strings.Contains(got, run.ID) {
		t.Fatal("lost original retry")
	}
	call(owner, "POST", path+"/fire", fmt.Sprintf(`{"version":2,"request_id":%q}`, store.NewID()), 409)
	if history := call(owner, "GET", path+"/runs", "", 200); !strings.Contains(history, run.ID) || !strings.Contains(history, `"status":"skipped"`) {
		t.Fatal("missing history", history)
	}
	list := call(owner, "GET", "", "", 200)
	var rules []IMScheduleView
	if err := json.Unmarshal([]byte(list), &rules); err != nil || len(rules) != 1 || rules[0].IMSchedule == nil || rules[0].LastRunStatus != "skipped" || rules[0].LastRunAt == nil || strings.Contains(list, run.ID) {
		t.Fatal("expected just the latest manual run status and time on the disabled rule", list, err)
	}
	call(owner, "DELETE", path+"?version=2", "", 204)
	call(owner, "GET", path+"/runs", "", 404)
	if _, err := st.IM.GetScheduleRun(ctx, run.ID); err != nil || changed != 4 {
		t.Fatal("lost history or notifications", err, changed)
	}
}

func TestIMScheduleChangedUsesOnlyOwner(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := bridgetest.NewRunner(t, testdb.New(t))
	ws := NewWSHandler(r, r.Deps.Sessions, r.Deps.PendingApprovals)
	engine := newTestEngine()
	engine.GET("/ws", server.HandleWSWithAuth(ws.Handle, testAuthFunc(testWSToken), nil, nil))
	srv := httptest.NewServer(engine)
	t.Cleanup(srv.Close)
	conn := dialWS(t, srv)
	deadline := time.Now().Add(5 * time.Second)
	for {
		ws.registry.mu.Lock()
		n := len(ws.registry.conns)
		ws.registry.mu.Unlock()
		if n == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("owner not registered")
		}
		time.Sleep(time.Millisecond)
	}
	ws.IMChanged("", "empty")
	ws.IMChanged(store.NewID(), "foreign")
	ws.IMChanged(store.LocalUserID, "mine")
	env := readUntil(t, conn, protocol.EventIMChanged)
	var data protocol.IMChanged
	if err := json.Unmarshal(env.Payload, &data); err != nil || data.AccountID != "mine" || data.SessionID != "" {
		t.Fatal("unexpected payload", data, err)
	}
}
