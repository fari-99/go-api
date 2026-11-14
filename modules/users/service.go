package users

import (
	"errors"
	"fmt"
	"os"

	gohelper "github.com/fari-99/go-helper"
	"github.com/spf13/cast"

	"go-api/constant"
	"go-api/helpers"
	"go-api/helpers/notifications"
	"go-api/modules/models"

	paginator "github.com/dmitryburov/gorm-paginator"
	"github.com/gin-gonic/gin"
)

var (
	ErrInvalidCurrentPassword = errors.New("invalid current password")
	ErrWeakNewPassword        = errors.New("new password is not strong enough")
)

type Service interface {
	CreateUser(ctx *gin.Context, input RequestCreateUser) (*models.Users, error)
	UserProfile(ctx *gin.Context, userID uint64) (models.UserProfile, error)
	UserDetails(ctx *gin.Context, userID uint64) (*models.Users, bool, error)
	GetList(ctx *gin.Context, input RequestListUsers) ([]models.Users, *paginator.Pagination, error)
	GetUserRoles(ctx *gin.Context, userID uint64) ([]uint64, error)
	UpdateUserRoles(ctx *gin.Context, userID uint64, roleIDs []uint64) error
	UpdateUserAction(ctx *gin.Context, id uint64, input RequestUpdateUser) (*models.Users, error)
	DeleteUser(ctx *gin.Context, id uint64) error
	ChangePassword(ctx *gin.Context, input RequestChangePassword) (exists bool, err error)
	ForgotPassword(ctx *gin.Context, input ForgotPasswordRequest) (userCodes *models.UserCodes, notFound bool, err error)
	ForgotUsername(ctx *gin.Context, input ForgotUsernameRequest) (exists bool, err error)
	ResetPassword(ctx *gin.Context, input ResetPasswordRequest) error
}

type service struct {
	repo Repository
}

func NewService(repo Repository) Service {
	return service{repo: repo}
}

func (s service) ResetPassword(ctx *gin.Context, input ResetPasswordRequest) error {
	if err := input.Validate(); err != nil {
		return err
	}

	err := s.repo.ResetPassword(ctx, input)
	return err
}

func (s service) ForgotPassword(ctx *gin.Context, input ForgotPasswordRequest) (userCodes *models.UserCodes, notFound bool, err error) {
	if err = input.Validate(); err != nil {
		return nil, false, err
	}

	userCode, notFound, err := s.repo.ForgotPassword(ctx, input.Email)
	if err != nil {
		return nil, false, err
	} else if notFound {
		return nil, notFound, nil
	}

	return userCode, false, nil
}

func (s service) ForgotUsername(ctx *gin.Context, input ForgotUsernameRequest) (exists bool, err error) {
	if err = input.Validate(); err != nil {
		return false, err
	}

	userModel, notFound, err := s.repo.ForgotUsername(ctx, input.Email)
	if err != nil {
		return false, err
	} else if notFound {
		return false, nil
	}

	// send emails
	emails := notifications.Email{
		Subject: "Your forgotten username",
		Body:    fmt.Sprintf("your username is <strong>%s</strong>", userModel.Username),
		From:    "no-reply@fadhlan.com",
		To:      []string{input.Email},
	}

	err = notifications.SendEmail(emails)
	if err != nil {
		return false, err
	}

	return true, nil
}

func (s service) ChangePassword(ctx *gin.Context, input RequestChangePassword) (exists bool, err error) {
	uuidSession, _ := ctx.Get("uuid")
	currentUser, _ := helpers.GetCurrentUser(ctx, uuidSession.(string))

	if err = input.Validate(); err != nil {
		return false, err
	}

	userModel, notFound, err := s.repo.GetDetails(ctx, currentUser.ID.Uint64())
	if err != nil {
		return false, err
	} else if notFound {
		return notFound, nil
	}

	err = helpers.PasswordAuth(userModel.Password, input.CurrentPassword)
	if err != nil { // Password not match!!
		return true, ErrInvalidCurrentPassword
	}

	password := gohelper.Passwords{
		Email:    userModel.Email,
		Username: userModel.Username,
		Password: input.NewPassword,
	}

	hashPassword, err := gohelper.GeneratePassword(password, cast.ToInt8(os.Getenv("PASSWORD_COST")))
	if err != nil {
		return true, ErrWeakNewPassword
	}

	userModel.Password = *hashPassword
	_, err = s.repo.UpdateUser(ctx, *userModel)
	return true, err
}

