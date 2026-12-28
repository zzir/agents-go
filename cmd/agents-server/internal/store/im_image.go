package store

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"regexp"
	"slices"
	"time"

	"github.com/uptrace/bun"

	"github.com/zzir/agents-go/cmd/agents-server/internal/imlimits"
)

// imImageBinding pins the exact primary model checked by the owner. Editing
// a provider in place must never redirect images to its new endpoint.
type imImageBinding struct {
	bun.BaseModel `bun:"table:im_image_bindings,alias:im_image_bindings"`

	AccountID         string `bun:"account_id,pk,type:uuid"`
	AgentConfigID     string `bun:"agent_config_id,type:uuid"`
	ProviderID        string `bun:"provider_id,type:uuid"`
	ProviderUpdatedAt time.Time
	Model             string
}

// imImageDisclosure records which provider was covered when a DM notice
// was sent. Its outbound receipt determines whether the notice was delivered.
type imImageDisclosure struct {
	bun.BaseModel `bun:"table:im_image_disclosures,alias:im_image_disclosures"`

	OutboundID        string `bun:"outbound_id,pk,type:uuid"`
	ProviderID        string `bun:"provider_id,type:uuid"`
	ProviderUpdatedAt time.Time
}

// ErrIMImageNotice means the provider notice has no confirmed receipt.
var ErrIMImageNotice = errors.New("image disclosure not confirmed")

// ErrIMImageNoticeObsolete retires a retry with no remaining need for a notice.
var ErrIMImageNoticeObsolete = errors.New("image notice no longer needed")

// Hold the installation lock. Only a confirmed notice for the current provider
// covers images. An unresolved send must settle before another one starts.
func dmImageDisclosed(ctx context.Context, tx bun.Tx, account, channel string, waitForPending bool) (bool, error) {
	var status string
	proof := tx.NewSelect().TableExpr("im_image_disclosures AS d").ColumnExpr("1").
		Join("JOIN im_image_bindings AS b ON b.provider_id=d.provider_id AND b.provider_updated_at=d.provider_updated_at").
		Where("d.outbound_id=im_outbound.id AND b.account_id=im_outbound.account_id")
	err := tx.NewSelect().Model((*IMOutbound)(nil)).Column("status").
		Where("account_id=? AND channel_id=? AND kind='disclosure'", account, channel).
		Where("NOT "+archivedDelivery).
		Where("(status='posted' AND EXISTS (?)) OR status IN ('sending','unknown') OR (? AND status='pending')", proof, waitForPending).
		OrderExpr("CASE WHEN status='posted' THEN 0 ELSE 1 END").Limit(1).Scan(ctx, &status)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if status != "posted" {
		return false, ErrIMConflict
	}
	return true, nil
}

func prepareDMImageNotice(ctx context.Context, tx bun.Tx, p *IMOutbound) error {
	// Require a live image input and a current provider binding on every retry.
	var binding imImageBinding
	err := tx.NewSelect().Model(&binding).Where("account_id=?", p.AccountID).
		Where("EXISTS (?)", tx.NewSelect().Model((*imImageInput)(nil)).ColumnExpr("1").
			Where("inbound_id=? AND run_id IS NULL", p.InboundID)).Scan(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrIMImageNoticeObsolete
	}
	if err != nil {
		return err
	}
	posted, err := dmImageDisclosed(ctx, tx, p.AccountID, p.ChannelID, false)
	if err != nil {
		return err
	}
	if posted {
		return ErrIMImageNoticeObsolete
	}
	_, err = tx.NewInsert().Model(&imImageDisclosure{
		OutboundID: p.ID, ProviderID: binding.ProviderID, ProviderUpdatedAt: binding.ProviderUpdatedAt,
	}).On("CONFLICT (outbound_id) DO UPDATE").
		Set("provider_id=EXCLUDED.provider_id").Set("provider_updated_at=EXCLUDED.provider_updated_at").Exec(ctx)
	return err
}

