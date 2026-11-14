package invoices

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"

	"go-api/helpers"
	"go-api/helpers/engineclient"
	"go-api/helpers/pdfstore"
	"go-api/modules/configs"
	"go-api/modules/models"
)

// Back office (PRD §8.2–§8.4): every hospital's files with amounts, evidence
// and candidates; edit, confirm, return, re-process and reopen.

var Fields = []string{"total", "payment", "outstanding"}

type OfficeService struct {
	DI     *configs.DI
	Store  pdfstore.Store
	Engine *engineclient.Client
}

func NewOfficeService(di *configs.DI) *OfficeService {
	return &OfficeService{DI: di, Store: pdfstore.FromEnv(), Engine: engineclient.FromEnv()}
}

type OfficeFilter struct {
	ListFilter
	HospitalID uint64
	Reason     string
	Sort       string // "queue" (default) | "newest" | "oldest"
}

type OfficeListItem struct {
	ID           uint64     `json:"id"`
	Filename     string     `json:"filename"`
	HospitalID   uint64     `json:"hospital_id"`
	HospitalName string     `json:"hospital_name"`
	UploadedBy   string     `json:"uploaded_by"`
	UploadedAt   time.Time  `json:"uploaded_at"`
	Status       string     `json:"status"`
	StatusLabel  string     `json:"status_label"`
	Reasons      []string   `json:"reasons"`
	ErrorCode    *string    `json:"error_code"`
	Total        *string    `json:"total"`
	Payment      *string    `json:"payment"`
	Outstanding  *string    `json:"outstanding"`
	Currency     *string    `json:"currency"`
	Version      int        `json:"version"`
	ConfirmedAt  *time.Time `json:"confirmed_at"`
	UpdatedAt    time.Time  `json:"updated_at"`
}

type officeRow struct {
	models.Invoice
	Filename     string `gorm:"column:filename"`
	Version      int    `gorm:"column:version"`
	HospitalName string `gorm:"column:hospital_name"`
	HospitalCode string `gorm:"column:hospital_code"`
	UploaderName string `gorm:"column:uploader_name"`
}

func money(d decimal.NullDecimal) *string {
	if !d.Valid {
		return nil
	}
	s := d.Decimal.StringFixed(2)
	return &s
}

func (s *OfficeService) query(ctx context.Context) *gorm.DB {
	return s.DI.DB.WithContext(ctx).Table("invoices AS i").
		Select("i.*, d.filename, d.version, h.name AS hospital_name, h.code AS hospital_code, " +
			"COALESCE(NULLIF(u.full_name, ''), u.username) AS uploader_name").
		Joins("JOIN documents d ON d.id = i.current_document_id").
		Joins("JOIN hospitals h ON h.id = i.hospital_id").
		Joins("JOIN user_portals u ON u.id = i.uploaded_by")
}

func toOfficeItem(r officeRow) OfficeListItem {
	reasons := []string(r.Reasons)
	if reasons == nil {
		reasons = []string{}
	}
	return OfficeListItem{
		ID: r.ID, Filename: r.Filename, HospitalID: r.HospitalID, HospitalName: r.HospitalName,
		UploadedBy: r.UploaderName, UploadedAt: r.CreatedAt, Status: r.Status, StatusLabel: StatusLabels[r.Status],
		Reasons: reasons, ErrorCode: r.ErrorCode, Total: money(r.Total), Payment: money(r.Payment),
		Outstanding: money(r.Outstanding), Currency: r.Currency, Version: r.Version, ConfirmedAt: r.ConfirmedAt,
		UpdatedAt: r.UpdatedAt,
	}
}

