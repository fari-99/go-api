package invoices

import (
	"log"

	"github.com/gin-gonic/gin"
)

// NewPortalRegistrator: /api/portal/files (hospital uploader).
func NewPortalRegistrator(private *gin.RouterGroup, service *PortalService) {
	log.Println("Setup portal files router")
	c := portalController{service: service}
	private.GET("/files", c.List)
	private.POST("/files", c.Upload)
	private.GET("/files/:id", c.Detail)
	private.GET("/files/:id/versions/:v/pdf", c.PDF)
	private.POST("/files/:id/resend", c.Resend)
	private.POST("/files/:id/replace", c.Replace)
}

// NewOfficeRegistrator: /api/office/invoices (finance, admin; reopen is admin
// only through the Casbin policies).
func NewOfficeRegistrator(private *gin.RouterGroup, service *OfficeService) {
	log.Println("Setup office invoices router")
	c := officeController{service: service}
	private.GET("/invoices", c.List)
	private.POST("/invoices/reprocess", c.Reprocess)
	private.GET("/invoices/:id", c.Detail)
	private.GET("/invoices/:id/candidates", c.Candidates)
	private.GET("/invoices/:id/versions/:v/pdf", c.PDF)
	private.PATCH("/invoices/:id/fields", c.UpdateFields)
	private.POST("/invoices/:id/confirm", c.Confirm)
	private.POST("/invoices/:id/return", c.Return)
	private.POST("/invoices/:id/reopen", c.Reopen)
}
