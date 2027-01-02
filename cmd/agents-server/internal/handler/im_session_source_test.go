package handler

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
)

func TestIMTopicHistory(t *testing.T) {
	ctx := t.Context()
	r := statusRig(t)
	a := &store.IMAccount{ID: store.NewID(), OwnerID: memberUser.ID, TeamID: "T1", Name: "Analyst", BotUserID: "U2"}
	p := &store.IMPlace{ID: store.NewID(), AccountID: a.ID, Name: "#test", ChannelID: "CH"}
	for _, row := range []any{a, p} {
		if _, err := r.db.NewInsert().Model(row).Exec(ctx); err != nil {
			t.Fatal(err)
		}
	}
	create := func(saved, original string, pinned bool) string {
		t.Helper()
		s := &store.Session{ID: store.NewID(), OwnerID: memberUser.ID, Name: saved, Origin: "im", IMKind: "thread", IMAccountID: a.ID, IMPlaceID: p.ID, Pinned: pinned}
		if err := r.sessions.Create(ctx, s); err != nil {
			t.Fatal(err)
		}
		run := &store.IMRun{ID: store.NewID(), SessionID: s.ID, SessionGen: s.Gen, AccountID: a.ID, PlaceID: p.ID, Source: "slack", Original: original}
		if _, err := r.db.NewInsert().Model(run).Exec(ctx); err != nil {
			t.Fatal(err)
		}
		return s.ID
	}
	const raw = "<@U1> :crescent_moon: 睡前阅读提醒。再请 <@U2> 核对"
	const savedTopic = "@U1 :crescent_moon: 睡前阅读提醒"
	prefixed := store.ClipName("Analyst · #test · @U1 :crescent_moon: 睡前阅读提醒。再请  核对")
	pinned := create(prefixed, raw, true)
	short := create(savedTopic, raw, false)
	query := func(needle, params string) []sessionView {
		t.Helper()
		w := serve(r.engine, as(memberUser, http.MethodGet, "/api/v1/sessions?limit=1&q="+url.QueryEscape(needle)+params, ""))
		var rows []sessionView
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &rows) != nil {
			t.Fatal(w.Body.String())
		}
		return rows
	}
	if got := query("crescent", "&origin=im"); len(got) != 2 || got[0].ID != pinned || got[0].Name != prefixed || got[1].ID != short || got[1].Name != savedTopic {
		t.Fatalf("saved titles changed: %+v", got)
	}
	if rows := query("crescent", "&origin=chat"); len(rows) != 0 {
		t.Fatal(rows)
	}
	cursor := query("crescent", "")[1].Cursor
	if w := serve(r.engine, as(memberUser, "GET", "/api/v1/sessions?limit=1&q=changed&before="+cursor, "")); w.Code != 404 {
		t.Fatal(w.Code, w.Body)
	}
	if rows := query("crescent", "&before="+cursor); len(rows) != 0 {
		t.Fatal(rows)
	}
	for _, bot := range []*store.IMAccount{
		{ID: store.NewID(), OwnerID: memberUser.ID, TeamID: "T1", Name: "Researcher", BotUserID: "U1"},
		{ID: store.NewID(), OwnerID: memberUser.ID, TeamID: "T2", Name: "Elsewhere", BotUserID: "U3"},
		{ID: store.NewID(), OwnerID: adminUser.ID, TeamID: "T1", Name: "Private", BotUserID: "U4"},
	} {
		if _, err := r.db.NewInsert().Model(bot).Exec(ctx); err != nil {
			t.Fatal(err)
		}
	}
	body := create("Ask @U1 with @U3 @U4", "<@U2> Ask <@U1> with <@U3> <@U4>", false)
	if got := query("Ask @Researcher", ""); len(got) != 1 || got[0].ID != body || got[0].Name != "Ask @Researcher with @U3 @U4" {
		t.Fatalf("wrong mention scope: %+v", got)
	}
	renameBot := func(name string) {
		t.Helper()
		if _, err := r.db.NewUpdate().Table("im_accounts").Set("name=?", name).
			Where("owner_id=? AND team_id='T1' AND bot_user_id='U1'", memberUser.ID).Exec(ctx); err != nil {
			t.Fatal(err)
		}
	}
	renameBot("Reviewer")
	if got := query("Ask @Researcher", ""); len(got) != 0 {
		t.Fatalf("previous bot name cached: %+v", got)
	}
	if got := query("Ask @Reviewer", ""); len(got) != 1 || got[0].Name != "Ask @Reviewer with @U3 @U4" {
		t.Fatalf("renamed bot missing: %+v", got)
	}
	const attachmentName = "Analyst · #test · [Unread attachment · a]"
	create(attachmentName, "<@U2>", false)
	if got := query("attachment", ""); len(got) != 1 || got[0].Name != attachmentName {
		t.Fatalf("attachment title changed: %+v", got)
	}
	// Renaming to the exact generated topic still pins the literal text.
	const literal = "Ask @U1 with @U3 @U4"
	w := serve(r.engine, withSnapshot(r.engine, as(memberUser, http.MethodPatch, "/api/v1/sessions/"+body, `{"name":"`+literal+`"}`)))
	if w.Code != http.StatusOK {
		t.Fatal(w.Body.String())
	}
	var saved store.Session
	for _, method := range []string{http.MethodGet, http.MethodPatch} {
		w = serve(r.engine, withSnapshot(r.engine, as(memberUser, method, "/api/v1/sessions/"+body, `{"pinned":true}`)))
		if err := json.Unmarshal(w.Body.Bytes(), &saved); err != nil || w.Code != 200 || saved.Name != literal {
			t.Fatalf("manual title lost: %s", w.Body.String())
		}
	}
	id := create("Ask @U1 to review", "<@U2> Ask <@U1> to review", false)
	w = serve(r.engine, as(memberUser, http.MethodGet, "/api/v1/sessions/"+id, ""))
	if err := json.Unmarshal(w.Body.Bytes(), &saved); err != nil || saved.Name != "Ask @Reviewer to review" {
		t.Fatal(w.Body.String())
	}
	w = serve(r.engine, as(memberUser, http.MethodPost, "/api/v1/sessions/"+id+"/fork", "{}"))
	var fork store.Session
	if err := json.Unmarshal(w.Body.Bytes(), &fork); err != nil || w.Code != 201 || fork.IsIM() || fork.Name != "Ask @Reviewer to review (fork)" {
		t.Fatal(w.Body.String())
	}
}

