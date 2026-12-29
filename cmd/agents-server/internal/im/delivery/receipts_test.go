package delivery

import (
	"context"
	"testing"
	"time"

	"github.com/zzir/agents-go/cmd/agents-server/internal/im/slack"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
)

func TestIMDeliveryErrors(t *testing.T) {
	for _, tc := range []struct {
		err  error
		n    int
		want string
		wait time.Duration
	}{
		{nil, 1, "posted", 0},
		{context.DeadlineExceeded, 1, "unknown", 0},
		{&slack.Error{Unknown: true, Retryable: true}, 1, "unknown", 0},
		{&slack.Error{Retryable: true, RetryAfter: time.Minute}, 1, "pending", time.Minute},
		{&slack.Error{Retryable: true}, 5, "pending", 32 * time.Second},
		{&slack.Error{Retryable: true}, 6, "failed", 0},
	} {
		status, _, delay := deliveryResult(tc.err, tc.n)
		if status != tc.want || delay != tc.wait {
			t.Errorf("attempt %d with %v: got %s, %s", tc.n, tc.err, status, delay)
		}
	}
}

func TestReceiptRequiresPinnedAuthor(t *testing.T) {
	a := &store.IMAccount{BotID: "B", AppID: "A", BotUserID: "U"}
	h := slack.History{Messages: []slack.Message{
		{TS: "1", Ref: "post", AppID: "other", BotID: "B"},
		{TS: "2", Ref: "post", AppID: "A", BotID: "other"},
		{TS: "3", Ref: "post", AppID: "A", BotID: "B", UserID: "other"},
		{TS: "4", Ref: "other", AppID: "A", BotID: "B", Text: "same text"},
	}}
	if got := matchedReceipt(a, "post", h); got != "" {
		t.Fatal(got)
	}
	h.Messages = append(h.Messages, slack.Message{TS: "5", Ref: "post", AppID: "A", BotID: "B"})
	if got := matchedReceipt(a, "post", h); got != "5" {
		t.Fatal(got)
	}
}
