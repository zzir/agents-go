package sandboxes

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
	"github.com/zzir/agents-go/sandbox"
)

// testSpec is an in-memory build spec for manager tests: the manager reads
// the ids and the workspace's runtime generation, and the build override
// usually ignores the rest.
func testSpec(workspaceID string) Spec {
	return specGen(workspaceID, "", 1)
}

// specGen is testSpec with an explicit environment and runtime generation —
// what a workspace edit produces.
func specGen(workspaceID, env string, gen int64) Spec {
	return Spec{
		Sandbox:   &store.Sandbox{ID: "sb", Name: "local", Type: "docker", Config: []byte(`{"image":"i"}`)},
		Workspace: &store.Workspace{ID: workspaceID, OwnerID: "owner-1", SandboxID: "sb", Name: workspaceID, Env: env, RuntimeGen: gen},
	}
}

func TestManagerLosingInstanceClaimRollsBackAndReloads(t *testing.T) {
	var killed atomic.Bool
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "POST /sandboxes/old/connect":
			http.NotFound(w, r)
		case "POST /sandboxes":
			_, _ = w.Write([]byte(`{"sandboxID":"late"}`))
		case "DELETE /sandboxes/late":
			killed.Store(true)
			w.WriteHeader(http.StatusNoContent)
		case "GET /sandboxes/winner":
			_, _ = w.Write([]byte(`{"state":"paused"}`))
		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer api.Close()
	m := NewManager()
	defer m.CloseAll()
	spec := specGen("p", "", 7)
	spec.Sandbox.Type = "e2b"
	spec.Sandbox.Config = []byte(`{"api_url":"` + api.URL + `","api_key":"test","template_id":"base"}`)
	spec.Workspace.InstanceRef = "old"
	m.SetInstanceRefWriter(func(_ context.Context, id string, gen int64, previous, ref string) error {
		if id != "p" || gen != 7 || previous != "old" || ref != "late" {
			t.Errorf("unexpected claim: %s %d %s -> %s", id, gen, previous, ref)
		}
		return store.ErrRevisionConflict
	})
	if err := m.EnsureRunning(t.Context(), spec); !errors.Is(err, store.ErrRevisionConflict) || !killed.Load() {
		t.Fatalf("losing claim: err=%v killed=%v", err, killed.Load())
	}
	spec.Workspace.InstanceRef = "winner"
	if state, err := m.Status(t.Context(), spec); err != nil || state != sandbox.StateStopped {
		t.Fatalf("reloaded state = %v, %v; want winner's paused state", state, err)
	}
}

func TestManagerDeferredStopUsesCurrentE2BInstance(t *testing.T) {
	var pauses atomic.Int64
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/sandboxes/current/pause" {
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
			return
		}
		pauses.Add(1)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer api.Close()
	m := NewManager()
	defer m.CloseAll()
	spec := testSpec("p")
	spec.Sandbox.Type = "e2b"
	spec.Sandbox.Config = []byte(`{"api_url":"` + api.URL + `","api_key":"test","template_id":"base"}`)
	_, release, err := m.Acquire(spec)
	if err != nil {
		t.Fatal(err)
	}
	defer release()

	// The older holder never knew the ID claimed by the next generation.
	m.RetireWorkspace("p", 2)
	spec.Workspace.RuntimeGen = 2
	spec.Workspace.InstanceRef = "current"
	for range 2 {
		if stopped, err := m.Stop(t.Context(), spec); err != nil || stopped || pauses.Load() != 0 {
			t.Fatalf("Stop = %v, %v; pauses = %d, want deferred", stopped, err, pauses.Load())
		}
	}
	release()
	if pauses.Load() != 1 {
		t.Fatalf("pauses after release = %d, want 1 on the current instance", pauses.Load())
	}
}

// One live instance per workspace: sessions bound to different workspaces must
// not share a sandbox, while the same workspace keeps hitting the cache.
// RemoveWorkspace tears down every generation of the id.
func TestSandboxManagerKeysByWorkspace(t *testing.T) {
	m := NewManager()

	a1, r1, err := m.Acquire(testSpec("p1"))
	if err != nil {
		t.Fatalf("p1: %v", err)
	}
	defer r1()
	a2, r2, err := m.Acquire(testSpec("p2"))
	if err != nil {
		t.Fatalf("p2: %v", err)
	}
	defer r2()
	if a1 == a2 {
		t.Fatal("different workspaces share one sandbox instance")
	}
	again, r3, err := m.Acquire(testSpec("p1"))
	if err != nil {
		t.Fatalf("p1 again: %v", err)
	}
	defer r3()
	if again != a1 {
		t.Fatal("the same workspace was not served from the cache")
	}

	m.RemoveWorkspace("p1")
	m.mu.Lock()
	_, left := m.instances[sandboxKey{workspaceID: "p1", gen: 1}]
	m.mu.Unlock()
	if left {
		t.Fatal("RemoveWorkspace left the workspace cached")
	}
}