// imImageInput keeps the transient Slack file IDs out of transcripts and
// traces. At the end of the run only its reading status survives.
type imImageInput struct {
	bun.BaseModel `bun:"table:im_image_inputs,alias:im_image_inputs"`

	InboundID    string     `bun:"inbound_id,pk,type:uuid"`
	RunID        string     `bun:"run_id,type:uuid,nullzero"`
	ImageFileIDs imImageIDs `bun:"image_file_id,type:text" json:"-"`
	ImageStatus  string
}

func selectIMRuns(db bun.IDB, rows any) *bun.SelectQuery {
	return db.NewSelect().Model(rows).ColumnExpr("im_runs.*, i.image_status, z.time_zone AS request_zone").
		Join("LEFT JOIN im_request_zones AS z ON z.run_id=im_runs.id").
		Join("LEFT JOIN im_image_inputs AS i ON i.run_id=im_runs.id")
}

// MatchesImageModel checks the actual endpoint version, not just its name.
// PostgreSQL stores timestamps with microsecond precision.
func (a *IMAccount) MatchesImageModel(ac *AgentConfig, pv *Provider) bool {
	return ac != nil && pv != nil && a.ImageReading && ac.Behavior.Vision && a.AgentConfigID == ac.ID &&
		a.ImageModel != "" && a.ImageModel == ac.Model && a.ImageProviderID != "" && a.ImageProviderID == ac.ProviderID &&
		a.ImageProviderID == pv.ID && !pv.UpdatedAt.IsZero() && a.ImageProviderUpdatedAt.Truncate(time.Microsecond).Equal(pv.UpdatedAt.Truncate(time.Microsecond))
}

func checkImageModel(ctx context.Context, tx bun.Tx, a *IMAccount) error {
	if !IsID(a.ImageProviderID) || !IsID(a.AgentConfigID) {
		return ErrIMAccess
	}
	var pv Provider
	if err := shareRow(ctx, tx, &pv, "id=?", a.ImageProviderID); err != nil {
		return err
	}
	var ac AgentConfig
	if err := shareRow(ctx, tx, &ac, "id=?", a.AgentConfigID); err != nil {
		return err
	}
	if !a.MatchesImageModel(&ac, &pv) || !allowsIMAgent(a.OwnerID, &ac) || refProviderScope(&pv, ac.Scope, ac.OwnerID) != nil {
		return ErrIMAccess
	}
	return nil
}

func saveImageBinding(ctx context.Context, tx bun.Tx, a *IMAccount) error {
	if !a.ImageReading {
		_, err := tx.NewDelete().Model((*imImageBinding)(nil)).Where("account_id=?", a.ID).Exec(ctx)
		return err
	}
	if err := checkImageModel(ctx, tx, a); err != nil {
		return err
	}
	binding := &imImageBinding{
		AccountID: a.ID, AgentConfigID: a.AgentConfigID, ProviderID: a.ImageProviderID,
		ProviderUpdatedAt: a.ImageProviderUpdatedAt.UTC(), Model: a.ImageModel,
	}
	_, err := tx.NewInsert().Model(binding).On("CONFLICT (account_id) DO UPDATE").
		Set("agent_config_id=EXCLUDED.agent_config_id").Set("provider_id=EXCLUDED.provider_id").
		Set("provider_updated_at=EXCLUDED.provider_updated_at").Set("model=EXCLUDED.model").Exec(ctx)
	return err
}

var slackImageID = regexp.MustCompile(`^F[A-Za-z0-9]{1,63}$`)

// Keep the original single-ID representation for in-flight requests. A batch
// uses one ordered JSON array so revocation and cleanup remain atomic.
type imImageIDs []string

func (ids imImageIDs) valid() bool {
	if len(ids) == 0 || len(ids) > imlimits.MaxImages {
		return false
	}
	for i, id := range ids {
		if !slackImageID.MatchString(id) || slices.Contains(ids[:i], id) {
			return false
		}
	}
	return true
}

