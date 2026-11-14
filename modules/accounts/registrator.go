package accounts

import (
	"log"

	"github.com/gin-gonic/gin"

	"go-api/modules/middleware"
	"go-api/modules/models"
)

// NewPortalRegistrator registers the hospital portal's auth routes. `public` is
// the /api/portal group (CSRF applied); `private` adds the portal session,
// the password-change guard and RBAC.
func NewPortalRegistrator(public *gin.RouterGroup, private *gin.RouterGroup, service Service) {
	log.Println("Setup portal auth router")
	register(public, private, controller{service: service, userType: models.UserTypePortal})
}

// NewOfficeRegistrator registers the back office's auth routes and the admin
// account management routes (users and hospital users).
func NewOfficeRegistrator(public *gin.RouterGroup, private *gin.RouterGroup, service Service) {
	log.Println("Setup office auth and accounts router")
	register(public, private, controller{service: service, userType: models.UserTypeOffice})

	office := adminController{service: service, userType: models.UserTypeOffice}
	private.GET("/users", office.List)
	private.POST("/users", office.Create)
	private.GET("/users/:id", office.Get)
	private.PATCH("/users/:id", office.Update)
	private.POST("/users/:id/password", office.SetPassword)

	portal := adminController{service: service, userType: models.UserTypePortal}
	private.GET("/portal-users", portal.List)
	private.POST("/portal-users", portal.Create)
	private.GET("/portal-users/:id", portal.Get)
	private.PATCH("/portal-users/:id", portal.Update)
	private.POST("/portal-users/:id/password", portal.SetPassword)
}

func register(public *gin.RouterGroup, private *gin.RouterGroup, c controller) {
	public.GET("/csrf", middleware.CsrfTokenHandler)
	public.POST("/auth/login", c.Login)
	public.POST("/auth/refresh", c.Refresh)

	private.GET("/me", c.Me)
	private.POST("/auth/logout", c.Logout)
	private.POST("/auth/password", c.ChangePassword)
}