// An eviction with holders remaining defers the close to the LAST release —
// a run mid-flight or an open terminal keeps its instance alive — and nothing
// acquired after the eviction shares the doomed instance.
func TestSandboxManagerEvictionDefersToHolders(t *testing.T) {
	m := NewManager()

	inst1, rel1, err := m.acquire(testSpec("wd"))
	if err != nil {
		t.Fatal(err)
	}
	_, rel2, err := m.acquire(testSpec("wd"))
	if err != nil {
		t.Fatal(err)
	}

	m.EvictWorkspace("wd")
	m.mu.Lock()
	_, doomed := m.draining[inst1]
	refs := inst1.refs
	m.mu.Unlock()
	if !doomed || refs != 2 {
		t.Fatalf("after eviction with holders: doomed=%v refs=%d, want doomed with 2 refs", doomed, refs)
	}

	// A fresh acquire builds a NEW instance — the doomed one is out of the cache.
	inst2, rel3, err := m.acquire(testSpec("wd"))
	if err != nil {
		t.Fatal(err)
	}
	defer rel3()
	if inst2 == inst1 {
		t.Fatal("acquire after eviction returned the doomed instance")
	}

	// Releases are idempotent, and the last one closes the doomed instance.
	rel1()
	rel1()
	m.mu.Lock()
	refs = inst1.refs
	m.mu.Unlock()
	if refs != 1 {
		t.Fatalf("refs after double release = %d, want 1 — release must be once-guarded", refs)
	}
	rel2()
	m.mu.Lock()
	refs = inst1.refs
	m.mu.Unlock()
	if refs != 0 {
		t.Fatalf("refs after all releases = %d, want 0", refs)
	}
}

// An idle instance (no holders) closes immediately on eviction, and releasing
// an instance that is not doomed keeps it cached for the next acquire.
func TestSandboxManagerIdleEvictionAndReuse(t *testing.T) {
	m := NewManager()

	inst, rel, err := m.acquire(testSpec("wd"))
	if err != nil {
		t.Fatal(err)
	}
	rel()

	// Not doomed: the released instance stays cached and is reused.
	inst2, rel2, err := m.acquire(testSpec("wd"))
	if err != nil {
		t.Fatal(err)
	}
	if inst2 != inst {
		t.Fatal("released (but not evicted) instance was not reused")
	}
	rel2()

	m.EvictWorkspace("wd")
	m.mu.Lock()
	left := len(m.instances)
	m.mu.Unlock()
	if left != 0 {
		t.Fatalf("idle eviction left %d instances, want 0", left)
	}
}

// Concurrent acquires of one key share one build: every caller gets the same
// instance (the placeholder's ready gate synchronizes them), and the refcount
// equals the callers.
func TestSandboxManagerConcurrentAcquireSharesOneBuild(t *testing.T) {
	m := NewManager()

	const n = 8
	insts := make([]*sandboxInstance, n)
	releases := make([]func(), n)
	var wg sync.WaitGroup
	for i := range n {
		wg.Go(func() {
			inst, rel, err := m.acquire(testSpec("wd"))
			if err != nil {
				t.Error(err)
				return
			}
			insts[i], releases[i] = inst, rel
		})
	}
	wg.Wait()
	for i := 1; i < n; i++ {
		if insts[i] != insts[0] {
			t.Fatalf("acquire %d built a second instance for one key", i)
		}
	}
	m.mu.Lock()
	refs := insts[0].refs
	m.mu.Unlock()
	if refs != n {
		t.Fatalf("refs = %d, want %d", refs, n)
	}
	for _, rel := range releases {
		rel()
	}
}

// A failed build must not poison its key: the placeholder leaves the cache
// with the error, and the next acquire dials fresh. (The failing sandbox here
// has no image — refused before any daemon contact.)
func TestSandboxManagerFailedBuildRetries(t *testing.T) {
	m := NewManager()
	bad := testSpec("p")
	bad.Sandbox = &store.Sandbox{ID: "sb", Name: "empty", Type: "docker", Config: []byte(`{}`)}
	if _, _, err := m.acquire(bad); err == nil {
		t.Fatal("imageless docker build succeeded")
	}
	m.mu.Lock()
	left := len(m.instances)
	m.mu.Unlock()
	if left != 0 {
		t.Fatalf("failed build left %d placeholders cached", left)
	}
	// Same key, now-valid template: the retry builds.
	inst, rel, err := m.acquire(testSpec("p"))
	if err != nil {
		t.Fatalf("retry after a failed build: %v", err)
	}
	defer rel()
	if inst.sb == nil {
		t.Fatal("retry returned a sandbox-less instance")
	}
}

// closeCountingSandbox records Close calls; everything else panics loudly via
// the embedded nil interface (the manager races never touch it).
type closeCountingSandbox struct {
	sandbox.Sandbox
	closes atomic.Int64
}

func (c *closeCountingSandbox) Close() error { c.closes.Add(1); return nil }

// gatedManager returns a manager whose builds block until the returned gate
// closes, handing each acquire its own countable sandbox.
func gatedManager(t *testing.T) (*Manager, chan struct{}, *closeCountingSandbox) {
	t.Helper()
	m := NewManager()
	gate := make(chan struct{})
	sb := &closeCountingSandbox{}
	m.buildOverride = func(Spec) (sandbox.Sandbox, error) {
		<-gate
		return sb, nil
	}
	return m, gate, sb
}

