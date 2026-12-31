package management

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/zzir/agents-go/cmd/agents-server/internal/authz"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
)

func everyGrant() authz.Grants {
	return authz.Grants{Enabled: true, Agents: authz.Actions, Workflows: authz.Actions, Providers: authz.Actions, MCP: authz.Actions, Skills: authz.Actions, Definitions: authz.Actions, Connections: authz.Actions, Guardrails: authz.Actions, Memory: authz.Actions, Sandboxes: authz.Actions}
}

func apply(t *testing.T, s Services, b *store.ManagementBinding, tool, raw string) string {
	t.Helper()
	ctx := t.Context()
	r, err := s.Preview(ctx, b, writers[tool], tool, raw)
	if err != nil {
		t.Fatalf("%s preview: %v", tool, err)
	}
	if data, _ := json.Marshal(r.Preview); strings.Contains(string(data), "sentinel-secret") {
		t.Fatal("secret in preview")
	}
	got, err := s.Commit(ctx, b, approve(t, s, b, r), "call", r)
	if err != nil || got.ID == "" {
		t.Fatalf("%s commit: %v", tool, err)
	}
	return got.ID
}

func TestResources(t *testing.T) {
	ctx := t.Context()
	s, b, a := fixture(t, everyGrant())
	tools := (&Run{Binding: b}).Tools(s)
	if len(tools) != len(writers)+3 {
		t.Fatal("missing tool")
	}
	create := func(tool, body string) string {
		t.Helper()
		return apply(t, s, b, "configure_"+tool, `{"operation":"create","config":`+body+"}")
	}
	update := func(tool, id, body string) {
		t.Helper()
		apply(t, s, b, "configure_"+tool, fmt.Sprintf(`{"operation":"update","id":"%s","changes":%s}`, id, body))
	}
	del := func(tool, id string) {
		t.Helper()
		apply(t, s, b, "configure_"+tool, fmt.Sprintf(`{"operation":"delete","id":"%s"}`, id))
	}
	blocked := func(tool, body string) {
		t.Helper()
		if _, err := s.Preview(ctx, b, writers["configure_"+tool], "configure_"+tool, body); err == nil {
			t.Fatal("unexpectedly accepted", tool)
		}
	}
	blocked("provider", `{"operation":"create","config":{"name":"bad","api_key":"test"}}`)
	blocked("provider", `{"operation":"create","config":{"name":"bad","base_url":"https://example.test/path?secret=x"}}`)
	blocked("agent", fmt.Sprintf(`{"operation":"update","id":"%s","changes":{"instructions":"bad"}}`, a.ID))
	blocked("provider", fmt.Sprintf(`{"operation":"update","id":"%s","changes":{"name":"new"}}`, a.ProviderID))
	blocked("skill", `{"operation":"create","config":{"content":"no yaml"}}`)
	blocked("guardrail", `{"operation":"create","config":{"name":"content_filter","stages":["input"],"mode":"regex","config":{"pattern":"."}}}`)
	blocked("memory", `{"operation":"create","config":{"path":"user/private","content":"no"}}`)
	blocked("memory", `{"operation":"create","config":{"path":"global/../private","content":"no"}}`)
	pv := create("provider", `{"name":"test-model","type":"chat_completions","base_url":"https://example.invalid/v1"}`)
	update("provider", pv, `{"name":"provider"}`)
	m := create("mcp", `{"name":"test-remote","endpoint":"https://example.invalid/mcp","enabled_tools":[]}`)
	update("mcp", m, `{"name":"remote"}`)
	sk := create("skill", `{"content":"---\nname: inspect\ndescription: Read the example\n---\nRead it."}`)
	update("skill", sk, `{"content":"---\nname: inspect\ndescription: Read the example\n---\nUpdated."}`)
	g := create("guardrail", `{"name":"length","stages":["input"],"mode":"max_length","config":{"max_length":1000}}`)
	update("guardrail", g, `{"description":"Length limit"}`)
	ag := create("agent", fmt.Sprintf(`{"name":"worker","provider_id":"%s","model":"local","memory":{"memory_tools":true},"guardrails":{"guardrails":["length"]},"skills":["%s"],"tools":["%s"]}`, pv, sk, m))
	update("agent", ag, `{"instructions":"Keep other fields"}`)
	current, err := store.NewAgentConfigStore(s.DB).Get(ctx, ag)
	if err != nil || !current.Memory.Tools || current.Instructions == "" || len(current.Skills) != 1 {
		t.Fatal(current, err)
	}
	for tool, id := range map[string]string{"provider": pv, "mcp": m, "skill": sk, "guardrail": g} {
		blocked(tool, fmt.Sprintf(`{"operation":"delete","id":"%s"}`, id))
	}
	blocked("agent", fmt.Sprintf(`{"operation":"update","id":"%s","changes":{"behavior":{"management":{"enabled":true}}}}`, ag))
	def := create("im_definition", fmt.Sprintf(`{"name":"team","agent_config_id":"%s","response_mode":"passive"}`, ag))
	conn := create("im_connection", fmt.Sprintf(`{"name":"installation","definition_id":"%s","definition_version":1}`, def))
	task := create("agent", fmt.Sprintf(`{"name":"task","provider_id":"%s","model":"local","memory":{"memory_tools":true}}`, pv))
	proposal, err := s.Preview(ctx, b, "im_connections", "configure_im_connection", fmt.Sprintf(`{"operation":"update","id":"%s","changes":{"task_agents":["%s"]}}`, conn, task))
	if err != nil {
		t.Fatal(err)
	}
	update("agent", task, `{"instructions":"revised"}`)
	if _, err := s.Commit(ctx, b, approve(t, s, b, proposal), "call", proposal); err == nil {
		t.Fatal("granted a changed task agent")
	}
	del("agent", task)
	update("im_connection", conn, `{"access":"listed","members":["U111111"],"concurrency":2}`)
	update("im_definition", def, `{"name":"renamed"}`)
	blocked("im_connection", fmt.Sprintf(`{"operation":"update","id":"%s","changes":{"enabled":true}}`, conn))
	account, err := store.NewStores(s.DB).IM.GetAccount(ctx, conn)
	if err != nil || account.Enabled || account.Concurrency != 2 || account.DefinitionVersion != 1 {
		t.Fatal(account, err)
	}
	del("im_definition", def)
	del("im_connection", conn)
	path := create("memory", `{"path":"global/team/note.md","content":"initial"}`)
	update("memory", path, `{"content":"updated"}`)
	deleteDir := `{"operation":"delete","id":"global/team/"}`
	stale, err := s.Preview(ctx, b, "memory", "configure_memory", deleteDir)
	if err != nil {
		t.Fatal(err)
	}
	create("memory", `{"path":"global/team/extra.md","content":"new"}`)
	if _, err := s.Commit(ctx, b, approve(t, s, b, stale), "call", stale); err == nil {
		t.Fatal("deleted unreviewed file")
	}
	del("memory", "global/team/")
	del("agent", ag)
	del("skill", sk)
	del("guardrail", g)
	del("mcp", m)
	del("provider", pv)
}

func TestProjection(t *testing.T) {
	s, b, a := fixture(t, everyGrant())
	for _, r := range authz.Resources {
		data, err := s.Query(t.Context(), b, "workbench_list", fmt.Sprintf(`{"resource":"%s"}`, r))
		if err != nil || strings.Contains(data, "sentinel-secret") {
			t.Fatal(r, err)
		}
	}
	detail, err := s.Query(t.Context(), b, "workbench_get", fmt.Sprintf(`{"resource":"providers","id":"%s"}`, a.ProviderID))
	if err != nil || strings.Contains(detail, "sentinel-secret") {
		t.Fatal(err)
	}
}
