package openai

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"iter"
	"maps"
	"mime"
	"net"
	"net/http"
	"slices"
	"strings"

	oai "github.com/openai/openai-go/v4"
	"github.com/openai/openai-go/v4/option"
	"github.com/openai/openai-go/v4/packages/ssestream"

	"github.com/zzir/agents-go/agents"
	"github.com/zzir/agents-go/internal/reasoning"
	"github.com/zzir/agents-go/models/modelkit"
)

// Respond calls Chat Completions without streaming.
func (m *ChatCompletionsModel) Respond(ctx context.Context, req agents.ModelRequest) (*agents.ModelResponse, error) {
	var replay chatReplay
	params, err := m.buildParams(req, &replay)
	if err != nil {
		return nil, err
	}
	var raw *http.Response
	opts := append(replay.options(req.Settings), option.WithResponseInto(&raw))
	res, err := m.client.New(ctx, params, opts...)
	if err != nil {
		return nil, fmt.Errorf("openai chat completions: %w", withErrorDetail(err))
	}
	if res != nil {
		// Some gateways report a failure in HTTP 200, even alongside choices.
		if detail := res.JSON.ExtraFields["error"].Raw(); detail != "" && detail != "null" {
			return nil, agents.NewModelBehaviorError("chat_completions: %s", detail)
		}
	}
	if res == nil || len(res.Choices) != 1 || res.Choices[0].Index != 0 {
		return nil, agents.NewModelBehaviorError("chat_completions: expected a single choice")
	}
	choice := res.Choices[0]
	msg := choice.Message
	turn := newChatTurn(replay.marker)
	turn.finish, turn.logprobs = choice.FinishReason, choice.Logprobs.Content
	// Use the same assembler for complete messages and incremental changes.
	delta := oai.ChatCompletionChunkChoiceDelta{Content: msg.Content, Refusal: msg.Refusal}
	delta.JSON.ExtraFields = msg.JSON.ExtraFields
	for i, call := range msg.ToolCalls {
		delta.ToolCalls = append(delta.ToolCalls, oai.ChatCompletionChunkChoiceDeltaToolCall{
			Index: int64(i), ID: call.ID, Type: call.Type,
			Function: oai.ChatCompletionChunkChoiceDeltaToolCallFunction{Name: call.Function.Name, Arguments: call.Function.Arguments},
		})
	}
	if err := turn.add(delta, nil); err != nil {
		return nil, err
	}
	output, err := turn.output()
	if err != nil {
		return nil, err
	}
	resp := &agents.ModelResponse{
		ResponseID: res.ID, Model: res.Model, Output: output, Usage: agents.NewUsage(), Status: "completed",
	}
	if res.JSON.Usage.Valid() {
		u := chatUsage(res.Usage)
		resp.Usage = &agents.Usage{
			Requests: 1, InputTokens: u.InputTokens, OutputTokens: u.OutputTokens, TotalTokens: u.TotalTokens,
			InputTokensDetails:  agents.InputTokensDetails{CachedTokens: u.CachedTokens, CacheWriteTokens: u.CacheWriteTokens},
			OutputTokensDetails: agents.OutputTokensDetails{ReasoningTokens: u.ReasoningTokens},
		}
	}
	if raw != nil {
		resp.RequestID = raw.Header.Get("X-Request-Id")
	}
	if turn.finish == "length" {
		resp.Status, resp.IncompleteReason = "incomplete", "max_output_tokens"
	}
	return resp, nil
}

func chatUsage(u oai.CompletionUsage) modelkit.ResponseUsage {
	cached := u.PromptTokensDetails.CachedTokens
	if !u.PromptTokensDetails.JSON.CachedTokens.Valid() {
		if hit := u.JSON.ExtraFields["prompt_cache_hit_tokens"]; hit.Raw() != "" && hit.Raw() != "null" {
			_ = json.Unmarshal([]byte(hit.Raw()), &cached)
		}
	}
	total := u.TotalTokens
	if total == 0 {
		total = u.PromptTokens + u.CompletionTokens
	}
	return modelkit.ResponseUsage{
		InputTokens: u.PromptTokens, OutputTokens: u.CompletionTokens, TotalTokens: total, CachedTokens: cached,
		CacheWriteTokens: u.PromptTokensDetails.CacheWriteTokens, ReasoningTokens: u.CompletionTokensDetails.ReasoningTokens,
	}
}

