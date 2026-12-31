// Package authz defines workbench permissions independently of transport and storage.
package authz

import (
	"bytes"
	"encoding/json"
	"errors"
	"slices"
)

// Action names one operation checked independently by the server.
type Action string

// List through Delete can be delegated. Special actions stay on their own surfaces.
const (
	List       Action = "list"
	Read       Action = "read"
	Create     Action = "create"
	Update     Action = "update"
	Delete     Action = "delete"
	Publish    Action = "publish"
	Unpublish  Action = "unpublish"
	Transfer   Action = "transfer"
	Execute    Action = "execute"
	Connect    Action = "connect"
	Disconnect Action = "disconnect"
	Enable     Action = "enable"
	Disable    Action = "disable"
	Import     Action = "import"
	Sync       Action = "sync"
	Test       Action = "test"
)

// Actions contains the five delegable operations.
var Actions = []Action{List, Read, Create, Update, Delete}

// Resources lists the configuration collections in editor order.
var Resources = []string{"workflows", "agents", "skills", "providers", "mcp", "im_definitions", "im_connections", "guardrails", "memory", "sandboxes"}

// Actor is constructed from verified identity data. A disabled account has no role.
type Actor struct{ ID, Role string }

// Active requires both an identity and a recognized role.
func (a Actor) Active() bool { return a.ID != "" && (a.Role == "member" || a.Role == "admin") }

// Admin reports whether site administration is allowed.
func (a Actor) Admin() bool { return a.Active() && a.Role == "admin" }

// Scoped checks ordinary configuration access, including the narrower execution rule.
func (a Actor) Scoped(action Action, scope, owner string) bool {
	if !a.Active() {
		return false
	}
	own, global := a.ID == owner, scope == "global"
	switch action {
	case List, Read:
		return own || global || a.Admin()
	case Create:
		return own && (!global || a.Admin())
	case Delete:
		return own || a.Admin()
	case Update, Enable, Disable, Connect, Disconnect, Test, Sync:
		return own || global && a.Admin()
	case Execute:
		return own || global
	case Import:
		return own
	case Publish, Transfer:
		return a.Admin()
	case Unpublish:
		return global && (a.Admin() || own)
	}
	return false
}

// Site reports whether the resource is administered site-wide.
func Site(resource string) bool {
	return resource == "memory" || resource == "guardrails" || resource == "sandboxes"
}

// MayGrant checks the role ceiling before owner and scope restrictions.
func (a Actor) MayGrant(resource string, action Action) bool {
	return a.Active() && slices.Contains(Resources, resource) && slices.Contains(Actions, action) &&
		(!Site(resource) || a.Admin() || resource == "guardrails" && action == List)
}

// Delegated never inherits administrator access to another user's private rows.
func (a Actor) Delegated(resource string, action Action, scope, owner string) bool {
	if !a.MayGrant(resource, action) {
		return false
	}
	if Site(resource) {
		return true
	}
	if owner == a.ID {
		return scope == "private" || scope == "global" && (action == List || action == Read)
	}
	return resource != "im_connections" && scope == "global" && (action == List || action == Read)
}

// Capabilities exposes the role ceiling to the grant editor.
func (a Actor) Capabilities() map[string][]string {
	out := map[string][]string{}
	for _, resource := range Resources {
		for _, act := range Actions {
			if a.MayGrant(resource, act) {
				out[resource] = append(out[resource], string(act))
			}
		}
	}
	return out
}

// Grants is the optional per-agent management policy.
type Grants struct {
	Enabled     bool     `json:"enabled"`
	Workflows   []Action `json:"workflows,omitempty"`
	Agents      []Action `json:"agents,omitempty"`
	Skills      []Action `json:"skills,omitempty"`
	Providers   []Action `json:"providers,omitempty"`
	MCP         []Action `json:"mcp,omitempty"`
	Definitions []Action `json:"im_definitions,omitempty"`
	Connections []Action `json:"im_connections,omitempty"`
	Guardrails  []Action `json:"guardrails,omitempty"`
	Memory      []Action `json:"memory,omitempty"`
	Sandboxes   []Action `json:"sandboxes,omitempty"`
}

// UnmarshalJSON rejects unknown resource names and actions.
func (g *Grants) UnmarshalJSON(data []byte) error {
	keys := json.NewDecoder(bytes.NewReader(data))
	if delim, err := keys.Token(); err != nil || delim != json.Delim('{') {
		return errors.New("expected a management permission object")
	}
	seen := map[string]bool{}
	for keys.More() {
		raw, err := keys.Token()
		key, ok := raw.(string)
		if err != nil || !ok || seen[key] || key != "enabled" && !slices.Contains(Resources, key) {
			return errors.New("invalid or duplicate management resource")
		}
		seen[key] = true
		var value json.RawMessage
		if err := keys.Decode(&value); err != nil || string(value) == "null" {
			return errors.New("invalid management permission")
		}
	}
	type plain Grants
	var val plain
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	if err := d.Decode(&val); err != nil {
		return err
	}
	*g = Grants(val)
	return g.Validate(Actor{ID: "schema", Role: "admin"})
}

// For returns the explicit actions for one collection.
func (g *Grants) For(resource string) []Action {
	if g == nil {
		return nil
	}
	switch resource {
	case "agents":
		return g.Agents
	case "workflows":
		return g.Workflows
	case "skills":
		return g.Skills
	case "providers":
		return g.Providers
	case "mcp":
		return g.MCP
	case "im_definitions":
		return g.Definitions
	case "im_connections":
		return g.Connections
	case "guardrails":
		return g.Guardrails
	case "memory":
		return g.Memory
	case "sandboxes":
		return g.Sandboxes
	}
	return nil
}

// Allows checks the switch as well as the requested permission.
func (g *Grants) Allows(resource string, action Action) bool {
	return g != nil && g.Enabled && slices.Contains(g.For(resource), action)
}

// Validate refuses duplicates and grants above the actor’s role.
func (g *Grants) Validate(a Actor) error {
	if g == nil {
		return nil
	}
	for _, r := range Resources {
		for i, action := range g.For(r) {
			if !a.MayGrant(r, action) || slices.Contains(g.For(r)[:i], action) {
				return errors.New("invalid or unauthorized workbench permission")
			}
		}
	}
	return nil
}

// Demote drops all site privileges while preserving guardrail discovery.
func (g *Grants) Demote() {
	g.Memory = nil
	g.Sandboxes = nil
	canList := slices.Contains(g.Guardrails, List)
	g.Guardrails = nil
	if canList {
		g.Guardrails = []Action{List}
	}
}

// CanDecide accepts only login sessions and the shared local identity.
func CanDecide(kind string) bool { return kind == "session" || kind == "static" }
