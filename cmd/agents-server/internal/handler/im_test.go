package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	gingzip "github.com/gin-contrib/gzip"
	"github.com/gin-gonic/gin"

	"github.com/zzir/agents-go/cmd/agents-server/internal/protocol"
	"github.com/zzir/agents-go/cmd/agents-server/internal/server"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
	"github.com/zzir/agents-go/cmd/agents-server/internal/testdb"
)

func TestSmallManifestUnderCompressionFloor(t *testing.T) {
	e := gin.New()
	e.Use(gingzip.Gzip(gingzip.DefaultCompression, gingzip.WithMinLength(1024)))
	e.POST("/im/manifest", wrap((&IMHandler{}).Preview))
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPost, "/im/manifest", strings.NewReader(`{"name":"Reviewer","description":"Work"}`))
	r.Header.Set("Accept-Encoding", "gzip")
	e.ServeHTTP(w, r)
	resp := w.Result()
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Encoding") != "" || !json.Valid(w.Body.Bytes()) {
		t.Fatalf("unexpected manifest %d %v", resp.StatusCode, resp.Header)
	}
}

type imTestService struct {
	syncErr        error
	synced, woken  []string
	proposalOwners []string
	verifyVision   func(ownerID, agentID string) (*store.AgentConfig, *store.Provider, error)
	verifyRoot     func(a *store.IMAccount, p *store.IMOutbound, ts string) bool
}

func (s *imTestService) Sync(_ context.Context, id string) error {
	s.synced = append(s.synced, id)
	return s.syncErr
}
func (*imTestService) Status(string) (string, string) { return "disabled", "safe_test_code" }
func (s *imTestService) Wake(id string)               { s.woken = append(s.woken, id) }
func (s *imTestService) MemoryProposalsChanged(ownerID string) {
	s.proposalOwners = append(s.proposalOwners, ownerID)
}
func (*imTestService) FileScope(*store.IMAccount, string) *bool { return nil }
func (*imTestService) VerifyFileReceipt(context.Context, *store.IMAccount, *store.IMOutbound, string) bool {
	return false
}
func (s *imTestService) VerifyRootReceipt(_ context.Context, a *store.IMAccount, p *store.IMOutbound, ts string) bool {
	return s.verifyRoot != nil && s.verifyRoot(a, p, ts)
}
func (s *imTestService) VerifyIMVision(_ context.Context, ownerID, agentID string) (*store.AgentConfig, *store.Provider, error) {
	if s.verifyVision != nil {
		return s.verifyVision(ownerID, agentID)
	}
	return nil, nil, store.ErrIMAccess
}

func imEngine(st *store.Stores, svc IMService, user protocol.UserInfo) *gin.Engine {
	gin.SetMode(gin.TestMode)
	e := gin.New()
	e.Use(func(c *gin.Context) { server.SetCurrentUser(c, user); c.Next() })
	Handlers{Authz: AuthzDeps{Sessions: st.Sessions}, IM: NewIMHandler(st, svc, false)}.Register(e.Group(server.APIPrefix))
	return e
}

func imCall(t *testing.T, e *gin.Engine, method, path, body string, want int, reviews ...string) string {
	t.Helper()
	w := doJSON(t, e, method, server.APIPrefix+"/im"+path, body, reviews...)
	if w.Code != want {
		t.Fatalf("%s %s got %d, want %d (%s)", method, path, w.Code, want, w.Body.String())
	}
	if strings.Contains(w.Body.String(), "secret") {
		t.Fatal("response included a credential or internal payload")
	}
	return w.Body.String()
}

func TestIMEmoji(t *testing.T) {
	st := store.NewStores(testdb.New(t))
	svc := &imTestService{}
	imCall(t, imEngine(st, svc, memberUser), http.MethodGet, "/emoji", "", http.StatusOK)
	res := doJSON(t, imEngine(st, svc, adminUser), http.MethodGet, server.APIPrefix+"/im/emoji", "")
	var codes map[string]string
	if res.Code != http.StatusOK || res.Header().Get("Cache-Control") == "" || json.Unmarshal(res.Body.Bytes(), &codes) != nil ||
		codes[":crescent_moon:"] != "🌙" || codes[":+1:"]+codes[":skin-tone-3:"] != "👍🏼" ||
		codes[":thumbsup:"] != "👍" || codes[":zzz_custom:"] != "" {
		t.Fatal("expected a cacheable dictionary of common emoji", res.Code)
	}
}

func imJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func imDraft(t *testing.T, st *store.Stores, e *gin.Engine, owner, name, description, agentID string) IMAccount {
	t.Helper()
	ctx := t.Context()
	if agentID == "" {
		ac := &store.AgentConfig{Name: "Math", OwnerID: owner, Memory: store.MemoryGroup{Tools: true}}
		if err := st.AgentConfigs.Create(ctx, ac); err != nil {
			t.Fatal(err)
		}
		agentID = ac.ID
	}
	d := &store.IMDefinition{Name: name, OwnerID: owner, Description: description, AgentConfigID: agentID}
	if err := st.IM.CreateDefinition(ctx, d); err != nil {
		t.Fatal(err)
	}
	data := imJSON(t, NewIMConnection{Name: name, DefinitionID: d.ID, DefinitionRevision: d.Revision})
	body := imCall(t, e, http.MethodPost, "/accounts", data, 201)
	var row IMAccount
	if err := json.Unmarshal([]byte(body), &row); err != nil || row.IMSettings == nil || row.DefinitionID != d.ID || row.DefinitionRevision != d.Revision || row.Enabled || row.AppToken != "" || row.BotToken != "" || len(row.Members) != 0 {
		t.Fatal("unexpected connection", err, body)
	}
	return row
}

func TestIMAccountOwnerAndEmergencyStop(t *testing.T) {
	ctx := t.Context()
	st := store.NewStores(testdb.New(t))
	local, err := st.Users.EnsureLocalUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	svc := &imTestService{}
	owner := imEngine(st, svc, protocol.UserInfo{ID: local.ID, Role: store.RoleAdmin})
	foreign := imEngine(st, svc, adminUser)
	member := imEngine(st, svc, memberUser)
	const draft = `{"name":"Private bot","description":"Workspace notes","owner_id":"fake","bot_token":"xoxb-secret","app_token":"xapp-secret","team_id":"T2","verified":true,"members":["U1"]}`
	imCall(t, member, http.MethodPost, "/accounts", draft, 400)
	imCall(t, member, http.MethodGet, "/accounts", "", 200)
	imCall(t, member, http.MethodPost, "/manifest", draft, 400)
	imCall(t, owner, http.MethodPost, "/accounts", `{"name":"invalid","enabled":true}`, 400)
	imCall(t, owner, http.MethodPost, "/manifest", `{"name":"invalid"}`, 400)
	imCall(t, owner, http.MethodPost, "/accounts", `{"name":"invalid","response_mode":"other"}`, 400)
	imCall(t, owner, http.MethodPost, "/accounts", `{"name":"invalid","response_mode":"active"}`, 400)
	imCall(t, owner, http.MethodPost, "/accounts", draft, 400)
	row := imDraft(t, st, owner, local.ID, "Private bot", "Workspace notes", "")
	if row.IMSettings == nil || !row.Owned || row.OwnerID != local.ID || row.ID == "" || row.Revision != imRevision(row.ID, 1) || row.Verified || row.TeamID != "" ||
		row.Access != "listed" || row.ResponseMode != "passive" || row.Concurrency != 4 || row.Channels == nil {
		t.Fatal("unexpected account", row)
	}
	path := "/accounts/" + row.ID
	row.BotToken, row.AppToken, row.Members = "xoxb-secret", "xapp-secret", []string{"U1"}
	row.GuardrailContact = "U2 U3"
	imUpdate(t, owner, path, imJSON(t, row), 400)
	row.GuardrailContact = " U2 "
	v := imUpdate(t, owner, path, imJSON(t, row), 200)
	if !strings.Contains(v, `"guardrail_contact":"U2"`) {
		t.Fatal("missing guardrail contact")
	}
	if strings.Count(v, SecretMask) != 2 {
		t.Fatal("missing credential masks")
	}
	if got := imCall(t, owner, http.MethodGet, path, "", 200); got != v {
		t.Fatalf("inconsistent view: %s", got)
	}
	manifest := imCall(t, owner, http.MethodGet, path+"/manifest", "", 200)
	const manifestDraft = `{"name":"Private bot","description":"Workspace notes"}`
	if preview := imCall(t, owner, http.MethodPost, "/manifest", manifestDraft, 200); preview != manifest || !strings.Contains(preview, "Private bot") {
		t.Error("draft and saved manifests differ")
	}
	if got := imCall(t, owner, http.MethodGet, path+"/deliveries", "", 200); got != "[]" {
		t.Fatalf("empty deliveries: %s", got)
	}
	imCall(t, owner, http.MethodPut, path, strings.Replace(v, `"response_mode":"passive"`, `"response_mode":"active"`, 1), 400)
	updated := imUpdate(t, owner, path, v, 200)
	if !strings.Contains(updated, `"response_mode":"passive"`) || !strings.Contains(manifest, "message.channels") || !strings.Contains(manifest, "message.groups") {
		t.Fatal("missing response policy or channel subscriptions")
	}
	stored, err := st.IM.GetAccount(ctx, row.ID)
	if err != nil || stored.Version != 3 || stored.ResponseMode != "passive" || stored.BotToken != "xoxb-secret" || stored.AppToken != "xapp-secret" {
		t.Fatal("mask round trip lost the original credentials", err)
	}
	if stored.GuardrailContact != "U2" || stored.DMApprover != "" || len(stored.Approvers) != 0 {
		t.Fatal("wrong contact or unexpected approval rights")
	}
	imUpdate(t, owner, path, v, 409)
	for _, suffix := range []string{"", "/manifest", "/deliveries"} {
		imCall(t, foreign, http.MethodGet, path+suffix, "", 404)
	}
	imUpdate(t, foreign, path, updated, 404)
	imCall(t, foreign, http.MethodDelete, path, "", 404, imRevision(row.ID, 3))
	imCall(t, member, http.MethodPost, path+"/disable", "", 404, imRevision(row.ID, 3))
	redacted := imCall(t, foreign, http.MethodGet, "/accounts", "", 200)
	var result struct {
		Accounts            []map[string]any
		Awaiting, Uncertain int
	}
	if err := json.Unmarshal([]byte(redacted), &result); err != nil || len(result.Accounts) != 1 {
		t.Fatal("overview", redacted)
	}
	r := result.Accounts[0]
	if len(r) != 5 || r["id"] != row.ID || r["owned"] != false || r["revision"] != imRevision(row.ID, 3) || r["enabled"] != false || r["status"] != "disabled" {
		t.Fatal("unexpected foreign projection", redacted)
	}
	imCall(t, foreign, http.MethodPost, path+"/disable", "", 404, imRevision(row.ID, 3))
	if got := imCall(t, member, http.MethodGet, "/accounts", "", 200); strings.Contains(got, row.ID) {
		t.Fatal("member listed another installation")
	}
	imCall(t, owner, http.MethodPost, path+"/disable", "", 204, imRevision(row.ID, 3))
	if len(svc.synced) != 3 || svc.synced[2] != row.ID {
		t.Fatal("missed synchronization", svc.synced)
	}
	imCall(t, owner, http.MethodDelete, path, "", 409, imRevision(row.ID, 3))
	imCall(t, owner, http.MethodDelete, path, "", 204, imRevision(row.ID, 4))
	imCall(t, owner, http.MethodGet, path, "", 404)
}

