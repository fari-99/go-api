package permissions

import (
	"net/http"

	"go-api/constant/constant_models"
	"go-api/helpers"
	"go-api/modules/configs"
	"go-api/modules/middleware"

	"github.com/casbin/casbin/v3"
	"github.com/gin-gonic/gin"
)

type controller struct {
	service  Service
	enforcer func() *casbin.SyncedEnforcer
}

// CheckAction godoc
// @Summary      Check permission
// @Tags         permissions
// @Accept       json
// @Produce      json
// @Security     BearerAuth
// @Param        body  body  CheckPermissions  true  "Request body"
// @Success      200  {object}  helpers.Response
// @Failure      400  {object}  helpers.Response
// @Failure      401  {object}  helpers.Response
// @Failure      403  {object}  helpers.Response
// @Router       /permissions/check [post]
func (r controller) CheckAction(ctx *gin.Context) {
	var input CheckPermissions
	if err := ctx.BindJSON(&input); err != nil {
		helpers.NewResponse(ctx, http.StatusBadRequest, map[string]interface{}{
			"error":         err.Error(),
			"error_message": "invalid input check permission",
		})
		return
	}
	if err := input.Validate(); err != nil {
		helpers.NewResponse(ctx, http.StatusBadRequest, map[string]interface{}{
			"error":         err.Error(),
			"error_message": "invalid input check permission",
		})
		return
	}

	currentUser, err := helpers.GetCurrentUser(ctx, ctx.GetString("uuid"))
	if err != nil {
		helpers.NewResponse(ctx, http.StatusUnauthorized, "You must login to access")
		return
	}

	allowed, err := middleware.RolesAllowed(r.enforcer(), currentUser.RoleIDs, input.Path, input.Method)
	if err != nil {
		helpers.NewResponse(ctx, http.StatusBadRequest, map[string]interface{}{
			"error_message": "error check permission",
			"error":         err.Error(),
		})
		return
	} else if !allowed {
		helpers.NewResponse(ctx, http.StatusForbidden, "you don't have any permission to access this route")
		return
	}

	helpers.NewResponse(ctx, http.StatusOK, "you have permission to access this route")
}

// GetAction godoc
// @Summary      List RBAC policies
// @Tags         permissions
// @Produce      json
// @Success      200  {object}  helpers.Response
// @Router       /permissions/ [get]
func (r controller) GetAction(ctx *gin.Context) {
	enforcer := r.enforcer()
	allRoutes := configs.GetGinApplication().Routes()

	// get all roles
	userRoles, err := r.service.GetRoles(ctx)
	if err != nil {
		helpers.NewResponse(ctx, http.StatusBadRequest, map[string]interface{}{
			"error_message": "failed to get user roles",
			"error":         err.Error(),
		})
		return
	}

	type Subject struct {
		Subject string `json:"subject"` // policy subject to send to create/delete
		Name    string `json:"name"`    // display only, not unique
		Enabled bool   `json:"enabled"`
	}

	type Data struct {
		Routes  string    `json:"routes"`
		Method  string    `json:"method"`
		Subject []Subject `json:"subject"`
	}

	var allData []Data
	for _, route := range allRoutes {
		routePath := route.Path
		method := route.Method

		var subjects []Subject
		for _, userRole := range userRoles {
			roleSubject := userRole.PermissionSubject()
			has, _ := enforcer.Enforce(roleSubject, routePath, method) // check if enforce working or not
			subject := Subject{
				Subject: roleSubject,
				Name:    constant_models.GetRoleLabel(userRole.RoleName, userRole.RoleType),
				Enabled: has,
			}

			subjects = append(subjects, subject)
		}

		data := Data{
			Routes:  routePath,
			Method:  method,
			Subject: subjects,
		}

		allData = append(allData, data)
	}

	helpers.NewResponse(ctx, http.StatusOK, allData)
	return
}

