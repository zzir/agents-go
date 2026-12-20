package slack

import (
	"context"
	"io"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"strings"
)

const maxImageBytes = 5 << 20

var imageFileID = regexp.MustCompile(`^F[A-Za-z0-9]{1,63}$`)

func (f *wireFile) nativeImage(team, user string) bool {
	return imageFileID.MatchString(f.ID) && user != "" && f.User == user && !f.External &&
		(f.SourceTeam == "" || f.SourceTeam == team) && (f.UserTeam == "" || f.UserTeam == team) &&
		(f.Mode == "" || f.Mode == "hosted") && (f.FileAccess == "" || f.FileAccess == "visible") &&
		(f.MIME == "" || f.MIME == "image/jpeg" || f.MIME == "image/png")
}

// imageCandidate runs on the socket path. Never retain a private URL from
// the event or trust a filename, a bot message or a shared external file.
func (m *wireMessage) imageCandidate(team string) string {
	if len(m.Files) != 1 || m.BotID != "" || m.AppID != "" || m.BotProfile.ID != "" || m.User == "" ||
		m.BotProfile.AppID != "" || m.BotProfile.UserID != "" || m.BotProfile.Deleted ||
		(m.Team != "" && m.Team != team) || !m.Files[0].nativeImage(team, m.User) {
		return ""
	}
	return m.Files[0].ID
}

// ImageRequest binds the private file to one member's original message.
type ImageRequest struct {
	Team, Channel, Thread, TS, User, FileID string
}

func (c *Client) checkImageMessage(ctx context.Context, q ImageRequest) error {
	var result struct{ Messages []wireMessage }
	err := c.api(ctx, "conversations.replies", url.Values{
		"channel": {q.Channel}, "ts": {q.Thread}, "oldest": {q.TS}, "latest": {q.TS}, "inclusive": {"true"}, "limit": {"2"},
	}, &result)
	if err != nil {
		return err
	}
	for _, m := range result.Messages {
		if m.TS != q.TS || m.User != q.User || (m.Channel != "" && m.Channel != q.Channel) ||
			(m.ThreadTS != q.Thread && (q.TS != q.Thread || m.ThreadTS != "")) ||
			(m.Subtype != "" && m.Subtype != "file_share" && m.Subtype != "thread_broadcast") {
			continue
		}
		if m.imageCandidate(q.Team) == q.FileID {
			return nil
		}
	}
	return &Error{Code: "image_unavailable"}
}

func (c *Client) validDownload(raw, team, file string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || u.Fragment != "" || u.Opaque != "" ||
		path.Clean(u.Path) != u.Path || strings.Contains(u.Path, "\\") ||
		!strings.HasPrefix(u.Path, "/files-pri/"+team+"-"+file+"/") {
		return false
	}
	if strings.HasPrefix(c.baseURL, "http://") {
		return u.Scheme == "http" && c.baseURL == "http://"+u.Host+"/api/"
	}
	return u.Scheme == "https" && u.Host == "files.slack.com"
}

// ReadImage rechecks the exact share on every segment. The client's
// redirect policy also applies on the file host. HTTP errors can contain
// the original URL, so only fixed local codes leave this method.
func (c *Client) ReadImage(ctx context.Context, q ImageRequest) ([]byte, string, error) {
	if !imageFileID.MatchString(q.FileID) || !destinationID.MatchString(q.Channel) ||
		!timestamp.MatchString(q.Thread) || !timestamp.MatchString(q.TS) || compareTS(q.TS, q.Thread) < 0 || q.Team == "" || q.User == "" {
		return nil, "", &Error{Code: "invalid_arguments"}
	}
	if id := c.identity.Load(); (id == nil && !strings.HasPrefix(c.baseURL, "http://")) || (id != nil && id.TeamID != q.Team) {
		return nil, "", &Error{Code: "identity_unverified"}
	}
	if allowed, known := c.HasScope("files:read"); known && !allowed {
		return nil, "", &Error{Code: "missing_scope"}
	}
	if err := c.checkImageMessage(ctx, q); err != nil {
		return nil, "", err
	}
	var result struct {
		File struct {
			wireFile
			URL      string `json:"url_private"`
			Download string `json:"url_private_download"`
		}
	}
	if err := c.api(ctx, "files.info", url.Values{"file": {q.FileID}}, &result); err != nil {
		return nil, "", err
	}
	f := result.File
	if f.ID != q.FileID || !f.nativeImage(q.Team, q.User) || f.Mode != "hosted" || f.MIME == "" || f.Size <= 0 {
		return nil, "", &Error{Code: "image_unavailable"}
	}
	if f.Size > maxImageBytes {
		return nil, "", &Error{Code: "image_too_large"}
	}
	endpoint := f.Download
	if endpoint == "" {
		endpoint = f.URL
	}
	if !c.validDownload(endpoint, q.Team, q.FileID) {
		return nil, "", &Error{Code: "image_unavailable"}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, "", &Error{Code: "image_unavailable"}
	}
	req.Header.Set("Authorization", "Bearer "+c.botToken)
	res, err := c.http.Do(req)
	if err != nil {
		return nil, "", &Error{Code: "image_unavailable"}
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK || res.ContentLength > maxImageBytes {
		return nil, "", &Error{Code: "image_unavailable"}
	}
	b, err := io.ReadAll(io.LimitReader(res.Body, maxImageBytes+1))
	if err != nil || int64(len(b)) != f.Size || len(b) > maxImageBytes || http.DetectContentType(b) != f.MIME {
		return nil, "", &Error{Code: "invalid_image"}
	}
	return b, f.MIME, nil
}