func TestIMMemberInstallation(t *testing.T) {
	ctx := t.Context()
	st := store.NewStores(testdb.New(t))
	u, err := st.Users.ResolveOAuthLogin(ctx, store.OAuthIdentity{Provider: "google", Subject: "member", Email: "member@example.test"}, "admin@example.test")
	if err != nil {
		t.Fatal(err)
	}
	svc := &imTestService{}
	member := imEngine(st, svc, protocol.UserInfo{ID: u.ID, Role: store.RoleMember})
	administrator, err := st.Users.ResolveOAuthLogin(ctx, store.OAuthIdentity{Provider: "google", Subject: "admin", Email: "admin@example.test"}, "admin@example.test")
	if err != nil {
		t.Fatal(err)
	}
	admin := imEngine(st, svc, protocol.UserInfo{ID: administrator.ID, Role: administrator.Role})
	row := imDraft(t, st, member, u.ID, "Private bot", "Answers", "")
	path := "/accounts/" + row.ID
	imCall(t, member, http.MethodGet, path, "", 200)
	request := imJSON(t, IMIntervention{ID: row.ID, Action: "suspend", Reason: "offboarding"})
	imCall(t, member, http.MethodPost, "/intervention", request, 403, row.Revision)
	stale := imEngine(st, svc, protocol.UserInfo{ID: u.ID, Role: store.RoleAdmin})
	imCall(t, stale, http.MethodPost, "/intervention", request, 403, row.Revision)
	imCall(t, admin, http.MethodPost, "/intervention", request, 204, row.Revision)
	imCall(t, admin, http.MethodPost, "/intervention", request, 409, row.Revision)
	imCall(t, admin, http.MethodGet, path, "", 404)
	imCall(t, admin, http.MethodPost, "/intervention", strings.Replace(request, "suspend", "lift", 1), 204, row.Revision)
	imCall(t, member, http.MethodDelete, path, "", 204, imRevision(row.ID, 2))
}

func TestIMApplyReviewedDefinition(t *testing.T) {
	ctx := t.Context()
	st := store.NewStores(testdb.New(t))
	u, err := st.Users.EnsureLocalUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	svc := &imTestService{}
	owner := imEngine(st, svc, protocol.UserInfo{ID: u.ID, Role: store.RoleAdmin})
	row := imDraft(t, st, owner, u.ID, "Calculator", "Compute totals", "")
	d, err := st.IM.Definitions().Get(ctx, row.DefinitionID)
	if err != nil {
		t.Fatal(err)
	}
	d.ResponseMode = "active"
	if err := st.IM.UpdateDefinition(ctx, d); err != nil {
		t.Fatal(err)
	}
	path := "/accounts/" + row.ID + "/apply-definition"
	req := imJSON(t, IMDefinitionRevision{DefinitionRevision: d.Revision})
	imCall(t, imEngine(st, svc, adminUser), "POST", path, req, 404, row.Revision)
	imCall(t, imEngine(st, svc, memberUser), "POST", path, req, 404, row.Revision)
	imCall(t, owner, "POST", path, strings.TrimSuffix(req, "}")+`,"enabled":true}`, 400, row.Revision)
	if len(svc.synced) != 0 {
		t.Fatal("unauthorized synchronization")
	}
	saved := imCall(t, owner, "POST", path, req, 200, row.Revision)
	imCall(t, owner, "POST", path, req, 409, row.Revision)
	var result IMAccount
	if json.Unmarshal([]byte(saved), &result) != nil || result.IMSettings == nil || result.Enabled || result.ResponseMode != "active" || result.DefinitionRevision != d.Revision || len(svc.synced) != 1 || svc.synced[0] != row.ID {
		t.Fatal("bad revision", saved)
	}
}

