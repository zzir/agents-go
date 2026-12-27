// Package providers is the registry of model-provider backends — their types,
// auth modes and builders — and the ChatGPT login one of them offers.
package providers

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	openaisdk "github.com/openai/openai-go/v4"
	"github.com/openai/openai-go/v4/option"

	"github.com/zzir/agents-go/agents"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
	"github.com/zzir/agents-go/models/modelkit"
	openaiProvider "github.com/zzir/agents-go/models/openai"
)

// Provider types also appear in legacy fallback entries as provider_type.
// Only an empty type defaults to openai (invariant 128).
const (
	TypeOpenAI          = "openai"
	TypeChatCompletions = "chat_completions"
	TypeSystemOne       = "system_one"
)

// AuthModeChatGPTLogin is the one auth mode beyond a plain API key, and it is
// limited to Responses because its middleware rewrites Responses requests.
const AuthModeChatGPTLogin = store.AuthModeChatGPTLogin

// Def is one backend the server can build providers for: validation,
// construction, auth modes and capability metadata all derive from this
// table. A new backend needs one entry, its SDK adapter and a frontend PROVIDERS row.
type Def struct {
	// Type selects the API format for a provider row.
	Type        string
	DecisionAPI string
	// AuthModes lists auth_mode values beyond "" (API key) this backend
	// accepts. Validation rejects any other combination.
	AuthModes []string
	build     func(string, []option.RequestOption, *ChatGPTCredentials) agents.ModelProvider
	// RetryIf and RetryAfter interpret this backend's wrapped SDK errors.
	RetryIf    func(error) bool
	RetryAfter func(error) (time.Duration, bool)
	// Capabilities is the adapter's own unsupported-feature declaration,
	// served to config UIs via Types.
	Capabilities modelkit.Capabilities
	// ListModels asks the backend which models the key may use — a live
	// answer from the provider, never a table of this project's.
	ListModels func(ctx context.Context, apiKey, baseURL string) ([]ModelInfo, error)
}

// ModelInfo identifies one model from the provider's /models endpoint.
type ModelInfo struct {
	ID string `json:"id"`
}

var providerDefs = []Def{
	{
		Type:         TypeOpenAI,
		DecisionAPI:  "decisions",
		AuthModes:    []string{AuthModeChatGPTLogin},
		build:        openAIWithOptions,
		RetryIf:      openaiProvider.RetryableError,
		RetryAfter:   openaiProvider.RetryAfter,
		Capabilities: openaiProvider.Capabilities(),
		ListModels:   listOpenAIModels,
	},
	{
		Type: TypeChatCompletions,
		build: func(id string, opts []option.RequestOption, _ *ChatGPTCredentials) agents.ModelProvider {
			return openaiProvider.NewChatCompletionsProvider(opts...).WithProviderID(id)
		},
		RetryIf:      openaiProvider.RetryableError,
		RetryAfter:   openaiProvider.RetryAfter,
		Capabilities: openaiProvider.ChatCompletionsCapabilities(),
		ListModels:   listOpenAIModels,
	},
	{Type: TypeSystemOne, DecisionAPI: "systemone"},
}

func openaiOptions(apiKey, baseURL string) []option.RequestOption {
	var opts []option.RequestOption
	if apiKey != "" {
		opts = append(opts, option.WithAPIKey(apiKey))
	}
	if baseURL != "" {
		opts = append(opts, option.WithBaseURL(baseURL))
		// Only opt in for a local gateway with its own key. Never use
		// credentials or endpoints inherited from the environment over HTTP.
		if apiKey != "" && isLoopbackHTTP(baseURL) {
			opts = append(opts, option.WithUnsafeAllowHTTP())
		}
	}
	return opts
}

func isLoopbackHTTP(baseURL string) bool {
	u, err := url.Parse(baseURL)
	if err != nil || u.Scheme != "http" {
		return false
	}
	host := u.Hostname()
	return strings.EqualFold(host, "localhost") || net.ParseIP(host).IsLoopback()
}

// listOpenAIModels reads GET /models for both OpenAI API formats.
func listOpenAIModels(ctx context.Context, apiKey, baseURL string) ([]ModelInfo, error) {
	client := openaisdk.NewClient(append(openaiOptions(apiKey, baseURL), option.WithMaxRetries(0))...)
	var out []ModelInfo
	it := client.Models.ListAutoPaging(ctx)
	for it.Next() {
		out = append(out, ModelInfo{ID: it.Current().ID})
	}
	return out, it.Err()
}

// BuildForProvider keeps reasoning scoped to the saved provider across rebuilds.
func (d Def) BuildForProvider(id, apiKey, baseURL string, creds *ChatGPTCredentials) agents.ModelProvider {
	if d.build == nil {
		return nil
	}
	return d.build(id, openaiOptions(apiKey, baseURL), creds)
}

