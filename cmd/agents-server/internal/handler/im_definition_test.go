package handler

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
	"github.com/zzir/agents-go/cmd/agents-server/internal/testdb"
)

func TestIMDefinitionSharing(t *testing.T) {
	st := store.NewStores(testdb.New(t))
	svc := &imTestService{}
	owner := imEngine(st, svc, memberUser)
	admin := imEngine(st, svc, adminUser)
	other := imEngine(st, svc, otherUser)

	agent := func(name, scope string, tools bool) string {
		t.Helper()
		ac := &store.AgentConfig{Name: name, OwnerID: memberUser.ID, Scope: scope, Memory: store.MemoryGroup{Tools: tools}}
		if err := st.AgentConfigs.Create(t.Context(), ac); err != nil {
			t.Fatal(err)
		}
		return ac.ID
	}
	private := agent("local", store.ScopePrivate, true)
	shared := agent("team", store.ScopeGlobal, true)
	noMemory := agent("unavailable", store.ScopeGlobal, false)
	const root = "/definitions"
	const create = `{"name":" Review ","description":" Check documents ","agent_config_id":%q}`
	const replace = `{"name":"Editor","description":"Edit documents","response_mode":"active","agent_config_id":%q}`
	body := fmt.Sprintf(create, private)
	parse := func(raw string) store.IMDefinition {
		t.Helper()
		var d store.IMDefinition
		var keys map[string]any
		if json.Unmarshal([]byte(raw), &d) != nil || json.Unmarshal([]byte(raw), &keys) != nil || !store.IsID(d.ID) || d.OwnerID != memberUser.ID || len(keys) != 10 {
			t.Fatalf("unexpected definition: %s", raw)
		}
		return d
	}
	d := parse(imCall(t, owner, "POST", root, body, 201))
	if d.Revision != imRevision(d.ID, 1) || d.Scope != store.ScopePrivate || d.Name != "Review" || d.Description != "Check documents" || d.ResponseMode != "passive" {
		t.Fatal("creation must normalize private behavior", d)
	}
	path := root + "/" + d.ID
	imCall(t, owner, "POST", root, strings.Replace(body, "Review", "REVIEW", 1), 409)
	imCall(t, other, "POST", root, body, 400)
	imCall(t, admin, "POST", root, body, 400)
	imCall(t, owner, "POST", root, fmt.Sprintf(create, noMemory), 400)
	if got := imCall(t, other, "GET", root, "", 200); got != "[]" {
		t.Fatal("private definition visible", got)
	}
	imCall(t, other, "GET", path, "", 404)
	imCall(t, other, "PUT", path, fmt.Sprintf(replace, shared), 404, imRevision(d.ID, 1))
	imCall(t, other, "DELETE", path, "", 404, imRevision(d.ID, 1))
	imCall(t, other, "PATCH", path+"/scope", `{"scope":"global"}`, 404, imRevision(d.ID, 1))
	imCall(t, admin, "GET", path, "", 200)
	imCall(t, admin, "PUT", path, fmt.Sprintf(replace, shared), 403, imRevision(d.ID, 1))
	imCall(t, owner, "PATCH", path+"/scope", `{"scope":"global"}`, 403, imRevision(d.ID, 1))
	imCall(t, admin, "PATCH", path+"/scope", `{"scope":"global"}`, 400, imRevision(d.ID, 1))
	up := parse(imCall(t, owner, "PUT", path, fmt.Sprintf(replace, shared), 200, imRevision(d.ID, 1)))
	if up.Name != "Editor" || up.Description != "Edit documents" || up.ResponseMode != "active" || up.AgentConfigID != shared || up.Revision != imRevision(up.ID, 2) || !up.CreatedAt.Equal(d.CreatedAt) {
		t.Fatal("unexpected update", up)
	}
	imCall(t, admin, "PATCH", path+"/scope", `{"scope":"global"}`, 409, imRevision(d.ID, 1))
	pub := parse(imCall(t, admin, "PATCH", path+"/scope", `{"scope":"global"}`, 200, imRevision(d.ID, 2)))
	if pub.Revision != imRevision(pub.ID, 3) || pub.Scope != store.ScopeGlobal || pub.AgentConfigID != shared || pub.Name != up.Name {
		t.Fatal("publish changed content", pub)
	}
	if got := imCall(t, other, "GET", root, "", 200); !strings.Contains(got, d.ID) {
		t.Fatal("global definition missing", got)
	}
	imCall(t, other, "GET", path, "", 200)
	imCall(t, other, "PUT", path, fmt.Sprintf(replace, shared), 403, imRevision(d.ID, 3))
	imCall(t, other, "DELETE", path, "", 403, imRevision(d.ID, 3))
	imCall(t, other, "PATCH", path+"/scope", `{"scope":"private"}`, 403, imRevision(d.ID, 3))
	imCall(t, owner, "PUT", path, fmt.Sprintf(replace, private), 400, imRevision(d.ID, 3))
	imCall(t, admin, "PATCH", path+"/scope", `{"scope":"global"}`, 409, imRevision(d.ID, 3))
	imCall(t, owner, "PUT", path, fmt.Sprintf(replace, shared), 409, imRevision(d.ID, 2))
	imCall(t, admin, "PUT", path, fmt.Sprintf(replace, shared), 200, imRevision(d.ID, 3))
	imCall(t, owner, "PUT", path, fmt.Sprintf(replace, shared), 200, imRevision(d.ID, 4))
	var copied store.IMDefinition
	raw := imCall(t, other, "POST", root, `{"name":"Editor","description":"Edit documents","response_mode":"active","agent_config_id":"`+shared+`"}`, 201)
	if json.Unmarshal([]byte(raw), &copied) != nil || copied.ID == d.ID || copied.OwnerID != otherUser.ID || copied.Scope != store.ScopePrivate || copied.Revision != imRevision(copied.ID, 1) {
		t.Fatal("copy must be independent", raw)
	}
	retracted := parse(imCall(t, owner, "PATCH", path+"/scope", `{"scope":"private"}`, 200, imRevision(d.ID, 5)))
	if retracted.Scope != store.ScopePrivate || retracted.Revision != imRevision(retracted.ID, 6) {
		t.Fatal("unpublish failed", retracted)
	}
	imCall(t, other, "GET", path, "", 404)
	imCall(t, owner, "GET", root+"/"+copied.ID, "", 404)
	imCall(t, owner, "DELETE", path, "", 400)
	imCall(t, owner, "DELETE", path, "", 409, imRevision(d.ID, 5))
	imCall(t, owner, "DELETE", path, "", 204, imRevision(d.ID, 6))
	imCall(t, admin, "GET", path, "", 404)
	imCall(t, other, "GET", root+"/"+copied.ID, "", 200)
	imCall(t, admin, "DELETE", root+"/"+copied.ID, "", 204, imRevision(copied.ID, 1))
	if len(svc.synced) != 0 || len(svc.woken) != 0 {
		t.Fatal("definition changes must not start any connection")
	}
}

