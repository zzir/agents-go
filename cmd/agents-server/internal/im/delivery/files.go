package delivery

import (
	"context"
	"errors"
	"strings"

	"github.com/zzir/agents-go/cmd/agents-server/internal/im/audience"
	"github.com/zzir/agents-go/cmd/agents-server/internal/im/slack"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
)

const (
	maxReplyBytes = 1 << 20
	missingUpload = "Missing files:write permission"
)

// FileScope only reports the grants of the currently verified installation.
// A missing scope header isn't proof of either presence or absence.
func (o Outbox) FileScope(a *store.IMAccount, scope string) *bool {
	if client := o.Connected(a); client != nil {
		if granted, known := client.HasScope(scope); known {
			return &granted
		}
	}
	return nil
}

// ReplyPosts plans a single attachment or a bounded sequence of thread replies.
func (o Outbox) ReplyPosts(ctx context.Context, r *store.IMRun, kind, text string) []store.IMOutbound {
	parts, omitted := slack.SplitWithOmission(text)
	var file *store.IMFileDelivery
	if omitted > 0 && kind == "reply" && r.DirectRequest() {
		file = o.planFile(ctx, r, text)
		if file != nil && file.Stage != "fallback" {
			return []store.IMOutbound{{Kind: kind, Text: slack.FilePreview(text), Part: 1, Parts: 1, File: file}}
		}
	}
	posts := make([]store.IMOutbound, len(parts))
	for i, part := range parts {
		posts[i] = store.IMOutbound{Kind: kind, Text: part, Part: i + 1, Parts: len(parts)}
		if i == 0 {
			posts[i].File = file
		}
	}
	return posts
}

func (o Outbox) planFile(ctx context.Context, r *store.IMRun, text string) *store.IMFileDelivery {
	a, err := o.DB.CheckAccount(ctx, r.AccountID, r.Version)
	if err != nil {
		return nil
	}
	if strings.Contains(text, "@") && !strings.HasPrefix(r.ChannelID, "D") {
		rows, err := o.DB.PeerAccounts(ctx, a)
		if err != nil {
			return nil
		}
		var names []string
		for _, peer := range rows {
			if peer.TeamID == a.TeamID && peer.ID != a.ID {
				names = append(names, peer.Name)
			}
		}
		if slack.ContainsPeerRequest(text, names) {
			return nil
		}
	}
	file := &store.IMFileDelivery{Name: "reply-" + r.ID[:min(len(r.ID), 8)] + ".md", Size: len(text)}
	switch {
	case !a.FileReplies:
		file.Stage, file.Reason = "fallback", "File replies disabled"
	case file.Size > maxReplyBytes:
		file.Stage, file.Reason = "fallback", "Reply exceeds 1 MiB"
	default:
		if granted := o.FileScope(a, "files:write"); granted != nil && !*granted {
			file.Stage, file.Reason = "fallback", missingUpload
		}
	}
	return file
}

