package bridge

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"image"
	"image/jpeg"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zzir/agents-go/agents/session"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
	"github.com/zzir/agents-go/cmd/agents-server/internal/testdb"
)

// Read the synthetic challenge off the wire. No answer or color data is
// available to the model except in the actual pixels.
func readChallenge(t *testing.T, body []byte) string {
	t.Helper()
	var request struct {
		Input []struct {
			Content []struct {
				ImageURL string `json:"image_url"`
			}
		}
		Store *bool
	}
	if err := json.Unmarshal(body, &request); err != nil || request.Store == nil || *request.Store || len(request.Input) != 1 || len(request.Input[0].Content) != 2 {
		t.Error("expected only an ephemeral test image and its prompt", err)
		return ""
	}
	data, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(request.Input[0].Content[1].ImageURL, "data:image/png;base64,"))
	if err != nil {
		t.Error(err)
		return ""
	}
	img, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		t.Error(err)
		return ""
	}
	var answer string
	for i := range 6 {
		r, g, b, _ := img.At(i*96+48, 48).RGBA()
		switch {
		case r != 0 && g != 0:
			answer += "Y"
		case b != 0:
			answer += "B"
		case r != 0:
			answer += "R"
		case g != 0:
			answer += "G"
		}
	}
	return answer
}

func TestIMVisionVerification(t *testing.T) {
	ctx := t.Context()
	m, srv := newRecordingModel(t, func(call int, body []byte) []any {
		if call == 1 {
			return sayOutput(readChallenge(t, body))
		}
		return sayOutput("I can read images")
	})
	r, _, _, cfgs := newTaskTestRunner(t)
	ac := &store.AgentConfig{OwnerID: store.LocalUserID, Name: "vision", Model: "gpt-test", ProviderID: testProvider(t, r.db, "endpoint", "secret", srv.URL)}
	if err := cfgs.Create(ctx, ac); err != nil {
		t.Fatal(err)
	}
	if _, _, err := r.VerifyIMVision(ctx, ac.OwnerID, ac.ID); err == nil || m.bodyOfCall(1) != "" {
		t.Fatal("tested an agent without Vision")
	}
	ac.Behavior.Vision = true
	if err := cfgs.Update(ctx, ac.ID, ac, nil); err != nil {
		t.Fatal(err)
	}
	got, pv, err := r.VerifyIMVision(ctx, ac.OwnerID, ac.ID)
	if err != nil || got.ID != ac.ID || got.Model != ac.Model || pv.ID != ac.ProviderID || pv.UpdatedAt.IsZero() || pv.APIKey != "" || pv.BaseURL != "" {
		t.Fatal("image challenge failed or exposed endpoint credentials", err)
	}
	if _, _, err := r.VerifyIMVision(ctx, ac.OwnerID, ac.ID); err == nil {
		t.Fatal("accepted a text-only response as vision capability")
	}
}

