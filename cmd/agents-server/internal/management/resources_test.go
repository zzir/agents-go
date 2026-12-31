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
	blocked("provider", `{"operation":"delete","operation":"create","config":{"name":"test","type":"chat_completions","base_url":"https://example.invalid/v1"}}`)
	blocked("provider", `{"operation":"create","config":{"name":"test","name":"other","type":"chat_completions","base_url":"https://example.invalid/v1"}}`)
	if _, err := s.Preview(ctx, b, "providers", "configure_skill", `{"operation":"create","config":{"name":"test","type":"chat_completions","base_url":"https://example.invalid/v1"}}`); err == nil {
		t.Fatal("mismatched tool")
	}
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
	blocked("agent", fmt.Sprintf(`{"operation":"delete","id":"%s"}`, ag))
	blocked("agent", fmt.Sprintf(`{"operation":"update","id":"%s","changes":{"memory":{"memory_tools":false}}}`, ag))
	task := create("agent", fmt.Sprintf(`{"name":"task","provider_id":"%s","model":"local","memory":{"memory_tools":true}}`, pv))
	proposal, err := s.Preview(ctx, b, "im_connections", "configure_im_connection", fmt.Sprintf(`{"operation":"update","id":"%s","changes":{"task_agents":["%s"]}}`, conn, task))
	if err != nil {
		t.Fatal(err)
	}
	update("agent", task, `{"instructions":"revised"}`)
	if _, err := s.Commit(ctx, b, approve(t, s, b, proposal), "call", proposal); err == nil {
		t.Fatal("granted a changed task agent")
	}
	update("im_connection", conn, fmt.Sprintf(`{"task_agents":["%s"]}`, task))
	blocked("agent", fmt.Sprintf(`{"operation":"delete","id":"%s"}`, task))
	blocked("agent", fmt.Sprintf(`{"operation":"update","id":"%s","changes":{"memory":{"memory_tools":false}}}`, task))
	update("im_connection", conn, `{"task_agents":[]}`)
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
	blocked("memory", `{"operation":"update","id":"global/team/note.md","changes":{"path":""}}`)
	blocked("memory", `{"operation":"create","config":{"path":"global/empty.md"}}`)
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