// A content change while an old-generation build is dialing: the fence dooms
// the instance the moment its build lands — the run that started on it
// finishes and releases, then it closes. It never re-enters the cache for new
// runs. Every content change reaches the manager this way, whether it was the
// workspace's own environment, its template or its target (decisions §5.33).
func TestSandboxManagerRetireFencesInFlightBuilds(t *testing.T) {
	m, gate, sb := gatedManager(t)

	done := make(chan struct{})
	var rel func()
	go func() {
		defer close(done)
		_, r, err := m.acquire(testSpec("p"))
		if err != nil {
			t.Error(err)
			return
		}
		rel = r
	}()

	// The update lands mid-dial: generations below 2 are retired.
	m.RetireWorkspace("p", 2)
	close(gate)
	<-done

	m.mu.Lock()
	left := len(m.instances)
	m.mu.Unlock()
	if left != 0 {
		t.Fatalf("a retired-generation build re-entered the cache (%d instances)", left)
	}
	if sb.closes.Load() != 0 {
		t.Fatal("the instance closed while its holder was still using it")
	}
	rel()
	if sb.closes.Load() != 1 {
		t.Fatalf("closes = %d after the last release, want 1", sb.closes.Load())
	}
}

// CloseAll while a build is dialing: the placeholder is doomed, and the
// builder's freshly dialed resource is closed by the last release rather than
// leaked with no owner.
func TestSandboxManagerCloseAllDuringBuild(t *testing.T) {
	m, gate, sb := gatedManager(t)

	done := make(chan struct{})
	var rel func()
	go func() {
		defer close(done)
		_, r, err := m.acquire(testSpec("p"))
		if err != nil {
			t.Error(err)
			return
		}
		rel = r
	}()

	// Let the acquire install its placeholder before shutting down.
	for {
		m.mu.Lock()
		n := len(m.instances)
		m.mu.Unlock()
		if n == 1 {
			break
		}
		time.Sleep(time.Millisecond)
	}
	m.CloseAll()
	close(gate)
	<-done

	rel()
	if sb.closes.Load() != 1 {
		t.Fatalf("closes = %d after shutdown + release, want 1 — the dialed resource leaked", sb.closes.Load())
	}
	// The latch refuses new acquires.
	if _, _, err := m.acquire(testSpec("p")); err == nil {
		t.Fatal("acquire succeeded on a closed manager")
	}
}

// A rename bumps the row revision but not the runtime generation, and the
// cache keys on the generation: the renamed workspace keeps sharing the live
// instance, and nothing retires it over a display-name edit.
func TestSandboxManagerRenameSharesInstance(t *testing.T) {
	m := NewManager()
	sb := &closeCountingSandbox{}
	builds := 0
	m.buildOverride = func(Spec) (sandbox.Sandbox, error) {
		builds++
		return sb, nil
	}

	v1 := testSpec("p")
	v1.Workspace.Revision = 1
	_, rel1, err := m.Acquire(v1)
	if err != nil {
		t.Fatal(err)
	}
	renamed := testSpec("p")
	renamed.Workspace.Name, renamed.Workspace.Revision = "new", 2
	_, rel2, err := m.Acquire(renamed)
	if err != nil {
		t.Fatal(err)
	}
	if builds != 1 {
		t.Fatalf("builds = %d across a rename, want the one shared instance", builds)
	}
	rel1()
	rel2()
	if got := sb.closes.Load(); got != 0 {
		t.Fatalf("closes = %d, want 0 — a rename must not retire the instance", got)
	}

	// A CONTENT change moves the generation and does key a fresh instance.
	_, rel3, err := m.Acquire(specGen("p", "", 2))
	if err != nil {
		t.Fatal(err)
	}
	defer rel3()
	if builds != 2 {
		t.Fatalf("builds = %d after a content change, want 2", builds)
	}
}

// A delete landing between a caller's read and its acquire: the tombstone
// dooms the late build instead of letting it enter the cache as an instance
// of a deleted workspace that nothing would ever retire.
func TestSandboxManagerRemoveFencesLateAcquires(t *testing.T) {
	m, gate, sb := gatedManager(t)

	done := make(chan struct{})
	var rel func()
	go func() {
		defer close(done)
		_, r, err := m.acquire(testSpec("p"))
		if err != nil {
			t.Error(err)
			return
		}
		rel = r
	}()

	// The DELETE lands mid-dial: the id is gone for good.
	m.RemoveWorkspace("p")
	close(gate)
	<-done

	m.mu.Lock()
	left := len(m.instances)
	m.mu.Unlock()
	if left != 0 {
		t.Fatalf("a deleted workspace's build re-entered the cache (%d instances)", left)
	}
	if sb.closes.Load() != 0 {
		t.Fatal("the instance closed while its holder was still using it")
	}
	rel()
	if sb.closes.Load() != 1 {
		t.Fatalf("closes = %d after the last release, want 1", sb.closes.Load())
	}
}

