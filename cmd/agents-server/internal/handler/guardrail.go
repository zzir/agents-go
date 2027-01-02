package handler

import (
	"encoding/json"
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/zzir/agents-go/cmd/agents-server/internal/guardrails"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
)

// GuardrailHandler serves CRUD and catalog endpoints for guardrails.
type GuardrailHandler struct {
	store    *store.GuardrailStore
	resolver *guardrails.Resolver
}

// NewGuardrailHandler returns a guardrail handler backed by the given store and
// resolver.
func NewGuardrailHandler(s *store.GuardrailStore, r *guardrails.Resolver) *GuardrailHandler {
	return &GuardrailHandler{store: s, resolver: r}
}

// List responds with every guardrail: stored (config included —
// invariant 2) and built-in (no id, fixed behavior).
//
//	@Summary	List guardrails
//	@Tags		guardrails
//	@Produce	json
//	@Success	200	{array}	guardrails.Def
//	@Security	BearerAuth
//	@ID			listGuardrails
//	@Router		/guardrails [get]
func (h *GuardrailHandler) List(c *gin.Context) error {
	items, err := h.resolver.List(c.Request.Context())
	if err != nil {
		return err
	}
	c.JSON(http.StatusOK, nonNilList(items))
	return nil
}

func validateGuardrail(g *store.Guardrail) error {
	if g.Name == "" || len(g.Stages) == 0 || g.Mode == "" {
		return badRequest("name, stages, and mode are required")
	}
	// Validate the stages, the mode and its config at save time.
	if err := guardrails.ValidateDef(g); err != nil {
		return badRequest(err.Error())
	}
	return nil
}

// Create persists a new guardrail definition.
//
//	@Summary		Create guardrail
//	@Description	stages: any of input|output|tool_input|tool_output; mode: regex|max_length|model; config: {pattern}, {max_length} or {policy,input_scope}.
//	@Tags			guardrails
//	@Accept			json
//	@Produce		json
//	@Param			guardrail	body		GuardrailInput	true	"Guardrail definition"
//	@Success		201			{object}	store.Guardrail
//	@Failure		400			{object}	ErrorResponse
//	@Failure		500			{object}	ErrorResponse
//	@Security		BearerAuth
//	@ID				createGuardrail
//	@Router			/guardrails [post]
func (h *GuardrailHandler) Create(c *gin.Context) error {
	if err := rejectCreateReview(c); err != nil {
		return err
	}
	var input GuardrailInput
	if err := decodeObject(c, &input, "name", "mode", "stages"); err != nil {
		return badRequest(err.Error())
	}
	g := input.row()

	if err := validateGuardrail(&g); err != nil {
		return err
	}

	if err := h.store.Create(c.Request.Context(), &g); err != nil {
		return err // duplicate (type, name) -> 409
	}
	created(c, g.ID, g)
	return nil
}

// Get responds with a single guardrail by ID.
//
//	@Summary	Get guardrail
//	@Tags		guardrails
//	@Produce	json
//	@Param		id	path		string	true	"Guardrail ID"
//	@Success	200	{object}	store.Guardrail
//	@Failure	404	{object}	ErrorResponse
//	@Failure	500	{object}	ErrorResponse
//	@Security	BearerAuth
//	@ID			getGuardrail
//	@Router		/guardrails/{id} [get]
func (h *GuardrailHandler) Get(c *gin.Context) error {
	g, err := h.store.Get(c.Request.Context(), c.Param("id"))
	if err != nil {
		return err
	}
	c.JSON(http.StatusOK, g)
	return nil
}

// Update overwrites a guardrail definition and responds with it.
//
//	@Summary	Update guardrail
//	@Tags		guardrails
//	@Accept		json
//	@Produce	json
//	@Param		id			path		string			true	"Guardrail ID"
//	@Param		guardrail	body		GuardrailInput	true	"Guardrail definition"
//	@Success	200			{object}	store.Guardrail
//	@Failure	400			{object}	ErrorResponse
//	@Failure	404			{object}	ErrorResponse
//	@Failure	500			{object}	ErrorResponse
//	@Security	BearerAuth
//
//	@Param		Expected-Revision	header	string	true	"Original configuration revision"
//
//	@ID			replaceGuardrail
//	@Router		/guardrails/{id} [put]
func (h *GuardrailHandler) Update(c *gin.Context) error {
	cur, err := h.store.Get(c.Request.Context(), c.Param("id"))
	if err != nil {
		return err
	}
	if err := requireReview(c, cur.ID, cur.EditVersion, ""); err != nil {
		return err
	}
	var input GuardrailInput
	if err := decodeObject(c, &input, "name", "mode", "stages"); err != nil {
		return badRequest(err.Error())
	}
	g := input.row()

	if err := validateGuardrail(&g); err != nil {
		return err
	}
	ctx := c.Request.Context()
	id := c.Param("id")
	if err := h.store.Update(ctx, id, &g); err != nil {
		return err // duplicate (type, name) -> 409, not-found -> 404
	}
	c.JSON(http.StatusOK, g)
	return nil
}

// Delete removes a guardrail by ID.
//
//	@Summary	Delete guardrail
//	@Tags		guardrails
//	@Param		id	path	string	true	"Guardrail ID"
//	@Success	204	"deleted"
//	@Failure	404	{object}	ErrorResponse
//	@Failure	500	{object}	ErrorResponse
//	@Security	BearerAuth
//
//	@Param		Expected-Revision	header	string	true	"Original configuration revision"
//
//	@ID			deleteGuardrail
//	@Router		/guardrails/{id} [delete]
func (h *GuardrailHandler) Delete(c *gin.Context) error {
	cur, err := h.store.Get(c.Request.Context(), c.Param("id"))
	if err != nil {
		return err
	}
	if err := requireReview(c, cur.ID, cur.EditVersion, ""); err != nil {
		return err
	}
	if err := h.store.Delete(c.Request.Context(), c.Param("id")); err != nil {
		return err
	}
	c.Status(http.StatusNoContent)
	return nil
}

// GuardrailInput accepts only editable fields.
type GuardrailInput struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Stages      []string        `json:"stages"`
	Mode        string          `json:"mode"`
	Config      json.RawMessage `json:"config,omitempty" swaggertype:"object"`
}

func (in GuardrailInput) row() store.Guardrail {
	return store.Guardrail{
		Name:        in.Name,
		Description: in.Description,
		Stages:      in.Stages,
		Mode:        in.Mode,
		Config:      in.Config,
	}
}
