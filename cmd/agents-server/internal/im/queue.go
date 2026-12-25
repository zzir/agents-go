package im

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"html"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/zzir/agents-go/cmd/agents-server/internal/im/slack"
	"github.com/zzir/agents-go/cmd/agents-server/internal/logging"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
)

const dmDisclosure = "This app's workbench owner can read your messages and shared DM memory. Conversations stay until the owner deletes them. Ask the owner to remove files from DM memory separately. Each new top-level message starts a separate topic."

func disclosure(a *store.IMAccount) string {
	text := dmDisclosure
	if a.DMApprover != "" {
		text += " If approval is needed, a designated reviewer may see your Slack identity and the type of operation."
	}
	if a.ImageReading {
		text += " Images you attach may be sent to the primary model provider for this request. The provider may retain them, and extracted text can enter replies, history and memory."
	}
	return text
}

// Filter before storage and again on queue replay. Button and stop events
// omit the DM flag, so dispatch also checks the actual Slack conversation.
func acceptInbound(a *store.IMAccount, in *store.IMInbound) bool {
	return !a.Personal() || in.UserID != "" && in.UserID == a.PersonalUser() && in.BotID == "" &&
		strings.HasPrefix(in.ChannelID, "D") && (in.EventType != "message" || in.DM)
}

func allowedConversation(a *store.IMAccount, ch slack.Channel, user string) bool {
	if !ch.Allowed(a.TeamID, user) {
		return false
	}
	if a.Personal() {
		return ch.DM && user == a.PersonalUser()
	}
	return ch.DM || len(a.Channels) == 0 || slices.Contains(a.Channels, ch.ID)
}

func authorize(ctx context.Context, client *slack.Client, a *store.IMAccount, channel, user string) (slack.Channel, slack.User, error) {
	if a.Personal() && (user == "" || user != a.PersonalUser()) {
		return slack.Channel{}, slack.User{}, store.ErrIMAccess
	}
	ch, err := client.Channel(ctx, channel)
	if err != nil {
		return ch, slack.User{}, err
	}
	if !allowedConversation(a, ch, user) {
		return ch, slack.User{}, store.ErrIMAccess
	}
	u, err := client.User(ctx, user)
	if err != nil {
		return ch, u, err
	}
	if !u.Member(a.TeamID) || (a.Access != "members" && !slices.Contains(a.Members, user)) {
		return ch, u, store.ErrIMAccess
	}
	return ch, u, nil
}

func (s *Service) drain(ctx context.Context, c *connection, a *store.IMAccount) error {
	if _, err := s.db.CheckAccount(ctx, a.ID, a.Version); err != nil {
		return err
	}
	if time.Now().After(c.reconcileAt) {
		c.reconcileAt = time.Now().Add(2 * time.Minute)
		s.reconcile(ctx, c, a)
	}
	s.updateApprovalCards(ctx, c.client, a)
	s.retireStops(ctx, c.client, a)
	posts, err := s.db.NextPosts(ctx, a.ID)
	if err != nil {
		return err
	}
	for i := range posts {
		if err := s.send(ctx, c, a, &posts[i]); err != nil && ctx.Err() == nil {
			logging.Ctx(ctx).Warn("IM delivery deferred", "message_id", posts[i].ID)
		}
	}
	queue, err := s.db.Queue(ctx, a.ID)
	if err != nil {
		return err
	}
	for i := range queue {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err := s.dispatch(ctx, c, a, &queue[i]); err != nil && !errors.Is(err, store.ErrIMConflict) {
			if e, ok := errors.AsType[*slack.Error](err); ok && e.Terminal {
				return err
			}
			logging.Ctx(ctx).Debug("IM request deferred", "inbound_id", queue[i].ID)
		}
	}
	s.runner.DrainIMWakeups(ctx, a.ID)
	if err := s.schedules(ctx, c, a); err != nil {
		return err
	}
	return s.statuses(ctx, c, a)
}

