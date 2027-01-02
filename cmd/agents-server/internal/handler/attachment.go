package handler

import (
	"bytes"
	"context"
	"image"
	_ "image/jpeg" // DecodeConfig support for the two admitted formats
	_ "image/png"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/zzir/agents-go/cmd/agents-server/internal/attachments"
	"github.com/zzir/agents-go/cmd/agents-server/internal/server"
	"github.com/zzir/agents-go/cmd/agents-server/internal/settings"
	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
)

// AttachmentHandler serves image-attachment upload, revocation, the
// client-facing feature config, and the storage section's form endpoints.
type AttachmentHandler struct {
	store        *store.AttachmentStore
	settings     *settings.Reader
	settingStore *store.SettingStore
	// OnStorageChange fires after the storage section changes, so the server
	// can refresh the CSP img-src with the new public host without a restart.
	OnStorageChange func()
}

// NewAttachmentHandler returns a handler over the given stores and settings.
func NewAttachmentHandler(s *store.AttachmentStore, cfg *settings.Reader, settingStore *store.SettingStore) *AttachmentHandler {
	return &AttachmentHandler{store: s, settings: cfg, settingStore: settingStore}
}

// client returns the bucket client for the current settings, or nil when the
// feature is unconfigured.
func (h *AttachmentHandler) client(ctx context.Context) *attachments.Client {
	return attachments.ClientFrom(h.settings.S3Config(ctx))
}

// attachmentConfigResp is what the composer renders and validates from.
type attachmentConfigResp struct {
	// Enabled reports whether attachment storage is configured; off hides the
	// upload affordances entirely.
	Enabled     bool  `json:"enabled"`
	MaxBytes    int64 `json:"max_bytes"`
	MaxCount    int   `json:"max_count"`
	DownscalePx int   `json:"downscale_px"`
}

// Config responds with the attachment feature's availability and limits.
//
//	@Summary		Attachment config
//	@Description	Whether image attachments are configured (the Attachment storage settings are complete) and the limits the client should apply: max bytes per image, max images per message, and the longest-side pixel target to downscale to before uploading.
//	@Tags			attachments
//	@Produce		json
//	@Success		200	{object}	attachmentConfigResp
//	@Security		BearerAuth
//	@ID				getAttachmentConfig
//	@Router			/attachments/config [get]
func (h *AttachmentHandler) Config(c *gin.Context) error {
	c.JSON(http.StatusOK, attachmentConfigResp{
		Enabled:     h.settings.S3Config(c.Request.Context()).Complete(),
		MaxBytes:    attachments.MaxBytes,
		MaxCount:    attachments.MaxPerMessage,
		DownscalePx: attachments.DownscalePx,
	})
	return nil
}

// attachmentResp is one stored attachment as the API returns it.
type attachmentResp struct {
	ID   string `json:"id"`
	URL  string `json:"url"`
	Mime string `json:"mime"`
	Size int64  `json:"size"`
}

// fillAttachmentURLs turns stored keys into URLs against the current public base.
func fillAttachmentURLs(base string, atts []store.EntryAttachment) {
	for i := range atts {
		atts[i].URL = attachments.PublicURL(base, atts[i].Key)
	}
}

func (h *AttachmentHandler) resp(ctx context.Context, a *store.Attachment) attachmentResp {
	base := h.settings.S3Config(ctx).PublicBaseURL
	return attachmentResp{
		ID: a.ID, URL: attachments.PublicURL(base, a.Key),
		Mime: a.Mime, Size: a.Size,
	}
}

