package main

import (
	"testing"

	"go.yaml.in/yaml/v3"

	"github.com/zzir/agents-go/cmd/agents-server/internal/docs"
)

func TestPublishedContracts(t *testing.T) {
	var spec object
	if err := yaml.Unmarshal(docs.SpecYAML, &spec); err != nil {
		t.Fatal(err)
	}
	schemas := at(spec, "components", "schemas")
	for name, n := range map[string]int{"handler.triggerReq": 4, "handler.storageWrite": 2} {
		branches := at(schemas, name)["oneOf"].([]any)
		if len(branches) != n {
			t.Fatal(name, len(branches))
		}
		for _, branch := range branches {
			if branch.(object)["additionalProperties"] != false {
				t.Errorf("%s accepts ambiguous fields", name)
			}
		}
	}
	for _, tc := range []struct{ name, field, kind string }{
		{"store.Sandbox", "config", "object"}, {"handler.sandboxReq", "config", "object"},
		{"store.Guardrail", "config", "object"}, {"guardrails.Def", "config", "object"},
		{"handler.SessionApproval", "tool_calls", "array"}, {"store.PendingToolCall", "arguments", "string"},
		{"store.ContextReport", "growth", "array"}, {"store.AgentConfig", "model_settings", "string"},
	} {
		if got := at(schemas, tc.name, "properties", tc.field)["type"]; got != tc.kind {
			t.Errorf("%s.%s type %v", tc.name, tc.field, got)
		}
	}
	for _, tc := range []struct{ path, method, status, media string }{
		{"/triggers", "post", "413", "application/json"}, {"/triggers", "get", "429", "application/json"}, {"/triggers", "get", "503", "application/json"},
		{"/runs/{id}/events", "get", "200", "text/event-stream"}, {"/runs/{id}/events", "get", "404", "application/json"},
		{"/workspaces/{id}/export", "get", "502", "application/json"}, {"/workspaces/{id}/export", "get", "200", "application/x-tar"},
		{"/playground/generate", "post", "200", "application/json"}, {"/playground/generate", "post", "200", "text/event-stream"},
		{"/mcp-servers/oauth/callback", "get", "400", "text/plain"},
	} {
		content := at(spec, "paths", tc.path, tc.method, "responses", tc.status, "content")
		if content[tc.media] == nil {
			t.Errorf("%s %s lacks %s", tc.path, tc.status, tc.media)
		}
	}
}
