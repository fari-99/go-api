package accounts

import (
	"errors"
	"log"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/spf13/cast"

	"go-api/helpers"
	"go-api/modules/middleware"
	"go-api/modules/models"
	"go-api/pkg/redis_helpers"
)

type controller struct {
	service  Service
	userType string // the portal this controller serves
}

func cookieSecure() bool {
	return !strings.EqualFold(os.Getenv("COOKIE_SECURE"), "false")
}

// setSessionCookies hands the tokens to the browser only as HttpOnly cookies
// scoped to the portal's API path (PRD §11.2); the web app never reads them.
func (c controller) setSessionCookies(ctx *gin.Context, s *Session) {
	path := "/api/" + c.userType
	http.SetCookie(ctx.Writer, &http.Cookie{
		Name: middleware.AccessCookie, Value: s.Token.AccessToken, Path: path,
		Expires: s.Token.AccessExpiredAt, HttpOnly: true, Secure: cookieSecure(), SameSite: http.SameSiteLaxMode,
	})
	http.SetCookie(ctx.Writer, &http.Cookie{
		Name: middleware.RefreshCookie, Value: s.Token.RefreshToken, Path: path + "/auth",
		Expires: s.Token.RefreshExpiredAt, HttpOnly: true, Secure: cookieSecure(), SameSite: http.SameSiteLaxMode,
	})
}

func (c controller) clearSessionCookies(ctx *gin.Context) {
	path := "/api/" + c.userType
	for _, cookie := range []*http.Cookie{
		{Name: middleware.AccessCookie, Path: path},
		{Name: middleware.RefreshCookie, Path: path + "/auth"},
	} {
		cookie.MaxAge = -1
		cookie.Expires = time.Unix(0, 0)
		cookie.HttpOnly, cookie.Secure, cookie.SameSite = true, cookieSecure(), http.SameSiteLaxMode
		http.SetCookie(ctx.Writer, cookie)
	}
}

func errorResponse(ctx *gin.Context, err error) {
	var locked LockedError
	var conflict ConflictError
	var invalid ValidationError
	switch {
	case errors.Is(err, ErrInvalidCredentials):
		helpers.NewResponse(ctx, http.StatusUnauthorized, gin.H{"code": "invalid_credentials", "message": err.Error()})
	case errors.Is(err, ErrSessionEnded):
		helpers.NewResponse(ctx, http.StatusUnauthorized, gin.H{"code": "unauthenticated", "message": err.Error()})
	case errors.Is(err, ErrNotFound):
		helpers.NewResponse(ctx, http.StatusNotFound, gin.H{"code": "not_found", "message": err.Error()})
	case errors.As(err, &locked):
		helpers.NewResponse(ctx, http.StatusLocked, gin.H{"code": "locked", "message": err.Error(), "locked_until": locked.Until})
	case errors.As(err, &conflict):
		helpers.NewResponse(ctx, http.StatusConflict, gin.H{"code": "conflict", "message": err.Error()})
	case errors.As(err, &invalid):
		helpers.NewResponse(ctx, http.StatusBadRequest, gin.H{"code": "invalid", "message": err.Error()})
	default:
		log.Printf("accounts: %v", err)
		helpers.NewResponse(ctx, http.StatusInternalServerError, gin.H{"code": "internal", "message": "Something went wrong"})
	}
}

func meResponse(row *AccountRow, userType string) gin.H {
	out := gin.H{
		"id": row.ID, "username": row.Username, "full_name": row.FullName, "email": row.Email,
		"role": row.Role, "user_type": userType, "must_change_password": row.MustChangePassword,
		"last_login_at": row.LastLoginAt,
	}
	if row.HospitalID != nil {
		out["hospital_id"] = *row.HospitalID
		out["hospital_name"] = row.HospitalName
	}
	return out
}

func (c controller) Login(ctx *gin.Context) {
	var input LoginRequest
	if err := ctx.ShouldBindJSON(&input); err != nil || input.Validate() != nil {
		helpers.NewResponse(ctx, http.StatusBadRequest, gin.H{"code": "invalid", "message": "username and password are required"})
		return
	}
	if err := redis_helpers.CountLoginIP(ctx, ctx.ClientIP()); err != nil {
		helpers.NewResponse(ctx, http.StatusTooManyRequests, gin.H{"code": "rate_limited", "message": "Too many login attempts, please wait a few minutes"})
		return
	}

	session, err := c.service.Login(ctx, ctx.Request, c.userType, input.Username, input.Password)
	if err != nil {
		errorResponse(ctx, err)
		return
	}
	c.setSessionCookies(ctx, session)
	row, err := c.service.Me(ctx, session.Account)
	if err != nil {
		errorResponse(ctx, err)
		return
	}
	helpers.NewResponse(ctx, http.StatusOK, meResponse(row, c.userType))
}

