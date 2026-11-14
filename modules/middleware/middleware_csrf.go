package middleware

import (
	"log"
	"net/http"
	"os"
	"strings"

	gohelper "github.com/fari-99/go-helper"
	"github.com/gin-gonic/gin"
	"github.com/gorilla/csrf"
	adapter "github.com/gwatts/gin-adapter"
	"github.com/spf13/cast"
)

func CsrfMiddleware() gin.HandlerFunc {
	return adapter.Wrap(CsrfServe())
}

// CsrfServe protects state-changing requests with gorilla/csrf.
//
// CSRF_AUTH_KEY (32+ characters) keeps tokens valid across restarts and api
// instances; without it a random key is used (one process, development).
// CSRF_TRUSTED_ORIGINS lists extra allowed Origin hosts. COOKIE_SECURE=false
// allows plain-HTTP cookies (local development only). Requests the proxy
// marks with X-Forwarded-Proto: http are checked as plaintext requests.
func CsrfServe() func(handler http.Handler) http.Handler {
	isSecure := !strings.EqualFold(os.Getenv("COOKIE_SECURE"), "false")
	if os.Getenv("APP_STATE") == "test" {
		isSecure = false
	}

	timeExpired := cast.ToInt(os.Getenv("CSRF_EXPIRED"))
	if timeExpired <= 0 {
		timeExpired = 12 * 3600
	}

	secretKey := os.Getenv("CSRF_AUTH_KEY")
	if len(secretKey) < 32 {
		log.Println("WARNING: CSRF_AUTH_KEY not set (or shorter than 32 characters); using a random per-process key")
		secretKey = gohelper.GenerateRandString(32, "") // random string = one time use token
	}

	var trusted []string
	for _, origin := range strings.Split(os.Getenv("CSRF_TRUSTED_ORIGINS"), ",") {
		if origin = strings.TrimSpace(origin); origin != "" {
			trusted = append(trusted, origin)
		}
	}

	csrfMd := csrf.Protect([]byte(secretKey[:32]),
		csrf.MaxAge(timeExpired),
		csrf.Secure(isSecure),
		csrf.HttpOnly(true),
		csrf.Path("/"),
		csrf.SameSite(csrf.SameSiteLaxMode),
		csrf.CookieName("csrf_cookie"),
		csrf.RequestHeader("X-CSRF-Token"),
		csrf.TrustedOrigins(trusted),
		csrf.ErrorHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			log.Printf("CSRF check failed for %s %s: %v", r.Method, r.URL.Path, csrf.FailureReason(r))
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"status":403,"success":false,"error":{"code":"csrf","message":"Forbidden - CSRF token invalid"}}`))
		})),
	)

	return func(next http.Handler) http.Handler {
		protected := csrfMd(next)
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "http") || (!isSecure && r.TLS == nil && r.Header.Get("X-Forwarded-Proto") == "") {
				r = csrf.PlaintextHTTPRequest(r)
			}
			protected.ServeHTTP(w, r)
		})
	}
}

// CsrfTokenHandler returns the token the SPA sends back in X-CSRF-Token.
func CsrfTokenHandler(ctx *gin.Context) {
	ctx.Header("Cache-Control", "no-store")
	ctx.JSON(http.StatusOK, gin.H{"status": http.StatusOK, "success": true, "data": gin.H{"csrf_token": csrf.Token(ctx.Request)}})
}