// List: the default view is the work queue (§8.2): need_review and error
// first, then extracted, oldest first.
func (s *OfficeService) List(ctx context.Context, f OfficeFilter) ([]OfficeListItem, int64, error) {
	f.normalize()
	q := s.query(ctx)
	if f.HospitalID != 0 {
		q = q.Where("i.hospital_id = ?", f.HospitalID)
	}
	if f.Status != "" {
		q = q.Where("i.status IN ?", strings.Split(f.Status, ","))
	}
	if f.Reason != "" {
		q = q.Where("(? = ANY(i.reasons) OR i.error_code = ?)", f.Reason, f.Reason)
	}
	if f.From != nil {
		q = q.Where("i.created_at >= ?", *f.From)
	}
	if f.To != nil {
		q = q.Where("i.created_at < ?", f.To.Add(24*time.Hour))
	}
	if f.Query != "" {
		like := "%" + escapeLike(f.Query) + "%"
		q = q.Where("(d.filename ILIKE ? OR h.name ILIKE ? OR CAST(i.id AS TEXT) = ?)", like, like, f.Query)
	}

	var total int64
	if err := q.Session(&gorm.Session{}).Count(&total).Error; err != nil {
		return nil, 0, err
	}

	switch f.Sort {
	case "newest":
		q = q.Order("i.created_at DESC, i.id DESC")
	case "oldest":
		q = q.Order("i.created_at, i.id")
	default:
		q = q.Order("CASE i.status WHEN 'need_review' THEN 0 WHEN 'error' THEN 0 WHEN 'extracted' THEN 1 " +
			"WHEN 'new' THEN 2 WHEN 'processing' THEN 2 ELSE 3 END, i.created_at, i.id")
	}

	var rows []officeRow
	if err := q.Offset((f.Page - 1) * f.PerPage).Limit(f.PerPage).Scan(&rows).Error; err != nil {
		return nil, 0, err
	}
	out := make([]OfficeListItem, 0, len(rows))
	for _, r := range rows {
		out = append(out, toOfficeItem(r))
	}
	return out, total, nil
}

type ReasonInfo struct {
	Code          string `json:"code"`
	Detail        string `json:"detail"`
	PortalMessage string `json:"portal_message"`
}

type AuditEntry struct {
	Field         string    `json:"field"`
	OldValue      *string   `json:"old_value"`
	NewValue      *string   `json:"new_value"`
	Action        string    `json:"action"`
	InvoiceStatus string    `json:"invoice_status"`
	User          string    `json:"user"`
	At            time.Time `json:"at"`
}

type OfficeDetail struct {
	OfficeListItem
	HospitalCode     string                     `json:"hospital_code"`
	Tolerance        string                     `json:"tolerance"`
	NumberFormat     *string                    `json:"number_format"`
	Fields           map[string]json.RawMessage `json:"fields"`
	ReasonDetails    []ReasonInfo               `json:"reason_details"`
	PortalMessages   []string                   `json:"portal_messages"`
	ReturnCategory   *string                    `json:"return_category"`
	ReturnMessage    *string                    `json:"return_message"`
	OverrideNote     *string                    `json:"override_note"`
	ConfirmedBy      *string                    `json:"confirmed_by"`
	ConfigVersion    *int                       `json:"config_version"`
	EngineStatus     *string                    `json:"engine_status"`
	ResendCount      int                        `json:"resend_count"`
	CandidateCount   int                        `json:"candidate_count"`
	HasPageLines     bool                       `json:"has_page_lines"`
	Versions         []VersionInfo              `json:"versions"`
	History          []HistoryEntry             `json:"history"`
	Audit            []AuditEntry               `json:"audit"`
	Actions          map[string]Action          `json:"actions"`
	AmountsConsistent bool                      `json:"amounts_consistent"`
	AmountsProblem   string                     `json:"amounts_problem,omitempty"`
}

// fieldsWithValues merges the stored evidence with the current amounts, so a
// manual correction shows up even though fields_json keeps the evidence.
func fieldsWithValues(inv *models.Invoice) map[string]json.RawMessage {
	evidence := map[string]map[string]interface{}{}
	if len(inv.FieldsJSON) > 0 {
		_ = json.Unmarshal(inv.FieldsJSON, &evidence)
	}
	values := map[string]decimal.NullDecimal{"total": inv.Total, "payment": inv.Payment, "outstanding": inv.Outstanding}
	out := map[string]json.RawMessage{}
	for _, name := range Fields {
		f := evidence[name]
		v := values[name]
		if f == nil && !v.Valid {
			out[name] = json.RawMessage("null")
			continue
		}
		if f == nil {
			f = map[string]interface{}{"source": "manual"}
		}
		if v.Valid {
			f["value"] = v.Decimal.StringFixed(2)
		} else {
			f["value"] = nil
		}
		if inv.Currency != nil {
			f["currency"] = *inv.Currency
		}
		b, _ := json.Marshal(f)
		out[name] = b
	}
	return out
}