func imHistoryFixture(t *testing.T) (*store.Stores, *store.IMAccount, *store.IMPlace, *store.IMRun) {
	t.Helper()
	return attachIMHistory(t, store.NewStores(testdb.New(t)))
}

func attachIMHistory(tb testing.TB, st *store.Stores) (*store.Stores, *store.IMAccount, *store.IMPlace, *store.IMRun) {
	tb.Helper()
	ctx := tb.Context()
	local, err := st.Users.EnsureLocalUser(ctx)
	if err != nil {
		tb.Fatal(err)
	}
	ac := &store.AgentConfig{ID: store.NewID(), Name: "a", Scope: store.ScopePrivate, OwnerID: local.ID, Memory: store.MemoryGroup{Tools: true}}
	if err := st.AgentConfigs.Create(ctx, ac); err != nil {
		tb.Fatal(err)
	}
	a := &store.IMAccount{OwnerID: local.ID, Name: "team", AgentConfigID: ac.ID, BotToken: "xoxb-secret", AppToken: "xapp-secret", Enabled: true, Members: store.StringList{"U2"}}
	if err := testdb.CreateIMAccount(ctx, st.IM, a, SecretMask); err != nil {
		tb.Fatal(err)
	}
	a.TeamID, a.AppID, a.BotID, a.BotUserID = "T1", "A1", "B1", "U1"
	if err := st.IM.Verify(ctx, a); err != nil {
		tb.Fatal(err)
	}
	in := &store.IMInbound{AccountID: a.ID, Version: a.Version, EventID: "Ev1", EventType: "message", UserID: "U2", ChannelID: "D1", TS: "1.000001", ThreadTS: "1.000001", DM: true}
	if err := st.IM.Receive(ctx, in); err != nil {
		tb.Fatal(err)
	}
	place := &store.IMPlace{AccountID: a.ID, ChannelID: in.ChannelID, UserID: in.UserID, DM: true, Name: "DM name"}
	conv, err := st.IM.Attach(ctx, in, place, "DM topic", "")
	if err != nil {
		tb.Fatal(err)
	}
	run := &store.IMRun{ID: store.NewID(), SessionID: conv.SessionID, SessionGen: conv.SessionGen, PlaceID: place.ID, AccountID: a.ID, Version: a.Version, AgentConfigID: ac.ID,
		InboundID: in.ID, Source: "slack", Destination: "thread", Initiator: in.UserID, ChannelID: in.ChannelID, ThreadTS: in.ThreadTS, Original: "owner-only body"}
	if err := st.IM.Claim(ctx, run); err != nil {
		tb.Fatal(err)
	}
	return st, a, place, run
}

// Measure a chat refresh through the owner route, including SQL and JSON.
func BenchmarkIMHistoryPage(b *testing.B) {
	db := testdb.New(b)
	st, account, _, current := attachIMHistory(b, store.NewStores(db))
	owner := imEngine(st, &imTestService{}, protocol.UserInfo{ID: account.OwnerID, Role: store.RoleAdmin})
	var runs []store.IMRun
	var posts []store.IMOutbound
	var ids []string
	for i := range 1000 {
		r := *current
		r.ID, r.InboundID = store.NewID(), store.NewID()
		r.CreatedAt = current.CreatedAt.Add(-time.Duration(i+1) * time.Minute)
		r.Status, r.Input, r.Result = "completed", "[Alice] Update please", strings.Repeat("answer ", 80)
		runs = append(runs, r)
		posts = append(posts, store.IMOutbound{ID: store.NewID(), AccountID: account.ID, SessionID: r.SessionID,
			RunID: r.ID, ChannelID: r.ChannelID, ThreadTS: r.ThreadTS, UserID: r.Initiator,
			Kind: "reply", Part: 1, Parts: 1, Status: "posted", Text: r.Result, CreatedAt: r.CreatedAt})
		if i < 50 {
			ids = append(ids, r.ID)
		}
	}
	if _, err := db.NewInsert().Model(&runs).Exec(b.Context()); err != nil {
		b.Fatal(err)
	}
	if _, err := db.NewInsert().Model(&posts).Exec(b.Context()); err != nil {
		b.Fatal(err)
	}
	url := server.APIPrefix + "/im/sessions/" + current.SessionID + "?run_ids=" + strings.Join(ids, ",")
	b.ReportAllocs()
	var size int
	for b.Loop() {
		w := httptest.NewRecorder()
		owner.ServeHTTP(w, httptest.NewRequest(http.MethodGet, url, nil))
		if w.Code != http.StatusOK {
			b.Fatal(w.Code, w.Body.String())
		}
		size = w.Body.Len()
	}
	b.ReportMetric(float64(size), "json-B/op")
}

