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
		if d.Build == nil {
			t.Errorf("%s: nil constructor", d.Type)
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
	if _, err := DefFor(TypeAnthropic); err != nil {
		t.Fatal(err)
	}
	_, err = DefFor("gemini")
	if err == nil || !strings.Contains(err.Error(), "openai, anthropic") {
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
		t.Run(def.Type, func(t *testing.T) {
			var attempts, redirected atomic.Int32
			other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
				redirected.Add(1)
			}))
			defer other.Close()
			primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				attempts.Add(1)
				http.Redirect(w, req, other.URL, http.StatusTemporaryRedirect)
			}))
			defer primary.Close()
			model, err := def.BuildForImage("key", primary.URL, nil).Model("test")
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
	ant := byType[TypeAnthropic]
	if !slices.Contains(ant.Unsupported, "service_tier") {
		t.Errorf("anthropic unsupported = %v, want the adapter's declaration (service_tier missing)", ant.Unsupported)
	}
}
