package im

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/zzir/agents-go/cmd/agents-server/internal/im/audience"
	"github.com/zzir/agents-go/cmd/agents-server/internal/im/participation"
	"github.com/zzir/agents-go/cmd/agents-server/internal/im/slack"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
	"github.com/zzir/agents-go/cmd/agents-server/internal/testdb"
)

func TestIMModelHistoryVerifiesAuthors(t *testing.T) {
	ctx := t.Context()
	s, a := testDeliveryService(t, testdb.New(t))
	a.Channels = store.StringList{"C1"}
	a.Members = store.StringList{"U1", "U3", "U4", "U5", "U6"}
	var lookups atomic.Int32
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/conversations.replies":
			_, _ = io.WriteString(w, `{"ok":true,"messages":[
				{"ts":"1.001","user":"U2","text":"denied root","files":[{"user":"U2","name":"denied.png"}]},
				{"ts":"1.002","user":"U1","text":"question","files":[{"user":"U2","name":"denied.txt"}]},
				{"ts":"1.003","user":"U3","text":"detail"},
				{"ts":"1.004","user":"U3","text":"update","files":[{"user":"U3","name":"notes.md"}]},
				{"ts":"1.005","user":"U4","text":"denied guest"},
				{"ts":"1.006","user":"U5","text":"denied incomplete"},
				{"ts":"1.007","user":"U6","text":"denied deleted"},
				{"ts":"1.008","text":"denied anonymous"},
				{"ts":"1.009","user":"U1","team":"T2","text":"denied foreign"},
				{"ts":"1.010","user":"U1","bot_profile":{"id":"B2"},"text":"denied bot"},
				{"ts":"1.011","bot_id":"B","app_id":"A","user":"U","text":"denied old scope"},
				{"ts":"1.012","user":"U1","app_id":"A2","text":"denied app"}
			]}`)
		case "/api/users.info":
			lookups.Add(1)
			user := r.FormValue("user")
			switch user {
			case "U3", "U4", "U6":
				_, _ = fmt.Fprintf(w, `{"ok":true,"user":{"id":%q,"team_id":"T","is_bot":false,"is_restricted":%t,"is_ultra_restricted":false,"deleted":%t}}`, user, user == "U4", user == "U6")
			case "U5":
				_, _ = io.WriteString(w, `{"ok":true,"user":{"id":"U5","team_id":"T"}}`)
			default:
				t.Errorf("unnecessary user lookup %q", user)
			}
		default:
			t.Errorf("unexpected API request %s", r.URL.Path)
		}
	}))
	defer api.Close()
	client := slack.NewTestClient("bot", "app", api.URL)
	q := slack.HistoryQuery{ChannelID: "C1", ThreadTS: "1.001"}
	h, err := audience.History(ctx, s.db, client, a, "U1", false, q)
	if err != nil || len(h.Messages) != 3 || lookups.Load() != 4 {
		t.Fatal(h, lookups.Load(), err)
	}
	for _, prompt := range []string{participation.DecisionContext(h), audience.Prefix(h)} {
		if strings.Contains(prompt, "denied") || !strings.Contains(prompt, "detail") || !strings.Contains(prompt, "Unread attachment") {
			t.Errorf("incorrect audience or missing unread notice: %s", prompt)
		}
	}
	if strings.Contains(participation.DecisionContext(h), "notes.md") || !strings.Contains(audience.Prefix(h), "notes.md") {
		t.Error("only the full answer may receive approved historical filenames")
	}
	a.Channels = store.StringList{"C2"}
	if _, err := audience.History(ctx, s.db, client, a, "U1", false, q); !errors.Is(err, store.ErrIMAccess) {
		t.Error("unlisted channel accepted", err)
	}
}

