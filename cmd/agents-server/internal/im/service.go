// Package im connects Slack installations to the workbench's existing runner.
package im

import (
	"context"
	"errors"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/zzir/agents-go/cmd/agents-server/internal/bridge"
	"github.com/zzir/agents-go/cmd/agents-server/internal/im/audience"
	"github.com/zzir/agents-go/cmd/agents-server/internal/im/followup"
	"github.com/zzir/agents-go/cmd/agents-server/internal/im/participation"
	"github.com/zzir/agents-go/cmd/agents-server/internal/im/slack"
	"github.com/zzir/agents-go/cmd/agents-server/internal/logging"
	"github.com/zzir/agents-go/cmd/agents-server/internal/protocol"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
)

// Service supervises one connection and one ordered drain per enabled account.
type Service struct {
	OnAccountChanged  func(ownerID, accountID string)
	OnScheduleChanged func(context.Context, *store.IMSchedule)
	runner            *bridge.Runner
	db                *store.IMStore
	client            func(string, string) *slack.Client
	baseURL           string
	ctx               context.Context
	cancel            context.CancelFunc
	wg                sync.WaitGroup
	syncMu            sync.Mutex
	mu                sync.RWMutex
	accounts          map[string]*connection
	unsettled         map[string]*settlement
	imageSlots        chan struct{}
	decisionSlots     chan struct{}
	approvalWake      chan struct{}
}

type connection struct {
	account         store.IMAccount
	client          *slack.Client
	wake            chan struct{}
	cancel          context.CancelFunc
	status, problem string
	states          map[string]threadState
	reconcileAt     time.Time
	reconcileAfter  string
	deciding        sync.Map
}

// Attach connects the runner and the site-wide pause before recovery starts.
func Attach(r *bridge.Runner, baseURL string) *Service {
	u, err := url.Parse(baseURL)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		baseURL = ""
	}
	s := &Service{approvalWake: make(chan struct{}, 1), decisionSlots: make(chan struct{}, 4), imageSlots: make(chan struct{}, 2), runner: r, db: r.Deps.IM, baseURL: strings.TrimRight(baseURL, "/"), accounts: map[string]*connection{}, client: slack.New}
	r.IM = s
	r.Deps.Settings.OnIMPause = s.cancelWithheld
	return s
}

func (s *Service) cancelWithheld(ctx context.Context) {
	owners := make(map[string]bool)
	s.mu.RLock()
	for _, c := range s.accounts {
		owners[c.account.OwnerID] = true
		c.deciding.Range(func(_, value any) bool {
			value.(context.CancelFunc)()
			return true
		})
	}
	s.mu.RUnlock()
	// The pause also deleted proposals for already completed turns.
	if s.OnAccountChanged != nil {
		for owner := range owners {
			s.OnAccountChanged(owner, "")
		}
	}
	open, err := s.db.OpenRuns(ctx, "")
	if err != nil {
		logging.Ctx(ctx).Warn("listing withheld IM runs", "error", err)
	}
	for _, r := range open {
		if r.Withheld {
			s.runner.CancelIMRun(ctx, r.ID)
		}
	}
	s.runner.CancelIMTasks(ctx, "")
}

