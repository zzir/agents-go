package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"time"

	"github.com/uptrace/bun"
)

// One row per enabled feature. Existing installations get neither file
// permission by default, including those created before the options table.
type imFileOption struct {
	bun.BaseModel `bun:"table:im_file_options,alias:im_file_options"`

	AccountID string `bun:"account_id,pk,type:uuid"`
	Feature   string `bun:"feature,pk"`
}

func selectAccounts(db bun.IDB, rows any) *bun.SelectQuery {
	return db.NewSelect().Model(rows).ColumnExpr("im_accounts.*").
		ColumnExpr("ib.account_id IS NOT NULL AS image_reading, ib.model AS image_model, ib.provider_id AS image_provider_id, ib.provider_updated_at AS image_provider_updated_at").
		Join("LEFT JOIN im_image_bindings AS ib ON ib.account_id=im_accounts.id AND ib.agent_config_id=im_accounts.agent_config_id").
		ColumnExpr("EXISTS (SELECT 1 FROM im_file_options f WHERE f.account_id=im_accounts.id AND f.feature='replies') AS file_replies")
}

func saveFileOptions(ctx context.Context, tx bun.Tx, a *IMAccount) error {
	if err := saveImageBinding(ctx, tx, a); err != nil {
		return err
	}
	option := &imFileOption{AccountID: a.ID, Feature: "replies"}
	if a.FileReplies {
		_, err := tx.NewInsert().Model(option).On("CONFLICT (account_id, feature) DO NOTHING").Exec(ctx)
		return err
	}
	_, err := tx.NewDelete().Model(option).WherePK().Exec(ctx)
	return err
}

// IMFileDelivery belongs to the first reply fragment. It survives a definitive
// fallback to text, so the owner can see why the full result was not shared.
type IMFileDelivery struct {
	bun.BaseModel `bun:"table:im_file_deliveries,alias:im_file_deliveries"`

	OutboundID     string `bun:"outbound_id,pk,type:uuid" json:"-"`
	RunID          string `bun:"run_id,type:uuid" json:"-"`
	AccountVersion int    `json:"-"`
	Digest         string `json:"-"`
	ID             string `bun:"file_id" json:"id"`
	Name           string `bun:"file_name" json:"name"`
	Size           int    `bun:"file_size" json:"size"`
	Stage          string `json:"stage"`
	Reason         string `json:"reason"`
}

// GetPost reads the exact version and file identity used to check a receipt.
func (s *IMStore) GetPost(ctx context.Context, id string) (*IMOutbound, error) {
	if !IsID(id) {
		return nil, ErrNotFound
	}
	var post IMOutbound
	err := s.db.NewSelect().Model(&post).Relation("File").Where("im_outbound.id=?", id).Scan(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return &post, err
}

// HasFilePlan also matches later text fragments of a fallback. No part of
// such a reply can be used to initiate a relay.
func (s *IMStore) HasFilePlan(ctx context.Context, runID string) (bool, error) {
	return hasFilePlan(ctx, s.db, runID)
}

func hasFilePlan(ctx context.Context, db bun.IDB, runID string) (bool, error) {
	return db.NewSelect().Model((*IMFileDelivery)(nil)).Where("run_id=?", runID).Exists(ctx)
}

func fileDigest(text string) string {
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:])
}

func saveFilePlan(ctx context.Context, tx bun.Tx, p *IMOutbound, r *IMRun, status, result string) error {
	f := p.File
	if status != "completed" || r.Source != "slack" || r.Proactive || r.Destination != "thread" || r.Initiator == "" || r.ParentID != "" || r.InboundID == "" ||
		p.Kind != "reply" || p.Part != 1 || p.Root || p.ScheduleRunID != "" || p.ThreadTS == "" || f.ID != "" || len(p.Targets) != 0 {
		return ErrIMAccess
	}
	if f.Stage == "" {
		f.Stage = "planned"
	}
	if f.Stage != "fallback" {
		if f.Stage != "planned" || p.Parts != 1 || f.Name == "" || f.Size <= 0 || f.Size > 1<<20 || f.Size != len(result) {
			return ErrIMAccess
		}
		if err := filePermission(ctx, tx, r.AccountID, r.Version); err != nil {
			if !errors.Is(err, ErrIMAccess) {
				return err
			}
			// A change between planning and settling must not strand a running
			// turn. Keep the result and explicitly close the unsent obligation.
			p.Status, p.Error = "cancelled", "file permission changed"
			if _, err := tx.NewUpdate().Model(p).Column("status", "error").WherePK().Exec(ctx); err != nil {
				return err
			}
		}
	}
	f.RunID, f.OutboundID, f.AccountVersion = r.ID, p.ID, r.Version
	f.Digest = fileDigest(result)
	_, err := tx.NewInsert().Model(f).Exec(ctx)
	return err
}

