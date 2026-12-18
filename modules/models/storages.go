package models

import (
	"go-api/constant"

	"gorm.io/gorm"
)

type Storages struct {
	Base
	Type             string `gorm:"column:type" json:"type"`
	Path             string `gorm:"column:path" json:"path"`
	Filename         string `gorm:"column:filename" json:"filename"`
	Mime             string `gorm:"column:mime" json:"mime"`
	OriginalFilename string `gorm:"column:original_filename" json:"original_filename"`
	Status           int8   `gorm:"column:status" json:"status"`
	CreatedBy        IDType `gorm:"column:created_by" json:"created_by"`
	// Visibility is one of constant.Visibility*; see modules/storages/file_types.go.
	Visibility string `gorm:"column:visibility;default:private" json:"visibility"`
	// ShareToken is set while Visibility is shared. Never serialized: only the owner's share
	// endpoint returns it.
	ShareToken *string `gorm:"column:share_token" json:"-"`
	// PublicID is the signed id for the no-login routes, filled in for public records only.
	PublicID string `gorm:"-" json:"public_id,omitempty"`
}

func (Storages) TableName() string {
	return "storages"
}

func (storage *Storages) BeforeDelete(tx *gorm.DB) (err error) {
	tx.Model(storage).Update("status", constant.StatusDeleted)
	return
}
