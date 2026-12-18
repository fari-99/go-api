package storages

import (
	"errors"

	"go-api/constant"
	"go-api/helpers"
	"go-api/modules/configs"
	"go-api/modules/models"

	paginator "github.com/dmitryburov/gorm-paginator"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

type Repository interface {
	GetDetail(ctx *gin.Context, storageID uint64) (storageModel *models.Storages, notFound bool, err error)
	Create(ctx *gin.Context, storageModel []models.Storages) ([]models.Storages, error)
	// GetList returns the user's active storages, newest first. An empty visibility means all.
	GetList(ctx *gin.Context, createdBy uint64, visibility string, page, limit int) ([]models.Storages, *paginator.Pagination, error)
	// GetByShareToken returns the active, shared storage holding the token.
	GetByShareToken(ctx *gin.Context, token string) (storageModel *models.Storages, notFound bool, err error)
	// UpdateShare sets the visibility and share token of an active storage (nil token clears it).
	UpdateShare(ctx *gin.Context, storageID uint64, visibility string, token *string) error
}

type repository struct {
	*configs.DI
}

func NewRepository(di *configs.DI) Repository {
	return repository{DI: di}
}

func (r repository) GetDetail(ctx *gin.Context, storageID uint64) (*models.Storages, bool, error) {
	db := r.DB

	var storageModel models.Storages
	err := db.Where(&models.Storages{Base: models.Base{ID: models.IDType(storageID)}}).First(&storageModel).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, true, nil
	} else if err != nil {
		return nil, false, helpers.DBError(err)
	}

	return &storageModel, false, nil
}

func (r repository) Create(ctx *gin.Context, storageModels []models.Storages) ([]models.Storages, error) {
	tx := r.DB.Begin()

	var savedModels []models.Storages
	for _, storageModel := range storageModels {
		err := tx.Create(&storageModel).Error
		if err != nil {
			tx.Rollback()
			return nil, helpers.DBError(err)
		}

		savedModels = append(savedModels, storageModel)
	}

	if err := tx.Commit().Error; err != nil {
		return nil, helpers.DBError(err)
	}
	return savedModels, nil
}

func (r repository) GetList(ctx *gin.Context, createdBy uint64, visibility string, page, limit int) ([]models.Storages, *paginator.Pagination, error) {
	db := r.DB.Where("created_by = ? AND status = ?", createdBy, constant.StatusActive)
	if visibility != "" {
		db = db.Where("visibility = ?", visibility)
	}

	var storageModels []models.Storages
	result, err := paginator.Pages(&paginator.Param{
		DB: db,
		Paging: &paginator.Paging{
			Page:    page,
			Limit:   limit,
			OrderBy: []string{"id desc"},
		},
	}, &storageModels)
	if err != nil {
		return nil, nil, helpers.DBError(err)
	}

	return storageModels, result, nil
}

func (r repository) GetByShareToken(ctx *gin.Context, token string) (*models.Storages, bool, error) {
	var storageModel models.Storages
	err := r.DB.Where("share_token = ? AND visibility = ? AND status = ?", token, constant.VisibilityShared, constant.StatusActive).
		First(&storageModel).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, true, nil
	} else if err != nil {
		return nil, false, helpers.DBError(err)
	}

	return &storageModel, false, nil
}

func (r repository) UpdateShare(ctx *gin.Context, storageID uint64, visibility string, token *string) error {
	err := r.DB.Model(&models.Storages{}).
		Where("id = ? AND status = ?", storageID, constant.StatusActive).
		Updates(map[string]any{"visibility": visibility, "share_token": token}).Error
	return helpers.DBError(err)
}
