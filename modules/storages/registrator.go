package storages

import (
	"log"

	"github.com/gin-gonic/gin"

	wsauth "github.com/fari-99/go-helper/ws_auth"
	"go-api/modules/ws_auth"
)

func NewRegistrator(app *gin.RouterGroup, service Service, authHandler gin.HandlerFunc, wsAuth wsauth.Service) {
	log.Println("Setup Storage router")
	control := controller{service: service, limits: multipartLimitsFromEnv()}

	// No login, public records only. The id in the path is the signed public_id (KEY_RANDOM_IMAGE).
	app.GET("/storages/:storageID/:methodType/:imageSize", control.GetImages)
	app.GET("/public/storages/:publicID/content", control.PublicContentAction)

	privateStorage := app.Group("/storages")
	{
		privateStorage.GET("", authHandler, control.ListAction)
		privateStorage.GET("/:storageID", authHandler, control.DetailAction)
		privateStorage.GET("/:storageID/content", authHandler, control.ContentAction)
		privateStorage.POST("/upload", authHandler, control.UploadAction)
		privateStorage.POST("/:storageID/share", authHandler, control.ShareAction)
		privateStorage.DELETE("/:storageID/share", authHandler, control.UnshareAction)
	}

	// share links need a login too: they are for people inside the system
	app.GET("/shared/storages/:shareToken/content", authHandler, control.SharedContentAction)

	// WebSocket upload, authenticated with the short-lived encrypted WS token (see modules/ws_auth).
	// wsAuth is nil when WS_UPLOAD_ENABLED is off.
	if wsAuth != nil {
		wsControl := newWSController(control.service, wsAuth)
		app.GET("/ws/storages/upload", ws_auth.Middleware(wsAuth), wsControl.UploadAction)
	}
}
