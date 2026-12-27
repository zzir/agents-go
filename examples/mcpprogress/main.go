// Command mcpprogress runs a local MCP tool with a scripted model.
// Run from this checkout with go run ./examples/mcpprogress.
package main

import (
	"context"
	"fmt"
	"log"
	"time"

	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/zzir/agents-go/agents"
	"github.com/zzir/agents-go/internal/agentstest"
	"github.com/zzir/agents-go/mcp"
)

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	srv := mcpsdk.NewServer(&mcpsdk.Implementation{Name: "library", Version: "1"}, nil)
	mcpsdk.AddTool(srv, &mcpsdk.Tool{Name: "index_books"}, indexBooks)
	client, peer := mcpsdk.NewInMemoryTransports()
	go func() { _ = srv.Run(ctx, peer) }()
	conn, err := mcp.NewWithTransport(ctx, "library", client, mcp.Options{})
	if err != nil {
		return err
	}
	defer conn.Close()

	// The repository's test model makes this example independent of API keys.
	model := agentstest.NewResponseBuilder().
		FunctionCall("index_books", "index-1", "{}").
		NewTurn().Text("The catalog is ready.").Build()
	agent := &agents.Agent{Name: "librarian", ModelImpl: model, MCPServers: []agents.MCPServer{conn}}
	stream, _ := agents.Run(ctx, agent, "Index the library.", agents.RunOptions{})
	for event, err := range stream {
		if err != nil {
			return err
		}
		switch e := event.(type) {
		case *agents.ToolProgressEvent:
			fmt.Printf("[%s] %s", e.CallID, e.Result.Text())
		case *agents.RunCompletedEvent:
			fmt.Println(e.Result.FinalOutputString())
		}
	}
	return nil
}

func indexBooks(ctx context.Context, req *mcpsdk.CallToolRequest, _ struct{}) (*mcpsdk.CallToolResult, any, error) {
	token := req.Params.GetProgressToken()
	for i, section := range []string{"History", "Science", "Art"} {
		if token != nil {
			err := req.Session.NotifyProgress(ctx, &mcpsdk.ProgressNotificationParams{
				ProgressToken: token, Progress: float64(i + 1), Total: 3, Message: section,
			})
			if err != nil {
				return nil, nil, err
			}
		}
		time.Sleep(100 * time.Millisecond) // Stand in for indexing a section.
	}
	return &mcpsdk.CallToolResult{Content: []mcpsdk.Content{&mcpsdk.TextContent{Text: "Indexed 3 sections"}}}, nil, nil
}
