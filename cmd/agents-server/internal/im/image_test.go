package im

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"hash/crc32"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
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

func testPNG(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	pic := image.NewNRGBA(image.Rect(0, 0, 3, 2))
	pic.SetNRGBA(0, 0, color.NRGBA{R: 200, A: 255})
	pic.SetNRGBA(1, 0, color.NRGBA{G: 200})
	if err := png.Encode(&buf, pic); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestIMImageNormalize(t *testing.T) {
	src := testPNG(t)
	chunk := func(name string, b []byte) []byte {
		out := binary.BigEndian.AppendUint32(nil, uint32(len(b)))
		out = append(out, name...)
		out = append(out, b...)
		out = binary.BigEndian.AppendUint32(out, crc32.ChecksumIEEE(out[4:]))
		return append(append(bytes.Clone(src[:33]), out...), src[33:]...)
	}
	exif := []byte{'I', 'I', 42, 0, 8, 0, 0, 0, 1, 0, 0x12, 1, 3, 0, 1, 0, 0, 0, 6, 0, 0, 0, 0, 0, 0, 0}
	clean, mime, reason := normalizeImage(chunk("eXIf", exif), "image/png")
	if reason != "" || mime != "image/png" || bytes.Contains(clean, exif) {
		t.Fatal(reason, mime)
	}
	got, err := png.Decode(bytes.NewReader(clean))
	if err != nil || got.Bounds().Size() != image.Pt(2, 3) || color.RGBAModel.Convert(got.At(1, 0)) != (color.RGBA{R: 200, A: 255}) || color.RGBAModel.Convert(got.At(1, 1)) != (color.RGBA{255, 255, 255, 255}) {
		t.Fatal("orientation or transparency", err)
	}
	for _, data := range [][]byte{src[:20], chunk("acTL", make([]byte, 8)), chunk("fdAT", nil), []byte("hello")} {
		if _, _, reason := normalizeImage(data, "image/png"); reason != "unsupported" {
			t.Fatal("bad or animated image accepted")
		}
	}
	for _, size := range []image.Point{{X: 4001, Y: 3000}, {X: 8001, Y: 1}} {
		bad := bytes.Clone(src)
		binary.BigEndian.PutUint32(bad[16:], uint32(size.X))
		binary.BigEndian.PutUint32(bad[20:], uint32(size.Y))
		binary.BigEndian.PutUint32(bad[29:], crc32.ChecksumIEEE(bad[12:29]))
		if _, _, reason := normalizeImage(bad, "image/png"); reason != "oversized" {
			t.Fatal(reason)
		}
	}
	var jpg bytes.Buffer
	if err := jpeg.Encode(&jpg, image.NewRGBA(image.Rect(0, 0, 3136, 16)), nil); err != nil {
		t.Fatal(err)
	}
	header := []byte{255, 216, 255, 225, 0, byte(8 + len(exif))}
	header = append(header, "Exif\x00\x00"...)
	header = append(header, exif...)
	clean, mime, reason = normalizeImage(append(header, jpg.Bytes()[2:]...), "image/jpeg")
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(clean))
	if err != nil || cfg.Width != 8 || cfg.Height != 1568 || mime != "image/jpeg" || reason != "" || bytes.Contains(clean, exif) {
		t.Fatal("JPEG orientation, size or metadata", err)
	}
}

func TestIMImageFromSlack(t *testing.T) {
	for _, mode := range []string{
		"channel", "dm", "dm upgrade", "dm abandoned", "dm scheduled", "disabled", "multiple", "three with text",
		"dm four", "dm disabled", "dm unsupported", "dm plain text", "too many", "too many with text", "second invalid", "text", "removed", "invalid", "revoked", "model error",
	} {
		t.Run(mode, func(t *testing.T) { testImageFromSlack(t, mode) })
	}
}

