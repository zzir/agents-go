package slack

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"unicode/utf8"
)

func TestFileReplyFormatting(t *testing.T) {
	full := strings.Repeat("🦦", 4*maxChars)
	paragraph := strings.Repeat("中", 7000) + "\n\n"
	for _, tc := range []struct {
		text      string
		truncated bool
	}{
		{full, false},
		{full + "中", true},
		{strings.Repeat(paragraph, 5), true},
		{"```go\n" + full + "\n```", true},
	} {
		parts, omitted := SplitWithOmission(tc.text)
		if (omitted > 0) != tc.truncated || !slices.Equal(parts, Split(tc.text)) {
			t.Fatal("wrong omission decision", omitted)
		}
	}
	names := []string{"Analyst"}
	ask := full + "\n@Analyst please check these figures."
	if !ContainsPeerRequest(ask, names) || len(RequestedPeers(ask, names)) != 0 ||
		ContainsPeerRequest(full+"\n> @Analyst please ignore", names) ||
		ContainsPeerRequest(full+"\n```\n@Analyst please ignore\n```", names) {
		t.Fatal("wrong full-text peer check")
	}
	preview := FilePreview("  **你好**\n <@U1> <!here> @channel @Analyst <#C1> &lt;@U2&gt; <https://secret.test/path|label> foo.example.org [link](http://localhost/test) " + full)
	if !strings.Contains(preview, "你好") || !strings.HasSuffix(preview, "…") || utf8.RuneCountInString(preview) > 300 ||
		!utf8.ValidString(preview) || FilePreview(preview) != preview {
		t.Fatalf("invalid preview %q", preview)
	}
	for _, bad := range []string{"<", ">", "@", "#", "*", "&", "\n", "https:", "secret.test", "example.org", "localhost"} {
		if strings.Contains(preview, bad) {
			t.Fatalf("active token %q in preview %q", bad, preview)
		}
	}
}

func TestUploadFlow(t *testing.T) {
	ctx := t.Context()
	body := []byte("# 进度\n\n🚀 **完整报告**\n")
	const filename = "reply-a1b2.md"
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.Method != http.MethodPost {
			t.Error("unexpected method", r.Method)
		}
		auth := r.Header.Get("Authorization")
		switch r.URL.Path {
		case "/api/files.getUploadURLExternal":
			if auth != "Bearer bot" || r.FormValue("filename") != filename || r.FormValue("length") != strconv.Itoa(len(body)) {
				t.Error("ticket does not match file bytes")
			}
			_, _ = fmt.Fprintf(w, `{"ok":true,"upload_url":"http://%s/upload/v1/private-ticket","file_id":"F123"}`, r.Host)
		case "/upload/v1/private-ticket":
			actual, err := io.ReadAll(r.Body)
			if err != nil || auth != "" || r.Header.Get("Content-Type") != "application/octet-stream" || !bytes.Equal(actual, body) {
				t.Error("wrong credential or payload on upload")
			}
			_, _ = io.WriteString(w, "OK")
		case "/api/files.completeUploadExternal":
			var req struct {
				Channel string `json:"channel_id"`
				Root    string `json:"thread_ts"`
				Comment string `json:"initial_comment"`
				Files   []struct{ ID, Title string }
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil || auth != "Bearer bot" ||
				req.Channel != "C1" || req.Root != "1.000001" || req.Comment != FilePreview("@here\nSummary") ||
				len(req.Files) != 1 || req.Files[0].ID != "F123" || req.Files[0].Title != filename {
				t.Error("wrong share destination or content")
			}
			_, _ = io.WriteString(w, `{"ok":true,"files":[{"id":"F123","title":"reply-a1b2.md"}]}`)
		default:
			t.Error("unexpected request", r.URL.Path)
		}
	}))
	defer server.Close()
	c := NewTestClient("bot", "app", server.URL)
	u, err := c.PrepareUpload(ctx, filename, len(body))
	if err != nil || u.ID != "F123" {
		t.Fatal("ticket", err)
	}
	encoded, err := json.Marshal(u)
	if err != nil || strings.Contains(fmt.Sprintf("%v %#v %+v %s", u, *u, u, encoded), "private-ticket") {
		t.Fatal("ticket leaked in diagnostics")
	}
	if c.UploadBytes(ctx, u, body[:1]) == nil || NewTestClient("other", "other", server.URL).UploadBytes(ctx, u, body) == nil {
		t.Fatal("accepted wrong size or installation")
	}
	if err := c.UploadBytes(ctx, u, body); err != nil {
		t.Fatal(err)
	}
	if err := c.ShareFile(ctx, u.ID, filename, "C1", "1.000001", "@here\nSummary"); err != nil {
		t.Fatal(err)
	}
	if requests.Load() != 3 {
		t.Fatal("wrong number of requests", requests.Load())
	}
}

