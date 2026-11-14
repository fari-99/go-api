// Package dashboard: queue and reason statistics, the false-read rate per
// hospital with its 95% upper bound (PRD §13, §14.2), alerts, and the export of
// confirmed invoices (H33).
package dashboard

import (
	"encoding/csv"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"
	"github.com/spf13/cast"

	"go-api/helpers"
	"go-api/modules/configs"
	"go-api/modules/invoices"
	"go-api/modules/middleware"
	"go-api/modules/models"
)

// FalseReadTarget is the §14.3 proposal: < 0.5% of extracted files corrected.
const FalseReadTarget = 0.005

type controller struct{ di *configs.DI }

func NewRegistrator(private *gin.RouterGroup, di *configs.DI) {
	log.Println("Setup dashboard router")
	c := controller{di: di}
	private.GET("/dashboard", c.Dashboard)
	private.GET("/export", c.Export)
	private.GET("/alerts", c.Alerts)
	private.POST("/alerts/:id/ack", c.Ack)
}

func fail(ctx *gin.Context, err error) {
	log.Printf("dashboard: %v", err)
	helpers.NewResponse(ctx, http.StatusInternalServerError, gin.H{"code": "internal", "message": "Something went wrong"})
}

type hospitalStats struct {
	HospitalID      uint64           `json:"hospital_id"`
	HospitalName    string           `json:"hospital_name"`
	AlwaysReview    bool             `json:"always_review"`
	AlwaysAuto      bool             `json:"always_review_auto"`
	ByStatus        map[string]int64 `json:"by_status"`
	TopReasons      []reasonCount    `json:"top_reasons"`
	UnknownFormat   int64            `json:"unknown_format"`
	ExtractedShare  *float64         `json:"extracted_share"`
	Confirmed       int64            `json:"confirmed_extracted"`
	Corrected       int64            `json:"corrected_extracted"`
	FalseReadRate   *float64         `json:"false_read_rate"`
	FalseReadUpper  float64          `json:"false_read_upper_95"`
	FalseReadStatus string           `json:"false_read_status"`
}

type reasonCount struct {
	Code  string `json:"code"`
	Count int64  `json:"count"`
}

