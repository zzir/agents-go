package bridge

import (
	"context"
	"errors"
	"fmt"

	"github.com/zzir/agents-go/agents"
	"github.com/zzir/agents-go/agents/memory"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
)

// memoryTools builds the memory_* tools for a chat run under store.MemoryPolicies.
func (r *Runner) memoryTools(ctx context.Context, ownerID string, built *BuildResult) []*agents.Tool {
	admin := built.im == nil && ownerIsAdmin(ctx, r.Deps, ownerID)
	specs := memoryScopes(built, ownerID, admin)
	rm := reviewedMemory{store.NewRunMemory(r.db, r.Deps.Memories, ownerID, admin)}
	if built.im != nil {
		rm.RunMemory = store.NewIMRunMemory(r.db, r.Deps.Memories, ownerID, built.im.run)
	}
	resolve := func(_ context.Context, rc *agents.RunContext, spec memory.ScopeSpec) (memory.Store, memory.Scope, error) {
		switch spec.Name {
		case store.MemoryScopeSession:
			sid, _ := rc.Context.(string)
			if sid == "" {
				return nil, memory.Scope{}, errors.New("memory: no session in the run context")
			}
			return rm, memory.Scope{Kind: store.MemoryScopeSession, ID: sid}, nil
		case store.MemoryScopeAgent:
			if built.im != nil {
				return rm, memory.Scope{Kind: store.MemoryScopeIMAgent, ID: built.im.account.ID}, nil
			}
			return rm, memory.Scope{Kind: store.MemoryScopeAgent, ID: built.Config.ID}, nil
		case store.MemoryScopeGlobal:
			return rm, memory.Scope{Kind: store.MemoryScopeGlobal}, nil
		case store.MemoryScopeChat:
			return rm, memory.Scope{Kind: spec.Name, ID: built.im.place.ID}, nil
		case store.MemoryScopeUser:
			return rm, memory.Scope{Kind: store.MemoryScopeUser, ID: ownerID}, nil
		}
		return nil, memory.Scope{}, fmt.Errorf("memory: no scope %q", spec.Name)
	}
	tools := memory.Tools(specs, resolve)
	for _, t := range tools {
		if built.im != nil {
			describeIMMemoryPath(t, !built.im.place.DM)
		}
		if !t.ReadOnly {
			if built.im != nil && built.im.run.DirectRequest() {
				built.im.bindMemoryRequest(t)
			}
			bindMemoryReview(t, built)
		}
	}
	return tools
}

// Slack distinguishes local facts from project facts shared across channels.
func describeIMMemoryPath(t *agents.Tool, channel bool) {
	props, _ := t.ParamsJSONSchema["properties"].(map[string]any)
	path, _ := props["path"].(map[string]any)
	if path == nil {
		return
	}
	switch t.Name {
	case "memory_view":
		path["description"] = "A file or directory such as chat/MEMORY.md or chat/. Empty lists mounts."
	case "memory_search":
		path["description"] = "A file or directory to search. Use chat/ for facts from other threads."
	case "memory_write", "memory_append":
		path["description"] = "A mounted file. Use chat/MEMORY.md for facts to remember across threads."
	default:
		return
	}
	if channel {
		path["description"] = path["description"].(string) + " Use agent/MEMORY.md for project facts shared across channels."
	}
}

// memoryScopes keeps reading independent of an agent's proposal switches.
func memoryScopes(built *BuildResult, ownerID string, admin bool) []memory.ScopeSpec {
	session := store.MemoryPolicies[store.MemoryScopeSession]

	notes := memory.ScopeSpec{
		Name: store.MemoryScopeSession, Writable: true,
		MaxBytes: session.MaxBytes, MaxKeys: session.MaxKeys,
		Describe: "this conversation's working notes, which survive compaction and a context reset.",
	}
	if built.im != nil {
		p := store.MemoryPolicies[store.MemoryScopeChat]
		chat := memory.ScopeSpec{Name: store.MemoryScopeChat, Writable: true, MaxIndexBytes: p.MaxIndexBytes, MaxBytes: p.MaxBytes, MaxKeys: p.MaxKeys,
			Describe: "local facts shared across threads in this Slack channel or DM."}
		notes.Describe = "working notes for this thread only."
		if built.im.place.DM {
			return []memory.ScopeSpec{chat, notes}
		}
		agent := chat
		agent.Name, agent.Approve = store.MemoryScopeAgent, true
		agent.Describe = "shared by all channels on this connection. Propose project facts for explicit review."
		return []memory.ScopeSpec{chat, agent, notes}
	}
	specs := []memory.ScopeSpec{notes}
	agentP := store.MemoryPolicies[store.MemoryScopeAgent]
	agent := memory.ScopeSpec{
		Name: store.MemoryScopeAgent, MaxIndexBytes: agentP.MaxIndexBytes, MaxBytes: agentP.MaxBytes, MaxKeys: agentP.MaxKeys,
		Describe: "what every future conversation with this agent should know; short, durable facts.",
	}
	editable := ownerID == built.Config.OwnerID || (built.Config.Scope == store.ScopeGlobal && admin)
	switch {
	case built.Config.Memory.AgentWrite && editable:
		agent.Writable, agent.Approve = true, true
	case built.Config.Memory.AgentWrite:
		agent.Describe += " Read-only here: the agent belongs to somebody else."
	default:
		agent.Describe += " Read-only here: the agent's settings do not let you write it."
	}
	specs = append(specs, agent)
	if ownerID != "" {
		userP := store.MemoryPolicies[store.MemoryScopeUser]
		specs = append(specs, memory.ScopeSpec{
			Name: store.MemoryScopeUser, Writable: built.Config.Memory.UserWrite, Approve: built.Config.Memory.UserWrite,
			MaxIndexBytes: userP.MaxIndexBytes,
			MaxBytes:      userP.MaxBytes, MaxKeys: userP.MaxKeys,
			Describe: "what any agent should know about the person you are working with, in every future conversation; short, durable facts.",
		})
	}
	return append(specs, memory.ScopeSpec{Name: store.MemoryScopeGlobal, Describe: "site-wide reference material."})
}
