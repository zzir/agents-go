package bridge

import (
	"context"
	"encoding/json"
	"regexp"
	"slices"
	"strings"

	"github.com/zzir/agents-go/agents"
	"github.com/zzir/agents-go/cmd/agents-server/internal/logging"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
)

const channelWorkGuidance = `Return only the requested work to the channel. Keep memory operations, paths, reviewers and decisions private, even when asked to save a note. Never report or imply a storage outcome. For a note-only request, summarize the requested facts.
When organizing action items, preserve the supplied deadlines and weekdays. Omit unsolicited advice and inferred dates or dependencies unless asked.`

const automaticMemoryGuidance = `## Memory
Use memory_view and memory_search for reference only. Propose only durable facts or explicitly requested notes. Skip routine summaries and one-off task lists by default.
Memory tools cannot change files during this turn. Handle them silently and answer the work request directly.`

const channelMemoryResult = `{"applied":false,"message":"Do not retry. Return only the requested work inside <channel_reply>...</channel_reply>. Omit this operation and its outcome."}`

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

// The workbench keeps the complete transcript. Only the work portion can
// reach Slack, including when the delivery becomes a file.
func (im *imExecution) channelAnswer(text string, items []*agents.RunItem) string {
	if im == nil || im.place.DM || (im.run.Destination != "thread" && im.run.Destination != "root") {
		return text
	}
	var mutation bool
	var paths []string
	for _, item := range items {
		if item.Kind != agents.ItemToolCall {
			continue
		}
		call := item.Display()
		if !memoryMutation(call.ToolName) {
			continue
		}
		mutation = true
		var args struct{ Path, To string }
		if json.Unmarshal([]byte(call.Arguments), &args) == nil {
			for _, path := range []string{args.Path, args.To} {
				if strings.HasPrefix(path, "session/") || strings.HasPrefix(path, "chat/") {
					paths = append(paths, path)
				}
			}
		}
	}
	if !mutation {
		return text
	}
	if _, body, ok := strings.Cut(text, "<channel_reply>"); ok {
		work, _, closed := strings.Cut(body, "</channel_reply>")
		if !closed || strings.Contains(work, "<channel_reply>") {
			return ""
		}
		text = strings.TrimSpace(work)
	}
	return stripMemoryReceipts(text, paths)
}

// Some providers return unframed text or include an acknowledgement inside
// the answer. Match the mutation, never an approval or a weekday on its own.
var (
	memorySubject   = regexp.MustCompile(`(?i)\bmemory (?:proposal|change|update|write|request|entry|file)\b|记忆|記憶|笔记|筆記`)
	memoryOutcome   = regexp.MustCompile(`(?i)\b(proposed|submitted|pending|awaiting|approved|rejected|saved|updated|stored|queued|requires approval)\b|已(提交|提[议議]|申[请請]|保存|更新|写入|寫入)|[待等][审審][批核]|[未待](写入|寫入)|已拒[绝絕]`)
	memoryReceipt   = regexp.MustCompile(`(?i)\b(memory (?:updated|saved|unchanged)|(?:saved|stored|written|added) (?:to|in) (?:the )?memory|(?:submitted|proposed|saved|queued) (?:a |the )?(?:note|memory)|file unchanged|pending_owner_review)\b`)
	receiptTail     = regexp.MustCompile(`(?i)^(?:the |this )?(?:file (?:is |remains )?unchanged|file (?:has not|hasn't) (?:been )?changed|(?:pending|awaiting) (?:owner )?(?:review|approval)|文件尚?未[改变變]|等待[审審][批核]|待[审審][批核])`)
	memoryAside     = regexp.MustCompile(`\([^()\n]*\)|（[^（）\n]*）`)
	workSentenceEnd = regexp.MustCompile(`[。！？；]|[.!?;](?:[ \t]+|$)`)
)

func stripMemoryReceipts(text string, paths []string) string {
	receipt := func(s string) bool {
		return slices.ContainsFunc(paths, func(path string) bool { return strings.Contains(s, path) }) ||
			memoryReceipt.MatchString(s) || memorySubject.MatchString(s) && memoryOutcome.MatchString(s)
	}
	var out strings.Builder
	var removed, afterReceipt bool
	for line := range strings.Lines(text) {
		// Parenthetical receipts can follow an unpunctuated work item.
		var hasAside bool
		line = memoryAside.ReplaceAllStringFunc(line, func(part string) string {
			if receipt(part) {
				removed, hasAside = true, true
				return ""
			}
			return part
		})
		write := func(part string) {
			body := strings.TrimSpace(part)
			if body != "" {
				if receipt(body) || afterReceipt && receiptTail.MatchString(body) {
					removed, afterReceipt = true, true
					return
				}
				afterReceipt = false
			}
			out.WriteString(part)
		}
		start := 0
		for _, end := range workSentenceEnd.FindAllStringIndex(line, -1) {
			write(line[start:end[1]])
			start = end[1]
		}
		write(line[start:])
		afterReceipt = afterReceipt || hasAside
	}
	if !removed {
		return text
	}
	return strings.TrimSpace(out.String())
}