func (s *Service) dispatch(ctx context.Context, c *connection, a *store.IMAccount, in *store.IMInbound) error {
	if in.Version != a.Version {
		return store.ErrIMAccess
	}
	if !acceptInbound(a, in) {
		return s.db.Reject(ctx, *in, "access", nil)
	}
	if in.EventType == "action" && (in.ActionID == slack.ApproveAction || in.ActionID == slack.RejectAction) {
		return s.approvalAction(ctx, c.client, a, in)
	}
	if in.EventType == "message" && in.TS != in.ThreadTS {
		if pending, err := s.db.PendingRoot(ctx, a.ID, in.ChannelID, in.ThreadTS); err != nil || pending {
			return err
		}
	}
	var peer string
	if in.BotID != "" {
		var err error
		peer, err = s.bindPeer(ctx, a, in)
		if err != nil {
			return s.relayDenied(ctx, in, err)
		}
	}
	if in.EventType == "message" && (in.BotID != "" || in.Status == "queued") {
		busy, err := s.db.ThreadBusy(ctx, a.ID, in.ChannelID, in.ThreadTS)
		if err != nil || busy {
			return err
		}
	}
	automated := peer != "" && in.UserID == "" && a.AllowScheduledPeers
	ch, u, err := authorizedTarget(ctx, c.client, a, in.ChannelID, in.UserID, automated)
	if err != nil {
		// A permanently unavailable destination cannot receive a refusal.
		// Retire its head before stopping an invalid installation. A temporary
		// lookup failure must keep the request and its place in the thread.
		if e, ok := errors.AsType[*slack.Error](err); ok && !e.Retryable {
			if reject := s.db.Reject(ctx, *in, e.Code, nil); reject != nil {
				return reject
			}
			if e.Terminal {
				return e
			}
			return nil
		}
		if !errors.Is(err, store.ErrIMAccess) {
			return err
		}
		var notice *store.IMOutbound
		if !a.Personal() && in.EventType == "message" && in.BotID == "" && u.Member(a.TeamID) && in.DM == ch.DM {
			notice = &store.IMOutbound{Kind: "denied", AccountID: a.ID, UserID: u.ID, ChannelID: in.ChannelID, ThreadTS: in.ThreadTS, Text: "You are not on this assistant's access list. Ask its owner for access."}
		}
		return s.db.Reject(ctx, *in, "access", notice)
	}
	if in.EventType != "message" {
		return s.control(ctx, a, *in)
	}
	if ch.DM != in.DM {
		return s.db.Reject(ctx, *in, "conversation type", nil)
	}
	if in.Reason != "" {
		msg := "Too many messages are waiting. Please try again later."
		if in.Reason == "expired" {
			msg = "This request expired while the app was offline. Please ask again."
		}
		return s.db.Reject(ctx, *in, in.Reason, &store.IMOutbound{Kind: "refusal", AccountID: a.ID, UserID: in.UserID, ChannelID: in.ChannelID, ThreadTS: in.ThreadTS, Text: msg})
	}
	text := slack.Input(in.Text, a.BotUserID, in.Files)
	imageStatus := imageIntent(a, c.client, in)
	if imageStatus == "pending" {
		label := "[Image attached to this request only]"
		if len(in.Files) > 1 {
			label = fmt.Sprintf("[%d images attached to this request only]", len(in.Files))
		}
		text = strings.TrimSpace(slack.Input(in.Text, a.BotUserID, nil) + "\n" + label)
	}
	name := "#" + cmp.Or(ch.Name, ch.ID)
	if ch.DM {
		name = u.Name
	}
	p := &store.IMPlace{AccountID: a.ID, ChannelID: ch.ID, DM: ch.DM, Name: name, UserID: ch.UserID}
	topic := slack.Topic(in.Text, a.BotUserID, a.Name)
	if topic == "" {
		topic = slack.FileTopic(in.Files, imageStatus == "pending")
	}
	conv, err := s.db.Attach(ctx, in, p, topic, disclosure(a))
	if err != nil {
		if errors.Is(err, store.ErrIMRelay) {
			return s.relayDenied(ctx, in, err)
		}
		return err
	}
	if in.Status == "received" {
		s.changed(ctx, a.ID, conv.SessionID)
		if busy, err := s.db.ThreadBusy(ctx, a.ID, in.ChannelID, in.ThreadTS); busy || err != nil {
			return err
		}
	}
	sess, err := s.runner.Deps.Sessions.Get(ctx, conv.SessionID)
	if err != nil {
		return err
	}
	from, source := u.Name, "slack"
	if peer != "" {
		from, source = peer+" (agent) · requested by "+cmp.Or(u.Name, "scheduled run"), "peer"
	}
	input, gap := s.input(ctx, c, a, in, conv, from, text)
	r := &store.IMRun{ID: store.NewID(), SessionID: sess.ID, SessionGen: sess.Gen, AccountID: a.ID, PlaceID: p.ID, AgentConfigID: a.AgentConfigID, InboundID: in.ID, InputID: in.ID,
		Proactive: automated, AllowRelay: automated, Generation: in.Generation, ParentID: in.ParentID, SenderID: in.SenderID, Source: source, Initiator: u.ID, Destination: "thread", ChannelID: ch.ID, ThreadTS: conv.ThreadTS, Input: input, Original: in.Text, Version: a.Version, CoveredTS: in.TS, Gap: gap}
	r.ImageStatus = imageStatus
	if imageStatus != "" && imageStatus != "pending" && slack.Input(in.Text, a.BotUserID, nil) == "" {
		// There is no stand-alone question to put to the model.
		if err := s.db.Claim(ctx, r); err != nil {
			return err
		}
		notice := imageNotice(imageStatus)
		return s.settle(context.WithoutCancel(ctx), settlement{run: r, status: "failed", result: notice, posts: []store.IMOutbound{{Kind: "error", Text: notice}}})
	}
	claimed := false
	_, err = s.runner.StartIMRun(r.ID, sess.ID, a.AgentConfigID, sess.WorkspaceID, input, func() error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err := s.db.Claim(ctx, r); err != nil {
			return err
		}
		claimed = true
		return nil
	})
	if err != nil && claimed {
		return s.db.Unclaim(context.WithoutCancel(ctx), r)
	}
	if err == nil {
		s.changed(ctx, a.ID, sess.ID)
	}
	return err
}