func TestIMSessionHistoryReplyAndFollowup(t *testing.T) {
	ctx := t.Context()
	st, account, _, run := imHistoryFixture(t)
	owner := imEngine(st, &imTestService{}, protocol.UserInfo{ID: account.OwnerID, Role: store.RoleAdmin})
	path := "/sessions/" + run.SessionID
	read := func() IMHistory {
		t.Helper()
		var history IMHistory
		body := imCall(t, owner, http.MethodGet, path, "", 200)
		if err := json.Unmarshal([]byte(body), &history); err != nil {
			t.Fatal(err)
		}
		return history
	}
	if h := read(); len(h.Replies) != 0 || len(h.Followups) != 0 {
		t.Fatal("unexpected result before scheduling")
	}
	plan, err := st.IM.FollowupTarget(ctx, account.OwnerID, run.SessionID)
	if err != nil {
		t.Fatal(err)
	}
	at := time.Now().UTC().Add(time.Hour).Truncate(time.Second)
	plan.Name, plan.Brief, plan.Enabled, plan.FixedMessage = "Reminder", "Stand up", true, true
	plan.RunAt, plan.TimeZone = &at, "Asia/Shanghai"
	if err := st.IM.SaveRequestedFollowup(ctx, run, plan); err != nil {
		t.Fatal(err)
	}
	if h := read(); len(h.Replies) != 0 || h.Followups[run.ID].Status != "scheduled" {
		t.Fatal("a scheduled reminder is independent of a reply", h)
	}
	const answer = "**Scheduled** in this thread."
	if err := st.IM.Settle(ctx, run.ID, "completed", answer, []store.IMOutbound{{Kind: "reply", Text: "secret transport text"}}); err != nil {
		t.Fatal(err)
	}
	imCall(t, imEngine(st, &imTestService{}, adminUser), http.MethodGet, path, "", 404)
	h := read()
	if h.Replies[run.ID].Text != answer || len(h.Deliveries) != 1 || h.Deliveries[0].Status != "pending" {
		t.Fatal("missing checked reply before delivery", h)
	}
	posts, err := st.IM.NextPosts(ctx, account.ID)
	if err != nil || len(posts) != 1 {
		t.Fatal(err, posts)
	}
	if err := st.IM.Sending(ctx, &posts[0], account.Version); err != nil {
		t.Fatal(err)
	}
	if err := st.IM.Receipt(ctx, &posts[0], "posted", "2.000001", "", 0); err != nil {
		t.Fatal(err)
	}
	h = read()
	f := h.Followups[run.ID]
	if h.Replies[run.ID].Text != answer || len(h.Deliveries) != 1 || h.Deliveries[0].Status != "posted" ||
		f.Status != "scheduled" || !f.RunAt.Equal(at) || f.TimeZone != plan.TimeZone || f.Message != plan.Brief {
		t.Fatal("wrong reply or schedule after reloading delivery", h)
	}
	if list := imCall(t, owner, http.MethodGet, "/accounts/"+account.ID+"/deliveries", "", 200); strings.Contains(list, answer) {
		t.Fatal("account delivery list exposed a reply")
	}
	path += "?run_ids="
	for _, ids := range []string{"", store.NewID()} {
		scoped := path + ids
		var empty IMHistory
		if err := json.Unmarshal([]byte(imCall(t, owner, "GET", scoped, "", 200)), &empty); err != nil ||
			empty.Summary == nil || empty.Summary.Status != "completed" || empty.Place == nil ||
			len(empty.Runs)+len(empty.Replies)+len(empty.Followups)+len(empty.Deliveries) != 0 {
			t.Fatalf("out-of-page data: %+v, %v", empty, err)
		}
	}
	imCall(t, owner, "GET", path+"invalid", "", 400)
	imCall(t, owner, "GET", path+strings.Repeat(run.ID+",", 100)+run.ID, "", 400)
	path += store.NewID() + "," + run.ID
	if page := read(); len(page.Runs) != 1 || len(page.Deliveries) != 1 || page.Replies[run.ID].Text != answer || page.Followups[run.ID] != f {
		t.Fatal("missing visible reply or receipt", page)
	}
}

