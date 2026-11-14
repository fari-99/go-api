package models

import (
	"database/sql/driver"
	"encoding/json"
	"errors"
	"time"

	"github.com/lib/pq"
	"github.com/shopspring/decimal"
)

// Models for the hospital invoice service (PRD §12). They are mapped onto the
// tables created by the SQL migrations in migrations/; AutoMigrate is never used.

// User types stored in the session (PRD §11.2).
const (
	UserTypeOffice = "office" // users table, back office
	UserTypePortal = "portal" // user_portals table, hospital portal
)

// Roles are a fixed list in this version (PRD §11.2).
const (
	RoleAdmin    = "admin"
	RoleFinance  = "finance"
	RoleUploader = "uploader"
)

// Invoice statuses (PRD §7.1).
const (
	StatusNew             = "new"
	StatusProcessing      = "processing"
	StatusExtracted       = "extracted"
	StatusNeedReview      = "need_review"
	StatusError           = "error"
	StatusSentToHospital  = "sent_to_hospital"
	StatusSentToInsurance = "sent_to_insurance"
)

// JSONB holds a raw JSON value. It is written as text so it works with the
// pgx simple protocol go-api configures.
type JSONB []byte

func (j JSONB) Value() (driver.Value, error) {
	if len(j) == 0 {
		return nil, nil
	}
	return string(j), nil
}

func (j *JSONB) Scan(src interface{}) error {
	switch v := src.(type) {
	case nil:
		*j = nil
	case []byte:
		*j = append((*j)[:0], v...)
	case string:
		*j = []byte(v)
	default:
		return errors.New("JSONB: unsupported source type")
	}
	return nil
}

func (j JSONB) MarshalJSON() ([]byte, error) {
	if len(j) == 0 {
		return []byte("null"), nil
	}
	return j, nil
}

func (j *JSONB) UnmarshalJSON(data []byte) error {
	*j = append((*j)[:0], data...)
	return nil
}

// Account is what both account tables have in common.
type Account struct {
	ID                 uint64     `gorm:"column:id;primaryKey" json:"id"`
	Username           string     `gorm:"column:username" json:"username"`
	FullName           string     `gorm:"column:full_name" json:"full_name"`
	Email              string     `gorm:"column:email" json:"email"`
	PasswordHash       string     `gorm:"column:password_hash" json:"-"`
	Role               string     `gorm:"column:role" json:"role"`
	IsActive           bool       `gorm:"column:is_active" json:"is_active"`
	MustChangePassword bool       `gorm:"column:must_change_password" json:"must_change_password"`
	FailedLogins       int        `gorm:"column:failed_logins" json:"-"`
	LockedUntil        *time.Time `gorm:"column:locked_until" json:"locked_until"`
	LastLoginAt        *time.Time `gorm:"column:last_login_at" json:"last_login_at"`
	CreatedAt          time.Time  `gorm:"column:created_at" json:"created_at"`
	UpdatedAt          time.Time  `gorm:"column:updated_at" json:"updated_at"`
}

// OfficeUser is a back-office account (finance, admin).
type OfficeUser struct {
	Account
}

func (OfficeUser) TableName() string { return "users" }

// PortalUser is a hospital portal account; it belongs to one hospital.
type PortalUser struct {
	Account
	HospitalID uint64 `gorm:"column:hospital_id" json:"hospital_id"`
}

func (PortalUser) TableName() string { return "user_portals" }

type Hospital struct {
	ID               uint64          `gorm:"column:id;primaryKey" json:"id"`
	Code             string          `gorm:"column:code" json:"code"`
	Name             string          `gorm:"column:name" json:"name"`
	IsActive         bool            `gorm:"column:is_active" json:"is_active"`
	Page             string          `gorm:"column:page" json:"page"`
	Currency         string          `gorm:"column:currency" json:"currency"`
	Tolerance        decimal.Decimal `gorm:"column:tolerance" json:"tolerance"`
	ReviewIfDerived  bool            `gorm:"column:review_if_derived" json:"review_if_derived"`
	AlwaysReview     bool            `gorm:"column:always_review" json:"always_review"`
	AlwaysReviewAuto bool            `gorm:"column:always_review_auto" json:"always_review_auto"`
	CreatedAt        time.Time       `gorm:"column:created_at" json:"created_at"`
	UpdatedAt        time.Time       `gorm:"column:updated_at" json:"updated_at"`
}

