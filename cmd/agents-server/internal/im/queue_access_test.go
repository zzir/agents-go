package im

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/zzir/agents-go/cmd/agents-server/internal/im/slack"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
	"github.com/zzir/agents-go/cmd/agents-server/internal/testdb"
)

func TestIMQueueAccessErrors(t *testing.T) {
	for _, code := range []string{"channel_not_found", "user_not_found", "missing_scope", "ratelimited", "internal_error"} {
		t.Run(code, func(t *testing.T) {
			ctx := t.Context()
			db := testdb.New(t)
			s, a := testDeliveryService(t, db)
			remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/api/conversations.info" && code == "user_not_found" {
					_, _ = fmt.Fprint(w, `{"ok":true,"channel":{"id":"D1","is_im":true,"user":"U1"}}`)
					return
				}
				if r.URL.Path != "/api/conversations.info" && r.URL.Path != "/api/users.info" {
					t.Errorf("unexpected API %s", r.URL.Path)
				}
				_, _ = fmt.Fprintf(w, `{"ok":false,"error":%q}`, code)
			}))
			defer remote.Close()
			c := &connection{account: *a, client: slack.NewTestClient("bot", "app", remote.URL), status: "connected"}
			s.accounts[a.ID] = c
			first := receiveDM(t, s, a, "100.001", "100.001")
			second := receiveDM(t, s, a, "100.002", first.TS)
			temporary := code == "ratelimited" || code == "internal_error"
			err := s.dispatch(ctx, c, a, first)
			if e, ok := errors.AsType[*slack.Error](err); temporary || code == "missing_scope" {
				if !ok || e.Retryable != temporary || e.Terminal == temporary {
					t.Fatal(err)
				}
			} else if err != nil {
				t.Fatal(err)
			}
			queued, err := s.db.Queue(ctx, a.ID)
			if err != nil || len(queued) != 1 {
				t.Fatal(err, len(queued))
			}
			var saved store.IMInbound
			if err := db.NewSelect().Model(&saved).Where("id=?", first.ID).Scan(ctx); err != nil {
				t.Fatal(err)
			}
			if temporary {
				if queued[0].ID != first.ID || saved.Status != "received" || saved.Text == "" {
					t.Fatal("lost queued request")
				}
			} else if queued[0].ID != second.ID || saved.Status != "rejected" || saved.Text != "" || saved.Reason != code {
				t.Fatal("unavailable destination blocked a thread or retained input")
			}
			run := &store.IMRun{AccountID: a.ID, Version: a.Version, Initiator: "U1", ChannelID: first.ChannelID}
			if err := s.checkRun(ctx, run); err == nil || errors.Is(err, store.ErrIMAccess) == temporary {
				t.Fatal("incorrect wake disposition", err)
			}
			c.status = "connecting"
			if e, ok := errors.AsType[*slack.Error](s.checkRun(ctx, run)); !ok || !e.Retryable {
				t.Fatal("disconnected socket retired a wakeup")
			}
			if posts, err := s.db.NextPosts(ctx, a.ID); err != nil || len(posts) != 0 {
				t.Fatal("unexpected delivery", err)
			}
		})
	}
}