func openAIWithOptions(_ string, opts []option.RequestOption, creds *ChatGPTCredentials) agents.ModelProvider {
	if creds != nil {
		opts = append(opts, option.WithMiddleware(newChatGPTMiddleware(creds.AccountID)))
	}
	p := openaiProvider.NewProvider(opts...)
	if creds != nil {
		// The Codex backend accepts only streaming requests — decisions §5.15.
		return agents.NewStreamOnlyProvider(p)
	}
	return p
}

// BuildForImage keeps private request bodies on the owner's verified
// endpoint. The SDK's ordinary redirect policy can resend a whole POST.
func (d Def) BuildForImage(id, apiKey, baseURL string, creds *ChatGPTCredentials) agents.ModelProvider {
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	if baseURL == "" {
		baseURL = "https://api.openai.com/v1"
	}
	opts := append(openaiOptions(apiKey, baseURL), option.WithHTTPClient(client))
	if d.build == nil {
		return nil
	}
	return d.build(id, opts, creds)
}

// NormalizeType maps the empty provider selector to its meaning ("openai"),
// so a comparison of two rows' backends treats "" and "openai" as one.
func NormalizeType(t string) string {
	if t == "" {
		return TypeOpenAI
	}
	return t
}

// NormalizeBaseURL canonicalizes a base_url for comparing two rows' endpoints:
// whitespace and the trailing slash only, never anything that could equate two hosts.
func NormalizeBaseURL(u string) string {
	return strings.TrimRight(strings.TrimSpace(u), "/")
}

// SameEndpoint reports whether two (type, base_url) pairs reach the same backend.
func SameEndpoint(typeA, baseA, typeB, baseB string) bool {
	return NormalizeType(typeA) == NormalizeType(typeB) && NormalizeBaseURL(baseA) == NormalizeBaseURL(baseB)
}

// DefFor resolves a provider selector to its definition; the error names the
// valid set, and no construction path defaults past it.
func DefFor(t string) (Def, error) {
	t = NormalizeType(t)
	for _, d := range providerDefs {
		if d.Type == t {
			return d, nil
		}
	}
	types := make([]string, len(providerDefs))
	for i, d := range providerDefs {
		types[i] = d.Type
	}
	return Def{}, fmt.Errorf("unknown provider %q (valid: %s) — edit the provider to choose a supported type and configure its credentials", t, strings.Join(types, ", "))
}

// Validate checks a provider row's cross-field constraints: a registered
// type, and an auth_mode the backend offers. The zero value (the keyless
// built-in default) passes.
func Validate(pv *store.Provider) error {
	def, err := DefFor(pv.Type)
	if err != nil {
		return fmt.Errorf("type: %w", err)
	}
	if def.Type == TypeSystemOne && pv.APIKey == "" {
		return errors.New("an API key is required for System One")
	}
	if def.Type == TypeSystemOne && !validDecisionURL(pv.BaseURL) {
		return fmt.Errorf("base_url must be an HTTPS API base without credentials, a query or a fragment")
	}
	if mode := pv.AuthMode; mode != "" && !slices.Contains(def.AuthModes, mode) {
		return fmt.Errorf("auth_mode %q is not available on the %s provider — use an API key or switch the type", mode, def.Type)
	}
	// The OAuth access token is the bearer: it goes to ChatGPT only, so no
	// custom base URL.
	if pv.AuthMode == AuthModeChatGPTLogin && pv.BaseURL != "" {
		return fmt.Errorf("base_url cannot be set with chatgpt_login: the OAuth token is only ever sent to ChatGPT")
	}
	return nil
}

// TypeInfo is the slice of a provider definition served to config UIs:
// which backends exist, what auth they offer, and which request features
// fail on them. Display copy stays in the frontend.
type TypeInfo struct {
	Type        string `json:"type"`
	DecisionAPI string `json:"decision_api,omitempty"`
	// AuthModes and Unsupported serialize as [] rather than being omitted:
	// a client caching these facts must be able to tell "this backend has
	// none" apart from "not fetched yet" — omitempty would make an emptied
	// list look like missing data and let a stale local fallback win.
	AuthModes   []string `json:"auth_modes"`
	Unsupported []string `json:"unsupported"`
}

// Types lists the registered backends in registry order (openai first,
// which UIs may take as the default); the slices are copies.
func Types() []TypeInfo {
	out := make([]TypeInfo, len(providerDefs))
	for i, d := range providerDefs {
		info := TypeInfo{
			Type:        d.Type,
			DecisionAPI: d.DecisionAPI,
			AuthModes:   append([]string{}, d.AuthModes...),
			Unsupported: make([]string, 0, len(d.Capabilities.Unsupported)),
		}
		for _, f := range d.Capabilities.Unsupported {
			info.Unsupported = append(info.Unsupported, string(f))
		}
		out[i] = info
	}
	return out
}
