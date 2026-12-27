// Package sandboxes keeps the live sandbox instances behind stored workspaces —
// built on demand, shared across a session, retired on edit — and the
// per-session command trust that gates exec_command.
package sandboxes

import (
	"cmp"
	"context"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"

	"github.com/zzir/agents-go/agents"
	"github.com/zzir/agents-go/cmd/agents-server/internal/logging"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
	"github.com/zzir/agents-go/sandbox"
	dockersb "github.com/zzir/agents-go/sandbox/docker"
)

// Spec is everything one workspace's sandbox is built from: the sandbox — where
// it runs and what it runs — and the workspace whose tree it mounts.
type Spec struct {
	AgentID   string
	Sandbox   *store.Sandbox
	Workspace *store.Workspace
	// SaveInstanceRef records the handle a service minted for this workspace's
	// sandbox. The MANAGER fills it in; a backend that derives its own name
	// (docker) never calls it.
	SaveInstanceRef func(ctx context.Context, ref string) error
}

// sandboxKey identifies one live instance: the WORKSPACE and its RUNTIME
// GENERATION — one axis, moved by every content change (decisions §5.33).
type sandboxKey struct {
	workspaceID string
	gen         int64
}

// sandboxInstance is one live sandbox plus what is scoped to its lifetime:
// its holders (Acquire) and whether an eviction waits for the last one.
type sandboxInstance struct {
	// key is where the instance lives in the cache — the idle timer needs it
	// to evict exactly itself.
	key sandboxKey
	// idle, when set, fires the idle-stop: armed by the release that dropped
	// the last reference, disarmed by the next acquire. Guarded by mu.
	idle    *time.Timer
	idleGen uint64
	// ready closes once the build finished (sb or buildErr set). An instance
	// enters the cache as a PLACEHOLDER, so concurrent acquirers wait here, OUTSIDE mu.
	ready chan struct{}
	// sb and buildErr are written once, before ready closes; reading them
	// after <-ready needs no lock.
	sb       sandbox.Sandbox
	buildErr error
	// refs counts live holders. Guarded by the manager's mu.
	refs int

	closeOnce sync.Once
}

// stopTimeout bounds a background pause/stop — an idle expiry or a deferred
// user Stop, neither of which has the caller's context to carry.
const stopTimeout = 30 * time.Second

// close tears down the sandbox once, without the manager lock (teardown can
// block on I/O); the nil check covers a placeholder whose build never finished.
func (i *sandboxInstance) close() {
	i.closeOnce.Do(func() {
		if i.sb != nil {
			_ = i.sb.Close()
		}
	})
}

// detach lets go of the connection only — the compute is a successor's now
// (decisions §5.66); a backend without Detach closes as usual.
func (i *sandboxInstance) detach() {
	i.closeOnce.Do(func() {
		if d, ok := i.sb.(sandbox.Detacher); ok {
			_ = d.Detach()
		} else if i.sb != nil {
			_ = i.sb.Close()
		}
	})
}

// Manager caches sandbox instances keyed by (workspace, runtime generation),
// reference-counted: runs and terminals Acquire and release, and an eviction
// defers to the last holder (sandboxInstance).
type Manager struct {
	mu        sync.Mutex
	instances map[sandboxKey]*sandboxInstance
	// Evicted clients can still hold the same compute as their replacements.
	draining map[*sandboxInstance]struct{}
	// A deferred stop follows the current client even if it releases first.
	pending map[string]*sandboxInstance
	// A stop fences the shared compute across all generations, even after an edit.
	stopping map[string]chan struct{}
	// retired maps a workspace id to the lowest generation still current — the
	// fence RetireWorkspace moves; an in-flight build from below it lands doomed.
	retired map[string]int64
	// closed latches on CloseAll: no new acquire, and every instance is doomed
	// so the last holder's release closes it.
	closed bool
	// buildOverride replaces backend construction in tests.
	buildOverride func(Spec) (sandbox.Sandbox, error)
	// trust holds per-session exec_command approval grants, consulted by the
	// commandGate and updated by the approval resolver.
	trust *TrustStore
	// writeInstanceRef persists a backend's handle on a workspace's sandbox; a
	// remote build refuses without it.
	writeInstanceRef func(ctx context.Context, workspaceID string, gen int64, previous, ref string) error
	// Resolve the actual E2B target after the last holder and any claims have finished.
	loadWorkspace func(context.Context, string) (Spec, error)
	// idleAfter, when set, is how long an unreferenced instance lives (0 =
	// never), read per release; the eviction STOPS the container (decisions §5.28).
	idleAfter func() time.Duration
}

