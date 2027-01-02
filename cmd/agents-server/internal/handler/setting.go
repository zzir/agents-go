package handler

import (
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/zzir/agents-go/cmd/agents-server/internal/bridge"
	"github.com/zzir/agents-go/cmd/agents-server/internal/server"
	"github.com/zzir/agents-go/cmd/agents-server/internal/settings"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
)

// SettingHandler serves endpoints for reading and writing key-value settings.
type SettingHandler struct {
	store  *store.SettingStore
	stores *store.Stores
}

// NewSettingHandler returns a handler backed by the given store.
func NewSettingHandler(s *store.Stores) *SettingHandler {
	return &SettingHandler{store: s.Settings, stores: s}
}

// SettingView is a stored setting as the API returns it: the value (masked for
// secrets) and whether the registry still names the key.
type SettingView struct {
	Revision string `json:"revision"`
	Key      string `json:"key"`
	Value    string `json:"value"`
	// Unknown marks a row the registry does not define (a removed feature's).
	// Reads list it so it can be seen and deleted; writes refuse it.
	Unknown bool `json:"unknown,omitempty"`
}

func settingViewOf(st store.Setting) SettingView {
	v := SettingView{Revision: st.Revision, Key: st.Key, Value: st.Value}
	if _, known := settings.Lookup(st.Key); !known {
		// Whether an unknown row was a secret is unknowable: mask it.
		v.Unknown = true
		v.Value = maskSecret(v.Value)
		return v
	}
	if settings.IsSecret(st.Key) {
		v.Value = maskSecret(v.Value)
	}
	return v
}

// storageReadable reports whether the caller may read key: the storage group
// is the admin's, the rest everyone's.
func storageReadable(c *gin.Context, key string) bool {
	if !settings.IsS3Key(key) {
		return true
	}
	u, _ := server.CurrentUser(c)
	return u.Role == store.RoleAdmin
}

// List responds with all stored settings, secrets masked.
//
//	@Summary		List settings
//	@Description	Every stored key/value. Secrets are masked; the storage (s3_*) keys are listed for admins only. A key the registry no longer defines is flagged `unknown` with its value masked too (whether it was a secret is unknowable), so it can be deleted. The definitions themselves are at /setting-defs.
//	@Tags			settings
//	@Produce		json
//	@Success		200	{array}		SettingView
//	@Failure		500	{object}	ErrorResponse
//	@Security		BearerAuth
//	@ID				listSettings
//	@Router			/settings [get]
func (h *SettingHandler) List(c *gin.Context) error {
	stored, err := h.store.List(c.Request.Context())
	if err != nil {
		return err
	}
	out := make([]SettingView, 0, len(stored))
	for _, st := range stored {
		if storageReadable(c, st.Key) {
			out = append(out, settingViewOf(st))
		}
	}
	c.JSON(http.StatusOK, out)
	return nil
}

// Get responds with the setting identified by the key path parameter, secrets
// masked.
//
//	@Summary		Get setting
//	@Description	Secrets are masked; a storage (s3_*) key is 403 for a member.
//	@Tags			settings
//	@Produce		json
//	@Param			key	path		string	true	"Setting key"
//	@Success		200	{object}	SettingView
//	@Failure		403	{object}	ErrorResponse
//	@Failure		404	{object}	ErrorResponse
//	@Failure		500	{object}	ErrorResponse
//	@Security		BearerAuth
//	@ID				getSetting
//	@Router			/settings/{key} [get]
func (h *SettingHandler) Get(c *gin.Context) error {
	if store.PrivateSettingKey(c.Param("key")) {
		return errNotFound
	}
	if !storageReadable(c, c.Param("key")) {
		return requireAdmin(c)
	}
	st, err := h.store.Get(c.Request.Context(), c.Param("key"))
	if err != nil {
		return err
	}
	c.JSON(http.StatusOK, settingViewOf(*st))
	return nil
}

type setSettingReq struct {
	Value string `json:"value"`
}

type createSettingReq struct {
	Key   string `json:"key"`
	Value string `json:"value"`
}

// Create persists an unset registry key.
//
//	@Summary	Create setting
//	@Tags		settings
//	@Accept		json
//	@Produce	json
//	@Param		setting	body		createSettingReq	true	"New key and string value"
//	@Success	201		{object}	SettingView
//	@Failure	409		{object}	ErrorResponse
//	@Security	BearerAuth
//	@ID			createSetting
//	@Router		/settings [post]
func (h *SettingHandler) Create(c *gin.Context) error {
	if err := rejectCreateReview(c); err != nil {
		return err
	}
	var req createSettingReq
	if err := decodeObject(c, &req, "key", "value"); err != nil {
		return badRequest(err.Error())
	}
	return h.write(c, req.Key, setSettingReq{Value: req.Value}, true)
}

