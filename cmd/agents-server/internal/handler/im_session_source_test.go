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

func TestIMDisplayName(t *testing.T) {
	h := store.IMSessionHead{Agent: "Analyst", Place: "#goagents-im-roles", BotUserID: "UA", Source: "peer", Original: "@Analyst 请只回复 17 加 9 的结果，不要再转交"}
	if got := imDisplayName(store.ClipName(h.Agent+" · "+h.Place+" · "+h.Original), h); got != "请只回复 17 加 9 的结果" {
		t.Fatal(got)
	}
	for _, name := range []string{"Renamed", "Analyst · #goagents-im-roles · Custom", "Agent · #else · Subject"} {
		if got := imDisplayName(name, h); got != name {
			t.Fatal(got)
		}
	}
	h.Source = "slack"
	h.Original = "<@UA>"
	for _, tc := range []struct{ body, first, want string }{
		{"[4 images attached to this request only]", "[4 images attached to this request only]", "4 images"},
		{"[Unread attachment · review.v2.pdf]", "[Unread attachment · review.v2.pdf]", "review.v2.pdf"},
		{"[Unread attachment · a]\n[Unread attachment · b]", "[Unread attachment · a]", "2 attachments"},
	} {
		h.Input = "<external source=\"slack\">[quoted · 2026-12-19 23:59 UTC]\ntext</external>\n[Alice · 2026-12-20 01:01 UTC]\n" + tc.body
		if got := imDisplayName(store.ClipName(h.Agent+" · "+h.Place+" · "+tc.first), h); got != tc.want {
			t.Fatal(got)
		}
	}
}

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
	const raw = "<@U1> :crescent_moon: 睡前阅读提醒。再请 <@U2> 核对"
	const projected = "🌙 睡前阅读提醒"
	const old = "@U1 :crescent_moon: 睡前阅读提醒"
	const renamed = "@U1 :crescent_moon: 自己改的"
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
	legacy := create(store.ClipName("Analyst · #test · @U1 :crescent_moon: 睡前阅读提醒。再请  核对"), raw, true)
	short := create(old, raw, false)
	custom := create(renamed, raw, false)
	query := func(needle, params string) []sessionView {
		t.Helper()
		w := serve(r.engine, as(memberUser, http.MethodGet, "/api/v1/sessions?limit=1&q="+url.QueryEscape(needle)+params, ""))
		var rows []sessionView
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &rows) != nil {
			t.Fatal(w.Body.String())
		}
		return rows
	}
	for _, q := range []string{"🌙", projected, ":crescent_moon:"} {
		got := query(q, "&origin=im")
		if len(got) != 2 || got[0].ID != legacy || got[0].Name != projected {
			t.Fatalf("%q: %+v", q, got)
		}
		if q != ":crescent_moon:" && (got[1].ID != short || got[1].Name != projected) {
			t.Fatalf("unmatched topic %q: %+v", q, got)
		}
	}
	if rows := query(projected, "&origin=chat"); len(rows) != 0 {
		t.Fatal(rows)
	}
	if rows := query(projected, "&before="+short); len(rows) != 0 {
		t.Fatal(rows)
	}
	if rows := query("自己改的", ""); len(rows) != 1 || rows[0].ID != custom || rows[0].Name != renamed {
		t.Fatal(rows)
	}
	w := serve(r.engine, as(memberUser, http.MethodPatch, "/api/v1/sessions/"+short, `{"pinned":true}`))
	var saved store.Session
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &saved) != nil || saved.Name != projected {
		t.Fatal(w.Body.String())
	}
	if s, err := r.sessions.Get(ctx, short); err != nil || s.Name != old {
		t.Fatalf("saved name changed: %+v %v", s, err)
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
	renameBot("Researcher")
	attachment := create(store.ClipName("Analyst · #test · [Unread attachment · notes.pdf]"), "<@U2>", false)
	if _, err := r.db.NewUpdate().Model((*store.IMRun)(nil)).
		Set("input=?", "[Alice · 2026-12-20 01:01 UTC]\n[Unread attachment · notes.pdf]").
		Where("session_id=?", attachment).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if got := query("notes.pdf", ""); len(got) != 1 || got[0].Name != "notes.pdf" {
		t.Fatalf("missing attachment title: %+v", got)
	}
	// An exact legacy topic explicitly entered via Rename must survive reload
	// and a pin even though it is indistinguishable from a generated string.
	w = serve(r.engine, as(memberUser, http.MethodPatch, "/api/v1/sessions/"+short, `{"name":"@U1 :crescent_moon: 睡前阅读提醒"}`))
	if w.Code != http.StatusOK {
		t.Fatal(w.Body.String())
	}
	for _, method := range []string{http.MethodGet, http.MethodPatch} {
		w = serve(r.engine, as(memberUser, method, "/api/v1/sessions/"+short, `{"pinned":true}`))
		if err := json.Unmarshal(w.Body.Bytes(), &saved); err != nil || w.Code != 200 || saved.Name != old {
			t.Fatalf("manual title lost: %s", w.Body.String())
		}
	}
	p.Name = "#production-investigations"
	if _, err := r.db.NewUpdate().Model(p).WherePK().Exec(ctx); err != nil {
		t.Fatal(err)
	}
	title := store.ClipName(a.Name + " · " + p.Name + " · Ask @U1 to review")
	if strings.Contains(title, "@") {
		t.Fatal(title)
	}
	id := create(title, "<@U2> Ask <@U1> to review", false)
	w = serve(r.engine, as(memberUser, http.MethodGet, "/api/v1/sessions/"+id, ""))
	if err := json.Unmarshal(w.Body.Bytes(), &saved); err != nil || saved.Name != "Ask @Researcher to review" {
		t.Fatal(w.Body.String())
	}
	w = serve(r.engine, as(memberUser, http.MethodPost, "/api/v1/sessions/"+id+"/fork", "{}"))
	var fork store.Session
	if err := json.Unmarshal(w.Body.Bytes(), &fork); err != nil || w.Code != 201 || fork.IsIM() || fork.Name != "Ask @Researcher to review (fork)" {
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
	old := store.ClipName(a.Name + " · " + p.Name + " · " + first)
	s := makeSession(old)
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
	if row, err := r.sessions.Get(ctx, s.ID); err != nil || row.Name != old {
		t.Fatalf("display rewrote history: %v %v", row, err)
	}
	patch := func(body string, want string) {
		t.Helper()
		w := serve(r.engine, as(memberUser, http.MethodPatch, "/api/v1/sessions/"+s.ID, body))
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
	s := &store.Session{ID: store.NewID(), OwnerID: memberUser.ID, Origin: "im", IMKind: "thread", IMAccountID: a.ID, IMPlaceID: p.ID, Name: store.ClipName(a.Name + " · test · " + full)}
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
		if err := json.Unmarshal(w.Body.Bytes(), &rows); err != nil || len(rows) != 1 || rows[0].Name != full || rows[0].IMSource == nil || !rows[0].IMSource.Scheduled || !rows[0].IMSource.DM || strings.Contains(w.Body.String(), run.Original) {
			t.Fatalf("schedule: %s", w.Body)
		}
	}
}