// StreamResponse yields Responses events and waits for the optional usage-only
// chunk after finish_reason. A stream without a finish reason is incomplete.
func (m *ChatCompletionsModel) StreamResponse(ctx context.Context, req agents.ModelRequest) iter.Seq2[*agents.ResponseStreamEvent, error] {
	return func(yield func(*agents.ResponseStreamEvent, error) bool) {
		var replay chatReplay
		params, err := m.buildParams(req, &replay)
		if err != nil {
			yield(nil, err)
			return
		}
		params.StreamOptions.IncludeUsage = oai.Bool(true)
		decoder, err := m.chatStreamDecoder(ctx, params, replay.options(req.Settings))
		if err != nil {
			yield(nil, fmt.Errorf("openai chat completions stream: %w", withErrorDetail(err)))
			return
		}
		stream := ssestream.NewStream[oai.ChatCompletionChunk](decoder, nil)
		defer stream.Close()
		emit := func(e agents.ResponseStreamEvent, err error) bool {
			if err == nil {
				err = ctx.Err()
			}
			if err != nil {
				yield(nil, err)
				return false
			}
			return yield(&e, nil)
		}
		turn := newChatTurn(replay.marker)
		final := modelkit.FinalResponse{OmitUsage: true}
		started := false
		for ctx.Err() == nil && stream.Next() {
			chunk := stream.Current()
			if event := decoder.Event(); event.Type == "error" || chunk.JSON.ExtraFields["type"].Raw() == `"error"` {
				yield(nil, &ssestream.StreamError{Message: "openai chat completions stream: " + strings.TrimSpace(string(event.Data)), Event: event})
				return
			}
			if chunk.Model != "" {
				final.Model = chunk.Model
			}
			if chunk.JSON.Usage.Valid() {
				final.Usage, final.OmitUsage = chatUsage(chunk.Usage), false
			}
			if len(chunk.Choices) > 1 || (len(chunk.Choices) == 1 && chunk.Choices[0].Index != 0) {
				yield(nil, agents.NewModelBehaviorError("chat_completions: expected a single choice"))
				return
			}
			if len(chunk.Choices) == 1 && chatAnnotation(chunk.Choices[0]) {
				continue
			}
			if chunk.ID != "" && (len(chunk.Choices) != 0 || chunk.JSON.Usage.Valid()) {
				if final.ID != "" && final.ID != chunk.ID {
					yield(nil, agents.NewModelBehaviorError("chat_completions: conflicting completion IDs %q and %q", final.ID, chunk.ID))
					return
				}
				final.ID = chunk.ID
			}
			if len(chunk.Choices) == 0 {
				continue
			}
			choice := chunk.Choices[0]
			if turn.finish != "" {
				yield(nil, agents.NewModelBehaviorError("chat_completions: extra choice after %q (finish_reason %q)", turn.finish, choice.FinishReason))
				return
			}
			if !started {
				started = true
				if !emit(modelkit.ResponseCreatedEvent(final.ID)) {
					return
				}
			}
			turn.finish = choice.FinishReason
			turn.logprobs = append(turn.logprobs, choice.Logprobs.Content...)
			if err := turn.add(choice.Delta, emit); err != nil {
				yield(nil, err)
				return
			}
			if turn.stopped {
				return
			}
		}
		// The optional usage tail can be cut short after a finish. Preserve SSE
		// failures, decoder errors and caller cancellation.
		if err := ctx.Err(); err != nil {
			yield(nil, err)
			return
		}
		if err := stream.Err(); err != nil && (turn.finish == "" || !chatTransportError(err)) {
			yield(nil, fmt.Errorf("openai chat completions stream: %w", withErrorDetail(err)))
			return
		}
		if turn.finish == "" {
			yield(nil, modelkit.TruncatedStreamError("openai chat completions stream"))
			return
		}
		final.Output, err = turn.output()
		if err != nil {
			yield(nil, err)
			return
		}
		for i, item := range final.Output {
			if !emit(modelkit.OutputItemDoneEvent(i, item)) {
				return
			}
		}
		if turn.finish == "length" {
			emit(modelkit.IncompleteEvent(final, "max_output_tokens"))
		} else {
			emit(modelkit.CompletedEvent(final))
		}
	}
}

