package hasura

import (
	"log"

	"github.com/gin-gonic/gin"
)

// SecretHeader carries HASURA_WEBHOOK_SECRET on every call Hasura makes to these routes.
const SecretHeader = "X-Hasura-Webhook-Secret"

func NewRegistrator(app *gin.RouterGroup, service Service, webhookAuth gin.HandlerFunc) {
	log.Println("Setup Hasura router")
	control := controller{service: service}

	events := app.Group("/hasura/events", webhookAuth)
	{
		events.PUT("/articles", control.UpdateArticle)
	}

	cron := app.Group("/hasura/crons", webhookAuth)
	{
		cron.POST("/articles", control.UpdateArticle)
	}

	schedule := app.Group("/hasura/schedule", webhookAuth)
	{
		schedule.POST("/articles", control.UpdateArticle)
	}
}
