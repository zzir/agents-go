package mcpservers

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/auth"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/modelcontextprotocol/go-sdk/oauthex"

	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
	"github.com/zzir/agents-go/cmd/agents-server/internal/testdb"
)

// fakeAS is a minimal OAuth 2.1 authorization server: metadata discovery,
// dynamic client registration, an authorize endpoint that redirects straight
// back with a code (no consent page), and a token endpoint with PKCE S256.
type fakeAS struct {
	srv *httptest.Server
	mu  sync.Mutex
	// clients maps client_id -> registered redirect URIs.
	clients map[string][]string
	codes   map[string]string // code -> code_challenge
	// accessToken is what /token hands out; the resource server accepts it.
	accessToken string
}

func newFakeAS(t *testing.T) *fakeAS {
	t.Helper()
	return newFakeASWithCIMD(t, false)
}

const (
	testMetadataURL = "https://workbench.example/api/v1/mcp-servers/oauth/client-metadata.json"
	testCallbackURL = "https://workbench.example/api/v1/mcp-servers/oauth/callback"
)

func newFakeASWithCIMD(t *testing.T, supported bool) *fakeAS {
	t.Helper()
	as := &fakeAS{clients: map[string][]string{}, codes: map[string]string{}, accessToken: "at-" + rand.Text()}
	if supported {
		as.clients[testMetadataURL] = []string{testCallbackURL}
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/.well-known/oauth-authorization-server", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(&oauthex.AuthServerMeta{
			Issuer:                                     as.srv.URL,
			AuthorizationEndpoint:                      as.srv.URL + "/authorize",
			TokenEndpoint:                              as.srv.URL + "/token",
			RegistrationEndpoint:                       as.srv.URL + "/register",
			ClientIDMetadataDocumentSupported:          supported,
			ResponseTypesSupported:                     []string{"code"},
			CodeChallengeMethodsSupported:              []string{"S256"},
			TokenEndpointAuthMethodsSupported:          []string{"client_secret_post", "none"},
			GrantTypesSupported:                        []string{"authorization_code", "refresh_token"},
			AuthorizationResponseIssParameterSupported: true,
		})
	})
	mux.HandleFunc("/register", func(w http.ResponseWriter, r *http.Request) {
		var meta oauthex.ClientRegistrationMetadata
		if err := json.NewDecoder(r.Body).Decode(&meta); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		id := "client-" + rand.Text()
		as.mu.Lock()
		as.clients[id] = meta.RedirectURIs
		as.mu.Unlock()
		meta.TokenEndpointAuthMethod = "none"
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(&oauthex.ClientRegistrationResponse{ClientID: id, ClientRegistrationMetadata: meta})
	})
	mux.HandleFunc("/authorize", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		as.mu.Lock()
		uris, ok := as.clients[q.Get("client_id")]
		as.mu.Unlock()
		if !ok {
			http.Error(w, "unknown client_id", http.StatusBadRequest)
			return
		}
		redirect := q.Get("redirect_uri")
		found := false
		for _, u := range uris {
			if u == redirect {
				found = true
			}
		}
		if !found {
			http.Error(w, "invalid redirect_uri "+redirect, http.StatusBadRequest)
			return
		}
		code := "code-" + rand.Text()
		as.mu.Lock()
		as.codes[code] = q.Get("code_challenge")
		as.mu.Unlock()
		http.Redirect(w, r, fmt.Sprintf("%s?code=%s&state=%s&iss=%s", redirect, code, q.Get("state"), url.QueryEscape(as.srv.URL)), http.StatusFound)
	})
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseForm(); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if r.Form.Get("grant_type") != "authorization_code" {
			http.Error(w, "unsupported grant_type", http.StatusBadRequest)
			return
		}
		as.mu.Lock()
		challenge, ok := as.codes[r.Form.Get("code")]
		delete(as.codes, r.Form.Get("code"))
		as.mu.Unlock()
		if !ok {
			http.Error(w, "unknown code", http.StatusBadRequest)
			return
		}
		sum := sha256.Sum256([]byte(r.Form.Get("code_verifier")))
		if base64.RawURLEncoding.EncodeToString(sum[:]) != challenge {
			http.Error(w, "pkce mismatch", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"access_token":  as.accessToken,
			"token_type":    "Bearer",
			"expires_in":    3600,
			"refresh_token": "rt-" + rand.Text(),
		})
	})
	as.srv = httptest.NewServer(mux)
	t.Cleanup(as.srv.Close)
	return as
}

