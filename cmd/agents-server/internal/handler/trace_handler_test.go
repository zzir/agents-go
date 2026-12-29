package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"reflect"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/zzir/agents-go/cmd/agents-server/internal/settings"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
	"github.com/zzir/agents-go/cmd/agents-server/internal/testdb"
)

// The listing the trace panel opens with leaves the payload out and says so;
// one span is fetched whole on demand, 404 when it is not there.
func TestTraceListingSummaryAndSpan(t *testing.T) {
	testdb.SkipOnPostgres(t)
	gin.SetMode(gin.TestMode)
	ctx := context.Background()
	db := testdb.New(t)
	traces := store.NewTraceStore(db)
	gen := &store.TraceEvent{SessionID: "s1", RunID: "r1", Kind: "span", SpanID: "sp1", Name: "generation", Detail: "generation",
		Data: `{"model":"m","input_tokens":5,"input":[{"role":"user","content":"long"}]}`}
	genData := gen.Data // Insert leaves the row's metadata in Data
	if err := traces.Insert(ctx, gen); err != nil {
		t.Fatal(err)
	}
	h := NewTraceHandler(traces, settings.NewReader(store.NewSettingStore(db)))
	engine := newTestEngine()
	engine.GET("/sessions/:id/traces", wrap(h.ListBySession))
	engine.GET("/sessions/:id/traces/:span_id", wrap(h.GetBySpan))

	var rows []store.TraceEvent
	before := db.DBStats().Queries
	w := doJSON(t, engine, http.MethodGet, "/sessions/s1/traces?summary=true", "")
	if got := db.DBStats().Queries - before; got != 1 {
		t.Fatalf("summary made %d queries, want only the trace rows", got)
	}
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &rows) != nil || len(rows) != 1 {
		t.Fatalf("summary: %d %s", w.Code, w.Body.String())
	}
	if !rows[0].PayloadOmitted || !traceJSONEqual(rows[0].Data, `{"model":"m","input_tokens":5}`) {
		t.Fatalf("summary row = %+v", rows[0])
	}
	rows = nil // a fresh decode: Unmarshal keeps fields the JSON omits
	w = doJSON(t, engine, http.MethodGet, "/sessions/s1/traces", "")
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &rows) != nil || len(rows) != 1 || !traceJSONEqual(rows[0].Data, genData) || rows[0].PayloadOmitted {
		t.Fatalf("full listing: %d %s", w.Code, w.Body.String())
	}
	var one store.TraceEvent
	w = doJSON(t, engine, http.MethodGet, "/sessions/s1/traces/sp1", "")
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &one) != nil || !traceJSONEqual(one.Data, genData) {
		t.Fatalf("span: %d %s", w.Code, w.Body.String())
	}
	if w := doJSON(t, engine, http.MethodGet, "/sessions/s1/traces/nope", ""); w.Code != http.StatusNotFound {
		t.Fatalf("missing span: %d", w.Code)
	}
}

// traceJSONEqual compares two documents as values: a rebuilt payload orders
// its keys.
func traceJSONEqual(a, b string) bool {
	var va, vb any
	if json.Unmarshal([]byte(a), &va) != nil || json.Unmarshal([]byte(b), &vb) != nil {
		return a == b
	}
	return reflect.DeepEqual(va, vb)
}