// Upload stores one image: bytes to the bucket, metadata as a row. The image
// is validated by decoding, never by trusting the request's content type.
//
//	@Summary		Upload attachment
//	@Description	Multipart upload of one image (field "file", png or jpeg, max 10 MiB, longest side max 8000px). The bytes go to the configured bucket under a public URL; the response carries the id to pass as attachment_ids when starting a run. An upload never sent with a message is garbage-collected after 24h. 503 when attachment storage is not configured.
//	@Tags			attachments
//	@Accept			mpfd
//	@Produce		json
//	@Param			file	formData	file	true	"Image file (png/jpeg)"
//	@Success		201		{object}	attachmentResp
//	@Failure		400		{object}	ErrorResponse
//	@Failure		503		{object}	ErrorResponse	"attachment storage not configured"
//	@Security		BearerAuth
//	@ID				uploadAttachment
//	@Router			/attachments [post]
func (h *AttachmentHandler) Upload(c *gin.Context) error {
	u, ok := server.CurrentUser(c)
	if !ok {
		return unauthorized("no user")
	}
	ctx := c.Request.Context()
	client := h.client(ctx)
	if client == nil {
		return unavailable("image attachments are not configured — an admin must fill the Attachment storage settings")
	}
	// The request body is capped by the route's limit (SetBodyLimit in the
	// composition root: attachments.MaxBytes plus multipart slack).
	file, _, err := c.Request.FormFile("file")
	if err != nil {
		return badRequest("multipart field \"file\" is required (max 10 MiB)")
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, attachments.MaxBytes+1))
	if err != nil {
		return badRequest("reading upload: " + err.Error())
	}
	if int64(len(data)) > attachments.MaxBytes {
		return badRequest("image exceeds the 10 MiB limit")
	}

	// The decode is the validation: sniffed MIME fast-rejects, DecodeConfig
	// proves the bytes are the image they claim and yields the dimensions.
	mime := http.DetectContentType(data)
	if mime != "image/png" && mime != "image/jpeg" {
		return badRequest("only png and jpeg images are accepted, got " + mime)
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || (format != "png" && format != "jpeg") {
		return badRequest("file does not decode as a png or jpeg image")
	}
	if cfg.Width > attachments.MaxSidePx || cfg.Height > attachments.MaxSidePx {
		return badRequest("image dimensions exceed 8000px — downscale before uploading")
	}

	// Key layout: attachments/{owner}/{uuid}.{ext} — the extension derives
	// from the DECODED format (always lowercase), never the client's filename.
	ext := ".png"
	if format == "jpeg" {
		ext = ".jpg"
	}
	a := &store.Attachment{
		OwnerID: u.ID,
		Key:     "attachments/" + u.ID + "/" + store.NewID() + ext,
		Mime:    mime,
		Size:    int64(len(data)),
	}
	if err := client.Put(ctx, a.Key, mime, data); err != nil {
		return upstream(err.Error())
	}
	if err := h.store.Create(ctx, a); err != nil {
		// Remove the orphaned object best-effort.
		delCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()
		_ = client.Delete(delCtx, a.Key)
		return err
	}
	c.JSON(http.StatusCreated, h.resp(ctx, a))
	return nil
}

// Delete revokes an attachment that was never sent; owner-only, and a bound
// attachment refuses (invariant 57).
//
//	@Summary		Delete attachment
//	@Description	Removes an uploaded image that has not been sent with a message yet (the composer's ✕). One already accepted by a run is part of session history and answers 409.
//	@Tags			attachments
//	@Param			id	path	string	true	"Attachment ID"
//	@Success		204	"deleted"
//	@Failure		404	{object}	ErrorResponse
//	@Failure		409	{object}	ErrorResponse	"already sent with a message"
//	@Security		BearerAuth
//	@ID				deleteAttachment
//	@Router			/attachments/{id} [delete]
func (h *AttachmentHandler) Delete(c *gin.Context) error {
	u, ok := server.CurrentUser(c)
	if !ok {
		return unauthorized("no user")
	}
	ctx := c.Request.Context()
	a, err := h.store.Get(ctx, c.Param("id"))
	if err != nil {
		return err
	}
	if a.OwnerID != u.ID {
		return errNotFound // ownership is not an oracle for existence
	}
	if a.Bound {
		return conflict("attachment was sent with a message and is part of session history")
	}
	// Object first, row second, as the reaper does: a failed object delete is retried.
	if client := h.client(ctx); client != nil {
		if err := client.Delete(ctx, a.Key); err != nil {
			return upstream(err.Error())
		}
	}
	if err := h.store.Delete(ctx, a.ID); err != nil {
		return err
	}
	c.Status(http.StatusNoContent)
	return nil
}