// Set writes the value for the key path parameter and responds with the stored
// setting; a masked value keeps a stored secret.
//
//	@Summary		Set setting
//	@Description	The key must be one the registry defines (see /setting-defs) and the value must suit its kind; either failure is a 400. An empty value returns the setting to its default.
//	@Tags			settings
//	@Accept			json
//	@Produce		json
//	@Param			key		path		string			true	"Setting key"
//	@Param			setting	body		setSettingReq	true	"Value to store"
//	@Success		200		{object}	SettingView
//	@Failure		400		{object}	ErrorResponse
//	@Failure		500		{object}	ErrorResponse
//	@Security		BearerAuth
//
//	@Param			Expected-Revision	header	string	true	"Original configuration revision"
//
//	@ID				replaceSetting
//	@Router			/settings/{key} [put]
func (h *SettingHandler) Set(c *gin.Context) error {
	var req setSettingReq
	if err := decodeObject(c, &req, "value"); err != nil {
		return badRequest(err.Error())
	}
	return h.write(c, c.Param("key"), req, false)
}
func (h *SettingHandler) write(c *gin.Context, key string, req setSettingReq, create bool) error {
	if _, ok := settings.Lookup(key); !ok {
		return badRequest("unknown setting")
	}
	if !create && !settings.IsS3Key(key) {
		if err := h.review(c, key); err != nil {
			return err
		}
	}
	ctx := c.Request.Context()
	// The attachment-storage section saves as ONE group — workbench invariant 58.
	if settings.IsS3Key(key) {
		return badRequest("attachment-storage keys are saved together — use the Attachment storage form (PUT /attachments/storage)")
	}
	if d, ok := settings.Lookup(key); ok && d.Group == settings.GroupSystem {
		if err := bridge.ValidateSystemAgent(ctx, h.stores, key, req.Value); err != nil {
			return badRequest(err.Error())
		}
	}
	// A client echoing the mask keeps the stored secret, resolved inside the
	// transaction; validated AFTER the mask resolves.
	saved, err := h.store.Save(ctx, key, func(prev string, found bool) (string, error) {
		if create && found {
			return "", conflict("setting already exists")
		}
		if !create && !found {
			return "", errNotFound
		}
		if settings.IsSecret(key) && req.Value == SecretMask {
			if !found {
				return "", badRequest("a new setting requires a value")
			}
			req.Value = ""
			if found {
				req.Value = prev
			}
		}
		if err := settings.Validate(key, req.Value); err != nil {
			return "", badRequest(err.Error())
		}
		return req.Value, nil
	})
	if err != nil {
		return err
	}
	if create {
		server.SetAuditResource(c, key)
		c.JSON(http.StatusCreated, settingViewOf(*saved))
	} else {
		c.JSON(http.StatusOK, settingViewOf(*saved))
	}
	return nil
}

// Delete removes the setting identified by the key path parameter; unvalidated,
// so an unknown key can be cleared.
//
//	@Summary	Delete setting
//	@Tags		settings
//	@Param		key	path	string	true	"Setting key"
//	@Success	204	"deleted"
//	@Failure	404	{object}	ErrorResponse
//	@Failure	500	{object}	ErrorResponse
//	@Security	BearerAuth
//
//	@Param		Expected-Revision	header	string	true	"Original configuration revision"
//
//	@ID			deleteSetting
//	@Router		/settings/{key} [delete]
func (h *SettingHandler) Delete(c *gin.Context) error {
	key := c.Param("key")
	if settings.IsS3Key(key) {
		return badRequest("attachment-storage keys are cleared together — use the Attachment storage form's Clear")
	}
	if err := h.review(c, key); err != nil {
		return err
	}
	if err := h.store.Delete(c.Request.Context(), key); err != nil {
		return err
	}
	c.Status(http.StatusNoContent)
	return nil
}

// SettingDefList responds with the setting registry: every key, its kind,
// default and presentation (invariant 40).
//
//	@Summary	List setting definitions
//	@Tags		settings
//	@Produce	json
//	@Success	200	{array}	settings.Def
//	@Security	BearerAuth
//	@ID			listSettingDefs
//	@Router		/setting-defs [get]
func SettingDefList(c *gin.Context) error {
	c.JSON(http.StatusOK, settings.Defs())
	return nil
}

func (h *SettingHandler) review(c *gin.Context, key string) error {
	if store.PrivateSettingKey(key) {
		return errNotFound
	}
	st, err := h.store.Get(c.Request.Context(), key)
	if err != nil {
		return err
	}
	return requireReview(c, st.Instance, st.EditVersion, "")
}
