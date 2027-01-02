package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/zzir/agents-go/cmd/agents-server/internal/protocol"
	"github.com/zzir/agents-go/cmd/agents-server/internal/providers"
	"github.com/zzir/agents-go/cmd/agents-server/internal/server"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
	"github.com/zzir/agents-go/cmd/agents-server/internal/testdb"
)

// fakeModelsAPI answers GET …/models like OpenAI does: a list for the good
// key, 401 for any other, counting the calls it served.
func fakeModelsAPI(t *testing.T, goodKey string, calls *atomic.Int32) *httptest.Server {
	t.Helper()
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/v1/models" {
			http.NotFound(w, r)
			return
		}
		calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		if r.Header.Get("Authorization") != "Bearer "+goodKey {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":{"message":"Incorrect API key provided: ` + strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ") + `","type":"invalid_request_error"}}`))
			return
		}
		_, _ = w.Write([]byte(`{"object":"list","data":[{"id":"gpt-a","object":"model","created":0,"owned_by":"openai"},{"id":"gpt-b","object":"model","created":0,"owned_by":"openai"}]}`))
	}))
	old := http.DefaultTransport
	http.DefaultTransport = srv.Client().Transport
	t.Cleanup(func() { http.DefaultTransport = old })
	return srv
}

// providerEngine mounts the provider routes with the given caller signed in.
func providerEngine(h *ProviderHandler, user protocol.UserInfo) *gin.Engine {
	gin.SetMode(gin.TestMode)
	e := gin.New()
	e.Use(func(c *gin.Context) { server.SetCurrentUser(c, user); c.Next() })
	e.GET("/providers/:id", wrap(h.Get))
	e.GET("/providers/:id/models", wrap(h.Models))
	e.POST("/providers/:id/test", wrap(h.Test))
	return e
}