func (s *OfficeService) hospitalTolerance(db *gorm.DB, hospitalID uint64) decimal.Decimal {
	var h models.Hospital
	if err := db.Where("id = ?", hospitalID).Take(&h).Error; err != nil {
		return decimal.NewFromInt(1)
	}
	return h.Tolerance
}

func (s *OfficeService) Detail(ctx context.Context, id uint64) (*OfficeDetail, error) {
	var row officeRow
	err := s.query(ctx).Where("i.id = ?", id).Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	db := s.DI.DB.WithContext(ctx)
	inv := &row.Invoice

	d := &OfficeDetail{
		OfficeListItem: toOfficeItem(row), HospitalCode: row.HospitalCode, NumberFormat: inv.NumberFormat,
		Fields: fieldsWithValues(inv), PortalMessages: PortalMessages(inv), ReturnCategory: inv.ReturnCategory,
		ReturnMessage: inv.ReturnMessage, OverrideNote: inv.OverrideNote, ConfigVersion: inv.ConfigVersion,
		EngineStatus: inv.EngineStatus, ResendCount: inv.ResendCount,
	}
	codes := append([]string{}, inv.Reasons...)
	if inv.Status == models.StatusError && inv.ErrorCode != nil {
		codes = append(codes, *inv.ErrorCode)
	}
	d.ReasonDetails = []ReasonInfo{}
	for _, code := range codes {
		d.ReasonDetails = append(d.ReasonDetails, ReasonInfo{Code: code, Detail: OfficeReasonDetails[code], PortalMessage: PortalReasonMessages[code]})
	}

	var candidates []json.RawMessage
	if len(inv.CandidatesJSON) > 0 {
		_ = json.Unmarshal(inv.CandidatesJSON, &candidates)
	}
	d.CandidateCount = len(candidates)

	var pageCount int64
	db.Table("invoice_pages").Where("document_id = ?", inv.CurrentDocumentID).Count(&pageCount)
	d.HasPageLines = pageCount > 0

	if inv.ConfirmedBy != nil {
		var name string
		db.Table("users").Select("COALESCE(NULLIF(full_name, ''), username)").Where("id = ?", *inv.ConfirmedBy).Scan(&name)
		d.ConfirmedBy = &name
	}

	tolerance := s.hospitalTolerance(db, inv.HospitalID)
	d.Tolerance = tolerance.StringFixed(2)
	check := CheckAmounts(inv.Total, inv.Payment, inv.Outstanding, tolerance)
	d.AmountsConsistent = check.Consistent
	switch {
	case len(check.Missing) > 0:
		d.AmountsProblem = "missing: " + strings.Join(check.Missing, ", ")
	default:
		d.AmountsProblem = check.Problem
	}

	editable := CanEditOrMoveOn(inv.Status)
	blocked := fmt.Sprintf("Not possible while the file is %s.", StatusLabels[inv.Status])
	act := func(ok bool) Action {
		if ok {
			return Action{Allowed: true}
		}
		return Action{Reason: blocked}
	}
	d.Actions = map[string]Action{
		"edit": act(editable), "confirm": act(editable), "return": act(editable),
		"reprocess": act(CanReprocess(inv.Status) && d.HasPageLines), "reopen": act(CanReopen(inv.Status)),
	}
	if CanReprocess(inv.Status) && !d.HasPageLines {
		d.Actions["reprocess"] = Action{Reason: "No stored page lines for this version (the file could not be read). Ask the hospital to resend or replace it."}
	}

	if d.Versions, err = versions(db, inv); err != nil {
		return nil, err
	}
	if d.History, err = history(db, inv.ID, false); err != nil {
		return nil, err
	}
	if d.Audit, err = s.audit(db, inv.ID); err != nil {
		return nil, err
	}
	return d, nil
}