// Start restores interrupted deliveries before opening a socket.
func (s *Service) Start(ctx context.Context) error {
	s.ctx, s.cancel = context.WithCancel(ctx)
	if err := s.db.RecoverIM(ctx); err != nil {
		return err
	}
	if err := s.db.SweepIM(ctx, time.Now().Add(-7*24*time.Hour)); err != nil {
		return err
	}
	open, err := s.db.OpenRuns(ctx, "")
	if err != nil {
		return err
	}
	for i := range open {
		work, err := s.recoveryOutcome(ctx, &open[i])
		if err != nil {
			return err
		}
		if work.run != nil {
			_ = s.settle(ctx, work)
		}
	}
	s.wg.Go(s.approvalClock)
	s.wg.Go(func() {
		ticker := time.NewTicker(time.Hour)
		defer ticker.Stop()
		live := time.NewTicker(time.Minute)
		defer live.Stop()
		for {
			select {
			case <-s.ctx.Done():
				return
			case now := <-live.C:
				s.outbox().RecoverSends(s.ctx, now)
				s.recoverSettlements(s.ctx)
				if err := s.db.MarkWaiting(s.ctx, now); err != nil && s.ctx.Err() == nil {
					logging.Ctx(s.ctx).Warn("IM queue heartbeat deferred")
				}
			case now := <-ticker.C:
				if err := s.db.SweepIM(s.ctx, now.Add(-7*24*time.Hour)); err != nil && s.ctx.Err() == nil {
					logging.Ctx(s.ctx).Warn("IM retention cleanup deferred")
				}
			}
		}
	})
	rows, err := s.db.IMAccounts(ctx)
	if err != nil {
		return err
	}
	for _, a := range rows {
		if err := s.Sync(ctx, a.ID); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) wakeApprovalClock() {
	select {
	case s.approvalWake <- struct{}{}:
	default:
	}
}

// Reset on a committed pause. The minute scan also recovers a missed wake
// or a failed claim. An obsolete deadline only causes an extra read.
func (s *Service) approvalClock() {
	timer := time.NewTimer(time.Minute)
	defer timer.Stop()
	for s.ctx.Err() == nil {
		at, err := s.runner.ReapIMApprovals(s.ctx)
		if err != nil && s.ctx.Err() == nil {
			logging.Ctx(s.ctx).Warn("IM approval expiry deferred", "error", err)
		}
		wait := time.Minute
		if !at.IsZero() {
			wait = min(wait, time.Until(at))
		}
		timer.Reset(wait)
		select {
		case <-s.ctx.Done():
			return
		case <-s.approvalWake:
		case <-timer.C:
		}
	}
}

// Close stops input, waits for database writes, and leaves unconfirmed posts for recovery.
func (s *Service) Close() {
	s.syncMu.Lock()
	if s.cancel != nil {
		s.cancel()
	}
	s.syncMu.Unlock()
	s.wg.Wait()
}

// Status exposes only fixed diagnostic codes.
func (s *Service) Status(id string) (string, string) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if c := s.accounts[id]; c != nil {
		return c.status, c.problem
	}
	return "disabled", ""
}

func (s *Service) setStatus(c *connection, status, problem string) {
	s.mu.Lock()
	changed := s.accounts[c.account.ID] == c && (c.status != status || c.problem != problem)
	c.status, c.problem = status, problem
	s.mu.Unlock()
	if changed && s.OnAccountChanged != nil {
		s.OnAccountChanged(c.account.OwnerID, c.account.ID)
	}
}

// Sync fences old credentials and running work on every configuration change.
func (s *Service) Sync(ctx context.Context, id string) error {
	s.syncMu.Lock()
	defer s.syncMu.Unlock()
	if s.ctx == nil || s.ctx.Err() != nil {
		return nil
	}
	ctx = context.WithoutCancel(ctx)
	a, err := s.db.GetAccount(ctx, id)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return err
	}
	var owner string
	if a != nil {
		owner = a.OwnerID
	}
	s.mu.Lock()
	if old := s.accounts[id]; old != nil {
		owner = old.account.OwnerID
		old.cancel()
		delete(s.accounts, id)
	}
	s.mu.Unlock()
	if owner != "" && s.OnAccountChanged != nil {
		defer s.OnAccountChanged(owner, id)
	}
	if a == nil {
		return nil
	}
	runs, err := s.db.OpenRuns(ctx, id)
	if err != nil {
		return err
	}
	for _, r := range runs {
		if r.Withheld || !a.Enabled || r.Version != a.Version {
			s.runner.CancelIMRun(ctx, r.ID)
		}
	}
	s.runner.CancelIMTasks(ctx, id)
	if !a.Enabled {
		return nil
	}
	version := a.Version
	a, err = s.db.Credentials(ctx, id, version)
	if errors.Is(err, store.ErrNotFound) {
		return nil
	}
	if errors.Is(err, store.ErrIMAccess) {
		if err := s.db.DisableVersion(ctx, id, version); err != nil {
			return err
		}
		for _, run := range runs {
			if run.Version == version {
				s.runner.CancelIMRun(ctx, run.ID)
			}
		}
		s.runner.CancelIMTasks(ctx, id)
		return nil
	}
	if err != nil {
		return err
	}
	connCtx, cancel := context.WithCancel(s.ctx)
	client := s.client(a.BotToken, a.AppToken)
	a.BotToken, a.AppToken = "", ""
	c := &connection{account: *a, client: client, wake: make(chan struct{}, 1), cancel: cancel, status: "connecting", states: map[string]threadState{}}
	s.mu.Lock()
	s.accounts[id] = c
	s.mu.Unlock()
	s.wg.Go(func() { s.connect(connCtx, c) })
	return nil
}

// Wake requests a drain. Coalescing is safe because work is stored in the database.
func (s *Service) Wake(id string) {
	s.mu.RLock()
	c := s.accounts[id]
	s.mu.RUnlock()
	if c != nil {
		select {
		case c.wake <- struct{}{}:
		default:
		}
	}
}

