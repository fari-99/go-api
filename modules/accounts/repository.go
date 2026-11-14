package accounts

import (
	"context"
	"errors"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"go-api/modules/configs"
	"go-api/modules/models"
)

// AccountRow is an account from either table, with its hospital for portal accounts.
type AccountRow struct {
	models.Account
	HospitalID     *uint64 `gorm:"column:hospital_id" json:"hospital_id,omitempty"`
	HospitalName   *string `gorm:"column:hospital_name" json:"hospital_name,omitempty"`
	HospitalActive *bool   `gorm:"column:hospital_active" json:"-"`
}

type Repository interface {
	FindByUsername(ctx context.Context, userType, username string) (*AccountRow, error)
	FindByID(ctx context.Context, userType string, id uint64) (*AccountRow, error)
	List(ctx context.Context, userType string, hospitalID *uint64) ([]AccountRow, error)
	RecordFailedLogin(ctx context.Context, userType string, id uint64, maxFailures int, lockFor time.Duration) error
	RecordLogin(ctx context.Context, userType string, id uint64) error
	SetPassword(ctx context.Context, userType string, id uint64, hash string, mustChange bool) error
	Create(ctx context.Context, userType string, row map[string]interface{}) (uint64, error)
	Update(ctx context.Context, userType string, id uint64, changes map[string]interface{}) error
	DB() *gorm.DB
}

type repository struct {
	*configs.DI
}

func NewRepository(di *configs.DI) Repository {
	return repository{DI: di}
}

func (r repository) DB() *gorm.DB { return r.DI.DB }

func tableFor(userType string) string {
	if userType == models.UserTypePortal {
		return "user_portals"
	}
	return "users"
}

func (r repository) base(ctx context.Context, userType string) *gorm.DB {
	if userType == models.UserTypePortal {
		return r.DI.DB.WithContext(ctx).Table("user_portals AS a").
			Select("a.*, h.name AS hospital_name, h.is_active AS hospital_active").
			Joins("JOIN hospitals h ON h.id = a.hospital_id")
	}
	return r.DI.DB.WithContext(ctx).Table("users AS a").Select("a.*")
}

func (r repository) FindByUsername(ctx context.Context, userType, username string) (*AccountRow, error) {
	var row AccountRow
	err := r.base(ctx, userType).Where("lower(a.username) = lower(?)", username).Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	return &row, err
}

func (r repository) FindByID(ctx context.Context, userType string, id uint64) (*AccountRow, error) {
	var row AccountRow
	err := r.base(ctx, userType).Where("a.id = ?", id).Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	return &row, err
}

func (r repository) List(ctx context.Context, userType string, hospitalID *uint64) ([]AccountRow, error) {
	q := r.base(ctx, userType)
	if hospitalID != nil && userType == models.UserTypePortal {
		q = q.Where("a.hospital_id = ?", *hospitalID)
	}
	var rows []AccountRow
	err := q.Order("a.is_active DESC, a.username").Find(&rows).Error
	return rows, err
}

// RecordFailedLogin counts a failure and locks the account once it reaches
// maxFailures (PRD §11.2: 5 failures lock for 15 minutes).
func (r repository) RecordFailedLogin(ctx context.Context, userType string, id uint64, maxFailures int, lockFor time.Duration) error {
	return r.DI.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var acc models.Account
		if err := tx.Table(tableFor(userType)).Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("id = ?", id).Take(&acc).Error; err != nil {
			return err
		}
		failures := acc.FailedLogins + 1
		changes := map[string]interface{}{"failed_logins": failures, "updated_at": time.Now()}
		if failures >= maxFailures {
			changes["failed_logins"] = 0
			changes["locked_until"] = time.Now().Add(lockFor)
		}
		return tx.Table(tableFor(userType)).Where("id = ?", id).Updates(changes).Error
	})
}

func (r repository) RecordLogin(ctx context.Context, userType string, id uint64) error {
	now := time.Now()
	return r.DI.DB.WithContext(ctx).Table(tableFor(userType)).Where("id = ?", id).Updates(map[string]interface{}{
		"failed_logins": 0, "locked_until": nil, "last_login_at": now, "updated_at": now,
	}).Error
}

// SetPassword also unlocks the account (an admin reset is the early unlock).
func (r repository) SetPassword(ctx context.Context, userType string, id uint64, hash string, mustChange bool) error {
	return r.DI.DB.WithContext(ctx).Table(tableFor(userType)).Where("id = ?", id).Updates(map[string]interface{}{
		"password_hash": hash, "must_change_password": mustChange, "failed_logins": 0, "locked_until": nil,
		"updated_at": time.Now(),
	}).Error
}

func (r repository) Create(ctx context.Context, userType string, row map[string]interface{}) (uint64, error) {
	var id uint64
	cols, vals := []string{}, []interface{}{}
	for k, v := range row {
		cols = append(cols, k)
		vals = append(vals, v)
	}
	placeholders := ""
	quoted := ""
	for i, c := range cols {
		if i > 0 {
			placeholders += ", "
			quoted += ", "
		}
		placeholders += "?"
		quoted += c
	}
	err := r.DI.DB.WithContext(ctx).Raw(
		"INSERT INTO "+tableFor(userType)+" ("+quoted+") VALUES ("+placeholders+") RETURNING id", vals...,
	).Scan(&id).Error
	return id, err
}

func (r repository) Update(ctx context.Context, userType string, id uint64, changes map[string]interface{}) error {
	changes["updated_at"] = time.Now()
	return r.DI.DB.WithContext(ctx).Table(tableFor(userType)).Where("id = ?", id).Updates(changes).Error
}
