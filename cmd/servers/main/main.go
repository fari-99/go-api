package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"go-api/helpers/activitylog"
	"go-api/modules/accounts"
	"go-api/modules/auths"
	"go-api/modules/configs"
	"go-api/modules/dashboard"
	"go-api/modules/hasura"
	"go-api/modules/hospitals"
	"go-api/modules/invoices"
	"go-api/modules/locations"
	"go-api/modules/middleware"
	"go-api/modules/models"
	"go-api/modules/notifications"
	"go-api/modules/permissions"
	"go-api/modules/roles"
	"go-api/modules/security_cameras"
	"go-api/modules/state_machine"
	"go-api/modules/storages"
	"go-api/modules/tests/xendit"
	"go-api/modules/twoFA"
	"go-api/modules/users"
	"go-api/modules/whatsapp"
	"go-api/modules/wordings"
	"go-api/modules/ws_auth"

	"github.com/gin-gonic/gin"
	"github.com/spf13/cast"

	wsauth "github.com/fari-99/go-helper/ws_auth"

	_ "github.com/joho/godotenv/autoload"
)

// @title                      Go API
// @version                    1.0
// @description                Go API service
// @BasePath                   /
// @securityDefinitions.apikey BearerAuth
// @in                         header
// @name                       Authorization
// @description                Type "Bearer" followed by the access token
func main() {
	// get parameter from cli
	var host, port string
	flag.StringVar(&host, "host", os.Getenv("APP_HOST"), "host of the service")
	flag.StringVar(&port, "port", os.Getenv("GO_API_PORT"), "port of the service")
	flag.Parse()

	// info version service
	fmt.Printf("Service: %s\nVersion: %s\nParams:\n-host: host of the service\n-port: port of the service\nFramework:\n", os.Getenv("APP_NAME"), os.Getenv("APP_VER"))

	if err := configs.CheckStartupSafety(); err != nil {
		log.Fatalf("refusing to start: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())

	// Activity logs: stdout by default, or RabbitMQ / Kafka behind an async queue
	// (ACTIVITY_LOG_DRIVER). Flush the queue on shutdown so deploys don't lose logs.
	configs.InitActivityLog()
	go func() {
		sigChan := make(chan os.Signal, 1)
		signal.Notify(sigChan, syscall.SIGINT, syscall.SIGTERM)
		<-sigChan
		cancel()

		shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer shutdownCancel()
		_ = activitylog.Shutdown(shutdownCtx)
		os.Exit(0)
	}()

	// Setup routes and run application
	app := configs.GetGinApplication()
	app.MaxMultipartMemory = 32 << 20
	di := configs.DIInit()

	app.GET("/healthz", func(c *gin.Context) { c.JSON(http.StatusOK, gin.H{"status": "ok"}) })

	if configs.ModuleEnabled("cors") {
		app.Use(middleware.CORSMiddleware())
	}

	registerLegacyModules(app, di)

	if configs.ModuleEnabled("pdf_invoices") {
		registerInvoiceService(ctx, app, di)
	}

	applicationRun := fmt.Sprintf("%s:%s", host, port)
	log.Printf("Run application on %s", applicationRun)
	_ = app.Run(applicationRun)
}

// registerInvoiceService wires the hospital invoice service (PRD §11): two
// route trees, each accepting only its own session type.
func registerInvoiceService(ctx context.Context, app *gin.Engine, di *configs.DI) {
	accountService := accounts.NewService(accounts.NewRepository(di))
	if err := accountService.BootstrapAdmin(ctx); err != nil {
		log.Printf("WARNING: first-admin bootstrap: %v", err)
	}

	maxBody := cast.ToInt64(os.Getenv("MAX_REQUEST_BYTES"))
	if maxBody <= 0 {
		maxBody = 64 << 20
	}
	limitBody := func(c *gin.Context) {
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, maxBody)
		c.Next()
	}
	noStore := func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		c.Next()
	}

	api := app.Group("/api", limitBody, noStore, middleware.CsrfMiddleware())
	rbac := middleware.AccountRBAC()

	portal := api.Group("/portal")
	portalPrivate := portal.Group("", middleware.AccountAuth(models.UserTypePortal), middleware.PasswordChangeGuard(), rbac)
	accounts.NewPortalRegistrator(portal, portalPrivate, accountService)
	invoices.NewPortalRegistrator(portalPrivate, invoices.NewPortalService(di))

	office := api.Group("/office")
	officePrivate := office.Group("", middleware.AccountAuth(models.UserTypeOffice), middleware.PasswordChangeGuard(), rbac)
	accounts.NewOfficeRegistrator(office, officePrivate, accountService)
	invoices.NewOfficeRegistrator(officePrivate, invoices.NewOfficeService(di))
	hospitals.NewRegistrator(officePrivate, di)
	wordings.NewRegistrator(officePrivate, di)
	dashboard.NewRegistrator(officePrivate, di)

	if !configs.ModuleEnabled("no_sweeper") {
		go invoices.NewSweeper(di).Run(ctx)
	}
}

