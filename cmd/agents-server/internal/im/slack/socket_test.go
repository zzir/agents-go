package slack

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

var installation = Identity{TeamID: "T1", AppID: "A1", BotID: "B1", BotUserID: "U1"}

func webClient(t *testing.T, handle http.HandlerFunc) *Client {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token := "xoxb-secret"
		if r.URL.Path == "/api/apps.connections.open" {
			token = "xapp-secret"
		}
		if r.URL.Path == "/ws" {
			if r.Header.Get("Authorization") != "" {
				t.Error("socket inherited an API token")
			}
		} else if r.Method != http.MethodPost || r.Header.Get("Authorization") != "Bearer "+token || r.URL.RawQuery != "" {
			t.Error("credential routed incorrectly")
		}
		handle(w, r)
	}))
	t.Cleanup(server.Close)
	return NewTestClient("xoxb-secret", "xapp-secret", server.URL)
}

func handshake(t *testing.T, bot, appID string, exchange func(*websocket.Conn)) *Client {
	t.Helper()
	return webClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/auth.test":
			_, _ = fmt.Fprint(w, `{"ok":true,"team_id":"T1","user_id":"U1","bot_id":"B1"}`)
		case "/api/bots.info":
			if r.FormValue("bot") != "B1" {
				t.Error("wrong bot lookup")
			}
			_, _ = fmt.Fprintf(w, `{"ok":true,"bot":%s}`, bot)
		case "/api/apps.connections.open":
			_, _ = fmt.Fprintf(w, `{"ok":true,"url":"ws://%s/ws?ticket=socket-secret"}`, r.Host)
		case "/ws":
			upgrader := websocket.Upgrader{}
			conn, err := upgrader.Upgrade(w, r, nil)
			if err != nil {
				t.Error(err)
				return
			}
			defer conn.Close()
			_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
			if err := conn.WriteJSON(map[string]any{"type": "hello", "connection_info": map[string]string{"app_id": appID}}); err != nil {
				t.Error(err)
				return
			}
			if exchange != nil {
				exchange(conn)
			}
		default:
			t.Error("unexpected API method", r.URL.Path)
		}
	})
}

const botJSON = `{"id":"B1","app_id":"A1","user_id":"U1","deleted":false}`

func TestInstallationVerification(t *testing.T) {
	for _, tc := range []struct{ bot, app, code string }{
		{botJSON, "A2", "app_identity_mismatch"},
		{botJSON, "", "app_identity_mismatch"},
		{strings.ReplaceAll(botJSON, "U1", "U2"), "A1", "bot_identity_mismatch"},
		{strings.ReplaceAll(botJSON, "B1", "B2"), "A1", "bot_identity_mismatch"},
		{strings.ReplaceAll(botJSON, "false", "true"), "A1", "bot_identity_mismatch"},
	} {
		client := handshake(t, tc.bot, tc.app, nil)
		socket, err := client.Connect(t.Context())
		var se *Error
		if socket != nil || !errors.As(err, &se) || !se.Terminal || se.Code != tc.code {
			t.Errorf("expected %s, got %v", tc.code, err)
		}
	}
}

const callback = `{"type":"event_callback","team_id":"T1","api_app_id":"A1","event_id":"Ev1","authorizations":[{"team_id":"T1","user_id":"U1","is_bot":true}],"event":%s}`
const mention = `{"type":"app_mention","channel":"C1","user":"U2","ts":"123.000001","text":"<@U1> hi"}`

func eventFrame(msg string) envelope {
	return envelope{Type: "events_api", EnvelopeID: "env", Payload: json.RawMessage(fmt.Sprintf(callback, msg))}
}