func TestMemberResources(t *testing.T) {
	ctx := t.Context()
	s, admin, other := fixture(t, everyGrant())
	st := store.NewStores(s.DB)
	u := &store.User{Role: store.RoleMember, Email: "member@example.test"}
	if _, err := s.DB.NewInsert().Model(u).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	pv := &store.Provider{OwnerID: u.ID, Scope: store.ScopePrivate, Name: "own"}
	if err := st.Providers.Create(ctx, pv); err != nil {
		t.Fatal(err)
	}
	grants := everyGrant()
	a := &store.AgentConfig{OwnerID: u.ID, Scope: store.ScopePrivate, Name: "assistant", Model: "local", ProviderID: pv.ID, Skills: store.StringList{}, Behavior: store.BehaviorGroup{Management: &grants}}
	if err := st.AgentConfigs.Create(ctx, a); err == nil {
		t.Fatal("site grants accepted for a member")
	}
	grants.Demote()
	if err := st.AgentConfigs.Create(ctx, a); err != nil {
		t.Fatal(err)
	}
	chat := &store.Session{ID: store.NewID(), OwnerID: u.ID, AgentConfigID: a.ID, Name: "member"}
	if err := st.Sessions.Create(ctx, chat); err != nil {
		t.Fatal(err)
	}
	b, err := store.BindManagement(ctx, s.DB, chat.ID, u.ID, a, true, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, res := range []string{"memory", "guardrails", "sandboxes"} {
		data, err := s.Query(ctx, b, "workbench_list", fmt.Sprintf(`{"resource":"%s"}`, res))
		if res == "guardrails" {
			if err != nil || !strings.Contains(data, "content_filter") || strings.Contains(data, "pattern") {
				t.Fatal("guardrail names", err)
			}
		} else if err == nil {
			t.Fatal("listed admin resources", res)
		}
	}
	for _, pair := range []struct {
		actor   *store.ManagementBinding
		foreign *store.AgentConfig
	}{{b, other}, {admin, a}} {
		rows, err := s.Query(ctx, pair.actor, "workbench_list", `{"resource":"providers"}`)
		if err != nil || strings.Contains(rows, pair.foreign.ProviderID) {
			t.Fatal("foreign provider in list", err)
		}
		if _, err := s.Query(ctx, pair.actor, "workbench_get", fmt.Sprintf(`{"resource":"providers","id":"%s"}`, pair.foreign.ProviderID)); err == nil {
			t.Fatal("foreign provider read")
		}
	}
	worker := apply(t, s, b, "configure_agent", fmt.Sprintf(`{"operation":"create","config":{"name":"worker","model":"local","provider_id":"%s","guardrails":{"guardrails":["content_filter"]},"memory":{"memory_tools":true}}}`, pv.ID))
	def := apply(t, s, b, "configure_im_definition", fmt.Sprintf(`{"operation":"create","config":{"name":"bot","agent_config_id":"%s"}}`, worker))
	conn := apply(t, s, b, "configure_im_connection", fmt.Sprintf(`{"operation":"create","config":{"name":"my bot","definition_id":"%s","definition_version":1}}`, def))
	account, err := st.IM.GetAccount(ctx, conn)
	if err != nil || account.Enabled || account.OwnerID != u.ID {
		t.Fatal("wrong installation", err)
	}
	if _, err := s.Query(ctx, admin, "workbench_get", fmt.Sprintf(`{"resource":"im_connections","id":"%s"}`, conn)); err == nil {
		t.Fatal("admin read another owner's installation")
	}
	update := fmt.Sprintf(`{"operation":"update","id":"%s","changes":{"concurrency":2}}`, conn)
	rev, err := s.Preview(ctx, b, "im_connections", "configure_im_connection", update)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Preview(ctx, admin, "im_connections", "configure_im_connection", update); err == nil {
		t.Fatal("admin proposed a foreign edit")
	}
	account.Enabled, account.AppToken, account.BotToken = true, "sample-app", "sample-bot"
	if err := st.IM.SaveAccount(ctx, account, "mask"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Commit(ctx, b, approve(t, s, b, rev), "call", rev); err == nil {
		t.Fatal("edited a reactivated connection")
	}
}

func TestTransitiveManagementDependencies(t *testing.T) {
	ctx := t.Context()
	s, b, m := fixture(t, everyGrant())
	st := store.NewStores(s.DB)
	sk := &store.Skill{Name: "guide", OwnerID: b.Owner, Scope: store.ScopePrivate, SourceRepo: "https://github.com/example/skills", SourcePath: "guide/SKILL.md", SourceSHA: "abc", Description: "Instructions", Content: "---\nname: guide\ndescription: Instructions\n---\nOriginal"}
	if err := st.Skills.Create(ctx, sk); err != nil {
		t.Fatal(err)
	}
	list, err := s.Query(ctx, b, "workbench_list", `{"resource":"skills","search":"example/skills:guide"}`)
	if err != nil || !strings.Contains(list, sk.ID) || strings.Contains(list, "Original") {
		t.Fatal("imported skill projection", list, err)
	}
	update := fmt.Sprintf(`{"operation":"update","id":"%s","changes":{"content":"---\nname: guide\ndescription: Instructions\n---\nEdited"}}`, sk.ID)
	apply(t, s, b, "configure_skill", update)
	edited, err := st.Skills.Get(ctx, sk.ID)
	if err != nil || !edited.Detached || edited.SourceRepo != sk.SourceRepo || edited.SourcePath != sk.SourcePath || edited.SourceSHA != sk.SourceSHA {
		t.Fatal("lost source", err)
	}
	agent := func(name string) *store.AgentConfig {
		return &store.AgentConfig{Name: name, OwnerID: b.Owner, Scope: store.ScopePrivate, ProviderID: m.ProviderID, Model: "local", Skills: store.StringList{}}
	}
	worker := agent("worker")
	worker.Skills = store.StringList{sk.ID}
	if err := st.AgentConfigs.Create(ctx, worker); err != nil {
		t.Fatal(err)
	}
	relay := agent("relay")
	relay.Handoffs = store.StringList{worker.ID}
	if err := st.AgentConfigs.Create(ctx, relay); err != nil {
		t.Fatal(err)
	}
	worker.Handoffs = store.StringList{relay.ID}
	if err := st.AgentConfigs.Update(ctx, worker.ID, worker, nil); err != nil {
		t.Fatal(err)
	}
	update = strings.Replace(update, "Edited", "Changed", 1)
	review, err := s.Preview(ctx, b, "skills", "configure_skill", update)
	if err != nil {
		t.Fatal(err)
	}
	manager := agent("manager-two")
	manager.Behavior.Management = m.Behavior.Management
	manager.Handoffs = store.StringList{relay.ID}
	if err := st.AgentConfigs.Create(ctx, manager); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Commit(ctx, b, approve(t, s, b, review), "call", review); err == nil {
		t.Fatal("new indirect manager missed during review")
	}
	if _, err := s.Preview(ctx, b, "skills", "configure_skill", update); err == nil {
		t.Fatal("changed a manager through a skill")
	}
	if _, err := s.Preview(ctx, b, "agents", "configure_agent", fmt.Sprintf(`{"operation":"update","id":"%s","changes":{"instructions":"new"}}`, worker.ID)); err == nil {
		t.Fatal("indirect handoff changed")
	}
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
