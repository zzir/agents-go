package im

import (
	"bytes"
	"encoding/json"
	"fmt"
	"image"
	"image/jpeg"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/zzir/agents-go/cmd/agents-server/internal/im/slack"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
	"github.com/zzir/agents-go/cmd/agents-server/internal/testdb"
)

// The thread starts with another member's attachment. Only the first mention
// has a readable image. The second asks a separate question with two files of mixed types,
// and Slack revokes write permission after receiving the long answer's bytes.
func TestIMThreadAttachmentIsolationAndFileFallback(t *testing.T) {
	ctx := t.Context()
	s, a := testDeliveryService(t, testdb.New(t))
	st := s.runner.Deps.Stores
	var jpg bytes.Buffer
	if err := jpeg.Encode(&jpg, image.NewGray(image.Rect(0, 0, 3, 2)), nil); err != nil {
		t.Fatal(err)
	}
	const root = "100.001"
	long := strings.Repeat("report ", 12000) + "end"
	full := imageNotice("unsupported") + "\n\n" + long
	wantPosts := append([]string{"first answer"}, slack.Split(full)...)
	var models, lookups, downloads, uploads, completions, posts atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		switch req.URL.Path {
		case "/api/conversations.info":
			_, _ = io.WriteString(w, `{"ok":true,"channel":{"id":"C1","is_channel":true,"is_member":true,"is_shared":false}}`)
		case "/api/users.info":
			_, _ = io.WriteString(w, `{"ok":true,"user":{"id":"U1","team_id":"T","is_bot":false,"deleted":false,"is_restricted":false,"is_ultra_restricted":false}}`)
		case "/api/conversations.replies":
			if req.FormValue("channel") != "C1" || req.FormValue("ts") != root {
				t.Error("lookup outside the original thread")
			}
			_, _ = io.WriteString(w, `{"ok":true,"messages":[
				{"ts":"100.001","user":"U2","files":[{"id":"FOLDER","user":"U2","name":"earlier.png","url_private":"private-link"}]},
				{"ts":"100.0015","thread_ts":"100.001","user":"U1","files":[{"id":"FPAST","user":"U1","name":"allowed.png"}]},
				{"ts":"100.002","thread_ts":"100.001","user":"U1","files":[{"id":"FCURRENT","user":"U1","name":"private.jpg"}]}
			]}`)
		case "/api/files.info":
			if req.FormValue("file") != "FCURRENT" || lookups.Add(1) != 1 {
				t.Error("unexpected attachment lookup")
			}
			_, _ = fmt.Fprintf(w, `{"ok":true,"file":{"id":"FCURRENT","user":"U1","mode":"hosted","mimetype":"image/jpeg","size":%d,"url_private":"http://%s/files-pri/T-FCURRENT/private.jpg"}}`, jpg.Len(), req.Host)
		case "/files-pri/T-FCURRENT/private.jpg":
			downloads.Add(1)
			_, _ = w.Write(jpg.Bytes())
		case "/responses", "/v1/responses":
			data, _ := io.ReadAll(req.Body)
			body := string(data)
			for _, secret := range []string{"private-link", "private.jpg", "earlier.png", "FOLDER", "FPAST", "FCURRENT", "files-pri/"} {
				if strings.Contains(body, secret) {
					t.Error("private metadata reached model", secret)
				}
			}
			switch models.Add(1) {
			case 1:
				if !strings.Contains(body, "Unread attachment · allowed.png") || strings.Count(body, "data:image/jpeg;base64,") != 1 {
					t.Error("expected a history placeholder and one current JPEG")
				}
				fakeReply(w, "first answer")
			case 2:
				if strings.Contains(body, "data:image") || !strings.Contains(body, "separate question") {
					t.Error("second turn must be text only and retain its question")
				}
				fakeReply(w, long)
			default:
				t.Error("unexpected model call")
			}
		case "/api/files.getUploadURLExternal":
			_, _ = fmt.Fprintf(w, `{"ok":true,"file_id":"FOUT","upload_url":"http://%s/upload/one"}`, req.Host)
		case "/upload/one":
			data, _ := io.ReadAll(req.Body)
			if uploads.Add(1) != 1 || string(data) != full {
				t.Error("wrong Markdown or repeated upload")
			}
		case "/api/files.completeUploadExternal":
			completions.Add(1)
			var body map[string]any
			if json.NewDecoder(req.Body).Decode(&body) != nil || body["channel_id"] != "C1" || body["thread_ts"] != root {
				t.Error("file share outside the original thread")
			}
			_, _ = io.WriteString(w, `{"ok":false,"error":"missing_scope"}`)
		case "/api/chat.postMessage":
			var body map[string]any
			n := int(posts.Add(1))
			if json.NewDecoder(req.Body).Decode(&body) != nil || body["channel"] != "C1" || body["thread_ts"] != root ||
				n > len(wantPosts) || body["markdown_text"] != wantPosts[n-1] {
				t.Error("unexpected text fragment or destination", n)
			}
			_, _ = fmt.Fprintf(w, `{"ok":true,"channel":"C1","ts":"100.%03d"}`, 2*n+1)
		default:
			t.Error("unexpected request", req.URL.Path)
		}
	}))
	defer server.Close()
	pv := &store.Provider{Name: "primary", OwnerID: a.OwnerID, Scope: store.ScopeGlobal, APIKey: "test", BaseURL: server.URL}
	if err := st.Providers.Create(ctx, pv); err != nil {
		t.Fatal(err)
	}
	ac, err := st.AgentConfigs.Get(ctx, a.AgentConfigID)
	if err != nil {
		t.Fatal(err)
	}
	ac.Model, ac.ProviderID, ac.Behavior.Vision = "gpt-test", pv.ID, true
	if err := st.AgentConfigs.Update(ctx, ac.ID, ac, nil); err != nil {
		t.Fatal(err)
	}
	a.ImageReading, a.FileReplies = true, true
	a.ImageModel, a.ImageProviderID, a.ImageProviderUpdatedAt = ac.Model, pv.ID, pv.UpdatedAt
	if err := s.db.SaveAccount(ctx, a, "mask"); err != nil {
		t.Fatal(err)
	}
	if err := s.db.Verify(ctx, a); err != nil {
		t.Fatal(err)
	}
	c := &connection{account: *a, client: slack.NewTestClient("bot", "app", server.URL), status: "connected", wake: make(chan struct{}, 1)}
	s.accounts[a.ID] = c
	var session string
	turn := func(msg store.IMInbound, imageStatus string) *store.IMOutbound {
		t.Helper()
		msg.AccountID, msg.Version, msg.EventType = a.ID, a.Version, "message"
		msg.ChannelID, msg.UserID, msg.ThreadTS = "C1", "U1", root
		if err := s.db.Receive(ctx, &msg); err != nil {
			t.Fatal(err)
		}
		rows, err := s.db.Queue(ctx, a.ID)
		if err != nil || len(rows) != 1 {
			t.Fatal("unexpected inbound queue", err)
		}
		if err := s.dispatch(ctx, c, a, &rows[0]); err != nil {
			t.Fatal(err)
		}
		if session == "" {
			session = rows[0].SessionID
		}
		if session == "" || rows[0].SessionID != session {
			t.Fatal("thread lost its conversation")
		}
		awaitIM(t, func() bool {
			runs, err := s.db.History(ctx, session)
			if err != nil {
				t.Fatal(err)
			}
			if len(runs) == 0 || runs[0].InboundID != msg.ID || runs[0].Status == "running" {
				return false
			}
			if runs[0].Status != "completed" || runs[0].ImageStatus != imageStatus {
				t.Fatal("unexpected run", runs[0].Status, runs[0].ImageStatus)
			}
			return true
		})
		p := nextDM(t, s, a)
		if err := s.send(ctx, c, a, p); err != nil {
			t.Fatal(err)
		}
		return p
	}
	turn(store.IMInbound{TS: "100.002", Text: "<@U> describe this", Files: []string{"private.jpg"}, ImageFileIDs: []string{"FCURRENT"}}, "sent")
	post := turn(store.IMInbound{TS: "100.004", Text: "<@U> separate question", Files: []string{"one.png", "two.pdf"}}, "unsupported")
	if post.File == nil || post.File.Stage != "fallback" || post.File.Reason != "Missing files:write permission" {
		t.Fatal("missing permission fallback", post.File)
	}
	// Recovery after the fallback must resume the text parts, never the upload.
	if err := s.db.RecoverIM(ctx); err != nil {
		t.Fatal(err)
	}
	for range 4 {
		if err := s.send(ctx, c, a, nextDM(t, s, a)); err != nil {
			t.Fatal(err)
		}
	}
	receipts, err := s.db.Deliveries(ctx, a.ID, session)
	if err != nil || len(receipts) != 5 || posts.Load() != 5 ||
		models.Load() != 2 || lookups.Load() != 1 || downloads.Load() != 1 || uploads.Load() != 1 || completions.Load() != 1 {
		t.Fatal("unexpected attachment retries or deliveries", err, posts.Load(), models.Load(), lookups.Load(), downloads.Load(), uploads.Load(), completions.Load())
	}
	for _, p := range receipts {
		if p.Status != "posted" || p.ThreadTS != root || p.Attempts != 1 || p.PostedTS == "" {
			t.Fatal("missing or repeated text receipt", p.Status, p.Attempts)
		}
	}
}