// A span's attachments come back with URLs against the current public base —
// the store contributes the rows, the handler the deployment fact.
func TestTraceSpanAttachmentURLs(t *testing.T) {
	testdb.SkipOnPostgres(t)
	gin.SetMode(gin.TestMode)
	ctx := context.Background()
	db := testdb.New(t)
	traces := store.NewTraceStore(db)
	settingStore := store.NewSettingStore(db)
	if err := settingStore.Set(ctx, settings.KeyS3PublicBaseURL, "https://cdn.example/"); err != nil {
		t.Fatal(err)
	}
	a := &store.Attachment{OwnerID: store.LocalUserID, Key: "attachments/u/a.png", Mime: "image/png", Size: 10}
	if err := store.NewAttachmentStore(db).Create(ctx, a); err != nil {
		t.Fatal(err)
	}
	gen := &store.TraceEvent{SessionID: "s1", RunID: "r1", Kind: "span", SpanID: "sp1", Name: "generation", Detail: "generation",
		Data: `{"model":"m","input":[{"type":"message","role":"user","content":[{"type":"input_image","image_url":"` + store.AttachmentSentinelURL(a.ID) + `"}]}]}`}
	if err := traces.Insert(ctx, gen); err != nil {
		t.Fatal(err)
	}
	h := NewTraceHandler(traces, settings.NewReader(settingStore))
	engine := newTestEngine()
	engine.GET("/sessions/:id/traces/:span_id", wrap(h.GetBySpan))

	var one struct {
		Attachments []struct{ ID, URL string } `json:"attachments"`
	}
	w := doJSON(t, engine, http.MethodGet, "/sessions/s1/traces/sp1", "")
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &one) != nil {
		t.Fatalf("span: %d %s", w.Code, w.Body.String())
	}
	if len(one.Attachments) != 1 || one.Attachments[0].ID != a.ID || one.Attachments[0].URL != "https://cdn.example/attachments/u/a.png" {
		t.Fatalf("attachments = %+v, want the row with its public URL", one.Attachments)
	}
}

// A prior run can resume after newer runs have started. Only each run's first
// row controls pagination. All of its later rows belong on the same page.
func TestTraceSummaryPagesByRun(t *testing.T) {
	db := testdb.New(t)
	traces := store.NewTraceStore(db)
	h := NewTraceHandler(traces, settings.NewReader(store.NewSettingStore(db)))
	engine := newTestEngine()
	engine.GET("/sessions/:id/traces", wrap(h.ListBySession))
	sessionID, a, b, c := store.NewID(), store.NewID(), store.NewID(), store.NewID()
	insert := func(sid, run, parent, span string) {
		t.Helper()
		ev := &store.TraceEvent{SessionID: sid, RunID: run, ParentRunID: parent, Kind: "span", SpanID: span,
			Name: "generation", Data: `{"input":[{"role":"user","content":"text"}]}`}
		if err := traces.Insert(t.Context(), ev); err != nil {
			t.Fatal(err)
		}
	}
	insert(sessionID, a, "", "a")
	insert(sessionID, b, a, "b")
	insert(sessionID, c, "", "c")
	insert(sessionID, a, "", "a-resumed")
	insert(sessionID, b, a, "b-resumed")
	insert(store.NewID(), b, a, "foreign")
	path := "/sessions/" + sessionID + "/traces?"
	get := func(query string, spans ...string) []store.TraceEvent {
		t.Helper()
		before := db.DBStats().Queries
		w := doJSON(t, engine, http.MethodGet, path+"summary=true&"+query, "")
		var rows []store.TraceEvent
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &rows) != nil || len(rows) != len(spans) || rows == nil {
			t.Fatalf("%s: %d %s, want %v", query, w.Code, w.Body, spans)
		}
		if n := db.DBStats().Queries - before; n != 1 {
			t.Fatalf("%s made %d queries, want only the trace rows", query, n)
		}
		for i, span := range spans {
			if rows[i].SpanID != span || !rows[i].PayloadOmitted {
				t.Fatalf("%s row %d = %+v, want %s summary", query, i, rows[i], span)
			}
		}
		return rows
	}
	latest := get("run_limit=2", "b", "c", "b-resumed")
	if latest[0].ParentRunID != a {
		t.Fatalf("parent run = %q, want %q", latest[0].ParentRunID, a)
	}
	older := get("run_limit=2&before_id="+latest[0].ID, "a", "a-resumed")
	get("run_limit=2&before_id=" + older[0].ID)
	get("limit=2", "a-resumed", "b-resumed")
	for _, query := range []string{"run_limit=2", "summary=true&run_limit=0", "summary=true&run_limit=x", "summary=true&run_limit=1&limit=0", "summary=true&run_limit=1&before_id=oops"} {
		if w := doJSON(t, engine, http.MethodGet, path+query, ""); w.Code != http.StatusBadRequest {
			t.Errorf("%s: got %d, want 400", query, w.Code)
		}
	}
}
