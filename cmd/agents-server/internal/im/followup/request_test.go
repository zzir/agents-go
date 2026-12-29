package followup

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/zzir/agents-go/cmd/agents-server/internal/im/slack"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
)

func TestCheckRequesterDistinguishesLostAccessFromRetry(t *testing.T) {
	for _, code := range []string{"channel_not_found", "ratelimited"} {
		t.Run(code, func(t *testing.T) {
			api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/api/conversations.info" {
					t.Errorf("unexpected check %s", r.URL.Path)
				}
				_, _ = fmt.Fprintf(w, "{\"ok\":false,\"error\":%q}", code)
			}))
			defer api.Close()
			client := slack.NewTestClient("bot", "app", api.URL)
			err := CheckRequester(t.Context(), client, &store.IMAccount{}, "C1", "U1")
			if code == "channel_not_found" {
				if !errors.Is(err, store.ErrIMAccess) {
					t.Fatal("expected access loss", err)
				}
			} else if e, ok := errors.AsType[*slack.Error](err); !ok || !e.Retryable {
				t.Fatal("expected temporary failure", err)
			}
		})
	}
}