// EditAction godoc
// @Summary      Update RBAC policy
// @Tags         permissions
// @Accept       json
// @Produce      json
// @Param        body  body  EditPermissions  true  "Request body"
// @Success      200  {object}  helpers.Response
// @Failure      400  {object}  helpers.Response
// @Router       /permissions/update [put]
func (r controller) EditAction(ctx *gin.Context) {
	var input EditPermissions
	if err := ctx.BindJSON(&input); err != nil {
		helpers.NewResponse(ctx, http.StatusBadRequest, map[string]interface{}{
			"error":         err.Error(),
			"error_message": "invalid input edit permission",
		})
		return
	}
	if err := input.Validate(); err != nil {
		helpers.NewResponse(ctx, http.StatusBadRequest, map[string]interface{}{
			"error":         err.Error(),
			"error_message": "invalid input edit permission",
		})
		return
	}

	oldPolicy := []string{input.OldPolicy.Subject, input.OldPolicy.Route, input.OldPolicy.Method}
	newPolicy := []string{input.NewPolicy.Subject, input.NewPolicy.Route, input.NewPolicy.Method}

	enforcer := r.enforcer()
	if input.NewPolicy.PType == "p" {
		hasPolicy, err := enforcer.HasPolicy(input.OldPolicy.Subject, input.OldPolicy.Route, input.OldPolicy.Method)
		if err != nil {
			helpers.NewResponse(ctx, http.StatusBadRequest, map[string]interface{}{
				"error_message": "error check permission",
				"error":         err.Error(),
			})
			return
		} else if !hasPolicy {
			helpers.NewResponse(ctx, http.StatusBadRequest, map[string]interface{}{
				"error_message": "error check permission",
				"error":         "policy not found",
			})
			return
		}

		// moving onto an existing policy would leave a duplicate that survives a delete
		if exists, err := enforcer.HasPolicy(newPolicy); err != nil {
			helpers.NewResponse(ctx, http.StatusBadRequest, map[string]interface{}{
				"error_message": "error check permission",
				"error":         err.Error(),
			})
			return
		} else if exists {
			helpers.NewResponse(ctx, http.StatusBadRequest, map[string]interface{}{
				"error_message": "error check permission",
				"error":         "policy already created",
			})
			return
		}

		success, err := enforcer.UpdatePolicy(oldPolicy, newPolicy)
		if err != nil {
			helpers.NewResponse(ctx, http.StatusBadRequest, map[string]interface{}{
				"error_message": "error when trying to update permission",
				"error":         err.Error(),
			})
			return
		} else if !success {
			helpers.NewResponse(ctx, http.StatusBadRequest, map[string]interface{}{
				"error_message": "failed to update policy rules, please try again",
			})
			return
		}
	} else if input.NewPolicy.PType == "g" {
		hasPolicy, err := enforcer.HasGroupingPolicy(input.OldPolicy.Subject, input.OldPolicy.Route, input.OldPolicy.Method)
		if err != nil {
			helpers.NewResponse(ctx, http.StatusBadRequest, map[string]interface{}{
				"error_message": "error check permission",
				"error":         err.Error(),
			})
			return
		} else if !hasPolicy {
			helpers.NewResponse(ctx, http.StatusBadRequest, map[string]interface{}{
				"error_message": "error check permission",
				"error":         "group policy not found",
			})
			return
		}

		success, err := enforcer.UpdateGroupingPolicy(oldPolicy, newPolicy)
		if err != nil {
			helpers.NewResponse(ctx, http.StatusBadRequest, map[string]interface{}{
				"error_message": "error when trying to update group permission",
				"error":         err.Error(),
			})
			return
		} else if !success {
			helpers.NewResponse(ctx, http.StatusBadRequest, map[string]interface{}{
				"error_message": "failed to update group policy rules, please try again",
			})
			return
		}
	} else {
		helpers.NewResponse(ctx, http.StatusBadRequest, map[string]interface{}{
			"error_message": "policy type is invalid, must be p or g",
		})
		return
	}

	helpers.NewResponse(ctx, http.StatusOK, "success update policy rule")
	return
}

// DeleteAction godoc
// @Summary      Delete RBAC policy
// @Tags         permissions
// @Accept       json
// @Produce      json
// @Param        body  body  DeletePermissions  true  "Request body"
// @Success      200  {object}  helpers.Response
// @Failure      400  {object}  helpers.Response
// @Router       /permissions/delete [delete]
func (r controller) DeleteAction(ctx *gin.Context) {
	var input DeletePermissions
	if err := ctx.BindJSON(&input); err != nil {
		helpers.NewResponse(ctx, http.StatusBadRequest, map[string]interface{}{
			"error":         err.Error(),
			"error_message": "invalid input edit permission",
		})
		return
	}
	if err := input.Validate(); err != nil {
		helpers.NewResponse(ctx, http.StatusBadRequest, map[string]interface{}{
			"error":         err.Error(),
			"error_message": "invalid input edit permission",
		})
		return
	}

	enforcer := r.enforcer()
	if input.PType == "p" {
		hasPolicy, err := enforcer.HasPolicy(input.Subject, input.Route, input.Method)
		if err != nil {
			helpers.NewResponse(ctx, http.StatusBadRequest, map[string]interface{}{
				"error_message": "error check permission",
				"error":         err.Error(),
			})
			return
		} else if !hasPolicy {
			helpers.NewResponse(ctx, http.StatusBadRequest, map[string]interface{}{
				"error_message": "error check permission",
				"error":         "policy not found",
			})
			return
		}

		success, err := enforcer.RemovePolicy(input.Subject, input.Route, input.Method)
		if err != nil {
			helpers.NewResponse(ctx, http.StatusBadRequest, map[string]interface{}{
				"error_message": "error when trying to remove permission",
				"error":         err.Error(),
			})
			return
		} else if !success {
			helpers.NewResponse(ctx, http.StatusBadRequest, map[string]interface{}{
				"error_message": "failed to remove policy rules, please try again",
			})
			return
		}
	} else if input.PType == "g" {
		hasPolicy, err := enforcer.HasGroupingPolicy(input.Subject, input.Route, input.Method)
		if err != nil {
			helpers.NewResponse(ctx, http.StatusBadRequest, map[string]interface{}{
				"error_message": "error check permission",
				"error":         err.Error(),
			})
			return
		} else if !hasPolicy {
			helpers.NewResponse(ctx, http.StatusBadRequest, map[string]interface{}{
				"error_message": "error check permission",
				"error":         "group policy not found",
			})
			return
		}

		success, err := enforcer.RemoveGroupingPolicy(input.Subject, input.Route, input.Method)
		if err != nil {
			helpers.NewResponse(ctx, http.StatusBadRequest, map[string]interface{}{
				"error_message": "error when trying to delete group permission",
				"error":         err.Error(),
			})
			return
		} else if !success {
			helpers.NewResponse(ctx, http.StatusBadRequest, map[string]interface{}{
				"error_message": "failed to delete group policy rules, please try again",
			})
			return
		}
	} else {
		helpers.NewResponse(ctx, http.StatusBadRequest, map[string]interface{}{
			"error_message": "policy type is invalid, must be p or g",
		})
		return
	}

	helpers.NewResponse(ctx, http.StatusOK, "success delete policy permissions")
	return
}