func (s *OfficeService) audit(db *gorm.DB, invoiceID uint64) ([]AuditEntry, error) {
	var rows []struct {
		models.InvoiceFieldAudit
		UserName *string `gorm:"column:user_name"`
	}
	err := db.Table("invoice_field_audit AS a").
		Select("a.*, COALESCE(NULLIF(u.full_name, ''), u.username) AS user_name").
		Joins("LEFT JOIN users u ON u.id = a.user_id").
		Where("a.invoice_id = ?", invoiceID).Order("a.created_at, a.id").Scan(&rows).Error
	out := make([]AuditEntry, 0, len(rows))
	for _, r := range rows {
		user := "System"
		if r.UserName != nil {
			user = *r.UserName
		}
		out = append(out, AuditEntry{Field: r.Field, OldValue: money(r.OldValue), NewValue: money(r.NewValue),
			Action: r.Action, InvoiceStatus: r.InvoiceStatus, User: user, At: r.CreatedAt})
	}
	return out, err
}

func (s *OfficeService) Candidates(ctx context.Context, id uint64) (json.RawMessage, error) {
	var inv models.Invoice
	err := s.DI.DB.WithContext(ctx).Select("id, candidates_json").Where("id = ?", id).Take(&inv).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if len(inv.CandidatesJSON) == 0 {
		return json.RawMessage("[]"), nil
	}
	return json.RawMessage(inv.CandidatesJSON), nil
}

func (s *OfficeService) Document(ctx context.Context, id uint64, version int) (*models.Document, error) {
	return findDocument(s.DI.DB.WithContext(ctx), id, version)
}

// ParseAmount accepts a decimal string with at most 2 decimals and 15 integer
// digits. Amounts never travel as floats (PRD §9.8).
func ParseAmount(raw string) (decimal.Decimal, error) {
	raw = strings.TrimSpace(raw)
	d, err := decimal.NewFromString(raw)
	if err != nil || raw == "" {
		return decimal.Zero, fmt.Errorf("%q is not a decimal amount", raw)
	}
	if d.IsNegative() {
		return decimal.Zero, fmt.Errorf("amounts cannot be negative")
	}
	if d.Exponent() < -2 && !d.Equal(d.Round(2)) {
		return decimal.Zero, fmt.Errorf("amounts have at most 2 decimals")
	}
	if d.Truncate(0).String() != "0" && len(d.Truncate(0).String()) > 15 {
		return decimal.Zero, fmt.Errorf("amount too large")
	}
	return d.Round(2), nil
}

