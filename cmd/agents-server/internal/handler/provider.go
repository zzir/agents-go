package handler

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	openaisdk "github.com/openai/openai-go/v4"

	"github.com/zzir/agents-go/cmd/agents-server/internal/providers"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
)

// ProviderHandler serves CRUD endpoints for provider endpoints and their
// credentials — the ONLY surface a model-API key crosses.
type ProviderHandler struct {
	store *store.ProviderStore
	// oauth runs a provider's ChatGPT login (chatgpt_oauth.go).
	oauth  *providers.ChatGPTOAuth
	models modelListCache
}

// NewProviderHandler returns a handler backed by the given store and the
// ChatGPT OAuth manager its login routes run on.
func NewProviderHandler(s *store.ProviderStore, oauth *providers.ChatGPTOAuth) *ProviderHandler {
	return &ProviderHandler{store: s, oauth: oauth}
}

// modelListCache keeps a provider's live model list for modelListTTL, keyed by
// the row and its last change, so an edited key asks again.
type modelListCache struct {
	mu      sync.Mutex
	entries map[string]modelListEntry
}

type modelListEntry struct {
	models []providers.ModelInfo
	at     time.Time
}

const modelListTTL = 10 * time.Minute

func (c *modelListCache) get(key string) ([]providers.ModelInfo, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.entries[key]
	if !ok || time.Since(e.at) > modelListTTL {
		return nil, false
	}
	return e.models, true
}

func (c *modelListCache) put(key string, models []providers.ModelInfo) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.entries == nil {
		c.entries = map[string]modelListEntry{}
	}
	// An edited provider's old key is never asked for again: drop what expired.
	maps.DeleteFunc(c.entries, func(_ string, e modelListEntry) bool { return time.Since(e.at) > modelListTTL })
	c.entries[key] = modelListEntry{models: models, at: time.Now()}
}

// errModelListNeedsKey is a listing asked of a provider with no API key to
// ask with — a ChatGPT login's token does not list models.
var errModelListNeedsKey = errors.New("model listing needs an API key")
var errManualModel = errors.New("this provider uses a manually entered model ID")

// listModels answers the provider's live model list, from the cache when
// fresh; the error is the backend's, with the key never in it.
func (h *ProviderHandler) listModels(ctx context.Context, pv *store.Provider) ([]providers.ModelInfo, error) {
	def, err := providers.DefFor(pv.Type)
	if err != nil {
		return nil, err
	}
	if pv.AuthMode == providers.AuthModeChatGPTLogin || pv.APIKey == "" {
		return nil, errModelListNeedsKey
	}
	if def.ListModels == nil {
		return nil, errManualModel
	}
	key := pv.Revision
	if models, ok := h.models.get(key); ok {
		return models, nil
	}
	models, err := def.ListModels(ctx, pv.APIKey, pv.BaseURL)
	if err != nil {
		return nil, providerFailure(err)
	}
	models = nonNilList(models)
	h.models.put(key, models)
	return models, nil
}

// providerFailure is what a failed listing tells the caller: the status the
// provider answered or that it was unreachable — never the URL, body or key.
func providerFailure(err error) error {
	if oe, ok := errors.AsType[*openaisdk.Error](err); ok && oe.Response != nil {
		return fmt.Errorf("the provider answered %d %s", oe.Response.StatusCode, http.StatusText(oe.Response.StatusCode))
	}
	if strings.Contains(strings.ToLower(err.Error()), "context deadline exceeded") {
		return errors.New("the endpoint did not answer in time")
	}
	return errors.New("the endpoint could not be reached")
}