// SendFile never hands a local path or a model-generated URL to Slack. Only
// the immutable final reply bound to this exact thread can supply the bytes.
func (o Outbox) SendFile(ctx context.Context, client *slack.Client, a *store.IMAccount, r *store.IMRun, p *store.IMOutbound) error {
	f := p.File
	if !r.DirectRequest() || !a.FileReplies || r.Status != "completed" || r.Version != a.Version || r.AccountID != a.ID ||
		r.Initiator != p.UserID || r.ChannelID != p.ChannelID || r.ThreadTS != p.ThreadTS || r.SessionID != p.SessionID ||
		p.Kind != "reply" || p.Root || p.Parts != 1 || p.Part != 1 || f.Size != len(r.Result) || f.Size > maxReplyBytes || f.Stage != "planned" {
		return o.recordReceipt(ctx, p, "cancelled", "", "file destination changed", 0)
	}
	if err := audience.CheckThread(ctx, client, p.ChannelID, p.ThreadTS); err != nil {
		return o.fileCheckFailed(ctx, p, err)
	}
	if allowed, known := client.HasScope("files:write"); known && !allowed {
		return o.fallback(ctx, a, r, p, missingUpload)
	}
	u, err := client.PrepareUpload(ctx, f.Name, f.Size)
	if err != nil {
		return o.uploadFailure(ctx, a, r, p, err)
	}
	if err := o.DB.FileUpload(ctx, p, u.ID); err != nil {
		return err
	}
	if err := client.UploadBytes(ctx, u, []byte(r.Result)); err != nil {
		return o.uploadFailure(ctx, a, r, p, err)
	}
	if _, _, err := audience.Target(ctx, client, a, p.ChannelID, p.UserID, false); err != nil {
		return o.fileCheckFailed(ctx, p, err)
	}
	if err := audience.CheckThread(ctx, client, p.ChannelID, p.ThreadTS); err != nil {
		return o.fileCheckFailed(ctx, p, err)
	}
	if err := o.DB.FileSharing(ctx, p, a.Version); err != nil {
		return o.fileCheckFailed(ctx, p, err)
	}
	err = client.ShareFile(ctx, u.ID, f.Name, p.ChannelID, p.ThreadTS, p.Text)
	if err == nil {
		return o.recordReceipt(ctx, p, "posted", "", "", 0)
	}
	// Once a completion may have reached Slack the only safe transition
	// is to verify the existing share. Never dispatch a second copy.
	if e, ok := errors.AsType[*slack.Error](err); !ok || e.Unknown {
		return o.recordReceipt(ctx, p, "unknown", "", "file share unconfirmed", 0)
	}
	return o.uploadFailure(ctx, a, r, p, err)
}

func (o Outbox) fileCheckFailed(ctx context.Context, p *store.IMOutbound, err error) error {
	if e, ok := errors.AsType[*slack.Error](err); ok && e.Retryable {
		status, code, delay := deliveryResult(err, p.Attempts)
		return o.recordReceipt(ctx, p, status, "", code, delay)
	}
	return o.recordReceipt(ctx, p, "cancelled", "", "file access unavailable", 0)
}

func (o Outbox) uploadFailure(ctx context.Context, a *store.IMAccount, r *store.IMRun, p *store.IMOutbound, err error) error {
	reason := "Upload failed before sharing"
	if e, ok := errors.AsType[*slack.Error](err); ok {
		switch e.Code {
		case "missing_scope":
			reason = missingUpload
		case "not_in_channel", "channel_not_found", "thread_not_found", "invalid_thread_ts", "is_archived", "restricted_action_thread_locked", "no_permission":
			return o.fileCheckFailed(ctx, p, err)
		default:
			if e.Terminal {
				return o.fileCheckFailed(ctx, p, err)
			}
		}
	}
	return o.fallback(ctx, a, r, p, reason)
}

func (o Outbox) fallback(ctx context.Context, a *store.IMAccount, r *store.IMRun, p *store.IMOutbound, reason string) error {
	if err := o.DB.FileFallback(ctx, p, a.Version, slack.Split(r.Result), reason); err != nil {
		return err
	}
	o.Changed(ctx, a.ID, r.SessionID, p.ScheduleRunID)
	return nil
}

func (o Outbox) fileReceipt(ctx context.Context, a *store.IMAccount, p *store.IMOutbound) (string, error) {
	client := o.Connected(a)
	if client == nil || p.AccountID != a.ID || p.Status != "unknown" || p.File == nil || p.File.Stage != "sharing" || p.File.ID == "" {
		return "", store.ErrIMAccess
	}
	return client.FileReceipt(ctx, p.ChannelID, p.ThreadTS, p.File.ID)
}

// VerifyFileReceipt applies the same evidence check to an owner decision.
func (o Outbox) VerifyFileReceipt(ctx context.Context, a *store.IMAccount, p *store.IMOutbound, ts string) bool {
	actual, err := o.fileReceipt(ctx, a, p)
	return err == nil && actual != "" && actual == ts
}
