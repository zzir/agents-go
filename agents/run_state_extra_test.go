package agents_test

import (
	"encoding/json"
	"testing"

	"github.com/zzir/agents-go/agents"
)

// RunState.Extra is carried verbatim: the bytes a host stored come back
// byte-identical after decode and re-encode, whatever they hold — the SDK
// never parses them.
func TestRunStateExtraRoundTrips(t *testing.T) {
	registry := map[string]*agents.Agent{"a": {Name: "a"}}
	in := []byte(`{"schema_version":"` + agents.RunStateSchemaVersion + `","current_agent":"a",
		"extra":{"host:review":{"required":true},"host:note":"  raw,  spacing kept "}}`)

	st, err := agents.RunStateFromJSON(in, registry)
	if err != nil {
		t.Fatal(err)
	}
	if got := string(st.Extra["host:review"]); got != `{"required":true}` {
		t.Errorf("Extra[host:review] = %s, want the stored object", got)
	}
	if got := string(st.Extra["host:note"]); got != `"  raw,  spacing kept "` {
		t.Errorf("Extra[host:note] = %s, want the raw string bytes", got)
	}

	out, err := st.MarshalJSON()
	if err != nil {
		t.Fatal(err)
	}
	var reread struct {
		Extra map[string]json.RawMessage `json:"extra"`
	}
	if err := json.Unmarshal(out, &reread); err != nil {
		t.Fatal(err)
	}
	if string(reread.Extra["host:review"]) != string(st.Extra["host:review"]) ||
		string(reread.Extra["host:note"]) != string(st.Extra["host:note"]) {
		t.Errorf("re-encoded extra differs from what was decoded: %s", out)
	}
}