func (ids imImageIDs) Value() (driver.Value, error) {
	if len(ids) == 0 {
		return "", nil
	}
	if !ids.valid() {
		return nil, ErrIMAccess
	}
	if len(ids) == 1 {
		return ids[0], nil
	}
	return jsonColumnValue(ids)
}

func (ids *imImageIDs) Scan(src any) error {
	*ids = nil
	var raw sql.NullString
	if err := raw.Scan(src); err != nil {
		return err
	}
	if slackImageID.MatchString(raw.String) {
		*ids = imImageIDs{raw.String}
		return nil
	}
	// A malformed batch must not expose a prefix or block unrelated threads.
	var batch imImageIDs
	if jsonColumnScan(&batch, raw.String) == nil && batch.valid() {
		*ids = batch
	}
	return nil
}

func receiveImage(ctx context.Context, tx bun.Tx, in *IMInbound) error {
	if in.EventType != "message" || in.BotID != "" || in.SenderID != "" || in.UserID == "" || in.Reason != "" ||
		len(in.Files) != len(in.ImageFileIDs) || !in.ImageFileIDs.valid() {
		return nil
	}
	enabled, err := tx.NewSelect().Model((*imImageBinding)(nil)).Where("account_id=?", in.AccountID).Exists(ctx)
	if err != nil || !enabled {
		return err
	}
	_, err = tx.NewInsert().Model(&imImageInput{InboundID: in.ID, ImageFileIDs: in.ImageFileIDs}).Exec(ctx)
	return err
}

func imageFailure(status string) bool {
	switch status {
	case "disabled", "unsupported", "unavailable", "oversized", "multiple", "missing_scope", "failed", "model_changed":
		return true
	}
	return false
}

func claimImage(ctx context.Context, tx bun.Tx, r *IMRun) error {
	if r.ImageStatus != "" && r.ImageStatus != "pending" && !imageFailure(r.ImageStatus) {
		return ErrIMAccess
	}
	if r.Source != "slack" || r.Proactive || r.ParentID != "" || r.Destination != "thread" || r.Initiator == "" {
		if r.ImageStatus != "" {
			return ErrIMAccess
		}
		return nil
	}
	var i imImageInput
	err := lockRow(ctx, tx, &i, "inbound_id=?", r.InboundID)
	if err != nil && !errors.Is(err, ErrNotFound) {
		return err
	}
	if r.ImageStatus == "" && errors.Is(err, ErrNotFound) {
		return nil
	}
	if i.RunID != "" {
		return ErrIMConflict
	}
	switch {
	case imageFailure(r.ImageStatus):
		i.ImageFileIDs = nil
	case len(i.ImageFileIDs) == 0:
		r.ImageStatus = "unavailable"
	default:
		r.ImageStatus = "pending"
	}
	i.InboundID, i.RunID, i.ImageStatus = r.InboundID, r.ID, r.ImageStatus
	if errors.Is(err, ErrNotFound) {
		_, err = tx.NewInsert().Model(&i).Exec(ctx)
	} else {
		_, err = tx.NewUpdate().Model(&i).WherePK().Exec(ctx)
	}
	return err
}

// RunImages returns the ordered private references only while this exact Slack request
// is active. An approval resume must pass the same check as the first call.
func (s *IMStore) RunImages(ctx context.Context, r *IMRun) (fileIDs []string, messageTS string, err error) {
	err = s.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		fileIDs, messageTS, err = runImages(ctx, tx, r)
		return err
	})
	if err != nil {
		return nil, "", err
	}
	return fileIDs, messageTS, nil
}

