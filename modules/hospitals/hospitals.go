// Package hospitals: hospitals and their per-hospital engine settings
// (PRD §9.9), and the Test endpoint (§8.5).
package hospitals

import (
	"errors"
	"io"
	"log"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"
	"github.com/spf13/cast"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"go-api/helpers"
	"go-api/helpers/confighistory"
	"go-api/helpers/engineclient"
	"go-api/modules/configs"
	"go-api/modules/middleware"
	"go-api/modules/models"
)

type controller struct {
	di     *configs.DI
	engine *engineclient.Client
}

// NewRegistrator: GET for finance and admin; POST/PATCH and Test for admin
// (enforced by the Casbin policies).
func NewRegistrator(private *gin.RouterGroup, di *configs.DI) {
	log.Println("Setup hospitals router")
	c := controller{di: di, engine: engineclient.FromEnv()}
	private.GET("/hospitals", c.List)
	private.POST("/hospitals", c.Create)
	private.GET("/hospitals/:id", c.Get)
	private.PATCH("/hospitals/:id", c.Update)
	private.POST("/hospitals/:id/test", c.Test)
}

type hospitalOut struct {
	models.Hospital
	Tolerance     string `json:"tolerance"`
	PortalUsers   int64  `json:"portal_users"`
	Files         int64  `json:"files"`
	OpenFiles     int64  `json:"open_files"`
	HospitalWords int64  `json:"hospital_wordings"`
}

func fail(ctx *gin.Context, status int, code, message string) {
	helpers.NewResponse(ctx, status, gin.H{"code": code, "message": message})
}

func (c controller) list(ctx *gin.Context, id uint64) ([]hospitalOut, error) {
	var rows []struct {
		models.Hospital
		PortalUsers   int64 `gorm:"column:portal_users"`
		Files         int64 `gorm:"column:files"`
		OpenFiles     int64 `gorm:"column:open_files"`
		HospitalWords int64 `gorm:"column:hospital_wordings"`
	}
	q := c.di.DB.WithContext(ctx).Table("hospitals AS h").Select(`h.*,
		(SELECT count(*) FROM user_portals u WHERE u.hospital_id = h.id AND u.is_active) AS portal_users,
		(SELECT count(*) FROM invoices i WHERE i.hospital_id = h.id) AS files,
		(SELECT count(*) FROM invoices i WHERE i.hospital_id = h.id AND i.status IN ('extracted','need_review','error')) AS open_files,
		(SELECT count(*) FROM field_wordings w WHERE w.hospital_id = h.id AND w.is_active) AS hospital_wordings`)
	if id != 0 {
		q = q.Where("h.id = ?", id)
	}
	if err := q.Order("h.is_active DESC, h.name").Scan(&rows).Error; err != nil {
		return nil, err
	}
	out := make([]hospitalOut, 0, len(rows))
	for _, r := range rows {
		out = append(out, hospitalOut{Hospital: r.Hospital, Tolerance: r.Hospital.Tolerance.StringFixed(2),
			PortalUsers: r.PortalUsers, Files: r.Files, OpenFiles: r.OpenFiles, HospitalWords: r.HospitalWords})
	}
	return out, nil
}

func (c controller) List(ctx *gin.Context) {
	out, err := c.list(ctx, 0)
	if err != nil {
		log.Printf("hospitals: %v", err)
		fail(ctx, http.StatusInternalServerError, "internal", "Something went wrong")
		return
	}
	helpers.NewResponse(ctx, http.StatusOK, out)
}

func (c controller) Get(ctx *gin.Context) {
	out, err := c.list(ctx, cast.ToUint64(ctx.Param("id")))
	if err != nil {
		fail(ctx, http.StatusInternalServerError, "internal", "Something went wrong")
		return
	}
	if len(out) == 0 {
		fail(ctx, http.StatusNotFound, "not_found", "Hospital not found")
		return
	}
	helpers.NewResponse(ctx, http.StatusOK, out[0])
}

// HospitalInput: settings with their §9.9 defaults when omitted on create.
type HospitalInput struct {
	Code            *string `json:"code"`
	Name            *string `json:"name"`
	IsActive        *bool   `json:"is_active"`
	Page            *string `json:"page"`
	Currency        *string `json:"currency"`
	Tolerance       *string `json:"tolerance"`
	ReviewIfDerived *bool   `json:"review_if_derived"`
	AlwaysReview    *bool   `json:"always_review"`
}