func (c controller) Refresh(ctx *gin.Context) {
	cookie, err := ctx.Request.Cookie(middleware.RefreshCookie)
	if err != nil || cookie.Value == "" {
		c.clearSessionCookies(ctx)
		errorResponse(ctx, ErrSessionEnded)
		return
	}
	session, err := c.service.Refresh(ctx, ctx.Request, c.userType, cookie.Value)
	if err != nil {
		c.clearSessionCookies(ctx)
		errorResponse(ctx, err)
		return
	}
	c.setSessionCookies(ctx, session)
	helpers.NewResponse(ctx, http.StatusOK, gin.H{"refreshed": true, "must_change_password": session.Account.MustChangePassword})
}

func (c controller) Logout(ctx *gin.Context) {
	if err := c.service.Logout(ctx, middleware.AccountFromCtx(ctx), middleware.SessionUuidFromCtx(ctx)); err != nil {
		errorResponse(ctx, err)
		return
	}
	c.clearSessionCookies(ctx)
	helpers.NewResponse(ctx, http.StatusOK, gin.H{"logged_out": true})
}

func (c controller) ChangePassword(ctx *gin.Context) {
	var input ChangePasswordRequest
	if err := ctx.ShouldBindJSON(&input); err != nil {
		helpers.NewResponse(ctx, http.StatusBadRequest, gin.H{"code": "invalid", "message": "current and new are required"})
		return
	}
	session, err := c.service.ChangePassword(ctx, ctx.Request, middleware.AccountFromCtx(ctx), input.Current, input.New)
	if err != nil {
		errorResponse(ctx, err)
		return
	}
	c.setSessionCookies(ctx, session)
	helpers.NewResponse(ctx, http.StatusOK, gin.H{"changed": true})
}

func (c controller) Me(ctx *gin.Context) {
	row, err := c.service.Me(ctx, middleware.AccountFromCtx(ctx))
	if err != nil {
		errorResponse(ctx, err)
		return
	}
	helpers.NewResponse(ctx, http.StatusOK, meResponse(row, c.userType))
}

// --- admin: accounts of either table ----------------------------------------

type adminController struct {
	service  Service
	userType string // which table these routes manage
}

func (a adminController) List(ctx *gin.Context) {
	var hospitalID *uint64
	if v := ctx.Query("hospital_id"); v != "" {
		id := cast.ToUint64(v)
		hospitalID = &id
	}
	rows, err := a.service.List(ctx, a.userType, hospitalID)
	if err != nil {
		errorResponse(ctx, err)
		return
	}
	if rows == nil {
		rows = []AccountRow{}
	}
	helpers.NewResponse(ctx, http.StatusOK, rows)
}

func (a adminController) Get(ctx *gin.Context) {
	row, err := a.service.Get(ctx, a.userType, cast.ToUint64(ctx.Param("id")))
	if err != nil {
		errorResponse(ctx, err)
		return
	}
	helpers.NewResponse(ctx, http.StatusOK, row)
}

func (a adminController) Create(ctx *gin.Context) {
	var input CreateAccountRequest
	if err := ctx.ShouldBindJSON(&input); err != nil {
		helpers.NewResponse(ctx, http.StatusBadRequest, gin.H{"code": "invalid", "message": err.Error()})
		return
	}
	if a.userType == models.UserTypePortal && input.Role == "" {
		input.Role = models.RoleUploader
	}
	row, err := a.service.Create(ctx, a.userType, input)
	if err != nil {
		errorResponse(ctx, err)
		return
	}
	helpers.NewResponse(ctx, http.StatusCreated, row)
}

func (a adminController) Update(ctx *gin.Context) {
	var input UpdateAccountRequest
	if err := ctx.ShouldBindJSON(&input); err != nil {
		helpers.NewResponse(ctx, http.StatusBadRequest, gin.H{"code": "invalid", "message": err.Error()})
		return
	}
	row, err := a.service.Update(ctx, middleware.AccountFromCtx(ctx), a.userType, cast.ToUint64(ctx.Param("id")), input)
	if err != nil {
		errorResponse(ctx, err)
		return
	}
	helpers.NewResponse(ctx, http.StatusOK, row)
}

func (a adminController) SetPassword(ctx *gin.Context) {
	var input SetPasswordRequest
	if err := ctx.ShouldBindJSON(&input); err != nil {
		helpers.NewResponse(ctx, http.StatusBadRequest, gin.H{"code": "invalid", "message": err.Error()})
		return
	}
	if err := a.service.ResetPassword(ctx, a.userType, cast.ToUint64(ctx.Param("id")), input.Password); err != nil {
		errorResponse(ctx, err)
		return
	}
	helpers.NewResponse(ctx, http.StatusOK, gin.H{"password_set": true, "must_change_password": true})
}