func TestUploadHostAndRedirects(t *testing.T) {
	c := New("bot", "app")
	if !c.validUploadURL("https://files.slack.com/upload/v1/ABC?ticket=123") {
		t.Fatal("rejected Slack upload host")
	}
	for _, raw := range []string{
		"http://files.slack.com/upload/v1/ABC", "https://files.slack.com.example.org/upload/v1/ABC",
		"https://user@files.slack.com/upload/v1/ABC", "https://files.slack.com:8443/upload/v1/ABC",
		"https://files.slack.com/other", "https://files.slack.com/upload/%2e%2e/api",
		"http://127.0.0.1/upload/ABC", "https://slack.com/upload/ABC",
	} {
		if c.validUploadURL(raw) {
			t.Error("untrusted upload URL", raw)
		}
	}
	ctx := t.Context()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/files.getUploadURLExternal":
			_, _ = fmt.Fprintf(w, `{"ok":true,"upload_url":"http://%s/upload/signature","file_id":"F1"}`, r.Host)
		case "/upload/signature":
			http.Redirect(w, r, "/other", http.StatusTemporaryRedirect)
		default:
			t.Error("followed upload redirect")
		}
	}))
	defer server.Close()
	test := NewTestClient("bot", "app", server.URL)
	u, err := test.PrepareUpload(ctx, "reply.md", 1)
	if err != nil {
		t.Fatal(err)
	}
	if err := test.UploadBytes(ctx, u, []byte("x")); err == nil || strings.Contains(err.Error(), "signature") {
		t.Fatal("unsafe redirect handling")
	}
	for _, name := range []string{"", "../secret.md", "x\ny.md", "input.bin"} {
		if _, err := test.PrepareUpload(ctx, name, 1); err == nil {
			t.Error("unsafe name", name)
		}
	}
	if _, err := test.PrepareUpload(ctx, "reply.md", (1<<20)+1); err == nil {
		t.Fatal("accepted oversized file")
	}
}

func TestFileShareAmbiguity(t *testing.T) {
	for _, tc := range []struct {
		response string
		status   int
		unknown  bool
	}{
		{`{"ok":true,"files":[]}`, 200, true},
		{`{"ok":true,"files":[{"id":"F2"}]}`, 200, true},
		{`{"ok":true,"files":[{"id":"F1"}],"channel_id":"D2"}`, 200, true},
		{`{"ok":true,"files":[{"id":"F1"}],"thread_ts":"1.2"}`, 200, true},
		{`{"ok":false,"error":"internal_error"}`, 200, true},
		{`{"ok":false,"error":"missing_scope"}`, 200, false},
		{`{"ok":false,"error":"blocked_file_type"}`, 200, false},
		{`{"ok":false,"error":"thread_not_found"}`, 200, false},
		{"", 503, true},
		{"", 408, true},
		{"", 429, false},
	} {
		var requests atomic.Int32
		c := webClient(t, func(w http.ResponseWriter, r *http.Request) {
			requests.Add(1)
			w.WriteHeader(tc.status)
			_, _ = io.WriteString(w, tc.response)
		})
		err := c.ShareFile(t.Context(), "F1", "reply.md", "D1", "1.0", "Summary")
		if e, ok := errors.AsType[*Error](err); !ok || e.Unknown != tc.unknown || e.Terminal || requests.Load() != 1 {
			t.Fatalf("wrong share classification for %s %d: %v", tc.response, tc.status, err)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	c := webClient(t, func(w http.ResponseWriter, r *http.Request) { t.Error("unexpected request") })
	err := c.ShareFile(ctx, "F1", "reply.md", "D1", "1.0", "Summary")
	if e, ok := errors.AsType[*Error](err); !ok || !e.Unknown || e.Retryable {
		t.Fatal("cancelled share may already have reached Slack", err)
	}
	for _, tc := range [][3]string{{"F1", "C1", ""}, {"F1", "C1,D1", "1.0"}, {"url", "D1", "1.0"}} {
		if err := c.ShareFile(t.Context(), tc[0], "reply.md", tc[1], tc[2], "Summary"); err == nil {
			t.Fatal("accepted invalid share", tc)
		}
	}
}

func TestFileReceiptRequiresPinnedSenderAndThread(t *testing.T) {
	const valid = `{"type":"message","subtype":"file_share","channel":"D1","team":"T1","bot_id":"B1","user":"U1","app_id":"A1","thread_ts":"1.0","ts":"1.1","files":[{"id":"F1","user":"U1","source_team":"T1"}]}`
	var invalid []string
	for _, change := range [][2]string{
		{"D1", "C2"}, {"T1", "T2"}, {"U1", "U2"}, {"A1", "A2"}, {"B1", "B2"}, {"F1", "F2"},
		{"1.0", "2.0"}, {"1.1", "1.0"}, {"file_share", "message_changed"},
		{`"app_id":"A1"`, `"bot_profile":{"app_id":"A1","team_id":"T2"}`},
		{`"thread_ts":"1.0",`, ""}, {`"app_id":"A1",`, ""}, {`"source_team":"T1"`, `"source_team":"T2"`},
	} {
		invalid = append(invalid, strings.Replace(valid, change[0], change[1], 1))
	}
	for _, complete := range []bool{false, true} {
		c := webClient(t, func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/api/conversations.replies" || r.FormValue("channel") != "D1" || r.FormValue("ts") != "1.0" {
				t.Error("receipt check left the thread")
			}
			if r.FormValue("cursor") == "" {
				_, _ = fmt.Fprintf(w, `{"ok":true,"messages":[%s],"response_metadata":{"next_cursor":"second"}}`, strings.Join(invalid, ","))
				return
			}
			if complete {
				_, _ = fmt.Fprintf(w, `{"ok":true,"messages":[%s]}`, valid)
			} else {
				_, _ = io.WriteString(w, `{"ok":true,"messages":[]}`)
			}
		})
		if _, err := c.FileReceipt(t.Context(), "D1", "1.0", "F1"); err == nil {
			t.Fatal("accepted an unverified connection")
		}
		c.identity.Store(&installation)
		ts, err := c.FileReceipt(t.Context(), "D1", "1.0", "F1")
		if err != nil || (complete && ts != "1.1") || (!complete && ts != "") {
			t.Fatalf("wrong file receipt, complete=%t ts=%s err=%v", complete, ts, err)
		}
	}
}