// SetIdleTimeout installs the idle-stop duration provider (see idleAfter).
func (m *Manager) SetIdleTimeout(fn func() time.Duration) { m.idleAfter = fn }

// SetInstanceRefWriter installs how a backend's handle on a workspace's sandbox
// is persisted.
func (m *Manager) SetInstanceRefWriter(fn func(ctx context.Context, workspaceID string, gen int64, previous, ref string) error) {
	m.writeInstanceRef = fn
}

// SetWorkspaceLoader supplies the current workspace and its sandbox for remote stops.
func (m *Manager) SetWorkspaceLoader(load func(context.Context, string) (Spec, error)) {
	m.loadWorkspace = load
}

// NewManager creates an empty Manager.
func NewManager() *Manager {
	return &Manager{
		instances: make(map[sandboxKey]*sandboxInstance),
		draining:  make(map[*sandboxInstance]struct{}),
		pending:   make(map[string]*sandboxInstance),
		stopping:  make(map[string]chan struct{}),
		retired:   make(map[string]int64),
		trust:     NewTrustStore(),
	}
}

// Trust exposes the session command-trust store the approval resolver records
// grants on.
func (m *Manager) Trust() *TrustStore { return m.trust }

// commandGate is exec_command's per-call approval gate: required unless the
// session trusted this command (or all), or the run's own trust did when it
// carries one. The session id rides in RunContext.Context.
func (m *Manager) commandGate(ctx context.Context, rc *agents.RunContext, argsJSON string, scope CommandScope) (bool, error) {
	if rc == nil {
		return true, nil
	}
	if own := runTrust(ctx); own != nil {
		return !own.trusted(scope, CommandHash(argsJSON)), nil
	}
	sid, _ := rc.Context.(string)
	if sid == "" {
		return true, nil // no session context → be safe, require approval
	}
	return !m.trust.ForSession(sid).trusted(scope, CommandHash(argsJSON)), nil
}

// Acquire returns the cached sandbox for spec's workspace, building one if
// absent, and takes a reference on it. The returned release MUST be called once
// the holder is done (idempotent); the last release of a doomed instance closes
// it.
func (m *Manager) Acquire(spec Spec) (sandbox.Sandbox, func(), error) {
	inst, release, err := m.acquire(spec)
	if err != nil {
		return nil, nil, err
	}
	return inst.sb, release, nil
}

func (m *Manager) acquire(spec Spec) (*sandboxInstance, func(), error) {
	return m.acquireInstance(spec, false)
}