// CreateAction godoc
// @Summary      Create RBAC policy
// @Tags         permissions
// @Accept       json
// @Produce      json
// @Param        body  body  CreatePermissions  true  "Request body"
// @Success      200  {object}  helpers.Response
// @Failure      400  {object}  helpers.Response
// @Router       /permissions/create [post]
func (r controller) CreateAction(ctx *gin.Context) {
	var input CreatePermissions
	if err := ctx.BindJSON(&input); err != nil {
		helpers.NewResponse(ctx, http.StatusBadRequest, map[string]interface{}{
			"error":         err.Error(),
			"error_message": "invalid input create permission",
		})
		return
	}
	if err := input.Validate(); err != nil {
		helpers.NewResponse(ctx, http.StatusBadRequest, map[string]interface{}{
			"error":         err.Error(),
			"error_message": "invalid input create permission",
		})
		return
	}

	enforcer := r.enforcer()
	if input.PType == "p" {
		hasPolicy, err := enforcer.HasPolicy(input.Subject, input.Route, input.Method)
		if err != nil {
			helpers.NewResponse(ctx, http.StatusBadRequest, map[string]interface{}{
				"error_message": "error check permission",
				"error":         err.Error(),
			})
			return
		} else if hasPolicy {
			helpers.NewResponse(ctx, http.StatusBadRequest, map[string]interface{}{
				"error_message": "error check permission",
				"error":         "policy already created",
			})
			return
		}

		success, err := enforcer.AddPolicy(input.Subject, input.Route, input.Method)
		if err != nil {
			helpers.NewResponse(ctx, http.StatusBadRequest, map[string]interface{}{
				"error_message": "error when trying to add permission",
				"error":         err.Error(),
			})
			return
		} else if !success {
			helpers.NewResponse(ctx, http.StatusBadRequest, map[string]interface{}{
				"error_message": "failed to add policy rules, please try again",
			})
			return
		}
	} else if input.PType == "g" {
		hasPolicy, err := enforcer.HasGroupingPolicy(input.Subject, input.Route, input.Method)
		if err != nil {
			helpers.NewResponse(ctx, http.StatusBadRequest, map[string]interface{}{
				"error_message": "error check permission",
				"error":         err.Error(),
			})
			return
		} else if hasPolicy {
			helpers.NewResponse(ctx, http.StatusBadRequest, map[string]interface{}{
				"error_message": "error check permission",
				"error":         "group policy already created",
			})
			return
		}

		success, err := enforcer.AddGroupingPolicy(input.Subject, input.Route, input.Method)
		if err != nil {
			helpers.NewResponse(ctx, http.StatusBadRequest, map[string]interface{}{
				"error_message": "error when trying to add group permission",
				"error":         err.Error(),
			})
			return
		} else if !success {
			helpers.NewResponse(ctx, http.StatusBadRequest, map[string]interface{}{
				"error_message": "failed to add group policy rules, please try again",
			})
			return
		}
	} else {
		helpers.NewResponse(ctx, http.StatusBadRequest, map[string]interface{}{
			"error_message": "policy type is invalid, must be p or g",
		})
		return
	}

	helpers.NewResponse(ctx, http.StatusCreated, "success create policy permissions")
	return
}