func (Hospital) TableName() string { return "hospitals" }

type Invoice struct {
	ID                  uint64              `gorm:"column:id;primaryKey" json:"id"`
	HospitalID          uint64              `gorm:"column:hospital_id" json:"hospital_id"`
	UploadedBy          uint64              `gorm:"column:uploaded_by" json:"uploaded_by"`
	CurrentDocumentID   *uint64             `gorm:"column:current_document_id" json:"current_document_id"`
	Status              string              `gorm:"column:status" json:"status"`
	Reasons             pq.StringArray      `gorm:"column:reasons;type:text[]" json:"reasons"`
	ErrorCode           *string             `gorm:"column:error_code" json:"error_code"`
	ReturnCategory      *string             `gorm:"column:return_category" json:"return_category"`
	ReturnMessage       *string             `gorm:"column:return_message" json:"return_message"`
	ResendCount         int                 `gorm:"column:resend_count" json:"resend_count"`
	Total               decimal.NullDecimal `gorm:"column:total" json:"total"`
	Payment             decimal.NullDecimal `gorm:"column:payment" json:"payment"`
	Outstanding         decimal.NullDecimal `gorm:"column:outstanding" json:"outstanding"`
	DeclaredTotal       decimal.NullDecimal `gorm:"column:declared_total" json:"-"`
	DeclaredPayment     decimal.NullDecimal `gorm:"column:declared_payment" json:"-"`
	DeclaredOutstanding decimal.NullDecimal `gorm:"column:declared_outstanding" json:"-"`
	Currency            *string             `gorm:"column:currency" json:"currency"`
	NumberFormat        *string             `gorm:"column:number_format" json:"number_format"`
	FieldsJSON          JSONB               `gorm:"column:fields_json" json:"fields"`
	CandidatesJSON      JSONB               `gorm:"column:candidates_json" json:"-"`
	ConfigVersion       *int                `gorm:"column:config_version" json:"config_version"`
	EngineStatus        *string             `gorm:"column:engine_status" json:"engine_status"`
	ConfirmedBy         *uint64             `gorm:"column:confirmed_by" json:"confirmed_by"`
	ConfirmedAt         *time.Time          `gorm:"column:confirmed_at" json:"confirmed_at"`
	OverrideNote        *string             `gorm:"column:override_note" json:"override_note"`
	IdempotencyKey      *string             `gorm:"column:idempotency_key" json:"-"`
	CreatedAt           time.Time           `gorm:"column:created_at" json:"created_at"`
	UpdatedAt           time.Time           `gorm:"column:updated_at" json:"updated_at"`
}

func (Invoice) TableName() string { return "invoices" }

type Document struct {
	ID            uint64    `gorm:"column:id;primaryKey" json:"id"`
	InvoiceID     uint64    `gorm:"column:invoice_id" json:"invoice_id"`
	Version       int       `gorm:"column:version" json:"version"`
	Filename      string    `gorm:"column:filename" json:"filename"`
	StorageDriver string    `gorm:"column:storage_driver" json:"-"`
	StorageKey    string    `gorm:"column:storage_key" json:"-"`
	SizeBytes     int64     `gorm:"column:size_bytes" json:"size_bytes"`
	PageCount     *int      `gorm:"column:page_count" json:"page_count"`
	HasWatermark  bool      `gorm:"column:has_watermark" json:"has_watermark"`
	Sha256        string    `gorm:"column:sha256" json:"sha256"`
	UploadedBy    uint64    `gorm:"column:uploaded_by" json:"uploaded_by"`
	CreatedAt     time.Time `gorm:"column:created_at" json:"created_at"`
}

func (Document) TableName() string { return "documents" }

type InvoiceStatusHistory struct {
	ID         uint64    `gorm:"column:id;primaryKey" json:"id"`
	InvoiceID  uint64    `gorm:"column:invoice_id" json:"invoice_id"`
	FromStatus *string   `gorm:"column:from_status" json:"from_status"`
	ToStatus   string    `gorm:"column:to_status" json:"to_status"`
	ActorType  string    `gorm:"column:actor_type" json:"actor_type"`
	ActorID    *uint64   `gorm:"column:actor_id" json:"actor_id"`
	Note       *string   `gorm:"column:note" json:"note"`
	CreatedAt  time.Time `gorm:"column:created_at" json:"created_at"`
}