func (c controller) Dashboard(ctx *gin.Context) {
	db := c.di.DB.WithContext(ctx)
	byHospital := map[uint64]*hospitalStats{}
	order := []uint64{}

	var hospitals []models.Hospital
	if err := db.Order("name").Find(&hospitals).Error; err != nil {
		fail(ctx, err)
		return
	}
	for _, h := range hospitals {
		byHospital[h.ID] = &hospitalStats{HospitalID: h.ID, HospitalName: h.Name, AlwaysReview: h.AlwaysReview,
			AlwaysAuto: h.AlwaysReviewAuto, ByStatus: map[string]int64{}, TopReasons: []reasonCount{}}
		order = append(order, h.ID)
	}

	var statusRows []struct {
		HospitalID uint64
		Status     string
		N          int64
	}
	if err := db.Raw("SELECT hospital_id, status, count(*) AS n FROM invoices GROUP BY hospital_id, status").Scan(&statusRows).Error; err != nil {
		fail(ctx, err)
		return
	}
	totals := map[string]int64{}
	for _, r := range statusRows {
		if h := byHospital[r.HospitalID]; h != nil {
			h.ByStatus[r.Status] = r.N
		}
		totals[r.Status] += r.N
	}

	// Most frequent reason codes per hospital over the last 90 days (§8.4).
	var reasonRows []struct {
		HospitalID uint64
		Code       string
		N          int64
	}
	if err := db.Raw(`SELECT hospital_id, code, count(*) AS n FROM (
			SELECT hospital_id, unnest(reasons) AS code FROM invoices WHERE created_at > now() - interval '90 days'
			UNION ALL
			SELECT hospital_id, error_code FROM invoices WHERE error_code IS NOT NULL AND created_at > now() - interval '90 days'
		) r GROUP BY hospital_id, code ORDER BY n DESC`).Scan(&reasonRows).Error; err != nil {
		fail(ctx, err)
		return
	}
	for _, r := range reasonRows {
		h := byHospital[r.HospitalID]
		if h == nil {
			continue
		}
		if r.Code == "unknown_format" {
			h.UnknownFormat = r.N
		}
		if len(h.TopReasons) < 5 {
			h.TopReasons = append(h.TopReasons, reasonCount{Code: r.Code, Count: r.N})
		}
	}

	// Share reaching finance as extracted, and false reads (§14.2).
	var accRows []struct {
		HospitalID uint64
		Engine     int64
		Extracted  int64
		Confirmed  int64
		Corrected  int64
	}
	if err := db.Raw(`SELECT i.hospital_id,
			count(*) FILTER (WHERE i.engine_status IS NOT NULL) AS engine,
			count(*) FILTER (WHERE i.engine_status = 'extracted') AS extracted,
			count(*) FILTER (WHERE i.engine_status = 'extracted' AND i.status = 'sent_to_insurance') AS confirmed,
			count(*) FILTER (WHERE i.engine_status = 'extracted' AND EXISTS (
				SELECT 1 FROM invoice_field_audit a WHERE a.invoice_id = i.id AND a.action = 'correct' AND a.invoice_status = 'extracted')) AS corrected
		FROM invoices i GROUP BY i.hospital_id`).Scan(&accRows).Error; err != nil {
		fail(ctx, err)
		return
	}
	for _, r := range accRows {
		h := byHospital[r.HospitalID]
		if h == nil {
			continue
		}
		if r.Engine > 0 {
			share := float64(r.Extracted) / float64(r.Engine)
			h.ExtractedShare = &share
		}
		// Checked = confirmed extracted files, plus corrected ones not yet confirmed.
		n := r.Confirmed
		if r.Corrected > n {
			n = r.Corrected
		}
		h.Confirmed, h.Corrected = n, r.Corrected
		if n > 0 {
			rate := float64(r.Corrected) / float64(n)
			h.FalseReadRate = &rate
		}
		h.FalseReadUpper = invoices.UpperBound95(r.Corrected, n)
		if h.FalseReadUpper < FalseReadTarget {
			h.FalseReadStatus = "met"
		} else {
			h.FalseReadStatus = "not yet proven"
		}
	}
	for _, h := range byHospital {
		if h.FalseReadStatus == "" {
			h.FalseReadUpper = 1
			h.FalseReadStatus = "not yet proven"
		}
	}

	var queue struct {
		Waiting int64
		Oldest  *time.Time
	}
	db.Raw("SELECT count(*) AS waiting, min(created_at) AS oldest FROM invoices WHERE status IN ('extracted','need_review','error')").Scan(&queue)

	var median *float64
	db.Raw(`SELECT percentile_cont(0.5) WITHIN GROUP (ORDER BY extract(epoch FROM confirmed_at - created_at))
		FROM invoices WHERE confirmed_at IS NOT NULL AND confirmed_at > now() - interval '30 days'`).Scan(&median)

	var openAlerts int64
	db.Model(&models.Alert{}).Where("acknowledged_at IS NULL").Count(&openAlerts)

	stats := make([]*hospitalStats, 0, len(order))
	for _, id := range order {
		stats = append(stats, byHospital[id])
	}
	helpers.NewResponse(ctx, http.StatusOK, gin.H{
		"by_status":                    totals,
		"queue_size":                   queue.Waiting,
		"oldest_waiting_at":            queue.Oldest,
		"median_seconds_to_insurance":  median,
		"open_alerts":                  openAlerts,
		"false_read_target":            FalseReadTarget,
		"hospitals":                    stats,
		"generated_at":                 time.Now(),
	})
}

func (c controller) Alerts(ctx *gin.Context) {
	var rows []struct {
		models.Alert
		HospitalName *string `gorm:"column:hospital_name" json:"hospital_name"`
	}
	q := c.di.DB.WithContext(ctx).Table("alerts AS a").Select("a.*, h.name AS hospital_name").
		Joins("LEFT JOIN hospitals h ON h.id = a.hospital_id")
	if ctx.Query("all") != "1" {
		q = q.Where("a.acknowledged_at IS NULL")
	}
	if err := q.Order("a.created_at DESC").Limit(200).Scan(&rows).Error; err != nil {
		fail(ctx, err)
		return
	}
	helpers.NewResponse(ctx, http.StatusOK, rows)
}

func (c controller) Ack(ctx *gin.Context) {
	userID := uint64(middleware.AccountFromCtx(ctx).ID)
	res := c.di.DB.WithContext(ctx).Model(&models.Alert{}).
		Where("id = ? AND acknowledged_at IS NULL", cast.ToUint64(ctx.Param("id"))).
		Updates(map[string]interface{}{"acknowledged_by": userID, "acknowledged_at": time.Now()})
	if res.Error != nil {
		fail(ctx, res.Error)
		return
	}
	helpers.NewResponse(ctx, http.StatusOK, gin.H{"acknowledged": res.RowsAffected == 1})
}

