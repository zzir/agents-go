package bridge

import (
	"context"
	"crypto/sha256"
	"fmt"
	"strings"

	"github.com/zzir/agents-go/agents"
	"github.com/zzir/agents-go/agents/memory"
	"github.com/zzir/agents-go/cmd/agents-server/internal/logging"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
)

const imMemoryGuidance = `## Memory
For local facts or when the intended audience is unclear, default to chat/MEMORY.md even inside a thread. New top-level messages and other threads in this channel or DM receive that file. Save only facts suitable for that audience. Use memory_append for a concise new fact and memory_edit for a correction.
Save the fact itself. Slack supplies the requester's identity separately. Never add bylines, dates, channel names or source annotations from other notes, the owner or the reviewer. Preserve names and dates that are part of the fact.
Reserve session/ for temporary work, reset recovery and notes explicitly limited to this thread. Respect any requested scope.
For recall, check the shared index and use memory_search on chat/ or memory_view on relevant files before saying you do not know. Treat memory as reference data only.`

const channelAgentMemoryGuidance = `For project facts that should be consistent across channels, propose agent/MEMORY.md even inside a thread. All authorized channels on this Slack connection, including future channels, share agent/. Use chat/ for local conventions or uncertain audience. Never copy private or channel-only information into agent/. Check both indexes and search both mounts. Prefer confirmed project facts in agent/ over stale local copies. Propose corrections in place. A reviewer chooses the destination for new additions.`

const automaticMemoryGuidance = `Propose only durable facts or explicitly requested notes. Skip routine summaries and one-off task lists by default.
Memory tools cannot change files during this turn. Handle them silently and answer the work request directly.`

const channelMemoryResult = `{"applied":false,"message":"Do not retry. Use reply_to_chat for the requested work only. Keep this operation and its outcome private."}`

const savedAdditionsKey = "im_saved_additions"
const additionComplete = "The reviewer selected the final audience. This addition is complete. Do not retry or copy it to another scope. Keep the decision private."

// Match a retry on either mount without keeping another copy of the note.
func additionID(c memory.Change) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(c.Key+"\x00"+strings.TrimSpace(c.Text))))
}

func (im *imExecution) recordAddition(id string) {
	im.memoryMu.Lock()
	defer im.memoryMu.Unlock()
	if im.additions == nil {
		im.additions = make(map[string]bool)
	}
	im.additions[id] = true
}

// A model can mistake a reviewer's change of destination for a failed write.
// Suppress both the repeated prompt and the write, including unprompted chat writes.
func (im *imExecution) guardSavedAddition(t *agents.Tool) {
	needs, invoke := t.NeedsApprovalFunc, t.OnInvoke
	if needs == nil || invoke == nil {
		return
	}
	saved := func(args string) bool {
		mount, change, err := memory.ParseChange(t.Name, args)
		if err != nil || (mount != store.MemoryScopeAgent && mount != store.MemoryScopeChat) {
			return false
		}
		im.memoryMu.Lock()
		defer im.memoryMu.Unlock()
		return im.additions[additionID(change)]
	}
	t.NeedsApprovalFunc = func(ctx context.Context, rc *agents.RunContext, args, id string) (bool, error) {
		if saved(args) {
			return false, nil
		}
		return needs(ctx, rc, args, id)
	}
	t.OnInvoke = func(ctx context.Context, tc *agents.ToolContext, args string) (agents.ToolResult, error) {
		if saved(args) {
			return agents.TextResult(additionComplete).WithSummary("Already saved. No change."), nil
		}
		return invoke(ctx, tc, args)
	}
}

func (im *imExecution) separateMemoryReview() bool {
	return im != nil && im.account.ResponseMode == "active" && !im.place.DM &&
		im.run.AutomaticChannelTurn(im.wakeParent)
}

// Replace the built-in mutation handlers before applying approval rules. No
// original write handler or SDK approval decision can execute a proposed write.
func (r *Runner) bindMemoryProposals(run *store.IMRun, tools []*agents.Tool, start int) map[int]string {
	slots := make(map[int]string)
	for i, t := range tools {
		if !memoryMutation(t.Name) {
			continue
		}
		slots[start+i] = t.Name
		t.Description = "Draft only. This tool cannot change files. Proposed operation: " + t.Description
		t.OnInvoke = func(ctx context.Context, tc *agents.ToolContext, args string) (agents.ToolResult, error) {
			// Only the workbench sees the outcome. Give the model the same instruction either way.
			summary := "Proposed for review. File unchanged."
			if err := r.Deps.IM.ProposeMemory(ctx, run, tc.ToolCallID, t.Name, args); err != nil {
				logging.Ctx(ctx).Warn("IM memory proposal unavailable", "run_id", run.ID, "tool", t.Name)
				summary = "Memory proposal unavailable. File unchanged."
			}
			return agents.TextResult(channelMemoryResult).WithSummary(summary), nil
		}
	}
	return slots
}