// Only new work may supersede a deferred stop. Reads and repeated stops can
// still borrow the draining client until the pause actually starts.
func (m *Manager) acquireInstance(spec Spec, control bool) (*sandboxInstance, func(), error) {
	if spec.Workspace == nil || spec.Sandbox == nil {
		return nil, nil, fmt.Errorf("sandbox acquire needs a sandbox and a workspace")
	}
	key := sandboxKey{workspaceID: spec.Workspace.ID, gen: spec.Workspace.RuntimeGen}
	m.mu.Lock()
	for m.stopping[key.workspaceID] != nil && !m.closed {
		gone := m.stopping[key.workspaceID]
		m.mu.Unlock()
		<-gone
		m.mu.Lock()
	}
	if m.closed {
		m.mu.Unlock()
		return nil, nil, fmt.Errorf("sandbox manager is shut down")
	}
	inst := m.instances[key]
	pending := m.pending[key.workspaceID]
	if inst == nil && control && pending != nil && pending.key == key {
		inst = pending
	}
	if inst == nil {
		inst = &sandboxInstance{ready: make(chan struct{}), key: key, refs: 1}
		if control && pending != nil {
			// A read after a configuration change needs a fresh client, not
			// a new owner of the workspace's compute.
			m.draining[inst] = struct{}{}
		} else {
			m.instances[key] = inst
		}
		m.mu.Unlock()

		sb, err := m.buildSandbox(spec, inst)

		m.mu.Lock()
		inst.sb, inst.buildErr = sb, err
		if m.instances[key] == inst {
			pending := m.pending[key.workspaceID]
			switch {
			case err != nil || m.retired[key.workspaceID] > key.gen || m.closed:
				m.evictLocked(key)
			case pending != nil:
				// Only a successful replacement takes over responsibility for stopping.
				delete(m.pending, key.workspaceID)
				if pending.refs == 0 {
					delete(m.draining, pending)
					defer pending.detach()
				}
			}
		}
		close(inst.ready)
		m.mu.Unlock()
	} else {
		inst.refs++
		if inst.idle != nil {
			inst.idle.Stop()
			inst.idle = nil
		}
		m.mu.Unlock()
		<-inst.ready
	}
	if inst.buildErr != nil {
		// A failed placeholder may have been the last thing delaying a stop.
		m.release(inst)
		return nil, nil, inst.buildErr
	}
	return inst, sync.OnceFunc(func() { m.release(inst) }), nil
}

// SetBuildOverride replaces the sandbox constructor; tests (here and in the
// bridge) inject an in-process fake.
func (m *Manager) SetBuildOverride(fn func(Spec) (sandbox.Sandbox, error)) {
	m.buildOverride = fn
}

// release drops one holder's reference and closes the instance if it was the
// last holder of a doomed one.
func (m *Manager) release(inst *sandboxInstance) {
	// The idle window is a settings read (uncached DB I/O) — resolve it
	// before taking the lock that serializes every acquire and eviction.
	var idle time.Duration
	if m.idleAfter != nil {
		idle = m.idleAfter()
	}
	m.mu.Lock()
	inst.refs--
	if inst.refs > 0 {
		m.mu.Unlock()
		return
	}
	_, draining := m.draining[inst]
	id := inst.key.workspaceID
	if owner := m.pending[id]; owner != nil {
		// Keep the owner available for reads and the final pause even at zero refs.
		if inst != owner {
			delete(m.draining, inst)
		}
		stop := m.workspaceRefsLocked(id) == 0
		if stop {
			delete(m.pending, id)
			delete(m.draining, owner)
			m.stopping[id] = make(chan struct{})
		}
		m.mu.Unlock()
		if inst != owner {
			inst.detach()
		}
		if stop {
			m.stopFenced(owner)
		}
		return
	}
	delete(m.draining, inst)
	if m.stopping[id] != nil || m.drainingRefsLocked(id) != 0 {
		m.mu.Unlock()
		if draining {
			inst.detach()
		}
		return
	}
	if !draining {
		m.armIdleLocked(inst, idle)
		m.mu.Unlock()
		return
	}

	// A successor may already have released its own last reference. Its idle
	// window starts only now, when the older holders are gone too.
	superseded := false
	for key, current := range m.instances {
		if key.workspaceID == id {
			superseded = true
			m.armIdleLocked(current, idle)
		}
	}
	if superseded {
		m.mu.Unlock()
		inst.detach()
		return
	}
	// Docker Close stops a named container. A new client must not adopt it yet.
	m.stopping[id] = make(chan struct{})
	m.mu.Unlock()
	inst.close()
	m.finishStop(id)
}

func (m *Manager) armIdleLocked(inst *sandboxInstance, idle time.Duration) {
	if idle <= 0 || inst.refs != 0 || m.stopping[inst.key.workspaceID] != nil || m.closed {
		return
	}
	if inst.idle != nil {
		inst.idle.Stop()
	}
	// Stop cannot recall a callback that already started waiting on m.mu.
	inst.idleGen++
	gen := inst.idleGen
	inst.idle = time.AfterFunc(idle, func() { m.idleExpire(inst, gen) })
}