func TestIMSessionSource(t *testing.T) {
	ctx := t.Context()
	r := statusRig(t)
	add := func(value any) {
		t.Helper()
		if _, err := r.db.NewInsert().Model(value).Exec(ctx); err != nil {
			t.Fatal(err)
		}
	}
	a := &store.IMAccount{ID: store.NewID(), OwnerID: memberUser.ID, Name: "Researcher", BotUserID: "U1"}
	p := &store.IMPlace{ID: store.NewID(), AccountID: a.ID, Name: "#goagents-im-roles", ChannelID: "CH"}
	add(a)
	add(p)
	makeSession := func(name string) *store.Session {
		t.Helper()
		s := &store.Session{ID: store.NewID(), OwnerID: memberUser.ID, Name: name, Origin: "im", IMKind: "thread", IMAccountID: a.ID, IMPlaceID: p.ID}
		if err := r.sessions.Create(ctx, s); err != nil {
			t.Fatal(err)
		}
		return s
	}
	const topic = "T7-IMGT 本人上传的测试图"
	const first = topic + "，仅回答从左到右的五个颜色。"
	s := makeSession(topic)
	head := store.IMRun{ID: store.NewID(), SessionID: s.ID, SessionGen: s.Gen, AccountID: a.ID, PlaceID: p.ID, Source: "slack", Original: "<@U1> " + first, Input: "private receipt", CreatedAt: time.Now().UTC()}
	add(&head)
	next := head
	next.ID, next.Source, next.Original, next.CreatedAt = store.NewID(), "followup", "Later", head.CreatedAt.Add(time.Second)
	add(&next)
	stale := head
	stale.ID, stale.SessionGen, stale.CreatedAt, stale.Original = store.NewID(), "other", head.CreatedAt.Add(-time.Second), "wrong gen"
	add(&stale)
	get := func(path string) string {
		t.Helper()
		w := serve(r.engine, as(memberUser, http.MethodGet, "/api/v1/sessions"+path, ""))
		if w.Code != 200 || strings.Contains(w.Body.String(), "private receipt") || strings.Contains(w.Body.String(), "wrong gen") {
			t.Fatalf("%s: %d %s", path, w.Code, w.Body)
		}
		return w.Body.String()
	}
	var detail sessionDetail
	if err := json.Unmarshal([]byte(get("/"+s.ID)), &detail); err != nil {
		t.Fatal(err)
	}
	if detail.Name != topic || detail.IMSource == nil || detail.IMSource.Place != p.Name || detail.IMSource.Agent != a.Name || detail.IMSource.Scheduled {
		t.Fatalf("%q %+v", detail.Name, detail.IMSource)
	}
	check := func(query, want string) {
		t.Helper()
		var views []sessionView
		if err := json.Unmarshal([]byte(get("?origin=im&q="+url.QueryEscape(query))), &views); err != nil {
			t.Fatal(err)
		}
		if want == "" && len(views) == 0 {
			return
		}
		if len(views) != 1 || views[0].Name != want || views[0].IMSource == nil {
			t.Fatalf("q=%q: %+v", query, views)
		}
	}
	check("researchER", topic)
	check("#goagents", topic)
	check("%", "")
	check("_", "")
	if row, err := r.sessions.Get(ctx, s.ID); err != nil || row.Name != topic {
		t.Fatalf("display rewrote history: %v %v", row, err)
	}
	patch := func(body string, want string) {
		t.Helper()
		w := serve(r.engine, withSnapshot(r.engine, as(memberUser, http.MethodPatch, "/api/v1/sessions/"+s.ID, body)))
		var row store.Session
		if err := json.Unmarshal(w.Body.Bytes(), &row); err != nil || w.Code != 200 || row.Name != want {
			t.Fatalf("patch: %d %s", w.Code, w.Body)
		}
	}
	patch("{\"pinned\":true}", topic)
	patch("{\"name\":\"My · custom title\"}", "My · custom title")
	check(a.Name, "My · custom title")
	if w := serve(r.engine, as(adminUser, http.MethodGet, "/api/v1/sessions?all=true&q=Researcher", "")); w.Code != 200 || w.Body.String() != "[]" {
		t.Fatal(w.Body.String())
	}
	if rows, err := r.sessions.ListPage(ctx, memberUser.ID, store.SessionPage{Within: s, Query: a.Name}); err != nil || len(rows) != 0 {
		t.Fatalf("model search changed: %v %v", rows, err)
	}
	if _, err := r.db.NewUpdate().Model(a).Set("owner_id=?", adminUser.ID).WherePK().Exec(ctx); err != nil {
		t.Fatal(err)
	}
	check(a.Name, "")
	if strings.Contains(get("/"+s.ID), "im_source") {
		t.Fatal("source crossed owner boundary")
	}
}