func runImages(ctx context.Context, tx bun.Tx, r *IMRun) ([]string, string, error) {
	if r == nil || r.Source != "slack" || r.Proactive || r.InboundID == "" || r.Destination != "thread" || r.Initiator == "" {
		return nil, "", ErrIMAccess
	}
	var a IMAccount
	if err := shareRow(ctx, tx, &a, "id=?", r.AccountID); err != nil {
		return nil, "", err
	}
	if !a.Enabled || !a.Verified || a.Version != r.Version || a.AgentConfigID != r.AgentConfigID {
		return nil, "", ErrIMAccess
	}
	if err := a.checkReferences(ctx, tx); err != nil {
		return nil, "", err
	}
	var binding imImageBinding
	if err := shareRow(ctx, tx, &binding, "account_id=?", a.ID); err != nil {
		return nil, "", err
	}
	if binding.AgentConfigID != a.AgentConfigID {
		return nil, "", ErrIMAccess
	}
	a.ImageReading, a.ImageModel, a.ImageProviderID, a.ImageProviderUpdatedAt = true, binding.Model, binding.ProviderID, binding.ProviderUpdatedAt
	if err := checkImageModel(ctx, tx, &a); err != nil {
		return nil, "", err
	}
	var stored IMRun
	if err := shareRow(ctx, tx, &stored, "id=?", r.ID); err != nil {
		return nil, "", err
	}
	if stored.Source != "slack" || stored.Destination != "thread" || stored.Proactive || stored.Withheld || stored.ParentID != "" ||
		(stored.Status != "running" && stored.Status != "paused") || stored.Version != r.Version || stored.AgentConfigID != r.AgentConfigID ||
		stored.AccountID != a.ID || stored.InboundID != r.InboundID || stored.Initiator != r.Initiator || stored.SessionID != r.SessionID ||
		stored.SessionGen != r.SessionGen || stored.ChannelID != r.ChannelID || stored.ThreadTS != r.ThreadTS || stored.PlaceID != r.PlaceID {
		return nil, "", ErrIMAccess
	}
	var in IMInbound
	if err := shareRow(ctx, tx, &in, "id=?", r.InboundID); err != nil {
		return nil, "", err
	}
	if in.EventType != "message" || in.BotID != "" || in.SenderID != "" || in.UserID != r.Initiator || in.AccountID != a.ID ||
		in.SessionID != r.SessionID || in.ThreadTS != r.ThreadTS || in.ChannelID != r.ChannelID || in.RunID != r.ID || in.Version != r.Version {
		return nil, "", ErrIMAccess
	}
	if in.DM {
		// Abandoning a failed notice can unblock the queue, but must never
		// make an undisclosed image available to the connector.
		posted, err := dmImageDisclosed(ctx, tx, a.ID, in.ChannelID, false)
		if err != nil {
			return nil, "", err
		}
		if !posted {
			return nil, "", ErrIMImageNotice
		}
	}
	var conv IMConversation
	if err := shareRow(ctx, tx, &conv, "session_id=?", r.SessionID); err != nil {
		return nil, "", err
	}
	if conv.PlaceID != r.PlaceID || conv.SessionGen != r.SessionGen || conv.ThreadTS != r.ThreadTS {
		return nil, "", ErrIMAccess
	}
	var sess Session
	if err := shareRow(ctx, tx, &sess, "id=?", r.SessionID); err != nil {
		return nil, "", err
	}
	if !sess.IsIM() || sess.Hidden || sess.IMKind != "thread" || sess.OwnerID != a.OwnerID || sess.IMAccountID != a.ID ||
		sess.Gen != r.SessionGen || sess.AgentConfigID != r.AgentConfigID || sess.IMPlaceID != r.PlaceID {
		return nil, "", ErrIMAccess
	}
	var img imImageInput
	if err := shareRow(ctx, tx, &img, "run_id=?", r.ID); err != nil {
		return nil, "", err
	}
	if img.InboundID != r.InboundID || len(img.ImageFileIDs) == 0 || (img.ImageStatus != "pending" && img.ImageStatus != "sent") {
		return nil, "", ErrIMAccess
	}
	// The first pause erases the inbound filenames. Later segments must
	// recheck the complete ordered list against the original Slack message.
	if stored.Pause == 0 && len(img.ImageFileIDs) != len(in.Files) {
		return nil, "", ErrIMAccess
	}
	return img.ImageFileIDs, in.TS, nil
}