func TestIMSessionHistoryAndDeliveryResolution(t *testing.T) {
	ctx := t.Context()
	st, a, place, run := imHistoryFixture(t)
	if err := st.IM.Settle(ctx, run.ID, "completed", "secret result", []store.IMOutbound{{Kind: "answer", Text: "secret output", StopToken: "secret button"}}); err != nil {
		t.Fatal(err)
	}
	posts, err := st.IM.NextPosts(ctx, a.ID)
	if err != nil || len(posts) != 1 {
		t.Fatal("posts", err)
	}
	post := &posts[0]
	if err := st.IM.Sending(ctx, post, a.Version); err != nil {
		t.Fatal(err)
	}
	if err := st.IM.Receipt(ctx, post, "unknown", "", "no_receipt", 0); err != nil {
		t.Fatal(err)
	}
	svc := &imTestService{}
	owner := imEngine(st, svc, protocol.UserInfo{ID: a.OwnerID, Role: store.RoleAdmin})
	foreign := imEngine(st, svc, adminUser)
	history := "/sessions/" + run.SessionID
	imCall(t, foreign, http.MethodGet, history, "", 404)
	if foreignOverview := imCall(t, foreign, http.MethodGet, "/accounts", "", 200); strings.Contains(foreignOverview, "owner-only") || !strings.Contains(foreignOverview, `"uncertain":0`) {
		t.Fatal(foreignOverview)
	}
	body := imCall(t, owner, http.MethodGet, history, "", 200)
	var h IMHistory
	if err := json.Unmarshal([]byte(body), &h); err != nil || h.Place == nil || h.Place.ID != place.ID || h.Conversation == nil || h.Conversation.ThreadTS != run.ThreadTS ||
		len(h.Runs) != 1 || h.Runs[0].Original != run.Original || len(h.Deliveries) != 1 || h.Deliveries[0].Status != "unknown" {
		t.Fatal("history", body)
	}
	if h.Deliveries[0].DM || h.Deliveries[0].TargetName != "" {
		t.Fatal("session history already includes the place", body)
	}
	var summary IMHistory
	if err := json.Unmarshal([]byte(imCall(t, owner, "GET", history+"?run_ids=", "", 200)), &summary); err != nil ||
		summary.Summary == nil || !summary.Summary.Unknown || len(summary.Deliveries) != 0 {
		t.Fatal("unconfirmed delivery disappeared from the session banner", summary, err)
	}
	deliveries := "/accounts/" + a.ID + "/deliveries"
	imCall(t, foreign, http.MethodGet, deliveries, "", 404)
	list := imCall(t, owner, http.MethodGet, deliveries, "", 200)
	var rows []store.IMOutbound
	if err := json.Unmarshal([]byte(list), &rows); err != nil || len(rows) != 1 || !rows[0].DM || rows[0].TargetName != place.Name || rows[0].ChannelID != place.ChannelID {
		t.Fatal("missing delivery destination", list, err)
	}
	path := deliveries + "/" + post.ID
	decision := `{"action":"posted","posted_ts":"2.000001"}`
	imCall(t, foreign, http.MethodPost, path, decision, 404, h.Deliveries[0].Revision)
	imCall(t, owner, http.MethodPost, path, strings.Replace(decision, "2.000001", "abc", 1), 400, h.Deliveries[0].Revision)
	imCall(t, owner, http.MethodPost, path, decision, 204, h.Deliveries[0].Revision)
	imCall(t, owner, http.MethodPost, path, decision, 409, h.Deliveries[0].Revision)
	if len(svc.woken) != 1 || svc.woken[0] != a.ID {
		t.Fatal("missed delivery wakeup")
	}
	if after := imCall(t, owner, http.MethodGet, history, "", 200); !strings.Contains(after, `"posted_ts":"2.000001"`) {
		t.Fatal("resolution missing", after)
	}
	imCall(t, owner, http.MethodPost, "/accounts/"+a.ID+"/disable", "", 204, imRevision(a.ID, 2))
	imCall(t, owner, http.MethodDelete, "/accounts/"+a.ID, "", 204, imRevision(a.ID, 3))
	imCall(t, owner, http.MethodGet, history, "", 404)
}

