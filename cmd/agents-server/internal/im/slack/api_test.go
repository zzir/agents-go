package slack

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"
)

func TestMemberVerification(t *testing.T) {
	for _, key := range []string{"", "is_bot", "is_workflow_bot", "deleted", "is_restricted", "is_ultra_restricted", "is_stranger", "is_external", "is_invited_user", "is_profile_only_user", "missing"} {
		c := webClient(t, func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/api/users.info" || r.FormValue("user") != "U1" {
				t.Error("users.info parameters")
			}
			u := map[string]any{"id": "U1", "team_id": "T1", "profile": map[string]string{"display_name": "Name"}, "deleted": false, "is_restricted": false, "is_ultra_restricted": false, "is_bot": false, "is_app_user": true}
			if key == "missing" {
				delete(u, "is_restricted")
			} else if key != "" {
				u[key] = true
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "user": u})
		})
		u, err := c.User(t.Context(), "U1")
		if (err != nil) != (key == "missing") || u.Member("T2") || u.Member("T1") != (key == "") || (key == "" && u.Name != "Name") {
			t.Errorf("user %q: %v %v", key, u, err)
		}
	}
}

func TestConversationAccess(t *testing.T) {
	for _, tc := range []struct {
		detail  string
		allowed bool
	}{
		{`"is_member":true,"is_channel":true,"is_shared":false`, true},
		{`"is_member":true,"is_group":true,"is_shared":false,"is_private":true`, true},
		{`"is_member":false,"is_channel":true,"is_shared":false`, false},
		{`"is_member":true,"is_channel":true,"is_shared":true`, false},
		{`"is_member":true,"is_channel":true,"is_shared":false,"is_pending_ext_shared":true`, false},
		{`"is_member":true,"is_channel":true,"is_shared":false,"is_ext_shared":true`, false},
		{`"is_member":true,"is_channel":true,"is_shared":false,"shared_team_ids":["T1","T2"]`, false},
		{`"is_member":true,"is_channel":true,"is_shared":false,"context_team_id":"T2"`, false},
		{`"is_im":true,"user":"U2"`, true},
		{`"is_im":true,"user":"U3"`, false},
		{`"is_mpim":true,"is_group":true,"is_shared":false,"is_member":true`, false},
		{`"is_channel":true,"is_shared":false`, true},
	} {
		c := webClient(t, func(w http.ResponseWriter, r *http.Request) {
			if r.FormValue("channel") != "C" {
				t.Error("channel lookup")
			}
			switch r.URL.Path {
			case "/api/conversations.info":
				_, _ = fmt.Fprintf(w, `{"ok":true,"channel":{"id":"C",%s}}`, tc.detail)
			case "/api/conversations.members":
				if r.FormValue("cursor") == "" {
					_, _ = fmt.Fprint(w, `{"ok":true,"members":["U2"],"response_metadata":{"next_cursor":"second"}}`)
				} else {
					_, _ = fmt.Fprint(w, `{"ok":true,"members":["U1"]}`)
				}
			default:
				t.Error("unexpected lookup")
			}
		})
		c.identity.Store(&installation)
		ch, err := c.Channel(t.Context(), "C")
		if err != nil || ch.Allowed("T1", "U2") != tc.allowed {
			t.Errorf("channel %s: %v %v", tc.detail, ch, err)
		}
	}
}