// SetImageStatus records only a bounded result code. A failure forgets the
// reference immediately, and cannot be turned into a second download.
func (s *IMStore) SetImageStatus(ctx context.Context, r *IMRun, status string) error {
	if r == nil || (status != "sent" && !imageFailure(status)) {
		return ErrIMAccess
	}
	return s.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		if status == "sent" {
			if _, _, err := runImages(ctx, tx, r); err != nil {
				return err
			}
		}
		q := tx.NewUpdate().Model((*imImageInput)(nil)).Set("image_status=?", status).
			Where("run_id=? AND inbound_id=? AND image_status IN ('pending','sent')", r.ID, r.InboundID)
		if status == "sent" {
			q = q.Where("image_file_id<>''")
		} else {
			// A provider edit can already have cleared the reference. Permit
			// the active run to record the reason, never a late callback.
			q = q.Where("EXISTS (SELECT 1 FROM im_runs WHERE id=? AND account_id=? AND session_id=? AND session_gen=? AND status IN ('running','paused'))", r.ID, r.AccountID, r.SessionID, r.SessionGen)
			q = q.Set("image_file_id=''")
		}
		res, err := q.Exec(ctx)
		if err != nil {
			return err
		}
		return requireRows(res)
	})
}

func finishImage(ctx context.Context, tx bun.Tx, id string) error {
	_, err := tx.NewUpdate().Model((*imImageInput)(nil)).Set("image_file_id=''").
		Set("image_status=CASE WHEN image_status='pending' THEN 'unavailable' ELSE image_status END").Where("run_id=?", id).Exec(ctx)
	return err
}

// Forget outstanding references at the time of a model change. Reverting
// an edit later must not make a previously received image available again.
// A paused run keeps its status so that resume still requires an image check.
func revokeModelImages(ctx context.Context, tx bun.Tx, field, id string) error {
	accounts := tx.NewSelect().Model((*imImageBinding)(nil)).Column("account_id").Where("?=?", bun.Ident(field), id)
	inputs := tx.NewSelect().Model((*IMInbound)(nil)).Column("id").Where("account_id IN (?)", accounts)
	_, err := tx.NewUpdate().Model((*imImageInput)(nil)).Set("image_file_id=''").
		Where("inbound_id IN (?) AND image_file_id<>''", inputs).Exec(ctx)
	return err
}

func retireImageInputs(ctx context.Context, tx bun.Tx, accountID string) error {
	ids := tx.NewSelect().Model((*IMInbound)(nil)).Column("id").Where("account_id=?", accountID)
	if _, err := tx.NewDelete().Model((*imImageInput)(nil)).Where("inbound_id IN (?) AND run_id IS NULL", ids).Exec(ctx); err != nil {
		return err
	}
	_, err := tx.NewUpdate().Model((*imImageInput)(nil)).Set("image_file_id=''").
		Set("image_status=CASE WHEN image_status='pending' THEN 'unavailable' ELSE image_status END").
		Where("inbound_id IN (?) AND image_file_id<>''", ids).Exec(ctx)
	return err
}

func deleteRunImages(ctx context.Context, tx bun.Tx, field, id string) error {
	posts := tx.NewSelect().Model((*IMOutbound)(nil)).Column("id").Where("?=?", bun.Ident(field), id)
	if _, err := tx.NewDelete().Model((*imImageDisclosure)(nil)).Where("outbound_id IN (?)", posts).Exec(ctx); err != nil {
		return err
	}
	runs := tx.NewSelect().Model((*IMRun)(nil)).Column("id").Where("?=?", bun.Ident(field), id)
	_, err := tx.NewDelete().Model((*imImageInput)(nil)).Where("run_id IN (?)", runs).Exec(ctx)
	return err
}