func TestProviderModelsListsAndCaches(t *testing.T) {
	ctx := context.Background()
	db := testdb.New(t)
	var calls atomic.Int32
	api := fakeModelsAPI(t, "sk-good", &calls)
	defer api.Close()
	ps := store.NewProviderStore(db)
	pv := &store.Provider{OwnerID: store.LocalUserID, Name: "p", APIKey: "sk-good", BaseURL: api.URL + "/v1"}
	if err := ps.Create(ctx, pv); err != nil {
		t.Fatal(err)
	}
	engine := providerEngine(NewProviderHandler(ps, nil), protocol.UserInfo{ID: store.LocalUserID, Role: store.RoleAdmin})

	list := func() []providers.ModelInfo {
		rec := serve(engine, httptest.NewRequest(http.MethodGet, "/providers/"+pv.ID+"/models", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("models = %d %s", rec.Code, rec.Body.String())
		}
		var out []providers.ModelInfo
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	if got := list(); len(got) != 2 || got[0].ID != "gpt-a" {
		t.Fatalf("models = %+v, want gpt-a and gpt-b", got)
	}
	list()
	if calls.Load() != 1 {
		t.Fatalf("the provider was asked %d times within the cache window, want 1", calls.Load())
	}
	// A saved change asks again: the cache is keyed by the row's last change.
	pv.Name = "p2"
	if err := ps.Update(ctx, pv.ID, pv, nil); err != nil {
		t.Fatal(err)
	}
	list()
	if calls.Load() != 2 {
		t.Fatalf("the provider was asked %d times after an edit, want 2", calls.Load())
	}

	// Test: ok with the count; a named model is looked up in the listing.
	rec := serve(engine, withSnapshot(engine, httptest.NewRequest(http.MethodPost, "/providers/"+pv.ID+"/test", strings.NewReader(`{"model":"gpt-b"}`))))
	var tr providerTestResp
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &tr) != nil || !tr.OK || tr.ModelCount != 2 || tr.ModelFound == nil || !*tr.ModelFound {
		t.Fatalf("test = %d %s", rec.Code, rec.Body.String())
	}
	rec = serve(engine, withSnapshot(engine, httptest.NewRequest(http.MethodPost, "/providers/"+pv.ID+"/test", strings.NewReader(`{"model":"gpt-z"}`))))
	if json.Unmarshal(rec.Body.Bytes(), &tr) != nil || !tr.OK || tr.ModelFound == nil || *tr.ModelFound {
		t.Fatalf("test with an unknown model = %s, want ok with model_found false", rec.Body.String())
	}
}

func TestProviderTestReportsBadKeyAs502(t *testing.T) {
	ctx := context.Background()
	db := testdb.New(t)
	var calls atomic.Int32
	api := fakeModelsAPI(t, "sk-good", &calls)
	defer api.Close()
	ps := store.NewProviderStore(db)
	pv := &store.Provider{OwnerID: store.LocalUserID, Name: "p", APIKey: "sk-wrong-secret", BaseURL: api.URL + "/v1"}
	if err := ps.Create(ctx, pv); err != nil {
		t.Fatal(err)
	}
	engine := providerEngine(NewProviderHandler(ps, nil), protocol.UserInfo{ID: store.LocalUserID, Role: store.RoleAdmin})
	for _, p := range []struct{ method, path string }{
		{http.MethodPost, "/providers/" + pv.ID + "/test"},
		{http.MethodGet, "/providers/" + pv.ID + "/models"},
	} {
		rec := serve(engine, withSnapshot(engine, httptest.NewRequest(p.method, p.path, nil)))
		if rec.Code != http.StatusBadGateway {
			t.Fatalf("%s %s = %d %s, want 502", p.method, p.path, rec.Code, rec.Body.String())
		}
		// The backend echoed the key and the URL names the host; the answer
		// carries neither — only what the provider answered.
		body := rec.Body.String()
		if strings.Contains(body, "sk-wrong-secret") || strings.Contains(body, api.URL) || strings.Contains(body, "Incorrect API key") {
			t.Fatalf("the error repeats the key, the URL or the body: %s", body)
		}
		if !strings.Contains(body, "401 Unauthorized") {
			t.Fatalf("the error does not say what the provider answered: %s", body)
		}
	}
}

func TestProviderModelsForeignRowIs404(t *testing.T) {
	ctx := context.Background()
	db := testdb.New(t)
	ps := store.NewProviderStore(db)
	owner := store.NewID()
	if _, err := db.NewInsert().Model(&store.User{ID: owner, Email: "o@example.com", Role: store.RoleMember}).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	pv := &store.Provider{OwnerID: owner, Name: "theirs", APIKey: "sk-x", BaseURL: "http://127.0.0.1:9/v1"}
	if err := ps.Create(ctx, pv); err != nil {
		t.Fatal(err)
	}
	stranger := protocol.UserInfo{ID: store.NewID(), Role: store.RoleMember}
	engine := providerEngine(NewProviderHandler(ps, nil), stranger)
	for _, p := range []struct{ method, path string }{
		{http.MethodGet, "/providers/" + pv.ID + "/models"},
		{http.MethodPost, "/providers/" + pv.ID + "/test"},
	} {
		if rec := serve(engine, httptest.NewRequest(p.method, p.path, nil)); rec.Code != http.StatusNotFound {
			t.Fatalf("%s %s by a stranger = %d, want 404", p.method, p.path, rec.Code)
		}
	}
}

func TestProviderModelsChatGPTLoginIs409(t *testing.T) {
	ctx := context.Background()
	db := testdb.New(t)
	ps := store.NewProviderStore(db)
	pv := &store.Provider{OwnerID: store.LocalUserID, Name: "codex", AuthMode: providers.AuthModeChatGPTLogin}
	if err := ps.Create(ctx, pv); err != nil {
		t.Fatal(err)
	}
	engine := providerEngine(NewProviderHandler(ps, nil), protocol.UserInfo{ID: store.LocalUserID, Role: store.RoleAdmin})
	if rec := serve(engine, httptest.NewRequest(http.MethodGet, "/providers/"+pv.ID+"/models", nil)); rec.Code != http.StatusConflict {
		t.Fatalf("models of a ChatGPT-login provider = %d %s, want 409", rec.Code, rec.Body.String())
	}
	// Test reports the login state instead of listing.
	rec := serve(engine, withSnapshot(engine, httptest.NewRequest(http.MethodPost, "/providers/"+pv.ID+"/test", nil)))
	var tr providerTestResp
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &tr) != nil || tr.OK || tr.Detail != "chatgpt_not_logged_in" {
		t.Fatalf("test of a ChatGPT-login provider = %d %s", rec.Code, rec.Body.String())
	}
}

// A provider edit changes its cache key, so the old entry is never read again:
// the next write drops whatever has expired.
func TestModelListCacheDropsExpired(t *testing.T) {
	var c modelListCache
	c.put("stale", nil)
	c.entries["stale"] = modelListEntry{at: time.Now().Add(-2 * modelListTTL)}
	c.put("fresh", nil)
	if _, kept := c.entries["stale"]; kept || len(c.entries) != 1 {
		t.Fatalf("entries after a write = %d (stale kept: %v), want only the fresh one", len(c.entries), kept)
	}
}