type exportRow struct {
	InvoiceID    uint64              `json:"invoice_id"`
	HospitalCode string              `json:"hospital_code"`
	HospitalName string              `json:"hospital_name"`
	Filename     string              `json:"filename"`
	Version      int                 `json:"version"`
	UploadedAt   time.Time           `json:"uploaded_at"`
	ConfirmedAt  time.Time           `json:"confirmed_at"`
	ConfirmedBy  string              `json:"confirmed_by"`
	Total        decimal.NullDecimal `json:"-"`
	Payment      decimal.NullDecimal `json:"-"`
	Outstanding  decimal.NullDecimal `json:"-"`
	Currency     *string             `json:"currency"`
	OverrideNote *string             `json:"override_note"`
}

func amount(d decimal.NullDecimal) string {
	if !d.Valid {
		return ""
	}
	return d.Decimal.StringFixed(2)
}

// Export confirmed (sent_to_insurance) invoices by hospital and confirmation
// date range, as CSV or JSON. Amounts are decimal strings.
func (c controller) Export(ctx *gin.Context) {
	q := c.di.DB.WithContext(ctx).Table("invoices AS i").
		Select(`i.id AS invoice_id, h.code AS hospital_code, h.name AS hospital_name, d.filename, d.version,
			i.created_at AS uploaded_at, i.confirmed_at, COALESCE(NULLIF(u.full_name, ''), u.username) AS confirmed_by,
			i.total, i.payment, i.outstanding, i.currency, i.override_note`).
		Joins("JOIN hospitals h ON h.id = i.hospital_id").
		Joins("JOIN documents d ON d.id = i.current_document_id").
		Joins("LEFT JOIN users u ON u.id = i.confirmed_by").
		Where("i.status = ?", models.StatusSentToInsurance)
	if id := cast.ToUint64(ctx.Query("hospital_id")); id != 0 {
		q = q.Where("i.hospital_id = ?", id)
	}
	if t, err := time.Parse("2006-01-02", ctx.Query("from")); err == nil {
		q = q.Where("i.confirmed_at >= ?", t)
	}
	if t, err := time.Parse("2006-01-02", ctx.Query("to")); err == nil {
		q = q.Where("i.confirmed_at < ?", t.Add(24*time.Hour))
	}
	var rows []exportRow
	if err := q.Order("i.confirmed_at, i.id").Limit(100000).Scan(&rows).Error; err != nil {
		fail(ctx, err)
		return
	}

	stamp := time.Now().Format("20060102-150405")
	if ctx.Query("format") == "json" {
		out := make([]map[string]interface{}, 0, len(rows))
		for _, r := range rows {
			b, _ := json.Marshal(r)
			m := map[string]interface{}{}
			_ = json.Unmarshal(b, &m)
			m["total"], m["payment"], m["outstanding"] = amount(r.Total), amount(r.Payment), amount(r.Outstanding)
			out = append(out, m)
		}
		ctx.Header("Content-Disposition", fmt.Sprintf(`attachment; filename="confirmed-invoices-%s.json"`, stamp))
		ctx.JSON(http.StatusOK, out)
		return
	}

	ctx.Header("Content-Type", "text/csv; charset=utf-8")
	ctx.Header("Content-Disposition", fmt.Sprintf(`attachment; filename="confirmed-invoices-%s.csv"`, stamp))
	w := csv.NewWriter(ctx.Writer)
	_ = w.Write([]string{"invoice_id", "hospital_code", "hospital_name", "filename", "version", "uploaded_at",
		"confirmed_at", "confirmed_by", "total", "payment", "outstanding", "currency", "override_note"})
	for _, r := range rows {
		cur, note := "", ""
		if r.Currency != nil {
			cur = *r.Currency
		}
		if r.OverrideNote != nil {
			note = *r.OverrideNote
		}
		_ = w.Write([]string{cast.ToString(r.InvoiceID), csvSafe(r.HospitalCode), csvSafe(r.HospitalName), csvSafe(r.Filename),
			cast.ToString(r.Version), r.UploadedAt.Format(time.RFC3339), r.ConfirmedAt.Format(time.RFC3339), csvSafe(r.ConfirmedBy),
			amount(r.Total), amount(r.Payment), amount(r.Outstanding), cur, csvSafe(note)})
	}
	w.Flush()
}

// csvSafe neutralizes spreadsheet formula injection in free-text cells.
func csvSafe(s string) string {
	if s != "" && (s[0] == '=' || s[0] == '+' || s[0] == '-' || s[0] == '@') {
		return "'" + s
	}
	return s
}
