package roles

import (
	"fmt"

	paginator "github.com/dmitryburov/gorm-paginator"
	"github.com/gin-gonic/gin"

	"go-api/modules/configs"
	"go-api/modules/models"
)

type Service interface {
	GetDetail(ctx *gin.Context, id string) (*models.Roles, bool, error)
	GetList(ctx *gin.Context, filter RequestListFilter) ([]models.Roles, *paginator.Pagination, error)
	Create(ctx *gin.Context, input RequestRole) (*models.Roles, error)
	Update(ctx *gin.Context, id string, input RequestRole) (*models.Roles, error)
	CountPermissions(ctx *gin.Context, id string) (int, error)
	Delete(ctx *gin.Context, id string) error
}

type service struct {
	repo Repository
}

func NewService(repo Repository) Service {
	return service{repo: repo}
}

func (s service) GetDetail(ctx *gin.Context, id string) (*models.Roles, bool, error) {
	return s.repo.GetDetail(ctx, id)
}

func (s service) GetList(ctx *gin.Context, filter RequestListFilter) ([]models.Roles, *paginator.Pagination, error) {
	return s.repo.GetList(ctx, filter)
}

func (s service) Create(ctx *gin.Context, input RequestRole) (*models.Roles, error) {
	if err := input.Validate(); err != nil {
		return nil, err
	}

	model := models.Roles{
		RoleType: input.RoleType,
		RoleName: input.RoleName,
	}

	return s.repo.Create(ctx, model)
}

func (s service) Update(ctx *gin.Context, id string, input RequestRole) (*models.Roles, error) {
	if err := input.Validate(); err != nil {
		return nil, err
	}

	model, notFound, err := s.repo.GetDetail(ctx, id)
	if err != nil {
		return nil, err
	} else if notFound {
		return nil, fmt.Errorf("role %s does not exist", id)
	}

	model.RoleType = input.RoleType
	model.RoleName = input.RoleName

	return s.repo.Update(ctx, *model)
}

func (s service) CountPermissions(ctx *gin.Context, id string) (int, error) {
	model, notFound, err := s.repo.GetDetail(ctx, id)
	if err != nil {
		return 0, err
	} else if notFound {
		return 0, fmt.Errorf("role id [%s] does not exist", id)
	}

	subject := model.PermissionSubject()
	enforcer := configs.GetPermissionInstance()

	// Only "p" policies are counted: this app's Casbin model has no
	// [role_definition] ("g") section, so grouping policies aren't functional.
	policies, err := enforcer.GetFilteredPolicy(0, subject)
	if err != nil {
		return 0, err
	}

	return len(policies), nil
}

func (s service) Delete(ctx *gin.Context, id string) error {
	model, notFound, err := s.repo.GetDetail(ctx, id)
	if err != nil {
		return err
	} else if notFound {
		return fmt.Errorf("role id [%s] does not exist", id)
	}

	subject := model.PermissionSubject()
	enforcer := configs.GetPermissionInstance()

	if _, err = enforcer.RemoveFilteredPolicy(0, subject); err != nil {
		return err
	}

	return s.repo.Delete(ctx, id)
}