// UpdateFields records each correction (old value, new value, user, time). A
// correction on an `extracted` file is a false read (§14.2).
func (s *OfficeService) UpdateFields(ctx context.Context, user helpers.SessionUserData, id uint64, input map[string]*string) (*OfficeDetail, error) {
	userID := uint64(user.ID)
	parsed := map[string]decimal.NullDecimal{}
	for _, name := range Fields {
		raw, ok := input[name]
		if !ok {
			continue
		}
		if raw == nil || strings.TrimSpace(*raw) == "" {
			parsed[name] = decimal.NullDecimal{}
			continue
		}
		v, err := ParseAmount(*raw)
		if err != nil {
			return nil, InputError{Code: "invalid_amount", Message: fmt.Sprintf("%s: %v", name, err)}
		}
		parsed[name] = decimal.NewNullDecimal(v)
	}
	if len(parsed) == 0 {
		return nil, InputError{Code: "invalid", Message: "send at least one of total, payment, outstanding"}
	}

	var falseRead bool
	var hospitalID uint64
	err := s.DI.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		inv, err := lockInvoice(tx, id)
		if err != nil {
			return err
		}
		if !CanEditOrMoveOn(inv.Status) {
			return StatusConflict{Status: inv.Status, Message: fmt.Sprintf("Amounts cannot be edited while the file is %s.", StatusLabels[inv.Status])}
		}
		hospitalID = inv.HospitalID
		current := map[string]decimal.NullDecimal{"total": inv.Total, "payment": inv.Payment, "outstanding": inv.Outstanding}
		changes := map[string]interface{}{}
		for name, v := range parsed {
			old := current[name]
			if old.Valid == v.Valid && (!v.Valid || old.Decimal.Equal(v.Decimal)) {
				continue
			}
			if v.Valid {
				changes[name] = v.Decimal
			} else {
				changes[name] = nil
			}
			if err := tx.Create(&models.InvoiceFieldAudit{
				InvoiceID: id, Field: name, OldValue: old, NewValue: v, Action: "correct",
				InvoiceStatus: inv.Status, UserID: &userID,
			}).Error; err != nil {
				return err
			}
		}
		if len(changes) == 0 {
			return nil
		}
		if inv.Status == models.StatusExtracted {
			falseRead = true
		}

		// Mark corrected fields as manual in the evidence, keeping what was read.
		evidence := map[string]map[string]interface{}{}
		if len(inv.FieldsJSON) > 0 {
			_ = json.Unmarshal(inv.FieldsJSON, &evidence)
		}
		for name := range changes {
			f := evidence[name]
			if f == nil {
				f = map[string]interface{}{}
			}
			if f["source"] != "manual" {
				f["read_value"] = f["value"]
				f["read_source"] = f["source"]
			}
			f["source"] = "manual"
			f["corrected_by"] = userID
			f["corrected_at"] = time.Now().UTC()
			evidence[name] = f
		}
		b, _ := json.Marshal(evidence)
		changes["fields_json"] = models.JSONB(b)
		changes["updated_at"] = time.Now()
		return tx.Model(&models.Invoice{}).Where("id = ?", id).Updates(changes).Error
	})
	if err != nil {
		return nil, err
	}
	if falseRead {
		if err := RecordFalseRead(ctx, s.DI.DB, hospitalID, id); err != nil {
			return nil, err
		}
	}
	return s.Detail(ctx, id)
}

// Confirm moves the file to sent_to_insurance (§8.2 step 5). All three amounts
// must be present; amounts that do not add up need an explicit override note.
func (s *OfficeService) Confirm(ctx context.Context, user helpers.SessionUserData, id uint64, overrideNote string) (*OfficeDetail, error) {
	userID := uint64(user.ID)
	overrideNote = strings.TrimSpace(overrideNote)
	err := s.DI.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		inv, err := lockInvoice(tx, id)
		if err != nil {
			return err
		}
		if !CanEditOrMoveOn(inv.Status) {
			return StatusConflict{Status: inv.Status, Message: fmt.Sprintf("A file that is %s cannot be confirmed.", StatusLabels[inv.Status])}
		}
		check := CheckAmounts(inv.Total, inv.Payment, inv.Outstanding, s.hospitalTolerance(tx, inv.HospitalID))
		if len(check.Missing) > 0 {
			return InputError{Code: "amounts_missing", Message: "Enter all three amounts before confirming.",
				Details: map[string]interface{}{"missing": check.Missing}}
		}
		if !check.Consistent && overrideNote == "" {
			return InputError{Code: "override_required", Message: "The amounts don't add up (" + check.Problem + "). Add an override note to confirm anyway.",
				Details: map[string]interface{}{"problem": check.Problem}}
		}
		now := time.Now()
		extra := map[string]interface{}{"confirmed_by": userID, "confirmed_at": now, "override_note": nil}
		note := "confirmed"
		if !check.Consistent {
			extra["override_note"] = overrideNote
			note = "confirmed with override: " + overrideNote
		}
		fromStatus := inv.Status
		if err := setStatus(tx, inv, models.StatusSentToInsurance, models.ActorUser, userID, note, extra); err != nil {
			return err
		}
		values := map[string]decimal.NullDecimal{"total": inv.Total, "payment": inv.Payment, "outstanding": inv.Outstanding}
		for _, name := range Fields {
			if err := tx.Create(&models.InvoiceFieldAudit{
				InvoiceID: id, Field: name, OldValue: values[name], NewValue: values[name], Action: "confirm",
				InvoiceStatus: fromStatus, UserID: &userID,
			}).Error; err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return s.Detail(ctx, id)
}

// Return sends the file back to the hospital with a reason it will see.
func (s *OfficeService) Return(ctx context.Context, user helpers.SessionUserData, id uint64, category, message string) (*OfficeDetail, error) {
	userID := uint64(user.ID)
	message = strings.TrimSpace(message)
	if _, ok := ReturnCategories[category]; !ok {
		return nil, InputError{Code: "invalid_category", Message: "Pick a return reason category."}
	}
	if message == "" || len(message) > 1000 {
		return nil, InputError{Code: "message_required", Message: "Write a message for the hospital (at most 1000 characters)."}
	}
	err := s.DI.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		inv, err := lockInvoice(tx, id)
		if err != nil {
			return err
		}
		if !CanEditOrMoveOn(inv.Status) {
			return StatusConflict{Status: inv.Status, Message: fmt.Sprintf("A file that is %s cannot be returned.", StatusLabels[inv.Status])}
		}
		return setStatus(tx, inv, models.StatusSentToHospital, models.ActorUser, userID,
			ReturnCategories[category]+": "+message,
			map[string]interface{}{"return_category": category, "return_message": message})
	})
	if err != nil {
		return nil, err
	}
	return s.Detail(ctx, id)
}