// idleExpire is the idle timer's body: evict and stop — unless a holder arrived
// (a fire in flight loses that race), a successor holds the key, or a Stop owns it.
func (m *Manager) idleExpire(inst *sandboxInstance, gen uint64) {
	m.mu.Lock()
	id := inst.key.workspaceID
	if m.instances[inst.key] != inst || inst.idleGen != gen || m.stopping[id] != nil || m.workspaceRefsLocked(id) != 0 {
		m.mu.Unlock()
		return
	}
	m.stopping[id] = make(chan struct{})
	m.mu.Unlock()
	m.stopFenced(inst)
}

// stopFenced pauses the compute outside the lock while acquires wait.
func (m *Manager) stopFenced(inst *sandboxInstance) {
	if lc, ok := inst.sb.(sandbox.Lifecycle); ok {
		ctx, cancel := context.WithTimeout(context.Background(), stopTimeout)
		if err := m.pause(ctx, inst.key.workspaceID, lc); err != nil {
			logging.Ctx(ctx).Warn("stopping a workspace sandbox", "workspace", inst.key.workspaceID, "error", err)
		}
		cancel()
	}
	inst.close()
	m.finishStop(inst.key.workspaceID)
}

func (m *Manager) finishStop(id string) {
	m.mu.Lock()
	idle := m.evictWorkspaceLocked(id)
	close(m.stopping[id])
	delete(m.stopping, id)
	m.mu.Unlock()
	for _, other := range idle {
		other.detach()
	}
}

// evictLocked removes an instance from the cache and returns it when the caller
// should close it now; with holders it is doomed instead. Callers hold m.mu.
func (m *Manager) evictLocked(key sandboxKey) (toClose *sandboxInstance) {
	inst, ok := m.instances[key]
	if !ok {
		return nil
	}
	delete(m.instances, key)
	if inst.idle != nil {
		inst.idle.Stop()
		inst.idle = nil
	}
	if inst.refs > 0 {
		m.draining[inst] = struct{}{}
		return nil
	}
	return inst
}

// evict drops matching clients after applying the fence. Preserve compute for
// surviving clients and fence any Close that could stop a shared container.
func (m *Manager) evict(fence func(), match func(sandboxKey) bool) {
	idle := make(map[string][]*sandboxInstance)
	keep := make(map[string]bool)
	m.mu.Lock()
	if fence != nil {
		fence()
	}
	for inst := range m.draining {
		keep[inst.key.workspaceID] = true
	}
	for key := range m.instances {
		if !match(key) || m.stopping[key.workspaceID] != nil {
			keep[key.workspaceID] = true
			continue
		}
		if i := m.evictLocked(key); i != nil {
			idle[key.workspaceID] = append(idle[key.workspaceID], i)
		} else {
			keep[key.workspaceID] = true
		}
	}
	for id := range idle {
		if !keep[id] {
			m.stopping[id] = make(chan struct{})
		}
	}
	m.mu.Unlock()
	for id, clients := range idle {
		for _, inst := range clients {
			if keep[id] {
				inst.detach()
			} else {
				inst.close()
			}
		}
		if !keep[id] {
			m.finishStop(id)
		}
	}
}

// RetireWorkspace evicts every instance of a workspace built before minLive and
// fences that generation off; live holders finish on what they have (invariant 27).
func (m *Manager) RetireWorkspace(workspaceID string, minLive int64) {
	m.evict(func() { m.retired[workspaceID] = max(m.retired[workspaceID], minLive) },
		func(k sandboxKey) bool { return k.workspaceID == workspaceID && k.gen < minLive })
}

// RemoveWorkspace evicts every cached instance of the workspace and fences its id
// permanently (ids are never reused); in-flight holders finish on what they acquired.
func (m *Manager) RemoveWorkspace(workspaceID string) {
	m.evict(func() { m.retired[workspaceID] = maxGen },
		func(k sandboxKey) bool { return k.workspaceID == workspaceID })
}

