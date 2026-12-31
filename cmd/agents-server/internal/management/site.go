package management

import (
	"encoding/json"
	"strings"

	"github.com/zzir/agents-go/agents/memory"
	"github.com/zzir/agents-go/cmd/agents-server/internal/authz"
	"github.com/zzir/agents-go/cmd/agents-server/internal/guardrails"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
)

// Guardrail is a user-defined rule with typed policy settings.
type Guardrail struct {
	Name        string                `json:"name"`
	Description string                `json:"description,omitempty"`
	Mode        string                `json:"mode"`
	Stages      []string              `json:"stages"`
	Config      store.GuardrailConfig `json:"config"`
}

func ruleView(g *store.Guardrail) Guardrail {
	var cfg store.GuardrailConfig
	_ = json.Unmarshal(g.Config, &cfg)
	return Guardrail{g.Name, g.Description, g.Mode, g.Stages, cfg}
}

func (c *change) guardrail() error {
	s := store.NewGuardrailStore(c.tx)
	g := &store.Guardrail{ID: c.id}
	if c.op != authz.Create {
		prev, err := s.Get(c.ctx, c.id)
		if err != nil {
			return err
		}
		g = prev
		c.pin(digest(g))
	}
	before := ruleView(g)
	v := ruleView(g)
	if c.op != authz.Delete && decode(c.fields, &v) != nil {
		return ErrInvalid
	}
	v.Name = strings.TrimSpace(v.Name)
	if c.op != authz.Create {
		if err := c.references("guardrails", g.Name, c.op == authz.Delete || v.Name != g.Name); err != nil {
			return err
		}
	}
	if c.op == authz.Delete {
		c.show(before, nil)
		return s.Delete(c.ctx, c.id)
	}
	g.Name, g.Description, g.Mode, g.Stages = v.Name, v.Description, v.Mode, v.Stages
	g.Config, _ = json.Marshal(v.Config)
	if g.Name == "" || guardrails.ValidateDef(g) != nil {
		return ErrInvalid
	}
	c.effect("Site rule. All agents using this name follow the saved policy.")
	c.show(before, ruleView(g))
	if c.op == authz.Create {
		return s.Create(c.ctx, g)
	}
	return s.Update(c.ctx, g.ID, g)
}

// File uses global/path or agent/<agent ID>/path. Updates use the ID as the path.
type File struct {
	Path    string `json:"path,omitempty"`
	Content string `json:"content"`
}

func fileScope(id string) (store.MemoryScope, string, error) {
	prefix, key, ok := strings.Cut(id, "/")
	sc := store.MemoryScope{Kind: prefix}
	if prefix == store.MemoryScopeAgent {
		sc.ID, key, ok = strings.Cut(key, "/")
		if !store.IsID(sc.ID) {
			return sc, "", ErrInvalid
		}
	} else if prefix != store.MemoryScopeGlobal {
		return sc, "", ErrInvalid
	}
	if !ok || memory.ValidKey(strings.TrimSuffix(key, "/")) != nil {
		return sc, "", ErrInvalid
	}
	return sc, key, nil
}

func (c *change) file() error {
	var patch File
	if c.op != authz.Delete {
		var values map[string]json.RawMessage
		if decode(c.fields, &patch) != nil || json.Unmarshal(c.fields, &values) != nil || values["content"] == nil || c.op == authz.Update && values["path"] != nil {
			return ErrInvalid
		}
		if c.op == authz.Create {
			c.id = patch.Path
		} else if patch.Path != "" {
			return ErrInvalid
		}
	}
	sc, key, err := fileScope(c.id)
	if err != nil || !store.AccessStillValid(c.ctx, c.tx, c.actor, "memory", c.op, c.id) {
		return ErrInvalid
	}
	if sc.Kind == store.MemoryScopeAgent {
		a, err := store.NewAgentConfigStore(c.tx).Get(c.ctx, sc.ID)
		if err != nil || a.Behavior.Management != nil {
			return ErrInvalid
		}
		c.pin(a)
	} else {
		c.effect("Global memory can affect every agent using memory.")
	}
	c.preview.Scope = sc.Kind
	s := store.NewMemoryStore(c.tx)
	files, err := s.ListInfo(c.ctx, sc)
	if err != nil {
		return err
	}
	ch := memory.Change{Op: "write", Key: key, Text: patch.Content}
	if c.op == authz.Delete {
		ch.Op = "delete"
	}
	ch.Expected = memory.TargetVersions(ch, files)
	if (c.op == authz.Create) != (len(ch.Expected) == 0) {
		return ErrInvalid
	}
	c.pin(ch.Expected)
	var before any = ch.Expected
	if c.op == authz.Update {
		old, err := s.GetByKey(c.ctx, sc, key)
		if err != nil {
			return err
		}
		before = File{Path: c.id, Content: old.Content}
	}
	if c.op == authz.Delete {
		before = map[string]any{"files": ch.Expected}
	}
	patch.Path = c.id
	c.show(before, patch)
	row := &store.Memory{ScopeKind: sc.Kind, ScopeID: sc.ID, Key: key, OwnerID: c.actor.ID, WrittenBy: store.MemoryWrittenByUser}
	if err := s.ApplyAs(c.ctx, row, c.actor.Admin(), ch); err != nil {
		return err
	}
	if c.op != authz.Delete {
		saved, err := s.GetByKey(c.ctx, sc, key)
		if err != nil {
			return err
		}
		c.revision = saved.Version()
	}
	return nil
}

func (q query) files() ([]summary, error) {
	var rows []store.Memory
	allowed := q.tx.NewSelect().Model((*store.AgentConfig)(nil)).ColumnExpr("CAST(id AS TEXT)").Where("scope=? AND owner_id=?", store.ScopePrivate, q.actor.ID)
	err := q.tx.NewSelect().Model(&rows).Column("scope_kind", "scope_id", "key").Where("(scope_kind='global' AND scope_id='') OR (scope_kind='agent' AND scope_id IN (?))", allowed).Scan(q.ctx)
	if err != nil {
		return nil, err
	}
	list := []summary{}
	for _, m := range rows {
		path := m.ScopeKind + "/"
		if m.ScopeID != "" {
			path += m.ScopeID + "/"
		}
		list = append(list, summary{path + m.Key, m.Key, m.ScopeKind})
	}
	return list, nil
}