func (InvoiceStatusHistory) TableName() string { return "invoice_status_history" }

// History actor types.
const (
	ActorSystem     = "system"
	ActorUser       = "user"
	ActorUserPortal = "user_portal"
)

type InvoiceFieldAudit struct {
	ID            uint64              `gorm:"column:id;primaryKey" json:"id"`
	InvoiceID     uint64              `gorm:"column:invoice_id" json:"invoice_id"`
	Field         string              `gorm:"column:field" json:"field"`
	OldValue      decimal.NullDecimal `gorm:"column:old_value" json:"old_value"`
	NewValue      decimal.NullDecimal `gorm:"column:new_value" json:"new_value"`
	Action        string              `gorm:"column:action" json:"action"`
	InvoiceStatus string              `gorm:"column:invoice_status" json:"invoice_status"`
	UserID        *uint64             `gorm:"column:user_id" json:"user_id"`
	CreatedAt     time.Time           `gorm:"column:created_at" json:"created_at"`
}

func (InvoiceFieldAudit) TableName() string { return "invoice_field_audit" }

type FieldWording struct {
	ID         uint64    `gorm:"column:id;primaryKey" json:"id"`
	Field      string    `gorm:"column:field" json:"field"`
	Wording    string    `gorm:"column:wording" json:"wording"`
	HospitalID *uint64   `gorm:"column:hospital_id" json:"hospital_id"`
	Language   string    `gorm:"column:language" json:"language"`
	IsActive   bool      `gorm:"column:is_active" json:"is_active"`
	Source     string    `gorm:"column:source" json:"source"`
	CreatedBy  *uint64   `gorm:"column:created_by" json:"created_by"`
	CreatedAt  time.Time `gorm:"column:created_at" json:"created_at"`
	UpdatedAt  time.Time `gorm:"column:updated_at" json:"updated_at"`
}

func (FieldWording) TableName() string { return "field_wordings" }

type ConfigHistory struct {
	ID            uint64    `gorm:"column:id;primaryKey" json:"id"`
	ConfigVersion int       `gorm:"column:config_version" json:"config_version"`
	HospitalID    *uint64   `gorm:"column:hospital_id" json:"hospital_id"`
	Entity        string    `gorm:"column:entity" json:"entity"`
	OldValue      JSONB     `gorm:"column:old_value" json:"old_value"`
	NewValue      JSONB     `gorm:"column:new_value" json:"new_value"`
	UserID        *uint64   `gorm:"column:user_id" json:"user_id"`
	CreatedAt     time.Time `gorm:"column:created_at" json:"created_at"`
}

func (ConfigHistory) TableName() string { return "config_history" }

type Alert struct {
	ID             uint64     `gorm:"column:id;primaryKey" json:"id"`
	Kind           string     `gorm:"column:kind" json:"kind"`
	HospitalID     *uint64    `gorm:"column:hospital_id" json:"hospital_id"`
	InvoiceID      *uint64    `gorm:"column:invoice_id" json:"invoice_id"`
	Message        string     `gorm:"column:message" json:"message"`
	AcknowledgedBy *uint64    `gorm:"column:acknowledged_by" json:"acknowledged_by"`
	AcknowledgedAt *time.Time `gorm:"column:acknowledged_at" json:"acknowledged_at"`
	CreatedAt      time.Time  `gorm:"column:created_at" json:"created_at"`
}

func (Alert) TableName() string { return "alerts" }

type AppSettings struct {
	ID                  bool            `gorm:"column:id;primaryKey" json:"-"`
	ConfigVersion       int             `gorm:"column:config_version" json:"config_version"`
	ConfidenceThreshold decimal.Decimal `gorm:"column:confidence_threshold" json:"confidence_threshold"`
	FalseReadWindow     int             `gorm:"column:false_read_window" json:"false_read_window"`
	FalseReadLimit      int             `gorm:"column:false_read_limit" json:"false_read_limit"`
	UpdatedAt           time.Time       `gorm:"column:updated_at" json:"updated_at"`
}

func (AppSettings) TableName() string { return "app_settings" }

// MarshalJSONValue is a small helper for config_history rows.
func MarshalJSONValue(v interface{}) JSONB {
	b, _ := json.Marshal(v)
	return b
}