// maxGen fences a workspace id permanently: no runtime generation can reach it.
const maxGen = int64(1) << 62

// ReclaimWorkspace evicts the cached instance, then destroys the workspace's
// compute AND its storage (decisions §5.33); the caller deletes the row first.
func (m *Manager) ReclaimWorkspace(ctx context.Context, spec Spec) error {
	m.RemoveWorkspace(spec.Workspace.ID)
	b, err := backendFor(spec)
	if err != nil {
		return err
	}
	return b.Reclaim(ctx, spec)
}

// RebuildContainer discards the workspace's compute and provisions it again
// from the current template (invariant 44); in-flight commands fail.
func (m *Manager) RebuildContainer(ctx context.Context, spec Spec) error {
	b, err := backendFor(spec)
	if err != nil {
		return err
	}
	m.EvictWorkspace(spec.Workspace.ID)
	if err := b.Rebuild(ctx, spec); err != nil {
		return err
	}
	return m.EnsureRunning(ctx, spec)
}

// Check reports whether the sandbox is reachable and runnable, touching no
// workspace and leaving nothing behind.
func (m *Manager) Check(ctx context.Context, sb *store.Sandbox) error {
	b, err := BackendFor(sb.Type)
	if err != nil {
		return err
	}
	return b.Check(ctx, sb)
}

// EvictWorkspace drops the workspace's cached instances without fencing the id:
// the workspace stays acquirable (a rebuild, a last-session-released binding).
func (m *Manager) EvictWorkspace(workspaceID string) {
	m.evict(nil, func(k sandboxKey) bool { return k.workspaceID == workspaceID })
}

// evictWorkspaceLocked returns idle clients to detach without stopping shared compute.
func (m *Manager) evictWorkspaceLocked(workspaceID string) []*sandboxInstance {
	var idle []*sandboxInstance
	for key := range m.instances {
		if key.workspaceID != workspaceID {
			continue
		}
		if i := m.evictLocked(key); i != nil {
			idle = append(idle, i)
		}
	}
	return idle
}

// CloseAll evicts everything and latches the manager closed. Idle instances
// close now; held ones (including a build still dialing) are doomed and close
// on their last release — always after their ready gate.
func (m *Manager) CloseAll() {
	m.evict(func() { m.closed = true }, func(sandboxKey) bool { return true })
}

// Output caps for the sandbox tools, above the SDK's 8192 defaults: read_file
// must return whole source files; exec_command keeps head and tail.
const (
	fileToolMaxOutputBytes = 65536
	execToolMaxOutputBytes = 32768
	// execSpillDir is where exec_command saves output past its cap, under the
	// workspace's working directory (spec §2.7v).
	execSpillDir = ".agents/exec"
)

// SandboxTools returns exec_command, read_file, write_file, list_files and
// apply_patch for the workspace over one Sandbox, holding a reference the
// returned release drops (with any named shells); commandApproval gates
// exec_command per call.
func (m *Manager) SandboxTools(spec Spec, commandApproval bool, background BackgroundCommand) ([]*agents.Tool, func(), error) {
	sb, release, err := m.Acquire(spec)
	if err != nil {
		return nil, nil, err
	}
	codeCfg := sandbox.CodeToolConfig{MaxOutputBytes: execToolMaxOutputBytes, SpillDir: execSpillDir, Background: background}
	var pools []io.Closer
	// session_id is advertised only on a backend that can hold a shell open —
	// spec §2.7k.
	_, codeCfg.Sessions = sb.(sandbox.TerminalOpener)
	codeCfg.RegisterCloser = func(c io.Closer) { pools = append(pools, c) }
	if commandApproval {
		scope := spec.CommandScope()
		codeCfg.NeedsApprovalFunc = func(ctx context.Context, rc *agents.RunContext, args, _ string) (bool, error) {
			return m.commandGate(ctx, rc, args, scope)
		}
	}
	fileCfg := sandbox.FileToolConfig{MaxOutputBytes: fileToolMaxOutputBytes}
	tools := []*agents.Tool{sandbox.CodeTool(sb, codeCfg)}
	tools = append(tools, sandbox.FileTools(sb, fileCfg)...)
	tools = append(tools, sandbox.ApplyPatchTool(sb))
	releaseTools := func() {
		for _, p := range pools {
			_ = p.Close()
		}
		release()
	}
	return tools, releaseTools, nil
}

