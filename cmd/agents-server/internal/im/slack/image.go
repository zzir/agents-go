package slack

import (
	"context"
	"io"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/zzir/agents-go/cmd/agents-server/internal/imlimits"
)

var imageFileID = regexp.MustCompile(`^F[A-Za-z0-9]{1,63}$`)

func (f *wireFile) nativeImage(team, user string) bool {
	return imageFileID.MatchString(f.ID) && user != "" && f.User == user && !f.External &&
		(f.SourceTeam == "" || f.SourceTeam == team) && (f.UserTeam == "" || f.UserTeam == team) &&
		(f.Mode == "" || f.Mode == "hosted") && (f.FileAccess == "" || f.FileAccess == "visible") &&
		(f.MIME == "" || f.MIME == "image/jpeg" || f.MIME == "image/png")
}

// Keep the complete, ordered list or nothing. Picking a subset could change
// the meaning of an instruction referring to the position of an attachment.
func (m *wireMessage) imageCandidates(team string) []string {
	if len(m.Files) == 0 || len(m.Files) > imlimits.MaxImages || m.BotID != "" || m.AppID != "" || m.BotProfile.ID != "" || m.User == "" ||
		m.BotProfile.AppID != "" || m.BotProfile.UserID != "" || m.BotProfile.Deleted ||
		(m.Team != "" && m.Team != team) {
		return nil
	}
	ids := make([]string, 0, len(m.Files))
	for _, f := range m.Files {
		if !f.nativeImage(team, m.User) || slices.Contains(ids, f.ID) {
			return nil
		}
		ids = append(ids, f.ID)
	}
	return ids
}

// ImageRequest binds private files to one member's original message.
type ImageRequest struct {
	Team, Channel, Thread, TS, User string
	FileIDs                         []string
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
		if slices.Equal(m.imageCandidates(q.Team), q.FileIDs) {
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

// ReadImages checks the exact share and all file metadata before downloading
// any bytes. It calls consume in message order, one image at a time. The caller
// must discard all results if a download or consume fails.
func (c *Client) ReadImages(ctx context.Context, q ImageRequest, consume func([]byte, string) error) error {
	if consume == nil || len(q.FileIDs) == 0 || len(q.FileIDs) > imlimits.MaxImages || !destinationID.MatchString(q.Channel) ||
		!timestamp.MatchString(q.Thread) || !timestamp.MatchString(q.TS) || compareTS(q.TS, q.Thread) < 0 || q.Team == "" || q.User == "" {
		return &Error{Code: "invalid_arguments"}
	}
	for i, id := range q.FileIDs {
		if !imageFileID.MatchString(id) || slices.Contains(q.FileIDs[:i], id) {
			return &Error{Code: "invalid_arguments"}
		}
	}
	if id := c.identity.Load(); (id == nil && !strings.HasPrefix(c.baseURL, "http://")) || (id != nil && id.TeamID != q.Team) {
		return &Error{Code: "identity_unverified"}
	}
	if allowed, known := c.HasScope("files:read"); known && !allowed {
		return &Error{Code: "missing_scope"}
	}
	if err := c.checkImageMessage(ctx, q); err != nil {
		return err
	}
	files := make([]imageDownload, len(q.FileIDs))
	var total int64
	for i, id := range q.FileIDs {
		f, err := c.imageInfo(ctx, q.Team, q.User, id)
		if err != nil {
			return err
		}
		total += f.size
		if total > imlimits.MaxBatchBytes {
			return &Error{Code: "image_too_large"}
		}
		files[i] = f
	}
	for _, f := range files {
		data, err := c.downloadImage(ctx, f)
		if err != nil {
			return err
		}
		if err := consume(data, f.mime); err != nil {
			return err
		}
	}
	return nil
}

type imageDownload struct {
	endpoint, mime string
	size           int64
}

func (c *Client) imageInfo(ctx context.Context, team, user, id string) (imageDownload, error) {
	var result struct {
		File struct {
			wireFile
			URL      string `json:"url_private"`
			Download string `json:"url_private_download"`
		}
	}
	if err := c.api(ctx, "files.info", url.Values{"file": {id}}, &result); err != nil {
		return imageDownload{}, err
	}
	f := result.File
	if f.ID != id || !f.nativeImage(team, user) || f.Mode != "hosted" || f.MIME == "" || f.Size <= 0 {
		return imageDownload{}, &Error{Code: "image_unavailable"}
	}
	if f.Size > imlimits.MaxImageBytes {
		return imageDownload{}, &Error{Code: "image_too_large"}
	}
	endpoint := f.Download
	if endpoint == "" {
		endpoint = f.URL
	}
	if !c.validDownload(endpoint, team, id) {
		return imageDownload{}, &Error{Code: "image_unavailable"}
	}
	return imageDownload{endpoint: endpoint, mime: f.MIME, size: f.Size}, nil
}

// The client refuses redirects. HTTP errors may include the private URL.
func (c *Client) downloadImage(ctx context.Context, f imageDownload) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, f.endpoint, nil)
	if err != nil {
		return nil, &Error{Code: "image_unavailable"}
	}
	req.Header.Set("Authorization", "Bearer "+c.botToken)
	res, err := c.http.Do(req)
	if err != nil {
		return nil, &Error{Code: "image_unavailable"}
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK || res.ContentLength > imlimits.MaxImageBytes {
		return nil, &Error{Code: "image_unavailable"}
	}
	b, err := io.ReadAll(io.LimitReader(res.Body, f.size+1))
	if err != nil || int64(len(b)) != f.size || http.DetectContentType(b) != f.mime {
		return nil, &Error{Code: "invalid_image"}
	}
	return b, nil
}