// registerLegacyModules registers go-api's original modules only when listed in
// ENABLED_MODULES (PRD Appendix B.3): turned off by configuration, not deleted.
func registerLegacyModules(app *gin.Engine, di *configs.DI) {
	authentication := middleware.AuthMiddleware(middleware.BaseMiddleware{})
	refreshAuth := middleware.RefreshAuthMiddleware(middleware.BaseMiddleware{})
	// otpMiddleware := middleware.TOTPMiddlewareLogin()

	// RBAC needs the session set by auth, so it is chained after it per module (not app.Use)
	var rbacMiddleware gin.HandlerFunc
	authorized := func(ctx *gin.Context) {
		authentication(ctx)
		if ctx.IsAborted() {
			return
		}
		if rbacMiddleware == nil {
			rbacMiddleware = middleware.PermissionMiddleware()
		}
		rbacMiddleware(ctx)
	}

	// versions := middleware.VersionMiddleware(map[string]bool{
	//	"v0": false,
	//	"v1": true,
	// })

	if configs.ModuleEnabled("auths") {
		auths.NewRegistrator(app.Group(""),
			auths.NewService(auths.NewRepository(di)), authentication, refreshAuth)
	}

	if configs.ModuleEnabled("state_machine") {
		state_machine.NewRegistrator(app.Group(""),
			state_machine.NewService(state_machine.NewRepository(di)),
			authorized)
	}

	// WebSocket upload is opt-in (WS_UPLOAD_ENABLED); when off, no WS secrets or Redis are needed
	var wsAuth wsauth.Service
	if configs.ModuleEnabled("ws_auth") && ws_auth.Enabled() {
		wsAuth = wsauth.NewService(configs.GetRedis(configs.REDIS_WS_AUTH_PREFIX), wsauth.ConfigFromEnv())
		ws_auth.NewRegistrator(app.Group(""), wsAuth, authorized)
	}

	if configs.ModuleEnabled("storages") {
		storages.NewRegistrator(app.Group(""),
			storages.NewService(storages.NewRepository(di)),
			authorized, wsAuth)
	}

	if configs.ModuleEnabled("notifications") {
		notifications.NewRegistrator(app.Group(""),
			notifications.NewService(notifications.NewRepository(di)),
			authorized)
	}

	if configs.ModuleEnabled("twoFA") {
		twoFA.NewRegistrator(app.Group(""),
			twoFA.NewService(twoFA.NewRepository(di)),
			authorized)
	}

	if configs.ModuleEnabled("users") {
		users.NewRegistrator(app.Group(""),
			users.NewService(users.NewRepository(di)),
			authorized)
	}

	if configs.ModuleEnabled("locations") {
		locations.NewRegistrator(app.Group(""),
			locations.NewService(locations.NewRepository(di)),
			authorized)
	}

	if configs.ModuleEnabled("permissions") {
		permissions.NewRegistrator(app.Group(""),
			permissions.NewService(permissions.NewRepository(di)),
			authorized)
	}

	if configs.ModuleEnabled("roles") {
		roles.NewRegistrator(app.Group(""),
			roles.NewService(roles.NewRepository(di)),
			authorized)
	}

	if configs.ModuleEnabled("hasura") {
		hasura.NewRegistrator(app.Group(""),
			hasura.NewService(hasura.NewRepository(di)))
	}

	if configs.ModuleEnabled("security_cameras") {
		security_cameras.NewRegistrator(app.Group(""),
			security_cameras.NewService(security_cameras.NewRepository(di)),
			authorized)
	}

	if configs.ModuleEnabled("whatsapp") {
		whatsapp.NewRegistrator(app.Group(""), di, authorized)
	}

	if configs.ModuleEnabled("xendit") {
		xendit.NewXenditRoutes(app)
	}
}