func filePermission(ctx context.Context, tx bun.Tx, accountID string, version int) error {
	enabled, err := tx.NewSelect().Model((*imFileOption)(nil)).
		Join("JOIN im_accounts a ON a.id=im_file_options.account_id").
		Where("account_id=? AND feature='replies' AND a.version=? AND a.enabled AND a.verified", accountID, version).Exists(ctx)
	if err != nil {
		return err
	}
	if !enabled {
		return ErrIMAccess
	}
	return nil
}

// fileStep rechecks the trusted delivery and its original session/installation
// at each boundary. Updating the outbound version also fences stale send sweeps.
func fileStep(ctx context.Context, tx bun.Tx, a *IMAccount, p *IMOutbound, stage string) (*IMFileDelivery, error) {
	if p.File == nil || p.File.AccountVersion != a.Version || p.Root || p.Kind != "reply" || p.Part != 1 || p.Parts != 1 || p.Status != stage {
		return nil, ErrIMConflict
	}
	var post IMOutbound
	if err := lockRow(ctx, tx, &post, "id=?", p.ID); err != nil {
		return nil, err
	}
	if post.Status != stage || post.Version != p.Version || post.RunID != p.RunID || post.AccountID != a.ID ||
		post.SessionID != p.SessionID || post.ChannelID != p.ChannelID || post.ThreadTS != p.ThreadTS || post.UserID != p.UserID || post.Text != p.Text {
		return nil, ErrIMConflict
	}
	var f IMFileDelivery
	if err := lockRow(ctx, tx, &f, "outbound_id=?", p.ID); err != nil {
		return nil, err
	}
	if f != *p.File || f.RunID != p.RunID || (f.Stage != "planned" && f.Stage != "uploading" && f.Stage != "sharing") {
		return nil, ErrIMConflict
	}
	if err := filePermission(ctx, tx, a.ID, f.AccountVersion); err != nil {
		return nil, err
	}
	if err := a.checkReferences(ctx, tx); err != nil {
		return nil, err
	}
	var r IMRun
	if err := shareRow(ctx, tx, &r, "id=?", p.RunID); err != nil {
		return nil, err
	}
	if r.Source != "slack" || r.Proactive || r.Withheld || r.Status != "completed" || r.Destination != "thread" ||
		r.AccountID != a.ID || r.AgentConfigID != a.AgentConfigID || r.Version != a.Version || r.SessionID != p.SessionID ||
		r.ThreadTS != p.ThreadTS || r.ChannelID != p.ChannelID || r.Initiator != p.UserID || f.Digest != fileDigest(r.Result) {
		return nil, ErrIMAccess
	}
	var conv IMConversation
	if err := shareRow(ctx, tx, &conv, "session_id=?", r.SessionID); err != nil {
		return nil, err
	}
	if conv.SessionGen != r.SessionGen || conv.ThreadTS != r.ThreadTS || conv.PlaceID != r.PlaceID {
		return nil, ErrIMAccess
	}
	return &f, nil
}

// FileUpload persists Slack's file ID before sending any bytes. A replacement
// upload is safe until an attempt has crossed the sharing boundary.
func (s *IMStore) FileUpload(ctx context.Context, p *IMOutbound, fileID string) error {
	if p.File == nil || fileID == "" {
		return ErrIMConflict
	}
	return s.advanceFile(ctx, p, p.File.AccountVersion, "uploading", fileID, "", nil)
}

// FileSharing commits the point after which a timeout must be reconciled.
func (s *IMStore) FileSharing(ctx context.Context, p *IMOutbound, version int) error {
	return s.advanceFile(ctx, p, version, "sharing", "", "", nil)
}