// Models answers the provider's live model list.
//
//	@Summary		List a provider's models
//	@Description	Returns model IDs from the provider's /models endpoint. The server caches the list for ten minutes per saved row. Returns 409 without an API key and 502 if the provider refuses or cannot be reached.
//	@Tags			providers
//	@Produce		json
//	@Param			id	path		string	true	"Provider ID"
//	@Success		200	{array}		providers.ModelInfo
//	@Failure		404	{object}	ErrorResponse
//	@Failure		409	{object}	ErrorResponse	"no API key to list with"
//	@Failure		502	{object}	ErrorResponse	"the provider refused or is unreachable"
//	@Security		BearerAuth
//	@ID				listProviderModels
//	@Router			/providers/{id}/models [get]
func (h *ProviderHandler) Models(c *gin.Context) error {
	pv, err := gatedRow(c, h.store.CrudStore, providerScope, visibleRow)
	if err != nil {
		return err
	}
	models, err := h.listModels(c.Request.Context(), pv)
	if err != nil {
		if errors.Is(err, errModelListNeedsKey) || errors.Is(err, errManualModel) {
			return conflict(err.Error())
		}
		return upstream(err.Error())
	}
	c.JSON(http.StatusOK, models)
	return nil
}

// providerTestReq is Test's optional body.
type providerTestReq struct {
	// Decision sends one synthetic classification to the supplied model.
	Decision bool `json:"decision,omitempty"`
	// Model selects the decision model or checks for a model in the listing.
	Model string `json:"model,omitempty"`
}

// providerTestResp is what a provider test answers.
type providerTestResp struct {
	Decision  *providers.Decision `json:"decision,omitempty"`
	ElapsedMS int64               `json:"elapsed_ms,omitempty"`
	OK        bool                `json:"ok"`
	// Detail says what was checked; it never carries the key.
	Detail string `json:"detail,omitempty"`
	// ModelCount is how many models the provider listed.
	ModelCount int `json:"model_count,omitempty"`
	// ModelFound, with a model in the request, says whether the listing names it.
	ModelFound *bool `json:"model_found,omitempty"`
}

// Test checks the provider's key and endpoint by listing its models.
//
//	@Summary		Test a provider
//	@Description	Lists models or reports ChatGPT sign-in status. With decision=true and a model ID, the owner or a global provider admin can send one billable synthetic classification.
//	@Tags			providers
//	@Accept			json
//	@Produce		json
//	@Param			id		path		string			true	"Provider ID"
//	@Param			body	body		providerTestReq	false	"A model to look for"
//	@Success		200		{object}	providerTestResp
//	@Failure		404		{object}	ErrorResponse
//	@Failure		502		{object}	ErrorResponse	"the key was refused or the endpoint is unreachable"
//	@Security		BearerAuth
//
//	@Param			Expected-Revision	header	string	true	"Original configuration revision"
//
//	@ID				testProvider
//	@Router			/providers/{id}/test [post]
func (h *ProviderHandler) Test(c *gin.Context) error {
	pv, err := gatedRow(c, h.store.CrudStore, providerScope, visibleRow)
	if err != nil {
		return err
	}
	if err := reviewScoped(c, pv, false); err != nil {
		return err
	}
	var req providerTestReq
	if err := bindOptional(c, &req); err != nil {
		return err
	}
	if req.Decision {
		if err := editableRow(c, pv.Scope, pv.OwnerID); err != nil {
			return err
		}
		if strings.TrimSpace(req.Model) == "" || providers.ValidateDecision(*pv) != nil {
			return badRequest("select a decision model and an API key provider supporting decisions")
		}
		ctx, cancel := context.WithTimeout(c.Request.Context(), 10*time.Second)
		defer cancel()
		started := time.Now()
		answer, err := providers.Decide(ctx, *pv, req.Model, "The package arrived on Friday.", "What arrived?", []providers.Choice{{Value: "package", Description: "A package"}, {Value: "letter", Description: "A letter"}})
		if err != nil {
			return upstream("decision unavailable")
		}
		c.Header("Cache-Control", "no-store")
		c.JSON(http.StatusOK, providerTestResp{OK: answer.Choice == "package", Decision: &answer, ElapsedMS: time.Since(started).Milliseconds()})
		return nil
	}
	if pv.AuthMode == providers.AuthModeChatGPTLogin {
		if pv.ChatGPTToken == "" {
			c.JSON(http.StatusOK, providerTestResp{OK: false, Detail: "chatgpt_not_logged_in"})
			return nil
		}
		c.JSON(http.StatusOK, providerTestResp{OK: true, Detail: "chatgpt_logged_in"})
		return nil
	}
	if pv.Type == providers.TypeSystemOne {
		return badRequest("test a decision model with decision=true and a model ID")
	}
	models, err := h.listModels(c.Request.Context(), pv)
	if err != nil {
		return upstream(err.Error())
	}
	resp := providerTestResp{OK: true, Detail: fmt.Sprintf("listed %d models", len(models)), ModelCount: len(models)}
	if req.Model != "" {
		found := false
		for _, m := range models {
			if m.ID == req.Model {
				found = true
				break
			}
		}
		resp.ModelFound = &found
		if !found {
			resp.Detail += "; " + req.Model + " is not among them"
		}
	}
	c.JSON(http.StatusOK, resp)
	return nil
}

