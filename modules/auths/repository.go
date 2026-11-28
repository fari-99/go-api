package auths

import (
	"encoding/json"
	"errors"

	"github.com/gin-gonic/gin"

	"go-api/helpers"
	"go-api/modules/configs"
	"go-api/modules/models"
	"go-api/modules/users"

	"gorm.io/gorm"
)

type Repository interface {
	AuthenticatePassword(ctx *gin.Context, input RequestAuthUser) (*models.Users, bool, error)
	GetUserDetails(ctx *gin.Context, id uint64) (models.Users, error)
}

type repository struct {
	*configs.DI
}

func NewRepository(di *configs.DI) Repository {
	return repository{DI: di}
}

func (r repository) AuthenticatePassword(ctx *gin.Context, input RequestAuthUser) (*models.Users, bool, error) {
	db := r.DB

	var customerModel models.Users
	err := db.Where(&models.Users{Email: input.Email}).Find(&customerModel).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, true, nil
	} else if err != nil {
		return nil, false, helpers.DBError(err)
	}

	err = helpers.PasswordAuth(customerModel.Password, input.Password)
	if err != nil {
		return nil, false, err
	}

	// always load the full details: Roles (the Casbin subjects) are only populated
	// there, and RBAC denies a session whose roles are empty
	userModel, err := r.GetUserDetails(ctx, customerModel.ID.Uint64())
	return &userModel, false, err
}

func (r repository) GetUserDetails(ctx *gin.Context, id uint64) (models.Users, error) {
	userService := users.NewService(users.NewRepository(r.DI))
	userProfile, notFound, err := userService.UserDetails(ctx, id)
	if err != nil {
		return models.Users{}, err
	} else if notFound {
		return models.Users{}, errors.New("user not found")
	}

	var userModel models.Users
	userProfileMarshal, _ := json.Marshal(userProfile)
	_ = json.Unmarshal(userProfileMarshal, &userModel)

	return userModel, err
}