func (s service) UserProfile(ctx *gin.Context, userID uint64) (models.UserProfile, error) {
	userModel, notFound, err := s.repo.GetDetails(ctx, userID)
	if err != nil {
		return models.UserProfile{}, err
	} else if notFound {
		return models.UserProfile{}, fmt.Errorf("user not found")
	}

	userProfile := models.UserProfile{
		Username:     userModel.Username,
		Email:        userModel.Email,
		Status:       userModel.Status,
		MobilePhone:  userModel.MobilePhone,
		TwoFaEnabled: userModel.TwoFaEnabled,

		CreatedAt: userModel.CreatedAt,
		UpdatedAt: userModel.UpdatedAt,

		TwoFaModels: userModel.TwoFaModels,
	}

	return userProfile, nil
}

func (s service) UserDetails(ctx *gin.Context, userID uint64) (*models.Users, bool, error) {
	userModel, notFound, err := s.repo.GetDetails(ctx, userID)
	return userModel, notFound, err
}

func (s service) GetList(ctx *gin.Context, input RequestListUsers) ([]models.Users, *paginator.Pagination, error) {
	return s.repo.GetList(ctx, input)
}

func (s service) GetUserRoles(ctx *gin.Context, userID uint64) ([]uint64, error) {
	return s.repo.GetUserRoleIDs(ctx, userID)
}

func (s service) UpdateUserRoles(ctx *gin.Context, userID uint64, roleIDs []uint64) error {
	_, notFound, err := s.repo.GetDetails(ctx, userID)
	if err != nil {
		return err
	} else if notFound {
		return fmt.Errorf("user not found")
	}

	return s.repo.SetUserRoles(ctx, userID, roleIDs)
}

func (s service) UpdateUserAction(ctx *gin.Context, id uint64, input RequestUpdateUser) (*models.Users, error) {
	if err := input.Validate(); err != nil {
		return nil, err
	}

	userModel, notFound, err := s.repo.GetDetails(ctx, id)
	if err != nil {
		return nil, err
	} else if notFound {
		return nil, fmt.Errorf("user not found")
	}

	userModel.Username = input.Username
	userModel.Email = input.Email
	userModel.MobilePhone = input.MobilePhone
	userModel.Status = input.Status

	return s.repo.UpdateUser(ctx, *userModel)
}

func (s service) DeleteUser(ctx *gin.Context, id uint64) error {
	_, notFound, err := s.repo.GetDetails(ctx, id)
	if err != nil {
		return err
	} else if notFound {
		return fmt.Errorf("user not found")
	}

	return s.repo.DeleteUser(ctx, id)
}

func (s service) CreateUser(ctx *gin.Context, input RequestCreateUser) (*models.Users, error) {
	if err := input.Validate(); err != nil {
		return nil, err
	}

	password := gohelper.Passwords{
		Email:    input.Email,
		Username: input.Username,
		Password: input.Password,
	}

	hashPassword, err := gohelper.GeneratePassword(password, cast.ToInt8(os.Getenv("PASSWORD_COST")))
	if err != nil {
		return nil, err
	}

	userModel := models.Users{
		Username: input.Username,
		Password: *hashPassword,
		Email:    input.Email,
		Status:   constant.StatusActive,
	}

	savedModel, err := s.repo.CreateUser(ctx, userModel)
	return savedModel, err
}
