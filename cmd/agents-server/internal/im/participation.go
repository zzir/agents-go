package im

import (
	"context"
	"errors"
	"time"

	"github.com/zzir/agents-go/cmd/agents-server/internal/im/participation"
	"github.com/zzir/agents-go/cmd/agents-server/internal/im/slack"
	"github.com/zzir/agents-go/cmd/agents-server/internal/logging"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
)

// A classifier must never stall socket acknowledgements, explicit requests,
// approvals or deliveries from unrelated threads.
func (s *Service) consider(ctx context.Context, c *connection, a *store.IMAccount, in *store.IMInbound) {
	ctx, cancel := context.WithCancel(ctx)
	if _, loaded := c.deciding.LoadOrStore(in.ID, cancel); loaded {
		cancel()
		return
	}
	select {
	case s.decisionSlots <- struct{}{}:
	default:
		cancel()
		c.deciding.Delete(in.ID)
		return
	}
	s.wg.Go(func() {
		defer cancel()
		err := participation.Decide(ctx, s.runner, c.client, a, in, s.proactivePaused)
		<-s.decisionSlots
		if e, ok := errors.AsType[*slack.Error](err); ok && e.Retryable {
			// Leave the candidate in the bounded queue without tying up a classifier.
			select {
			case <-ctx.Done():
			case <-time.After(min(max(e.RetryAfter, 5*time.Second), 5*time.Minute)):
			}
		}
		c.deciding.Delete(in.ID)
		if err == nil {
			s.Wake(a.ID)
		} else if ctx.Err() == nil {
			logging.Ctx(ctx).Debug("IM participation deferred", "inbound_id", in.ID)
		}
	})
}
