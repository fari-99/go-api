// Package wordings: the wording list in the database (PRD §9.2) and the
// change history of wording and settings (§9.9). Changes take effect on the
// next extraction or re-process; there is no code change, deploy or restart.
package wordings

import (
	"errors"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/spf13/cast"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"go-api/helpers"
	"go-api/helpers/confighistory"
	"go-api/modules/configs"
	"go-api/modules/middleware"
	"go-api/modules/models"
)

var validFields = map[string]bool{"total": true, "payment": true, "outstanding": true, "ignore": true}

type controller struct{ di *configs.DI }

// NewRegistrator: GET/POST for finance and admin (finance adds wording from
// the review screen), PATCH for admin.
func NewRegistrator(private *gin.RouterGroup, di *configs.DI) {
	log.Println("Setup wordings router")
	c := controller{di: di}
	private.GET("/wordings", c.List)
	private.POST("/wordings", c.Create)
	private.PATCH("/wordings/:id", c.Update)
	private.GET("/config-history", c.History)
}

func fail(ctx *gin.Context, status int, code, message string) {
	helpers.NewResponse(ctx, status, gin.H{"code": code, "message": message})
}

type wordingOut struct {
	models.FieldWording
	HospitalName  *string `json:"hospital_name"`
	CreatedByName *string `json:"created_by_name"`
}

func (c controller) List(ctx *gin.Context) {
	q := c.di.DB.WithContext(ctx).Table("field_wordings AS w").
		Select("w.*, h.name AS hospital_name, COALESCE(NULLIF(u.full_name, ''), u.username) AS created_by_name").
		Joins("LEFT JOIN hospitals h ON h.id = w.hospital_id").
		Joins("LEFT JOIN users u ON u.id = w.created_by")
	switch v := ctx.Query("hospital_id"); v {
	case "":
	case "global":
		q = q.Where("w.hospital_id IS NULL")
	default:
		if ctx.Query("with_global") == "1" {
			q = q.Where("(w.hospital_id = ? OR w.hospital_id IS NULL)", cast.ToUint64(v))
		} else {
			q = q.Where("w.hospital_id = ?", cast.ToUint64(v))
		}
	}
	if f := ctx.Query("field"); f != "" {
		q = q.Where("w.field = ?", f)
	}
	if ctx.Query("include_inactive") != "1" {
		q = q.Where("w.is_active")
	}
	var rows []wordingOut
	if err := q.Order("w.field, w.hospital_id NULLS FIRST, lower(w.wording)").Scan(&rows).Error; err != nil {
		log.Printf("wordings: %v", err)
		fail(ctx, http.StatusInternalServerError, "internal", "Something went wrong")
		return
	}
	if rows == nil {
		rows = []wordingOut{}
	}
	helpers.NewResponse(ctx, http.StatusOK, rows)
}

type createInput struct {
	Field      string  `json:"field"`
	Wording    string  `json:"wording"`
	HospitalID *uint64 `json:"hospital_id"`
	Language   string  `json:"language"`
	FromReview bool    `json:"from_review"`
}

func snapshot(w models.FieldWording) map[string]interface{} {
	return map[string]interface{}{
		"id": w.ID, "field": w.Field, "wording": w.Wording, "hospital_id": w.HospitalID,
		"language": w.Language, "is_active": w.IsActive,
	}
}

func normalizeWording(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

func (c controller) Create(ctx *gin.Context) {
	var in createInput
	if err := ctx.ShouldBindJSON(&in); err != nil {
		fail(ctx, http.StatusBadRequest, "invalid", err.Error())
		return
	}
	in.Wording = normalizeWording(in.Wording)
	if !validFields[in.Field] {
		fail(ctx, http.StatusBadRequest, "invalid", "field must be total, payment, outstanding or ignore")
		return
	}
	if in.Wording == "" || len(in.Wording) > 100 {
		fail(ctx, http.StatusBadRequest, "invalid", "wording is required (at most 100 characters)")
		return
	}
	if in.Language == "" {
		in.Language = "id"
	}
	if in.Language != "id" && in.Language != "en" {
		fail(ctx, http.StatusBadRequest, "invalid", "language must be id or en")
		return
	}

	account := middleware.AccountFromCtx(ctx)
	userID := uint64(account.ID)
	source := "admin"
	if in.FromReview || account.Roles != models.RoleAdmin {
		source = "review"
	}

	w := models.FieldWording{Field: in.Field, Wording: in.Wording, HospitalID: in.HospitalID, Language: in.Language,
		IsActive: true, Source: source, CreatedBy: &userID}
	var existing models.FieldWording
	err := c.di.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if in.HospitalID != nil {
			var n int64
			if err := tx.Model(&models.Hospital{}).Where("id = ?", *in.HospitalID).Count(&n).Error; err != nil {
				return err
			}
			if n == 0 {
				return errBadHospital
			}
		}
		q := tx.Where("field = ? AND lower(wording) = lower(?)", in.Field, in.Wording)
		if in.HospitalID == nil {
			q = q.Where("hospital_id IS NULL")
		} else {
			q = q.Where("hospital_id = ?", *in.HospitalID)
		}
		if err := q.Take(&existing).Error; err == nil {
			return errDuplicate
		} else if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		if err := tx.Create(&w).Error; err != nil {
			return err
		}
		_, err := confighistory.Record(tx, in.HospitalID, confighistory.EntityWording, nil, snapshot(w), &userID)
		return err
	})
	switch {
	case errors.Is(err, errBadHospital):
		fail(ctx, http.StatusBadRequest, "invalid", "hospital not found")
	case errors.Is(err, errDuplicate):
		helpers.NewResponse(ctx, http.StatusConflict, gin.H{"code": "duplicate", "message": "This wording is already in the list", "existing": existing})
	case err != nil:
		log.Printf("wordings: %v", err)
		fail(ctx, http.StatusInternalServerError, "internal", "Something went wrong")
	default:
		helpers.NewResponse(ctx, http.StatusCreated, w)
	}
}