func startIMImage(t *testing.T, r *Runner, ac *store.AgentConfig, workspaceID string) (*store.IMRun, *RunOutcome) {
	t.Helper()
	ctx := t.Context()
	ac.Memory.Tools, ac.Behavior.Vision = true, true
	if err := r.Deps.AgentConfigs.Update(ctx, ac.ID, ac, nil); err != nil {
		t.Fatal(err)
	}
	pv, err := AgentProvider(ctx, r.Deps, ac)
	if err != nil {
		t.Fatal(err)
	}
	a := &store.IMAccount{OwnerID: store.LocalUserID, Name: "vision", Enabled: true, AgentConfigID: ac.ID, WorkspaceID: workspaceID, BotToken: "bot", AppToken: "app",
		ImageReading: true, ImageModel: ac.Model, ImageProviderID: ac.ProviderID, ImageProviderUpdatedAt: pv.UpdatedAt}
	db := r.Deps.IM
	if err := testdb.CreateIMAccount(ctx, db, a, "mask"); err != nil {
		t.Fatal(err)
	}
	a.TeamID, a.AppID, a.BotID, a.BotUserID = "T1", "A1", "B1", "U1"
	if err := db.Verify(ctx, a); err != nil {
		t.Fatal(err)
	}
	in := &store.IMInbound{AccountID: a.ID, Version: a.Version, EventType: "message", ChannelID: "D123", TS: "42.0", ThreadTS: "42.0", UserID: "U123", DM: true,
		Text: "describe", Files: store.StringList{"first.png", "second.jpg"}, ImageFileIDs: []string{"FPRIVATE1", "FPRIVATE2"}}
	sess, row := attachIMThread(t, r, a, in, "image notice")
	posts, err := db.NextPosts(ctx, a.ID)
	if err != nil || len(posts) != 1 || posts[0].Kind != "disclosure" {
		t.Fatal("missing DM disclosure", err)
	}
	if err := db.Sending(ctx, &posts[0], a.Version); err != nil {
		t.Fatal(err)
	}
	if err := db.Receipt(ctx, &posts[0], "posted", "42.1", "", 0); err != nil {
		t.Fatal(err)
	}
	row.InputID, row.ImageStatus = in.ID, "pending"
	picture, _, err := visionChallenge()
	if err != nil {
		t.Fatal(err)
	}
	var second bytes.Buffer
	if err := jpeg.Encode(&second, image.NewGray(image.Rect(0, 0, 2, 3)), nil); err != nil {
		t.Fatal(err)
	}
	r.IMImages = func(ctx context.Context, run *store.IMRun) ([]IMImage, error) {
		ids, _, err := db.RunImages(ctx, run)
		if err != nil || !slices.Equal(ids, in.ImageFileIDs) {
			t.Error("cannot load the pending image", err)
			return nil, ErrIMVision
		}
		return []IMImage{{Data: picture, MIME: "image/png"}, {Data: second.Bytes(), MIME: "image/jpeg"}}, nil
	}
	r.IMImageSent = func(ctx context.Context, run *store.IMRun) error { return db.SetImageStatus(ctx, run, "sent") }
	settled := r.IMOutcome
	done := make(chan *RunOutcome, 1)
	r.IMOutcome = func(out *RunOutcome) { settled(out); done <- out }
	if _, err := r.StartIMRun(row.ID, sess.ID, ac.ID, sess.WorkspaceID, row.Input, func() error { return db.Claim(ctx, row) }); err != nil {
		t.Fatal(err)
	}
	select {
	case out := <-done:
		r.hub.waitDone(row.ID, time.Now().Add(5*time.Second))
		return row, out
	case <-time.After(10 * time.Second):
		t.Fatal("image run did not settle")
		return nil, nil
	}
}

func assertNoImage(t *testing.T, r *Runner, sessionID string, finishedRunIDs ...string) {
	t.Helper()
	ctx := t.Context()
	entries, err := mustStore(t, r.db, sessionID).Entries(ctx, session.Cursor{})
	if err != nil || len(entries) == 0 {
		t.Fatal("missing history", err)
	}
	traces, err := r.Deps.Traces.ListBySession(ctx, sessionID, "", 0)
	if err != nil {
		t.Fatal(err)
	}
	pending, err := r.Deps.PendingApprovals.ListBySession(ctx, sessionID)
	if err != nil {
		t.Fatal(err)
	}
	var replay []SeqEnvelope
	for _, runID := range finishedRunIDs {
		info, ok := r.hub.Info(runID)
		if !ok || info.LastSeq == 0 {
			t.Fatal("empty stream")
		}
		copied := make(chan struct{})
		cancel, done, ok := r.hub.SubscribeSeq(runID, 0, func(item SeqEnvelope) {
			replay = append(replay, item)
			if item.Seq == info.LastSeq {
				close(copied)
			}
		})
		if !ok {
			t.Fatal("missing stream")
		}
		select {
		case <-copied:
			cancel()
			<-done
		case <-time.After(5 * time.Second):
			cancel()
			t.Fatal("stream did not finish")
		}
	}
	data, err := json.Marshal([]any{entries, traces, pending, replay})
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range pending {
		data = append(data, p.State...)
	}
	for _, s := range []string{"data:image/", "iVBORw0KGgo", "/9j/", "FPRIVATE", "private-url"} {
		if bytes.Contains(data, []byte(s)) {
			t.Fatal("private image leaked to history, approval, traces or websocket")
		}
	}
}

