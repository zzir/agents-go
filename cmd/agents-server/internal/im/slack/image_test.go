package slack

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zzir/agents-go/cmd/agents-server/internal/imlimits"
)

func TestImageCandidate(t *testing.T) {
	const file = `{"id":"F1","name":"screenshot.png","user":"U2","source_team":"T1","user_team":"T1","mode":"hosted","mimetype":"image/png","url_private":"private-url"}`
	for _, msg := range []string{
		`{"type":"message","channel_type":"im","channel":"D1","user":"U2","ts":"123.000001","subtype":"file_share","files":[%s]}`,
		`{"type":"app_mention","channel":"C1","user":"U2","ts":"123.000002","thread_ts":"123.000001","files":[%s]}`,
	} {
		event, ok := eventFrame(fmt.Sprintf(msg, file)).event(installation)
		if !ok || !slices.Equal(event.ImageFileIDs, []string{"F1"}) || len(event.Files) != 1 || event.Files[0] != "screenshot.png" || strings.Contains(fmt.Sprint(event), "private-url") {
			t.Fatal("image event must retain only its eligible file ID and filename")
		}
		var files []string
		ids := []string{"F4", "F3", "F2", "F1"}
		for i, id := range ids {
			files = append(files, strings.Replace(file, "F1", id, 1))
			e, ok := eventFrame(fmt.Sprintf(msg, strings.Join(files, ","))).event(installation)
			if !ok || !slices.Equal(e.ImageFileIDs, ids[:i+1]) || len(e.Files) != i+1 {
				t.Fatal("attachment order must follow Slack even when filenames are identical")
			}
		}
		for _, invalid := range []string{
			strings.Join(files, ",") + "," + strings.Replace(file, "F1", "F5", 1),
			file + "," + strings.Replace(files[0], "U2", "U3", 1),
			files[0] + "," + strings.Replace(file, "image/png", "application/pdf", 1),
			file + "," + file, `{"name":"old.png"}`, strings.Replace(file, "F1", "F1/private", 1),
			strings.Replace(file, "U2", "U3", 1), strings.Replace(file, "hosted", "external", 1),
			strings.Replace(file, "image/png", "image/svg+xml", 1), strings.Replace(file, "T1", "T2", 1),
			strings.Replace(file, `"user_team":"T1"`, `"user_team":"T2"`, 1),
			strings.Replace(file, "{", `{"is_external":true,`, 1),
			strings.Replace(file, "{", `{"file_access":"check_file_info",`, 1),
		} {
			e, ok := eventFrame(fmt.Sprintf(msg, invalid)).event(installation)
			if !ok || len(e.ImageFileIDs) != 0 || len(e.Files) == 0 {
				t.Errorf("unsupported file must remain unread: %s", invalid)
			}
		}
	}
	for _, extra := range []string{`"team":"T2"`, `"bot_id":"B2","app_id":"A2"`, `"bot_profile":{"user_id":"U2"}`} {
		msg := strings.Replace(mention, "{", `{`+extra+`,"files":[`+file+`],`, 1)
		if e, ok := eventFrame(msg).event(installation); ok && len(e.ImageFileIDs) != 0 {
			t.Error("non-human or foreign image retained", extra)
		}
	}
}

func TestImageDownloadOrigin(t *testing.T) {
	c := New("bot", "app")
	const valid = "https://files.slack.com/files-pri/T1-F1/download/report.png"
	if !c.validDownload(valid+"?ticket=value", "T1", "F1") {
		t.Fatal("rejected a hosted image")
	}
	for _, change := range [][2]string{
		{"https:", "http:"}, {"files.slack.com", "files.slack.com.other.example"},
		{"files.slack.com", "user@files.slack.com"}, {"files.slack.com", "files.slack.com:8080"},
		{"files.slack.com", "slack.com"}, {"files.slack.com", "127.0.0.1"},
		{"files-pri", "files"}, {"T1-F1", "T1-F12"}, {"T1-F1", "T2-F1"},
		{"download", "%2e%2e"}, {"download", "%5c"}, {"report.png", "file#private"},
	} {
		if c.validDownload(strings.Replace(valid, change[0], change[1], 1), "T1", "F1") {
			t.Error("untrusted private image URL accepted", change)
		}
	}
}

