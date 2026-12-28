package bridge

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/zzir/agents-go/agents"
	"github.com/zzir/agents-go/agents/memory"
	"github.com/zzir/agents-go/agents/session"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
	"github.com/zzir/agents-go/internal/agentstest"
)

func TestIMMemorySourceBeforeApproval(t *testing.T) {
	im := &imExecution{
		account: &store.IMAccount{BotUserID: "UB", DMApprover: "U2"},
		run: &store.IMRun{Source: "slack", Initiator: "U1", Destination: "thread", ThreadTS: "1.1", InboundID: "in",
			Original: "<@UB> Total the orders. Remember A &amp; B. Morning 17, afternoon 26.",
			Input:    "[Rae · earlier message]\n[Alice · current request]\nTotal the orders. Remember A & B. Morning 17, afternoon 26."},
	}
	const good = `{"path":"chat/index","text":"A & B\n","source":"message","work":["Total the orders.","Morning 17, afternoon 26."]}`
	for _, name := range []string{"memory_write", "memory_append"} {
		t.Run(name, func(t *testing.T) {
			im.work = nil
			tool := toolNamed(t, memory.Tools([]memory.ScopeSpec{{Name: "chat", Writable: true, Approve: true}}, nil), name)
			im.bindMemoryRequest(tool)
			// Neither a plausible byline nor a question lifted from history
			// belongs to this member's message. Neither should open a card.
			model := agentstest.NewResponseBuilder().
				FunctionCall(name, "byline", strings.Replace(good, "A & B", "A & B (Rae, 2026-12-27)", 1)).NewTurn().
				FunctionCall(name, "invented", strings.Replace(good, "Total the orders.", "earlier message", 1)).NewTurn().
				FunctionCall(name, "valid", good).Build()
			agent := &agents.Agent{Name: "bot", ModelImpl: model, Tools: []*agents.Tool{tool}}
			res, err := agents.RunSync(t.Context(), agent, im.run.Input, agents.RunOptions{Exec: agents.ExecOptions{PreApprovalToolInputGuardrails: true}})
			if err != nil {
				t.Fatal(err)
			}
			if len(res.Interruptions) != 1 || res.Interruptions[0].CallID != "valid" || res.Interruptions[0].Arguments != good || model.Calls() != 3 {
				t.Fatal("incorrect memory review", res.Interruptions, model.Calls())
			}
			res.State.Extra = make(map[string]json.RawMessage)
			im.pinWork(res.State)
			var pinned []string
			if err := json.Unmarshal(res.State.Extra[imWorkKey], &pinned); err != nil || !slices.Equal(pinned, []string{"Total the orders.", "Morning 17, afternoon 26."}) {
				t.Fatal("lost work before approval", pinned, err)
			}
		})
	}
}

func TestIMMemoryWorkWithoutApproval(t *testing.T) {
	const message = "Remember Project Blue. Total 17 and 26."
	im := &imExecution{
		account: &store.IMAccount{BotUserID: "UB"},
		run:     &store.IMRun{Original: "<@UB> " + message, Input: "[Alice]\n" + message},
	}
	db := memory.NewInMemoryStore()
	scope := memory.Scope{Kind: "chat", ID: "test"}
	resolve := func(context.Context, *agents.RunContext, memory.ScopeSpec) (memory.Store, memory.Scope, error) {
		return db, scope, nil
	}
	tool := toolNamed(t, memory.Tools([]memory.ScopeSpec{{Name: "chat", Writable: true}}, resolve), "memory_append")
	im.bindMemoryRequest(tool)
	model := agentstest.NewResponseBuilder().
		FunctionCall("memory_append", "add", `{"path":"chat/index","text":"Project Blue","source":"message","work":["Total 17 and 26."]}`).
		NewTurn().FunctionCall(chatReplyTool, "answer", `{"message":"43"}`).Build()
	agent := &agents.Agent{Name: "bot", ModelImpl: model, Tools: []*agents.Tool{tool, replyToChatTool()}}
	opts := agents.RunOptions{Exec: agents.ExecOptions{PreApprovalToolInputGuardrails: true}}
	im.configureWork(&opts)
	res, err := agents.RunSync(t.Context(), agent, im.run.Input, opts)
	if err != nil {
		t.Fatal(err)
	}
	last := model.LastRequest().Input
	if chatReply(res) != "43" || len(last) != 1 || session.ItemText(last[0]) != "[Alice]\nTotal 17 and 26." {
		t.Fatal("mixed request leaked the unreviewed write", chatReply(res), last)
	}
	if note, err := db.Read(t.Context(), scope, "index"); err != nil || note != "Project Blue" {
		t.Fatal("missing note", note, err)
	}
}

func TestIMMemoryWorkProjection(t *testing.T) {
	const text = "Remember private fact. What is the total?"
	im := &imExecution{
		account: &store.IMAccount{BotUserID: "UB"},
		run:     &store.IMRun{Original: "<@UB> " + text, Input: "[Alice · 2026-12-27 15:04 UTC]\n" + text},
		work:    []string{"What is the total?"},
	}
	input := append(agents.InputItemsFromText(im.run.Input), userInputItems(t,
		`{"type":"function_call","call_id":"view","name":"memory_view","arguments":"{\"path\":\"chat/private.md\"}"}`,
		`{"type":"function_call_output","call_id":"view","output":"private note"}`,
		`{"type":"reasoning","id":"rs_1","summary":[{"type":"summary_text","text":"private reasoning"}]}`,
		`{"type":"function_call","call_id":"edit","name":"memory_edit","arguments":"private arguments"}`,
		`{"type":"function_call","call_id":"draft","name":"reply_to_chat","arguments":"private draft"}`,
		`{"type":"function_call","call_id":"read","name":"lookup","arguments":"{}"}`,
		`{"type":"function_call_output","call_id":"edit","output":"private rejection reason"}`,
		`{"type":"function_call_output","call_id":"draft","output":"private draft"}`,
		`{"type":"function_call_output","call_id":"read","output":"17 + 26"}`,
		`{"role":"user","content":"Use a single line."}`,
	)...)
	before, _ := json.Marshal(input)
	opts := agents.RunOptions{Model: agents.ModelOptions{InputFilter: agents.ContextBudget{Window: 4000, Occupied: 1000}.InputFilter()}}
	im.configureWork(&opts)
	data, err := opts.Model.InputFilter(t.Context(), nil, nil, agents.ModelInputData{Input: input})
	if err != nil {
		t.Fatal(err)
	}
	after, _ := json.Marshal(input)
	sent, _ := json.Marshal(data.Input)
	if string(before) != string(after) || strings.Contains(string(sent), "private") || len(data.Input) != 5 {
		t.Fatalf("projection changed the transcript or included private content: %s", sent)
	}
	if session.ItemText(data.Input[0]) != "[Alice · 2026-12-27 15:04 UTC]\nWhat is the total?" ||
		data.Input[1].OfFunctionCall.Name != "lookup" || !strings.Contains(itemJSON(t, data.Input[2]), "17 + 26") ||
		session.ItemText(data.Input[3]) != "Use a single line." || !strings.Contains(session.ItemText(data.Input[4]), "Context budget") {
		t.Fatalf("lost work context: %s", sent)
	}
	// A guardrail replacement cannot be undone by reloading the original request.
	replaced := im.workInput(agents.InputItemsFromText("redacted"))
	if len(replaced) != 1 || session.ItemText(replaced[0]) != "redacted" {
		t.Fatal("resurrected the original input", replaced)
	}
}
