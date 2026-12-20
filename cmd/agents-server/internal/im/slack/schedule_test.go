package slack

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
)

func TestRootPostIsExplicitAndReceiptIsBound(t *testing.T) {
	var calls atomic.Int32
	c := webClient(t, func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
			return
		}
		if r.URL.Path != "/api/chat.postMessage" || body["channel"] != "C1" || body["metadata"] == nil {
			t.Error("missing destination or delivery evidence")
		}
		if _, exists := body["thread_ts"]; exists {
			t.Error("thread field on a root")
		}
		switch calls.Add(1) {
		case 1:
			if body["markdown_text"] != "report" {
				t.Error("unexpected root content")
			}
			_, _ = fmt.Fprint(w, `{"ok":true,"channel":"C1","ts":"2.000001","message":{"thread_ts":"2.000001"}}`)
		case 2:
			if body["blocks"] == nil || !strings.Contains(fmt.Sprint(body["text"]), "<@U2>") {
				t.Error("missing approved mention")
			}
			_, _ = fmt.Fprint(w, `{"ok":true,"channel":"C1","ts":"2.000002","message":{"thread_ts":"1.000001"}}`)
		case 3:
			_, _ = fmt.Fprint(w, `{"ok":true,"channel":"C_other","ts":"2.000003"}`)
		default:
			t.Error("unexpected extra request")
		}
	})
	ctx := t.Context()
	if _, err := c.Post(ctx, Post{ChannelID: "C1", Markdown: "report", Ref: "id"}); err == nil {
		t.Error("implicit root post")
	}
	for _, root := range []Root{{ChannelID: "C1", Markdown: "report"}, {ChannelID: "U1", Markdown: "report", Ref: "id"}, {ChannelID: "C1", Ref: "id"}, {ChannelID: "C1", Ref: "id", Markdown: "report", Mentions: []string{"bad"}}} {
		if _, err := c.PostRoot(ctx, root); err == nil {
			t.Errorf("accepted invalid root %+v", root)
		}
	}
	root := Root{ChannelID: "C1", Ref: "id", Markdown: "report"}
	if ts, err := c.PostRoot(ctx, root); err != nil || ts != "2.000001" {
		t.Fatal(ts, err)
	}
	root.Mentions = []string{"U2"}
	for range 2 {
		_, err := c.PostRoot(ctx, root)
		if e, ok := errors.AsType[*Error](err); !ok || !e.Unknown {
			t.Fatalf("unverified root %v", err)
		}
	}
	if calls.Load() != 3 {
		t.Fatal("unexpected post count", calls.Load())
	}
}

func TestRootHistoryExposesOnlyReceiptEvidence(t *testing.T) {
	c := webClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/conversations.history" || r.FormValue("channel") != "D1" || r.FormValue("include_all_metadata") != "true" || r.FormValue("ts") != "" || r.FormValue("oldest") != "2.000001" || r.FormValue("inclusive") != "false" {
			t.Error("unexpected lookup", r.URL.Path, r.Form)
		}
		if r.FormValue("cursor") == "" {
			_, _ = fmt.Fprint(w, `{"ok":true,"response_metadata":{"next_cursor":"next"},"messages":[
    {"ts":"2.000009","thread_ts":"2.000009","channel":"D1","text":"private","files":[{"name":"private"}],"bot_id":"B1","app_id":"A1","metadata":{"event_type":"workbench_delivery","event_payload":{"ref":"new"}}},
    {"ts":"2.000008","thread_ts":"2.000003","bot_id":"B1","app_id":"A1","metadata":{"event_type":"workbench_delivery","event_payload":{"ref":"reply"}}},
    {"ts":"2.000007","channel":"D2","bot_id":"B1","app_id":"A1","metadata":{"event_type":"workbench_delivery","event_payload":{"ref":"wrong-channel"}}},
    {"ts":"2.000006","bot_id":"B1","app_id":"A1","bot_profile":{"id":"B2"},"metadata":{"event_type":"workbench_delivery","event_payload":{"ref":"spoof"}}},
    {"ts":"2.000005","text":"unrelated"}
   ]}`)
			return
		}
		if r.FormValue("cursor") != "next" {
			t.Error("cursor")
		}
		_, _ = fmt.Fprint(w, `{"ok":true,"messages":[
    {"ts":"2.000004","subtype":"thread_broadcast","bot_id":"B1","app_id":"A1","metadata":{"event_type":"workbench_delivery","event_payload":{"ref":"reply"}}},
    {"ts":"2.000003","bot_id":"B1","bot_profile":{"id":"B1","app_id":"A1","user_id":"U1"},"metadata":{"event_type":"workbench_delivery","event_payload":{"ref":"old"}}},
    {"ts":"2.000001","bot_id":"B1","app_id":"A1","metadata":{"event_type":"workbench_delivery","event_payload":{"ref":"too-old"}}}
  ]}`)
	})
	c.identity.Store(&installation)
	if _, err := c.RootHistory(t.Context(), "D1", "yesterday"); err == nil {
		t.Error("accepted invalid lower bound")
	}
	h, err := c.RootHistory(t.Context(), "D1", "2.000001")
	if err != nil || h.Truncated || len(h.Messages) != 2 || h.Messages[0].UserID != "U1" || h.Messages[0].AppID != "A1" || h.Messages[0].Ref != "old" || h.Messages[1].Ref != "new" || h.Messages[1].Text != "" || len(h.Messages[1].Files) > 0 {
		t.Fatalf("unexpected receipts %+v, %v", h, err)
	}
}

