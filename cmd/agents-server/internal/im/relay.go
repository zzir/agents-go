package im

import (
	"context"
	"errors"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/zzir/agents-go/cmd/agents-server/internal/im/slack"
	"github.com/zzir/agents-go/cmd/agents-server/internal/settings"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
)

func (s *Service) relayLimit(ctx context.Context) int {
	return s.runner.Deps.SettingReader.Int(ctx, settings.KeyIMRelayLimit)
}

func (s *Service) connected(a *store.IMAccount) *slack.Client {
	s.mu.RLock()
	defer s.mu.RUnlock()
	c := s.accounts[a.ID]
	if c == nil || c.status != "connected" || c.account.Version != a.Version {
		return nil
	}
	return c.client
}

func permitsPeer(a, b *store.IMAccount, channel, user string) bool {
	return !a.Personal() && !b.Personal() && a.ID != b.ID && a.TeamID != "" && a.TeamID == b.TeamID && b.Enabled && b.Verified &&
		slices.Contains(b.Peers, a.ID) && (len(b.Channels) == 0 || slices.Contains(b.Channels, channel)) &&
		((user != "" && (b.Access == "members" || slices.Contains(b.Members, user))) || (user == "" && b.AllowScheduledPeers))
}

// Re-evaluate matches just before sending. Targets and the transition to
// sending are committed together so the incoming event may beat the receipt.
func (s *Service) postMentions(ctx context.Context, a *store.IMAccount, r *store.IMRun, p *store.IMOutbound) []string {
	p.Targets = nil
	if p.Kind != "reply" || p.Part != p.Parts || (!p.Root && r.Generation == "") || (r.Destination != "thread" && r.Destination != "root") || (r.Proactive && !r.AllowRelay) || !strings.Contains(r.Result, "@") {
		return nil
	}
	if p.Part > 1 {
		if file, err := s.db.HasFilePlan(ctx, r.ID); err != nil || file {
			return nil
		}
	}
	rows, err := s.db.IMAccounts(ctx)
	if err != nil {
		return nil
	}
	names := make([]string, 0, len(rows))
	for _, b := range rows {
		if b.TeamID == a.TeamID && a.ID != b.ID {
			names = append(names, b.Name)
		}
	}
	requested := slack.RequestedPeers(r.Result, names)
	if len(requested) == 0 {
		return nil
	}
	g := &store.IMRelay{}
	if !p.Root {
		g, err = s.db.Relay(ctx, a.TeamID, p.ChannelID, p.ThreadTS)
		if err != nil {
			return nil
		}
	}
	left := s.relayLimit(ctx) - g.Hops
	var ids []string
	for _, name := range requested {
		if left <= len(ids) || g.Stopped || g.Generation != r.Generation {
			break
		}
		for _, b := range rows {
			if b.Name != name || !permitsPeer(a, &b, p.ChannelID, r.Initiator) {
				continue
			}
			client := s.connected(&b)
			if client == nil {
				continue
			}
			if _, err := s.db.CheckAccount(ctx, b.ID, b.Version); err != nil {
				continue
			}
			if ch, _, err := authorizedTarget(ctx, client, &b, p.ChannelID, r.Initiator, r.Proactive); err != nil || ch.DM {
				continue
			}
			p.Targets = append(p.Targets, b.ID)
			ids = append(ids, b.BotUserID)
		}
	}
	if len(ids) < len(requested) && utf8.RuneCountInString(p.Text) < 11900 {
		p.Text += "\n\nSome assistants could not be notified. Check access and the thread’s relay limit."
	}
	return ids
}

func (s *Service) bindPeer(ctx context.Context, a *store.IMAccount, in *store.IMInbound) (string, error) {
	if in.DM || len(a.Peers) == 0 {
		return "", store.ErrIMRelay
	}
	rows, err := s.db.IMAccounts(ctx)
	if err != nil {
		return "", err
	}
	for _, b := range rows {
		if b.TeamID != a.TeamID || b.BotID != in.BotID || !slices.Contains(a.Peers, b.ID) ||
			(in.BotAppID != "" && b.AppID != in.BotAppID) || (in.BotUser != "" && b.BotUserID != in.BotUser) {
			continue
		}
		p, err := s.db.PeerPost(ctx, b.ID, in)
		if err != nil {
			return "", err
		}
		parent, err := s.db.GetRun(ctx, p.RunID)
		if err != nil {
			return "", err
		}
		if (parent.Initiator == "" && (!parent.Proactive || !parent.AllowRelay || !a.AllowScheduledPeers)) || parent.Version != b.Version || !permitsPeer(&b, a, p.ChannelID, parent.Initiator) || parent.Status != "completed" || parent.Generation == "" {
			return "", store.ErrIMRelay
		}
		if err := s.checkRun(ctx, parent); err != nil {
			return "", err
		}
		g, err := s.db.Relay(ctx, a.TeamID, in.ChannelID, in.ThreadTS)
		if err != nil {
			return "", err
		}
		limit := s.relayLimit(ctx)
		if limit == 0 || g.Generation != parent.Generation || g.Stopped {
			return "", store.ErrIMRelay
		}
		in.UserID, in.SenderID, in.ParentID, in.Generation, in.RelayLimit = parent.Initiator, b.ID, parent.ID, parent.Generation, limit
		in.Text = strings.Join(slack.Split(parent.Result), "\n")
		return b.Name, nil
	}
	return "", store.ErrIMRelay
}

// Only the run that stopped this generation may acknowledge it. Never
// re-open execution, child wakes or ordinary replies after a stop.
func relayPermits(g *store.IMRelay, r *store.IMRun, p *store.IMOutbound) bool {
	if g.Generation == "" || g.Generation != r.Generation {
		return false
	}
	if !g.Stopped {
		return true
	}
	return p != nil && p.Kind == "stopped" && p.Text == "Stopped." && p.File == nil &&
		r.Status == "cancelled" && g.StopRunID == r.ID && p.RunID == r.ID &&
		p.ChannelID == r.ChannelID && p.ThreadTS == r.ThreadTS && p.UserID == r.Initiator
}

func (s *Service) stopRelay(ctx context.Context, runID string) {
	r, err := s.db.GetRun(ctx, runID)
	if err != nil || r.Destination != "thread" || r.Generation == "" || (r.Status != "running" && r.Status != "paused") {
		return
	}
	peers, err := s.db.StopRelay(ctx, r)
	if err != nil {
		return
	}
	for _, peer := range peers {
		s.runner.CancelIMRun(ctx, peer.ID)
	}
}

func (s *Service) relayDenied(ctx context.Context, in *store.IMInbound, err error) error {
	if errors.Is(err, store.ErrIMRelay) || errors.Is(err, store.ErrIMAccess) || errors.Is(err, store.ErrNotFound) {
		return s.db.Reject(ctx, *in, "relay unavailable", nil)
	}
	return err
}

func (s *Service) retireStops(ctx context.Context, client *slack.Client, a *store.IMAccount) {
	posts, err := s.db.StaleStops(ctx, a.ID)
	if err != nil {
		return
	}
	for _, p := range posts {
		if a.Personal() {
			if _, _, err := authorize(ctx, client, a, p.ChannelID, p.UserID); err != nil {
				continue
			}
		}
		if err := client.Update(ctx, p.ChannelID, p.PostedTS, "This step has ended."); err == nil {
			_ = s.db.RetireStop(ctx, p)
		}
	}
}