func TestImageReadPreflight(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		t.Error("preflight rejection must not contact Slack")
		w.WriteHeader(http.StatusForbidden)
	}))
	defer s.Close()
	c := NewTestClient("bot", "app", s.URL)
	c.identity.Store(&installation)
	req := ImageRequest{Team: "T1", Channel: "C1", Thread: "123.000001", TS: "123.000002", User: "U2", FileIDs: []string{"F1"}}
	consume := func([]byte, string) error { return nil }
	if err := c.ReadImages(t.Context(), req, nil); err == nil {
		t.Error("missing image consumer accepted")
	}
	for _, mutate := range []func(*ImageRequest){
		func(q *ImageRequest) { q.FileIDs = nil },
		func(q *ImageRequest) { q.FileIDs = []string{"F1", "F2", "F1"} },
		func(q *ImageRequest) { q.FileIDs = []string{"F1", "F2", "F3", "F4", "F5"} },
		func(q *ImageRequest) { q.FileIDs = []string{"F1", "F2/bad"} },
		func(q *ImageRequest) { q.TS = "123.000000" },
		func(q *ImageRequest) { q.Team = "T2" }, func(q *ImageRequest) { q.User = "" },
		func(q *ImageRequest) { q.Channel = "C1 C2" }, func(q *ImageRequest) { q.Thread = "other" },
	} {
		q := req
		mutate(&q)
		if err := c.ReadImages(t.Context(), q, consume); err == nil {
			t.Error("invalid image binding accepted")
		}
	}
	c.setScopes("chat:write, files:write")
	if err := c.ReadImages(t.Context(), req, consume); err == nil || err.Error() != "slack: missing_scope" {
		t.Error("reading with a write-only token", err)
	}
}

