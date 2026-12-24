package openai

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/openai/openai-go/v4/packages/ssestream"

	"github.com/zzir/agents-go/agents"
)

func chatChunkModel(t *testing.T, chunks ...string) agents.Model {
	t.Helper()
	return chatTestModel(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		for _, chunk := range chunks {
			_, _ = fmt.Fprintf(w, "data: %s\n\n", chunk)
		}
		_, _ = io.WriteString(w, "data: [DONE]\n\n")
	})
}

func TestChatItemIDsAreLocalToOneResponse(t *testing.T) {
	req := agents.ModelRequest{Input: agents.InputItemsFromText("hello")}
	seen := map[string]bool{}
	for _, id := range []string{"", "reused"} {
		m := chatTestModel(t, func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = fmt.Fprintf(w, `{"id":%q,"choices":[{"message":{"role":"assistant","content":"done"},"finish_reason":"stop"}]}`, id)
		})
		stream := chatChunkModel(t, fmt.Sprintf(`{"id":%q,"choices":[{"delta":{"content":"done"},"finish_reason":"stop"}]}`, id))
		for _, model := range []agents.Model{m, agents.NewStreamOnlyModel(stream)} {
			for range 2 {
				res, err := model.Respond(t.Context(), req)
				if err != nil {
					t.Fatal(err)
				}
				if res.ResponseID != id || len(res.Output) != 1 {
					t.Fatalf("wrong response: %+v", res)
				}
				itemID := res.Output[0].ID
				if seen[itemID] || !strings.HasPrefix(itemID, chatItemPrefix) || !strings.HasSuffix(itemID, "_0") {
					t.Fatalf("invalid or repeated item ID %q", itemID)
				}
				seen[itemID] = true
			}
		}
	}
}

func TestChatStreamAnnotations(t *testing.T) {
	m := chatChunkModel(t,
		`{"id":"","prompt_annotations":[],"choices":[],"usage":null}`,
		`{"id":"real","choices":[{"index":0,"delta":{"content":"done"},"finish_reason":"stop"}]}`,
		`{"id":"","choices":[{"index":0,"finish_reason":null,"content_filter_results":{"hate":{"filtered":false}},"content_filter_offsets":{"check_offset":4}}]}`,
		`{"id":"real","choices":[],"usage":{"prompt_tokens":12,"completion_tokens":4}}`,
	)
	var created, completed string
	for e, err := range m.StreamResponse(t.Context(), agents.ModelRequest{Input: agents.InputItemsFromText("hello")}) {
		if err != nil {
			t.Fatal(err)
		}
		switch e.Type {
		case agents.EventResponseCreated:
			created = e.AsResponseCreated().Response.ID
		case agents.EventResponseCompleted:
			r := e.AsResponseCompleted().Response
			completed = r.ID
			if r.Usage.TotalTokens != 16 || len(r.Output) != 1 {
				t.Fatalf("incorrect final response: %s", r.RawJSON())
			}
		}
	}
	if created != "real" || completed != created {
		t.Fatalf("created ID = %q, completed ID = %q", created, completed)
	}
}

func TestChatStreamDoesNotIgnoreLateFailures(t *testing.T) {
	for _, tc := range []struct{ name, tail string }{
		{"filtered", `{"choices":[{"index":0,"finish_reason":"content_filter","content_filter_results":{}}]}`},
		{"more text", `{"choices":[{"index":0,"delta":{"content":"more"},"content_filter_offsets":{}}]}`},
		{"more calls", `{"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"x"}]},"content_filter_results":{}}]}`},
		{"stream error", `{"error":{"message":"aborted"}}`},
		{"typed error", `{"type":"error","message":"aborted"}`},
		{"mixed usage", `{"id":"other","choices":[],"usage":{"prompt_tokens":20}}`},
		{"bad JSON", `{"choices":`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := chatChunkModel(t, `{"id":"r","choices":[{"delta":{"content":"ok"},"finish_reason":"stop"}]}`, tc.tail)
			var got error
			for ev, err := range m.StreamResponse(t.Context(), agents.ModelRequest{Input: agents.InputItemsFromText("ask")}) {
				if err != nil {
					got = err
					break
				}
				if ev.Type == agents.EventResponseOutputItemDone || ev.Type == agents.EventResponseCompleted {
					t.Fatalf("premature %s", ev.Type)
				}
			}
			if got == nil {
				t.Fatal("accepted malformed stream")
			}
			if _, ok := errors.AsType[*ssestream.StreamError](got); tc.name == "stream error" && !ok {
				t.Fatalf("lost SSE failure: %v", got)
			}
		})
	}
}