// ProviderInput holds the editable fields of a provider.
type ProviderInput struct {
	Name string `json:"name"`
	// Type selects openai (default), chat_completions or system_one.
	Type string `json:"type,omitempty"`
	// AuthMode defaults to API key. Only "openai" supports "chatgpt_login".
	AuthMode string `json:"auth_mode,omitempty"`
	// APIKey is write-only: the ******** mask keeps the stored key.
	APIKey  string `json:"api_key,omitempty"`
	BaseURL string `json:"base_url,omitempty"`
}
type providerReq struct {
	ProviderInput
	Scope string `json:"scope,omitempty"`
}

func (r *providerReq) toModel() *store.Provider {
	return &store.Provider{Name: r.Name, Type: r.Type, AuthMode: r.AuthMode, APIKey: r.APIKey, BaseURL: r.BaseURL, Scope: r.Scope}
}

// bind decodes and validates an incoming provider body, reporting the failure
// itself. Type and auth mode are the provider registry's answer.
func (h *ProviderHandler) bind(c *gin.Context) (*store.Provider, error) {
	var req providerReq
	var err error
	if c.Request.Method == http.MethodPut {
		err = decodeObject(c, &req.ProviderInput, "name")
	} else {
		err = decodeObject(c, &req, "name")
	}
	if err != nil {
		return nil, badRequest(err.Error())
	}
	pv := req.toModel()
	if err := store.NormalizeProvider(pv); err != nil {
		return nil, badRequest(err.Error())
	}
	if err := providers.Validate(pv); err != nil {
		return nil, badRequest(err.Error())
	}
	return pv, nil
}

// List responds with every provider, keys masked.
//
//	@Summary	List providers
//	@Tags		providers
//	@Produce	json
//	@Success	200	{array}		store.Provider
//	@Failure	500	{object}	ErrorResponse
//	@Security	BearerAuth
//	@ID			listProviders
//	@Router		/providers [get]
func (h *ProviderHandler) List(c *gin.Context) error {
	list, err := listVisible(c, h.store.CrudStore)
	if err != nil {
		return err
	}
	for i := range list {
		sanitizeProvider(&list[i])
	}
	c.JSON(http.StatusOK, list)
	return nil
}

// Get responds with one provider, key masked.
//
//	@Summary	Get a provider
//	@Tags		providers
//	@Produce	json
//	@Param		id	path		string	true	"Provider ID"
//	@Success	200	{object}	store.Provider
//	@Failure	404	{object}	ErrorResponse
//	@Security	BearerAuth
//	@ID			getProvider
//	@Router		/providers/{id} [get]
func (h *ProviderHandler) Get(c *gin.Context) error {
	pv, err := gatedRow(c, h.store.CrudStore, providerScope, visibleRow)
	if err != nil {
		return err
	}
	sanitizeProvider(pv)
	c.JSON(http.StatusOK, pv)
	return nil
}

// providerScope reads a provider's (scope, owner) pair for the scoped-CRUD gates.
func providerScope(p *store.Provider) (string, string) { return p.Scope, p.OwnerID }

