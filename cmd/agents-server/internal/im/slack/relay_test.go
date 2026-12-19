package slack

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
)

func TestExplicitPeerRequests(t *testing.T) {
	names := []string{"Analyst", "分析员", "Data Bot"}
	for _, tc := range []struct {
		text string
		want []string
	}{
		{"@Analyst please review the totals.\n请 @分析员 核对数字\n@Analyst, could you confirm?", []string{"Analyst", "分析员"}},
		{"Please @Data Bot check totals.\n@分析员，请核对数字", []string{"Data Bot", "分析员"}},
		{"> @Analyst please ignore this.\n@分析员 请忽略\n\n请 @Data Bot 回答", []string{"Data Bot"}},
		{"```go\n@Analyst please skip\n```\n~~~\n请 @分析员 忽略\n~~~\n@Analyst please check", []string{"Analyst"}},
		{"I agree with @Analyst.\n@分析员 在讨论中提过这件事。\nsomeone@Analyst please advise.", nil},
		{"@AnalystExtra please check\n@Analyst\n请 @分析员\n@Analyst please", nil},
		{"`@Analyst please review`\n<@U1> please review\n请 <@U2|Analyst> 查阅\n\"@Analyst please review\"", nil},
		{"    @Analyst please ignore\n\t请 @分析员 忽略", nil},
		{"请 @分析员 查一下\n" + strings.Repeat("中", 5*maxChars) + "\n@Analyst please check", []string{"分析员"}},
	} {
		if got := RequestedPeers(tc.text, names); !slices.Equal(got, tc.want) {
			t.Errorf("expected %q got %q", tc.want, got)
		}
	}
	if got := RequestedPeers("@A please check", []string{"A", "A"}); len(got) > 0 {
		t.Error("ambiguous request")
	}
}

func TestBotCandidatesAreNotPeople(t *testing.T) {
	const msg = `{"type":"app_mention","channel":"C1","thread_ts":"1.000001","ts":"1.000002","user":"U2","bot_id":"B2","subtype":"bot_message","bot_profile":{"id":"B2","app_id":"A2","user_id":"U2","team_id":"T1"},"text":"<@U1> check"}`
	e, ok := eventFrame(msg).event(installation)
	if !ok || e.UserID != "" || e.BotID != "B2" || e.BotUser != "U2" || e.BotAppID != "A2" || e.DM || e.Type != "message" {
		t.Fatalf("unexpected candidate %+v", e)
	}
	sparse := `{"type":"app_mention","channel":"C1","thread_ts":"1.000001","ts":"1.000002","bot_id":"B2"}`
	if e, ok := eventFrame(sparse).event(installation); !ok || e.BotID != "B2" || e.UserID != "" {
		t.Error("lost bot-only sender")
	}
	for _, replace := range [][2]string{
		{`"bot_id":"B2",`, ""}, {"U2", "U1"}, {"B2", "B1"}, {"A2", "A1"}, {"T1", "T9"},
		{`"id":"B2"`, `"id":"B3"`}, {`"user_id":"U2"`, `"user_id":"U3"`},
		{`"subtype"`, `"app_id":"A8","subtype"`}, {"bot_message", "message_changed"},
		{"app_mention", `message","channel_type":"im`}, {"app_mention", "agent_session_stopped"},
		{"1.000001", "1.000003"},
	} {
		if _, ok := eventFrame(strings.Replace(msg, replace[0], replace[1], 1)).event(installation); ok {
			t.Errorf("accepted %q", replace)
		}
	}
}