var codeRe = regexp.MustCompile(`^[A-Za-z0-9_-]{2,32}$`)
var currencyRe = regexp.MustCompile(`^[A-Z]{3}$`)

// settings extracts the engine settings (recorded in config_history) from h.
func settings(h models.Hospital) map[string]interface{} {
	return map[string]interface{}{
		"page": h.Page, "currency": h.Currency, "tolerance": h.Tolerance.StringFixed(2),
		"review_if_derived": h.ReviewIfDerived, "always_review": h.AlwaysReview,
	}
}

func apply(h *models.Hospital, in HospitalInput) error {
	if in.Name != nil {
		name := strings.TrimSpace(*in.Name)
		if name == "" || len(name) > 200 {
			return errors.New("name is required (at most 200 characters)")
		}
		h.Name = name
	}
	if in.IsActive != nil {
		h.IsActive = *in.IsActive
	}
	if in.Page != nil {
		if *in.Page != "any" && *in.Page != "last" {
			return errors.New(`page must be "any" or "last"`)
		}
		h.Page = *in.Page
	}
	if in.Currency != nil {
		cur := strings.ToUpper(strings.TrimSpace(*in.Currency))
		if !currencyRe.MatchString(cur) {
			return errors.New("currency must be a 3-letter code, e.g. IDR")
		}
		h.Currency = cur
	}
	if in.Tolerance != nil {
		t, err := decimal.NewFromString(strings.TrimSpace(*in.Tolerance))
		if err != nil || t.IsNegative() || t.GreaterThan(decimal.NewFromInt(1_000_000)) {
			return errors.New("tolerance must be a non-negative amount")
		}
		h.Tolerance = t.Round(2)
	}
	if in.ReviewIfDerived != nil {
		h.ReviewIfDerived = *in.ReviewIfDerived
	}
	if in.AlwaysReview != nil {
		h.AlwaysReview = *in.AlwaysReview
		if !h.AlwaysReview {
			h.AlwaysReviewAuto = false
		}
	}
	return nil
}

func (c controller) Create(ctx *gin.Context) {
	var in HospitalInput
	if err := ctx.ShouldBindJSON(&in); err != nil || in.Code == nil || in.Name == nil {
		fail(ctx, http.StatusBadRequest, "invalid", "code and name are required")
		return
	}
	code := strings.ToUpper(strings.TrimSpace(*in.Code))
	if !codeRe.MatchString(code) {
		fail(ctx, http.StatusBadRequest, "invalid", "code: 2-32 letters, digits, - or _")
		return
	}
	h := models.Hospital{Code: code, IsActive: true, Page: "any", Currency: "IDR", Tolerance: decimal.NewFromInt(1), ReviewIfDerived: true}
	if err := apply(&h, in); err != nil {
		fail(ctx, http.StatusBadRequest, "invalid", err.Error())
		return
	}
	userID := uint64(middleware.AccountFromCtx(ctx).ID)
	err := c.di.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var exists int64
		if err := tx.Model(&models.Hospital{}).Where("upper(code) = ?", code).Count(&exists).Error; err != nil {
			return err
		}
		if exists > 0 {
			return errConflict
		}
		if err := tx.Create(&h).Error; err != nil {
			return err
		}
		_, err := confighistory.Record(tx, &h.ID, confighistory.EntityHospitalSetting, nil, settings(h), &userID)
		return err
	})
	if errors.Is(err, errConflict) {
		fail(ctx, http.StatusConflict, "conflict", "A hospital with this code already exists")
		return
	}
	if err != nil {
		log.Printf("hospitals: %v", err)
		fail(ctx, http.StatusInternalServerError, "internal", "Something went wrong")
		return
	}
	out, _ := c.list(ctx, h.ID)
	helpers.NewResponse(ctx, http.StatusCreated, out[0])
}

var errConflict = errors.New("conflict")
var errNotFound = errors.New("not found")