func TestRootReceiptVerifiesExactPost(t *testing.T) {
	const post = `{"type":"message","channel":"C1","ts":"2.000001","team":"T1","bot_id":"B1","app_id":"A1","user":"U1","text":"Repeated report","metadata":{"event_type":"workbench_delivery","event_payload":{"ref":"post-id"}}}`
	for _, tc := range []struct {
		name, from, to string
		valid          bool
	}{
		{"opening", "", "", true},
		{"thread", `"user":"U1"`, `"thread_ts":"2.000001","bot_profile":{"id":"B1","user_id":"U1"}`, true},
		{"older", "2.000001", "2.000000", false},
		{"reply", `"user":"U1"`, `"thread_ts":"1.000001"`, false},
		{"deleted", `"user":"U1"`, `"subtype":"tombstone"`, false},
		{"broadcast", `"user":"U1"`, `"subtype":"thread_broadcast"`, false},
		{"wrong channel", "C1", "C2", false}, {"wrong workspace", "T1", "T2", false},
		{"wrong bot", "B1", "B2", false}, {"wrong app", "A1", "A2", false}, {"wrong user", "U1", "U2", false},
		{"conflicting profile", `"user":"U1"`, `"bot_profile":{"id":"B2"}`, false},
		{"other delivery", "post-id", "other", false},
		{"missing metadata", "metadata", "ignored", false},
		{"unrelated metadata", "workbench_delivery", "other_app", false},
		{"missing post", post, "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := webClient(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/api/conversations.history" || r.FormValue("channel") != "C1" || r.FormValue("latest") != "2.000001" ||
					r.FormValue("inclusive") != "true" || r.FormValue("limit") != "1" || r.FormValue("include_all_metadata") != "true" {
					t.Error("wrong receipt lookup", r.URL.Path, r.Form)
				}
				_, _ = fmt.Fprintf(w, `{"ok":true,"messages":[%s]}`, strings.Replace(post, tc.from, tc.to, 1))
			})
			c.identity.Store(&installation)
			if ok, err := c.RootReceipt(t.Context(), "C1", "2.000001", "post-id"); err != nil || ok != tc.valid {
				t.Fatal(ok, err)
			}
		})
	}
}

func TestTopLevelPeerIsOnlyACandidate(t *testing.T) {
	const root = `{"type":"app_mention","channel":"C1","user":"U2","bot_id":"B2","ts":"123.000001","text":"<@U1> hi"}`
	for _, m := range []string{root, strings.Replace(root, `"ts":`, `"thread_ts":"123.000001","ts":`, 1)} {
		e, ok := eventFrame(m).event(installation)
		if !ok || e.UserID != "" || e.BotID != "B2" || e.BotUser != "U2" || e.DM || e.ThreadTS != e.TS {
			t.Error("top-level candidate", e)
		}
	}
}