// FileFallback is for definitive non-shares only. Replace the preview in
// place and enqueue the other fragments atomically, in the original slot.
func (s *IMStore) FileFallback(ctx context.Context, p *IMOutbound, version int, parts []string, reason string) error {
	if len(parts) == 0 || len(parts) > 4 || reason == "" {
		return ErrIMConflict
	}
	return s.advanceFile(ctx, p, version, "fallback", "", reason, parts)
}

func (s *IMStore) advanceFile(ctx context.Context, p *IMOutbound, version int, stage, id, reason string, parts []string) error {
	next := *p
	err := s.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		a, err := lockInstallation(ctx, tx, p.AccountID, version)
		if err != nil {
			return err
		}
		f, err := fileStep(ctx, tx, a, p, "sending")
		if err != nil {
			return err
		}
		switch stage {
		case "uploading":
			if f.Stage == "sharing" {
				return ErrIMConflict
			}
			f.ID = id
		case "sharing":
			if f.Stage != "uploading" || f.ID == "" {
				return ErrIMConflict
			}
		case "fallback":
			if parts[0] == "" {
				return ErrIMConflict
			}
			next.Text, next.Parts, next.Status, next.Attempts = parts[0], len(parts), "pending", 0
			next.Targets, next.Error = nil, ""
			for i, part := range parts[1:] {
				if part == "" {
					return ErrIMConflict
				}
				row := next
				row.ID, row.File, row.Text, row.Part, row.Version = NewID(), nil, part, i+2, 1
				if _, err := tx.NewInsert().Model(&row).Exec(ctx); err != nil {
					return err
				}
			}
		}
		f.Stage, f.Reason = stage, reason
		if _, err := tx.NewUpdate().Model(f).Column("file_id", "stage", "reason").WherePK().Exec(ctx); err != nil {
			return err
		}
		next.File, next.Version, next.UpdatedAt = f, p.Version+1, time.Now().UTC()
		_, err = tx.NewUpdate().Model(&next).Column("status", "version", "updated_at", "attempts", "text", "parts", "targets", "error").WherePK().Exec(ctx)
		return err
	})
	if err == nil {
		*p = next
	}
	return err
}

// fileReceipt validates the precise attempt. A successful completion returns
// a file ID, not necessarily the Slack message timestamp. After a lost
// response, confirmation needs a verifiable message in the original thread.
func fileReceipt(ctx context.Context, tx bun.Tx, p *IMOutbound, status, ts string) (string, error) {
	var post IMOutbound
	if err := lockRow(ctx, tx, &post, "id=?", p.ID); err != nil {
		return "", err
	}
	if post.Version != p.Version || post.Status != p.Status || post.AccountID != p.AccountID || post.ChannelID != p.ChannelID ||
		post.ThreadTS != p.ThreadTS || post.SessionID != p.SessionID || post.RunID != p.RunID {
		return "", ErrIMConflict
	}
	var f IMFileDelivery
	if err := lockRow(ctx, tx, &f, "outbound_id=?", p.ID); err != nil {
		return "", err
	}
	if f != *p.File || f.RunID != p.RunID {
		return "", ErrIMConflict
	}
	switch status {
	case "posted":
		if f.Stage != "sharing" || f.ID == "" || ts == f.ID || (p.Status != "sending" && (p.Status != "unknown" || ts == "")) {
			return "", ErrIMConflict
		}
		if _, err := tx.NewUpdate().Model(&f).Set("stage='shared'").WherePK().Exec(ctx); err != nil {
			return "", err
		}
	case "unknown":
		if f.Stage == "planned" || f.Stage == "uploading" {
			status = "pending"
		}
	case "pending":
		if f.Stage == "sharing" || p.Status == "unknown" {
			return "", ErrIMConflict
		}
	}
	if status == "pending" && f.Stage == "uploading" {
		if _, err := tx.NewUpdate().Model(&f).Set("stage='planned'").Set("file_id=''").WherePK().Exec(ctx); err != nil {
			return "", err
		}
	}
	return status, nil
}

func deleteFilePlans(ctx context.Context, tx bun.Tx, field, id string) error {
	posts := tx.NewSelect().Model((*IMOutbound)(nil)).Column("id").Where("?=?", bun.Ident(field), id)
	_, err := tx.NewDelete().Model((*IMFileDelivery)(nil)).Where("outbound_id IN (?)", posts).Exec(ctx)
	return err
}
