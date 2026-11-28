package security_cameras

import (
	"errors"
	"fmt"

	"go-api/helpers"
	"go-api/modules/configs"
	"go-api/modules/models"

	paginator "github.com/dmitryburov/gorm-paginator"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

type Repository interface {
	GetDetail(ctx *gin.Context, id string) (*models.SecurityCameras, bool, error)
	GetList(ctx *gin.Context, filter RequestListFilter) ([]models.SecurityCameras, *paginator.Pagination, error)
	Create(ctx *gin.Context, model models.SecurityCameras) (*models.SecurityCameras, error)
	Update(ctx *gin.Context, model models.SecurityCameras) (*models.SecurityCameras, error)
	Delete(ctx *gin.Context, id string) error
}

type repository struct {
	*configs.DI
}

func NewRepository(di *configs.DI) Repository {
	return repository{DI: di}
}

func (r repository) GetDetail(ctx *gin.Context, id string) (*models.SecurityCameras, bool, error) {
	db := r.DB

	var model models.SecurityCameras
	err := db.Where("id = ?", id).First(&model).Error
	if err != nil && errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, true, nil
	} else if err != nil {
		return nil, false, helpers.DBError(err)
	}

	return &model, false, nil
}

func (r repository) GetList(ctx *gin.Context, filter RequestListFilter) ([]models.SecurityCameras, *paginator.Pagination, error) {
	db := r.DB

	var secCameraModels []models.SecurityCameras
	page, err := paginator.Pages(&paginator.Param{
		DB: db,
		Paging: &paginator.Paging{
			Page:    filter.Page,
			OrderBy: []string{helpers.SafeOrderBy(filter.OrderBy, orderByColumns)},
			Limit:   filter.Limit,
			ShowSQL: false,
		},
	}, &secCameraModels)
	if err != nil {
		return nil, nil, helpers.DBError(err)
	}

	return secCameraModels, page, nil
}

func (r repository) Create(ctx *gin.Context, model models.SecurityCameras) (*models.SecurityCameras, error) {
	db := r.DB
	err := db.Create(&model).Error
	if err != nil {
		return nil, helpers.DBError(err)
	}

	return &model, nil
}

func (r repository) Update(ctx *gin.Context, model models.SecurityCameras) (*models.SecurityCameras, error) {
	db := r.DB
	err := db.Save(&model).Error
	return &model, helpers.DBError(err)
}

func (r repository) Delete(ctx *gin.Context, id string) error {
	model, notFound, err := r.GetDetail(ctx, id)
	if err != nil {
		return err
	} else if notFound {
		return fmt.Errorf("security camera %s not found", id)
	}

	db := r.DB
	err = db.Where("id = ?", id).Delete(&model).Error
	return helpers.DBError(err)
}
