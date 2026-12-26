package im

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/zzir/agents-go/cmd/agents-server/internal/bridge"
	"github.com/zzir/agents-go/cmd/agents-server/internal/im/slack"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
	"github.com/zzir/agents-go/cmd/agents-server/internal/testdb"
)

func TestIMFileReply(t *testing.T) {
	for _, mode := range []string{"delivered", "lost", "rejected", "permission", "deleted", "disabled", "limit", "fits", "peer", "disabled-peer"} {
		t.Run(mode, func(t *testing.T) { testIMFileReply(t, mode) })
	}
}

func testIMFileReply(t *testing.T, mode string) {
	t.Helper()
	ctx := t.Context()
	s, a := testDeliveryService(t, testdb.New(t))
	if !strings.HasPrefix(mode, "disabled") {
		a.FileReplies = true
		if err := s.db.SaveAccount(ctx, a, "mask"); err != nil {
			t.Fatal(err)
		}
		if err := s.db.Verify(ctx, a); err != nil {
			t.Fatal(err)
		}
	}
	in := &store.IMInbound{AccountID: a.ID, Version: a.Version, EventType: "message", ChannelID: "C1", UserID: "U1", TS: "123.001", ThreadTS: "123.001"}
	if err := s.db.Receive(ctx, in); err != nil {
		t.Fatal(err)
	}
	p := &store.IMPlace{AccountID: a.ID, ChannelID: in.ChannelID}
	conv, err := s.db.Attach(ctx, in, p, "example", "")
	if err != nil {
		t.Fatal(err)
	}
	r := &store.IMRun{ID: store.NewID(), AccountID: a.ID, Version: a.Version, AgentConfigID: a.AgentConfigID, PlaceID: p.ID, SessionID: conv.SessionID, SessionGen: conv.SessionGen, Initiator: in.UserID, ChannelID: in.ChannelID, ThreadTS: in.TS, Source: "slack", InboundID: in.ID, Destination: "thread"}
	if err := s.db.Claim(ctx, r); err != nil {
		t.Fatal(err)
	}
	text := "<@U2> @here 中文🙂\n" + strings.Repeat("abc ", 13500) + "\nThe end."
	switch mode {
	case "fits":
		text = strings.Repeat("界", 48000)
	case "limit":
		text = strings.Repeat("0", maxReplyBytes+1)
	case "peer", "disabled-peer":
		peer := &store.IMAccount{OwnerID: a.OwnerID, Name: "colleague", Enabled: true, AgentConfigID: a.AgentConfigID, BotToken: "peer", AppToken: "other", Members: store.StringList{"U1"}}
		if err := testdb.CreateIMAccount(ctx, s.db, peer, "mask"); err != nil {
			t.Fatal(err)
		}
		peer.TeamID, peer.AppID, peer.BotID, peer.BotUserID = "T", "A2", "B2", "U2"
		if err := s.db.Verify(ctx, peer); err != nil {
			t.Fatal(err)
		}
		text += "\n\n@colleague please review this report"
	}
	var gets, shares, uploads, posts atomic.Int32
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		switch req.URL.Path {
		case "/api/conversations.info":
			_, _ = io.WriteString(w, `{"ok":true,"channel":{"id":"C1","is_channel":true,"is_member":true,"is_shared":false}}`)
		case "/api/users.info":
			_, _ = io.WriteString(w, `{"ok":true,"user":{"id":"U1","team_id":"T","is_bot":false,"deleted":false,"is_restricted":false,"is_ultra_restricted":false}}`)
		case "/api/conversations.replies":
			if mode == "deleted" && uploads.Load() == 1 {
				_, _ = io.WriteString(w, `{"ok":false,"error":"thread_not_found"}`)
				return
			}
			_, _ = io.WriteString(w, `{"ok":true,"messages":[{"ts":"123.001"}]}`)
		case "/api/files.getUploadURLExternal":
			gets.Add(1)
			if mode == "permission" {
				_, _ = io.WriteString(w, `{"ok":false,"error":"missing_scope"}`)
				return
			}
			_, _ = fmt.Fprintf(w, `{"ok":true,"file_id":"F123","upload_url":"http://%s/upload/123"}`, req.Host)
		case "/upload/123":
			uploads.Add(1)
			data, _ := io.ReadAll(req.Body)
			if string(data) != text || req.Header.Get("Authorization") != "" {
				t.Error("wrong content or leaked authorization")
			}
			w.WriteHeader(http.StatusOK)
		case "/api/files.completeUploadExternal":
			shares.Add(1)
			var body map[string]any
			if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
				t.Error(err)
			}
			if body["channel_id"] != "C1" || body["thread_ts"] != "123.001" || strings.Contains(fmt.Sprint(body["initial_comment"]), "@") {
				t.Error("invalid destination or mention")
			}
			if mode == "lost" {
				w.WriteHeader(http.StatusBadGateway)
				return
			}
			if mode == "rejected" {
				_, _ = io.WriteString(w, `{"ok":false,"error":"invalid_arguments"}`)
				return
			}
			_, _ = io.WriteString(w, `{"ok":true,"files":[{"id":"F123"}]}`)
		case "/api/chat.postMessage":
			n := posts.Add(1)
			_, _ = fmt.Fprintf(w, `{"ok":true,"channel":"C1","ts":"124.%03d"}`, n)
		default:
			t.Error(req.URL.Path)
		}
	}))
	defer remote.Close()
	c := &connection{account: *a, client: slack.NewTestClient("bot", "app", remote.URL), status: "connected", wake: make(chan struct{}, 1)}
	s.accounts[a.ID] = c
	s.outcome(&bridge.RunOutcome{RunID: r.ID, FinalText: text})
	for range 6 {
		rows, err := s.db.NextPosts(ctx, a.ID)
		if err != nil {
			t.Fatal(err)
		}
		if len(rows) == 0 {
			break
		}
		if err := s.send(ctx, c, a, &rows[0]); err != nil {
			t.Fatal(err)
		}
	}
	rows, err := s.db.Deliveries(ctx, a.ID, r.SessionID)
	if err != nil || len(rows) == 0 {
		t.Fatal(err)
	}
	first := rows[0]
	for _, row := range rows {
		if row.Part == 1 {
			first = row
		}
	}
	switch mode {
	case "lost", "delivered", "deleted":
		status, stage := "posted", "shared"
		if mode == "lost" {
			status, stage = "unknown", "sharing"
		}
		if mode == "deleted" {
			status, stage = "cancelled", "uploading"
		}
		if first.Status != status || first.File == nil || first.File.Stage != stage || len(rows) != 1 || posts.Load() != 0 || uploads.Load() != 1 || (mode == "deleted") != (shares.Load() == 0) {
			t.Fatalf("state %q file %#v posts=%d shares=%d", first.Status, first.File, posts.Load(), shares.Load())
		}
		if mode == "lost" {
			if err := s.db.RecoverIM(ctx); err != nil {
				t.Fatal(err)
			}
			if next, err := s.db.NextPosts(ctx, a.ID); err != nil || len(next) != 0 {
				t.Fatal("redelivered unconfirmed share")
			}
		}
	default:
		if len(rows) != 4 || posts.Load() != 4 {
			t.Fatal("text parts", len(rows), posts.Load(), first.Status)
		}
		switch mode {
		case "disabled":
			if first.File == nil || first.File.Stage != "fallback" || first.File.Reason != "File replies disabled" ||
				gets.Load() != 0 || uploads.Load() != 0 || shares.Load() != 0 {
				t.Fatal("missing disabled fallback or attempted upload", first.File)
			}
		case "rejected", "limit", "permission":
			if first.File == nil || first.File.Stage != "fallback" || first.File.Reason == "" {
				t.Fatal(first.File)
			}
		default:
			if first.File != nil || gets.Load() != 0 {
				t.Fatal("unexpected file plan")
			}
		}
	}
}
