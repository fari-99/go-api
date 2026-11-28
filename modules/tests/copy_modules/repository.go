package copy_modules

import (
	"errors"
	"fmt"

	"go-api/helpers"
	"go-api/modules/configs"

	paginator "github.com/dmitryburov/gorm-paginator"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

type Repository interface {
	GetDetail(ctx *gin.Context, id int64) (interface{}, bool, error)
	GetList(ctx *gin.Context, filter RequestListFilter) ([]interface{}, *paginator.Pagination, error)
	Create(ctx *gin.Context, model interface{}) (interface{}, error)
	Update(ctx *gin.Context, model interface{}) (interface{}, error)
	Delete(ctx *gin.Context, id int64) error
}

type repository struct {
	*configs.DI
}

func NewRepository(di *configs.DI) Repository {
	return repository{DI: di}
}

func (r repository) GetDetail(ctx *gin.Context, id int64) (interface{}, bool, error) {
	db := r.DB

	var model interface{}
	err := db.First(&model, id).Error
	if err != nil && errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, true, nil
	} else if err != nil {
		return nil, false, helpers.DBError(err)
	}

	return model, false, nil
}

func (r repository) GetList(ctx *gin.Context, filter RequestListFilter) ([]interface{}, *paginator.Pagination, error) {
	db := r.DB

	var models []interface{}
	page, err := paginator.Pages(&paginator.Param{
		DB: db,
		Paging: &paginator.Paging{
			Page:    filter.Page,
			OrderBy: []string{helpers.SafeOrderBy(filter.OrderBy, orderByColumns)},
			Limit:   filter.Limit,
			ShowSQL: false,
		},
	}, &models)
	if err != nil {
		return nil, nil, helpers.DBError(err)
	}

	return models, page, nil
}

func (r repository) Create(ctx *gin.Context, model interface{}) (interface{}, error) {
	db := r.DB
	err := db.Create(&model).Error
	if err != nil {
		return nil, helpers.DBError(err)
	}

	return model, nil
}

func (r repository) Update(ctx *gin.Context, model interface{}) (interface{}, error) {
	db := r.DB
	err := db.Save(&model).Error
	return model, helpers.DBError(err)
}

func (r repository) Delete(ctx *gin.Context, id int64) error {
	model, notFound, err := r.GetDetail(ctx, id)
	if notFound {
		return fmt.Errorf("model not found")
	} else if err != nil {
		return err
	}

	db := r.DB
	err = db.Delete(&model, id).Error
	return helpers.DBError(err)
}