// newProtectedMCP serves a one-tool MCP server at /mcp behind a bearer check,
// advertising PRM for the discovery chain. acceptToken decides which tokens
// the resource server honors (nil: exactly the AS's issued token); one that
// never accepts models an audience/scope mismatch, 401 after a successful authorize.
func newProtectedMCP(t *testing.T, as *fakeAS, wrap func(http.Handler) http.Handler, acceptToken func(string) bool, scopes ...string) *httptest.Server {
	t.Helper()
	if acceptToken == nil {
		acceptToken = func(tok string) bool { return tok == as.accessToken }
	}
	srv := mcpsdk.NewServer(&mcpsdk.Implementation{Name: "protected", Version: "1.0"}, nil)
	mcpsdk.AddTool(srv, &mcpsdk.Tool{Name: "ping", Description: "answer"},
		func(context.Context, *mcpsdk.CallToolRequest, struct{}) (*mcpsdk.CallToolResult, any, error) {
			return &mcpsdk.CallToolResult{Content: []mcpsdk.Content{&mcpsdk.TextContent{Text: "pong"}}}, nil, nil
		})
	handler := mcpsdk.NewStreamableHTTPHandler(func(*http.Request) *mcpsdk.Server { return srv },
		&mcpsdk.StreamableHTTPOptions{JSONResponse: true})

	mux := http.NewServeMux()
	rs := httptest.NewUnstartedServer(mux)
	rs.Start()
	t.Cleanup(rs.Close)
	mux.Handle("/.well-known/oauth-protected-resource/mcp", auth.ProtectedResourceMetadataHandler(&oauthex.ProtectedResourceMetadata{
		Resource:             rs.URL + "/mcp",
		AuthorizationServers: []string{as.srv.URL},
		ScopesSupported:      scopes,
	}))
	verifier := func(_ context.Context, token string, _ *http.Request) (*auth.TokenInfo, error) {
		if !acceptToken(token) {
			return nil, auth.ErrInvalidToken
		}
		return &auth.TokenInfo{Expiration: time.Now().Add(time.Hour)}, nil
	}
	var inner http.Handler = handler
	if wrap != nil {
		inner = wrap(handler)
	}
	mux.Handle("/mcp", auth.RequireBearerToken(verifier, &auth.RequireBearerTokenOptions{
		ResourceMetadataURL: rs.URL + "/.well-known/oauth-protected-resource/mcp",
	})(inner))
	return rs
}