var (
	errDuplicate   = errors.New("duplicate")
	errBadHospital = errors.New("bad hospital")
	errNotFound    = errors.New("not found")
)

type updateInput struct {
	Field    *string `json:"field"`
	Wording  *string `json:"wording"`
	Language *string `json:"language"`
	IsActive *bool   `json:"is_active"`
}

// Update edits or disables an entry. Entries are disabled, never deleted, so
// history keeps them.
func (c controller) Update(ctx *gin.Context) {
	var in updateInput
	if err := ctx.ShouldBindJSON(&in); err != nil {
		fail(ctx, http.StatusBadRequest, "invalid", err.Error())
		return
	}
	id := cast.ToUint64(ctx.Param("id"))
	userID := uint64(middleware.AccountFromCtx(ctx).ID)
	var out models.FieldWording
	var bad string
	err := c.di.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", id).Take(&out).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return errNotFound
			}
			return err
		}
		before := snapshot(out)
		if in.Field != nil {
			if !validFields[*in.Field] {
				bad = "field must be total, payment, outstanding or ignore"
				return errors.New(bad)
			}
			out.Field = *in.Field
		}
		if in.Wording != nil {
			v := normalizeWording(*in.Wording)
			if v == "" || len(v) > 100 {
				bad = "wording is required (at most 100 characters)"
				return errors.New(bad)
			}
			out.Wording = v
		}
		if in.Language != nil {
			if *in.Language != "id" && *in.Language != "en" {
				bad = "language must be id or en"
				return errors.New(bad)
			}
			out.Language = *in.Language
		}
		if in.IsActive != nil {
			out.IsActive = *in.IsActive
		}
		out.UpdatedAt = time.Now()
		if err := tx.Model(&models.FieldWording{}).Where("id = ?", id).Updates(map[string]interface{}{
			"field": out.Field, "wording": out.Wording, "language": out.Language, "is_active": out.IsActive, "updated_at": out.UpdatedAt,
		}).Error; err != nil {
			if strings.Contains(err.Error(), "field_wordings_unique_idx") {
				return errDuplicate
			}
			return err
		}
		_, err := confighistory.Record(tx, out.HospitalID, confighistory.EntityWording, before, snapshot(out), &userID)
		return err
	})
	switch {
	case bad != "":
		fail(ctx, http.StatusBadRequest, "invalid", bad)
	case errors.Is(err, errNotFound):
		fail(ctx, http.StatusNotFound, "not_found", "Wording not found")
	case errors.Is(err, errDuplicate):
		fail(ctx, http.StatusConflict, "duplicate", "This wording is already in the list")
	case err != nil:
		log.Printf("wordings: %v", err)
		fail(ctx, http.StatusInternalServerError, "internal", "Something went wrong")
	default:
		helpers.NewResponse(ctx, http.StatusOK, out)
	}
}

// History lists config_history (wording and settings changes) with user names.
func (c controller) History(ctx *gin.Context) {
	var rows []struct {
		models.ConfigHistory
		UserName     *string `gorm:"column:user_name" json:"user_name"`
		HospitalName *string `gorm:"column:hospital_name" json:"hospital_name"`
	}
	q := c.di.DB.WithContext(ctx).Table("config_history AS c").
		Select("c.*, COALESCE(NULLIF(u.full_name, ''), u.username) AS user_name, h.name AS hospital_name").
		Joins("LEFT JOIN users u ON u.id = c.user_id").
		Joins("LEFT JOIN hospitals h ON h.id = c.hospital_id")
	switch v := ctx.Query("hospital_id"); v {
	case "":
	case "global":
		q = q.Where("c.hospital_id IS NULL")
	default:
		q = q.Where("c.hospital_id = ?", cast.ToUint64(v))
	}
	limit := cast.ToInt(ctx.Query("limit"))
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	if err := q.Order("c.created_at DESC, c.id DESC").Limit(limit).Scan(&rows).Error; err != nil {
		log.Printf("config history: %v", err)
		fail(ctx, http.StatusInternalServerError, "internal", "Something went wrong")
		return
	}
	var version int
	c.di.DB.WithContext(ctx).Raw("SELECT config_version FROM app_settings").Scan(&version)
	helpers.NewResponse(ctx, http.StatusOK, gin.H{"config_version": version, "items": rows})
}
