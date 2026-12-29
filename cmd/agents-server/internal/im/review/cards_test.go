package review

import (
	"fmt"
	"strings"
	"testing"

	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
)

func TestIMApprovalSummary(t *testing.T) {
	for _, tool := range []string{"exec_command", "apply_patch", "private-tool", "memory_move", "memory_edit", "memory_write", "memory_delete"} {
		call := store.PendingToolCall{ToolCallID: "private-id", ToolName: tool, Arguments: "private-arguments", MemoryPreview: &store.MemoryPreview{Path: "agent/private-name", Before: "private-before", After: "private-after", Version: "a0e1"}}
		text, buttons := approvalSummary(call)
		if strings.Contains(text, "private") || buttons == strings.HasPrefix(tool, "memory_") {
			t.Fatalf("%q %q buttons=%v", tool, text, buttons)
		}
	}
}

func TestIMReviewerSensitiveTools(t *testing.T) {
	r := &store.IMRun{Source: "slack", Destination: "thread", Initiator: "U1", ChannelID: "D1", ThreadTS: "1.001"}
	a := &store.IMAccount{DMApprover: "U2", UnifiedApprovals: true, Access: "members"}
	for _, tool := range []string{"memory_view", "memory_search", "read_file", "list_files"} {
		text, buttons := reviewerNotice(r, a, store.PendingToolCall{ToolName: tool, Arguments: "private-args"}, 1, 1)
		if !buttons || strings.Contains(text, "private-") {
			t.Errorf("unexpected %s notice: %q", tool, text)
		}
	}
	for _, tool := range []string{"memory_write", "memory_edit", "memory_delete", "exec_command", "apply_patch", "unknown-private"} {
		text, buttons := reviewerNotice(r, a, store.PendingToolCall{ToolName: tool, Arguments: "private-args", MemoryPreview: &store.MemoryPreview{Path: "session/private-file", Before: "private-note"}}, 1, 1)
		if buttons || strings.Contains(text, "private-") {
			t.Errorf("unsafe %s approval: %q", tool, text)
		}
	}
}

func TestIMPausedChannelMemoryDMLimits(t *testing.T) {
	r := store.IMRun{Source: "slack", Destination: "thread", Initiator: "U1", ChannelID: "C1", ThreadTS: "1.001"}
	a := store.IMAccount{DMApprover: "U2", UnifiedApprovals: true, Access: "listed", Members: store.StringList{"U1", "U2"}}
	call := store.PendingToolCall{ToolName: "memory_write", Arguments: `{"path":"session/private-file","text":"private-addition"}`,
		MemoryPreview: &store.MemoryPreview{Path: "session/private-file", Version: "new", After: "private-addition"}}
	text, buttons := reviewerNotice(&r, &a, call, 2, 3)
	if !buttons || !strings.Contains(text, "(2/3)") || !strings.Contains(text, "this thread") || strings.Contains(text, "private-") {
		t.Fatal("wrong session memory notice", text)
	}
	for _, name := range []string{"other DM", "own DM", "scheduled", "unlisted", "no grant", "overwrite", "missing version", "invalid", "mismatch", "long"} {
		t.Run(name, func(t *testing.T) {
			run, account, c, preview := r, a, call, *call.MemoryPreview
			c.MemoryPreview = &preview
			switch name {
			case "other DM":
				run.ChannelID = "D1"
			case "own DM":
				run.ChannelID, run.Initiator = "D2", "U2"
			case "scheduled":
				run.Source, run.Destination, run.ScheduleRunID, run.Proactive = "schedule", "root", "schedule", true
			case "unlisted":
				account.Members = store.StringList{"U1"}
			case "no grant":
				account.UnifiedApprovals = false
			case "overwrite":
				preview.Version = "existing-empty-file"
			case "missing version":
				preview.Version = ""
			case "invalid":
				preview.Error = "private-error"
			case "mismatch":
				preview.After = "private-other"
			case "long":
				preview.After = strings.Repeat("界", 1801)
				c.Arguments = fmt.Sprintf(`{"path":"session/private-file","text":%q}`, preview.After)
			}
			text, buttons := reviewerNotice(&run, &account, c, 1, 1)
			if buttons || strings.Contains(text, "private-") || !strings.Contains(text, "workbench owner") {
				t.Fatal("expected a workbench-only notice", text)
			}
			if name == "unlisted" && !strings.Contains(text, "permission to ask") ||
				name == "overwrite" && !strings.Contains(text, "shown in full") {
				t.Fatal("missing reason for workbench review", text)
			}
		})
	}
}

func TestTerminalEditsNeedNoLiveSession(t *testing.T) {
	for _, u := range []store.IMCardUpdate{
		{Status: "expired"}, {Status: "replaced"}, {Status: "rejected", Memory: true},
		{Status: store.RequestExpired}, {Status: store.RequestSaved}, {Status: store.RequestStopped},
	} {
		text, token := Edit(t.Context(), nil, nil, nil, u)
		if text == "" || token != "" {
			t.Errorf("status %q returned %q, token %q", u.Status, text, token)
		}
	}
}