// ToolSurface describes the sandbox tools without a sandbox: the constructors
// SandboxTools uses, so names and ReadOnly flags cannot drift. Not callable.
func ToolSurface() []*agents.Tool {
	tools := []*agents.Tool{sandbox.CodeTool(nil, sandbox.CodeToolConfig{})}
	tools = append(tools, sandbox.FileTools(nil, sandbox.FileToolConfig{})...)
	return append(tools, sandbox.ApplyPatchTool(nil))
}

// buildSandbox hands spec to its target type's backend, with the callback a
// remote backend needs to remember what it provisioned.
func (m *Manager) buildSandbox(spec Spec, inst *sandboxInstance) (sandbox.Sandbox, error) {
	key := inst.key
	// E2B serializes provisioning callbacks, including replacements after a 404.
	previous := spec.Workspace.InstanceRef
	spec.SaveInstanceRef = func(ctx context.Context, ref string) error {
		if m.writeInstanceRef == nil {
			return fmt.Errorf("no way to record the sandbox for workspace %s: nothing would ever stop it", key.workspaceID)
		}
		if err := m.writeInstanceRef(ctx, key.workspaceID, key.gen, previous, ref); err != nil {
			// The SDK destroys the unclaimed instance. Don't cache a stale client
			// that would keep provisioning against the same losing snapshot.
			m.mu.Lock()
			if m.instances[key] == inst {
				m.evictLocked(key)
			}
			m.mu.Unlock()
			return err
		}
		m.claimed(inst)
		previous = ref
		return nil
	}
	if m.buildOverride != nil {
		return m.buildOverride(spec)
	}
	b, err := backendFor(spec)
	if err != nil {
		return nil, err
	}
	return b.Open(spec)
}

// A draining client can win a claim after another client cached the old ID.
// Keep the winner for the pending pause or the next acquisition, never both.
func (m *Manager) claimed(inst *sandboxInstance) {
	key := inst.key
	id := key.workspaceID
	m.mu.Lock()
	var stale *sandboxInstance
	if owner := m.pending[id]; owner != nil {
		if owner != inst && owner.key.gen <= key.gen {
			m.pending[id] = inst
			if owner.refs == 0 {
				delete(m.draining, owner)
				stale = owner
			}
		}
	} else if current := m.instances[key]; current != nil && current != inst && key.gen >= m.retired[id] {
		stale = m.evictLocked(key)
		delete(m.draining, inst)
		m.instances[key] = inst
	}
	m.mu.Unlock()
	if stale != nil {
		stale.detach()
	}
}

// EnsureRunning provisions the workspace's sandbox and readies it for commands
// now, not on the first command: the image pull's wait lands here, not in a run.
func (m *Manager) EnsureRunning(ctx context.Context, spec Spec) error {
	sb, release, err := m.Acquire(spec)
	if err != nil {
		return err
	}
	defer release()
	lc, ok := sb.(sandbox.Lifecycle)
	if !ok {
		return fmt.Errorf("%s sandbox: %w", spec.Sandbox.Type, sandbox.ErrLifecycleUnsupported)
	}
	return lc.Start(ctx)
}

