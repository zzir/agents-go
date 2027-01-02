package management

import (
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"github.com/zzir/agents-go/cmd/agents-server/internal/authz"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
)

// Sandbox selects one backend and never accepts authentication material.
type Sandbox struct {
	Name   string  `json:"name"`
	Type   string  `json:"type"`
	Prompt string  `json:"prompt,omitempty"`
	Docker *Docker `json:"docker,omitempty"`
	E2B    *E2B    `json:"e2b,omitempty"`
}

// Docker contains the non-sensitive Docker runtime settings.
type Docker struct {
	Host             string  `json:"host,omitempty"`
	Image            string  `json:"image"`
	Runtime          string  `json:"runtime,omitempty"`
	User             string  `json:"user,omitempty"`
	Network          string  `json:"network,omitempty"`
	MemoryMB         int64   `json:"memory_mb,omitempty"`
	CPUs             float64 `json:"cpus,omitempty"`
	MaxReadFileBytes int64   `json:"max_read_file_bytes,omitempty"`
}

// E2B omits keys, headers and transport authentication.
type E2B struct {
	APIURL           string `json:"api_url,omitempty"`
	Domain           string `json:"domain,omitempty"`
	TemplateID       string `json:"template_id"`
	User             string `json:"user,omitempty"`
	TimeoutSeconds   int    `json:"timeout_seconds,omitempty"`
	AutoPause        bool   `json:"auto_pause"`
	AllowInternet    bool   `json:"allow_internet"`
	MaxReadFileBytes int64  `json:"max_read_file_bytes,omitempty"`
}

func sandboxView(sb *store.Sandbox) (Sandbox, error) {
	out := Sandbox{Name: sb.Name, Type: sb.Type, Prompt: sb.Prompt}
	switch sb.Type {
	case "docker":
		out.Docker = &Docker{}
		if json.Unmarshal(sb.Config, out.Docker) != nil || !dockerHost(out.Docker.Host) {
			return out, ErrInvalid
		}
	case "e2b":
		out.E2B = &E2B{}
		if json.Unmarshal(sb.Config, out.E2B) != nil || !e2bDestination(out.E2B) {
			return out, ErrInvalid
		}
	default:
		return out, ErrInvalid
	}
	return out, nil
}

func dockerHost(raw string) bool {
	if raw == "" {
		return true
	}
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.RawQuery != "" || u.Fragment != "" || u.Path != "" {
		return false
	}
	if u.Scheme == "tcp" {
		return u.User == nil
	}
	if u.Scheme != "ssh" || u.User == nil {
		return false
	}
	_, password := u.User.Password()
	return !password
}

func e2bDestination(e *E2B) bool {
	return (e.APIURL == "" || safeURL(e.APIURL)) && !strings.ContainsAny(e.Domain, "@/?#")
}

func (c *change) backend(v Sandbox, old *store.Sandbox) (json.RawMessage, error) {
	switch v.Type {
	case "docker":
		if v.Docker == nil || v.E2B != nil || !dockerHost(v.Docker.Host) {
			return nil, ErrInvalid
		}
		var cfg store.DockerConfig
		if old != nil {
			if json.Unmarshal(old.Config, &cfg) != nil {
				return nil, ErrInvalid
			}
			if cfg.Host != v.Docker.Host && (cfg.SSHPassword != "" || cfg.SSHKeyFile != "" || cfg.SSHUseAgent || cfg.SSHInsecureHostKey || cfg.SSHKnownHosts != "") {
				return nil, ErrInvalid
			}
		}
		d := v.Docker
		cfg.Host, cfg.Image, cfg.Runtime, cfg.User, cfg.Network = d.Host, d.Image, d.Runtime, d.User, d.Network
		cfg.MemoryMB, cfg.CPUs, cfg.MaxReadFileBytes = d.MemoryMB, d.CPUs, d.MaxReadFileBytes
		return json.Marshal(cfg)
	case "e2b":
		e := v.E2B
		if e == nil || v.Docker != nil || !e2bDestination(e) {
			return nil, ErrInvalid
		}
		var cfg store.E2BConfig
		if old != nil && json.Unmarshal(old.Config, &cfg) != nil {
			return nil, ErrInvalid
		}
		if old == nil || cfg.APIURL != e.APIURL || cfg.Domain != e.Domain {
			if len(cfg.Headers) > 0 {
				return nil, ErrInvalid
			}
			c.preview.Credential = "E2B API key"
			c.effect("Enter a fresh key for the displayed service. The model never receives it.")
			cfg.APIKey = c.credential
			if cfg.APIKey == "" {
				return nil, ErrInvalid
			}
		}
		cfg.APIURL, cfg.Domain, cfg.TemplateID, cfg.User = e.APIURL, e.Domain, e.TemplateID, e.User
		cfg.TimeoutSeconds, cfg.AutoPause, cfg.AllowInternet, cfg.MaxReadFileBytes = e.TimeoutSeconds, e.AutoPause, e.AllowInternet, e.MaxReadFileBytes
		return json.Marshal(cfg)
	}
	return nil, ErrInvalid
}

