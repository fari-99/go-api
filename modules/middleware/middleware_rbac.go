package middleware

import (
	"log"
	"net/http"
	"os"
	"strings"

	"go-api/helpers"
	"go-api/modules/configs"
	"go-api/modules/models"

	"github.com/gin-gonic/gin"

	"github.com/casbin/casbin/v3"
	_ "github.com/go-sql-driver/mysql"
)

// PermissionMiddleware returns the RBAC handler. RBAC_ENABLED=false turns the
// Casbin check off (the auth middleware still applies) so a fresh install can
// be bootstrapped; it is read once at startup, so changing it needs a restart.
func PermissionMiddleware() gin.HandlerFunc {
	if strings.EqualFold(strings.TrimSpace(os.Getenv("RBAC_ENABLED")), "false") {
		log.Println("WARNING: RBAC_ENABLED=false, permission checks are DISABLED; any logged-in user can call every gated route")
		return func(ctx *gin.Context) {}
	}

	return RBACHandler
}

func RBACHandler(ctx *gin.Context) {
	// must run after the auth middleware, which sets "uuid"
	uuid, ok := ctx.Get("uuid")
	uuidStr, isString := uuid.(string)
	if !ok || !isString || uuidStr == "" {
		helpers.NewResponse(ctx, http.StatusUnauthorized, "You must login to access")
		ctx.Abort()
		return
	}

	currentUser, err := helpers.GetCurrentUser(ctx, uuidStr)
	if err != nil || currentUser == nil {
		helpers.NewResponse(ctx, http.StatusUnauthorized, "You must login to access")
		ctx.Abort()
		return
	}

	// sessions created before role IDs were stored can't be checked: 401 makes the
	// client refresh or log in again, which stores them
	if currentUser.RoleIDs == nil {
		helpers.NewResponse(ctx, http.StatusUnauthorized, "session is outdated, please login again")
		ctx.Abort()
		return
	}

	routes := ctx.Request.URL.Path
	method := ctx.Request.Method

	// fmt.Printf("------------ subject := %s\n", subject)
	// fmt.Printf("------------ roles := %v\n", roles)
	// fmt.Printf("------------ routes := %s\n", routes)
	// fmt.Printf("------------ method := %s\n", method)

	// check subject permission
	// if subjectPermission, err := checkPermission(subject, routes, method); err != nil {
	//	return err
	// } else if !subjectPermission {
	//	//fmt.Printf("--- SUBJECT DON'T HAVE PERMISSION ---")
	//	return routing.NewHTTPError(http.StatusUnauthorized, "user don't have permission for this url")
	// }

	// check role permission
	allowed, err := RolesAllowed(configs.GetPermissionInstance(), currentUser.RoleIDs, routes, method)
	if err != nil {
		helpers.NewResponse(ctx, http.StatusUnauthorized, err.Error())
		ctx.Abort()
		return
	} else if allowed {
		// gin continues to the next handler when this one returns
		return
	}

	// fmt.Printf("--- DON'T HAVE PERMISSION FOR ANY ROLES ---")
	helpers.NewResponse(ctx, http.StatusForbidden, "user don't have role that have permission for this url")
	ctx.Abort()
	return
}

type Permission struct {
	Subject string
	Object  string
	Action  string
}

// RolesAllowed reports whether any of the roles may call the route.
func RolesAllowed(enforcer *casbin.SyncedEnforcer, roleIDs []models.IDType, path, method string) (bool, error) {
	for _, roleID := range roleIDs {
		allowed, err := CheckPermission(enforcer, Permission{
			Subject: models.RolePermissionSubject(roleID),
			Object:  path,
			Action:  method,
		})
		if err != nil || allowed {
			return allowed, err
		}
	}

	return false, nil
}

func CheckPermission(enforcer *casbin.SyncedEnforcer, permission Permission) (bool, error) {
	has, err := enforcer.Enforce(permission.Subject, permission.Object, permission.Action)
	return has, err
}
