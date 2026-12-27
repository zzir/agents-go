package mcp

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/zzir/agents-go/agents"
	"github.com/zzir/agents-go/internal/agentstest"
)

func TestMCPProgressSlowConsumer(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := &Server{}
		p := s.trackProgress(&agents.ToolContext{}, &mcpsdk.CallToolParams{})
		notify := func(token any, message string) {
			s.notifyProgress(t.Context(), &mcpsdk.ProgressNotificationClientRequest{
				Params: &mcpsdk.ProgressNotificationParams{ProgressToken: token, Progress: 1, Message: message},
			})
		}
		notify("unknown", "unrelated")
		notify(42, "unrelated")
		notify(p.token, strings.Repeat("界", 1025))
		for range 20 {
			notify(p.token, "more")
		}
		if len(p.updates) != 16 {
			t.Fatalf("queued %d updates, want 16", len(p.updates))
		}
		if got := <-p.updates; got != "1  "+strings.Repeat("界", 1024)+"\n" {
			t.Fatalf("unexpected first update %q", got)
		}
		s.stopProgress(p)
		notify(p.token, "late")
		if len(p.updates) != 15 {
			t.Fatal("late progress reached a detached call")
		}
	})
}

func TestMCPProgressSharedConnection(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	release := make(chan struct{})
	done := sync.OnceFunc(func() { close(release) })
	defer done()
	tokens := make(chan string, 2)
	server := startServer(t, Options{ToolNamePrefix: "m_"}, func(srv *mcpsdk.Server) {
		mcpsdk.AddTool(srv, &mcpsdk.Tool{Name: "wait", Meta: mcpsdk.Meta{"progressToken": "static", "label": "ok"}},
			func(ctx context.Context, req *mcpsdk.CallToolRequest, args echoArgs) (*mcpsdk.CallToolResult, any, error) {
				token, _ := req.Params.GetProgressToken().(string)
				if token == "" || token == "static" || req.Params.Meta["label"] != "ok" {
					t.Errorf("unexpected request metadata: %v", req.Params.Meta)
				}
				tokens <- token
				if err := req.Session.NotifyProgress(ctx, &mcpsdk.ProgressNotificationParams{
					ProgressToken: token, Progress: 1, Total: 2, Message: args.Text,
				}); err != nil {
					return nil, nil, err
				}
				select {
				case <-release:
				case <-ctx.Done():
					return nil, nil, ctx.Err()
				}
				return &mcpsdk.CallToolResult{Content: []mcpsdk.Content{&mcpsdk.TextContent{Text: "finished"}}}, nil, nil
			})
	})
	model := agentstest.NewResponseBuilder().
		FunctionCall("m_wait", "a", `{"text":"first status"}`).
		FunctionCall("m_wait", "b", `{"text":"second status"}`).
		NewTurn().Text("done").Build()
	agent := &agents.Agent{Name: "test", ModelImpl: model, MCPServers: []agents.MCPServer{server}}
	stream, _ := agents.Run(ctx, agent, "go", agents.RunOptions{})
	got := map[string]string{}
	for event, err := range stream {
		if err != nil {
			t.Fatal(err)
		}
		if p, ok := event.(*agents.ToolProgressEvent); ok {
			if p.ToolName != "m_wait" {
				t.Fatalf("unexpected tool name: %s", p.ToolName)
			}
			got[p.CallID] += p.Result.Text()
			if len(got) == 2 {
				done()
			}
		}
	}
	if got["a"] != "1/2  first status\n" || got["b"] != "1/2  second status\n" {
		t.Fatalf("wrong progress routing: %v", got)
	}
	if a, b := <-tokens, <-tokens; a == b {
		t.Fatal("two concurrent calls shared a progress token")
	}
	input, err := json.Marshal(model.LastRequest().Input)
	if err != nil || strings.Contains(string(input), "1/2") || !strings.Contains(string(input), "finished") {
		t.Fatalf("model input: %s, err=%v", input, err)
	}
	checkNoProgress(t, server)
}

func TestMCPProgressStopsWhenCallerLeaves(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	release := make(chan struct{})
	finished := make(chan struct{})
	server := startServer(t, Options{}, func(srv *mcpsdk.Server) {
		mcpsdk.AddTool(srv, &mcpsdk.Tool{Name: "wait"}, func(ctx context.Context, req *mcpsdk.CallToolRequest, _ struct{}) (*mcpsdk.CallToolResult, any, error) {
			defer close(finished)
			p := &mcpsdk.ProgressNotificationParams{ProgressToken: req.Params.GetProgressToken(), Progress: 3}
			if err := req.Session.NotifyProgress(ctx, p); err != nil {
				return nil, nil, err
			}
			select {
			case <-release:
			case <-ctx.Done():
				return nil, nil, ctx.Err()
			}
			p.Progress++
			return &mcpsdk.CallToolResult{}, nil, req.Session.NotifyProgress(ctx, p)
		})
	})
	model := agentstest.NewResponseBuilder().FunctionCall("wait", "call", "{}").Build()
	agent := &agents.Agent{Name: "test", ModelImpl: model, MCPServers: []agents.MCPServer{server}}
	stream, _ := agents.Run(ctx, agent, "go", agents.RunOptions{})
	var got string
	for event, err := range stream {
		if err != nil {
			t.Fatal(err)
		}
		if p, ok := event.(*agents.ToolProgressEvent); ok {
			got = p.Result.Text()
			break
		}
	}
	close(release)
	if got != "3\n" {
		t.Fatalf("unexpected progress %q", got)
	}
	checkNoProgress(t, server)
	select {
	case <-finished:
	case <-ctx.Done():
		t.Fatal("detached call did not finish")
	}
	if got := callExposedTool(t, server, "echo", `{"text":"ok"}`).Text(); got != "echo: ok" {
		t.Fatalf("shared connection unusable after cancellation: %s", got)
	}
}

func checkNoProgress(t *testing.T, server *Server) {
	t.Helper()
	server.mu.Lock()
	defer server.mu.Unlock()
	if len(server.progress) != 0 {
		t.Fatalf("%d progress listeners left", len(server.progress))
	}
}