// A retired provider stays readable and editable. Its key cannot be used
// for model discovery or carried across an API format change.
func TestProviderMigrationRequiresExplicitCredentials(t *testing.T) {
	ctx := t.Context()
	var calls atomic.Int32
	api := fakeModelsAPI(t, "new-key", &calls)
	defer api.Close()
	ps := store.NewProviderStore(testdb.New(t))
	pv := &store.Provider{OwnerID: store.LocalUserID, Name: "legacy", Type: "anthropic", APIKey: "old-key", BaseURL: api.URL + "/v1"}
	if err := ps.Create(ctx, pv); err != nil {
		t.Fatal(err)
	}
	h := NewProviderHandler(ps, nil)
	e := providerEngine(h, protocol.UserInfo{ID: store.LocalUserID, Role: store.RoleAdmin})
	e.PUT("/providers/:id", wrap(h.Update))
	path := "/providers/" + pv.ID
	rec := doJSON(t, e, http.MethodGet, path, "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"type":"anthropic"`) || strings.Contains(rec.Body.String(), pv.APIKey) {
		t.Fatalf("legacy provider: %d %s", rec.Code, rec.Body.String())
	}
	rec = reviewedJSON(t, e, http.MethodPost, path+"/test", "")
	if rec.Code != http.StatusBadGateway || !strings.Contains(rec.Body.String(), "edit the provider") || calls.Load() != 0 {
		t.Fatalf("legacy test: %d %s, calls = %d", rec.Code, rec.Body.String(), calls.Load())
	}
	edit := func(typ, key string) *httptest.ResponseRecorder {
		return reviewedJSON(t, e, http.MethodPut, path, `{"name":"legacy","type":"`+typ+`","api_key":"`+key+`","base_url":"`+pv.BaseURL+`"}`)
	}
	for _, typ := range []string{"anthropic", "", providers.TypeOpenAI, providers.TypeChatCompletions} {
		if rec := edit(typ, SecretMask); rec.Code != http.StatusBadRequest {
			t.Fatalf("masked migration to %q: %d %s", typ, rec.Code, rec.Body.String())
		}
	}
	rec = edit(providers.TypeChatCompletions, "new-key")
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), "new-key") {
		t.Fatalf("reconfigure provider: %d %s", rec.Code, rec.Body.String())
	}
	rec = doJSON(t, e, http.MethodGet, path+"/models", "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"id":"gpt-a"`) || calls.Load() != 1 {
		t.Fatalf("new listing: %d %s, calls = %d", rec.Code, rec.Body.String(), calls.Load())
	}
}

func TestProviderDecisionProbe(t *testing.T) {
	var calls atomic.Int32
	api := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Path != "/v1/systemone" {
			t.Error("wrong test endpoint")
		}
		_, _ = w.Write([]byte(`{"answers":{"review":{"type":"choice","choice":"package","confidence":0.9,"probabilities":{"package":1,"letter":0}}},"usage":{"input_tokens":11}}`))
	}))
	old := http.DefaultTransport
	http.DefaultTransport = api.Client().Transport
	t.Cleanup(func() { api.Close(); http.DefaultTransport = old })
	ps := store.NewProviderStore(testdb.New(t))
	p := &store.Provider{OwnerID: store.LocalUserID, Scope: store.ScopeGlobal, Name: "probe", Type: "system_one", BaseURL: api.URL + "/v1", APIKey: "sample"}
	if err := ps.Create(t.Context(), p); err != nil {
		t.Fatal(err)
	}
	h := NewProviderHandler(ps, nil)
	test := func(user protocol.UserInfo) *httptest.ResponseRecorder {
		return reviewedJSON(t, providerEngine(h, user), http.MethodPost, "/providers/"+p.ID+"/test", `{"decision":true,"model":"m"}`)
	}
	if w := test(protocol.UserInfo{ID: store.NewID(), Role: store.RoleMember}); w.Code == 200 || calls.Load() != 0 {
		t.Fatal("member used a shared provider for a billable test")
	}
	if w := test(protocol.UserInfo{ID: store.LocalUserID, Role: store.RoleAdmin}); w.Code != 200 || !strings.Contains(w.Body.String(), `"input_tokens":11`) || !strings.Contains(w.Body.String(), `"ok":true`) || calls.Load() != 1 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
}