func (s *Service) input(ctx context.Context, c *connection, a *store.IMAccount, in *store.IMInbound, conv *store.IMConversation, name, text string) (string, bool) {
	name = strings.Join(strings.Fields(name), " ")
	stamp := in.CreatedAt
	if seconds, _, ok := strings.Cut(in.TS, "."); ok {
		if n, err := strconv.ParseInt(seconds, 10, 64); err == nil {
			stamp = time.Unix(n, 0)
		}
	}
	body := fmt.Sprintf("[%s · %s]\n%s", name, stamp.UTC().Format("2006-01-02 15:04 UTC"), text)
	if in.ThreadTS == in.TS || (in.DM && conv.SeenTS != "") {
		return body, false
	}
	missing := "[Earlier Slack messages could not be retrieved.]\n" + body
	exclude, files, err := s.db.HistoryExclusions(ctx, a.ID, in.ChannelID, in.ThreadTS)
	if err != nil {
		return missing, true
	}
	history, err := c.client.History(ctx, slack.HistoryQuery{
		ChannelID: in.ChannelID, ThreadTS: in.ThreadTS, After: conv.SeenTS, Before: in.TS, Exclude: exclude, ExcludeFiles: files,
	})
	if err != nil {
		return missing, true
	}
	return historyPrefix(history) + body, false
}

func historyPrefix(history slack.History) string {
	var lines []string
	budget := 64 << 10
	for i := len(history.Messages) - 1; i >= 0; i-- {
		m := history.Messages[i]
		entry := fmt.Sprintf("<external source=\"slack\">[%s · %s] %s</external>\n", html.EscapeString(cmp.Or(m.UserID, m.BotID, "unknown")), m.TS, html.EscapeString(slack.Input(m.Text, "", m.Files)))
		if len(entry) > budget {
			history.Truncated = true
			break
		}
		budget -= len(entry)
		lines = append(lines, entry)
	}
	if history.Truncated {
		lines = append(lines, "[Older Slack messages omitted.]\n")
	}
	slices.Reverse(lines)
	return strings.Join(lines, "")
}

