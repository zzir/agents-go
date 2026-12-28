package mcpservers

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync/atomic"
	"testing"

	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
	"github.com/zzir/agents-go/cmd/agents-server/internal/testdb"
)

func TestToolSelectionAndPlanningTrust(t *testing.T) {
	for _, tc := range []struct {
		enabled []string
		want    []string
	}{
		{nil, []string{"search", "read_thread"}},
		{[]string{}, nil},
		{[]string{"search", "slack_create_canvas"}, []string{"search"}},
		{[]string{"Search", "s__search"}, nil},
	} {
		hc := store.HTTPMcpConfig{EnabledTools: tc.enabled, ReadOnlyTools: []string{
			"search", "read_thread", "chat.postMessage", "slack_create_canvas", "slack_update_canvas", "slack_delete_message",
		}}
		raw, err := json.Marshal(hc)
		if err != nil {
			t.Fatal(err)
		}
		var got store.HTTPMcpConfig
		if err := json.Unmarshal(raw, &got); err != nil || (got.EnabledTools == nil) != (tc.enabled == nil) {
			t.Fatalf("selection round trip %s: %v", raw, err)
		}
		if trusted := TrustedReadTools(got); !slices.Equal(trusted, tc.want) {
			t.Fatalf("selection %s: planning tools = %v, want %v", raw, trusted, tc.want)
		}
	}
}

func TestForAgentRechecksCachedToolsAndCapturedCalls(t *testing.T) {
	ctx := t.Context()
	srv := mcpsdk.NewServer(&mcpsdk.Implementation{Name: "catalog", Version: "1"}, nil)
	var calls atomic.Int32
	add := func(name string) {
		mcpsdk.AddTool(srv, &mcpsdk.Tool{Name: name}, func(context.Context, *mcpsdk.CallToolRequest, struct{}) (*mcpsdk.CallToolResult, any, error) {
			calls.Add(1)
			return &mcpsdk.CallToolResult{}, nil, nil
		})
	}
	add("search")
	add("send_message")
	endpoint := httptest.NewServer(mcpsdk.NewStreamableHTTPHandler(func(*http.Request) *mcpsdk.Server { return srv }, &mcpsdk.StreamableHTTPOptions{JSONResponse: true}))
	t.Cleanup(endpoint.Close)
	rows := store.NewMcpServerStore(testdb.New(t))
	mgr := NewManager(ctx)
	t.Cleanup(mgr.CloseAll)
	cfg := &store.McpServerConfig{Name: "docs", OwnerID: store.LocalUserID, Enabled: true, Config: []byte(`{"endpoint":"` + endpoint.URL + `","enabled_tools":["search"]}`)}
	if err := rows.Create(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	if err := mgr.Connect(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	live := mgr.Get(cfg.ID)
	row, err := rows.Get(ctx, cfg.ID)
	if err != nil {
		t.Fatal(err)
	}
	view := ForAgent(live, mgr, rows, row)
	tools, err := view.ListTools(ctx, nil, nil)
	if err != nil || len(tools) != 1 || tools[0].Name != "docs__search" {
		t.Fatalf("restricted list: %v %v", tools, err)
	}
	add("new_tool")
	live.InvalidateToolsCache()
	full, err := live.ListTools(ctx, nil, nil)
	if err != nil || len(full) != 3 {
		t.Fatalf("catalog: %v %v", full, err)
	}
	got, err := view.ListTools(ctx, nil, nil)
	if err != nil || len(got) != 1 {
		t.Fatalf("new tool was admitted: %v %v", got, err)
	}
	if _, err := tools[0].OnInvoke(ctx, nil, "{}"); err != nil {
		t.Fatal(err)
	}
	// Revoke in storage before the connection is even reconciled.
	row.Config = []byte(`{"endpoint":"` + endpoint.URL + `","enabled_tools":[]}`)
	if err := rows.Update(ctx, row.ID, row, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := tools[0].OnInvoke(ctx, nil, "{}"); !errors.Is(err, errToolUnavailable) || calls.Load() != 1 {
		t.Fatalf("revoked call: %v, remote requests: %d", err, calls.Load())
	}
	row, err = rows.Get(ctx, cfg.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := ForAgent(live, mgr, rows, row).ListTools(ctx, nil, nil); err != nil || len(got) != 0 {
		t.Fatalf("all disabled: %v %v", got, err)
	}
}
