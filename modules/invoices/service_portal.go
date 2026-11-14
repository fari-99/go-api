package invoices

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"strings"
	"time"

	"github.com/spf13/cast"
	"gorm.io/gorm"

	"go-api/helpers"
	"go-api/helpers/extraction"
	"go-api/helpers/pdfstore"
	"go-api/modules/configs"
	"go-api/modules/models"
)

// Hospital portal (PRD §8.1). Hospital users see their own hospital's files,
// statuses and generic reasons, never amounts or candidates.

func maxUploadBytes() int64 {
	if v := cast.ToInt64(os.Getenv("MAX_UPLOAD_BYTES")); v > 0 {
		return v
	}
	return 20 << 20
}

type PortalService struct {
	DI        *configs.DI
	Store     pdfstore.Store
	Publisher func() extraction.Publisher
}

func NewPortalService(di *configs.DI) *PortalService {
	return &PortalService{DI: di, Store: pdfstore.FromEnv(), Publisher: extraction.Default}
}

// validatePDF: PDF magic bytes and the size limit (PRD §10.5).
func validatePDF(data []byte) error {
	if int64(len(data)) > maxUploadBytes() {
		return InputError{Code: "file_too_large", Message: fmt.Sprintf("The file is larger than %d MB.", maxUploadBytes()>>20)}
	}
	if len(data) == 0 || !bytes.HasPrefix(data, []byte("%PDF-")) {
		return InputError{Code: "not_a_pdf", Message: "Only PDF files can be uploaded."}
	}
	return nil
}

