package handler

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/zzir/agents-go/agents/session"
	"github.com/zzir/agents-go/cmd/agents-server/internal/protocol"
	"github.com/zzir/agents-go/cmd/agents-server/internal/settings"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
)

func TestSessionMessagePage(t *testing.T) {
	r := authzRig(t)
	ctx := t.Context()
	sess := &store.Session{ID: store.NewID(), OwnerID: memberUser.ID, Name: "mine"}
	if err := r.sessions.Create(ctx, sess); err != nil {
		t.Fatal(err)
	}
	path := "/api/v1/sessions/" + sess.ID + "/messages"
	for _, u := range []protocol.UserInfo{otherUser, adminUser} {
		req := as(u, http.MethodGet, path+"/page", "")
		if w := serve(r.engine, req); w.Code != 404 {
			t.Fatalf("foreign read = %d", w.Code)
		}
	}
	get := func(suffix string, code int) []byte {
		t.Helper()
		w := serve(r.engine, as(memberUser, http.MethodGet, path+suffix, ""))
		if w.Code != code {
			t.Fatalf("%s: %d %s", suffix, w.Code, w.Body)
		}
		return w.Body.Bytes()
	}
	for _, q := range []string{"limit=0", "limit=-1", "limit=501", "limit=x", "before=bogus", "after=bad", "after=empty&before=" + store.NewID()} {
		get("/page?"+q, 400)
	}
	a := &store.Attachment{OwnerID: sess.OwnerID, Key: "images/one.png", Mime: "image/png", Size: 1}
	if err := r.runner.Deps.Attachments.Create(ctx, a); err != nil {
		t.Fatal(err)
	}
	if err := r.runner.Deps.Settings.Set(ctx, settings.KeyS3PublicBaseURL, "https://cdn.example/"); err != nil {
		t.Fatal(err)
	}
	es := store.NewEntryStoreFor(r.db, sess.Ref())
	if err := es.Append(ctx, session.Entry{Item: json.RawMessage(`{"role":"user","content":"old"}`)}, session.Entry{Item: json.RawMessage(`{"role":"user","content":[{"type":"input_image","image_url":"` + store.AttachmentSentinelURL(a.ID) + `"}]}`)}); err != nil {
		t.Fatal(err)
	}
	var all []store.EntryView
	if err := json.Unmarshal(get("", 200), &all); err != nil || len(all) != 2 {
		t.Fatalf("legacy messages: %+v %v", all, err)
	}
	var p store.MessagePage
	if err := json.Unmarshal(get("/page?limit=1", 200), &p); err != nil || len(p.Entries) != 1 || p.Before == "" || p.After == "" || p.Entries[0].ID != all[1].ID || len(p.Entries[0].Attachments) != 1 || p.Entries[0].Attachments[0].URL != "https://cdn.example/images/one.png" {
		t.Fatalf("message page: %+v %v", p, err)
	}
}