func TestOrdinaryChannelMessage(t *testing.T) {
	const raw = `{"type":"message","channel_type":"group","channel":"C1","user":"U2","ts":"12.003","thread_ts":"12.001","text":"question"}`
	for _, kind := range []string{"group", "channel"} {
		msg, ok := eventFrame(strings.Replace(raw, "group", kind, 1)).event(installation)
		if !ok || !msg.Ordinary || msg.DM || msg.ThreadTS != "12.001" {
			t.Fatal(kind, msg)
		}
	}
	for _, pair := range [][2]string{
		{"group", "mpim"}, {"U2", "U1"}, {"question", "<@U1> ask"}, {"question", "<@U1|bot> ask"}, {"question", " "},
		{"12.003", "11.999"}, {`"text":`, `"bot_id":"B3","text":`}, {`"text":`, `"subtype":"message_changed","text":`},
		{`"text":`, `"app_id":"A2","text":`}, {`"text":`, `"bot_profile":{"id":"B3"},"text":`},
	} {
		if _, ok := eventFrame(strings.Replace(raw, pair[0], pair[1], 1)).event(installation); ok {
			t.Error("invalid ordinary event", pair)
		}
	}
	if e, ok := eventFrame(mention).event(installation); !ok || e.Ordinary {
		t.Error("dedicated mention lost priority")
	}
}

func TestUnverifiedAttachmentNames(t *testing.T) {
	for _, file := range []string{
		`"user":"U3"`, `"user":""`, `"user":"U2","source_team":"T2"`, `"user":"U2","is_external":true`,
	} {
		e, ok := eventFrame(fmt.Sprintf(`{"type":"app_mention","channel":"C1","user":"U2","ts":"12.001","files":[{"id":"F1","name":"private.jpg",%s}]}`, file)).event(installation)
		if !ok || len(e.Files) != 1 || e.Files[0] != "attachment" || len(e.ImageFileIDs) != 0 {
			t.Error("expected only a generic unread indicator", e)
		}
	}
}

func TestInboundFiltering(t *testing.T) {
	for _, tc := range []struct {
		message, kind, root string
		dm                  bool
	}{
		{mention, "message", "123.000001", false},
		{`{"type":"message","channel_type":"im","channel":"D1","user":"U2","ts":"123.000002","thread_ts":"123.000001","subtype":"file_share","files":[{"name":"foo","user":"U2"}]}`, "message", "123.000001", true},
		{`{"type":"app_mention","subtype":"thread_broadcast","channel":"C1","user":"U2","ts":"456.012345","thread_ts":"1.000001"}`, "message", "1.000001", false},
		{`{"type":"agent_session_stopped","channel":"C1","user":"U3","event_ts":"5.001122","thread_ts":"1.000001","streaming_message_ts":[]}`, "stop", "1.000001", false},
	} {
		e, ok := eventFrame(tc.message).event(installation)
		if !ok || e.EventID != "Ev1" || e.Type != tc.kind || e.ThreadTS != tc.root || e.DM != tc.dm || (tc.dm && (len(e.Files) != 1 || e.Files[0] != "foo")) {
			t.Errorf("unexpected event %v", e)
		}
	}
	valid := fmt.Sprintf(callback, mention)
	for _, replacement := range [][2]string{
		{"T1", "T2"}, {"A1", "A2"}, {"U1", "U9"}, {"U2", "U1"}, {"is_bot\":true", "is_bot\":false"},
		{`"is_bot":true`, `"is_bot":true,"is_enterprise_install":true`},
		{`"text":`, `"bot_id":"B1","text":`},
		{`"text":`, `"app_id":"A2","text":`},
		{`"text":`, `"subtype":"message_changed","text":`},
		{`"text":`, `"subtype":"bot_message","text":`},
		{`"text":`, `"subtype":"channel_join","text":`},
		{`"event":`, `"is_ext_shared_channel":true,"event":`},
		{"app_mention", "message"}, {"app_mention", `message","channel_type":"mpim`},
		{"123.000001", "never"},
	} {
		e := envelope{Type: "events_api", Payload: json.RawMessage(strings.Replace(valid, replacement[0], replacement[1], 1))}
		if _, ok := e.event(installation); ok {
			t.Errorf("accepted %v", replacement)
		}
	}
}

