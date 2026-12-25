package middleware

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
)

// Sessions from before role IDs were stored must get 401, which makes clients
// refresh or log in again, rather than a 403 that lasts until the session expires.
func TestRBACHandlerRejectsSessionWithoutRoleIDs(t *testing.T) {
	gin.SetMode(gin.TestMode)
	redis := miniredis.RunT(t)
	t.Setenv("REDIS_SESSION_HOST", redis.Host())
	t.Setenv("REDIS_SESSION_PORT", redis.Port())
	t.Setenv("REDIS_SESSION_DB", "0")
	if err := redis.Set("old:access_token", `{"user_details":{"username":"u","roles":"admin-Customer"}}`); err != nil {
		t.Fatal(err)
	}

	called := false
	router := gin.New()
	router.GET("/", func(ctx *gin.Context) { ctx.Set("uuid", "old") }, RBACHandler, func(*gin.Context) { called = true })
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))

	if rec.Code != http.StatusUnauthorized || called {
		t.Errorf("status = %d, handler called = %v, want 401 and not called", rec.Code, called)
	}
}