// The idle-stop: the release that drops the last reference arms a timer that
// evicts and closes the instance; a new acquire before it fires disarms it.
func TestSandboxManagerIdleStop(t *testing.T) {
	m := NewManager()
	m.SetIdleTimeout(func() time.Duration { return 20 * time.Millisecond })
	closed := &closeCountingSandbox{}
	m.buildOverride = func(Spec) (sandbox.Sandbox, error) { return closed, nil }

	inst, rel, err := m.acquire(testSpec("p"))
	if err != nil {
		t.Fatal(err)
	}
	// Re-acquire inside the idle window disarms the timer.
	rel()
	_, rel2, err := m.acquire(testSpec("p"))
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(40 * time.Millisecond)
	m.mu.Lock()
	still := m.instances[inst.key] == inst
	m.mu.Unlock()
	if !still {
		t.Fatal("held instance was idle-stopped")
	}

	// The final release arms it; the fire evicts and closes.
	rel2()
	deadline := time.Now().Add(2 * time.Second)
	for {
		m.mu.Lock()
		gone := len(m.instances) == 0
		m.mu.Unlock()
		if gone {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("idle instance never evicted")
		}
		time.Sleep(5 * time.Millisecond)
	}
	if closed.closes.Load() != 1 {
		t.Fatalf("closes = %d, want 1", closed.closes.Load())
	}
}

// blockingCloseSandbox holds Close open until released — the idle-expiry
// window an acquire must wait out instead of adopting a stopping container.
type blockingCloseSandbox struct {
	sandbox.Sandbox
	closing chan struct{} // closed when Close was entered
	release chan struct{} // Close returns when this closes
	closes  atomic.Int64
}

func (b *blockingCloseSandbox) Close() error {
	close(b.closing)
	<-b.release
	b.closes.Add(1)
	return nil
}