// Keep the SDK's SSE decoder available to inspect named error events.
// NewStreaming exposes only the decoded Chat chunk.
func (m *ChatCompletionsModel) chatStreamDecoder(ctx context.Context, params oai.ChatCompletionNewParams, opts []option.RequestOption) (ssestream.Decoder, error) {
	var raw *http.Response
	opts = append(opts, option.WithJSONSet("stream", true), option.WithResponseBodyInto(&raw))
	if _, err := m.client.New(ctx, params, opts...); err != nil {
		return nil, err
	}
	media, _, _ := mime.ParseMediaType(raw.Header.Get("Content-Type"))
	if media != "application/json" && !strings.HasSuffix(media, "+json") {
		return ssestream.NewDecoder(raw), nil
	}
	// Some gateways answer a streaming request with a JSON error and HTTP 200.
	defer raw.Body.Close()
	var envelope struct {
		Error               json.RawMessage
		Type, Code, Message string
	}
	if err := json.NewDecoder(raw.Body).Decode(&envelope); err != nil {
		return nil, err
	}
	if len(envelope.Error) != 0 && string(envelope.Error) != "null" {
		return nil, agents.NewModelBehaviorError("%s", envelope.Error)
	}
	if envelope.Type == "error" {
		return nil, agents.NewModelBehaviorError("%s %s", envelope.Code, envelope.Message)
	}
	return nil, agents.NewModelBehaviorError("expected an event stream, received JSON")
}

func chatTransportError(err error) bool {
	_, network := errors.AsType[net.Error](err)
	return network || errors.Is(err, io.ErrUnexpectedEOF)
}

// Azure may send filter annotations before or after the assistant choice.
func chatAnnotation(c oai.ChatCompletionChunkChoice) bool {
	fields := c.JSON.ExtraFields
	if fields["content_filter_results"].Raw() == "" && fields["content_filter_offsets"].Raw() == "" {
		return false
	}
	d := c.Delta
	return c.FinishReason == "" && !c.JSON.Logprobs.Valid() && d.Role == "" && d.Content == "" &&
		d.Refusal == "" && len(d.ToolCalls) == 0 && len(d.JSON.ExtraFields) == 0 &&
		!d.JSON.FunctionCall.Valid() && !d.JSON.Audio.Valid()
}

// Chat item IDs are local. They must not become references on /responses.
const chatItemPrefix = reasoning.ChatItemPrefix

// A slot keeps its output index and ID while tool fragments interleave.
type chatPart struct {
	index                          int
	id, kind, wireID, callID, name string
	text                           strings.Builder
}

type chatTurn struct {
	logprobs                 []oai.ChatCompletionTokenLogprob
	id, finish, replayMarker string
	nextCall                 int64
	parts                    []*chatPart
	thought, message         *chatPart
	calls                    map[int64]*chatPart
	refusal                  strings.Builder
	stopped                  bool
}

type chatEmit func(agents.ResponseStreamEvent, error) bool

func (t *chatTurn) start(p *chatPart, emit chatEmit) *chatPart {
	p.index = len(t.parts)
	p.id = fmt.Sprintf("%s%s_%d", chatItemPrefix, t.id, p.index)
	t.parts = append(t.parts, p)
	if emit != nil && !emit(modelkit.OutputItemAddedEvent(p.index, p.kind, p.id, p.callID, p.name)) {
		t.stopped = true
	}
	return p
}

func (t *chatTurn) callDelta(p *chatPart, args string, emit chatEmit) {
	if p.id == "" {
		t.start(p, emit)
		args = p.text.String()
	}
	if !t.stopped && args != "" && emit != nil && !emit(modelkit.FunctionCallArgumentsDeltaEvent(p.id, p.index, args)) {
		t.stopped = true
	}
}

func (t *chatTurn) add(d oai.ChatCompletionChunkChoiceDelta, emit chatEmit) error {
	if f := d.JSON.ExtraFields["reasoning_content"]; f.Raw() != "" && f.Raw() != "null" {
		var text string
		if err := json.Unmarshal([]byte(f.Raw()), &text); err != nil {
			return agents.NewModelBehaviorError("chat_completions: expected a string for reasoning_content")
		}
		if text != "" {
			if t.thought == nil {
				t.thought = t.start(&chatPart{kind: "reasoning"}, emit)
			}
			p := t.thought
			p.text.WriteString(text)
			if t.stopped || (emit != nil && !emit(modelkit.ReasoningTextDeltaEvent(p.id, p.index, text))) {
				t.stopped = true
				return nil
			}
		}
	}
	if d.Refusal != "" {
		t.refusal.WriteString(d.Refusal)
		if len(t.parts) == 0 {
			t.message = t.start(&chatPart{kind: "message"}, emit)
		}
		return nil
	}
	if d.Content != "" {
		if t.message == nil {
			t.message = t.start(&chatPart{kind: "message"}, emit)
		}
		p := t.message
		p.text.WriteString(d.Content)
		if t.stopped || (emit != nil && !emit(modelkit.OutputTextDeltaEvent(p.id, p.index, d.Content))) {
			t.stopped = true
			return nil
		}
	}
	return t.addCalls(d.ToolCalls, emit)
}