func TestReadImage(t *testing.T) {
	// Every failure has a precise last allowed request. In particular, a
	// missing original share must not cause a metadata lookup or download.
	for _, tc := range []struct {
		mode, code string
		calls      int32
	}{
		{"png", "", 3}, {"dm-jpeg", "", 3},
		{"missing", "image_unavailable", 1}, {"wrong-parent", "image_unavailable", 1},
		{"wrong-share", "image_unavailable", 1}, {"wrong-member", "image_unavailable", 1},
		{"wrong-channel", "image_unavailable", 1}, {"wrong-file", "image_unavailable", 1},
		{"bot", "image_unavailable", 1}, {"deleted", "image_unavailable", 1},
		{"no-scope", "missing_scope", 2}, {"remote", "image_unavailable", 2},
		{"foreign", "image_unavailable", 2}, {"other-owner", "image_unavailable", 2},
		{"other-id", "image_unavailable", 2}, {"untrusted-url", "image_unavailable", 2},
		{"unsupported", "image_unavailable", 2}, {"zero", "image_unavailable", 2},
		{"too-large", "image_too_large", 2}, {"spoofed-type", "invalid_image", 3},
		{"size-mismatch", "invalid_image", 3}, {"long-header", "image_unavailable", 3},
		{"chunked-limit", "invalid_image", 3}, {"redirect", "image_unavailable", 3},
		{"timeout", "image_unavailable", 3},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			req := ImageRequest{Team: "T1", Channel: "C1", Thread: "123.000001", TS: "123.000002", User: "U2", FileIDs: []string{"F1"}}
			img := image.NewRGBA(image.Rect(0, 0, 3, 2))
			var payload bytes.Buffer
			mime := "image/png"
			if tc.mode == "dm-jpeg" {
				req.Channel, req.TS, mime = "D1", req.Thread, "image/jpeg"
				if err := jpeg.Encode(&payload, img, nil); err != nil {
					t.Fatal(err)
				}
			} else if err := png.Encode(&payload, img); err != nil {
				t.Fatal(err)
			}
			var calls atomic.Int32
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				n := calls.Add(1)
				if r.Header.Get("Authorization") != "Bearer bot" {
					t.Error("expected the installation's bot token")
				}
				switch r.URL.Path {
				case "/api/conversations.replies":
					if n != 1 || r.Method != http.MethodPost || r.FormValue("channel") != req.Channel || r.FormValue("ts") != req.Thread ||
						r.FormValue("oldest") != req.TS || r.FormValue("latest") != req.TS || r.FormValue("inclusive") != "true" {
						t.Error("lookup must target the exact message in the original thread")
					}
					m := map[string]any{"channel": req.Channel, "thread_ts": req.Thread, "ts": req.TS, "user": req.User, "subtype": "file_share"}
					f := map[string]any{"id": req.FileIDs[0], "user": req.User}
					m["files"] = []any{f}
					switch tc.mode {
					case "missing":
						_, _ = io.WriteString(w, `{"ok":true,"messages":[]}`)
						return
					case "dm-jpeg":
						delete(m, "thread_ts")
					case "wrong-parent":
						m["thread_ts"] = "123.000000"
					case "wrong-share":
						m["ts"] = "123.000003"
					case "wrong-member":
						m["user"] = "U3"
					case "wrong-channel":
						m["channel"] = "C2"
					case "wrong-file":
						f["id"] = "F2"
					case "bot":
						m["bot_profile"] = map[string]string{"app_id": "A2"}
					case "deleted":
						m["subtype"] = "tombstone"
					}
					_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "messages": []any{m}})
				case "/api/files.info":
					if n != 2 || r.Method != http.MethodPost || r.FormValue("file") != req.FileIDs[0] {
						t.Error("metadata lookup mismatch")
					}
					path := "http://" + r.Host + "/files-pri/T1-F1/download/report?ticket=hidden"
					f := map[string]any{
						"id": req.FileIDs[0], "user": req.User, "source_team": req.Team, "mode": "hosted", "mimetype": mime,
						"size": payload.Len(), "url_private_download": path, "url_private": "http://" + r.Host + "/wrong",
					}
					switch tc.mode {
					case "dm-jpeg":
						delete(f, "url_private_download")
						f["url_private"] = path
					case "no-scope":
						_, _ = io.WriteString(w, `{"ok":false,"error":"missing_scope"}`)
						return
					case "remote":
						f["is_external"] = true
					case "foreign":
						f["source_team"] = "T2"
					case "other-owner":
						f["user"] = "U3"
					case "other-id":
						f["id"] = "F2"
					case "untrusted-url":
						f["url_private_download"] = strings.Replace(path, "T1-F1", "T1-F2", 1)
					case "unsupported":
						f["mimetype"] = "image/gif"
					case "zero":
						f["size"] = 0
					case "too-large":
						f["size"] = imlimits.MaxImageBytes + 1
					case "spoofed-type":
						f["mimetype"] = "image/jpeg"
					case "size-mismatch":
						f["size"] = payload.Len() + 1
					}
					_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "file": f})
				case "/files-pri/T1-F1/download/report":
					if n != 3 || r.Method != http.MethodGet {
						t.Error("unexpected download request")
					}
					switch tc.mode {
					case "redirect":
						http.Redirect(w, r, "/redirect-target", http.StatusTemporaryRedirect)
					case "long-header":
						w.Header().Set("Content-Length", strconv.Itoa(imlimits.MaxImageBytes+1))
					case "chunked-limit":
						w.(http.Flusher).Flush()
						_, _ = w.Write(make([]byte, imlimits.MaxImageBytes+1))
					case "timeout":
						<-r.Context().Done()
					default:
						_, _ = w.Write(payload.Bytes())
					}
				default:
					t.Error("followed a redirect or requested an untrusted download")
				}
			}))
			defer s.Close()
			c := NewTestClient("bot", "app", s.URL)
			c.identity.Store(&installation)
			c.setScopes("files:read, chat:write")
			if tc.mode == "timeout" {
				c.http.Timeout = 500 * time.Millisecond
			}
			var body []byte
			var kind string
			err := c.ReadImages(t.Context(), req, func(data []byte, mime string) error {
				body, kind = data, mime
				return nil
			})
			if tc.code == "" {
				if err != nil || kind != mime || !bytes.Equal(body, payload.Bytes()) {
					t.Fatal("unexpected image", kind, err)
				}
			} else if e, ok := errors.AsType[*Error](err); !ok || e.Code != tc.code || e.Terminal || kind != "" || body != nil ||
				strings.Contains(err.Error(), "hidden") || strings.Contains(err.Error(), "bot") {
				t.Fatal("unsafe or incorrect image error", err)
			}
			if got := calls.Load(); got != tc.calls {
				t.Errorf("got %d requests, want %d", got, tc.calls)
			}
		})
	}
}