func TestPeerMentionAndApprovalPayloads(t *testing.T) {
	var count atomic.Int32
	c := webClient(t, func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Channel, Text string
			ThreadTS      string `json:"thread_ts"`
			Markdown      string `json:"markdown_text"`
			Blocks        []struct {
				Type     string
				Text     json.RawMessage
				Elements []struct {
					Action string `json:"action_id"`
					Value  string
				}
			}
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Channel != "C" || body.ThreadTS != "1.000001" || len(body.Blocks) != 2 || body.Markdown != "" {
			t.Error("wrong target or shape", err)
			return
		}
		if strings.Contains(body.Text, "<!") || strings.Contains(body.Text, "<@U9>") {
			t.Error("untrusted output became a mention")
		}
		switch count.Add(1) {
		case 1:
			var mention struct {
				Type, Text string
				Verbatim   bool
			}
			if body.Blocks[0].Type != "markdown" || body.Blocks[1].Type != "section" || json.Unmarshal(body.Blocks[1].Text, &mention) != nil ||
				mention.Type != "mrkdwn" || !mention.Verbatim || mention.Text != "<@U2> <@W3>" || !strings.HasPrefix(body.Text, mention.Text) {
				t.Error("wrong peer mentions")
			}
		case 2:
			b := body.Blocks[1]
			if body.Blocks[0].Type != "section" || b.Type != "actions" || len(b.Elements) != 2 || b.Elements[0].Action != ApproveAction || b.Elements[1].Action != RejectAction ||
				b.Elements[0].Value != "opaque" || b.Elements[1].Value != "opaque" || strings.Contains(body.Text, "opaque") {
				t.Error("wrong approval payload")
			}
		default:
			t.Error("unexpected additional post")
		}
		_, _ = fmt.Fprint(w, `{"ok":true,"channel":"C","ts":"1.000002"}`)
	})
	for _, post := range []Post{
		{Mentions: []string{"U2", "W3", "U2"}},
		{ApprovalToken: "opaque"},
	} {
		post.ChannelID, post.ThreadTS, post.Markdown = "C", "1.000001", "<@U9> <!here> please check"
		if _, err := c.Post(t.Context(), post); err != nil {
			t.Fatal(err)
		}
	}
	for _, post := range []Post{
		{Mentions: []string{"U2> <!here"}},
		{Mentions: []string{"U2"}, ApprovalToken: "opaque"},
		{Mentions: []string{"U2"}, StopToken: "opaque"},
		{StopToken: "s", ApprovalToken: "a"},
	} {
		post.ChannelID, post.ThreadTS, post.Markdown = "C", "1.000001", "text"
		if _, err := c.Post(t.Context(), post); err == nil {
			t.Fatal("accepted malformed post")
		}
	}
	if count.Load() != 2 {
		t.Fatal("wrong message count")
	}
}

func TestApprovalClickDedupe(t *testing.T) {
	const data = `{"type":"block_actions","api_app_id":"A1","team":{"id":"T1"},"user":{"id":"U2","team_id":"T1"},"container":{"type":"message","message_ts":"5.001000","channel_id":"C1"},"channel":{"id":"C1"},"message":{"ts":"5.001000","thread_ts":"4.001000","bot_id":"B1","app_id":"A1","user":"U1"},"actions":[{"action_id":"approve","value":"nonce","action_ts":"7.000005","type":"button"}]}`
	seen := map[string]bool{}
	for _, raw := range []string{data, strings.ReplaceAll(data, "U2", "U3"), strings.ReplaceAll(data, "5.001000", "5.001001"), strings.ReplaceAll(data, "approve", "reject")} {
		frame := envelope{Type: "interactive", Payload: json.RawMessage(raw)}
		e, ok := frame.event(installation)
		if !ok || e.Type != "action" || e.ActionValue != "nonce" || seen[e.EventID] || strings.Contains(e.EventID, "nonce") {
			t.Fatalf("bad identity %+v", e)
		}
		seen[e.EventID] = true
		frame.EnvelopeID = "retry"
		if again, ok := frame.event(installation); !ok || again.EventID != e.EventID {
			t.Error("retry changed identity")
		}
	}
}

func TestMembershipCursorCycle(t *testing.T) {
	c := webClient(t, func(w http.ResponseWriter, r *http.Request) {
		cursor := "next"
		if r.FormValue("cursor") == "next" {
			cursor = "again"
		}
		_, _ = fmt.Fprintf(w, `{"ok":true,"members":["U1"],"response_metadata":{"next_cursor":%q}}`, cursor)
	})
	if ok, err := c.IsMember(t.Context(), "C1", "U2"); ok || err == nil {
		t.Fatal("membership could not be established")
	}
}

func TestHistoryAuthorEvidence(t *testing.T) {
	c := webClient(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprint(w, `{"ok":true,"messages":[
			{"ts":"1.000001","metadata":{"event_type":"other","event_payload":{"ref":123}}},
			{"ts":"1.000002","bot_id":"B1","bot_profile":{"id":"B1","app_id":"A1","user_id":"U1"},"metadata":{"event_type":"workbench_delivery","event_payload":{"ref":"known"}}},
			{"ts":"1.000003","bot_id":"B1","app_id":"A1","bot_profile":{"id":"B2","app_id":"A2"},"metadata":{"event_type":"workbench_delivery","event_payload":{"ref":"spoof"}}}
		]}`)
	})
	h, err := c.History(t.Context(), HistoryQuery{ChannelID: "C1", ThreadTS: "1.000001"})
	if err != nil || len(h.Messages) != 3 || h.Messages[1].Ref != "known" || h.Messages[1].AppID != "A1" || h.Messages[1].UserID != "U1" || h.Messages[2].Ref != "" {
		t.Fatalf("bad sender evidence %+v %v", h, err)
	}
}
