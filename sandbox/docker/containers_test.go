package docker

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// fakeDaemon fails inspect of "unknown", volume removal and stop with the
// same message so callers must distinguish errors by status.
func fakeDaemon(t *testing.T, errorStatus int) (host string, acted *[]string) {
	t.Helper()
	var mu sync.Mutex
	var actions []string
	record := func(s string) {
		mu.Lock()
		defer mu.Unlock()
		actions = append(actions, s)
	}
	inspect := func(w http.ResponseWriter, id string, labels map[string]string) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"Id":     id,
			"Config": map[string]any{"Labels": labels},
		})
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := strings.TrimSuffix(r.URL.Path, "/")
		switch {
		case strings.HasSuffix(p, "/_ping"):
			w.Header().Set("API-Version", "1.44")
			w.WriteHeader(http.StatusOK)
		case strings.HasSuffix(p, "/containers/ours/json"):
			inspect(w, "ours-id", map[string]string{fingerprintLabel: "fp"})
		case strings.HasSuffix(p, "/containers/foreign/json"):
			inspect(w, "foreign-id", map[string]string{})
		case strings.HasSuffix(p, "/containers/unknown/json"), strings.HasSuffix(p, "/volumes/agents-test"):
			http.Error(w, "daemon error", errorStatus)
		case strings.HasSuffix(p, "/stop"):
			parts := strings.Split(p, "/")
			record("stop " + parts[len(parts)-2])
			http.Error(w, "daemon error", errorStatus)
		case r.Method == http.MethodDelete:
			parts := strings.Split(p, "/")
			record("remove " + parts[len(parts)-1])
			w.WriteHeader(http.StatusNoContent)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return "tcp://" + srv.Listener.Addr().String(), &actions
}

// Remove refuses a foreign holder of the name, and acts on the INSPECTED id —
// never the name, which a remove+recreate race could hand to a foreign
// container between the check and the act.
func TestRemoveManagedVerifiesOwnershipAndActsByID(t *testing.T) {
	host, acted := fakeDaemon(t, http.StatusNotFound)
	ctx := context.Background()
	opts := Options{Host: host}

	if err := RemoveManaged(ctx, opts, "foreign"); err == nil || !strings.Contains(err.Error(), "not created by this package") {
		t.Fatalf("remove of a foreign container = %v, want an ownership refusal", err)
	}
	if len(*acted) != 0 {
		t.Fatalf("refused action still reached the daemon: %v", *acted)
	}

	if err := RemoveManaged(ctx, opts, "ours"); err != nil {
		t.Fatal(err)
	}
	if len(*acted) != 1 || (*acted)[0] != "remove ours-id" {
		t.Fatalf("actions = %v, want [remove ours-id] (by id, not name)", *acted)
	}
}

func TestManagedNotFoundHandling(t *testing.T) {
	for _, status := range []int{http.StatusNotFound, http.StatusInternalServerError} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			host, acted := fakeDaemon(t, status)
			opts := Options{Host: host, Image: "img", Persistent: true, ContainerName: "ours"}
			ctx := t.Context()
			missing := status == http.StatusNotFound
			if err := RemoveManaged(ctx, opts, "unknown"); err == nil || errors.Is(err, ErrContainerNotFound) != missing {
				t.Errorf("RemoveManaged = %v, want ErrContainerNotFound match %v", err, missing)
			}
			if err := RemoveManagedVolume(ctx, opts, "agents-test"); err == nil || errors.Is(err, ErrVolumeNotFound) != missing {
				t.Errorf("RemoveManagedVolume = %v, want ErrVolumeNotFound match %v", err, missing)
			}

			sb, err := New(opts)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = sb.Close() })
			if err := sb.Stop(ctx); (err == nil) != missing {
				t.Errorf("Stop = %v, want success %v", err, missing)
			}
			if len(*acted) != 1 || (*acted)[0] != "stop ours-id" {
				t.Errorf("actions = %v, want [stop ours-id]", *acted)
			}
		})
	}
}
