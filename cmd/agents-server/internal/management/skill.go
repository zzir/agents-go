package management

import (
	"github.com/zzir/agents-go/cmd/agents-server/internal/authz"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
	"github.com/zzir/agents-go/skills"
)

// Skill takes one complete SKILL.md document, including its frontmatter.
type Skill struct {
	Content string `json:"content"`
}

func (c *change) skill() error {
	s := store.NewSkillStore(c.tx)
	sk := &store.Skill{ID: c.id, Scope: store.ScopePrivate, OwnerID: c.actor.ID}
	if c.op != authz.Create {
		old, err := s.Get(c.ctx, c.id)
		if err != nil {
			return err
		}
		sk = old
		c.pin(*old)
		if err := c.references("skills", sk.ID, c.op == authz.Delete); err != nil {
			return err
		}
	}
	c.effect("Ordinary agents using automatic skill discovery may see a different catalog. Slack and management runs use explicit selections.")
	if c.op == authz.Delete {
		c.show(Skill{sk.Content}, nil)
		return s.DeleteOwnedBy(c.ctx, sk.ID, sk.OwnerID)
	}
	var v Skill
	if decode(c.fields, &v) != nil || len(v.Content) > 256<<10 {
		return ErrInvalid
	}
	meta, err := skills.Parse([]byte(v.Content))
	if err != nil {
		return ErrInvalid
	}
	if sk.SourceRepo != "" && sk.Content != v.Content {
		sk.Detached = true
		c.effect("Detach this imported document from repository synchronization. Keep its source and group.")
	}
	c.show(Skill{sk.Content}, v)
	sk.Name, sk.Description, sk.Content = meta.Name, meta.Description, v.Content
	if c.op == authz.Create {
		err = s.Create(c.ctx, sk)
	} else {
		err = s.Update(c.ctx, sk.ID, sk, nil)
	}
	if err != nil {
		return err
	}
	chosen, err := s.GetByNameFor(c.ctx, sk.QualifiedName(), sk.OwnerID)
	if err != nil || chosen.ID != sk.ID {
		return ErrInvalid
	}
	return nil
}