func TestIMFileReplyOptIn(t *testing.T) {
	st := store.NewStores(testdb.New(t))
	local, err := st.Users.EnsureLocalUser(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	owner := imEngine(st, &imTestService{}, protocol.UserInfo{ID: local.ID, Role: store.RoleAdmin})
	row := imDraft(t, st, owner, local.ID, "Reports", "Markdown reports", "")
	row.FileReplies = true
	body := imUpdate(t, owner, "/accounts/"+row.ID, imJSON(t, row), 200)
	var saved IMAccount
	if err := json.Unmarshal([]byte(body), &saved); err != nil || !saved.FileReplies || saved.CanUpload != nil {
		t.Fatal(err, body)
	}
	path := "/accounts/" + saved.ID
	manifest := imCall(t, owner, http.MethodGet, path+"/manifest", "", 200)
	const manifestDraft = `{"name":"Reports","description":"Markdown reports","file_replies":true}`
	if preview := imCall(t, owner, http.MethodPost, "/manifest", manifestDraft, 200); preview != manifest || !strings.Contains(preview, "files:write") || strings.Contains(preview, "files:read") {
		t.Fatal(preview)
	}
	saved.FileReplies = false
	update, _ := json.Marshal(saved)
	imUpdate(t, owner, path, string(update), 200)
	if strings.Contains(imCall(t, owner, http.MethodGet, path+"/manifest", "", 200), "files:") {
		t.Fatal("disabled feature requested file permissions")
	}
}

func TestIMImageReadingConsentAndBinding(t *testing.T) {
	ctx := t.Context()
	st := store.NewStores(testdb.New(t))
	local, err := st.Users.EnsureLocalUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	pv := &store.Provider{OwnerID: local.ID, Scope: store.ScopePrivate, Name: "Vision provider", APIKey: "secret"}
	if err := st.Providers.Create(ctx, pv); err != nil {
		t.Fatal(err)
	}
	ac := &store.AgentConfig{
		ID: store.NewID(), Name: "Scout", OwnerID: local.ID, Scope: store.ScopePrivate,
		ProviderID: pv.ID, Model: "vision-1", Memory: store.MemoryGroup{Tools: true}, Behavior: store.BehaviorGroup{Vision: true},
	}
	if err := st.AgentConfigs.Create(ctx, ac); err != nil {
		t.Fatal(err)
	}
	calls := 0
	probeOK := false
	svc := &imTestService{verifyVision: func(ownerID, agentID string) (*store.AgentConfig, *store.Provider, error) {
		calls++
		if ownerID != local.ID || agentID != ac.ID {
			t.Fatal("probe used a different owner or agent")
		}
		if !probeOK {
			return nil, nil, store.ErrIMAccess
		}
		return ac, pv, nil
	}}
	owner := imEngine(st, svc, protocol.UserInfo{ID: local.ID, Role: store.RoleAdmin})
	foreign := imEngine(st, svc, adminUser)
	body := func(a IMAccount) string {
		t.Helper()
		data, err := json.Marshal(a)
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	account := func(data string) IMAccount {
		t.Helper()
		var a IMAccount
		if err := json.Unmarshal([]byte(data), &a); err != nil || a.IMSettings == nil || a.BotToken != SecretMask || a.AppToken != SecretMask {
			t.Fatal("expected owner settings with masked tokens", err)
		}
		return a
	}
	draft := IMAccount{Enabled: true, IMSettings: &IMSettings{
		Name: "Scout", Description: "Check images", AgentConfigID: ac.ID, BotToken: "xoxb-secret", AppToken: "xapp-secret",
		ImageReading: true, ImageModel: ac.Model, ImageProvider: pv.Name, VisionVerified: true,
	}}
	// Preview is independent of verification and never grants the write scope.
	preview := imCall(t, owner, http.MethodPost, "/manifest", `{"name":"Scout","description":"Check images","image_reading":true}`, 200)
	if !strings.Contains(preview, "files:read") || strings.Contains(preview, "files:write") {
		t.Fatal("wrong image manifest scopes", preview)
	}
	imCall(t, owner, http.MethodPost, "/accounts", body(draft), 400)
	draft = imDraft(t, st, owner, local.ID, "Scout", "Check images", ac.ID)
	draft.BotToken, draft.AppToken, draft.Enabled = "xoxb-secret", "xapp-secret", true
	path := "/accounts/" + draft.ID
	saved := account(imUpdate(t, owner, path, body(draft), 200))
	if saved.VisionVerified || saved.ImageModel != ac.Model || saved.ImageProvider != pv.Name {
		t.Fatal("expected the current unverified target")
	}
	saved.ImageReading, saved.VisionVerified = true, true
	imUpdate(t, owner, path, body(saved), 400)
	saved.VerifyImageModel = true
	imUpdate(t, foreign, path, body(saved), 404)
	saved.ImageModel = "other model"
	imUpdate(t, owner, path, body(saved), 409)
	saved.ImageModel, saved.ImageProvider = ac.Model, "other provider"
	imUpdate(t, owner, path, body(saved), 409)
	if calls != 0 {
		t.Fatal("a preview, missing consent or a mismatched target started a probe")
	}
	saved.ImageProvider = pv.Name
	imUpdate(t, owner, path, body(saved), 400)
	if unchanged := account(imCall(t, owner, http.MethodGet, path, "", 200)); unchanged.ImageReading || unchanged.Revision != saved.Revision || calls != 1 {
		t.Fatal("a failed verification changed the connection")
	}
	probeOK = true
	verified := account(imUpdate(t, owner, path, body(saved), 200))
	if !verified.ImageReading || !verified.VisionVerified || verified.VerifyImageModel || calls != 2 {
		t.Fatal("verification result or transient consent was not handled correctly")
	}
	if got := imCall(t, owner, http.MethodGet, path+"/manifest", "", 200); got != preview {
		t.Fatal("saved manifest differs from preview")
	}
	imUpdate(t, owner, path, body(saved), 409)
	verified.FileReplies = true
	verified = account(imUpdate(t, owner, path, body(verified), 200))
	if both := imCall(t, owner, http.MethodGet, path+"/manifest", "", 200); !strings.Contains(both, "files:read") || !strings.Contains(both, "files:write") {
		t.Fatal("read and write options should compose")
	}
	if calls != 2 || !verified.VisionVerified {
		t.Fatal("a stale request or unrelated edit started a probe or lost verification")
	}
	// Changing the underlying agent invalidates the binding. A replay of the
	// previous check cannot silently authorize the replacement model.
	ac.Model = "vision-2"
	if err := st.AgentConfigs.Update(ctx, ac.ID, ac, nil); err != nil {
		t.Fatal(err)
	}
	stale := account(imCall(t, owner, http.MethodGet, path, "", 200))
	if !stale.ImageReading || stale.VisionVerified || stale.ImageModel != ac.Model {
		t.Fatal("expected an unverified replacement model")
	}
	imUpdate(t, owner, path, body(stale), 400)
	verified.VerifyImageModel = true
	imUpdate(t, owner, path, body(verified), 409)
	stale.VerifyImageModel = true
	next := account(imUpdate(t, owner, path, body(stale), 200))
	stored, err := st.IM.GetAccount(ctx, saved.ID)
	if err != nil || !next.VisionVerified || calls != 3 || !stored.MatchesImageModel(ac, pv) ||
		stored.BotToken != draft.BotToken || stored.AppToken != draft.AppToken {
		t.Fatal("reverification did not preserve credentials and bind the replacement", err)
	}
	next.ImageReading = false
	disabled := account(imUpdate(t, owner, path, body(next), 200))
	manifest := imCall(t, owner, http.MethodGet, path+"/manifest", "", 200)
	if disabled.VisionVerified || disabled.ImageReading || strings.Contains(manifest, "files:read") || !strings.Contains(manifest, "files:write") || calls != 3 {
		t.Fatal("disabling image reading should only drop the image grant")
	}
}

func TestIMRejectsUnsupportedAudience(t *testing.T) {
	st := store.NewStores(testdb.New(t))
	local, err := st.Users.EnsureLocalUser(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	owner := imEngine(st, &imTestService{}, protocol.UserInfo{ID: local.ID, Role: store.RoleAdmin})
	imCall(t, owner, http.MethodPost, "/accounts", `{"name":"Assistant","private_slack_user":"U1"}`, 400)
	imCall(t, owner, http.MethodPost, "/manifest", `{"name":"Assistant","description":"Answer questions","access":"personal"}`, 400)
	for _, mode := range []string{"active", "passive"} {
		draft := `{"name":"Assistant","description":"Answer questions","response_mode":"` + mode + `","access":"personal","members":["U1"]}`
		imCall(t, owner, http.MethodPost, "/accounts", draft, 400)
	}
}

func imRevision(id string, n int) string {
	return store.Revision{ID: id, Counter: int64(n)}.String()
}

func imUpdate(t *testing.T, e *gin.Engine, path, row string, want int) string {
	t.Helper()
	var data imConnectionInput
	var r IMAccount
	if json.Unmarshal([]byte(row), &data) != nil || json.Unmarshal([]byte(row), &r) != nil {
		t.Fatal(row)
	}
	return imCall(t, e, http.MethodPut, path, imJSON(t, data), want, r.Revision)
}

func TestIMPolicyReviewAndCommittedConnection(t *testing.T) {
	ctx := t.Context()
	st := store.NewStores(testdb.New(t))
	local, err := st.Users.EnsureLocalUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	svc := &imTestService{syncErr: context.DeadlineExceeded}
	owner := imEngine(st, svc, protocol.UserInfo{ID: local.ID, Role: store.RoleAdmin})
	p, _, err := st.IM.Policy(ctx, local.ID)
	if err != nil || p.Revision == "" {
		t.Fatal(p, err)
	}
	const policy = `{"limit":0,"hours":48,"teams":[],"providers":[]}`
	imCall(t, owner, http.MethodPut, "/policy", policy, 204, p.Revision)
	imCall(t, owner, http.MethodPut, "/policy", policy, 409, p.Revision)
	row := imDraft(t, st, owner, local.ID, "Owner", "Workspace notes", "")
	path := "/accounts/" + row.ID
	imCall(t, owner, http.MethodPut, path, imJSON(t, row), 400, row.Revision)
	imCall(t, owner, http.MethodPut, path, `{"enabled":false,"name":"a","name":"b","app_token":"","bot_token":""}`, 400, row.Revision)
	row.Name = "Changed"
	got := imUpdate(t, owner, path, imJSON(t, row), 503)
	if !strings.Contains(got, "sync_pending") {
		t.Fatal(got)
	}
	imUpdate(t, owner, path, imJSON(t, row), 409)
	saved, err := st.IM.GetAccount(ctx, row.ID)
	if err != nil || saved.Name != row.Name || saved.Version != 2 || len(svc.synced) != 1 {
		t.Fatal(err, len(svc.synced))
	}
}