// Stop releases the workspace's compute, keeping its storage, and reports
// whether it stopped NOW: with another holder the instance is only doomed.
func (m *Manager) Stop(ctx context.Context, spec Spec) (stopped bool, err error) {
	inst, release, err := m.acquireInstance(spec, true)
	if err != nil {
		return false, err
	}
	defer release()
	m.mu.Lock()
	id := inst.key.workspaceID
	if m.pending[id] != nil {
		m.mu.Unlock()
		return false, nil
	}
	// The request may have read its spec before an edit or a late claim.
	owner := inst
	for key, current := range m.instances {
		if key.workspaceID == id && key.gen >= owner.key.gen && current.sb != nil {
			owner = current
		}
	}
	lc, ok := owner.sb.(sandbox.Lifecycle)
	if !ok {
		m.mu.Unlock()
		return false, fmt.Errorf("%s sandbox: %w", spec.Sandbox.Type, sandbox.ErrLifecycleUnsupported)
	}
	if m.workspaceRefsLocked(id) != 1 {
		idle := m.evictWorkspaceLocked(id)
		m.pending[id] = owner
		m.draining[owner] = struct{}{}
		m.mu.Unlock()
		for _, i := range idle {
			if i != owner {
				i.detach()
			}
		}
		return false, nil
	}
	m.stopping[id] = make(chan struct{})
	m.mu.Unlock()
	err = m.pause(ctx, id, lc)
	// Docker Close can retry a failed stop. Finish it before admitting new work.
	owner.close()
	release()
	m.finishStop(id)
	return err == nil, err
}

// workspaceRefsLocked sums the live holders, including evicted generations.
func (m *Manager) workspaceRefsLocked(workspaceID string) int {
	n := m.drainingRefsLocked(workspaceID)
	for key, inst := range m.instances {
		if key.workspaceID == workspaceID {
			n += inst.refs
		}
	}
	return n
}

func (m *Manager) drainingRefsLocked(workspaceID string) int {
	n := 0
	for inst := range m.draining {
		if inst.key.workspaceID == workspaceID {
			n += inst.refs
		}
	}
	return n
}

// Status reports what the workspace's compute is doing; building the sandbox is
// a connection, not a container, so "never started" answers absent.
func (m *Manager) Status(ctx context.Context, spec Spec) (sandbox.State, error) {
	inst, release, err := m.acquireInstance(spec, true)
	if err != nil {
		return sandbox.StateAbsent, err
	}
	defer release()
	lc, ok := inst.sb.(sandbox.Lifecycle)
	if !ok {
		return sandbox.StateAbsent, fmt.Errorf("%s sandbox: %w", spec.Sandbox.Type, sandbox.ErrLifecycleUnsupported)
	}
	return lc.Status(ctx)
}

// Address is where the workspace's sandbox serves its ports — the sandbox id
// and the domain of "<port>-<id>.<domain>" — on a backend whose ports are public.
func (m *Manager) Address(ctx context.Context, spec Spec) (id, domain string, err error) {
	inst, release, err := m.acquireInstance(spec, true)
	if err != nil {
		return "", "", err
	}
	defer release()
	a, ok := inst.sb.(interface {
		Address(context.Context) (string, string, error)
	})
	if !ok {
		return "", "", fmt.Errorf("%s sandbox: its ports are not public", spec.Sandbox.Type)
	}
	return a.Address(ctx)
}

// ExportWorkspace streams the workspace's working tree as a tar archive; the
// reference it holds is released when the reader is closed (the backend
// produces the archive lazily).
func (m *Manager) ExportWorkspace(ctx context.Context, spec Spec) (io.ReadCloser, error) {
	sb, release, err := m.Acquire(spec)
	if err != nil {
		return nil, err
	}
	ex, ok := sb.(sandbox.Exporter)
	if !ok {
		release()
		return nil, fmt.Errorf("%s sandbox: cannot export", spec.Sandbox.Type)
	}
	rc, err := ex.ExportTar(ctx)
	if err != nil {
		release()
		return nil, err
	}
	return &releasingReader{ReadCloser: rc, release: release}, nil
}

// releasingReader drops the manager reference when the stream is closed.
type releasingReader struct {
	io.ReadCloser
	once    sync.Once
	release func()
}

func (r *releasingReader) Close() error {
	err := r.ReadCloser.Close()
	r.once.Do(r.release)
	return err
}