func TestChatStreamProviderOverflow(t *testing.T) {
	const detail = `{"code":"context_length_exceeded","message":"prompt too big"}`
	for _, tc := range []struct{ name, contentType, body string }{
		{"HTTP 200 JSON", "application/json; charset=utf-8", `{"error":` + detail + `}`},
		{"SSE envelope", "text/event-stream", "data: {\"error\":" + detail + "}\n\n"},
		{"SSE event", "text/event-stream", "event: error\ndata: " + detail + "\n\n"},
		{"SSE type", "text/event-stream", `data: {"type":"error","code":"context_length_exceeded","message":"prompt too big"}` + "\n\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := chatTestModel(t, func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", tc.contentType)
				_, _ = io.WriteString(w, tc.body)
			})
			_, err := agents.NewStreamOnlyModel(m).Respond(t.Context(), agents.ModelRequest{Input: agents.InputItemsFromText("hello")})
			if !agents.DetectContextOverflow(err) || !strings.Contains(err.Error(), "prompt too big") || RetryableError(err) {
				t.Errorf("lost overflow details or classified as truncation: %v", err)
			}
		})
	}
}

func TestChatStreamDoesNotExecuteUncommittedCalls(t *testing.T) {
	const call = `data: {"id":"r","choices":[{"delta":{"tool_calls":[{"index":0,"id":"c","type":"function","function":{"name":"lookup","arguments":"{}"}}]},"finish_reason":"tool_calls"}]}` + "\n\n"
	for _, tc := range []struct{ name, tail string }{
		{"canceled with buffered DONE", ""},
		{"late provider error", "event: error\ndata: " + `{"type":"error","message":"backend failed"}` + "\n\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := chatTestModel(t, func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = io.WriteString(w, call+tc.tail+"data: [DONE]\n\n")
			})
			var calls atomic.Int32
			tool := agents.NewTool("lookup", "lookup", func(context.Context, *agents.ToolContext, struct{}) (string, error) {
				calls.Add(1)
				return "ok", nil
			})
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			a := &agents.Agent{Name: "test", ModelImpl: m, Tools: []*agents.Tool{tool}}
			stream, _ := agents.Run(ctx, a, "ask", agents.RunOptions{Exec: agents.ExecOptions{MaxTurns: 1}})
			var failure error
			for event, err := range stream {
				if err != nil {
					failure = err
					break
				}
				if raw, ok := event.(*agents.RawResponsesStreamEvent); ok {
					switch raw.Data.Type {
					case agents.EventResponseFunctionCallArgumentsDelta:
						if tc.tail == "" {
							cancel()
						}
					case agents.EventResponseOutputItemDone, agents.EventResponseCompleted:
						t.Errorf("committed %s before validation", raw.Data.Type)
					}
				}
			}
			if tc.tail == "" && !errors.Is(failure, context.Canceled) {
				t.Errorf("expected cancellation, got %v", failure)
			}
			if tc.tail != "" && (failure == nil || !strings.Contains(failure.Error(), "backend failed")) {
				t.Errorf("expected provider error, got %v", failure)
			}
			if calls.Load() != 0 {
				t.Errorf("executed %d uncommitted calls", calls.Load())
			}
		})
	}
}

