package slack

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
)

func TestPostApprovalDM(t *testing.T) {
	const link = "https://workbench.test/#/session/abc"
	for _, tc := range []struct {
		requester, link, token string
	}{
		{"U1", link, "opaque"},
		{"W2", link, ""},
		{"U3", "", "opaque"},
	} {
		t.Run(tc.requester, func(t *testing.T) {
			c := webClient(t, func(w http.ResponseWriter, r *http.Request) {
				var body struct {
					Channel, Text string
					ThreadTS      json.RawMessage `json:"thread_ts"`
					Markdown      json.RawMessage `json:"markdown_text"`
					Mrkdwn        *bool
					Metadata      struct {
						Payload struct{ Ref string } `json:"event_payload"`
					}
					Blocks []struct {
						Type string
						Text struct {
							Type, Text string
							Verbatim   bool
						}
						Elements []struct {
							Action string `json:"action_id"`
							Value  string
						}
					}
				}
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Error(err)
					return
				}
				if r.URL.Path != "/api/chat.postMessage" || body.Channel != "D1" || body.ThreadTS != nil || body.Markdown != nil ||
					body.Metadata.Payload.Ref != "ref" || body.Mrkdwn == nil || *body.Mrkdwn || strings.Contains(body.Text, "opaque") ||
					!strings.Contains(body.Text, tc.requester) || !strings.Contains(body.Text, tc.link) {
					t.Error("unexpected DM destination, metadata or fallback")
				}
				_, _ = fmt.Fprint(w, `{"ok":true,"channel":"D1","ts":"2.000001"}`)
				if len(body.Blocks) < 2 {
					t.Error("missing summary")
					return
				}
				want := "Requested by <@" + tc.requester + ">"
				if tc.link != "" {
					want += " · <" + tc.link + "|Open in workbench>"
				}
				header, summary := body.Blocks[0], body.Blocks[1]
				if header.Type != "section" || header.Text.Type != "mrkdwn" || !header.Text.Verbatim || header.Text.Text != want ||
					summary.Type != "section" || summary.Text.Type != "plain_text" || !strings.Contains(summary.Text.Text, "Review") ||
					strings.Contains(summary.Text.Text+body.Text, "<@") || strings.Contains(summary.Text.Text+body.Text, "<!") {
					t.Error("unsafe requester or summary")
				}
				if tc.token == "" {
					if len(body.Blocks) != 2 {
						t.Error("workbench-only review has buttons")
					}
					return
				}
				if len(body.Blocks) != 3 || body.Blocks[2].Type != "actions" || len(body.Blocks[2].Elements) != 2 {
					t.Error("missing approval buttons")
					return
				}
				buttons := body.Blocks[2].Elements
				if buttons[0].Action != ApproveAction || buttons[1].Action != RejectAction || buttons[0].Value != tc.token || buttons[1].Value != tc.token {
					t.Error("incorrect action or button token")
				}
			})
			p := Post{ChannelID: "D1", Markdown: "Review <@U9> <!here>", Ref: "ref", Requester: tc.requester, WorkbenchURL: tc.link, ApprovalToken: tc.token}
			if ts, err := c.PostApprovalDM(t.Context(), p); err != nil || ts != "2.000001" {
				t.Fatal("wrong DM receipt", ts, err)
			}
		})
	}
}

func TestPostApprovalDMRejectsInvalidTargets(t *testing.T) {
	c := webClient(t, func(http.ResponseWriter, *http.Request) {
		t.Error("invalid approval DM reached Slack")
	})
	base := Post{ChannelID: "D1", Ref: "ref", Requester: "U1", Markdown: "Review"}
	for _, mutate := range []func(*Post){
		func(p *Post) { p.ChannelID = "C1" }, func(p *Post) { p.ChannelID = "G1" },
		func(p *Post) { p.ChannelID = "D1,D2" }, func(p *Post) { p.ChannelID = "D" },
		func(p *Post) { p.ThreadTS = "1.001" }, func(p *Post) { p.Ref = " " },
		func(p *Post) { p.Mentions = []string{"U2"} }, func(p *Post) { p.StopToken = "stop" },
		func(p *Post) { p.Markdown = "" },
		func(p *Post) { p.Requester = "" }, func(p *Post) { p.Requester = "B1" },
		func(p *Post) { p.Requester = "U1> <!here" }, func(p *Post) { p.Requester = "W1|fake" },
		func(p *Post) { p.WorkbenchURL = "javascript:alert(1)" },
		func(p *Post) { p.ReviewChannel = "D1" },
		func(p *Post) { p.ReviewChannel = "C1> <!here" },
		func(p *Post) { p.ScheduledReview = true },
		func(p *Post) { p.ReviewPreview = "hidden"; p.ApprovalToken = "one" },
		func(p *Post) { p.ReviewChannel = "C1"; p.ReviewPreview = "hidden" },
		func(p *Post) {
			p.ScheduledReview = true
			p.Requester = ""
			p.ReviewChannel = "C1"
			p.ApprovalToken = "one"
			p.ReviewPreview = "hidden"
		},
		func(p *Post) { p.WorkbenchURL = "https://user:pw@host" },
		func(p *Post) { p.WorkbenchURL = "https://host/|fake><!here" },
		func(p *Post) { p.WorkbenchURL = "https://host/#/session/abc> <@U2" },
		func(p *Post) { p.WorkbenchURL = "https://host/?secret=1" },
	} {
		p := base
		mutate(&p)
		if _, err := c.PostApprovalDM(t.Context(), p); err == nil {
			t.Error("accepted malformed DM")
		}
	}
	base.ThreadTS = "1.001"
	if _, err := c.Post(t.Context(), base); err == nil {
		t.Error("accepted requester in a thread")
	}
	base.Requester, base.WorkbenchURL = "", "http://localhost"
	if _, err := c.Post(t.Context(), base); err == nil {
		t.Error("accepted workbench link in a thread")
	}
}