// scopeReq is the body of every POST /:id/scope — the promotion/demotion act
// (decisions §5.29): promote is admin-only, demote is the admin's or the owner's.
type scopeReq struct {
	Scope string `json:"scope" binding:"required"`
}

// bindScope decodes and validates a scope-change body.
func bindScope(c *gin.Context) (string, error) {
	var req scopeReq
	if err := decodeObject(c, &req, "scope"); err != nil || (req.Scope != store.ScopeGlobal && req.Scope != store.ScopePrivate) {
		return "", badRequest(`scope must be "global" or "private"`)
	}
	return req.Scope, nil
}

// sameScope refuses a /scope request naming the scope the row already holds
// (decisions §5.29): 409.
func sameScope(kind, current, requested string) error {
	if current == requested {
		return conflict(kind + " is already " + requested)
	}
	return nil
}

// SetScope promotes a provider to global or demotes it back to its author's
// private set; DemoteToPrivate carries the foreign-reference guard.
//
//	@Summary	Change a provider's scope
//	@Tags		providers
//	@Accept		json
//	@Param		id		path	string		true	"Provider ID"
//	@Param		scope	body	scopeReq	true	"global or private"
//	@Success	204
//	@Failure	400	{object}	ErrorResponse
//	@Failure	409	{object}	ErrorResponse	"name collision in the target scope, or referencing agents block the demote"
//	@Security	BearerAuth
//
//	@Param		Expected-Revision	header	string	true	"Original configuration revision"
//
//	@ID			setProviderScope
//	@Router		/providers/{id}/scope [post]
func (h *ProviderHandler) SetScope(c *gin.Context) error {
	return setScope(c, h.store.CrudStore, "provider", providerScope, nil,
		func(ctx context.Context, id, scope, owner string) error {
			if scope == store.ScopeGlobal {
				return h.store.SetScope(ctx, id, scope, owner)
			}
			refs, err := h.store.DemoteToPrivate(ctx, id, owner)
			if err == nil && refs > 0 {
				return conflict(fmt.Sprintf("%d agent(s) outside the owner's private set still reference this provider; repoint them first", refs))
			}
			return err
		})
}

// SetOwner transfers the provider, credential included, to another account
// (admin); refused while the move would strand an agent that references it.
//
//	@Summary	Reassign a provider's owner (admin)
//	@Tags		providers
//	@Accept		json
//	@Param		id		path	string			true	"Provider ID"
//	@Param		body	body	SetOwnerRequest	true	"The new owner"
//	@Success	204
//	@Failure	400	{object}	ErrorResponse	"malformed body, or no such user"
//	@Failure	409	{object}	ErrorResponse	"name collision, or referencing agents block the transfer"
//	@Security	BearerAuth
//
//	@Param		Expected-Revision	header	string	true	"Original configuration revision"
//
//	@ID			setProviderOwner
//	@Router		/providers/{id}/owner [put]
func (h *ProviderHandler) SetOwner(c *gin.Context) error {
	return setOwner(c, func(ctx context.Context, id, userID string) error {
		row, err := h.store.Get(ctx, id)
		if err != nil {
			return err
		}
		if err := reviewScoped(c, row, false); err != nil {
			return err
		}
		ctx = c.Request.Context()
		refs, err := h.store.TransferOwner(ctx, id, userID)
		if err == nil && refs > 0 {
			return conflict(fmt.Sprintf("%d agent(s) outside the new owner's private set reference this provider; repoint them first", refs))
		}
		return err
	})
}

