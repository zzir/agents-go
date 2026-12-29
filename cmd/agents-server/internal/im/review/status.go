package review

import (
	"context"
	"strings"
	"unicode"

	"github.com/zzir/agents-go/agents"
	"github.com/zzir/agents-go/cmd/agents-server/internal/im/slack"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
)

// Edit returns an empty string if the source of a pending request is no longer current.
func Edit(ctx context.Context, db *store.IMStore, client *slack.Client, a *store.IMAccount, u store.IMCardUpdate) (string, string) {
	if strings.HasPrefix(u.Status, "request_") {
		return requestEdit(ctx, db, client, a, u)
	}
	text := "This approval request is no longer active."
	switch u.Status {
	case "approved":
		text = "Approved once."
	case "confirmed":
		text = "Channel post confirmed by the requester."
	case "declined":
		text = "Channel post declined."
	case "saved":
		text = requestNotice(ctx, client, a, store.RequestSaved)
	case "unchanged":
		text = requestNotice(ctx, client, a, store.RequestSaveFailed)
	case "rejected":
		text = "Rejected."
	case "expired":
		text = "This approval request expired."
	case "replaced":
		text = "This request has been superseded. Use the latest approval request."
	}
	if u.Memory && u.Status == "approved" {
		text = "Memory updated."
	} else if u.Memory && u.Status == "rejected" {
		text = "Memory proposal rejected."
	}
	return text, ""
}

// GuardrailNotice names the blocked stage without disclosing the request or reply.
func GuardrailNotice(stage agents.GuardrailStage) string {
	switch stage {
	case agents.StageInput:
		return "🛡️ A safety policy blocked this request."
	case agents.StageOutput:
		return "🛡️ A safety policy prevented me from sharing the reply."
	default:
		return "🛡️ A safety policy stopped this operation."
	}
}

// Workspace names are untrusted. Keep labels short and free of links, mentions and formatting.
func memberLabel(ctx context.Context, client *slack.Client, a *store.IMAccount, id, fallback string) string {
	if id == "" {
		return fallback
	}
	u, err := client.User(ctx, id)
	if err != nil || !u.Member(a.TeamID) {
		return fallback
	}
	name := strings.Join(strings.Fields(u.Name), " ")
	if len([]rune(name)) > 80 || strings.IndexFunc(name, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r) && !unicode.IsMark(r) && !strings.ContainsRune(" -'’", r)
	}) >= 0 {
		return id
	}
	return name
}

func requestNotice(ctx context.Context, client *slack.Client, a *store.IMAccount, state string) string {
	switch state {
	case store.RequestWorkbench:
		return "⏳ This request needs approval from the workbench owner."
	case store.RequestNotified, store.RequestNotifiedOwner:
		name := memberLabel(ctx, client, a, a.DMApprover, "the designated reviewer")
		if state == store.RequestNotifiedOwner {
			return "⏳ I sent a DM to " + name + ". The workbench owner needs to review this request."
		}
		return "⏳ Approval required. I sent a DM to " + name + ". I’ll continue after approval."
	case store.RequestFailed:
		return "⚠️ I couldn’t notify the reviewer. Please contact the workbench owner for approval."
	case store.RequestUncertain:
		return "⏳ Waiting for approval. I couldn’t confirm delivery of the reviewer’s DM."
	case store.RequestApproved:
		return "✅ Approval granted for this step."
	case store.RequestSaving:
		return "⏳ Approved. Saving the memory change."
	case store.RequestSaved:
		return "✅ Memory updated."
	case store.RequestSaveFailed:
		return "⚠️ Approved, but the memory change could not be saved."
	case store.RequestRejected:
		return "This step was not approved."
	case store.RequestExpired:
		return "⏱️ Approval expired. Send a new request if you still need help."
	case store.RequestStopped:
		return "This approval request is no longer active."
	default:
		return "⏳ This request needs approval. I’ll continue after approval."
	}
}

// A terminal edit can outlive the session. A pending edit must still refer
// to the same pause and reviewer before we display a name or keep buttons.
func requestEdit(ctx context.Context, db *store.IMStore, client *slack.Client, a *store.IMAccount, u store.IMCardUpdate) (string, string) {
	switch u.Status {
	case store.RequestApproved, store.RequestRejected, store.RequestStopped, store.RequestExpired,
		store.RequestSaving, store.RequestSaved, store.RequestSaveFailed:
		return requestNotice(ctx, client, a, u.Status), ""
	}
	p, err := db.GetPost(ctx, u.OutboundID)
	if err != nil || p.AccountID != a.ID || p.PostedTS != u.PostedTS || p.ChannelID != u.ChannelID {
		return "", ""
	}
	r, err := db.GetRun(ctx, p.RunID)
	if err != nil || !r.DirectRequest() || r.Withheld || r.Version != a.Version || r.Pause != p.Pause || r.Status != "paused" {
		return "", ""
	}
	if p.Kind == "approval_status" && p.Text == u.Status {
		return requestNotice(ctx, client, a, u.Status), ""
	}
	if p.Kind != "approval" || p.ID != u.OriginalID || !strings.HasPrefix(p.ChannelID, "D") {
		return "", ""
	}
	token, err := db.ThreadApprovalToken(ctx, p)
	if err != nil {
		return "", ""
	}
	return p.Text + "\n" + requestNotice(ctx, client, a, u.Status), token
}

// PostText resolves live labels only at send time.
func PostText(ctx context.Context, client *slack.Client, a *store.IMAccount, r *store.IMRun, p *store.IMOutbound) string {
	text := p.Text
	switch p.Kind {
	case "guardrail":
		contact := "an administrator"
		if r != nil && a.Version == r.Version {
			contact = memberLabel(ctx, client, a, a.GuardrailContact, contact)
		}
		text += " For help, contact " + contact + "."
	case "approval_status":
		text = requestNotice(ctx, client, a, p.Text)
	}
	return text
}