func TestAcknowledgmentAfterReceipt(t *testing.T) {
	done := make(chan struct{})
	failed := errors.New("transaction failed")
	client := handshake(t, botJSON, "A1", func(conn *websocket.Conn) {
		defer close(done)
		for i, msg := range []string{strings.Replace(mention, "app_mention", "message", 1), mention, mention} {
			id := fmt.Sprint(i)
			if err := conn.WriteJSON(map[string]any{"envelope_id": id, "type": "events_api", "payload": eventFrame(msg).Payload}); err != nil {
				t.Error(err)
				return
			}
			var ack map[string]string
			err := conn.ReadJSON(&ack)
			if i == 2 {
				if err == nil || len(ack) > 0 {
					t.Error("acknowledged failed transaction")
				}
			} else if err != nil || len(ack) != 1 || ack["envelope_id"] != id {
				t.Errorf("ack %v, %v", ack, err)
				return
			}
		}
	})
	socket, err := client.Connect(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if socket.Identity != installation {
		t.Fatal("wrong identity")
	}
	count := 0
	err = socket.Serve(t.Context(), func(_ context.Context, e Event) error {
		count++
		if count == 2 {
			return failed
		}
		return nil
	})
	<-done
	if count != 2 || !errors.Is(err, failed) {
		t.Fatalf("received %d, err %v", count, err)
	}
}

func TestSocketDisconnectAndShutdown(t *testing.T) {
	for _, reason := range []string{"link_disabled", "refresh_requested", "warning", ""} {
		client := handshake(t, botJSON, "A1", func(conn *websocket.Conn) {
			if reason != "" {
				_ = conn.WriteJSON(map[string]string{"type": "disconnect", "reason": reason})
			} else {
				_, _, _ = conn.ReadMessage()
			}
		})
		socket, err := client.Connect(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(t.Context())
		if reason == "" {
			cancel()
		}
		err = socket.Serve(ctx, nil)
		cancel()
		var se *Error
		if reason == "" {
			if !errors.Is(err, context.Canceled) {
				t.Fatal(err)
			}
		} else if !errors.As(err, &se) || se.Terminal != (reason == "link_disabled") || se.Terminal == se.Retryable {
			t.Fatalf("%q %v", reason, err)
		}
	}
}

func TestStopButtonIdentity(t *testing.T) {
	const data = `{"type":"block_actions","api_app_id":"A1","team":{"id":"T1"},"user":{"id":"U2","team_id":"T1"},"container":{"type":"message","message_ts":"5.001000","channel_id":"C1"},"channel":{"id":"C1"},"message":{"ts":"5.001000","thread_ts":"4.001000","bot_id":"B1","app_id":"A1","user":"U1"},"actions":[{"action_id":"stop","value":"nonce","action_ts":"7.000005","type":"button"}]}`
	frame := envelope{Type: "interactive", Payload: json.RawMessage(data)}
	event, ok := frame.event(installation)
	if !ok || event.Type != "action" || event.ActionValue != "nonce" || event.UserID != "U2" || event.MessageTS != "5.001000" || event.ThreadTS != "4.001000" {
		t.Fatalf("button %v", event)
	}
	cancel := strings.Replace(data, "stop", CancelFollowupAction, 1)
	for _, channel := range []string{"C1", "D1"} {
		frame.Payload = json.RawMessage(strings.ReplaceAll(cancel, "C1", channel))
		if e, ok := frame.event(installation); !ok || e.ActionID != CancelFollowupAction || e.ChannelID != channel || e.ThreadTS != event.ThreadTS {
			t.Fatal("lost cancellation button", e)
		}
	}
	frame.Payload = json.RawMessage(strings.ReplaceAll(strings.Replace(cancel, "4.001000", "5.001000", 1), "C1", "D1"))
	if _, ok := frame.event(installation); ok {
		t.Fatal("accepted a cancellation on a DM root")
	}
	for _, bad := range []string{"A1", "T1", "B1", "5.001000", "C1", "U1", "stop", "button"} {
		frame.Payload = json.RawMessage(strings.Replace(data, bad, "different", 1))
		if _, ok := frame.event(installation); ok {
			t.Error("accepted changed", bad)
		}
	}
}