func (c controller) Update(ctx *gin.Context) {
	var in HospitalInput
	if err := ctx.ShouldBindJSON(&in); err != nil {
		fail(ctx, http.StatusBadRequest, "invalid", err.Error())
		return
	}
	if in.Code != nil {
		fail(ctx, http.StatusBadRequest, "invalid", "the hospital code cannot be changed")
		return
	}
	id := cast.ToUint64(ctx.Param("id"))
	userID := uint64(middleware.AccountFromCtx(ctx).ID)
	var deactivated bool
	var badInput error
	err := c.di.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var h models.Hospital
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", id).Take(&h).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return errNotFound
			}
			return err
		}
		before := settings(h)
		wasActive := h.IsActive
		if err := apply(&h, in); err != nil {
			badInput = err
			return err
		}
		h.UpdatedAt = time.Now()
		if err := tx.Model(&models.Hospital{}).Where("id = ?", id).Updates(map[string]interface{}{
			"name": h.Name, "is_active": h.IsActive, "page": h.Page, "currency": h.Currency, "tolerance": h.Tolerance,
			"review_if_derived": h.ReviewIfDerived, "always_review": h.AlwaysReview,
			"always_review_auto": h.AlwaysReviewAuto, "updated_at": h.UpdatedAt,
		}).Error; err != nil {
			return err
		}
		deactivated = wasActive && !h.IsActive

		after := settings(h)
		oldChanged, newChanged := map[string]interface{}{}, map[string]interface{}{}
		for k, v := range after {
			if before[k] != v {
				oldChanged[k], newChanged[k] = before[k], v
			}
		}
		if len(newChanged) == 0 {
			return nil
		}
		_, err := confighistory.Record(tx, &id, confighistory.EntityHospitalSetting, oldChanged, newChanged, &userID)
		return err
	})
	switch {
	case badInput != nil:
		fail(ctx, http.StatusBadRequest, "invalid", badInput.Error())
		return
	case errors.Is(err, errNotFound):
		fail(ctx, http.StatusNotFound, "not_found", "Hospital not found")
		return
	case err != nil:
		log.Printf("hospitals: %v", err)
		fail(ctx, http.StatusInternalServerError, "internal", "Something went wrong")
		return
	}

	if deactivated {
		// A deactivated hospital's users can no longer log in; end their sessions now.
		var ids []uint64
		c.di.DB.WithContext(ctx).Table("user_portals").Where("hospital_id = ?", id).Pluck("id", &ids)
		for _, uid := range ids {
			_ = helpers.EndAllSessions(ctx, helpers.AccountSessionKey(models.UserTypePortal, uid))
		}
	}
	out, _ := c.list(ctx, id)
	helpers.NewResponse(ctx, http.StatusOK, out[0])
}

// Test runs sample PDFs through page reading and the engine with this
// hospital's wording and settings; nothing is saved (§8.5).
func (c controller) Test(ctx *gin.Context) {
	id := cast.ToUint64(ctx.Param("id"))
	var exists int64
	c.di.DB.WithContext(ctx).Model(&models.Hospital{}).Where("id = ?", id).Count(&exists)
	if exists == 0 {
		fail(ctx, http.StatusNotFound, "not_found", "Hospital not found")
		return
	}
	form, err := ctx.MultipartForm()
	if err != nil || len(form.File["files"]) == 0 {
		fail(ctx, http.StatusBadRequest, "invalid", "attach one or more PDFs as `files`")
		return
	}
	if len(form.File["files"]) > 30 {
		fail(ctx, http.StatusBadRequest, "invalid", "at most 30 files per test")
		return
	}
	var files []engineclient.TestFile
	for _, fh := range form.File["files"] {
		f, err := fh.Open()
		if err != nil {
			fail(ctx, http.StatusBadRequest, "invalid", "cannot read "+fh.Filename)
			return
		}
		data, err := io.ReadAll(io.LimitReader(f, 20<<20+1))
		f.Close()
		if err != nil {
			fail(ctx, http.StatusBadRequest, "invalid", "cannot read "+fh.Filename)
			return
		}
		files = append(files, engineclient.TestFile{Filename: fh.Filename, Data: data})
	}
	hasWatermark := strings.EqualFold(ctx.PostForm("has_watermark"), "true")
	out, err := c.engine.Test(ctx, id, hasWatermark, files)
	if err != nil {
		log.Printf("hospitals test: %v", err)
		fail(ctx, http.StatusBadGateway, "engine_unavailable", "The engine could not run the test")
		return
	}
	helpers.NewResponse(ctx, http.StatusOK, out)
}
