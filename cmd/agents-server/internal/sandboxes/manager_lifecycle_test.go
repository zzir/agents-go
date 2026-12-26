package sandboxes

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zzir/agents-go/sandbox"
	e2bsb "github.com/zzir/agents-go/sandbox/e2b"
)

func e2bStopSpec(url string, gen int64, ref string) Spec {
	s := specGen("p", "", gen)
	s.Sandbox.Type = "e2b"
	s.Sandbox.Config = []byte(fmt.Sprintf(`{"api_url":%q,"api_key":"test","template_id":"base","domain":"example.test"}`, url))
	s.Workspace.InstanceRef = ref
	return s
}

func e2bStopAPI(t *testing.T, pauses *atomic.Int64) string {
	t.Helper()
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "POST /sandboxes":
			_, _ = io.WriteString(w, `{"sandboxID":"current"}`)
		case "POST /sandboxes/current/pause":
			pauses.Add(1)
			w.WriteHeader(http.StatusNoContent)
		case "GET /sandboxes/current":
			_, _ = io.WriteString(w, `{"domain":"example.test"}`)
		default:
			t.Errorf("unexpected call %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(api.Close)
	return api.URL
}

// The request read its workspace before the edit and waited for background commands.
func TestManagerStopFromOldSnapshot(t *testing.T) {
	for _, holders := range []int{0, 1, 2} {
		t.Run(fmt.Sprintf("holders=%d", holders), func(t *testing.T) {
			var pauses atomic.Int64
			url := e2bStopAPI(t, &pauses)
			m := NewManager()
			t.Cleanup(m.CloseAll)
			old := e2bStopSpec(url, 1, "")
			m.RetireWorkspace("p", 2)
			current := e2bStopSpec(url, 2, "current")
			var releases []func()
			for range max(holders, 1) {
				_, release, err := m.Acquire(current)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(release)
				releases = append(releases, release)
			}
			if holders == 0 {
				releases[0]()
			}
			if stopped, err := m.Stop(t.Context(), old); err != nil || stopped != (holders == 0) {
				t.Fatalf("Stop = %v, %v with %d holders", stopped, err, holders)
			}
			if holders == 1 {
				if stopped, err := m.Stop(t.Context(), current); err != nil || stopped {
					t.Fatalf("repeated Stop = %v, %v", stopped, err)
				}
			}
			for _, release := range releases[:holders] {
				if pauses.Load() != 0 {
					t.Fatal("paused while still held")
				}
				release()
			}
			if pauses.Load() != 1 {
				t.Fatalf("current instance paused %d times, want 1", pauses.Load())
			}
		})
	}
}

// The stored handle may change while the pending client is the only one left.
func TestManagerReloadsE2BBeforePause(t *testing.T) {
	var pauses atomic.Int64
	url := e2bStopAPI(t, &pauses)
	m := NewManager()
	t.Cleanup(m.CloseAll)
	snapshot := e2bStopSpec(url, 1, "old")
	current := snapshot
	var loadErr error
	m.SetWorkspaceLoader(func(_ context.Context, id string) (Spec, error) {
		if id != "p" {
			t.Fatalf("loaded workspace %q", id)
		}
		return current, loadErr
	})
	_, release, err := m.Acquire(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if stopped, err := m.Stop(t.Context(), snapshot); err != nil || stopped {
		t.Fatalf("Stop = %v, %v", stopped, err)
	}
	current = e2bStopSpec(url, 2, "current")
	m.RetireWorkspace("p", 2)
	release()
	if pauses.Load() != 1 {
		t.Fatal("missed the newly recorded instance")
	}
	loadErr = errors.New("workspace read failed")
	if stopped, err := m.Stop(t.Context(), snapshot); !errors.Is(err, loadErr) || stopped {
		t.Fatalf("failed reload reported Stop = %v, %v", stopped, err)
	}
	loadErr = nil
	if stopped, err := m.Stop(t.Context(), current); err != nil || !stopped || pauses.Load() != 2 {
		t.Fatalf("retry Stop = %v, %v, pauses = %d", stopped, err, pauses.Load())
	}
}

// Only the first workdir creation goes to the simulated data plane.
type workdirTransport struct{}

func (workdirTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.Scheme == "https" && strings.HasSuffix(r.URL.Host, ".example.test") && r.URL.Path == "/filesystem.Filesystem/MakeDir" {
		if r.Body != nil {
			_ = r.Body.Close()
		}
		return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Request: r, Body: http.NoBody}, nil
	}
	if r.URL.Hostname() == "127.0.0.1" {
		return http.DefaultTransport.RoundTrip(r)
	}
	return nil, fmt.Errorf("unexpected host %s", r.URL.Host)
}

// A status read can cache an empty client while another holder finishes provisioning.
func TestManagerLateClaimAfterEviction(t *testing.T) {
	for _, pending := range []bool{false, true} {
		t.Run(fmt.Sprintf("pending=%t", pending), func(t *testing.T) {
			var pauses atomic.Int64
			url := e2bStopAPI(t, &pauses)
			m := NewManager()
			t.Cleanup(m.CloseAll)
			before := e2bStopSpec(url, 1, "")
			current := e2bStopSpec(url, 1, "current")
			m.SetBuildOverride(func(spec Spec) (sandbox.Sandbox, error) {
				opts, err := e2bOptions(spec)
				if err != nil {
					return nil, err
				}
				opts.OnSandboxID = spec.SaveInstanceRef
				opts.HTTPClient = &http.Client{Transport: workdirTransport{}}
				return e2bsb.New(opts)
			})
			var claimed bool
			m.SetInstanceRefWriter(func(_ context.Context, id string, gen int64, prev, ref string) error {
				if id != "p" || gen != 1 || prev != "" || ref != "current" {
					t.Fatalf("unexpected claim %s %d %s -> %s", id, gen, prev, ref)
				}
				claimed = true
				return nil
			})
			original, release, err := m.Acquire(before)
			if err != nil {
				t.Fatal(err)
			}
			defer release()
			m.EvictWorkspace("p")
			if _, err = m.Status(t.Context(), before); err != nil {
				t.Fatal(err)
			}
			if pending {
				if ok, err := m.Stop(t.Context(), before); err != nil || ok {
					t.Fatalf("Stop = %v, %v", ok, err)
				}
			}
			if err = original.(sandbox.Lifecycle).Start(t.Context()); err != nil {
				t.Fatal(err)
			}
			if !claimed {
				t.Fatal("missing claim")
			}
			if id, _, err := m.Address(t.Context(), current); err != nil || id != "current" {
				t.Fatalf("Address = %q, %v", id, err)
			}
			if pauses.Load() != 0 {
				t.Fatal("early pause")
			}
			release()
			if !pending {
				if ok, err := m.Stop(t.Context(), current); err != nil || !ok {
					t.Fatalf("Stop = %v, %v", ok, err)
				}
			}
			if pauses.Load() != 1 {
				t.Fatalf("current instance paused %d times, want 1", pauses.Load())
			}
		})
	}
}

// A read limit edit preserves the Docker fingerprint. Hold the stop response until
// a successor has a chance to adopt the same container.
func TestManagerDockerRetireWaitsForClose(t *testing.T) {
	for _, idle := range []bool{false, true} {
		t.Run(fmt.Sprintf("idle=%t", idle), func(t *testing.T) {
			var running atomic.Bool
			var labels atomic.Value
			var stopCount atomic.Int64
			closing := make(chan struct{})
			finish := make(chan struct{})
			unblock := sync.OnceFunc(func() { close(finish) })
			api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				p := strings.TrimSuffix(r.URL.Path, "/")
				w.Header().Set("Content-Type", "application/json")
				switch {
				case strings.HasSuffix(p, "/_ping"):
					w.Header().Set("API-Version", "1.44")
				case strings.HasSuffix(p, "/images/img/json"):
					_, _ = fmt.Fprint(w, "{}")
				case strings.HasSuffix(p, "/containers/create"):
					if labels.Load() != nil {
						w.WriteHeader(http.StatusConflict)
						_, _ = io.WriteString(w, `{"message":"name taken"}`)
						return
					}
					var options struct{ Labels map[string]string }
					if err := json.NewDecoder(r.Body).Decode(&options); err != nil {
						t.Error(err)
					}
					labels.Store(options.Labels)
					w.WriteHeader(http.StatusCreated)
					_, _ = io.WriteString(w, `{"Id":"cid"}`)
				case strings.HasSuffix(p, "/containers/cid/archive"):
					w.WriteHeader(http.StatusNoContent)
				case strings.HasSuffix(p, "/containers/cid/start"):
					running.Store(true)
					w.WriteHeader(http.StatusNoContent)
				case strings.HasSuffix(p, "/containers/cid/stop"):
					if stopCount.Add(1) == 1 {
						close(closing)
						<-finish
					}
					running.Store(false)
					w.WriteHeader(http.StatusNoContent)
				case strings.HasSuffix(p, "/containers/agents-p/json"):
					_ = json.NewEncoder(w).Encode(map[string]any{
						"Id":     "cid",
						"Config": map[string]any{"Labels": labels.Load(), "Image": "img"},
						"State":  map[string]bool{"Running": running.Load()},
					})
				default:
					t.Errorf("unexpected call %s %s", r.Method, p)
					http.NotFound(w, r)
				}
			}))
			t.Cleanup(api.Close)
			m := NewManager()
			t.Cleanup(m.CloseAll)
			defer unblock()
			spec := testSpec("p")
			spec.Sandbox.Config = []byte(fmt.Sprintf(`{"image":"img","host":"tcp://%s"}`, api.Listener.Addr()))
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			old, release, err := m.Acquire(spec)
			if err != nil {
				t.Fatal(err)
			}
			if err = old.(sandbox.Lifecycle).Start(ctx); err != nil {
				t.Fatal(err)
			}
			if idle {
				release()
			} else {
				m.RetireWorkspace("p", 2)
			}
			done := make(chan struct{})
			go func() {
				defer close(done)
				if idle {
					m.RetireWorkspace("p", 2)
				} else {
					release()
				}
			}()
			select {
			case <-closing:
			case <-ctx.Done():
				t.Fatal("missing stop")
			}
			spec2 := specGen("p", "", 2)
			spec2.Sandbox.Config = []byte(fmt.Sprintf(`{"image":"img","host":"tcp://%s","max_read_file_bytes":30000}`, api.Listener.Addr()))
			adopted := make(chan error, 1)
			go func() {
				adopted <- m.EnsureRunning(ctx, spec2)
			}()
			select {
			case err = <-adopted:
				t.Fatalf("successor started during Docker Close, err = %v", err)
			case <-time.After(60 * time.Millisecond):
			}
			unblock()
			<-done
			if err = <-adopted; err != nil {
				t.Fatal(err)
			}
			if st, err := m.Status(ctx, spec2); err != nil || st != sandbox.StateRunning {
				t.Fatalf("status after handover = %s, %v", st, err)
			}
		})
	}
}
