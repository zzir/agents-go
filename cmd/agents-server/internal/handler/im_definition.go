package handler

import (
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/zzir/agents-go/cmd/agents-server/internal/server"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
)

// IMDefinitionInput contains the only behavior fields eligible for sharing.
type IMDefinitionInput struct {
	Name          string `json:"name" minLength:"1" maxLength:"35"`
	Description   string `json:"description" maxLength:"300"`
	ResponseMode  string `json:"response_mode" enums:"passive,active"`
	AgentConfigID string `json:"agent_config_id"`
}

type imDefinitionUpdate struct {
	IMDefinitionInput
	Version int `json:"version"`
}

type imDefinitionScopeChange struct {
	Scope   string `json:"scope" enums:"global,private"`
	Version int    `json:"version"`
}

func definitionScope(d *store.IMDefinition) (string, string) { return d.Scope, d.OwnerID }

func (in *IMDefinitionInput) apply(d *store.IMDefinition) {
	d.Name, d.Description = in.Name, in.Description
	d.ResponseMode, d.AgentConfigID = in.ResponseMode, in.AgentConfigID
}

func definitionError(err error) error {
	if errors.Is(err, store.ErrIMAccess) {
		return badRequest(err.Error())
	}
	return err
}

// ListDefinitions lists visible behavior definitions without connection data.
//
//	@Summary	List visible IM definitions
//	@Tags		im
//	@Produce	json
//	@Success	200	{array}	store.IMDefinition
//	@Security	BearerAuth
//	@ID			listImDefinitions
//	@Router		/im/definitions [get]
func (h *IMHandler) ListDefinitions(c *gin.Context) error {
	list, err := listVisible(c, h.st.IM.Definitions())
	if err != nil {
		return err
	}
	c.JSON(http.StatusOK, list)
	return nil
}

// GetDefinition returns a readable definition.
//
//	@Summary	Get an IM definition
//	@Tags		im
//	@Produce	json
//	@Param		id	path		string	true	"Definition ID"
//	@Success	200	{object}	store.IMDefinition
//	@Failure	404	{object}	ErrorResponse
//	@Security	BearerAuth
//	@ID			getImDefinition
//	@Router		/im/definitions/{id} [get]
func (h *IMHandler) GetDefinition(c *gin.Context) error {
	d, err := gatedRow(c, h.st.IM.Definitions(), definitionScope, visibleRow)
	if err != nil {
		return err
	}
	c.JSON(http.StatusOK, d)
	return nil
}

// CreateDefinition creates a private copy under the caller's identity.
//
//	@Summary	Create a private IM definition
//	@Tags		im
//	@Accept		json
//	@Produce	json
//	@Param		definition	body		IMDefinitionInput	true	"Reusable behavior"
//	@Success	201			{object}	store.IMDefinition
//	@Failure	400,409		{object}	ErrorResponse
//	@Security	BearerAuth
//	@ID			createImDefinition
//	@Router		/im/definitions [post]
func (h *IMHandler) CreateDefinition(c *gin.Context) error {
	var in IMDefinitionInput
	if !decodeIMSettings(c, &in) {
		return badRequest("invalid IM definition")
	}
	owner, _, err := callerScope(c)
	if err != nil {
		return err
	}
	d := &store.IMDefinition{OwnerID: owner}
	in.apply(d)
	if err := h.st.IM.CreateDefinition(c.Request.Context(), d); err != nil {
		return definitionError(err)
	}
	created(c, d.ID, d)
	return nil
}

func (h *IMHandler) reviewedDefinition(c *gin.Context, version int, gate func(*gin.Context, string, string) error) (*store.IMDefinition, error) {
	d, err := gatedRow(c, h.st.IM.Definitions(), definitionScope, gate)
	if err != nil {
		return nil, err
	}
	if version < 1 {
		return nil, badRequest("version is required")
	}
	if version != d.Version {
		return nil, store.ErrIMConflict
	}
	return d, nil
}

// UpdateDefinition updates behavior without modifying any installed connection.
//
//	@Summary	Replace IM behavior at the supplied version
//	@Tags		im
//	@Accept		json
//	@Produce	json
//	@Param		id				path		string				true	"Definition ID"
//	@Param		definition		body		imDefinitionUpdate	true	"Reusable behavior and version"
//	@Success	200				{object}	store.IMDefinition
//	@Failure	400,403,404,409	{object}	ErrorResponse
//	@Security	BearerAuth
//	@ID			replaceImDefinition
//	@Router		/im/definitions/{id} [put]
func (h *IMHandler) UpdateDefinition(c *gin.Context) error {
	var req imDefinitionUpdate
	if !decodeIMSettings(c, &req) {
		return badRequest("invalid IM definition")
	}
	d, err := h.reviewedDefinition(c, req.Version, editableRow)
	if err != nil {
		return err
	}
	req.apply(d)
	if err := h.st.IM.UpdateDefinition(c.Request.Context(), d); err != nil {
		return definitionError(err)
	}
	c.JSON(http.StatusOK, d)
	return nil
}

// SetDefinitionScope publishes or withdraws a definition.
//
//	@Summary		Change IM definition visibility
//	@Description	Administrators can publish definitions using global agents. Administrators and authors can withdraw them. Existing connections retain their reviewed copies.
//	@Tags			im
//	@Accept			json
//	@Produce		json
//	@Param			id				path		string					true	"Definition ID"
//	@Param			scope			body		imDefinitionScopeChange	true	"Target scope and version"
//	@Success		200				{object}	store.IMDefinition
//	@Failure		400,403,404,409	{object}	ErrorResponse
//	@Security		BearerAuth
//	@ID				setImDefinitionScope
//	@Router			/im/definitions/{id}/scope [patch]
func (h *IMHandler) SetDefinitionScope(c *gin.Context) error {
	var req imDefinitionScopeChange
	if !decodeIMSettings(c, &req) || (req.Scope != store.ScopePrivate && req.Scope != store.ScopeGlobal) {
		return badRequest("choose private or global scope")
	}
	d, err := h.reviewedDefinition(c, req.Version, func(c *gin.Context, scope, owner string) error {
		return scopeChangeAllowed(c, req.Scope, scope, owner)
	})
	if err != nil {
		return err
	}
	if err := h.st.IM.SetDefinitionScope(c.Request.Context(), d, req.Scope); err != nil {
		return definitionError(err)
	}
	server.SetAuditDetail(c, "scope="+req.Scope)
	c.JSON(http.StatusOK, d)
	return nil
}

// DeleteDefinition deletes the source while preserving all existing connections.
//
//	@Summary	Delete an IM definition
//	@Tags		im
//	@Param		id		path	string	true	"Definition ID"
//	@Param		version	query	int		true	"Current definition version"
//	@Success	204
//	@Failure	400,403,404,409	{object}	ErrorResponse
//	@Security	BearerAuth
//	@ID			deleteImDefinition
//	@Router		/im/definitions/{id} [delete]
func (h *IMHandler) DeleteDefinition(c *gin.Context) error {
	v, err := queryInt(c, "version")
	if err != nil {
		return badRequest("version is required")
	}
	d, err := h.reviewedDefinition(c, v, deletableRow)
	if err != nil {
		return err
	}
	if err := h.st.IM.DeleteDefinition(c.Request.Context(), d); err != nil {
		return err
	}
	c.Status(http.StatusNoContent)
	return nil
}
