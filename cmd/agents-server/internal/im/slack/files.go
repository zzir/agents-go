package slack

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"strconv"
	"strings"
)

var (
	fileIDPattern = regexp.MustCompile(`^F[A-Za-z0-9_-]{1,63}$`)
	replyName     = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,111}\.md$`)
)

// Upload is the short-lived ticket returned by Slack. Only the file ID
// belongs in a delivery record. The signed URL stays with this client.
type Upload struct {
	ID       string
	endpoint string
	size     int
	client   *Client
}

func (Upload) String() string { return "Slack upload" }

// GoString keeps the upload URL out of diagnostic formatting.
func (Upload) GoString() string { return "Slack upload" }

func (c *Client) validUploadURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || u.Fragment != "" || !strings.HasPrefix(u.Path, "/upload/") ||
		path.Clean(u.Path) != u.Path || strings.Contains(u.Path, "\\") {
		return false
	}
	if strings.HasPrefix(c.baseURL, "http://") {
		return u.Scheme == "http" && c.baseURL == "http://"+u.Host+"/api/"
	}
	return u.Scheme == "https" && u.Host == "files.slack.com"
}

// PrepareUpload reserves space for exactly the final Markdown reply.
func (c *Client) PrepareUpload(ctx context.Context, name string, size int) (*Upload, error) {
	if !replyName.MatchString(name) || size < 1 || size > 1<<20 {
		return nil, &Error{Code: "invalid_arguments"}
	}
	if granted, known := c.HasScope("files:write"); known && !granted {
		return nil, &Error{Code: "missing_scope"}
	}
	var result struct {
		ID  string `json:"file_id"`
		URL string `json:"upload_url"`
	}
	params := url.Values{"filename": {name}, "length": {strconv.Itoa(size)}}
	if err := c.api(ctx, "files.getUploadURLExternal", params, &result); err != nil {
		return nil, err
	}
	if !fileIDPattern.MatchString(result.ID) || !c.validUploadURL(result.URL) {
		return nil, &Error{Code: "invalid_upload_ticket"}
	}
	return &Upload{ID: result.ID, endpoint: result.URL, size: size, client: c}, nil
}

// UploadBytes sends raw bytes without a bearer token. An uncompleted
// upload is private and may be abandoned, even after a transport failure.
func (c *Client) UploadBytes(ctx context.Context, u *Upload, body []byte) error {
	if u == nil || u.client != c || len(body) != u.size || !c.validUploadURL(u.endpoint) {
		return &Error{Code: "invalid_upload_ticket"}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u.endpoint, bytes.NewReader(body))
	if err != nil {
		return &Error{Code: "invalid_upload_ticket"}
	}
	req.Header.Set("Content-Type", "application/octet-stream")
	resp, err := c.http.Do(req)
	if err != nil {
		return transient("upload_failed", false)
	}
	defer resp.Body.Close()
	if _, err := io.Copy(io.Discard, io.LimitReader(resp.Body, 4096)); err != nil || resp.StatusCode != http.StatusOK {
		return &Error{Code: "upload_failed"}
	}
	return nil
}

// ShareFile completes one upload in one thread. A missing or mismatched
// acknowledgement requires reconciliation, never another complete call.
func (c *Client) ShareFile(ctx context.Context, id, name, channel, root, preview string) error {
	if !fileIDPattern.MatchString(id) || !replyName.MatchString(name) ||
		!destinationID.MatchString(channel) || !timestamp.MatchString(root) {
		return &Error{Code: "invalid_arguments"}
	}
	if granted, known := c.HasScope("files:write"); known && !granted {
		return &Error{Code: "missing_scope"}
	}
	args := map[string]any{
		"channel_id": channel, "thread_ts": root, "initial_comment": FilePreview(preview),
		"files": []map[string]string{{"id": id, "title": name}},
	}
	var result struct {
		Files     []struct{ ID string }
		ChannelID string `json:"channel_id"`
		ThreadTS  string `json:"thread_ts"`
	}
	if err := c.api(ctx, "files.completeUploadExternal", args, &result); err != nil {
		return err
	}
	if len(result.Files) != 1 || result.Files[0].ID != id ||
		(result.ChannelID != "" && result.ChannelID != channel) || (result.ThreadTS != "" && result.ThreadTS != root) {
		return transient("receipt_mismatch", true)
	}
	return nil
}

// FileReceipt returns a message timestamp only for this installation's
// matching file share in the exact original thread. An empty result is
// inconclusive, including when Slack omits file or bot details.
func (c *Client) FileReceipt(ctx context.Context, channel, root, fileID string) (string, error) {
	if !destinationID.MatchString(channel) || !timestamp.MatchString(root) || !fileIDPattern.MatchString(fileID) {
		return "", &Error{Code: "invalid_arguments"}
	}
	id := c.identity.Load()
	if id == nil {
		return "", transient("identity_unverified", false)
	}
	var ts string
	q := HistoryQuery{ChannelID: channel, ThreadTS: root, After: root}
	err := c.historyPages(ctx, q, func(page []wireMessage, _ bool) bool {
		for _, m := range page {
			if m.matchesFileShare(id, channel, root, fileID) {
				ts = m.TS
				return true
			}
		}
		return false
	})
	return ts, err
}

// Reconciliation and history exclusion require the same sender and destination
// evidence. Another member can share a copy of the bot's file in the thread.
func (m wireMessage) matchesFileShare(id *Identity, channel, root, fileID string) bool {
	if id == nil || (m.Type != "" && m.Type != "message") || (m.Subtype != "" && m.Subtype != "file_share" && m.Subtype != "bot_message") ||
		!timestamp.MatchString(m.TS) || compareTS(m.TS, root) <= 0 || m.ThreadTS != root ||
		m.Channel != "" && m.Channel != channel || m.Team != "" && m.Team != id.TeamID {
		return false
	}
	user, app, ok := m.sender()
	if !ok || m.BotID != id.BotID || app != id.AppID || user != "" && user != id.BotUserID ||
		m.BotProfile.Deleted || m.BotProfile.TeamID != "" && m.BotProfile.TeamID != id.TeamID {
		return false
	}
	for _, f := range m.Files {
		if f.ID == fileID && (f.User == "" || f.User == id.BotUserID) &&
			(f.SourceTeam == "" || f.SourceTeam == id.TeamID) && (f.UserTeam == "" || f.UserTeam == id.TeamID) {
			return true
		}
	}
	return false
}
