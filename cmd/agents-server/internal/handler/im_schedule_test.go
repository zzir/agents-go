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
	if t.RunAt != nil {
		if t.ChannelID != "D1" || t.ThreadTS != "1.000001" || !t.DM || t.UserID != "U2" {
			return errors.New("follow-up destination was not resolved")
		}
		return nil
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

func scheduleAccount(t *testing.T, st *store.Stores) (*store.User, *store.IMAccount) {
	t.Helper()
	ctx := t.Context()
	local, err := st.Users.EnsureLocalUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	agent := &store.AgentConfig{OwnerID: local.ID, Name: "S", Memory: store.MemoryGroup{Tools: true}}
	if err := st.AgentConfigs.Create(ctx, agent); err != nil {
		t.Fatal(err)
	}
	a := &store.IMAccount{Name: "Slack app", OwnerID: local.ID, Enabled: true, AgentConfigID: agent.ID, BotToken: "bot-secret", AppToken: "app-secret"}
	if err := testdb.CreateIMAccount(ctx, st.IM, a, SecretMask); err != nil {
		t.Fatal(err)
	}
	a.TeamID, a.AppID, a.BotID, a.BotUserID = "T", "A", "B", "U"
	if err := st.IM.Verify(ctx, a); err != nil {
		t.Fatal(err)
	}
	return local, a
}

func TestIMScheduleManualRootRequiresReceipt(t *testing.T) {
	ctx := t.Context()
	st := store.NewStores(testdb.New(t))
	local, a := scheduleAccount(t, st)
	def := &store.IMSchedule{OwnerID: local.ID, AccountID: a.ID, Name: "News", Schedule: "@hourly", Brief: "news", Enabled: true, ChannelID: "C1"}
	if err := st.IM.SaveSchedule(ctx, def, a.Version, 50); err != nil {
		t.Fatal(err)
	}
	tick, ok, err := st.IM.EnqueueSchedule(ctx, def, time.Now(), store.NewID(), "im_pause_proactive")
	if err != nil || !ok {
		t.Fatal(tick, err)
	}
	run, err := st.IM.BeginSchedule(ctx, tick)
	if err != nil {
		t.Fatal(err)
	}
	parts := []store.IMOutbound{{Kind: "reply", Text: "daily", Part: 1, Parts: 2}, {Kind: "reply", Text: "news", Part: 2, Parts: 2}}
	if err := st.IM.Settle(ctx, run.ID, "completed", "daily news", parts); err != nil {
		t.Fatal(err)
	}
	posts, err := st.IM.NextPosts(ctx, a.ID)
	if err != nil || len(posts) != 1 || !posts[0].Root {
		t.Fatal(posts, err)
	}
	post := &posts[0]
	if err := st.IM.Sending(ctx, post, a.Version); err != nil {
		t.Fatal(err)
	}
	if err := st.IM.Receipt(ctx, post, "unknown", "", "no receipt", 0); err != nil {
		t.Fatal(err)
	}
	const root = "123.000001"
	checks := 0
	svc := &imTestService{verifyRoot: func(account *store.IMAccount, p *store.IMOutbound, ts string) bool {
		checks++
		return account.ID == a.ID && p.ID == post.ID && p.ChannelID == def.ChannelID && ts == root
	}}
	owner := imEngine(st, svc, protocol.UserInfo{ID: local.ID, Role: store.RoleAdmin})
	path := "/accounts/" + a.ID + "/deliveries/" + post.ID
	decision := func(ts string) string {
		return fmt.Sprintf(`{"action":"posted","posted_ts":%q}`, ts)
	}
	current := post.Version + 1
	imCall(t, imEngine(st, svc, adminUser), http.MethodPost, path, decision(root), 404, imRevision(post.ID, current))
	imCall(t, owner, http.MethodPost, path, decision(root), 409, imRevision(post.ID, post.Version))
	imCall(t, owner, http.MethodPost, path, decision("123.000002"), 409, imRevision(post.ID, current))
	if next, err := st.IM.NextPosts(ctx, a.ID); err != nil || len(next) != 0 || checks != 1 {
		t.Fatal("unverified root released another fragment", next, checks, err)
	}
	imCall(t, owner, http.MethodPost, path, decision(root), 204, imRevision(post.ID, current))
	if next, err := st.IM.NextPosts(ctx, a.ID); err != nil || len(next) != 1 || next[0].ThreadTS != root || next[0].Part != 2 || checks != 2 {
		t.Fatal("wrong destination after confirmation", next, checks, err)
	}
}

func TestIMScheduleRoutes(t *testing.T) {
	gin.SetMode(gin.TestMode)
	ctx := t.Context()
	r := bridgetest.NewRunner(t, testdb.New(t))
	st := r.Deps.Stores
	local, a := scheduleAccount(t, st)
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
	call := func(e *gin.Engine, method, suffix, body string, status int, versions ...string) string {
		t.Helper()
		w := doJSON(t, e, method, server.APIPrefix+"/triggers/im"+suffix, body, versions...)
		if w.Code != status || strings.Contains(w.Body.String(), "secret") {
			t.Fatalf("%s %s got %d, want %d (%s)", method, suffix, w.Code, status, w.Body.String())
		}
		return w.Body.String()
	}
	const rule = `{"name":" Check ","account_id":%q,"schedule":"@hourly","brief":"report","dm":true,"channel_id":"D_other","user_id":"U1","allow_relay":true,"enabled":true}`
	body := fmt.Sprintf(rule, a.ID)
	if got := call(member, "GET", "", "", 200); got != "[]" {
		t.Fatal(got)
	}
	call(member, "POST", "", body, 404)
	call(foreign, "POST", "", body, 404)
	call(owner, "POST", "", strings.Replace(body, "{", `{"digest":true,`, 1), 400)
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
	if err := json.Unmarshal([]byte(row), &out); err != nil || out.IMSchedule == nil || out.OwnerID != local.ID || out.ID == "fake" || out.Name != "Check" || out.ChannelID != "D1" || out.AllowRelay || out.TargetName != "Alice" || out.Revision != imRevision(out.ID, 1) || !out.LastTickAt.IsZero() || out.NextFireAt == nil {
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
		call(member, q.method, path+q.suffix, row, 404)
	}
	call(owner, "GET", "/bad", "", 404)
	call(owner, "GET", path, "", 200)
	call(owner, "PUT", path, strings.Replace(body, a.ID, store.NewID(), 1), 400, out.Revision)
	call(owner, "DELETE", path, "", 409, imRevision(out.ID, 2))
	call(owner, "DELETE", path+"?version=x", "", 400)
	call(owner, "POST", path+"/fire", `{"version":1}`, 400)
	request := fmt.Sprintf(`{"request_id":%q}`, store.NewID())
	posted := call(owner, "POST", path+"/fire", request, 200, out.Revision)
	if again := call(owner, "POST", path+"/fire", request, 200, out.Revision); again != posted || wakes != 1 || changed != 2 {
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
	disabled := call(owner, "PUT", path, strings.Replace(body, `"enabled":true`, `"enabled":false`, 1), 200, out.Revision)
	if d.checks != before || strings.Contains(disabled, "next_fire_at") {
		t.Fatal("offline disable failed")
	}
	call(owner, "PUT", path, body, 409, out.Revision)
	if got := call(owner, "POST", path+"/fire", request, 200, out.Revision); !strings.Contains(got, run.ID) {
		t.Fatal("lost original retry")
	}
	call(owner, "POST", path+"/fire", fmt.Sprintf(`{"request_id":%q}`, store.NewID()), 409, imRevision(out.ID, 2))
	for _, pair := range []struct{ body, revision string }{
		{request, imRevision(out.ID, 2)},
		{fmt.Sprintf(`{"request_id":%q}`, store.NewID()), out.Revision},
	} {
		got := call(owner, "POST", path+"/fire", pair.body, 409, pair.revision)
		if !strings.Contains(got, "revision_conflict") || strings.Contains(got, imRevision(out.ID, 2)) {
			t.Fatalf("stale manual fire: %s", got)
		}
	}
	if history := call(owner, "GET", path+"/runs", "", 200); !strings.Contains(history, run.ID) || !strings.Contains(history, `"status":"skipped"`) {
		t.Fatal("missing history", history)
	}
	list := call(owner, "GET", "", "", 200)
	var rules []IMScheduleView
	if err := json.Unmarshal([]byte(list), &rules); err != nil || len(rules) != 1 || rules[0].IMSchedule == nil || rules[0].LastRunStatus != "skipped" || rules[0].LastRunAt == nil || strings.Contains(list, run.ID) {
		t.Fatal("expected just the latest manual run status and time on the disabled rule", list, err)
	}
	call(owner, "DELETE", path, "", 204, imRevision(out.ID, 2))
	call(owner, "GET", path+"/runs", "", 404)
	if _, err := st.IM.GetScheduleRun(ctx, run.ID); err != nil || changed != 4 {
		t.Fatal("lost history or notifications", err, changed)
	}
}

func TestIMFollowupRoutes(t *testing.T) {
	gin.SetMode(gin.TestMode)
	ctx := t.Context()
	r := bridgetest.NewRunner(t, testdb.New(t))
	st := r.Deps.Stores
	local, a := scheduleAccount(t, st)
	in := &store.IMInbound{AccountID: a.ID, Version: a.Version, EventID: "Ev1", EventType: "message", UserID: "U2", ChannelID: "D1", TS: "1.000001", ThreadTS: "1.000001", DM: true}
	if err := st.IM.Receive(ctx, in); err != nil {
		t.Fatal(err)
	}
	place := &store.IMPlace{AccountID: a.ID, ChannelID: in.ChannelID, UserID: in.UserID, DM: true, Name: "Alice"}
	conv, err := st.IM.Attach(ctx, in, place, "DM topic", "")
	if err != nil {
		t.Fatal(err)
	}
	d := &scheduleDestination{}
	clock := bridge.NewTriggerScheduler(r, st.Triggers)
	defer clock.Stop()
	clock.EnableIMSchedules(func(string, string) {}, func(string) { t.Error("unexpected wake") })
	api := Handlers{IMSchedules: NewIMScheduleHandler(st.IM, d, clock)}
	engine := gin.New()
	user := protocol.UserInfo{ID: local.ID, Role: store.RoleAdmin}
	engine.Use(func(c *gin.Context) { server.SetCurrentUser(c, user); c.Next() })
	api.Register(engine.Group(server.APIPrefix))
	call := func(method, path string, body store.IMSchedule, status int) string {
		t.Helper()
		var input imScheduleInput
		if err := json.Unmarshal([]byte(imJSON(t, body)), &input); err != nil {
			t.Fatal(err)
		}
		data, err := json.Marshal(input)
		if err != nil {
			t.Fatal(err)
		}
		var versions []string
		if method != http.MethodPost {
			versions = []string{imRevision(strings.TrimPrefix(path, "/"), body.Version)}
		}
		w := doJSON(t, engine, method, server.APIPrefix+"/triggers/im"+path, string(data), versions...)
		if w.Code != status {
			t.Fatalf("%s %s got %d, want %d (%s)", method, path, w.Code, status, w.Body.String())
		}
		return w.Body.String()
	}
	at := time.Now().UTC().Add(time.Hour).Truncate(time.Minute).Add(27 * time.Second)
	req := store.IMSchedule{AccountID: a.ID, Name: "CI", Brief: "check status", RunAt: &at, TimeZone: "Asia/Shanghai",
		SessionID: conv.SessionID, SessionGen: conv.SessionGen, Enabled: true, Silent: true, RequestID: store.NewID()}
	user.ID = adminUser.ID
	call("POST", "", req, 404)
	user.ID = local.ID
	if got := doJSON(t, engine, "POST", server.APIPrefix+"/triggers/im", `{"thread_ts":"forged"}`); got.Code != 400 {
		t.Fatal(got.Code)
	}
	for _, change := range []func(*store.IMSchedule){
		func(r *store.IMSchedule) { r.Schedule = "@hourly" },
		func(r *store.IMSchedule) { r.PostToChannel = true },
		func(r *store.IMSchedule) { r.FixedMessage = true },
		func(r *store.IMSchedule) { r.Deadline = &at },

		func(r *store.IMSchedule) { r.ChannelID = in.ChannelID },
		func(r *store.IMSchedule) { r.UserID = "U2" },
		func(r *store.IMSchedule) { r.AllowRelay = true },
		func(r *store.IMSchedule) { r.RequestID = "" },
		func(r *store.IMSchedule) { r.SessionGen = "" },
		func(r *store.IMSchedule) { r.RunAt = nil },
		func(r *store.IMSchedule) { r.Enabled = false },
	} {
		bad := req
		change(&bad)
		call("POST", "", bad, 400)
	}
	bad := req
	bad.SessionGen = "stale"
	call("POST", "", bad, 409)
	if d.checks != 0 {
		t.Fatal("contacted Slack for an invalid follow-up")
	}
	var saved IMScheduleView
	first := call("POST", "", req, 201)
	if err := json.Unmarshal([]byte(first), &saved); err != nil || saved.IMSchedule == nil || saved.ThreadTS != in.TS ||
		saved.UserID != in.UserID || saved.NextFireAt == nil || !saved.NextFireAt.Equal(at) || saved.TimeZone != req.TimeZone || !saved.Silent {
		t.Fatal("invalid follow-up response", first, err)
	}
	d.err = store.ErrIMAccess
	if replay := call("POST", "", req, 201); replay != first || d.checks != 1 {
		t.Fatal("duplicate create was not idempotent", replay)
	}
	if got := doJSON(t, engine, "POST", server.APIPrefix+"/triggers/im", `{"thread_ts":"forged"}`); got.Code != 400 {
		t.Fatal(got.Code)
	}
	for _, change := range []func(*store.IMSchedule){
		func(t *store.IMSchedule) { t.Name = "Changed" },
		func(t *store.IMSchedule) { t.Brief = "Different instructions" },
		func(t *store.IMSchedule) { t.Silent = !t.Silent },
		func(t *store.IMSchedule) { t.TimeZone = "Europe/Paris" },
		func(t *store.IMSchedule) { later := at.Add(time.Second); t.RunAt = &later },
	} {
		changed := req
		change(&changed)
		call("POST", "", changed, 409)
	}
	if d.checks != 1 {
		t.Fatal("changed request key reuse reached Slack")
	}
	d.err = nil
	path := "/" + saved.ID
	call("POST", path+"/fire", req, 409)
	req.RequestID, req.Version = "", 1
	later := at.Add(time.Hour)
	req.RunAt = &later
	edited := call("PUT", path, req, 200)
	if err := json.Unmarshal([]byte(edited), &saved); err != nil || saved.Revision != imRevision(saved.ID, 2) || !saved.RunAt.Equal(later) {
		t.Fatal("invalid reschedule", edited, err)
	}
	call("PUT", path, req, 409)
	call("DELETE", path, req, 409)
	req.Version = 2
	call("DELETE", path, req, 204)
	if row := call("GET", path, req, 200); strings.Contains(row, "next_fire_at") {
		t.Fatal("cancelled follow-up is still active", row)
	}
	if history := call("GET", path+"/runs", req, 200); !strings.Contains(history, `"status":"cancelled"`) {
		t.Fatal("missing cancellation", history)
	}

	fixed := req
	fixed.RequestID, fixed.Version, fixed.Silent, fixed.FixedMessage = store.NewID(), 0, false, true
	var reminder IMScheduleView
	body := call("POST", "", fixed, 201)
	if err := json.Unmarshal([]byte(body), &reminder); err != nil || reminder.IMSchedule == nil || !reminder.FixedMessage || !reminder.RunAt.Equal(later) {
		t.Fatal("fixed mode or seconds lost", body, err)
	}
	fixed.FixedMessage = false
	call("POST", "", fixed, 409)
	fixed.Version = 1
	call("PUT", "/"+reminder.ID, fixed, 400)
	call("DELETE", "/"+reminder.ID, fixed, 204)

	// Only the same unclaimed follow-up can be moved during an outage.
	queued := *saved.IMSchedule
	due := time.Now().UTC().Truncate(time.Minute)
	queued.ID, queued.RequestID, queued.RunAt = "", store.NewID(), &due
	if err := st.IM.SaveSchedule(ctx, &queued, a.Version, 50); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.IM.EnqueueSchedule(ctx, &queued, due, "", "im_pause_proactive"); err != nil {
		t.Fatal(err)
	}
	path, req.Version = "/"+queued.ID, queued.Version
	d.err = store.ErrIMAccess
	call("PUT", path, req, 403)
	d.err = &slack.Error{Code: "invalid_auth", Terminal: true}
	call("PUT", path, req, 503)
	d.err = &slack.Error{Code: "disconnected", Retryable: true}
	create := req
	create.RequestID = store.NewID()
	call("POST", "", create, 503)
	edited = call("PUT", path, req, 200)
	if err := json.Unmarshal([]byte(edited), &saved); err != nil || saved.Revision != imRevision(saved.ID, queued.Version+1) ||
		saved.RequestID != queued.RequestID || saved.NextFireAt == nil || !saved.NextFireAt.Equal(later) {
		t.Fatal("offline reschedule", edited, err)
	}
	call("PUT", path, req, 409)
	if err := st.IM.Disable(ctx, a.ID); err != nil {
		t.Fatal(err)
	}
	if list := call("GET", "", req, 200); !strings.Contains(list, `"last_run_reason":"configuration changed"`) {
		t.Fatal("missing invalidation notice", list)
	}
}

func TestIMFollowupTime(t *testing.T) {
	for _, tc := range []struct {
		when string
		ok   bool
	}{
		{"2026-03-08T02:30:00-05:00", false}, // skipped wall time
		{"2026-03-08T07:30:00Z", true},
		{"2026-11-01T01:30:00-04:00", true}, // both occurrences are valid
		{"2026-11-01T01:30:00-05:00", true},
		{"2026-11-01T01:30:01-05:00", true},
		{"2026-11-01T01:30:01.2-05:00", false},
	} {
		at, err := time.Parse(time.RFC3339, tc.when)
		if err != nil {
			t.Fatal(err)
		}
		err = validateFollowupTime(at, "America/New_York", at.Add(-time.Hour))
		if (err == nil) != tc.ok {
			t.Errorf("%s: %v", tc.when, err)
		}
	}
	now := time.Now().UTC().Truncate(time.Minute)
	for _, zone := range []string{"", "Local", "Not/A_Zone"} {
		if err := validateFollowupTime(now.Add(time.Hour), zone, now); err == nil {
			t.Error("accepted zone", zone)
		}
	}
	if validateFollowupTime(now, "UTC", now) == nil || validateFollowupTime(now.Add(31*24*time.Hour), "UTC", now) == nil {
		t.Fatal("accepted a time outside the scheduling window")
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