// MemoryProposalsChanged refreshes the owner's review list and any posted cards.
func (s *Service) MemoryProposalsChanged(ownerID string) {
	s.mu.RLock()
	for _, c := range s.accounts {
		if c.account.OwnerID == ownerID && c.account.UnifiedApprovals {
			select {
			case c.wake <- struct{}{}:
			default:
			}
		}
	}
	s.mu.RUnlock()
	if s.OnAccountChanged != nil {
		s.OnAccountChanged(ownerID, "")
	}
}

func (s *Service) changed(ctx context.Context, id, sid string) {
	s.executionChanged(ctx, id, sid, "")
}

func (s *Service) executionChanged(ctx context.Context, id, sid, tickID string) {
	s.Wake(id)
	s.broadcastChanged(ctx, id, sid, tickID)
}

func (s *Service) broadcastChanged(ctx context.Context, id, sid, tickID string) {
	if sid == "" || s.runner.OnBroadcast == nil {
		return
	}
	broadcast := func(sessionID string) {
		if env, err := protocol.NewEnvelope(protocol.EventIMChanged, protocol.IMChanged{AccountID: id, SessionID: sessionID}); err == nil {
			s.runner.OnBroadcast(ctx, env, "", sessionID)
		}
	}
	broadcast(sid)
	if tickID == "" {
		return
	}
	// A channel post changes the receipt in the source thread too. The write
	// already committed, so a notification failure must never retry delivery.
	origin, err := s.db.ChannelFollowupSession(ctx, id, sid, tickID)
	if err != nil {
		logging.Ctx(ctx).Warn("Could not locate follow-up receipt", "schedule_run_id", tickID)
	} else if origin != "" {
		broadcast(origin)
	}
}

func (s *Service) connect(ctx context.Context, c *connection) {
	delay := time.Second
	for ctx.Err() == nil {
		var socket *slack.Socket
		err := s.db.ConnectionAccess(ctx, c.account.ID, c.account.Version)
		if errors.Is(err, store.ErrIMAccess) || errors.Is(err, store.ErrNotFound) {
			if err := s.db.DisableVersion(ctx, c.account.ID, c.account.Version); err == nil {
				s.setStatus(c, "error", "access_revoked")
				return
			}
		}
		if err == nil {
			socket, err = c.client.Connect(ctx)
		}
		if err == nil {
			a := c.account
			i := socket.Identity
			a.TeamID, a.AppID, a.BotID, a.BotUserID = i.TeamID, i.AppID, i.BotID, i.BotUserID
			if err = s.db.Verify(ctx, &a); err == nil {
				if _, err = s.db.CheckAccount(ctx, a.ID, a.Version); err == nil {
					delay = time.Second
					s.setStatus(c, "connected", "")
					err = s.serve(ctx, c, socket, &a)
				}
			}
			_ = socket.Close()
			if _, unique := store.UniqueViolation(err); unique || errors.Is(err, store.ErrIMAccess) || errors.Is(err, store.ErrNotFound) {
				s.setStatus(c, "error", "installation_or_access_mismatch")
				return
			}
		}
		code := "connection_interrupted"
		if e, ok := errors.AsType[*slack.Error](err); ok {
			code = e.Code
			if e.Terminal {
				s.setStatus(c, "error", code)
				return
			}
		}
		s.setStatus(c, "connecting", code)
		select {
		case <-ctx.Done():
			return
		case <-time.After(reconnectDelay(delay, err)):
		}
		delay = min(delay*2, time.Minute)
	}
}

func reconnectDelay(delay time.Duration, err error) time.Duration {
	if e, ok := errors.AsType[*slack.Error](err); ok {
		return max(delay, e.RetryAfter)
	}
	return delay
}

func (s *Service) serve(ctx context.Context, c *connection, socket *slack.Socket, a *store.IMAccount) error {
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	done := make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(5 * time.Second)
		defer ticker.Stop()
		for ctx.Err() == nil {
			if err := s.drain(ctx, c, a); err != nil {
				if e, ok := errors.AsType[*slack.Error](err); ok && e.Terminal {
					cancel(e)
					return
				}
				if errors.Is(err, store.ErrIMAccess) || errors.Is(err, store.ErrNotFound) {
					s.setStatus(c, "error", "access_revoked")
					// The role or agent may have changed outside the IM editor.
					if latest, e := s.db.GetAccount(ctx, a.ID); e == nil && (!latest.Enabled || latest.Version != a.Version) {
						_ = s.Sync(ctx, a.ID)
					}
					cancel(err)
					return
				}
				logging.Ctx(ctx).Warn("IM drain deferred", "account_id", a.ID)
			}
			select {
			case <-ctx.Done():
				return
			case <-c.wake:
			case <-ticker.C:
			}
		}
	}()
	err := socket.Serve(ctx, func(ctx context.Context, e slack.Event) error {
		return s.receive(ctx, a, e)
	})
	cancel(err)
	<-done
	return context.Cause(ctx)
}