func (c *change) sandbox() error {
	s := store.NewSandboxStore(c.tx)
	var old *store.Sandbox
	var before Sandbox
	var workspaces []struct {
		ID, OwnerID          string
		Revision, RuntimeGen int64
	}
	var err error
	if c.op != authz.Create {
		old, err = s.Get(c.ctx, c.id)
		if err != nil {
			return err
		}
		before, err = sandboxView(old)
		if err != nil {
			return err
		}
		if err := c.tx.NewSelect().Model((*store.Workspace)(nil)).Column("id", "owner_id", "revision", "runtime_gen").Where("sandbox_id=?", c.id).Order("id").Scan(c.ctx, &workspaces); err != nil {
			return err
		}
		c.pin([]any{old.Revision, workspaces})
		c.effect(fmt.Sprintf("Reviewed revision %d with %d bound workspaces.", old.Revision, len(workspaces)))
	}
	if c.op == authz.Delete {
		if len(workspaces) != 0 {
			return ErrInvalid
		}
		c.show(before, nil)
		n, err := s.DeleteIfUnreferenced(c.ctx, c.id)
		if n != 0 {
			return ErrInvalid
		}
		return err
	}
	var v Sandbox
	if old != nil {
		v, err = sandboxView(old)
		if err != nil {
			return err
		}
	}
	if decode(c.fields, &v) != nil || strings.TrimSpace(v.Name) == "" || old != nil && v.Type != old.Type {
		return ErrInvalid
	}
	raw, err := c.backend(v, old)
	if err != nil {
		return err
	}
	canonical, err := store.NormalizeSandboxConfig(v.Type, raw)
	if err != nil {
		return err
	}
	sb := &store.Sandbox{ID: c.id, Name: strings.TrimSpace(v.Name), Type: v.Type, Prompt: v.Prompt, Config: canonical}
	after, err := sandboxView(sb)
	if err != nil {
		return err
	}
	c.show(before, after)
	if old == nil {
		c.effect("No instance starts during configuration. Test the backend separately.")
		c.revision = "1"
		return s.Create(c.ctx, sb)
	}
	c.revision = strconv.FormatInt(old.Revision+1, 10)
	changed := !store.SandboxContentEqual(sb.Type, old.Config, sb.Config)
	if store.SandboxIdentityChanged(old, sb) {
		n, err := s.UpdateIdentityIfUnreferenced(c.ctx, c.id, sb, old.Revision)
		if err != nil || n != 0 {
			return ErrInvalid
		}
	} else if err := s.Update(c.ctx, c.id, sb, old.Revision); err != nil {
		return err
	}
	if changed {
		c.effect("Replace running instances and close terminals for the reviewed workspaces. Retain workspace data.")
		if _, err := c.tx.NewUpdate().Model((*store.Workspace)(nil)).Set("runtime_gen=runtime_gen+1").Where("sandbox_id=?", c.id).Exec(c.ctx); err != nil {
			return err
		}
		c.sync = len(workspaces) > 0
	} else {
		c.effect("Keep existing instances and terminals.")
	}
	return nil
}