func assertImagePair(t *testing.T, body string) {
	t.Helper()
	first, last := strings.Index(body, "data:image/png;base64,"), strings.Index(body, "data:image/jpeg;base64,")
	if first < 0 || last <= first || strings.Count(body, "data:image/") != 2 {
		t.Fatal("expected one PNG followed by one JPEG")
	}
}

func TestIMVisionOnlyCurrentRun(t *testing.T) {
	ctx := t.Context()
	m, srv := newRecordingModel(t, func(int, []byte) []any { return sayOutput("done") })
	r, _, ac := trustFixture(t, srv.URL)
	row, out := startIMImage(t, r, ac, "")
	body := m.bodyOfCall(1)
	assertImagePair(t, body)
	if out.ErrCode != "" || out.FinalText != "done" || !strings.Contains(body, `"store":false`) || strings.Contains(body, "FPRIVATE") {
		t.Fatalf("failed private request: %s %s", out.ErrCode, out.ErrMessage)
	}
	stored, err := r.Deps.IM.GetRun(ctx, row.ID)
	if err != nil || stored.ImageStatus != "sent" {
		t.Fatal("unexpected image status", err)
	}
	assertNoImage(t, r, row.SessionID, row.ID)
	dst := &store.Session{ID: store.NewID(), OwnerID: store.LocalUserID, Name: "fork"}
	runs, err := store.NewEntryStoreFor(r.db, mustRef(t, r.db, row.SessionID)).ForkSession(ctx, dst, "", false)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Deps.Traces.ForkBySession(ctx, row.SessionID, dst.ID, runs); err != nil {
		t.Fatal(err)
	}
	assertNoImage(t, r, dst.ID)

	// The terminal event can precede IM settlement. Wait for onDone before closing the test database.
	done := make(chan *RunOutcome, 1)
	_, err = r.StartRun(row.SessionID, "", "", RunInput{Intent: "local", Text: "next turn"}, nil, func(o *RunOutcome) { done <- o })
	if err != nil {
		t.Fatal(err)
	}
	select {
	case result := <-done:
		if result.ErrCode != "" || result.FinalText != "done" {
			t.Fatalf("next turn returned %q with error %q", result.FinalText, result.ErrCode)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("next turn did not finish")
	}
	if next := m.bodyOfCall(2); !strings.Contains(next, "next turn") || strings.Contains(next, "data:image/") {
		t.Fatal("image escaped to the next turn")
	}
}

func TestIMVisionNeverRedirectOrFallback(t *testing.T) {
	var leaked atomic.Bool
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { leaked.Store(true) }))
	defer other.Close()
	destination := other.URL + "/private-url"
	primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		http.Redirect(w, req, destination, http.StatusTemporaryRedirect)
	}))
	defer primary.Close()
	r, _, ac := trustFixture(t, primary.URL)
	ac.Resilience.FallbackModels = store.FallbackModels{{ProviderID: testProvider(t, r.db, "other", "k", other.URL)}}
	row, out := startIMImage(t, r, ac, "")
	if leaked.Load() || out.ErrCode != CodeIMImage || strings.Contains(out.ErrMessage, "private-url") {
		t.Fatalf("image escaped its primary endpoint or failed unsafely: %q", out.ErrCode)
	}
	assertNoImage(t, r, row.SessionID, row.ID)
}