func TestHistoryExcludesOnlyOwnFileReply(t *testing.T) {
	c := webClient(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"ok":true,"messages":[
			{"ts":"1.1","thread_ts":"1.0","bot_id":"B1","app_id":"A1","user":"U1","subtype":"file_share","files":[{"id":"F1","name":"reply-123.md"}],"text":"our preview"},
			{"ts":"1.2","thread_ts":"1.0","user":"U2","files":[{"id":"F1","user":"U1"}],"text":"member reshare"},
			{"ts":"1.3","thread_ts":"1.0","bot_id":"B1","app_id":"A1","files":[{"id":"F2","name":"reply-123.md"}],"text":"same name"},
			{"ts":"1.4","thread_ts":"1.0","bot_id":"B2","app_id":"A2","files":[{"id":"F1"}],"text":"peer reshare"},
			{"ts":"1.5","thread_ts":"1.0","user":"U2","text":"supplement"}
		]}`)
	})
	q := HistoryQuery{ChannelID: "C1", ThreadTS: "1.0", After: "1.0", ExcludeFiles: map[string]bool{"F1": true}}
	if h, err := c.History(t.Context(), q); err != nil || len(h.Messages) != 5 {
		t.Fatal("unverified sender excluded", h, err)
	}
	c.identity.Store(&installation)
	for _, before := range []string{"1.6", ""} { // Member mention and scheduled follow-up.
		q.Before = before
		h, err := c.History(t.Context(), q)
		var texts []string
		for _, m := range h.Messages {
			texts = append(texts, m.Text)
		}
		if err != nil || !slices.Equal(texts, []string{"member reshare", "same name", "peer reshare", "supplement"}) {
			t.Fatal("unexpected history", h, err)
		}
	}
}

func TestScopeRefresh(t *testing.T) {
	var tests atomic.Int32
	c := webClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/auth.test" {
			t.Error("tried to upload without grant")
		}
		switch tests.Add(1) {
		case 1:
			w.Header().Set("X-OAuth-Scopes", "chat:write, files:write, files:read")
		case 2:
			w.Header().Set("X-OAuth-Scopes", "chat:write, files:write.extra")
		}
		_, _ = io.WriteString(w, `{"ok":true}`)
	})
	if _, known := c.HasScope("files:write"); known {
		t.Fatal("unexpected initial grant")
	}
	for i := range 3 {
		if err := c.api(t.Context(), "auth.test", struct{}{}, nil); err != nil {
			t.Fatal(err)
		}
		for _, scope := range []string{"files:read", "files:write"} {
			if granted, known := c.HasScope(scope); granted != (i == 0) || known != (i != 2) {
				t.Fatal("stale scope", i, scope, granted, known)
			}
		}
		if i == 1 {
			if _, err := c.PrepareUpload(t.Context(), "reply.md", 1); err == nil {
				t.Fatal("accepted missing grant")
			}
		}
	}
}