// BuildOptions assembles the SDK options for spec: the sandbox's daemon,
// image and limits, and the workspace's container, volume and environment.
func BuildOptions(spec Spec) (dockersb.Options, error) {
	opts, err := imageOptions(spec.Sandbox)
	if err != nil {
		return dockersb.Options{}, err
	}
	if opts.Env, err = store.EnvMap(spec.Workspace.Env); err != nil {
		return dockersb.Options{}, fmt.Errorf("workspace %s: %w", spec.Workspace.Name, err)
	}
	opts.Persistent = true
	opts.KeepOnClose = true
	opts.TmpfsSize = "1g"
	opts.ContainerName = ContainerName(spec.Workspace.ID)
	opts.VolumeName = WorkspaceVolumeName(spec.Workspace.ID)
	return opts, nil
}

// DaemonOptions assembles the SDK options for reaching the sandbox's daemon and
// nothing else. DOCKER ONLY; anything more than one backend reaches goes
// through Backend.
func DaemonOptions(sb *store.Sandbox) (dockersb.Options, error) {
	dc, err := dockerConfig(sb)
	if err != nil {
		return dockersb.Options{}, err
	}
	return daemonOptions(dc), nil
}

// dockerConfig decodes a docker sandbox's config, refusing any other type.
func dockerConfig(sb *store.Sandbox) (store.DockerConfig, error) {
	var dc store.DockerConfig
	if sb.Type != "docker" {
		return dc, fmt.Errorf("sandbox %q is a %s sandbox; this is a Docker-only operation", sb.Name, sb.Type)
	}
	if err := store.DecodeConfig(sb.Config, &dc); err != nil {
		return dc, fmt.Errorf("docker sandbox: invalid config: %w", err)
	}
	return dc, nil
}

func daemonOptions(dc store.DockerConfig) dockersb.Options {
	opts := dockersb.Options{Host: dc.Host}
	if strings.HasPrefix(dc.Host, "ssh://") {
		opts.SSH = dockersb.SSHAuth{
			UseAgent:              dc.SSHUseAgent,
			KeyFile:               dc.SSHKeyFile,
			Password:              dc.SSHPassword,
			KnownHostsFile:        dc.SSHKnownHosts,
			InsecureIgnoreHostKey: dc.SSHInsecureHostKey,
		}
	}
	return opts
}

// DefaultContainerUser is what a sandbox that names no user runs as — decisions §5.33.
const DefaultContainerUser = "root"

// imageOptions is the daemon plus the image and container shape: everything a
// container of this sandbox has before a workspace gives it a name and a volume.
func imageOptions(sb *store.Sandbox) (dockersb.Options, error) {
	dc, err := dockerConfig(sb)
	if err != nil {
		return dockersb.Options{}, err
	}
	if dc.Image == "" {
		return dockersb.Options{}, fmt.Errorf("docker sandbox %s requires an image", sb.Name)
	}
	opts := daemonOptions(dc)
	opts.Image = dc.Image
	opts.Runtime = dc.Runtime
	opts.User = cmp.Or(dc.User, DefaultContainerUser)
	opts.Network = dc.Network
	// A blank limit takes the workbench default — decisions §5.38.
	opts.Limits = sandbox.Limits{
		MemoryBytes: cmp.Or(dc.MemoryMB, DefaultMemoryMB) << 20,
		CPUs:        cmp.Or(dc.CPUs, DefaultCPUs),
	}
	opts.MaxReadFileBytes = dc.MaxReadFileBytes
	return opts, nil
}

// Default resource caps for a docker sandbox that leaves them blank — decisions §5.38.
const (
	DefaultMemoryMB int64   = 4096
	DefaultCPUs     float64 = 2
)

// shortID is a uuid's tail 12 hex chars, for the names docker must carry.
func shortID(id string) string {
	id = strings.ReplaceAll(id, "-", "")
	if len(id) > 12 {
		id = id[len(id)-12:]
	}
	return id
}

// ContainerName derives the docker container name serving a workspace;
// deterministic, so a restarted server re-adopts it — decisions §5.19.
func ContainerName(workspaceID string) string {
	return "agents-" + shortID(workspaceID)
}

// WorkspaceVolumeName is the named volume serving a workspace's /workspace on its
// target's daemon (decisions §5.33).
func WorkspaceVolumeName(workspaceID string) string {
	return "agents-ws-" + shortID(workspaceID)
}
