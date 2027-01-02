package authz

import (
	"encoding/json"
	"testing"
)

func TestLimits(t *testing.T) {
	for _, role := range []string{"admin", "member", ""} {
		a := Actor{"me", role}
		for _, op := range Actions {
			if a.Delegated("agents", op, "private", "other") || a.Delegated("im_connections", op, "global", "other") {
				t.Fatal(role, op)
			}
			if a.Delegated("agents", op, "global", "me") != (role != "" && (op == Read || op == List)) {
				t.Fatal(role, op)
			}
			if a.Delegated("agents", op, "private", "me") != (role != "") {
				t.Fatal(role, op)
			}
			if a.MayGrant("guardrails", op) != (role == "admin" || role == "member" && op == List) {
				t.Fatal(role, op)
			}
			if a.MayGrant("sandboxes", op) != (role == "admin") {
				t.Fatal(role, op)
			}
			if a.Scoped(op, "private", "other") != (role == "admin" && (op == List || op == Read || op == Delete)) {
				t.Fatal(role, op)
			}
			g := Grants{Enabled: true, Agents: []Action{op}}
			for _, other := range Actions {
				if g.Allows("agents", other) != (op == other) {
					t.Fatal(op, other)
				}
			}
		}
	}
	if CanDecide("pat") || CanDecide("") || !CanDecide("session") || !CanDecide("static") {
		t.Fatal("decision credentials")
	}
	var g Grants
	for _, data := range []string{`{"members":["list"]}`, `{"Agents":["update"]}`, `{"agents":["list"],"agents":["delete"]}`, `{"agents":null}`, `{"agents":["connect"]}`, `{"agents":["list","list"]}`} {
		if json.Unmarshal([]byte(data), &g) == nil {
			t.Fatal(data)
		}
	}
}