func TestHistoryPaginationAndBudget(t *testing.T) {
	c := webClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/conversations.replies" || r.FormValue("channel") != "C" || r.FormValue("ts") != "1.000001" ||
			r.FormValue("oldest") != "1.000002" || r.FormValue("latest") != "1.000060" || r.FormValue("inclusive") != "false" || r.FormValue("include_all_metadata") != "true" {
			t.Error("wrong history interval")
		}
		if r.FormValue("cursor") == "" {
			_, _ = fmt.Fprint(w, `{"ok":true,"response_metadata":{"next_cursor":"a+b="},"messages":[{"ts":"1.000001"},{"ts":"1.000002"},{"ts":"1.000003"}]}`)
			return
		}
		if r.FormValue("cursor") != "a+b=" {
			t.Error("cursor changed")
		}
		var items []map[string]any
		for i := 60; i >= 3; i-- {
			items = append(items, map[string]any{"ts": fmt.Sprintf("1.%06d", i), "text": "item", "thread_ts": "1.000001",
				"subtype": "bot_message", "bot_id": "B1", "app_id": "A1", "metadata": map[string]any{"event_type": refType, "event_payload": map[string]string{"ref": "opaque"}}})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "messages": items})
	})
	q := HistoryQuery{ChannelID: "C", ThreadTS: "1.000001", After: "1.000002", Before: "1.000060", Exclude: map[string]bool{"1.000058": true}}
	h, err := c.History(t.Context(), q)
	if err != nil || len(h.Messages) != 50 || !h.Truncated || h.Messages[0].TS != "1.000009" || h.Messages[48].TS != "1.000057" ||
		h.Messages[49].TS != "1.000059" || h.Messages[49].Ref != "opaque" || h.Messages[49].BotID != "B1" {
		t.Fatalf("history %v %+v", err, h)
	}
	h = History{Messages: []Message{{TS: "1.999999", Text: strings.Repeat("x", 64<<10)}, {TS: "10.000001", Text: "latest"}}}
	h.trim()
	if !h.Truncated || len(h.Messages) != 1 || h.Messages[0].Text != "latest" {
		t.Fatal("history byte budget")
	}
}

func TestHistoryNoFalseCompleteness(t *testing.T) {
	for _, response := range []string{
		`{"ok":true,"has_more":true}`,
		`{"ok":true,"response_metadata":{"next_cursor":"same"}}`,
		`{"ok":false,"error":"missing_scope"}`,
	} {
		c := webClient(t, func(w http.ResponseWriter, r *http.Request) { _, _ = fmt.Fprint(w, response) })
		if _, err := c.History(t.Context(), HistoryQuery{ChannelID: "C", ThreadTS: "1.000001"}); err == nil {
			t.Error("expected history gap", response)
		}
	}
}

func TestTransportClassification(t *testing.T) {
	for _, tc := range []struct {
		response string
		status   int
		kind     string
	}{
		{`{"ok":false,"error":"invalid_auth"}`, 200, "terminal"},
		{`{"ok":false,"error":"not_in_channel"}`, 200, "permanent"},
		{`{"ok":false,"error":"fatal_error"}`, 200, "unknown"},
		{`{"ok":false,"error":"internal_error"}`, 200, "unknown"},
		{`{"ok":false,"error":"bot-secret"}`, 200, "unknown"},
		{`{"ok":true,"channel":"other","ts":"2.000000"}`, 200, "unknown"},
		{`{"ok":true,"channel":"C","ts":"2.000000","message":{"thread_ts":"3.000000"}}`, 200, "unknown"},
		{`{"ok":true}`, 200, "unknown"},
		{`{"ok":`, 200, "unknown"},
		{"unavailable", 503, "unknown"},
		{"", 429, "rate"},
	} {
		var calls atomic.Int32
		c := webClient(t, func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			w.Header().Set("Retry-After", "13")
			w.WriteHeader(tc.status)
			_, _ = fmt.Fprint(w, tc.response)
		})
		_, err := c.Post(t.Context(), Post{ChannelID: "C", ThreadTS: "1.000001", Markdown: "result", Ref: "id"})
		var se *Error
		if calls.Load() != 1 || !errors.As(err, &se) || se.Terminal != (tc.kind == "terminal") || se.Retryable != (tc.kind == "rate") ||
			se.Unknown != (tc.kind == "unknown") || tc.kind == "rate" && se.RetryAfter != 13*time.Second {
			t.Fatalf("error classification %s: %+v", tc.response, err)
		}
		if strings.Contains(fmt.Sprintf("%#v %v %v", c, c, err), "secret") {
			t.Error("credentials appeared in diagnostics")
		}
	}
}