func testImageFromSlack(t *testing.T, mode string) {
	t.Helper()
	ctx := t.Context()
	s, a := testDeliveryService(t, testdb.New(t))
	st := s.runner.Deps.Stores
	var calls, downloads, checks atomic.Int32
	n := 1
	switch mode {
	case "multiple", "second invalid":
		n = 2
	case "three with text":
		n = 3
	case "dm four":
		n = 4
	case "too many", "too many with text":
		n = 5
	}
	files, ids := make([]string, n), make([]string, n)
	payloads, urls := make(map[string][]byte), make([]string, n)
	var metadata []string
	for i := range n {
		ids[i] = fmt.Sprintf("F%d", i+1)
		var raw bytes.Buffer
		pic := image.NewGray(image.Rect(0, 0, 3+i, 2))
		if i%2 == 1 {
			files[i] = "private.jpg"
			if err := jpeg.Encode(&raw, pic, nil); err != nil {
				t.Fatal(err)
			}
		} else {
			files[i] = "private.png"
			if err := png.Encode(&raw, pic); err != nil {
				t.Fatal(err)
			}
		}
		payloads[ids[i]] = raw.Bytes()
		encoded, mime, reason := normalizeImage(raw.Bytes(), http.DetectContentType(raw.Bytes()))
		if reason != "" {
			t.Fatal(reason)
		}
		urls[i] = "data:" + mime + ";base64," + base64.StdEncoding.EncodeToString(encoded)
		metadata = append(metadata, fmt.Sprintf(`{"id":%q,"user":"U1"}`, ids[i]))
	}
	dm := strings.HasPrefix(mode, "dm")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		switch req.URL.Path {
		case "/api/conversations.info":
			if dm {
				_, _ = io.WriteString(w, `{"ok":true,"channel":{"id":"D1","is_im":true,"user":"U1"}}`)
				return
			}
			_, _ = io.WriteString(w, `{"ok":true,"channel":{"id":"C1","is_channel":true,"is_member":true,"is_shared":false}}`)
		case "/api/users.info":
			deleted := checks.Add(1) > 1 && mode == "revoked"
			_, _ = fmt.Fprintf(w, `{"ok":true,"user":{"id":"U1","team_id":"T","is_bot":false,"deleted":%t,"is_restricted":false,"is_ultra_restricted":false}}`, deleted)
		case "/api/conversations.replies":
			if mode == "removed" {
				_, _ = io.WriteString(w, `{"ok":true,"messages":[]}`)
				return
			}
			_, _ = fmt.Fprintf(w, `{"ok":true,"messages":[{"ts":"100.001","user":"U1","files":[%s]}]}`, strings.Join(metadata, ","))
		case "/api/files.info":
			file := req.FormValue("file")
			raw := payloads[file]
			_, _ = fmt.Fprintf(w, `{"ok":true,"file":{"id":%q,"mode":"hosted","user":"U1","mimetype":%q,"size":%d,"url_private":"http://%s/files-pri/T-%s/private"}}`, file, http.DetectContentType(raw), len(raw), req.Host, file)
		case "/files-pri/T-F1/private", "/files-pri/T-F2/private", "/files-pri/T-F3/private", "/files-pri/T-F4/private":
			downloads.Add(1)
			file := strings.TrimSuffix(strings.TrimPrefix(req.URL.Path, "/files-pri/T-"), "/private")
			raw := payloads[file]
			if mode == "invalid" || (mode == "second invalid" && file == "F2") {
				_, _ = w.Write(make([]byte, len(raw)))
				return
			}
			_, _ = w.Write(raw)
		case "/responses", "/v1/responses":
			calls.Add(1)
			data, _ := io.ReadAll(req.Body)
			body := string(data)
			if strings.HasSuffix(mode, "text") && !strings.Contains(body, "answer this separately") {
				t.Error("lost the member's question")
			}
			if mode == "text" || mode == "too many with text" || mode == "dm plain text" {
				if strings.Contains(body, "data:image") {
					t.Error("text-only fallback sent image")
				}
			} else {
				if strings.Count(body, "data:image/") != n || strings.Contains(body, "private.") || strings.Contains(body, "files-pri") {
					t.Error("expected one complete batch with no private metadata")
				}
				rest := body
				for i, want := range urls {
					var ok bool
					if _, rest, ok = strings.Cut(rest, want); !ok {
						t.Errorf("missing normalized image %d in upload order", i+1)
					}
				}
			}
			if mode == "model error" {
				http.Error(w, urls[0], http.StatusBadRequest)
				return
			}
			fakeReply(w, "answer")
		case "/api/chat.postMessage":
			var msg map[string]any
			if err := json.NewDecoder(req.Body).Decode(&msg); err != nil {
				t.Error(err)
			}
			if mode != "dm plain text" || msg["channel"] != "D1" || msg["thread_ts"] != "100.001" ||
				msg["markdown_text"] != "answer" || msg["blocks"] != nil || msg["text"] != nil {
				t.Error("unexpected DM content", msg)
			}
			_, _ = io.WriteString(w, `{"ok":true,"channel":"D1","ts":"100.002"}`)
		default:
			t.Error(req.URL.Path)
		}
	}))
	defer server.Close()
	provider := &store.Provider{Name: "primary", OwnerID: a.OwnerID, Scope: store.ScopeGlobal, APIKey: "test", BaseURL: server.URL}
	if err := st.Providers.Create(ctx, provider); err != nil {
		t.Fatal(err)
	}
	ac, err := st.AgentConfigs.Get(ctx, a.AgentConfigID)
	if err != nil {
		t.Fatal(err)
	}
	ac.Model, ac.ProviderID, ac.Behavior.Vision = "gpt-test", provider.ID, true
	if err := st.AgentConfigs.Update(ctx, ac.ID, ac, nil); err != nil {
		t.Fatal(err)
	}
	openDM := func() {
		t.Helper()
		s.RecordOutcome(&bridge.RunOutcome{RunID: beginDM(t, s, a).ID, ChatReply: "news"})
		post := nextDM(t, s, a)
		if err := s.db.Sending(ctx, post, a.Version); err != nil || post.Kind != "reply" || post.Text != "news" {
			t.Fatal("unexpected scheduled notice", err)
		}
		if err := s.db.Receipt(ctx, post, "posted", "99.001", "", 0); err != nil {
			t.Fatal(err)
		}
	}
	if mode == "dm upgrade" || mode == "dm abandoned" {
		openDM()
	}
	if mode != "disabled" && mode != "dm disabled" && mode != "text" {
		a.ImageReading, a.ImageModel, a.ImageProviderID, a.ImageProviderUpdatedAt = true, ac.Model, provider.ID, provider.UpdatedAt
		if mode == "dm plain text" {
			a.DMApprover = "U2"
		}
		if err := s.db.SaveAccount(ctx, a, "mask"); err != nil {
			t.Fatal(err)
		}
		if err := s.db.Verify(ctx, a); err != nil {
			t.Fatal(err)
		}
	}
	if mode == "dm scheduled" {
		openDM()
	}
	c := &connection{account: *a, client: slack.NewTestClient("bot", "app", server.URL), status: "connected", wake: make(chan struct{}, 1)}
	s.accounts[a.ID] = c
	in := &store.IMInbound{AccountID: a.ID, Version: a.Version, EventType: "message", ChannelID: "C1", UserID: "U1", TS: "100.001", ThreadTS: "100.001", Files: files, ImageFileIDs: ids, Text: "<@U>"}
	if dm {
		in.DM, in.ChannelID, in.Text = true, "D1", ""
	}
	if mode == "dm plain text" {
		in.Files, in.ImageFileIDs = nil, nil
	}
	if strings.HasSuffix(mode, "text") {
		in.Text += " answer this separately"
	}
	if strings.HasPrefix(mode, "too many") || mode == "dm unsupported" {
		in.ImageFileIDs = nil
	}
	for range 2 {
		if err := s.db.Receive(ctx, in); err != nil {
			t.Fatal(err)
		}
	}
	rows, err := s.db.Queue(ctx, a.ID)
	if err != nil || len(rows) != 1 {
		t.Fatal(err, len(rows))
	}
	if err := s.dispatch(ctx, c, a, &rows[0]); err != nil {
		t.Fatal(err)
	}
	if dm && mode != "dm disabled" && mode != "dm unsupported" && mode != "dm plain text" {
		notice := nextDM(t, s, a)
		if notice.Kind != "disclosure" || downloads.Load() != 0 || notice.Text != dmImageNotice || !strings.Contains(notice.Text, "primary model provider") || strings.Contains(notice.Text, "workbench owner") {
			t.Fatal("missing pre-download disclosure")
		}
		if err := s.db.Sending(ctx, notice, a.Version); err != nil {
			t.Fatal(err)
		}
		status, ts := "posted", "100.002"
		if mode == "dm abandoned" {
			status, ts = "unknown", ""
		}
		if err := s.db.Receipt(ctx, notice, status, ts, "", 0); err != nil {
			t.Fatal(err)
		}
		if mode == "dm abandoned" {
			if err := s.db.ResolvePost(ctx, a, notice.ID, notice.Version+1, "abandon", ""); err != nil {
				t.Fatal(err)
			}
		}
		rows, err = s.db.Queue(ctx, a.ID)
		if err != nil || len(rows) != 1 {
			t.Fatal(err, len(rows))
		}
		if err := s.dispatch(ctx, c, a, &rows[0]); err != nil {
			t.Fatal(err)
		}
	}
	var run store.IMRun
	awaitIM(t, func() bool {
		runs, err := s.db.History(ctx, rows[0].SessionID)
		if err != nil {
			t.Fatal(err)
		}
		if len(runs) != 1 || runs[0].Status == "running" {
			return false
		}
		run = runs[0]
		return true
	})
	state, want, model, fetch := "failed", "unavailable", 0, 0
	switch mode {
	case "dm plain text":
		state, want, model = "completed", "", 1
	case "dm", "dm upgrade", "dm scheduled", "channel", "multiple", "three with text", "dm four":
		state, want, model, fetch = "completed", "sent", 1, n
	case "too many":
		want = "multiple"
	case "too many with text":
		state, want, model = "completed", "multiple", 1
	case "dm unsupported":
		want = "unsupported"
	case "disabled", "dm disabled":
		want = "disabled"
	case "text":
		state, want, model = "completed", "disabled", 1
	case "invalid", "second invalid":
		want, fetch = "unsupported", n
	case "model error":
		want, model, fetch = "failed", 1, 1
	}
	if run.Status != state || run.ImageStatus != want || int(calls.Load()) != model || int(downloads.Load()) != fetch {
		t.Fatalf("got status %s image %s calls %d downloads %d", run.Status, run.ImageStatus, calls.Load(), downloads.Load())
	}
	if _, _, err := s.db.RunImages(ctx, &run); err == nil {
		t.Fatal("terminal image retained")
	}
	if want == "sent" {
		if n > 1 && !strings.Contains(run.Input, fmt.Sprintf("[%d images attached to this request only]", n)) {
			t.Fatal("expected the attachment count in the current request")
		}
		sess, err := st.Sessions.Get(ctx, run.SessionID)
		if err != nil || strings.Contains(sess.Name, "private.png") || strings.Contains(sess.Name, "Unread") {
			t.Fatal("session title disclosed or mislabeled the image", err)
		}
	}
	posts, err := s.db.Deliveries(ctx, a.ID, run.SessionID)
	if err != nil || len(posts) == 0 {
		t.Fatal(err)
	}
	if (mode == "dm disabled" || mode == "dm unsupported") && (len(posts) != 1 || posts[0].Text != imageNotice(want)) {
		t.Fatal("an unread attachment should produce only the actionable error", posts)
	}
	if mode == "dm plain text" {
		if len(posts) != 1 || posts[0].Kind != "reply" {
			t.Fatal("unexpected first-contact post", posts)
		}
		if err := s.send(ctx, c, a, &posts[0]); err != nil {
			t.Fatal(err)
		}
	}
	history, _ := json.Marshal([]any{run, posts, run.Result, posts[0].Text})
	if bytes.Contains(history, []byte("data:image")) || bytes.Contains(history, []byte("files-pri/")) {
		t.Fatal("leaked private payload")
	}
	if (mode == "text" || mode == "too many with text") && !strings.Contains(run.Result, imageNotice(want)+"\n\nanswer") {
		t.Fatal("missing text fallback")
	}
}