func TestApprovalDMRootAction(t *testing.T) {
	const raw = `{"type":"block_actions","api_app_id":"A1","team":{"id":"T1"},"user":{"id":"U2","team_id":"T1"},"container":{"type":"message","message_ts":"5.001000","channel_id":"D1"},"channel":{"id":"D1"},"message":{"ts":"5.001000","bot_id":"B1","app_id":"A1","user":"U1"},"actions":[{"action_id":"approve","value":"nonce","action_ts":"7.000005","type":"button"}]}`
	action := func(s string) (Event, bool) {
		return envelope{Type: "interactive", Payload: json.RawMessage(s)}.event(installation)
	}
	for _, id := range []string{ApproveAction, RejectAction, ApproveAgentAction, ApproveChatAction} {
		s := strings.Replace(raw, "approve", id, 1)
		e, ok := action(s)
		if !ok || !e.DM || e.Type != "action" || e.ChannelID != "D1" || e.MessageTS != "5.001000" || e.ThreadTS != e.MessageTS ||
			e.UserID != "U2" || e.ActionID != id || e.ActionValue != "nonce" {
			t.Error("invalid DM action")
		}
		// An explicit root after someone replies must identify the same click.
		again, ok := action(strings.ReplaceAll(s, `"5.001000",`, `"5.001000","thread_ts":"5.001000",`))
		if !ok || again.ThreadTS != e.ThreadTS || again.EventID != e.EventID {
			t.Error("explicit root changed DM action")
		}
	}
	for _, bad := range []string{
		strings.ReplaceAll(raw, "D1", "C1"), strings.ReplaceAll(raw, "D1", "D1,D2"),
		strings.Replace(raw, "approve", "stop", 1), strings.Replace(raw, "approve", "other", 1),
		strings.Replace(raw, "B1", "B2", 1), strings.Replace(raw, "A1", "A2", 1), strings.Replace(raw, "T1", "T2", 1),
		strings.Replace(raw, "5.001000", "5.002000", 1), strings.Replace(raw, "D1", "D2", 1),
		strings.Replace(raw, `"channel_id":`, `"thread_ts":"4.001000","channel_id":`, 1),
		strings.Replace(raw, `"bot_id":`, `"channel":"D2","bot_id":`, 1),
		strings.Replace(raw, `"bot_id":`, `"channel_type":"channel","bot_id":`, 1),
	} {
		if _, ok := action(bad); ok {
			t.Error("accepted invalid root action", bad)
		}
	}
}

func TestApprovalDMNoticePrivacy(t *testing.T) {
	const preview = "Create session/notes\n<@U2> <!channel> *sample*"
	for _, scheduled := range []bool{false, true} {
		c := webClient(t, func(w http.ResponseWriter, r *http.Request) {
			var body struct {
				Text   string
				Blocks []struct {
					Text struct {
						Type, Text string
						Emoji      *bool
					}
				}
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Error(err)
				return
			}
			if strings.Contains(body.Text, "session/") || strings.Contains(body.Text, "sample") {
				t.Error("preview in notification fallback")
			}
			if scheduled {
				if len(body.Blocks) != 3 || !strings.Contains(body.Blocks[0].Text.Text, "Scheduled request") || strings.Contains(body.Blocks[0].Text.Text, "<@") {
					t.Error("scheduled card attributed to a user")
				}
			} else if len(body.Blocks) != 4 || body.Blocks[2].Text.Type != "plain_text" || body.Blocks[2].Text.Text != preview || body.Blocks[2].Text.Emoji == nil || *body.Blocks[2].Text.Emoji {
				t.Error("preview must stay in a plain text block")
			}
			_, _ = fmt.Fprint(w, `{"ok":true,"channel":"D1","ts":"2.000001"}`)
		})
		p := Post{ScheduledReview: scheduled, ChannelID: "D1", Ref: "ref", Markdown: "Review", ApprovalToken: "one", WorkbenchURL: "https://workbench.test/#/im"}
		if !scheduled {
			p.Requester, p.ReviewChannel, p.ReviewPreview = "U1", "C1", preview
		}
		if _, err := c.PostApprovalDM(t.Context(), p); err != nil {
			t.Fatal(err)
		}
	}
}
