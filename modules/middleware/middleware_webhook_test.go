package middleware

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestWebhookSecretMiddleware(t *testing.T) {
	gin.SetMode(gin.TestMode)

	cases := map[string]struct {
		secret, header string
		want           int
	}{
		"correct secret":      {"s3cret", "s3cret", http.StatusOK},
		"wrong secret":        {"s3cret", "nope", http.StatusUnauthorized},
		"missing header":      {"s3cret", "", http.StatusUnauthorized},
		"unset secret":        {"", "", http.StatusUnauthorized},
		"unset secret, guess": {"", "anything", http.StatusUnauthorized},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			called := false
			router := gin.New()
			router.POST("/", WebhookSecretMiddleware("X-Test-Secret", tc.secret), func(ctx *gin.Context) {
				called = true
				ctx.Status(http.StatusOK)
			})

			req := httptest.NewRequest(http.MethodPost, "/", nil)
			if tc.header != "" {
				req.Header.Set("X-Test-Secret", tc.header)
			}
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)

			if rec.Code != tc.want {
				t.Errorf("status = %d, want %d", rec.Code, tc.want)
			}
			if called != (tc.want == http.StatusOK) {
				t.Errorf("handler called = %v with status %d", called, rec.Code)
			}
		})
	}
}