// Create stores a new provider.
//
//	@Summary	Create a provider
//	@Tags		providers
//	@Accept		json
//	@Produce	json
//	@Param		provider	body		providerReq	true	"Provider"
//	@Success	201			{object}	store.Provider
//	@Failure	400			{object}	ErrorResponse
//	@Failure	409			{object}	ErrorResponse	"duplicate name"
//	@Security	BearerAuth
//	@ID			createProvider
//	@Router		/providers [post]
func (h *ProviderHandler) Create(c *gin.Context) error {
	if err := rejectCreateReview(c); err != nil {
		return err
	}
	pv, err := h.bind(c)
	if err != nil {
		return err
	}
	if err := stampCreateScope(c, &pv.Scope, &pv.OwnerID); err != nil {
		return err
	}
	// There is no stored value yet, so a mask sentinel resolves to empty.
	pv.APIKey = resolveSecret(pv.APIKey, "")
	if err := h.store.Create(c.Request.Context(), pv); err != nil {
		return err // duplicate name -> 409
	}
	sanitizeProvider(pv)
	created(c, pv.ID, pv)
	return nil
}

// Update overwrites a provider.
//
//	@Summary		Update a provider
//	@Description	A masked api_key keeps the stored one — but only while the destination (type + base_url) is unchanged, since the stored key belongs to that destination.
//	@Tags			providers
//	@Accept			json
//	@Produce		json
//	@Param			id			path		string			true	"Provider ID"
//	@Param			provider	body		ProviderInput	true	"Provider"
//	@Success		200			{object}	store.Provider
//	@Failure		400			{object}	ErrorResponse
//	@Failure		404			{object}	ErrorResponse
//	@Failure		409			{object}	ErrorResponse	"duplicate name"
//	@Security		BearerAuth
//
//	@Param			Expected-Revision	header	string	true	"Original configuration revision"
//
//	@ID				replaceProvider
//	@Router			/providers/{id} [put]
func (h *ProviderHandler) Update(c *gin.Context) error {
	pv, err := h.bind(c)
	if err != nil {
		return err
	}
	id := c.Param("id")
	cur, err := gatedRow(c, h.store.CrudStore, providerScope, editableRow)
	if err != nil {
		return err
	}
	if err := reviewScoped(c, cur, false); err != nil {
		return err
	}
	ctx := c.Request.Context()
	// The mask resolves against the stored row inside the transaction, only
	// for the destination the key was stored for — invariant 9.
	err = h.store.Update(ctx, id, pv, ownershipGuard(cur.Scope, cur.OwnerID, providerScope,
		func(prev *store.Provider) error {
			pv.Scope, pv.OwnerID = prev.Scope, prev.OwnerID
			if pv.APIKey == SecretMask && prev.APIKey != "" &&
				!providers.SameEndpoint(prev.Type, prev.BaseURL, pv.Type, pv.BaseURL) {
				return badRequest("type or base_url changed: the stored api_key belongs to the previous destination — replace it or clear it")
			}
			pv.APIKey = resolveSecret(pv.APIKey, prev.APIKey)
			return nil
		}))
	if err != nil {
		return err // duplicate name -> 409, not-found -> 404
	}
	sanitizeProvider(pv)
	c.JSON(http.StatusOK, pv)
	return nil
}

// Delete removes a provider nothing references.
//
//	@Summary		Delete a provider
//	@Description	Refuses with 409 while an agent still references it — repoint or delete those first.
//	@Tags			providers
//	@Param			id	path	string	true	"Provider ID"
//	@Success		204
//	@Failure		404	{object}	ErrorResponse
//	@Failure		409	{object}	ErrorResponse	"still referenced"
//	@Security		BearerAuth
//
//	@Param			Expected-Revision	header	string	true	"Original configuration revision"
//
//	@ID				deleteProvider
//	@Router			/providers/{id} [delete]
func (h *ProviderHandler) Delete(c *gin.Context) error {
	cur, err := gatedRow(c, h.store.CrudStore, providerScope, deletableRow)
	if err != nil {
		return err
	}
	if err := reviewScoped(c, cur, false); err != nil {
		return err
	}
	refs, err := h.store.DeleteIfUnreferenced(c.Request.Context(), c.Param("id"), cur.OwnerID)
	if err != nil {
		return err
	}
	if refs > 0 {
		return conflict(fmt.Sprintf("%d agent(s) still use this provider; repoint them first", refs))
	}
	c.Status(http.StatusNoContent)
	return nil
}