// storageReq is the attachment-storage section as ONE value: its keys are
// only valid together, so they save as a group — invariant 58.
type storageReq struct {
	Endpoint        string `json:"endpoint"`
	Region          string `json:"region"`
	Bucket          string `json:"bucket"`
	AccessKeyID     string `json:"access_key_id"`
	SecretAccessKey string `json:"secret_access_key"`
	PublicBaseURL   string `json:"public_base_url"`
	PathStyle       bool   `json:"path_style"`
}

type storageWrite struct {
	Action string `json:"action"`
	storageReq
}
type storageView struct {
	Revision string `json:"revision"`
	storageReq
}

// Storage reads a complete masked configuration, including defaults.
//
//	@Summary	Read attachment storage
//	@Tags		attachments
//	@Produce	json
//	@Success	200	{object}	storageView
//	@Security	BearerAuth
//	@ID			getStorage
//	@Router		/attachments/storage [get]
func (h *AttachmentHandler) Storage(c *gin.Context) error {
	st, kv, err := h.settingStore.StorageSnapshot(c.Request.Context())
	if err != nil {
		return err
	}
	region := kv[settings.KeyS3Region]
	if region == "" {
		d, _ := settings.Lookup(settings.KeyS3Region)
		region = d.Default
	}
	style, _ := strconv.ParseBool(kv[settings.KeyS3PathStyle])
	c.JSON(http.StatusOK, storageView{Revision: st.Revision, storageReq: storageReq{
		Endpoint: kv[settings.KeyS3Endpoint], Region: region, Bucket: kv[settings.KeyS3Bucket], AccessKeyID: kv[settings.KeyS3AccessKeyID], SecretAccessKey: maskSecret(kv[settings.KeyS3SecretAccessKey]), PublicBaseURL: kv[settings.KeyS3PublicBaseURL], PathStyle: style}})
	return nil
}

func (h *AttachmentHandler) resolve(c *gin.Context, req storageReq) (settings.S3Config, error) {
	st, kv, err := h.settingStore.StorageSnapshot(c.Request.Context())
	if err != nil {
		return settings.S3Config{}, err
	}
	if err := requireReview(c, st.Instance, st.EditVersion, ""); err != nil {
		return settings.S3Config{}, err
	}
	secret := strings.TrimSpace(req.SecretAccessKey)
	if secret == SecretMask {
		if kv[settings.KeyS3Endpoint] != strings.TrimSpace(req.Endpoint) || kv[settings.KeyS3AccessKeyID] != strings.TrimSpace(req.AccessKeyID) {
			return settings.S3Config{}, badRequest("supply a new secret when changing the endpoint or access key")
		}
		secret = kv[settings.KeyS3SecretAccessKey]
	}
	region := strings.TrimSpace(req.Region)
	if region == "" {
		d, _ := settings.Lookup(settings.KeyS3Region)
		region = d.Default
	}
	return settings.S3Config{
		Endpoint:      strings.TrimSpace(req.Endpoint),
		Region:        region,
		Bucket:        strings.TrimSpace(req.Bucket),
		AccessKeyID:   strings.TrimSpace(req.AccessKeyID),
		SecretKey:     secret,
		PublicBaseURL: strings.TrimSpace(req.PublicBaseURL),
		PathStyle:     req.PathStyle,
	}, nil
}

// checkStorage validates a non-empty section and probes the bucket end to end
// (signed upload, anonymous read, delete); a failure is the 400.
func (h *AttachmentHandler) checkStorage(ctx context.Context, cfg settings.S3Config) error {
	if !cfg.Complete() {
		return badRequest("all fields are required (region is optional and defaults to auto)")
	}
	for key, v := range map[string]string{settings.KeyS3Endpoint: cfg.Endpoint, settings.KeyS3PublicBaseURL: cfg.PublicBaseURL} {
		if err := settings.Validate(key, v); err != nil {
			return badRequest(err.Error())
		}
	}
	client := attachments.ClientFrom(cfg)
	probeCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if err := client.Probe(probeCtx); err != nil {
		return badRequest(err.Error())
	}
	return nil
}

var storageFields = []string{"endpoint", "bucket", "access_key_id", "secret_access_key", "public_base_url", "path_style"}