func TestReadImages(t *testing.T) {
	q := ImageRequest{Team: "T1", Channel: "C1", Thread: "123.000001", TS: "123.000002", User: "U2", FileIDs: []string{"F3", "F1", "F4", "F2"}}
	var pngData, jpegData bytes.Buffer
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	if err := png.Encode(&pngData, img); err != nil {
		t.Fatal(err)
	}
	if err := jpeg.Encode(&jpegData, img, nil); err != nil {
		t.Fatal(err)
	}
	payloads := [][]byte{pngData.Bytes(), jpegData.Bytes(), jpegData.Bytes(), pngData.Bytes()}
	errDecode := errors.New("cannot decode")
	for _, tc := range []struct {
		mode, code string
		calls      int32
		consumed   int
	}{
		{"mixed", "", 9, 4},
		{"removed", "image_unavailable", 1, 0},
		{"reordered", "image_unavailable", 1, 0},
		{"replaced", "image_unavailable", 1, 0},
		{"different-uploader", "image_unavailable", 1, 0},
		{"last-owner", "image_unavailable", 5, 0},
		{"last-url", "image_unavailable", 5, 0},
		{"aggregate-size", "image_too_large", 5, 0},
		{"corrupt-second", "invalid_image", 7, 1},
		{"decode-second", "decode", 7, 2},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			var calls atomic.Int32
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				n := int(calls.Add(1))
				switch {
				case n == 1:
					if r.URL.Path != "/api/conversations.replies" {
						t.Error("must recheck the original share first")
					}
					m := wireMessage{TS: q.TS, Channel: q.Channel, ThreadTS: q.Thread, User: q.User}
					for _, id := range q.FileIDs {
						m.Files = append(m.Files, wireFile{ID: id, User: q.User})
					}
					switch tc.mode {
					case "removed":
						m.Files = m.Files[:3]
					case "reordered":
						m.Files[0], m.Files[1] = m.Files[1], m.Files[0]
					case "replaced":
						m.Files[2].ID = "F7"
					case "different-uploader":
						m.Files[1].User = "U3"
					}
					_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "messages": []wireMessage{m}})
				case n <= 5:
					i := n - 2
					id := q.FileIDs[i]
					if r.URL.Path != "/api/files.info" || r.FormValue("file") != id {
						t.Error("expected metadata for each image before any download")
					}
					f := map[string]any{
						"id": id, "user": q.User, "mode": "hosted", "mimetype": http.DetectContentType(payloads[i]),
						"size": len(payloads[i]), "url_private": "http://" + r.Host + "/files-pri/T1-" + id + "/image",
					}
					if tc.mode == "aggregate-size" {
						f["size"] = imlimits.MaxBatchBytes/4 + 1
					}
					if i == 3 {
						switch tc.mode {
						case "last-owner":
							f["user"] = "U3"
						case "last-url":
							f["url_private"] = "http://" + r.Host + "/files-pri/T1-F1/image"
						}
					}
					_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "file": f})
				case n <= 9:
					i := n - 6
					if r.Method != http.MethodGet || r.URL.Path != "/files-pri/T1-"+q.FileIDs[i]+"/image" {
						t.Error("download order changed")
					}
					data := payloads[i]
					if i == 1 && tc.mode == "corrupt-second" {
						data = data[:1]
					}
					_, _ = w.Write(data)
				default:
					t.Error("unexpected request")
				}
			}))
			defer s.Close()
			c := NewTestClient("bot", "app", s.URL)
			var seen int
			err := c.ReadImages(t.Context(), q, func(data []byte, mime string) error {
				if !bytes.Equal(data, payloads[seen]) || mime != http.DetectContentType(payloads[seen]) {
					t.Error("wrong image or MIME type")
				}
				seen++
				if tc.mode == "decode-second" && seen == 2 {
					return errDecode
				}
				return nil
			})
			switch tc.code {
			case "":
				if err != nil {
					t.Fatal(err)
				}
			case "decode":
				if !errors.Is(err, errDecode) {
					t.Fatal("consumer failure was lost", err)
				}
			default:
				if e, ok := errors.AsType[*Error](err); !ok || e.Code != tc.code {
					t.Fatal("unexpected image error", err)
				}
			}
			if seen != tc.consumed || calls.Load() != tc.calls {
				t.Errorf("got %d callbacks, %d requests, expected %d and %d", seen, calls.Load(), tc.consumed, tc.calls)
			}
		})
	}
}