// legacyServer rejects server/discover the way a pre-2026-07-28 server does
// (a 400 JSON-RPC error), forcing the legacy initialize handshake and the
// standalone SSE GET that follows it.
func legacyServer(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			body, _ := io.ReadAll(r.Body)
			r.Body = io.NopCloser(bytes.NewReader(body))
			if bytes.Contains(body, []byte(`"server/discover"`)) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"jsonrpc":"2.0","error":{"code":-32000,"message":"Bad Request: No valid session ID provided"},"id":null}`))
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

// The interactive OAuth flow end to end: Connect parks on the popup, the
// callback delivers the code, and the connection comes up — the coordinator
// must then report the server connected, not authorizing forever.
func TestConnectWithOAuthInteractiveFlowCompletes(t *testing.T) {
	for _, tc := range []struct {
		name string
		wrap func(http.Handler) http.Handler
	}{
		{"modern", nil},
		{"legacy", legacyServer},
	} {
		t.Run(tc.name, func(t *testing.T) { testInteractiveFlow(t, tc.wrap) })
	}
}

func testInteractiveFlow(t *testing.T, wrap func(http.Handler) http.Handler) {
	t.Helper()
	as := newFakeAS(t)
	rs := newProtectedMCP(t, as, wrap, nil)
	c, mgr, st, cfg := startInteractiveConnect(t, rs)

	deadline := time.Now().Add(15 * time.Second)
	for !mgr.IsConnected(cfg.ID) {
		if time.Now().After(deadline) {
			t.Fatalf("never connected: authorizing=%v connecting=%v", c.IsAuthorizing(cfg.ID), mgr.IsConnecting(cfg.ID))
		}
		time.Sleep(50 * time.Millisecond)
	}
	for c.IsAuthorizing(cfg.ID) {
		if time.Now().After(deadline) {
			t.Fatal("still reported authorizing after connect")
		}
		time.Sleep(20 * time.Millisecond)
	}
	if got := savedPayload(t, st, cfg.ID); got.AccessToken != as.accessToken {
		t.Fatalf("persisted access token = %q, want %q", got.AccessToken, as.accessToken)
	}
}

// A resource server that rejects even the freshly-issued token (audience/scope
// mismatch) drives the SDK to Authorize a SECOND time inside one connect. The
// interactive park is single-shot — there is no second popup to service — so
// the attempt must fail fast and leave the authorizing state, not hang until
// the 5-minute pending timeout. This is the reported "stuck Authorizing…".
func TestConnectWithOAuthTokenRejectedDoesNotHang(t *testing.T) {
	as := newFakeAS(t)
	rs := newProtectedMCP(t, as, nil, func(string) bool { return false })
	c, mgr, _, cfg := startInteractiveConnect(t, rs)

	// After the code is delivered the attempt must resolve — connected (it
	// won't, the token is rejected) or terminal — within well under the
	// 5-minute pending timeout. A hang keeps IsAuthorizing true forever.
	deadline := time.Now().Add(30 * time.Second)
	for c.IsAuthorizing(cfg.ID) {
		if time.Now().After(deadline) {
			t.Fatal("still authorizing 30s after the callback — the second Authorize re-parked and hung")
		}
		time.Sleep(20 * time.Millisecond)
	}
	if mgr.IsConnected(cfg.ID) {
		t.Fatal("must not report connected when the token is rejected")
	}
}

// startInteractiveConnect runs ConnectWithOAuth for an interactive login,
// drives the "browser" through the authorize redirect, and delivers the code
// via HandleCallback — returning once the code is in flight. The caller asserts
// how the attempt then resolves.
func startInteractiveConnect(t *testing.T, rs *httptest.Server) (*OAuthCoordinator, *Manager, *store.McpServerStore, *store.McpServerConfig) {
	t.Helper()
	return startInteractiveClient(t, rs, "", "http://127.0.0.1:1/mcp-servers/oauth/callback")
}

func startInteractiveClient(t *testing.T, rs *httptest.Server, metadataURL, callback string) (*OAuthCoordinator, *Manager, *store.McpServerStore, *store.McpServerConfig) {
	t.Helper()
	db := testdb.New(t)
	st := store.NewMcpServerStore(db)
	hc := store.HTTPMcpConfig{Endpoint: rs.URL + "/mcp", AuthMode: "oauth"}
	raw, _ := json.Marshal(hc)
	cfg := &store.McpServerConfig{ID: store.NewID(), Name: "srv", Enabled: true, OwnerID: store.NewID(), Config: raw}
	if err := st.Create(context.Background(), cfg); err != nil {
		t.Fatalf("create: %v", err)
	}
	mgr := NewManager(context.Background())
	t.Cleanup(mgr.CloseAll)
	c := NewOAuthCoordinator(st, metadataURL)

	// The request context ends when the handler returns — mirror that.
	reqCtx, cancelReq := context.WithCancel(context.Background())
	res, err := c.ConnectWithOAuth(reqCtx, mgr, cfg, &hc, callback)
	cancelReq()
	if err != nil {
		t.Fatalf("ConnectWithOAuth: %v", err)
	}
	if res.Connected || res.AuthorizeURL == "" {
		t.Fatalf("expected authorization_required, got %+v", res)
	}
	if !c.IsAuthorizing(cfg.ID) {
		t.Fatal("flow should be in progress")
	}

	// The "browser": visit the authorize URL, capture the redirect back.
	noRedirect := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := noRedirect.Get(res.AuthorizeURL)
	if err != nil {
		t.Fatalf("authorize: %v", err)
	}
	resp.Body.Close()
	loc, err := resp.Location()
	if err != nil {
		t.Fatalf("authorize redirect (status %d): %v", resp.StatusCode, err)
	}
	if err := c.HandleCallback(loc.Query().Get("state"), loc.Query().Get("code"), loc.Query().Get("iss")); err != nil {
		t.Fatalf("HandleCallback: %v", err)
	}
	return c, mgr, st, cfg
}

func TestOAuthClientMetadataAndFallback(t *testing.T) {
	for _, supported := range []bool{true, false} {
		t.Run(fmt.Sprintf("advertised=%t", supported), func(t *testing.T) {
			as := newFakeASWithCIMD(t, supported)
			rs := newProtectedMCP(t, as, nil, nil)
			c, mgr, rows, cfg := startInteractiveClient(t, rs, testMetadataURL, testCallbackURL)
			deadline := time.Now().Add(10 * time.Second)
			for c.IsAuthorizing(cfg.ID) && time.Now().Before(deadline) {
				time.Sleep(10 * time.Millisecond)
			}
			if !mgr.IsConnected(cfg.ID) {
				t.Fatal("OAuth did not establish a connection")
			}
			saved := savedPayload(t, rows, cfg.ID)
			if saved.CIMD != supported || (saved.ClientID == testMetadataURL) != supported || saved.ClientID == "" {
				t.Fatalf("wrong client registration with CIMD advertised=%t", supported)
			}
			as.mu.Lock()
			registered := len(as.clients)
			as.mu.Unlock()
			if registered != 1 {
				t.Fatalf("unexpected extra registrations: %d clients", registered)
			}
			mgr.CloseAll()
			row, err := rows.Get(t.Context(), cfg.ID)
			if err != nil {
				t.Fatal(err)
			}
			var hc store.HTTPMcpConfig
			if err := json.Unmarshal(row.Config, &hc); err != nil {
				t.Fatal(err)
			}
			if supported {
				moved := NewOAuthCoordinator(rows, "https://moved.example/client.json")
				res, err := moved.ConnectWithOAuth(t.Context(), mgr, row, &hc, "")
				if err != nil || res.Connected {
					t.Fatalf("changed origin reused grant: %v, %v", res, err)
				}
			}
			res, err := NewOAuthCoordinator(rows, testMetadataURL).ConnectWithOAuth(t.Context(), mgr, row, &hc, "")
			if err != nil || !res.Connected {
				t.Fatalf("silent reconnect: %v, %v", res, err)
			}
		})
	}
}

// A restart's auto-connect is non-interactive (empty redirect URI) and must
// reconnect silently on the saved grant — the handler construction cannot
// demand the redirect URL only an HTTP request could supply.
func TestConnectWithOAuthSilentReconnectAfterRestart(t *testing.T) {
	as := newFakeAS(t)
	rs := newProtectedMCP(t, as, nil, nil)
	c, mgr, st, cfg := startInteractiveConnect(t, rs)
	deadline := time.Now().Add(15 * time.Second)
	for !mgr.IsConnected(cfg.ID) {
		if time.Now().After(deadline) {
			t.Fatalf("interactive flow never connected: authorizing=%v", c.IsAuthorizing(cfg.ID))
		}
		time.Sleep(50 * time.Millisecond)
	}
	mgr.CloseAll()

	// "Restart": fresh manager and coordinator, config re-read from the store
	// so it carries the persisted grant.
	cfg2, err := st.Get(context.Background(), cfg.ID)
	if err != nil {
		t.Fatalf("re-read config: %v", err)
	}
	if cfg2.OAuthToken == "" {
		t.Fatal("no grant persisted by the interactive flow")
	}
	var hc store.HTTPMcpConfig
	if err := json.Unmarshal(cfg2.Config, &hc); err != nil {
		t.Fatal(err)
	}
	mgr2 := NewManager(context.Background())
	t.Cleanup(mgr2.CloseAll)
	res, err := NewOAuthCoordinator(st, "").ConnectWithOAuth(context.Background(), mgr2, cfg2, &hc, "")
	if err != nil {
		t.Fatalf("silent reconnect: %v", err)
	}
	if !res.Connected || !mgr2.IsConnected(cfg2.ID) {
		t.Fatalf("silent reconnect must come up on the saved grant, got %+v", res)
	}
}

func TestOAuthPreregisteredScopes(t *testing.T) {
	checkAuthorizationScopes(t, "client", "search:read.im im:history im:history", "im:history search:read.im")
}

func TestOAuthDynamicScopes(t *testing.T) {
	checkAuthorizationScopes(t, "", "read", "read")
	checkAuthorizationScopes(t, "", "", "read write")
}

// Dynamic registration and browser authorization are separate scope requests.
func checkAuthorizationScopes(t *testing.T, clientID, scopes, want string) {
	t.Helper()
	as := newFakeASWithCIMD(t, clientID != "")
	rs := newProtectedMCP(t, as, nil, nil, "read", "write")
	rows := store.NewMcpServerStore(testdb.New(t))
	hc := store.HTTPMcpConfig{Endpoint: rs.URL + "/mcp", AuthMode: "oauth", OAuthClientID: clientID, OAuthScopes: scopes}
	raw, _ := json.Marshal(hc)
	cfg := &store.McpServerConfig{Name: "pre", Enabled: true, OwnerID: store.LocalUserID, Config: raw}
	if err := rows.Create(t.Context(), cfg); err != nil {
		t.Fatal(err)
	}
	mgr := NewManager(t.Context())
	t.Cleanup(mgr.CloseAll)
	c := NewOAuthCoordinator(rows, testMetadataURL)
	res, err := c.ConnectWithOAuth(t.Context(), mgr, cfg, &hc, "http://127.0.0.1:1/callback")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.supersedeInflight(cfg.ID) })
	u, err := url.Parse(res.AuthorizeURL)
	if err != nil {
		t.Fatal(err)
	}
	// The SDK unions granted and requested scopes in unspecified order.
	got := strings.Fields(u.Query().Get("scope"))
	slices.Sort(got)
	if !slices.Equal(got, strings.Fields(want)) {
		t.Fatalf("authorization requested scopes %v, want %q", got, want)
	}
	if got := u.Query().Get("client_id"); got == "" || clientID != "" && got != clientID {
		t.Fatal("missing or incorrect OAuth client ID")
	}
}