func TestChatStreamRejectsMixedCompletionIDs(t *testing.T) {
	m := chatChunkModel(t,
		`{"id":"r1","choices":[{"delta":{"tool_calls":[{"index":0,"id":"c","function":{"name":"lookup","arguments":"{"}}]}}]}`,
		`{"id":"r2","choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"}"}}]},"finish_reason":"tool_calls"}]}`,
	)
	res, err := agents.NewStreamOnlyModel(m).Respond(t.Context(), agents.ModelRequest{Input: agents.InputItemsFromText("ask")})
	if _, ok := errors.AsType[*agents.ModelBehaviorError](err); !ok {
		t.Errorf("expected an error for mixed completion IDs, got res=%+v err=%v", res, err)
	}
}

func TestChatStreamReadFailure(t *testing.T) {
	for _, finish := range []string{"stop", "length", "", "content_filter"} {
		t.Run(finish, func(t *testing.T) {
			m := chatTestModel(t, func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "text/event-stream")
				w.Header().Set("Content-Length", "5000")
				_, _ = fmt.Fprintf(w, `data: {"id":"ok","choices":[{"delta":{"content":"done"},"finish_reason":%q}]}

data: {"id":"ok","choices":[],"usage":{"prompt_tokens":12,"completion_tokens":4}}

`, finish)
			})
			res, err := agents.NewStreamOnlyModel(m).Respond(t.Context(), agents.ModelRequest{Input: agents.InputItemsFromText("hello")})
			switch finish {
			case "":
				if !errors.Is(err, io.ErrUnexpectedEOF) {
					t.Fatalf("expected transport failure, got %v", err)
				}
			case "content_filter":
				if err == nil || !strings.Contains(err.Error(), finish) {
					t.Fatalf("lost filter failure: %v", err)
				}
			default:
				if err != nil {
					t.Fatal(err)
				}
				if res.Usage.TotalTokens != 16 || len(res.Output) != 1 || (finish == "length") != (res.Status == "incomplete") {
					t.Fatalf("lost usage, output or status: %+v", res)
				}
			}
		})
	}
}

func TestChatStreamUsagePresence(t *testing.T) {
	for _, tc := range []struct {
		usage    string
		requests int64
	}{
		{"", 0},
		{`,"usage":null`, 0},
		{`,"usage":{"prompt_tokens":0,"completion_tokens":0}`, 1},
	} {
		m := chatChunkModel(t, `{"choices":[{"delta":{"content":"done"},"finish_reason":"stop"}]`+tc.usage+"}")
		res, err := agents.NewStreamOnlyModel(m).Respond(t.Context(), agents.ModelRequest{Input: agents.InputItemsFromText("hello")})
		if err != nil {
			t.Fatal(err)
		}
		if res.Usage.Requests != tc.requests {
			t.Errorf("usage %q: requests = %d, want %d", tc.usage, res.Usage.Requests, tc.requests)
		}
	}
}