// SaveStorage writes the attachment-storage section as one group — invariant 58.
//
//	@Summary		Save attachment storage
//	@Description	Saves the whole attachment-storage section atomically. A non-empty section is probed end to end first (signed upload, anonymous public read, delete) and refused with 400 if any stage fails — so changing one field is validated against the section it will actually be stored with. Send clear alone to remove the section and turn image input off. Replacement requires every field except region. A masked secret_access_key ("********") keeps the stored secret.
//	@Tags			attachments
//	@Accept			json
//	@Produce		json
//	@Param			storage	body		storageWrite	true	"The whole section"
//	@Success		200		{object}	attachmentConfigResp
//	@Failure		400		{object}	ErrorResponse
//	@Security		BearerAuth
//
//	@Param			Expected-Revision	header	string	true	"Original configuration revision"
//
//	@ID				saveStorage
//	@Router			/attachments/storage [put]
func (h *AttachmentHandler) SaveStorage(c *gin.Context) error {
	var req storageWrite
	keys := make(map[string]bool)
	if err := readFields(c, &req, false, keys, "action"); err != nil {
		return badRequest(err.Error())
	}
	kv := map[string]string{
		settings.KeyS3Endpoint: "", settings.KeyS3Region: "", settings.KeyS3Bucket: "",
		settings.KeyS3AccessKeyID: "", settings.KeyS3SecretAccessKey: "",
		settings.KeyS3PublicBaseURL: "", settings.KeyS3PathStyle: "",
	}
	switch req.Action {
	case "clear":
		if len(keys) != 1 {
			return badRequest("clear accepts only the action field")
		}
	case "replace":
		for _, key := range storageFields {
			if !keys[key] {
				return badRequest(key + " is required")
			}
		}
	default:
		return badRequest("choose replace or clear")
	}
	cfg, err := h.resolve(c, req.storageReq)
	if err != nil {
		return err
	}
	ctx := c.Request.Context()
	if req.Action == "replace" {
		if err := h.checkStorage(ctx, cfg); err != nil {
			return err
		}
		kv[settings.KeyS3Endpoint] = cfg.Endpoint
		kv[settings.KeyS3Region] = cfg.Region
		kv[settings.KeyS3Bucket] = cfg.Bucket
		kv[settings.KeyS3AccessKeyID] = cfg.AccessKeyID
		kv[settings.KeyS3SecretAccessKey] = cfg.SecretKey
		kv[settings.KeyS3PublicBaseURL] = cfg.PublicBaseURL
		kv[settings.KeyS3PathStyle] = strconv.FormatBool(cfg.PathStyle)
	}
	if err := h.settingStore.SetMany(ctx, kv); err != nil {
		return err
	}
	if h.OnStorageChange != nil {
		h.OnStorageChange()
	}
	return h.Config(c)
}

// TestStorage probes the submitted storage section without storing it — the
// form's Test button.
//
//	@Summary		Test attachment storage
//	@Description	Tests a signed upload, anonymous read through the public base URL and deletion without saving settings. A masked secret_access_key uses the stored secret. Success returns 204 with no body. A failed probe returns 400 with the failing stage.
//	@Tags			attachments
//	@Accept			json
//	@Success		204	"bucket verified"
//	@Failure		400	{object}	ErrorResponse
//	@Security		BearerAuth
//
//	@Param			Expected-Revision	header	string	true	"Original configuration revision"
//
//	@ID				testStorage
//	@Param			storage	body	storageReq	true	"Complete storage settings to test"
//	@Router			/attachments/storage/test [post]
func (h *AttachmentHandler) TestStorage(c *gin.Context) error {
	var req storageReq
	if err := decodeObject(c, &req, storageFields...); err != nil {
		return badRequest(err.Error())
	}
	ctx := c.Request.Context()
	cfg, err := h.resolve(c, req)
	if err != nil {
		return err
	}
	if err := h.checkStorage(ctx, cfg); err != nil {
		return err
	}
	st, err := h.settingStore.StorageState(ctx)
	if err != nil {
		return err
	}
	if err := requireReview(c, st.Instance, st.EditVersion, ""); err != nil {
		return err
	}
	c.Status(http.StatusNoContent)
	return nil
}
