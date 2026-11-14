package invoices

import (
	"errors"
	"fmt"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"go-api/modules/models"
)

var ErrNotFound = errors.New("file not found")

// StatusConflict is a transition the current status does not allow.
type StatusConflict struct {
	Status  string
	Message string
}

func (e StatusConflict) Error() string { return e.Message }

// InputError is a bad request (missing note, invalid amount...).
type InputError struct {
	Code    string
	Message string
	Details map[string]interface{}
}

func (e InputError) Error() string { return e.Message }

// lockInvoice reads the invoice FOR UPDATE inside tx.
func lockInvoice(tx *gorm.DB, id uint64) (*models.Invoice, error) {
	var inv models.Invoice
	err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", id).Take(&inv).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrNotFound
	}
	return &inv, err
}

// setStatus is the one way the api changes an invoice's status: a conditional
// update (`WHERE status = from`, so the worker and the api can never overwrite
// each other's transition) plus the invoice_status_history row (PRD §10.4).
func setStatus(tx *gorm.DB, inv *models.Invoice, to, actorType string, actorID uint64, note string, extra map[string]interface{}) error {
	changes := map[string]interface{}{"status": to, "updated_at": time.Now()}
	for k, v := range extra {
		changes[k] = v
	}
	res := tx.Model(&models.Invoice{}).Where("id = ? AND status = ?", inv.ID, inv.Status).Updates(changes)
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected != 1 {
		return StatusConflict{Status: inv.Status, Message: fmt.Sprintf("the file is no longer %s", inv.Status)}
	}

	from := inv.Status
	var notePtr *string
	if note != "" {
		notePtr = &note
	}
	var actor *uint64
	if actorID != 0 {
		actor = &actorID
	}
	if err := tx.Create(&models.InvoiceStatusHistory{
		InvoiceID: inv.ID, FromStatus: &from, ToStatus: to, ActorType: actorType, ActorID: actor, Note: notePtr,
	}).Error; err != nil {
		return err
	}
	inv.Status = to
	return nil
}