func cleanFilename(name string) string {
	name = strings.TrimSpace(name)
	if i := strings.LastIndexAny(name, `/\`); i >= 0 {
		name = name[i+1:]
	}
	if name == "" {
		name = "invoice.pdf"
	}
	if len(name) > 255 {
		name = name[:255]
	}
	return name
}

func (s *PortalService) publish(ctx context.Context, job extraction.Job) {
	if err := s.Publisher().Publish(ctx, job); err != nil {
		// The upload is committed; the sweeper re-publishes it (PRD §10.4).
		log.Printf("invoices: publish failed for invoice=%d (the sweeper will retry): %v", job.InvoiceID, err)
	}
}

// putDocument stores a new PDF version inside tx: write the file (temp file,
// fsync, rename), then insert the documents row. The caller removes the file
// if the transaction does not commit.
func (s *PortalService) putDocument(tx *gorm.DB, inv *models.Invoice, version int, filename string, data []byte, hasWatermark bool, uploadedBy uint64) (*models.Document, error) {
	sha := pdfstore.Sum(data)
	key := pdfstore.Key(inv.HospitalID, inv.ID, version, sha)
	if err := s.Store.Put(key, data); err != nil && !errors.Is(err, pdfstore.ErrExists) {
		return nil, err
	}
	doc := &models.Document{
		InvoiceID: inv.ID, Version: version, Filename: cleanFilename(filename), StorageDriver: pdfstore.Driver,
		StorageKey: key, SizeBytes: int64(len(data)), HasWatermark: hasWatermark, Sha256: sha, UploadedBy: uploadedBy,
	}
	if err := tx.Create(doc).Error; err != nil {
		return doc, err
	}
	return doc, nil
}

// Upload stores the PDF as version 1 of a new file in `new`, then publishes
// the extraction job. Idempotency-Key makes a double click harmless.
func (s *PortalService) Upload(ctx context.Context, account helpers.SessionUserData, filename string, data []byte, hasWatermark bool, idempotencyKey string) (*models.Invoice, bool, error) {
	if err := validatePDF(data); err != nil {
		return nil, false, err
	}
	accountID := uint64(account.ID)

	if idempotencyKey != "" {
		var existing models.Invoice
		err := s.DI.DB.WithContext(ctx).Where("uploaded_by = ? AND idempotency_key = ?", accountID, idempotencyKey).Take(&existing).Error
		if err == nil {
			return &existing, false, nil
		}
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, false, err
		}
	}

	var inv models.Invoice
	var doc *models.Document
	err := s.DI.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		inv = models.Invoice{HospitalID: account.HospitalID, UploadedBy: accountID, Status: models.StatusNew, Reasons: []string{}}
		if idempotencyKey != "" {
			inv.IdempotencyKey = &idempotencyKey
		}
		if err := tx.Omit("current_document_id").Create(&inv).Error; err != nil {
			return err
		}
		var err error
		doc, err = s.putDocument(tx, &inv, 1, filename, data, hasWatermark, accountID)
		if err != nil {
			return err
		}
		inv.CurrentDocumentID = &doc.ID
		if err := tx.Model(&inv).Update("current_document_id", doc.ID).Error; err != nil {
			return err
		}
		return tx.Create(&models.InvoiceStatusHistory{
			InvoiceID: inv.ID, ToStatus: models.StatusNew, ActorType: models.ActorUserPortal, ActorID: &accountID,
			Note: strPtr("uploaded"),
		}).Error
	})
	if err != nil {
		if doc != nil {
			_ = s.Store.Remove(doc.StorageKey)
		}
		return nil, false, err
	}

	s.publish(ctx, extraction.NewJob(inv.ID, doc.ID, extraction.ReasonUpload, hasWatermark))
	return &inv, true, nil
}

func strPtr(s string) *string { return &s }

// ownInvoice loads a file of the account's hospital; other hospitals' files
// are reported as not found.
func (s *PortalService) ownInvoice(tx *gorm.DB, account helpers.SessionUserData, id uint64, lock bool) (*models.Invoice, error) {
	var inv *models.Invoice
	var err error
	if lock {
		inv, err = lockInvoice(tx, id)
	} else {
		var row models.Invoice
		err = tx.Where("id = ?", id).Take(&row).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			err = ErrNotFound
		}
		inv = &row
	}
	if err != nil {
		return nil, err
	}
	if inv.HospitalID != account.HospitalID {
		return nil, ErrNotFound
	}
	return inv, nil
}

// Resend re-runs extraction on the same PDF version (§7.3), optionally
// switching has_watermark.
func (s *PortalService) Resend(ctx context.Context, account helpers.SessionUserData, id uint64, hasWatermark *bool) (*models.Invoice, error) {
	accountID := uint64(account.ID)
	var job extraction.Job
	var inv *models.Invoice
	err := s.DI.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var err error
		inv, err = s.ownInvoice(tx, account, id, true)
		if err != nil {
			return err
		}
		if a := CanResend(inv.Status, inv.ResendCount); !a.Allowed {
			return StatusConflict{Status: inv.Status, Message: a.Reason}
		}
		var doc models.Document
		if err := tx.Where("id = ?", inv.CurrentDocumentID).Take(&doc).Error; err != nil {
			return err
		}
		if hasWatermark != nil && *hasWatermark != doc.HasWatermark {
			// Metadata only; the stored file is never modified.
			if err := tx.Model(&doc).Update("has_watermark", *hasWatermark).Error; err != nil {
				return err
			}
			doc.HasWatermark = *hasWatermark
		}
		note := fmt.Sprintf("resend %d of %d", inv.ResendCount+1, MaxResendsPerVersion)
		if doc.HasWatermark {
			note += " (watermark)"
		}
		if err := setStatus(tx, inv, models.StatusProcessing, models.ActorUserPortal, accountID, note, map[string]interface{}{
			"resend_count": gorm.Expr("resend_count + 1"), "error_code": nil, "reasons": "{}",
		}); err != nil {
			return err
		}
		job = extraction.NewJob(inv.ID, doc.ID, extraction.ReasonResend, doc.HasWatermark)
		return nil
	})
	if err != nil {
		return nil, err
	}
	s.publish(ctx, job)
	return inv, nil
}

// Replace uploads a new PDF version for the same file entry (§7.3). Earlier
// versions are kept; the status goes back to new.
func (s *PortalService) Replace(ctx context.Context, account helpers.SessionUserData, id uint64, filename string, data []byte, hasWatermark bool) (*models.Invoice, error) {
	if err := validatePDF(data); err != nil {
		return nil, err
	}
	accountID := uint64(account.ID)
	var inv *models.Invoice
	var doc *models.Document
	err := s.DI.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var err error
		inv, err = s.ownInvoice(tx, account, id, true)
		if err != nil {
			return err
		}
		if a := CanReplace(inv.Status); !a.Allowed {
			return StatusConflict{Status: inv.Status, Message: a.Reason}
		}
		var version int
		if err := tx.Model(&models.Document{}).Where("invoice_id = ?", inv.ID).Select("COALESCE(MAX(version), 0)").Scan(&version).Error; err != nil {
			return err
		}
		doc, err = s.putDocument(tx, inv, version+1, filename, data, hasWatermark, accountID)
		if err != nil {
			return err
		}
		return setStatus(tx, inv, models.StatusNew, models.ActorUserPortal, accountID, fmt.Sprintf("replaced with version %d", version+1), map[string]interface{}{
			"current_document_id": doc.ID, "resend_count": 0, "reasons": "{}", "error_code": nil,
			"return_category": nil, "return_message": nil, "total": nil, "payment": nil, "outstanding": nil,
			"currency": nil, "number_format": nil, "fields_json": nil, "candidates_json": nil,
			"config_version": nil, "engine_status": nil,
		})
	})
	if err != nil {
		if doc != nil {
			// The documents row was rolled back with the transaction: drop the orphaned file.
			_ = s.Store.Remove(doc.StorageKey)
		}
		return nil, err
	}
	inv.CurrentDocumentID = &doc.ID
	s.publish(ctx, extraction.NewJob(inv.ID, doc.ID, extraction.ReasonReplace, hasWatermark))
	return inv, nil
}

// --- reads --------------------------------------------------------------------

type PortalFile struct {
	ID            uint64    `json:"id"`
	Filename      string    `json:"filename"`
	UploadedBy    string    `json:"uploaded_by"`
	UploadedAt    time.Time `json:"uploaded_at"`
	Status        string    `json:"status"`
	StatusLabel   string    `json:"status_label"`
	Messages      []string  `json:"messages"`
	Version       int       `json:"version"`
	CanResend     Action    `json:"can_resend"`
	CanReplace    Action    `json:"can_replace"`
	HasWatermark  bool      `json:"has_watermark"`
	LastChangedAt time.Time `json:"last_changed_at"`
}

type portalRow struct {
	models.Invoice
	Filename     string `gorm:"column:filename"`
	Version      int    `gorm:"column:version"`
	HasWatermark bool   `gorm:"column:has_watermark"`
	UploaderName string `gorm:"column:uploader_name"`
}

func toPortalFile(r portalRow) PortalFile {
	return PortalFile{
		ID: r.ID, Filename: r.Filename, UploadedBy: r.UploaderName, UploadedAt: r.CreatedAt, Status: r.Status,
		StatusLabel: StatusLabels[r.Status], Messages: PortalMessages(&r.Invoice), Version: r.Version,
		CanResend: CanResend(r.Status, r.ResendCount), CanReplace: CanReplace(r.Status),
		HasWatermark: r.HasWatermark, LastChangedAt: r.UpdatedAt,
	}
}

func (s *PortalService) portalQuery(ctx context.Context, hospitalID uint64) *gorm.DB {
	return s.DI.DB.WithContext(ctx).Table("invoices AS i").
		Select("i.*, d.filename, d.version, d.has_watermark, COALESCE(NULLIF(u.full_name, ''), u.username) AS uploader_name").
		Joins("JOIN documents d ON d.id = i.current_document_id").
		Joins("JOIN user_portals u ON u.id = i.uploaded_by").
		Where("i.hospital_id = ?", hospitalID)
}

type ListFilter struct {
	Status  string
	From    *time.Time
	To      *time.Time
	Query   string
	Page    int
	PerPage int
}

func (f *ListFilter) normalize() {
	if f.Page < 1 {
		f.Page = 1
	}
	if f.PerPage < 1 || f.PerPage > 200 {
		f.PerPage = 50
	}
}

func (s *PortalService) List(ctx context.Context, account helpers.SessionUserData, f ListFilter) ([]PortalFile, int64, error) {
	f.normalize()
	q := s.portalQuery(ctx, account.HospitalID)
	if f.Status != "" {
		q = q.Where("i.status IN ?", strings.Split(f.Status, ","))
	}
	if f.From != nil {
		q = q.Where("i.created_at >= ?", *f.From)
	}
	if f.To != nil {
		q = q.Where("i.created_at < ?", f.To.Add(24*time.Hour))
	}
	if f.Query != "" {
		q = q.Where("d.filename ILIKE ?", "%"+escapeLike(f.Query)+"%")
	}
	var total int64
	if err := q.Session(&gorm.Session{}).Count(&total).Error; err != nil {
		return nil, 0, err
	}
	var rows []portalRow
	if err := q.Order("i.created_at DESC, i.id DESC").Offset((f.Page - 1) * f.PerPage).Limit(f.PerPage).Scan(&rows).Error; err != nil {
		return nil, 0, err
	}
	out := make([]PortalFile, 0, len(rows))
	for _, r := range rows {
		out = append(out, toPortalFile(r))
	}
	return out, total, nil
}

func escapeLike(s string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(s)
}

type VersionInfo struct {
	Version      int       `json:"version"`
	Filename     string    `json:"filename"`
	SizeBytes    int64     `json:"size_bytes"`
	PageCount    *int      `json:"page_count"`
	HasWatermark bool      `json:"has_watermark"`
	UploadedBy   string    `json:"uploaded_by"`
	UploadedAt   time.Time `json:"uploaded_at"`
	Current      bool      `json:"current"`
}

type HistoryEntry struct {
	FromStatus *string   `json:"from_status"`
	ToStatus   string    `json:"to_status"`
	Label      string    `json:"label"`
	Actor      string    `json:"actor"`
	ActorType  string    `json:"actor_type"`
	Note       *string   `json:"note,omitempty"`
	At         time.Time `json:"at"`
}

func versions(db *gorm.DB, inv *models.Invoice) ([]VersionInfo, error) {
	var rows []struct {
		models.Document
		UploaderName string `gorm:"column:uploader_name"`
	}
	err := db.Table("documents AS d").
		Select("d.*, COALESCE(NULLIF(u.full_name, ''), u.username) AS uploader_name").
		Joins("JOIN user_portals u ON u.id = d.uploaded_by").
		Where("d.invoice_id = ?", inv.ID).Order("d.version DESC").Scan(&rows).Error
	out := make([]VersionInfo, 0, len(rows))
	for _, r := range rows {
		out = append(out, VersionInfo{
			Version: r.Version, Filename: r.Filename, SizeBytes: r.SizeBytes, PageCount: r.PageCount,
			HasWatermark: r.HasWatermark, UploadedBy: r.UploaderName, UploadedAt: r.CreatedAt,
			Current: inv.CurrentDocumentID != nil && *inv.CurrentDocumentID == r.ID,
		})
	}
	return out, err
}

// history lists status changes. Hospital users see back-office actors as
// "Finance team", not staff names; the back office sees names.
func history(db *gorm.DB, invoiceID uint64, forPortal bool) ([]HistoryEntry, error) {
	var rows []struct {
		models.InvoiceStatusHistory
		OfficeName *string `gorm:"column:office_name"`
		PortalName *string `gorm:"column:portal_name"`
	}
	err := db.Table("invoice_status_history AS h").
		Select("h.*, COALESCE(NULLIF(o.full_name, ''), o.username) AS office_name, COALESCE(NULLIF(p.full_name, ''), p.username) AS portal_name").
		Joins("LEFT JOIN users o ON h.actor_type = 'user' AND o.id = h.actor_id").
		Joins("LEFT JOIN user_portals p ON h.actor_type = 'user_portal' AND p.id = h.actor_id").
		Where("h.invoice_id = ?", invoiceID).Order("h.created_at, h.id").Scan(&rows).Error
	out := make([]HistoryEntry, 0, len(rows))
	for _, r := range rows {
		actor := "System"
		switch r.ActorType {
		case models.ActorUser:
			actor = "Finance team"
			if !forPortal && r.OfficeName != nil {
				actor = *r.OfficeName
			}
		case models.ActorUserPortal:
			if r.PortalName != nil {
				actor = *r.PortalName
			}
		}
		e := HistoryEntry{FromStatus: r.FromStatus, ToStatus: r.ToStatus, Label: StatusLabels[r.ToStatus], Actor: actor,
			ActorType: r.ActorType, At: r.CreatedAt}
		// Notes on system and finance steps can carry reason codes or internal
		// remarks; hospital users get the generic messages instead.
		if !forPortal || r.ActorType == models.ActorUserPortal {
			e.Note = r.Note
		}
		out = append(out, e)
	}
	return out, err
}

type PortalFileDetail struct {
	PortalFile
	Versions []VersionInfo  `json:"versions"`
	History  []HistoryEntry `json:"history"`
}

func (s *PortalService) Detail(ctx context.Context, account helpers.SessionUserData, id uint64) (*PortalFileDetail, error) {
	var row portalRow
	err := s.portalQuery(ctx, account.HospitalID).Where("i.id = ?", id).Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	db := s.DI.DB.WithContext(ctx)
	vs, err := versions(db, &row.Invoice)
	if err != nil {
		return nil, err
	}
	hs, err := history(db, row.ID, true)
	if err != nil {
		return nil, err
	}
	return &PortalFileDetail{PortalFile: toPortalFile(row), Versions: vs, History: hs}, nil
}

// Document returns a PDF version of one of the hospital's files.
func (s *PortalService) Document(ctx context.Context, account helpers.SessionUserData, id uint64, version int) (*models.Document, error) {
	if _, err := s.ownInvoice(s.DI.DB.WithContext(ctx), account, id, false); err != nil {
		return nil, err
	}
	return findDocument(s.DI.DB.WithContext(ctx), id, version)
}

func findDocument(db *gorm.DB, invoiceID uint64, version int) (*models.Document, error) {
	var doc models.Document
	err := db.Where("invoice_id = ? AND version = ?", invoiceID, version).Take(&doc).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrNotFound
	}
	return &doc, err
}
