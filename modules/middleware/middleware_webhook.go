package middleware

import (
	"crypto/sha256"
	"crypto/subtle"
	"net/http"

	"github.com/gin-gonic/gin"

	"go-api/helpers"
)

// WebhookSecretMiddleware only lets a request through when the header holds the shared secret.
// An empty secret rejects everything, so a missing env never leaves the webhook open.
func WebhookSecretMiddleware(header, secret string) gin.HandlerFunc {
	expected := sha256.Sum256([]byte(secret))

	return func(ctx *gin.Context) {
		// compare hashes so the timing does not reveal the length of the secret either
		given := sha256.Sum256([]byte(ctx.GetHeader(header)))
		if secret == "" || subtle.ConstantTimeCompare(given[:], expected[:]) != 1 {
			helpers.NewResponse(ctx, http.StatusUnauthorized, gin.H{"message": "invalid webhook secret"})
			ctx.Abort()
			return
		}

		ctx.Next()
	}
}
