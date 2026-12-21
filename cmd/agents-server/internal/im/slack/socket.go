package slack

import (
	"context"
	"net/url"
	"strings"
	"time"

	"github.com/gorilla/websocket"
)

// Identity binds a bot token's workspace installation to the Socket Mode app.
type Identity struct {
	TeamID, AppID, BotID, BotUserID string
}

// Socket receives events for one verified installation.
type Socket struct {
	Identity Identity
	conn     *websocket.Conn
}

// Close releases the connection, interrupting any in-flight read.
func (s *Socket) Close() error { return s.conn.Close() }

func (c *Client) botIdentity(ctx context.Context) (Identity, error) {
	var auth struct {
		TeamID string `json:"team_id"`
		BotID  string `json:"bot_id"`
		UserID string `json:"user_id"`
	}
	if err := c.api(ctx, "auth.test", struct{}{}, &auth); err != nil {
		return Identity{}, err
	}
	if auth.TeamID == "" || auth.BotID == "" || auth.UserID == "" {
		return Identity{}, &Error{Code: "bot_identity_missing", Terminal: true}
	}
	var result struct {
		Bot struct {
			ID      string
			AppID   string `json:"app_id"`
			UserID  string `json:"user_id"`
			Deleted bool
		}
	}
	if err := c.api(ctx, "bots.info", url.Values{"bot": {auth.BotID}}, &result); err != nil {
		return Identity{}, err
	}
	bot := result.Bot
	if bot.ID != auth.BotID || bot.Deleted || bot.AppID == "" || bot.UserID != auth.UserID {
		return Identity{}, &Error{Code: "bot_identity_mismatch", Terminal: true}
	}
	return Identity{TeamID: auth.TeamID, AppID: bot.AppID, BotID: bot.ID, BotUserID: bot.UserID}, nil
}

// Connect checks both credentials on every connection, including reconnects.
func (c *Client) Connect(ctx context.Context) (*Socket, error) {
	id, err := c.botIdentity(ctx)
	if err != nil {
		return nil, err
	}
	var open struct{ URL string }
	if err := c.api(ctx, "apps.connections.open", struct{}{}, &open); err != nil {
		return nil, err
	}
	u, err := url.Parse(open.URL)
	if err != nil || !c.validURL(u) {
		return nil, &Error{Code: "invalid_socket_url", Terminal: true}
	}
	conn, resp, err := c.dialer.DialContext(ctx, open.URL, nil)
	if resp != nil {
		_ = resp.Body.Close()
	}
	if err != nil {
		return nil, transient("socket_connect_failed", false)
	}
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	conn.SetReadLimit(4 << 20)
	var hello struct {
		Type string
		Info struct {
			AppID string `json:"app_id"`
		} `json:"connection_info"`
		Reason string
	}
	_ = conn.SetReadDeadline(time.Now().Add(10 * time.Second))
	if err := conn.ReadJSON(&hello); err != nil || hello.Type != "hello" {
		_ = conn.Close()
		return nil, disconnect(hello.Reason)
	}
	if hello.Info.AppID != id.AppID {
		_ = conn.Close()
		return nil, &Error{Code: "app_identity_mismatch", Terminal: true}
	}
	c.identity.Store(&id)
	return &Socket{Identity: id, conn: conn}, nil
}

func (c *Client) validURL(u *url.URL) bool {
	if u.User != nil {
		return false
	}
	if strings.HasPrefix(c.baseURL, "http://") {
		return u.Scheme == "ws" && c.baseURL == "http://"+u.Host+"/api/"
	}
	return u.Scheme == "wss" && strings.HasSuffix(u.Hostname(), ".slack.com")
}

func disconnect(reason string) error {
	switch reason {
	case "link_disabled", "invalid_auth", "account_inactive":
		return apiError(reason, false)
	case "warning", "refresh_requested":
		return transient("refresh_requested", false)
	default:
		return transient("socket_disconnected", false)
	}
}

// Serve acknowledges an accepted event only after the receiver commits it.
// Returning an error leaves that delivery unacknowledged and closes the socket.
func (s *Socket) Serve(ctx context.Context, receive func(context.Context, Event) error) error {
	defer s.Close()
	stop := context.AfterFunc(ctx, func() { _ = s.Close() })
	defer stop()
	conn := s.conn
	const idle = 90 * time.Second
	ping := conn.PingHandler()
	conn.SetPingHandler(func(body string) error {
		_ = conn.SetReadDeadline(time.Now().Add(idle))
		return ping(body)
	})
	for {
		var frame envelope
		_ = conn.SetReadDeadline(time.Now().Add(idle))
		if err := conn.ReadJSON(&frame); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return disconnect("")
		}
		if frame.Type == "disconnect" {
			return disconnect(frame.Reason)
		}
		if frame.EnvelopeID == "" {
			continue
		}
		if event, ok := frame.event(s.Identity); ok {
			if err := receive(ctx, event); err != nil {
				return err
			}
		}
		_ = conn.SetWriteDeadline(time.Now().Add(2 * time.Second))
		if err := conn.WriteJSON(map[string]string{"envelope_id": frame.EnvelopeID}); err != nil {
			return disconnect("")
		}
	}
}
