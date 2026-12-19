// Package slack implements the workbench's Socket Mode and Web API transport.
package slack

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"
)

// Client holds the credentials for one installation. Create a new one when rotating.
type Client struct {
	botToken, appToken string
	baseURL            string
	http               *http.Client
	dialer             websocket.Dialer
	identity           atomic.Pointer[Identity]
}

// New creates a Slack client using the system HTTP proxy settings.
func New(botToken, appToken string) *Client {
	return &Client{
		botToken: botToken, appToken: appToken, baseURL: "https://slack.com/api/",
		http:   &http.Client{Timeout: 15 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
		dialer: websocket.Dialer{HandshakeTimeout: 10 * time.Second, Proxy: http.ProxyFromEnvironment},
	}
}

// NewTestClient confines fake Web API and Socket Mode endpoints to a loopback server.
func NewTestClient(botToken, appToken, baseURL string) *Client {
	u, err := url.Parse(baseURL)
	if err != nil || !net.ParseIP(u.Hostname()).IsLoopback() || u.Scheme != "http" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
		panic("expected loopback httptest server URL")
	}
	c := New(botToken, appToken)
	c.baseURL = baseURL + "/api/"
	return c
}

func (*Client) String() string { return "Slack client" }

// GoString keeps credentials out of diagnostic formatting.
func (*Client) GoString() string { return "Slack client" }

// Error only carries safe local codes. Unknown writes need reconciliation before retry.
type Error struct {
	Code                         string
	RetryAfter                   time.Duration
	Retryable, Unknown, Terminal bool
}

func (e *Error) Error() string { return "slack: " + e.Code }

func transient(code string, posting bool) *Error {
	return &Error{Code: code, Retryable: !posting, Unknown: posting}
}

func apiError(code string, posting bool) *Error {
	switch code {
	case "invalid_auth", "account_inactive", "link_disabled", "token_revoked", "invalid_token", "token_expired", "not_authed", "not_allowed_token_type", "missing_scope", "app_not_found":
		return &Error{Code: code, Terminal: true}
	case "ratelimited", "rate_limited", "rate_limit_exceeded":
		return &Error{Code: "ratelimited", Retryable: true}
	case "fatal_error", "internal_error", "request_timeout", "service_unavailable":
		return transient(code, posting)
	case "channel_not_found", "user_not_found", "users_not_found", "not_in_channel", "user_not_in_channel",
		"is_archived", "no_permission", "restricted_action", "restricted_action_read_only_channel", "thread_not_found",
		"invalid_arguments", "invalid_arg_name", "invalid_blocks", "invalid_metadata", "msg_too_long", "no_text",
		"metadata_must_be_sent_from_app", "invalid_metadata_schema", "invalid_metadata_format", "metadata_too_large",
		"restricted_action_non_threadable_channel", "restricted_action_thread_locked", "cannot_reply_to_message_type",
		"invalid_thread_ts", "invalid_ts_latest", "invalid_ts_oldest", "invalid_cursor", "invalid_user", "invalid_channel",
		"invalid_status", "message_not_found", "cant_update_message", "cannot_reply_to_message", "unknown_method":
		return &Error{Code: code}
	default:
		// Neither remote error strings nor failed WebSocket URLs are suitable for logs.
		return transient("api_error", posting)
	}
}

// Read methods use form encoding. Chat methods take structured JSON.
func (c *Client) api(ctx context.Context, method string, args, result any) error {
	token := c.botToken
	if method == "apps.connections.open" {
		token = c.appToken
	}
	if token == "" || strings.ContainsAny(token, " \t\n\r") {
		return apiError("invalid_auth", false)
	}
	var body string
	contentType := "application/json; charset=utf-8"
	if form, ok := args.(url.Values); ok {
		contentType = "application/x-www-form-urlencoded"
		body = form.Encode()
	} else {
		data, err := json.Marshal(args)
		if err != nil {
			return &Error{Code: "invalid_arguments"}
		}
		body = string(data)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+method, strings.NewReader(body))
	if err != nil {
		return &Error{Code: "invalid_request"}
	}
	req.Header.Set("Content-Type", contentType)
	req.Header.Set("Authorization", "Bearer "+token)
	posting := method == "chat.postMessage" || method == "chat.postEphemeral"
	resp, err := c.http.Do(req)
	if err != nil {
		return transient("connection_error", posting)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusTooManyRequests {
		seconds, _ := strconv.ParseInt(resp.Header.Get("Retry-After"), 10, 32)
		return &Error{Code: "ratelimited", Retryable: true, RetryAfter: time.Duration(max(seconds, 1)) * time.Second}
	}
	if resp.StatusCode >= 500 || resp.StatusCode == http.StatusRequestTimeout {
		return transient("server_error", posting)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	var info struct {
		OK    bool
		Error string
	}
	if err != nil || json.Unmarshal(data, &info) != nil {
		return transient("invalid_response", posting)
	}
	if !info.OK {
		return apiError(info.Error, posting)
	}
	if resp.StatusCode != http.StatusOK || (result != nil && json.Unmarshal(data, result) != nil) {
		return transient("invalid_response", posting)
	}
	return nil
}