func TestChatErrorInSuccessfulHTTPResponse(t *testing.T) {
	for _, choices := range []string{"", `,"choices":[{"message":{"role":"assistant","content":"done"},"finish_reason":"stop"}]`} {
		m := chatTestModel(t, func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"error":{"code":"context_length_exceeded","message":"prompt too big"}`+choices+"}")
		})
		_, err := m.Respond(t.Context(), agents.ModelRequest{Input: agents.InputItemsFromText("hello")})
		if !agents.DetectContextOverflow(err) || !strings.Contains(err.Error(), "prompt too big") {
			t.Errorf("lost HTTP 200 overflow: %v", err)
		}
	}
}

func TestChatStreamToolCallOrder(t *testing.T) {
	delta := func(index int, id, name, args string) string {
		return fmt.Sprintf(`{"choices":[{"delta":{"tool_calls":[{"index":%d,"id":%q,"function":{"name":%q,"arguments":%q}}]}}]}`, index, id, name, args)
	}
	for _, tc := range []struct {
		name          string
		first, second int
	}{
		{"interleaved", 0, 1},
		{"sparse", 5, 1000000},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := chatChunkModel(t,
				`{"choices":[{"delta":{"content":"checking"}}]}`,
				delta(tc.second, "", "lookup", "{"),
				delta(tc.second, "b", "", `"x":1`),
				delta(tc.first, "a", "look", ""),
				delta(tc.first, "", "up", "{"),
				delta(tc.first, "", "", "}"),
				delta(tc.second, "b", "", "}"),
				`{"choices":[{"delta":{},"finish_reason":"tool_calls"}]}`,
			)
			var added, done, output []agents.OutputItem
			args := map[int64]string{}
			var firstDeltas []string
			for e, err := range m.StreamResponse(t.Context(), agents.ModelRequest{Input: agents.InputItemsFromText("ask")}) {
				if err != nil {
					t.Fatal(err)
				}
				switch e.Type {
				case agents.EventResponseOutputItemAdded:
					a := e.AsResponseOutputItemAdded()
					if a.OutputIndex != int64(len(added)) {
						t.Fatalf("announced output %d at position %d", a.OutputIndex, len(added))
					}
					added = append(added, a.Item)
				case agents.EventResponseFunctionCallArgumentsDelta:
					d := e.AsResponseFunctionCallArgumentsDelta()
					if d.OutputIndex < 1 || d.OutputIndex >= int64(len(added)) || added[d.OutputIndex].ID != d.ItemID {
						t.Fatalf("argument delta for unannounced call: %s", e.RawJSON())
					}
					args[d.OutputIndex] += d.Delta
					if d.OutputIndex == 1 {
						firstDeltas = append(firstDeltas, d.Delta)
					}
				case agents.EventResponseOutputItemDone:
					d := e.AsResponseOutputItemDone()
					if d.OutputIndex != int64(len(done)) {
						t.Fatalf("completed output %d at position %d", d.OutputIndex, len(done))
					}
					done = append(done, d.Item)
				case agents.EventResponseCompleted:
					output = e.AsResponseCompleted().Response.Output
				}
			}
			if len(added) != 3 || len(done) != 3 || len(output) != 3 {
				t.Fatalf("added=%d done=%d output=%d", len(added), len(done), len(output))
			}
			if tc.first == 0 && (len(firstDeltas) != 2 || firstDeltas[0] != "{" || firstDeltas[1] != "}") {
				t.Errorf("expected incremental arguments after the name, got %q", firstDeltas)
			}
			for i, want := range map[int64]struct{ id, args string }{1: {"a", "{}"}, 2: {"b", `{"x":1}`}} {
				local := added[i].AsFunctionCall().CallID
				if local == want.id || chatWireCallID(added[i].ID, local) != want.id {
					t.Fatalf("wrong local call ID at output %d: %q", i, local)
				}
				for _, item := range []agents.OutputItem{added[i], done[i], output[i]} {
					f := item.AsFunctionCall()
					if item.ID != added[i].ID || f.Name != "lookup" || f.CallID != local {
						t.Fatalf("wrong identity at output %d: %s", i, item.RawJSON())
					}
				}
				if args[i] != want.args || done[i].AsFunctionCall().Arguments != want.args || output[i].AsFunctionCall().Arguments != want.args {
					t.Fatalf("wrong arguments at output %d: deltas=%q done=%s output=%s", i, args[i], done[i].RawJSON(), output[i].RawJSON())
				}
			}
		})
	}
}

func TestChatStreamSingleCallSentinel(t *testing.T) {
	m := chatChunkModel(t,
		`{"choices":[{"delta":{"tool_calls":[{"index":-1,"id":"one","function":{"name":"lookup","arguments":"{"}}]}}]}`,
		`{"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"}"}}]},"finish_reason":"tool_calls"}]}`,
	)
	res, err := agents.NewStreamOnlyModel(m).Respond(t.Context(), agents.ModelRequest{Input: agents.InputItemsFromText("ask")})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Output) != 1 || res.Output[0].AsFunctionCall().Arguments != "{}" {
		t.Fatalf("expected one call: %+v", res.Output)
	}
}