func TestIMDefinitionRejectsConnectionFields(t *testing.T) {
	st := store.NewStores(testdb.New(t))
	svc := &imTestService{}
	owner := imEngine(st, svc, memberUser)
	ac := &store.AgentConfig{OwnerID: memberUser.ID, Scope: store.ScopePrivate, Name: "writer", Memory: store.MemoryGroup{Tools: true}}
	if err := st.AgentConfigs.Create(t.Context(), ac); err != nil {
		t.Fatal(err)
	}
	const root = "/definitions"
	body := fmt.Sprintf(`{"name":"Writer","agent_config_id":%q}`, ac.ID)
	raw := imCall(t, owner, "POST", root, body, 201)
	var d store.IMDefinition
	if err := json.Unmarshal([]byte(raw), &d); err != nil {
		t.Fatal(err)
	}
	path := root + "/" + d.ID
	for _, field := range []string{"bot_token", "app_token", "workspace_id", "members", "channels", "approvers", "access", "dm_approver", "guardrail_contact", "unified_approvals", "mcp_servers", "instructions", "enabled", "owner_id", "scope", "id", "definition_id", "session_id", "memory"} {
		// A null value would be ignored for many Go types. The key alone must fail.
		extra := fmt.Sprintf(`"%s":null,`, field)
		imCall(t, owner, "POST", root, "{"+extra+body[1:], 400)
		imCall(t, owner, "PUT", path, `{"version":1,`+extra+body[1:], 400)
	}
	for _, invalid := range []string{
		body + `{}`,
		`{"name":"test"}`,
		strings.Replace(body, "Writer", strings.Repeat("界", 36), 1),
		strings.Replace(body, "Writer", " ", 1),
		`{"description":"` + strings.Repeat("x", 301) + `",` + body[1:],
		`{"response_mode":"other",` + body[1:],
		`{"response_mode":"active","description":" ",` + body[1:],
	} {
		imCall(t, owner, "POST", root, invalid, 400)
	}
	imCall(t, owner, "PUT", path, body, 400)
	imCall(t, owner, "PATCH", path+"/scope", `{"scope":"global","version":1,"members":[]}`, 400)
	if got := imCall(t, owner, "GET", path, "", 200); got != raw {
		t.Fatal("failed writes changed the definition")
	}
}