func TestPostingAndMetadataFallback(t *testing.T) {
	var calls atomic.Int32
	c := webClient(t, func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
			return
		}
		if r.URL.Path != "/api/chat.postMessage" || body["channel"] != "C" || body["thread_ts"] != "1.000000" {
			t.Error("unsafe post target")
		}
		switch n {
		case 1, 2:
			if body["markdown_text"] != "Hello" || body["blocks"] != nil || body["text"] != nil || (body["metadata"] != nil) != (n == 1) {
				t.Errorf("markdown payload %v", body)
			}
			if n == 1 {
				_, _ = fmt.Fprint(w, `{"ok":false,"error":"metadata_must_be_sent_from_app"}`)
				return
			}
		case 3:
			if body["markdown_text"] != nil || body["text"] != "Working" || body["blocks"] == nil {
				t.Error("missing fallback button")
			}
		default:
			t.Error("extra post")
		}
		_, _ = fmt.Fprint(w, `{"ok":true,"channel":"C","ts":"2.000000"}`)
	})
	if _, err := c.Post(t.Context(), Post{ChannelID: "C", Markdown: "Hello"}); err == nil {
		t.Fatal("missing root")
	}
	for _, p := range []Post{
		{ChannelID: "C", ThreadTS: "1.000000", Markdown: "Hello", Ref: "opaque"},
		{ChannelID: "C", ThreadTS: "1.000000", Markdown: "Working", StopToken: "nonce"},
	} {
		if ts, err := c.Post(t.Context(), p); err != nil || ts != "2.000000" {
			t.Fatal(ts, err)
		}
	}
	if calls.Load() != 3 {
		t.Fatal("unexpected request count")
	}
}

func TestStatusAndControls(t *testing.T) {
	c := webClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/conversations.open" {
			if r.FormValue("users") != "U2" {
				t.Error("wrong DM counterpart")
			}
			_, _ = fmt.Fprint(w, `{"ok":true,"channel":{"id":"D1"}}`)
			return
		}
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
			return
		}
		switch r.URL.Path {
		case "/api/agents.sessions.setStatus":
			if body["channel_id"] != "D1" || body["thread_ts"] != "1.123456" {
				t.Error("status address")
			}
			if body["status"] == "active" {
				_, _ = fmt.Fprint(w, `{"ok":true,"status":"processing","agent_status":"active"}`)
				return
			}
			if body["initiator_user_id"] != "U2" || utf8.RuneCountInString(body["title"].(string)) != 200 {
				t.Error("session creation")
			}
			_, _ = fmt.Fprint(w, `{"ok":true,"agent_status":"processing","response_metadata":{"warnings":["missing_agent_session_stopped_event_subscription"]}}`)
			return
		case "/api/chat.postEphemeral":
			if body["thread_ts"] != "1.123456" || body["user"] != "U2" || body["mrkdwn"] != false {
				t.Error("private notice")
			}
		case "/api/chat.update":
			if body["ts"] != "2.123456" || fmt.Sprint(body["blocks"]) != "[]" {
				t.Error("button still active")
			}
		default:
			t.Error("unexpected call")
		}
		_, _ = fmt.Fprint(w, `{"ok":true}`)
	})
	ctx := t.Context()
	if _, err := c.OpenDM(ctx, "U2,U3"); err == nil {
		t.Fatal("opened group DM")
	}
	if id, err := c.OpenDM(ctx, "U2"); err != nil || id != "D1" {
		t.Fatal(id, err)
	}
	s := Status{ChannelID: "D1", ThreadTS: "1.123456", Title: strings.Repeat("中", 205), InitiatorUserID: "U2", State: "processing"}
	if native, err := c.SetStatus(ctx, s); err != nil || native {
		t.Fatal("missing stop not detected", err)
	}
	s.State = "active"
	if native, err := c.SetStatus(ctx, s); err != nil || !native {
		t.Fatal("other agent still processing", err)
	}
	if err := c.Ephemeral(ctx, "D1", s.ThreadTS, "U2", "notice"); err != nil {
		t.Fatal(err)
	}
	if err := c.Update(ctx, "D1", "2.123456", "Done"); err != nil {
		t.Fatal(err)
	}
}
