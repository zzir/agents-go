package sandboxes

import (
	"context"
	"fmt"

	"github.com/zzir/agents-go/cmd/agents-server/internal/logging"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
	"github.com/zzir/agents-go/sandbox"
	e2bsb "github.com/zzir/agents-go/sandbox/e2b"
)

// e2bBackend runs a workspace on any service that speaks the E2B API (decisions
// §5.34): one remote sandbox per workspace, remembered by workspaces.instance_ref.
type e2bBackend struct{}

func (e2bBackend) Open(spec Spec) (sandbox.Sandbox, error) {
	opts, err := e2bOptions(spec)
	if err != nil {
		return nil, err
	}
	opts.OnSandboxID = spec.SaveInstanceRef
	return e2bsb.New(opts)
}

// A stop can outlive every client that knew the current ID. Reload it while
// acquisitions are fenced. A new E2B client performs no provisioning on Stop.
func (m *Manager) pause(ctx context.Context, id string, lc sandbox.Lifecycle) error {
	if _, remote := lc.(*e2bsb.Sandbox); !remote || m.loadWorkspace == nil {
		return lc.Stop(ctx)
	}
	spec, err := m.loadWorkspace(ctx, id)
	if err != nil {
		return err
	}
	if spec.Workspace == nil || spec.Sandbox == nil || spec.Workspace.ID != id ||
		spec.Sandbox.Type != "e2b" || spec.Workspace.SandboxID != spec.Sandbox.ID {
		return fmt.Errorf("workspace %s no longer targets the requested sandbox", id)
	}
	opts, err := e2bOptions(spec)
	if err != nil {
		return err
	}
	current, err := e2bsb.New(opts)
	if err != nil {
		return err
	}
	defer current.Close()
	return current.Stop(ctx)
}

// Reclaim kills the sandbox; on these services the sandbox IS the storage.
func (e2bBackend) Reclaim(ctx context.Context, spec Spec) error {
	if spec.Workspace.InstanceRef == "" {
		return nil // nothing was ever provisioned
	}
	opts, err := e2bOptions(spec)
	if err != nil {
		return err
	}
	sb, err := e2bsb.New(opts)
	if err != nil {
		return err
	}
	return sb.Destroy(ctx)
}

// e2bOptions assembles the SDK options from the sandbox and the workspace.
func e2bOptions(spec Spec) (e2bsb.Options, error) {
	var c store.E2BConfig
	if err := store.DecodeConfig(spec.Sandbox.Config, &c); err != nil {
		return e2bsb.Options{}, fmt.Errorf("e2b sandbox: invalid config: %w", err)
	}
	if c.APIKey == "" {
		return e2bsb.Options{}, fmt.Errorf("e2b sandbox %q requires an api_key", spec.Sandbox.Name)
	}
	if c.TemplateID == "" {
		return e2bsb.Options{}, fmt.Errorf("e2b sandbox %q names no template_id", spec.Sandbox.Name)
	}
	env, err := store.EnvMap(spec.Workspace.Env)
	if err != nil {
		return e2bsb.Options{}, fmt.Errorf("workspace %s: %w", spec.Workspace.Name, err)
	}
	return e2bsb.Options{
		APIURL:           c.APIURL,
		Domain:           c.Domain,
		APIKey:           c.APIKey,
		DataPlaneAuth:    e2bsb.DataPlaneAuth(c.DataPlaneAuth),
		Headers:          c.Headers,
		TemplateID:       c.TemplateID,
		User:             c.User,
		SandboxID:        spec.Workspace.InstanceRef,
		TimeoutSeconds:   c.TimeoutSeconds,
		AutoPause:        c.AutoPause,
		AllowInternet:    c.AllowInternet,
		MaxReadFileBytes: c.MaxReadFileBytes,
		Env:              env,
		// The tag an operator needs to tell whose sandbox is whose on the
		// service's own console.
		Metadata: map[string]string{"agents_workspace": spec.Workspace.ID, "agents_owner": spec.Workspace.OwnerID},
	}, nil
}

// Rebuild is refused: the sandbox IS the storage (invariant 44).
func (e2bBackend) Rebuild(context.Context, Spec) error {
	return fmt.Errorf("this sandbox runs on an E2B-compatible service, where the sandbox IS the storage: " +
		"replacing it would destroy the working tree. Export the workspace first, then create a new one")
}

// Check provisions a sandbox, runs the health command in it and destroys it again.
func (e2bBackend) Check(ctx context.Context, sb *store.Sandbox) error {
	// A synthetic workspace: nothing it provisions outlives the call.
	spec := Spec{Sandbox: sb, Workspace: &store.Workspace{ID: "health-check", Name: "health-check"}}
	opts, err := e2bOptions(spec)
	if err != nil {
		return err
	}
	// No callback: the sandbox is destroyed below, and the workspace does not exist.
	opts.OnSandboxID = nil
	opts.Metadata = map[string]string{"agents_health_check": "1"}
	inst, err := e2bsb.New(opts)
	if err != nil {
		return err
	}
	defer func() {
		// WithoutCancel, bounded: a cancelled request must not leave a billed sandbox.
		dctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), stopTimeout)
		defer cancel()
		if derr := inst.Destroy(dctx); derr != nil {
			logging.Ctx(ctx).Warn("destroying the health-check sandbox", "error", derr)
		}
	}()
	return checkExec(ctx, inst)
}
