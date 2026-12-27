package mcp

import (
	"context"
	"crypto/rand"
	"fmt"

	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/zzir/agents-go/agents"
)

type toolProgress struct {
	token   string
	updates chan string
	tc      *agents.ToolContext
}

func (s *Server) trackProgress(tc *agents.ToolContext, params *mcpsdk.CallToolParams) toolProgress {
	// Model call IDs can repeat across runs sharing this connection.
	p := toolProgress{token: rand.Text(), updates: make(chan string, 16), tc: tc}
	params.SetProgressToken(p.token)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.progress == nil {
		s.progress = make(map[string]chan string)
	}
	s.progress[p.token] = p.updates
	return p
}

func (s *Server) stopProgress(p toolProgress) {
	s.mu.Lock()
	delete(s.progress, p.token)
	s.mu.Unlock()
}

func (s *Server) notifyProgress(_ context.Context, req *mcpsdk.ProgressNotificationClientRequest) {
	p := req.Params
	if p == nil {
		return
	}
	token, ok := p.ProgressToken.(string)
	if !ok {
		return
	}
	s.mu.Lock()
	updates := s.progress[token]
	s.mu.Unlock()
	if updates == nil {
		return
	}
	line := fmt.Sprintf("%g", p.Progress)
	if p.Total > 0 {
		line += fmt.Sprintf("/%g", p.Total)
	}
	if p.Message != "" {
		line += fmt.Sprintf("  %.1024s", p.Message)
	}
	// A slow stream consumer must never stall other calls on this connection.
	select {
	case updates <- line + "\n":
	default:
	}
}

func (p toolProgress) emit(ctx context.Context, line string) {
	if ctx.Err() == nil {
		p.tc.Emit(agents.TextResult(line))
	}
}