func (t *chatTurn) addCalls(calls []oai.ChatCompletionChunkChoiceDeltaToolCall, emit chatEmit) error {
	for _, call := range calls {
		// Bedrock uses -1 for a single call, as in openai-go's accumulator.
		if call.Index == -1 {
			call.Index = 0
		}
		if call.Index < 0 || (call.Type != "" && call.Type != "function") {
			return agents.NewModelBehaviorError("chat_completions: invalid tool call at index %d (type %q)", call.Index, call.Type)
		}
		if t.calls == nil {
			t.calls = make(map[int64]*chatPart)
		}
		p := t.calls[call.Index]
		if p == nil {
			p = &chatPart{kind: "function_call"}
			t.calls[call.Index] = p
		}
		if call.ID != "" {
			if p.wireID == "" {
				p.wireID, p.callID = call.ID, t.localCallID(call.ID)
			} else if p.wireID != call.ID {
				return agents.NewModelBehaviorError("chat_completions: conflicting IDs for tool call %d", call.Index)
			}
		}
		if p.id != "" && call.Function.Name != "" {
			return agents.NewModelBehaviorError("chat_completions: name changed after announcing tool call %d", call.Index)
		}
		p.name += call.Function.Name
		p.text.WriteString(call.Function.Arguments)
		if p.id != "" {
			t.callDelta(p, call.Function.Arguments, emit)
			if t.stopped {
				return nil
			}
		}
	}
	// The name can arrive in fragments up to the first argument or finish.
	for !t.stopped {
		p := t.calls[t.nextCall]
		if p == nil || p.callID == "" || p.name == "" || (p.text.Len() == 0 && t.finish == "") {
			break
		}
		t.callDelta(p, "", emit)
		t.nextCall++
	}
	// At finish, drain sparse provider indexes without allocating by index.
	if !t.stopped && t.finish != "" && t.nextCall < int64(len(t.calls)) {
		for _, i := range slices.Sorted(maps.Keys(t.calls)) {
			if i >= t.nextCall && !t.stopped {
				t.callDelta(t.calls[i], "", emit)
			}
		}
	}
	return nil
}

// Only commit calls once the finish reason and any refusal are known.
func (t *chatTurn) output() ([]agents.OutputItem, error) {
	switch t.finish {
	case "stop", "length", "tool_calls":
	default:
		return nil, agents.NewModelBehaviorError("chat_completions: unexpected finish_reason %q", t.finish)
	}
	if t.refusal.Len() != 0 {
		msg, err := modelkit.RefusalItem(t.parts[0].id, t.refusal.String())
		return []agents.OutputItem{msg}, err
	}
	if t.finish == "tool_calls" && len(t.calls) == 0 {
		return nil, agents.NewModelBehaviorError("chat_completions: tool_calls finish without calls")
	}
	out := make([]agents.OutputItem, 0, len(t.parts))
	ids := make(map[string]bool)
	for _, p := range t.parts {
		var item agents.OutputItem
		var err error
		switch p.kind {
		case "reasoning":
			item, err = modelkit.ReasoningItem(p.id, p.text.String(), t.replayMarker)
		case "message":
			item, err = t.messageItem(p)
		case "function_call":
			if p.callID == "" || p.name == "" || ids[p.wireID] {
				return nil, agents.NewModelBehaviorError("chat_completions: incomplete or duplicate tool call at output %d", p.index)
			}
			ids[p.wireID] = true
			item, err = modelkit.FunctionCallItem(p.id, p.callID, p.name, p.text.String())
		}
		if err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, nil
}

// Chat and Responses use the same token logprob fields. Keep them only on
// the completed output. OutputToInput removes them before history replay.
func (t *chatTurn) messageItem(p *chatPart) (agents.OutputItem, error) {
	if len(t.logprobs) == 0 {
		return modelkit.MessageItem(p.id, p.text.String())
	}
	raw, err := json.Marshal(map[string]any{
		"id": p.id, "type": "message", "role": "assistant", "status": "completed",
		"content": []any{map[string]any{"type": "output_text", "text": p.text.String(), "annotations": []any{}, "logprobs": t.logprobs}},
	})
	if err != nil {
		return agents.OutputItem{}, err
	}
	return modelkit.OutputItemFromJSON(raw)
}
