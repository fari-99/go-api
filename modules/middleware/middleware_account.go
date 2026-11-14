package middleware

import (
	"log"
	"net/http"
	"os"
	"strings"

	"github.com/fari-99/go-helper/token_generator"
	"github.com/gin-gonic/gin"

	"go-api/helpers"
	"go-api/modules/configs"
)

// Account sessions for the two portals (PRD §11.2). Tokens travel only in
// HttpOnly cookies scoped to the portal's API path, so a hospital session is
// never sent to /api/office and the reverse.

const (
	CtxAccount = "account"
	CtxUuid    = "uuid"

	AccessCookie  = "access_token"
	RefreshCookie = "refresh_token"
)

// AccountFromCtx returns the session's account set by AccountAuth.
func AccountFromCtx(ctx *gin.Context) helpers.SessionUserData {
	v, _ := ctx.Get(CtxAccount)
	account, _ := v.(helpers.SessionUserData)
	return account
}

// SessionUuidFromCtx returns the current session's uuid.
func SessionUuidFromCtx(ctx *gin.Context) string {
	return ctx.GetString(CtxUuid)
}

func unauthorized(ctx *gin.Context, message string) {
	helpers.NewResponse(ctx, http.StatusUnauthorized, gin.H{"code": "unauthenticated", "message": message})
	ctx.Abort()
}

// AccountAuth accepts only a live session of the given user type ("office"
// or "portal"): the token must parse and its Redis session must still exist,
// so logout, password resets, role changes and deactivation end it at once.
func AccountAuth(userType string) gin.HandlerFunc {
	return func(ctx *gin.Context) {
		cookie, err := ctx.Request.Cookie(AccessCookie)
		if err != nil || cookie.Value == "" {
			unauthorized(ctx, "You must log in")
			return
		}

		claims, err := token_generator.NewJwt(os.Getenv("JWT_SECRET_TOKEN"), os.Getenv("JWT_REFRESH_TOKEN"), os.Getenv("JWT_HMAC_HASH")).
			ParseToken("access_token", cookie.Value)
		if err != nil || claims.Uuid == "" {
			unauthorized(ctx, "Your session has expired")
			return
		}

		session, err := helpers.GetCurrentSession(ctx, claims.Uuid)
		if err != nil || session == nil {
			unauthorized(ctx, "Your session has ended")
			return
		}

		account := session.UserDetails
		if account.UserType != userType || account.ID == 0 {
			unauthorized(ctx, "This session cannot be used here")
			return
		}

		ctx.Set(CtxUuid, claims.Uuid)
		ctx.Set(CtxAccount, account)
		ctx.Set("user_id", uint64(account.ID))
		ctx.Next()
	}
}

// PasswordChangeGuard: until an admin-set password is changed, the session may
// only call `me`, change password and logout.
func PasswordChangeGuard() gin.HandlerFunc {
	return func(ctx *gin.Context) {
		account := AccountFromCtx(ctx)
		if !account.MustChangePassword {
			ctx.Next()
			return
		}

		path := ctx.Request.URL.Path
		if strings.HasSuffix(path, "/me") || strings.HasSuffix(path, "/auth/password") || strings.HasSuffix(path, "/auth/logout") {
			ctx.Next()
			return
		}

		helpers.NewResponse(ctx, http.StatusForbidden, gin.H{
			"code":    "password_change_required",
			"message": "You must set a new password before continuing",
		})
		ctx.Abort()
	}
}

// AccountRBAC enforces the Casbin policies (PRD §6.2) for the session's
// subject, `{role}-{user type}` (e.g. finance-office, uploader-portal).
func AccountRBAC() gin.HandlerFunc {
	if strings.EqualFold(strings.TrimSpace(os.Getenv("RBAC_ENABLED")), "false") {
		log.Println("WARNING: RBAC_ENABLED=false, permission checks are DISABLED (local development only)")
		return func(ctx *gin.Context) { ctx.Next() }
	}

	return func(ctx *gin.Context) {
		account := AccountFromCtx(ctx)
		subject := account.Roles + "-" + account.UserType

		allowed, err := CheckPermission(configs.GetPermissionInstance(), Permission{
			Subject: subject,
			Object:  ctx.Request.URL.Path,
			Action:  ctx.Request.Method,
		})
		if err != nil {
			helpers.NewResponse(ctx, http.StatusInternalServerError, gin.H{"message": "permission check failed"})
			ctx.Abort()
			return
		}
		if !allowed {
			helpers.NewResponse(ctx, http.StatusForbidden, gin.H{
				"code":    "forbidden",
				"message": "You do not have permission for this action",
			})
			ctx.Abort()
			return
		}
		ctx.Next()
	}
}
