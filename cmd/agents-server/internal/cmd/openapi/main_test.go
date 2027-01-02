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