func TestIMScheduledSessionSource(t *testing.T) {
	ctx := t.Context()
	r := statusRig(t)
	a := &store.IMAccount{ID: store.NewID(), OwnerID: memberUser.ID, Name: "Analyst"}
	p := &store.IMPlace{ID: store.NewID(), AccountID: a.ID, Name: "test", DM: true, ChannelID: "D"}
	const full = "Daily release review for Hamburg"
	s := &store.Session{ID: store.NewID(), OwnerID: memberUser.ID, Origin: "im", IMKind: "thread", IMAccountID: a.ID, IMPlaceID: p.ID, Name: "Saved schedule title"}
	if err := r.sessions.Create(ctx, s); err != nil {
		t.Fatal(err)
	}
	run := &store.IMRun{ID: store.NewID(), SessionID: s.ID, SessionGen: s.Gen, AccountID: a.ID, PlaceID: p.ID, Source: "schedule", ScheduleRunID: store.NewID(), Original: "private scheduled brief"}
	tick := &store.IMScheduleRun{ID: run.ScheduleRunID, SessionID: s.ID, SessionGen: s.Gen, RunID: run.ID, AccountID: a.ID, OwnerID: a.OwnerID, Name: full, TargetName: p.Name, DM: true}
	for _, row := range []any{a, p, run, tick} {
		if _, err := r.db.NewInsert().Model(row).Exec(ctx); err != nil {
			t.Fatal(err)
		}
	}
	for _, q := range []string{"test", "Hamburg"} {
		w := serve(r.engine, as(memberUser, http.MethodGet, "/api/v1/sessions?q="+q, ""))
		var rows []sessionView
		if err := json.Unmarshal(w.Body.Bytes(), &rows); err != nil || len(rows) != 1 || rows[0].Name != s.Name || rows[0].IMSource == nil || !rows[0].IMSource.Scheduled || !rows[0].IMSource.DM || strings.Contains(w.Body.String(), run.Original) {
			t.Fatalf("schedule: %s", w.Body)
		}
	}
}
