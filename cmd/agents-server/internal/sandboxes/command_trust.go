package sandboxes

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"maps"
	"sync"
)

// CommandScope pins approvals to the executor that the user reviewed.
type CommandScope struct {
	AgentID, WorkspaceID, SandboxID string
	Generation, Revision            int64
}

// CommandScope identifies this workspace and its sandbox revision.
func (s Spec) CommandScope() CommandScope {
	return CommandScope{s.AgentID, s.Workspace.ID, s.Sandbox.ID, s.Workspace.RuntimeGen, s.Sandbox.Revision}
}

type commandGrant struct {
	scope CommandScope
	hash  string
}

// CommandTrust holds exact and all-command grants for one session or run.
type CommandTrust struct {
	mu       sync.RWMutex
	approved map[commandGrant]bool
}

func (t *CommandTrust) trusted(scope CommandScope, hash string) bool {
	t.mu.RLock()
	defer t.mu.RUnlock()
	return hash != "" && (t.approved[commandGrant{scope, "*"}] || t.approved[commandGrant{scope, hash}])
}

// AllowCommand grants a specific foreground command.
func (t *CommandTrust) AllowCommand(scope CommandScope, hash string) {
	if hash == "" {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.approved == nil {
		t.approved = make(map[commandGrant]bool)
	}
	t.approved[commandGrant{scope, hash}] = true
}

// AllowAll grants fresh foreground commands for one executor.
func (t *CommandTrust) AllowAll(scope CommandScope) { t.AllowCommand(scope, "*") }

// TrustStore maps a session id to its CommandTrust, in memory: trust resets on restart.
type TrustStore struct {
	mu        sync.Mutex
	bySession map[string]*CommandTrust
	// withheld is the runs started without their session's standing trust.
	withheld map[string]withheldRun
}

// withheldRun is a run's own grants, under the session whose trust it was denied.
type withheldRun struct {
	sessionID string
	trust     *CommandTrust
}

// NewTrustStore returns an empty store.
func NewTrustStore() *TrustStore {
	return &TrustStore{bySession: make(map[string]*CommandTrust), withheld: make(map[string]withheldRun)}
}

type runTrustKey struct{}

// WithRunTrust marks a run's context so exec_command reads own instead of the
// session's trust — invariant 84.
func WithRunTrust(ctx context.Context, own *CommandTrust) context.Context {
	return context.WithValue(ctx, runTrustKey{}, own)
}

func runTrust(ctx context.Context) *CommandTrust {
	own, _ := ctx.Value(runTrustKey{}).(*CommandTrust)
	return own
}

// WithholdRun returns runID's own trust, empty the first time: the run reads it
// instead of sessionID's, and the work it starts can be told from a person's.
func (s *TrustStore) WithholdRun(sessionID, runID string) *CommandTrust {
	s.mu.Lock()
	defer s.mu.Unlock()
	w, ok := s.withheld[runID]
	if !ok {
		w = withheldRun{sessionID: sessionID, trust: &CommandTrust{}}
		s.withheld[runID] = w
	}
	return w.trust
}

// RunTrust returns the trust WithholdRun made for runID, or nil.
func (s *TrustStore) RunTrust(runID string) *CommandTrust {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.withheld[runID].trust
}

// ForSession returns the session's trust, created empty on first use.
func (s *TrustStore) ForSession(id string) *CommandTrust {
	s.mu.Lock()
	defer s.mu.Unlock()
	t := s.bySession[id]
	if t == nil {
		t = &CommandTrust{}
		s.bySession[id] = t
	}
	return t
}

// Forget drops a session's trust and its withheld runs (the session-delete path).
func (s *TrustStore) Forget(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.bySession, id)
	maps.DeleteFunc(s.withheld, func(_ string, w withheldRun) bool { return w.sessionID == id })
}

type commandArgs struct {
	Cmd            string `json:"cmd"`
	Workdir        string `json:"workdir"`
	SessionID      string `json:"session_id"`
	Background     bool   `json:"background"`
	TimeoutSeconds int    `json:"timeout_seconds"`
}

// Reject duplicate, mis-cased or unknown fields before granting any trust.
func foreground(args string) (commandArgs, bool) {
	var a commandArgs
	err := jsonv2.Unmarshal([]byte(args), &a, jsonv2.RejectUnknownMembers(true))
	return a, err == nil && a.Cmd != "" && a.SessionID == "" && !a.Background
}

// AutomaticRead admits only a literal directory query with default shell state.
func AutomaticRead(args string) bool {
	a, ok := foreground(args)
	return ok && a.Workdir == "" && a.TimeoutSeconds >= 0 && a.TimeoutSeconds <= 30 &&
		(a.Cmd == "pwd" || a.Cmd == "pwd -P" || a.Cmd == "pwd -L")
}

// CommandHash covers an exact foreground command in a fresh shell. Stateful
// and background calls always need their own decision.
func CommandHash(argsJSON string) string {
	a, ok := foreground(argsJSON)
	if !ok {
		return ""
	}
	data, _ := json.Marshal(a)
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}