func (s *Service) receive(ctx context.Context, a *store.IMAccount, e slack.Event) error {
	ts := e.TS
	if e.Type == "action" {
		ts = e.Type + ":" + e.EventID
	} else if e.Type != "message" {
		ts = e.Type + ":" + e.EventTS
	}
	in := &store.IMInbound{
		AccountID: a.ID, Version: a.Version, EventID: e.EventID, EventType: e.Type,
		BotID: e.BotID, BotUser: e.BotUser, BotAppID: e.BotAppID, UserID: e.UserID,
		ChannelID: e.ChannelID, ThreadTS: e.ThreadTS, TS: ts, DM: e.DM, Text: e.Text,
		ActionID: e.ActionID, ActionValue: e.ActionValue, MessageTS: e.MessageTS,
	}
	switch {
	case e.Ordinary:
		if !participation.Eligible(a, in) || s.proactivePaused(ctx) {
			return nil
		}
		if a.ResponseMode != "active" {
			eligible, err := s.db.MayFollowMention(ctx, in)
			if err != nil || !eligible {
				return err
			}
		}
		in.EventType = "candidate"
		in.Text = participation.MarkUnread(in.Text, e.Files)
	case e.Type == "message" && (e.BotID == "" && !a.AllowsMember(e.UserID) || !e.DM && !a.AllowsChannel(e.ChannelID)):
		// Keep the receipt for deduplication and refusals without storing denied content.
		in.Text = ""
	default:
		in.Files, in.ImageFileIDs = e.Files, e.ImageFileIDs
	}
	if err := s.db.Receive(ctx, in); err != nil {
		return err
	}
	s.Wake(a.ID)
	return nil
}

// CheckRun revalidates the original audience against the live Slack installation.
func (s *Service) CheckRun(ctx context.Context, r *store.IMRun) error {
	return s.checkAccess(ctx, r, nil)
}

func (s *Service) checkAccess(ctx context.Context, r *store.IMRun, post *store.IMOutbound) error {
	a, err := s.db.CheckAccount(ctx, r.AccountID, r.Version)
	if err != nil {
		return err
	}
	client := s.connected(a)
	if client == nil {
		return &slack.Error{Code: "disconnected", Retryable: true}
	}
	if r.Withheld || (r.Proactive && s.proactivePaused(ctx)) {
		return store.ErrIMAccess
	}
	if r.Source == "wake" && r.ParentID != "" {
		parent, err := s.db.GetRun(ctx, r.ParentID)
		if err != nil {
			return err
		}
		if parent.SessionID != r.SessionID || parent.AccountID != r.AccountID || parent.SessionGen != r.SessionGen {
			return store.ErrIMAccess
		}
		return s.CheckRun(ctx, parent)
	}
	if r.Source == "peer" {
		g, err := s.db.Relay(ctx, a, r.ChannelID, r.ThreadTS)
		if err != nil {
			return err
		}
		if !relayPermits(g, r, post) {
			return store.ErrIMAccess
		}
		parent, err := s.db.GetRun(ctx, r.ParentID)
		if err != nil {
			return err
		}
		b, err := s.db.CheckAccount(ctx, r.SenderID, parent.Version)
		if err != nil {
			return err
		}
		if !permitsPeer(b, a, r.ChannelID, r.Initiator) || parent.Initiator != r.Initiator || parent.Generation != r.Generation || parent.AccountID != b.ID {
			return store.ErrIMAccess
		}
		if s.connected(b) == nil {
			return &slack.Error{Code: "disconnected", Retryable: true}
		}
	}
	_, _, err = audience.Target(ctx, client, a, r.ChannelID, r.Initiator, r.Proactive)
	if e, ok := errors.AsType[*slack.Error](err); ok && !e.Retryable {
		return store.ErrIMAccess
	}
	if err == nil && (r.Source == "schedule" || r.Source == "followup") {
		return followup.CheckOrigin(ctx, s.db, client, a, r)
	}
	return err
}
