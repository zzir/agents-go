package providers

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/zzir/agents-go/agents"
)

// The registry is the single source for provider selection; these invariants
// are what every derived surface (validation, secrets masking, the
// provider-types endpoint) silently relies on.
func TestProviderRegistryInvariants(t *testing.T) {
	if len(providerDefs) == 0 {
		t.Fatal("empty registry")
	}
	if providerDefs[0].Type != TypeOpenAI {
		t.Errorf("first entry = %q — openai is the default UIs rely on", providerDefs[0].Type)
	}
	seen := map[string]bool{}
	for _, d := range providerDefs {
		if d.Type == "" || seen[d.Type] {
			t.Errorf("type %q is empty or duplicated", d.Type)
		}
		seen[d.Type] = true
		if d.Type == TypeSystemOne {
			if d.DecisionAPI != "systemone" || d.build != nil {
				t.Fatal("System One must be decision-only")
			}
			continue
		}
		if d.build == nil || d.ListModels == nil {
			t.Errorf("%s: missing constructor or model listing", d.Type)
		}
		if d.RetryIf == nil || d.RetryAfter == nil {
			t.Errorf("%s: missing retry classifier or delay reader", d.Type)
		}
	}
}

func TestProviderDefFor(t *testing.T) {
	def, err := DefFor("")
	if err != nil || def.Type != TypeOpenAI {
		t.Fatalf("empty selector = %q/%v, want openai", def.Type, err)
	}
	if _, err := DefFor(TypeChatCompletions); err != nil {
		t.Fatal(err)
	}
	_, err = DefFor("gemini")
	if err == nil || !strings.Contains(err.Error(), "openai, chat_completions") {
		t.Fatalf("unknown selector error = %v, want the valid set named", err)
	}
}

func TestOpenAILoopbackHTTPRequiresExplicitKeyAndURL(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Error("unexpected HTTP request with an inherited key or endpoint")
	}))
	defer srv.Close()
	t.Setenv("OPENAI_BASE_URL", srv.URL)
	t.Setenv("OPENAI_API_KEY", "env-key")
	if _, err := listOpenAIModels(t.Context(), "explicit-key", ""); err == nil {
		t.Error("accepted HTTP endpoint from OPENAI_BASE_URL")
	}
	if _, err := listOpenAIModels(t.Context(), "", srv.URL); err == nil {
		t.Error("accepted OPENAI_API_KEY for an HTTP endpoint")
	}
}

func TestImageProvidersNeverRedirectPosts(t *testing.T) {
	for _, def := range providerDefs {
		if def.build == nil {
			continue
		}
		t.Run(def.Type, func(t *testing.T) {
			var attempts, redirected atomic.Int32
			other := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
				redirected.Add(1)
			}))
			defer other.Close()
			primary := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				attempts.Add(1)
				http.Redirect(w, req, other.URL, http.StatusTemporaryRedirect)
			}))
			defer primary.Close()
			old := http.DefaultTransport
			http.DefaultTransport = primary.Client().Transport
			defer func() { http.DefaultTransport = old }()
			model, err := def.BuildForImage("primary", "key", primary.URL, nil).Model("test")
			if err != nil {
				t.Fatal(err)
			}
			req := agents.ModelRequest{Input: agents.InputItemsFromText("private test")}
			if _, err := model.Respond(t.Context(), req); err == nil || attempts.Load() != 1 || redirected.Load() != 0 {
				t.Fatal("request did not stop at the primary endpoint")
			}
		})
	}
}

func TestProviderTypesServesMachineFacts(t *testing.T) {
	infos := Types()
	byType := map[string]TypeInfo{}
	for _, info := range infos {
		byType[info.Type] = info
	}
	oa := byType[TypeOpenAI]
	if !slices.Contains(oa.AuthModes, AuthModeChatGPTLogin) {
		t.Errorf("openai auth_modes = %v, want chatgpt_login listed", oa.AuthModes)
	}
	chat, ok := byType[TypeChatCompletions]
	if !ok || chat.AuthModes == nil || len(chat.AuthModes) != 0 || !slices.Contains(chat.Unsupported, "previous_response_id") {
		t.Errorf("chat completions must advertise API key only and reject Responses state: %+v", chat)
	}
}

func TestListOpenAIModelsPagination(t *testing.T) {
	for _, legacy := range []bool{false, true} {
		var requests atomic.Int32
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			requests.Add(1)
			w.Header().Set("Content-Type", "application/json")
			switch after := r.URL.Query().Get("after"); {
			case legacy:
				_, _ = w.Write([]byte(`{"object":"list","data":[{"id":"a"},{"id":"b"}]}`))
			case after == "":
				_, _ = w.Write([]byte(`{"object":"list","data":[{"id":"a"}],"last_id":"a","has_more":true}`))
			case after == "a":
				_, _ = w.Write([]byte(`{"object":"list","data":[{"id":"b"}],"last_id":"b","has_more":false}`))
			default:
				http.Error(w, "unexpected cursor", http.StatusBadRequest)
			}
		}))
		old := http.DefaultTransport
		http.DefaultTransport = srv.Client().Transport
		got, err := listOpenAIModels(t.Context(), "test-key", srv.URL)
		http.DefaultTransport = old
		srv.Close()
		want := int32(2)
		if legacy {
			want = 1
		}
		if err != nil || !slices.Equal(got, []ModelInfo{{ID: "a"}, {ID: "b"}}) || requests.Load() != want {
			t.Fatalf("legacy=%t: models=%v, requests=%d, err=%v", legacy, got, requests.Load(), err)
		}
	}
}