func TestIMVisionSanitizeModelError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		body, _ := io.ReadAll(req.Body)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{"message": "private-url " + string(body)}})
	}))
	defer srv.Close()
	r, _, ac := trustFixture(t, srv.URL)
	row, out := startIMImage(t, r, ac, "")
	if out.ErrCode != CodeIMImage || strings.Contains(out.ErrMessage, "private-url") || strings.Contains(out.ErrMessage, "data:image/") {
		t.Fatal("model error relayed request")
	}
	assertNoImage(t, r, row.SessionID, row.ID)
}

func TestIMVisionApprovalRequiresFreshAccess(t *testing.T) {
	for _, change := range []string{"none", "removed", "provider", "model"} {
		t.Run(change, func(t *testing.T) {
			ctx := t.Context()
			m, srv := newRecordingModel(t, func(call int, _ []byte) []any {
				if call == 1 {
					return callOutput("check", "exec_command", `{"cmd":"echo hello","timeout_seconds":0,"workdir":"","session_id":""}`)
				}
				return sayOutput("done")
			})
			r, sess, ac := trustFixture(t, srv.URL)
			row, out := startIMImage(t, r, ac, sess.WorkspaceID)
			if !out.Interrupted {
				t.Fatalf("expected approval: %s %s", out.ErrCode, out.ErrMessage)
			}
			assertImagePair(t, m.bodyOfCall(1))
			call := pausedCommand(t, r, row.SessionID, row.ID)
			assertNoImage(t, r, row.SessionID)
			switch change {
			case "provider":
				pv, err := r.Deps.Providers.Get(ctx, ac.ProviderID)
				if err != nil {
					t.Fatal(err)
				}
				pv.BaseURL += "/edited"
				if err := r.Deps.Providers.Update(ctx, pv.ID, pv, nil); err != nil {
					t.Fatal(err)
				}
			case "model":
				ac.Model = "new-model"
				if err := r.Deps.AgentConfigs.Update(ctx, ac.ID, ac, nil); err != nil {
					t.Fatal(err)
				}
			}
			fresh, err := NewRunner(ctx, r.db, r.Deps)
			if err != nil {
				t.Fatal(err)
			}
			fresh.IMOutcome, fresh.IMImageSent = r.IMOutcome, r.IMImageSent
			fresh.IMCheck = func(context.Context, *store.IMRun) error { return nil }
			var checked atomic.Bool
			fresh.IMImages = func(ctx context.Context, run *store.IMRun) ([]IMImage, error) {
				checked.Store(true)
				if change != "none" {
					return nil, errors.New("private-url")
				}
				return r.IMImages(ctx, run)
			}
			out = decide(t, fresh, row.ID, call, ApprovalOnce)
			fresh.hub.waitDone(row.ID, time.Now().Add(5*time.Second))
			if change == "none" {
				body := m.bodyOfCall(2)
				assertImagePair(t, body)
				if !checked.Load() || out.ErrCode != "" || out.FinalText != "done" ||
					strings.Index(body, "data:image/jpeg;base64,") > strings.Index(body, "function_call_output") {
					t.Fatalf("did not re-attach image after approval: %q %s", out.ErrCode, out.ErrMessage)
				}
			} else {
				if checked.Load() != (change == "removed") || m.bodyOfCall(2) != "" || out.ErrCode != CodeIMImage || strings.Contains(out.ErrMessage, "private-url") {
					t.Fatalf("resume did not recheck or sanitize: %s", out.ErrCode)
				}
				if rec, err := r.Deps.IM.GetRun(ctx, row.ID); err != nil || rec.Status != "failed" {
					t.Fatal("revoked approval remained active", err)
				}
			}
			if _, err := r.Deps.PendingApprovals.Get(ctx, row.ID); !errors.Is(err, store.ErrNotFound) {
				t.Fatal("stale approval survived", err)
			}
			assertNoImage(t, fresh, row.SessionID, row.ID)
		})
	}
}
