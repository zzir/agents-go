package store_test

import (
	"encoding/json"
	"testing"

	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
)

func TestFallbackModelsRequireProviderIDs(t *testing.T) {
	var g store.ResilienceGroup
	if err := json.Unmarshal([]byte(`{"fallback_models":[{"provider_id":"p1","model":"m1"}]}`), &g); err != nil {
		t.Fatal(err)
	}
	if len(g.FallbackModels) != 1 || g.FallbackModels[0].ProviderID != "p1" || g.FallbackModels[0].Model != "m1" {
		t.Fatalf("array form: %#v", g.FallbackModels)
	}
	for _, bad := range []string{
		`{"fallback_models":"[]"}`,
		`{"fallback_models":[{"model":"m"}]}`,
		`{"fallback_models":[{"provider_id":"p1","api_key":"x"}]}`,
		`{"fallback_models":[{"provider_id":"p1","provider_type":"openai"}]}`,
		`{"fallback_models":"{not json"}`,
		`{"fallback_models":[{"model":"m","provider":"anthropic"}]}`,
		`{"fallback_models":"[{\"model\":\"m\"}] {\"stray\":true}"}`,
	} {
		if err := json.Unmarshal([]byte(bad), &g); err == nil {
			t.Errorf("%s must not decode", bad)
		}
	}
}