func TestIMDeniedReceiptDropsContent(t *testing.T) {
	ctx := t.Context()
	s, a := testDeliveryService(t, testdb.New(t))
	a.Channels = store.StringList{"C1"}
	for i, e := range []slack.Event{
		{ChannelID: "C1", UserID: "U2"}, {ChannelID: "C2", UserID: "U1"},
		{ChannelID: "D1", DM: true, UserID: "U1"}, {ChannelID: "C1", BotID: "B2"},
	} {
		e.Type, e.TS, e.Text = "message", fmt.Sprintf("1.%03d", i+1), "question"
		e.ThreadTS = e.TS
		if e.BotID == "" {
			e.Files, e.ImageFileIDs = []string{"private.png"}, []string{"F1"}
		}
		if err := s.receive(ctx, a, e); err != nil {
			t.Fatal(err)
		}
	}
	queue, err := s.db.Queue(ctx, a.ID)
	if err != nil || len(queue) != 4 {
		t.Fatal(queue, err)
	}
	for _, in := range queue {
		if in.DM || in.BotID != "" {
			if in.Text != "question" {
				t.Error("DM or peer lost its message")
			}
		} else if in.Text != "" || len(in.Files) != 0 || len(in.ImageFileIDs) != 0 {
			t.Error("denied content retained")
		}
	}
}

func TestIMOrdinaryAttachmentNotice(t *testing.T) {
	ctx := t.Context()
	s, a := testDeliveryService(t, testdb.New(t))
	a.ResponseMode = "active"
	e := slack.Event{Type: "message", Ordinary: true, ChannelID: "C1", TS: "1.001", ThreadTS: "1.001", UserID: "U1",
		Text: "What is this?", Files: []string{"photo.jpg"}, ImageFileIDs: []string{"F1"}}
	if err := s.receive(ctx, a, e); err != nil {
		t.Fatal(err)
	}
	queue, err := s.db.Queue(ctx, a.ID)
	if err != nil || len(queue) != 1 || queue[0].Text != "[Unread attachment]\nWhat is this?" ||
		len(queue[0].Files) != 0 || len(queue[0].ImageFileIDs) != 0 {
		t.Fatal(queue, err)
	}
}

func TestIMHistoryTransientAuthorFailure(t *testing.T) {
	ctx := t.Context()
	s, a := testDeliveryService(t, testdb.New(t))
	a.Members = store.StringList{"U1", "U2"}
	var status atomic.Int32
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		switch req.URL.Path {
		case "/api/conversations.replies":
			_, _ = io.WriteString(w, `{"ok":true,"messages":[{"ts":"3.001","user":"U2","text":"deliver Wednesday"},{"ts":"3.002","user":"U1","text":"confirmed"}]}`)
		case "/api/users.info":
			w.Header().Set("Retry-After", "2")
			if code := status.Load(); code != 0 {
				w.WriteHeader(int(code))
				return
			}
			_, _ = io.WriteString(w, `{"ok":true,"user":{"id":"U2","team_id":"T","is_bot":false,"is_restricted":false,"is_ultra_restricted":false,"deleted":false}}`)
		default:
			t.Errorf("unexpected %s", req.URL.Path)
		}
	}))
	defer remote.Close()
	c := &connection{client: slack.NewTestClient("bot", "app", remote.URL)}
	in := &store.IMInbound{AccountID: a.ID, ChannelID: "C1", ThreadTS: "3.001", TS: "3.003", UserID: "U1", Text: "when?"}
	conv := &store.IMConversation{}
	for _, code := range []int32{http.StatusTooManyRequests, http.StatusServiceUnavailable} {
		status.Store(code)
		input, gap := s.input(ctx, c, a, in, conv, "member", "when?")
		if !gap || !strings.Contains(input, "could not be retrieved") || strings.Contains(input, "deliver Wednesday") {
			t.Errorf("%d treated as complete: gap=%v input=%q", code, gap, input)
		}
	}
	status.Store(0)
	if input, gap := s.input(ctx, c, a, in, conv, "member", "when?"); gap || !strings.Contains(input, "deliver Wednesday") {
		t.Fatal("verified history did not recover", input)
	}
}