func (s *Service) control(ctx context.Context, a *store.IMAccount, in store.IMInbound) error {
	runs, err := s.db.OpenRuns(ctx, a.ID)
	if err != nil {
		return err
	}
	for _, r := range runs {
		if r.ChannelID != in.ChannelID || r.ThreadTS != in.ThreadTS || r.Destination != "thread" {
			continue
		}
		if in.EventType == "action" {
			if in.ActionID != slack.StopAction {
				continue
			}
			ok, err := s.db.MatchesStop(ctx, &r, &in)
			if err != nil {
				return err
			}
			if !ok {
				continue
			}
		} else {
			stamp := strings.TrimPrefix(in.TS, "stop:")
			sec, frac, _ := strings.Cut(stamp, ".")
			n, _ := strconv.ParseInt(sec, 10, 64)
			us, _ := strconv.ParseInt((frac + "000000")[:6], 10, 64)
			if time.Unix(n, us*1000).Before(r.CreatedAt) {
				continue
			}
		}
		s.stopRelay(ctx, r.ID)
		s.runner.CancelIMRun(ctx, r.ID)
		break
	}
	return s.db.Reject(ctx, in, "control handled", nil)
}

type threadState struct {
	channel, root, state, runID string
	at                          time.Time
}

func (s *Service) statuses(ctx context.Context, c *connection, a *store.IMAccount) error {
	open, err := s.db.OpenRuns(ctx, a.ID)
	if err != nil {
		return err
	}
	work, err := s.db.ThreadActivity(ctx, a.ID, a.Version)
	if err != nil {
		return err
	}
	// A blocked delivery suspends the queue behind it. A live run or its
	// approval takes precedence over queued work on the same thread.
	active := make(map[string]store.IMRun)
	for _, w := range work {
		key := w.ChannelID + "/" + w.ThreadTS
		if _, ok := active[key]; !ok || w.Blocked {
			r := store.IMRun{ChannelID: w.ChannelID, ThreadTS: w.ThreadTS, Status: "queued"}
			if w.Blocked {
				r.Status = "blocked"
			}
			active[key] = r
		}
	}
	for _, r := range open {
		if r.Withheld {
			s.runner.CancelIMRun(ctx, r.ID)
			continue
		}
		if r.Destination != "thread" || r.Source == "followup" {
			continue
		}
		if r.Source == "peer" && r.Status == "paused" {
			if g, err := s.db.Relay(ctx, a.TeamID, r.ChannelID, r.ThreadTS); err == nil && (g.Generation != r.Generation || g.Stopped) {
				s.runner.CancelIMRun(ctx, r.ID)
				continue
			}
		}
		active[r.ChannelID+"/"+r.ThreadTS] = r
	}
	for key, r := range active {
		state := "processing"
		if r.Status == "paused" || r.Status == "blocked" {
			state = "suspended"
		}
		prev := c.states[key]
		if prev.state == state && prev.runID == r.ID && time.Since(prev.at) < 45*time.Minute {
			continue
		}
		if a.Personal() {
			if _, _, err := authorize(ctx, c.client, a, r.ChannelID, a.PersonalUser()); err != nil {
				continue
			}
		}
		title := ""
		if r.Source == "slack" && r.Original != "" {
			// Only reuse the member's first line, already visible at the destination.
			// A title edited later on the workbench may contain private context.
			first, _, _ := strings.Cut(slack.Input(r.Original, a.BotUserID, nil), "\n")
			title = store.ClipName(first)
		}
		native, err := c.client.SetStatus(ctx, slack.Status{ChannelID: r.ChannelID, ThreadTS: r.ThreadTS, Title: title, State: state, InitiatorUserID: r.Initiator})
		if err != nil {
			logging.Ctx(ctx).Debug("Slack status unavailable", "run_id", r.ID)
		}
		if (!native || err != nil) && r.Status == "running" {
			if err := s.db.Notice(ctx, &store.IMOutbound{AccountID: a.ID, SessionID: r.SessionID, UserID: r.Initiator, ChannelID: r.ChannelID, ThreadTS: r.ThreadTS, RunID: r.ID, Pause: r.Pause, Kind: "stop", Text: "Working…", StopToken: store.NewTriggerSecret()}); err != nil {
				return err
			}
			s.Wake(a.ID)
		}
		c.states[key] = threadState{r.ChannelID, r.ThreadTS, state, r.ID, time.Now()}
	}
	for key, prev := range c.states {
		if _, ok := active[key]; ok {
			continue
		}
		if _, err := c.client.SetStatus(ctx, slack.Status{ChannelID: prev.channel, ThreadTS: prev.root, State: "active"}); err != nil {
			if e, ok := errors.AsType[*slack.Error](err); ok && e.Retryable {
				continue
			}
		}
		delete(c.states, key)
	}
	return nil
}