// Reopen (admin): sent_to_insurance -> need_review with a required note.
func (s *OfficeService) Reopen(ctx context.Context, user helpers.SessionUserData, id uint64, note string) (*OfficeDetail, error) {
	userID := uint64(user.ID)
	note = strings.TrimSpace(note)
	if note == "" {
		return nil, InputError{Code: "note_required", Message: "A note is required to reopen a file."}
	}
	err := s.DI.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		inv, err := lockInvoice(tx, id)
		if err != nil {
			return err
		}
		if !CanReopen(inv.Status) {
			return StatusConflict{Status: inv.Status, Message: "Only files sent to insurance can be reopened."}
		}
		if err := setStatus(tx, inv, models.StatusNeedReview, models.ActorUser, userID, "reopened: "+note,
			map[string]interface{}{"confirmed_by": nil, "confirmed_at": nil}); err != nil {
			return err
		}
		values := map[string]decimal.NullDecimal{"total": inv.Total, "payment": inv.Payment, "outstanding": inv.Outstanding}
		for _, name := range Fields {
			if err := tx.Create(&models.InvoiceFieldAudit{
				InvoiceID: id, Field: name, OldValue: values[name], NewValue: values[name], Action: "reopen",
				InvoiceStatus: models.StatusSentToInsurance, UserID: &userID,
			}).Error; err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return s.Detail(ctx, id)
}

type ReprocessInput struct {
	InvoiceIDs []uint64 `json:"invoice_ids"`
	HospitalID uint64   `json:"hospital_id"`
	Status     string   `json:"status"`
}

// Reprocess re-runs the engine on stored page lines with the current wording
// and settings (§8.4). Files already sent to insurance are skipped.
func (s *OfficeService) Reprocess(ctx context.Context, user helpers.SessionUserData, input ReprocessInput) ([]engineclient.ReprocessResult, error) {
	ids := input.InvoiceIDs
	if len(ids) == 0 {
		if input.HospitalID == 0 {
			return nil, InputError{Code: "invalid", Message: "send invoice_ids, or hospital_id with status"}
		}
		statuses := []string{models.StatusExtracted, models.StatusNeedReview, models.StatusError}
		if input.Status != "" {
			statuses = strings.Split(input.Status, ",")
		}
		if err := s.DI.DB.WithContext(ctx).Model(&models.Invoice{}).
			Where("hospital_id = ? AND status IN ? AND status <> ?", input.HospitalID, statuses, models.StatusSentToInsurance).
			Order("id").Limit(1000).Pluck("id", &ids).Error; err != nil {
			return nil, err
		}
	}
	if len(ids) == 0 {
		return []engineclient.ReprocessResult{}, nil
	}
	if len(ids) > 1000 {
		return nil, InputError{Code: "too_many", Message: "at most 1000 files per re-process"}
	}
	return s.Engine.Reprocess(ctx, ids, uint64(user.ID))
}
