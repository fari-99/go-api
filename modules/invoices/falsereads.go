package invoices

import (
	"context"
	"fmt"
	"math"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"go-api/helpers/confighistory"
	"go-api/modules/models"
)

// Accuracy from finance confirmations (PRD §14.2). A false read is an
// `extracted` file where finance changed an amount. Every false read is an
// alert; when a hospital's last N extracted files hold `limit` or more false
// reads, the hospital is switched to always_review until an admin fixes the
// cause and switches it back.

// RecordFalseRead raises the alert and applies the safety switch.
func RecordFalseRead(ctx context.Context, db *gorm.DB, hospitalID, invoiceID uint64) error {
	return db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var already int64
		if err := tx.Model(&models.Alert{}).Where("kind = 'false_read' AND invoice_id = ?", invoiceID).Count(&already).Error; err != nil {
			return err
		}
		if already == 0 {
			if err := tx.Create(&models.Alert{
				Kind: "false_read", HospitalID: &hospitalID, InvoiceID: &invoiceID,
				Message: fmt.Sprintf("Finance corrected an amount on extracted file #%d. Check the wording or settings for this hospital.", invoiceID),
			}).Error; err != nil {
				return err
			}
		}

		var app models.AppSettings
		if err := tx.Take(&app).Error; err != nil {
			return err
		}
		corrected, err := correctedInWindow(tx, hospitalID, app.FalseReadWindow)
		if err != nil {
			return err
		}
		if corrected < int64(app.FalseReadLimit) {
			return nil
		}

		var h models.Hospital
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", hospitalID).Take(&h).Error; err != nil {
			return err
		}
		if h.AlwaysReview {
			return nil
		}
		if err := tx.Model(&models.Hospital{}).Where("id = ?", hospitalID).Updates(map[string]interface{}{
			"always_review": true, "always_review_auto": true,
		}).Error; err != nil {
			return err
		}
		if _, err := confighistory.Record(tx, &hospitalID, confighistory.EntityHospitalSetting,
			map[string]interface{}{"always_review": false},
			map[string]interface{}{"always_review": true, "reason": fmt.Sprintf("automatic: %d of the last %d extracted files corrected", corrected, app.FalseReadWindow)},
			nil); err != nil {
			return err
		}
		return tx.Create(&models.Alert{
			Kind: "always_review_switched", HospitalID: &hospitalID,
			Message: fmt.Sprintf("%s was switched to always review: %d of its last %d extracted files were corrected by finance.", h.Name, corrected, app.FalseReadWindow),
		}).Error
	})
}

func correctedInWindow(tx *gorm.DB, hospitalID uint64, window int) (int64, error) {
	var n int64
	err := tx.Raw(`
		WITH recent AS (
			SELECT id FROM invoices
			WHERE hospital_id = ? AND engine_status = 'extracted'
			ORDER BY created_at DESC LIMIT ?
		)
		SELECT count(DISTINCT a.invoice_id) FROM invoice_field_audit a
		JOIN recent r ON r.id = a.invoice_id
		WHERE a.action = 'correct' AND a.invoice_status = 'extracted'`, hospitalID, window).Scan(&n).Error
	return n, err
}

// UpperBound95 is the one-sided 95% Clopper-Pearson upper bound of a rate with
// k events in n trials. With k = 0 it is 1 - 0.05^(1/n) (about 3/n, the rule of
// three). A target counts as met only when this bound is below it (§14.2).
func UpperBound95(k, n int64) float64 {
	if n <= 0 {
		return 1
	}
	if k >= n {
		return 1
	}
	if k == 0 {
		return 1 - math.Pow(0.05, 1/float64(n))
	}
	// Find p with P(X <= k | n, p) = 0.05 by bisection; the CDF falls as p rises.
	lo, hi := float64(k)/float64(n), 1.0
	for i := 0; i < 100; i++ {
		mid := (lo + hi) / 2
		if binomCDF(k, n, mid) > 0.05 {
			lo = mid
		} else {
			hi = mid
		}
	}
	return (lo + hi) / 2
}

func binomCDF(k, n int64, p float64) float64 {
	if p <= 0 {
		return 1
	}
	if p >= 1 {
		return 0
	}
	lp, lq := math.Log(p), math.Log1p(-p)
	lgN, _ := math.Lgamma(float64(n + 1))
	sum := 0.0
	for i := int64(0); i <= k; i++ {
		lgI, _ := math.Lgamma(float64(i + 1))
		lgNI, _ := math.Lgamma(float64(n - i + 1))
		sum += math.Exp(lgN - lgI - lgNI + float64(i)*lp + float64(n-i)*lq)
	}
	return sum
}