// An acquire racing the idle expiry waits until the stop finished and then
// takes the key fresh — it must never join the stopping instance.
func TestSandboxManagerAcquireWaitsOutIdleExpiry(t *testing.T) {
	m := NewManager()
	m.SetIdleTimeout(func() time.Duration { return 5 * time.Millisecond })
	blocking := &blockingCloseSandbox{closing: make(chan struct{}), release: make(chan struct{})}
	fresh := &closeCountingSandbox{}
	first := true
	m.buildOverride = func(Spec) (sandbox.Sandbox, error) {
		if first {
			first = false
			return blocking, nil
		}
		return fresh, nil
	}

	old, rel, err := m.acquire(testSpec("p"))
	if err != nil {
		t.Fatal(err)
	}
	rel() // arms the idle timer
	<-blocking.closing

	// The expiry is now mid-stop. A concurrent acquire must block on gone.
	got := make(chan *sandboxInstance, 1)
	go func() {
		inst, r, err := m.acquire(testSpec("p"))
		if err != nil {
			t.Error(err)
			got <- nil
			return
		}
		defer r()
		got <- inst
	}()
	select {
	case <-got:
		t.Fatal("acquire returned while the idle stop was still in flight")
	case <-time.After(50 * time.Millisecond):
	}

	close(blocking.release)
	select {
	case inst := <-got:
		if inst == nil || inst == old || inst.sb != fresh {
			t.Fatalf("acquire after the stop must build fresh, got %+v", inst)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("acquire never returned after the stop finished")
	}
	if blocking.closes.Load() != 1 {
		t.Fatalf("old instance closes = %d, want 1", blocking.closes.Load())
	}
}

// A workspace's runtime generation is part of the cache key: a content change
// anywhere upstream must not keep being served from the instance built before
// it.
func TestSandboxManagerKeysByWorkspaceGeneration(t *testing.T) {
	m := NewManager()
	m.buildOverride = func(Spec) (sandbox.Sandbox, error) { return &sandbox.LocalSandbox{}, nil }

	a1, r1, err := m.Acquire(specGen("p", "", 1))
	if err != nil {
		t.Fatal(err)
	}
	defer r1()

	a2, r2, err := m.Acquire(specGen("p", `[{"key":"A","value":"1"}]`, 2))
	if err != nil {
		t.Fatal(err)
	}
	defer r2()
	if a1 == a2 {
		t.Fatal("a new workspace generation was served the instance built from the old environment")
	}
	// The unchanged generation still hits the cache — a rename (revision
	// only) must not split it.
	again, r3, err := m.Acquire(specGen("p", "", 1))
	if err != nil {
		t.Fatal(err)
	}
	defer r3()
	if again != a1 {
		t.Fatal("the same workspace generation was not served from the cache")
	}
}

// Retiring one workspace leaves its siblings' instances alone.
func TestRetireWorkspaceSparesSiblings(t *testing.T) {
	m := NewManager()
	m.buildOverride = func(Spec) (sandbox.Sandbox, error) { return &sandbox.LocalSandbox{}, nil }

	mine, r1, err := m.Acquire(testSpec("p1"))
	if err != nil {
		t.Fatal(err)
	}
	defer r1()
	sibling, r2, err := m.Acquire(testSpec("p2"))
	if err != nil {
		t.Fatal(err)
	}
	defer r2()

	m.RetireWorkspace("p1", 2)

	stillCached, r3, err := m.Acquire(testSpec("p2"))
	if err != nil {
		t.Fatal(err)
	}
	defer r3()
	if stillCached != sibling {
		t.Error("retiring one workspace evicted another workspace's instance")
	}
	rebuilt, r4, err := m.Acquire(specGen("p1", "", 2))
	if err != nil {
		t.Fatal(err)
	}
	defer r4()
	if rebuilt == mine {
		t.Error("the retired workspace was served its old instance")
	}
}

// An environment that cannot be decoded refuses the build: a container
// started WITHOUT the variables it was configured with is worse than one
// that does not start.
func TestBuildSandboxRejectsUndecodableEnv(t *testing.T) {
	m := NewManager()
	_, _, err := m.Acquire(specGen("p", "{not json", 1))
	if err == nil || !strings.Contains(err.Error(), "environment") {
		t.Fatalf("err = %v, want a workspace-environment failure", err)
	}
}

// DaemonOptions carries only how to reach the daemon; BuildOptions layers the
// image and the workspace's container and volume on top.
func TestDaemonAndBuildOptions(t *testing.T) {
	daemonOnly := &store.Sandbox{ID: "sb", Type: "docker", Config: []byte(`{"host":"ssh://u@h","ssh_use_agent":true}`)}
	opts, err := DaemonOptions(daemonOnly)
	if err != nil {
		t.Fatal(err)
	}
	if opts.Host != "ssh://u@h" || !opts.SSH.UseAgent {
		t.Errorf("daemon options = %+v", opts)
	}
	if opts.Image != "" || opts.ContainerName != "" || opts.VolumeName != "" || opts.Persistent {
		t.Errorf("daemon options carry image or workspace settings: %+v", opts)
	}
	if _, err := DaemonOptions(&store.Sandbox{ID: "x", Type: "podman"}); err == nil {
		t.Error("a non-docker sandbox type was accepted")
	}

	spec := Spec{
		Sandbox:   &store.Sandbox{ID: "sb", Type: "docker", Config: []byte(`{"host":"ssh://u@h","ssh_use_agent":true,"image":"img","memory_mb":256,"cpus":2,"network":"agents-net"}`)},
		Workspace: &store.Workspace{ID: "ws", Name: "ws"},
	}
	full, err := BuildOptions(spec)
	if err != nil {
		t.Fatal(err)
	}
	if full.Image != "img" || full.Limits.MemoryBytes != 256<<20 || full.Limits.CPUs != 2 || full.Network != "agents-net" {
		t.Errorf("build options = %+v", full)
	}
	if full.User != DefaultContainerUser {
		t.Errorf("user = %q, want %q — a sandbox naming none runs as root", full.User, DefaultContainerUser)
	}
	if !full.Persistent || full.ContainerName != ContainerName("ws") || full.VolumeName != WorkspaceVolumeName("ws") {
		t.Errorf("build options miss the workspace's container or volume: %+v", full)
	}
	if full.HostDir != "" {
		t.Errorf("build options carry a host bind mount: %q", full.HostDir)
	}
	spec.Sandbox = &store.Sandbox{ID: "sb", Type: "docker", Config: []byte(`{}`)}
	if _, err := BuildOptions(spec); err == nil {
		t.Error("a sandbox without an image was accepted")
	}
}

// lifecycleSandbox is a countable sandbox that also implements Lifecycle.
type lifecycleSandbox struct {
	closeCountingSandbox
	state   sandbox.State
	starts  int
	stops   int
	stopErr error
}

func (l *lifecycleSandbox) Start(context.Context) error {
	l.starts++
	l.state = sandbox.StateRunning
	return nil
}

func (l *lifecycleSandbox) Stop(context.Context) error {
	if l.stopErr != nil {
		return l.stopErr
	}
	l.stops++
	l.state = sandbox.StateStopped
	return nil
}

func (l *lifecycleSandbox) Status(context.Context) (sandbox.State, error) { return l.state, nil }

func (l *lifecycleSandbox) Address(context.Context) (string, string, error) {
	return "instance", "example.test", nil
}

func lifecycleManager(t *testing.T) (*Manager, *lifecycleSandbox) {
	t.Helper()
	m := NewManager()
	sb := &lifecycleSandbox{}
	m.buildOverride = func(Spec) (sandbox.Sandbox, error) { return sb, nil }
	return m, sb
}

// EnsureRunning starts the sandbox and Status reports it; the reference the
// call took is released, so nothing is left holding the instance.
func TestManagerEnsureRunningAndStatus(t *testing.T) {
	m, sb := lifecycleManager(t)
	if got, err := m.Status(t.Context(), testSpec("p")); err != nil || got != sandbox.StateAbsent {
		t.Fatalf("Status before start = %v, %v; want absent", got, err)
	}
	if err := m.EnsureRunning(t.Context(), testSpec("p")); err != nil {
		t.Fatalf("EnsureRunning: %v", err)
	}
	if got, err := m.Status(t.Context(), testSpec("p")); err != nil || got != sandbox.StateRunning {
		t.Fatalf("Status after start = %v, %v; want running", got, err)
	}
	if sb.starts != 1 {
		t.Errorf("starts = %d, want 1", sb.starts)
	}
	m.mu.Lock()
	n := m.workspaceRefsLocked("p")
	m.mu.Unlock()
	if n != 0 {
		t.Errorf("holders after the calls returned = %d, want 0", n)
	}
}

// An idle sandbox stops NOW, and the instance leaves the cache so the next
// acquire builds against the current configuration.
func TestManagerStopIdle(t *testing.T) {
	m, sb := lifecycleManager(t)
	if err := m.EnsureRunning(t.Context(), testSpec("p")); err != nil {
		t.Fatal(err)
	}
	stopped, err := m.Stop(t.Context(), testSpec("p"))
	if err != nil || !stopped {
		t.Fatalf("Stop = %v, %v; want an immediate stop", stopped, err)
	}
	if sb.stops != 1 {
		t.Errorf("stops = %d, want 1", sb.stops)
	}
	m.mu.Lock()
	cached := len(m.instances)
	m.mu.Unlock()
	if cached != 0 {
		t.Errorf("instances after Stop = %d, want 0", cached)
	}
}

// A Stop while a run holds the sandbox does NOT tear it off its container: it
// reports the stop as deferred, dooms the instance so nothing new joins, and
// the holder's release is what PAUSES it (Lifecycle.Stop) — not merely closes
// the connection, which for e2b would leave the billed sandbox running.
func TestManagerStopDefersToHolders(t *testing.T) {
	m, sb := lifecycleManager(t)
	held, release, err := m.acquire(testSpec("p"))
	if err != nil {
		t.Fatal(err)
	}
	stopped, err := m.Stop(t.Context(), testSpec("p"))
	if err != nil {
		t.Fatalf("Stop: %v", err)
	}
	if stopped {
		t.Fatal("Stop reported an immediate stop while a holder was using it")
	}
	if sb.stops != 0 {
		t.Errorf("stops = %d, want 0 — the holder was still working", sb.stops)
	}
	m.mu.Lock()
	_, doomed := m.draining[held]
	m.mu.Unlock()
	if !doomed {
		t.Error("the instance was not doomed, so a later acquire could still join it")
	}
	release()
	if sb.stops != 1 {
		t.Errorf("stops after the last release = %d, want 1 — the deferred stop must pause the compute", sb.stops)
	}
	if sb.closes.Load() != 1 {
		t.Errorf("closes after the last release = %d, want 1", sb.closes.Load())
	}
}

func TestManagerDeferredStopSurvivesControlRequests(t *testing.T) {
	for _, action := range []string{"status", "address", "stop", "status after edit"} {
		t.Run(action, func(t *testing.T) {
			m, sb := lifecycleManager(t)
			spec := testSpec("p")
			_, release, err := m.Acquire(spec)
			if err != nil {
				t.Fatal(err)
			}
			defer release()
			if stopped, err := m.Stop(t.Context(), spec); err != nil || stopped {
				t.Fatalf("first Stop = %v, %v; want deferred", stopped, err)
			}
			switch action {
			case "status", "status after edit":
				if action == "status after edit" {
					spec.Workspace.RuntimeGen++
					m.RetireWorkspace("p", spec.Workspace.RuntimeGen)
				}
				if _, err := m.Status(t.Context(), spec); err != nil {
					t.Fatal(err)
				}
			case "address":
				if _, _, err := m.Address(t.Context(), spec); err != nil {
					t.Fatal(err)
				}
			case "stop":
				if stopped, err := m.Stop(t.Context(), spec); err != nil || stopped {
					t.Fatalf("second Stop = %v, %v; want deferred", stopped, err)
				}
			}
			if sb.stops != 0 {
				t.Fatal("stopped while a terminal was still open")
			}
			release()
			if sb.stops != 1 {
				t.Fatalf("stops after release = %d, want 1", sb.stops)
			}
		})
	}
}

func TestManagerFailedStatusBuildDoesNotLoseDeferredStop(t *testing.T) {
	m, sb := lifecycleManager(t)
	spec := testSpec("p")
	_, release, err := m.Acquire(spec)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if stopped, err := m.Stop(t.Context(), spec); err != nil || stopped {
		t.Fatalf("Stop = %v, %v; want deferred", stopped, err)
	}
	m.RetireWorkspace("p", 2)
	dialErr := errors.New("dial failed")
	m.buildOverride = func(Spec) (sandbox.Sandbox, error) {
		release() // the last terminal exits while the status client is dialing
		return nil, dialErr
	}
	if _, err := m.Status(t.Context(), specGen("p", "", 2)); !errors.Is(err, dialErr) {
		t.Fatalf("Status = %v, want dial error", err)
	}
	if sb.stops != 1 {
		t.Fatalf("stops after failed status = %d, want 1", sb.stops)
	}
}

func TestManagerStopWaitsForSupersededHolders(t *testing.T) {
	m, sb := lifecycleManager(t)
	spec := testSpec("p")
	_, first, err := m.Acquire(spec)
	if err != nil {
		t.Fatal(err)
	}
	defer first()
	if stopped, err := m.Stop(t.Context(), spec); err != nil || stopped {
		t.Fatalf("first Stop = %v, %v; want deferred", stopped, err)
	}
	_, second, err := m.Acquire(spec)
	if err != nil {
		t.Fatal(err)
	}
	defer second()
	if stopped, err := m.Stop(t.Context(), spec); err != nil || stopped {
		t.Fatalf("second Stop = %v, %v; want deferred", stopped, err)
	}
	second()
	if sb.stops != 0 {
		t.Fatal("stopped while the original terminal was still open")
	}
	first()
	if sb.stops != 1 {
		t.Fatalf("stops after both releases = %d, want 1", sb.stops)
	}
}

func TestManagerSuccessorIdleWaitsForOlderHolder(t *testing.T) {
	m, _ := lifecycleManager(t)
	defer m.CloseAll()
	m.SetIdleTimeout(func() time.Duration { return time.Hour })
	spec := testSpec("p")
	_, release, err := m.Acquire(spec)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if stopped, err := m.Stop(t.Context(), spec); err != nil || stopped {
		t.Fatalf("Stop = %v, %v; want deferred", stopped, err)
	}
	next, done, err := m.acquire(spec)
	if err != nil {
		t.Fatal(err)
	}
	done()
	if next.idle != nil {
		t.Fatal("armed an idle stop with the original terminal still open")
	}
	release()
	if next.idle == nil {
		t.Fatal("no idle stop after the last holder left")
	}
}

func TestManagerIdleExpiryChecksLateRetiredHolder(t *testing.T) {
	m, sb := lifecycleManager(t)
	defer m.CloseAll()
	m.SetIdleTimeout(func() time.Duration { return time.Hour })
	m.RetireWorkspace("p", 2)
	current, done, err := m.acquire(specGen("p", "", 2))
	if err != nil {
		t.Fatal(err)
	}
	done()
	_, release, err := m.Acquire(testSpec("p")) // read before the edit, acquired after
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	m.idleExpire(current, current.idleGen)
	if sb.stops != 0 {
		t.Fatal("idle stop interrupted a holder of a retired generation")
	}
}

func TestManagerOldIdleCallbackCannotShortenNewWindow(t *testing.T) {
	m, sb := lifecycleManager(t)
	defer m.CloseAll()
	m.SetIdleTimeout(func() time.Duration { return time.Hour })
	inst, done, err := m.acquire(testSpec("p"))
	if err != nil {
		t.Fatal(err)
	}
	done()
	old := inst.idleGen
	_, done, err = m.Acquire(testSpec("p"))
	if err != nil {
		t.Fatal(err)
	}
	done()
	m.idleExpire(inst, old)
	if sb.stops != 0 {
		t.Fatal("a delayed callback stopped a newly idle sandbox")
	}
	m.idleExpire(inst, inst.idleGen)
	if sb.stops != 1 {
		t.Fatalf("stops after the current window = %d, want 1", sb.stops)
	}
}

// A backend with no Lifecycle says so rather than pretending.
func TestManagerLifecycleUnsupported(t *testing.T) {
	m := NewManager()
	m.buildOverride = func(Spec) (sandbox.Sandbox, error) { return &closeCountingSandbox{}, nil }
	if err := m.EnsureRunning(t.Context(), testSpec("p")); !errors.Is(err, sandbox.ErrLifecycleUnsupported) {
		t.Errorf("EnsureRunning = %v, want ErrLifecycleUnsupported", err)
	}
	if _, err := m.Stop(t.Context(), testSpec("p")); !errors.Is(err, sandbox.ErrLifecycleUnsupported) {
		t.Errorf("Stop = %v, want ErrLifecycleUnsupported", err)
	}
	if _, err := m.Status(t.Context(), testSpec("p")); !errors.Is(err, sandbox.ErrLifecycleUnsupported) {
		t.Errorf("Status = %v, want ErrLifecycleUnsupported", err)
	}
}

// An unknown target type fails loudly at build time — a stored row this build
// does not carry must not read as a working sandbox.
func TestBackendForUnknownType(t *testing.T) {
	m := NewManager()
	spec := testSpec("p")
	spec.Sandbox.Type = "quantum"
	if _, _, err := m.Acquire(spec); err == nil || !strings.Contains(err.Error(), "quantum") {
		t.Fatalf("Acquire on an unknown type = %v, want a refusal naming it", err)
	}
}

// blockingStopSandbox is a Lifecycle sandbox whose Stop holds until released —
// the window a user Stop is mid-stop and a racing acquire must wait out.
type blockingStopSandbox struct {
	closeCountingSandbox
	stopping chan struct{} // closed when Stop was entered
	release  chan struct{} // Stop returns when this closes
}

func (b *blockingStopSandbox) Start(context.Context) error { return nil }

func (b *blockingStopSandbox) Status(context.Context) (sandbox.State, error) {
	return sandbox.StateRunning, nil
}

func (b *blockingStopSandbox) Stop(context.Context) error {
	close(b.stopping)
	<-b.release
	return nil
}

// A user Stop fences the instance the way the idle expiry does: an acquire
// racing the stop waits until it completes and then builds fresh — it must
// never build against the container mid-stop.
func TestManagerAcquireWaitsOutUserStop(t *testing.T) {
	t.Run("same generation", func(t *testing.T) { testAcquireDuringStop(t, 1) })
	t.Run("after edit", func(t *testing.T) { testAcquireDuringStop(t, 2) })
}

func testAcquireDuringStop(t *testing.T, gen int64) {
	t.Helper()
	m := NewManager()
	blocking := &blockingStopSandbox{stopping: make(chan struct{}), release: make(chan struct{})}
	fresh := &closeCountingSandbox{}
	first := true
	m.buildOverride = func(Spec) (sandbox.Sandbox, error) {
		if first {
			first = false
			return blocking, nil
		}
		return fresh, nil
	}

	stopped := make(chan bool, 1)
	go func() {
		ok, err := m.Stop(context.Background(), testSpec("p"))
		if err != nil {
			t.Error(err)
		}
		stopped <- ok
	}()
	<-blocking.stopping
	if gen > 1 {
		m.RetireWorkspace("p", gen)
	}

	// The Stop is mid-flight. A concurrent acquire must block on gone.
	got := make(chan *sandboxInstance, 1)
	go func() {
		inst, r, err := m.acquire(specGen("p", "", gen))
		if err != nil {
			t.Error(err)
			got <- nil
			return
		}
		defer r()
		got <- inst
	}()
	select {
	case <-got:
		close(blocking.release)
		t.Fatal("acquire returned while the user Stop was still in flight")
	case <-time.After(50 * time.Millisecond):
	}

	close(blocking.release)
	if ok := <-stopped; !ok {
		t.Fatal("Stop with no other holder must report an immediate stop")
	}
	select {
	case inst := <-got:
		if inst == nil || inst.sb != fresh {
			t.Fatalf("acquire after the stop must build fresh, got %+v", inst)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("acquire never returned after the stop finished")
	}
}

// A deferred Stop that new work overtook is superseded: the last holder's
// release must not pause the container out from under the new acquire.
func TestManagerDeferredStopSupersededByNewAcquire(t *testing.T) {
	m, sb := lifecycleManager(t)
	_, release, err := m.acquire(testSpec("p"))
	if err != nil {
		t.Fatal(err)
	}
	stopped, err := m.Stop(t.Context(), testSpec("p"))
	if err != nil || stopped {
		t.Fatalf("Stop = %v, %v; want a deferred stop", stopped, err)
	}
	// New work arrives before the holder finishes: the stale stop must yield.
	_, r2, err := m.acquire(testSpec("p"))
	if err != nil {
		t.Fatal(err)
	}
	defer r2()
	release()
	if sb.stops != 0 {
		t.Fatalf("stops = %d, want 0 — the superseded stop paused the new acquire's container", sb.stops)
	}
	if sb.closes.Load() != 1 {
		t.Errorf("closes = %d, want 1 — the doomed instance's connection still closes", sb.closes.Load())
	}
}

// detachCountingSandbox tells a detach from a close, as the docker backend does.
type detachCountingSandbox struct {
	lifecycleSandbox
	detaches atomic.Int64
}

func (d *detachCountingSandbox) Detach() error { d.detaches.Add(1); return nil }

// A retired generation whose workspace a successor already occupies lets go of
// its connection only: the container is the successor's now (a content change
// outside the adoption fingerprint hands the SAME running container over).
// Without a successor a retired instance closes as before.
func TestReleaseDetachesWhenASuccessorHoldsTheWorkspace(t *testing.T) {
	m := NewManager()
	var built []*detachCountingSandbox // in build order
	m.buildOverride = func(Spec) (sandbox.Sandbox, error) {
		sb := &detachCountingSandbox{}
		built = append(built, sb)
		return sb, nil
	}
	want := func(i int, detaches, closes int64) {
		t.Helper()
		if got := built[i]; got.detaches.Load() != detaches || got.closes.Load() != closes {
			t.Fatalf("build %d: detaches=%d closes=%d, want %d/%d", i, got.detaches.Load(), got.closes.Load(), detaches, closes)
		}
	}

	_, rel1, err := m.Acquire(specGen("p", "", 1)) // built[0]
	if err != nil {
		t.Fatal(err)
	}
	m.RetireWorkspace("p", 2) // doomed under its holder
	// built[1], the successor.
	_, rel2, err := m.Acquire(specGen("p", "", 2))
	if err != nil {
		t.Fatal(err)
	}
	rel1()
	want(0, 1, 0)

	// The same for a deferred user Stop that new work overtook.
	if stopped, err := m.Stop(t.Context(), specGen("p", "", 2)); err != nil || stopped {
		t.Fatalf("Stop = %v, %v; want deferred", stopped, err)
	}
	_, rel3, err := m.Acquire(specGen("p", "", 2)) // built[2]
	if err != nil {
		t.Fatal(err)
	}
	rel2()
	want(1, 1, 0)
	rel3()

	// No successor: an idle retired instance closes now, a held one on release.
	m.RetireWorkspace("p", 3)
	want(2, 0, 1)
	_, rel4, err := m.Acquire(specGen("p", "", 3)) // built[3]
	if err != nil {
		t.Fatal(err)
	}
	m.RetireWorkspace("p", 4)
	rel4()
	want(3, 0, 1)

	// Retiring an idle successor must not stop an older, still-held container.
	_, held, err := m.Acquire(specGen("p", "", 4))
	if err != nil {
		t.Fatal(err)
	}
	defer held()
	m.RetireWorkspace("p", 5)
	_, done, err := m.Acquire(specGen("p", "", 5))
	if err != nil {
		t.Fatal(err)
	}
	done()
	m.RetireWorkspace("p", 6)
	want(5, 1, 0)
	held()
	want(4, 0, 1)
}
