package configs

import (
	"fmt"
	"os"
	"strings"
	"sync"
)

// Modules not needed by a deployment stay in the code but are not registered
// and do not open their outside connections. ENABLED_MODULES lists the ones to
// turn on, comma separated (PRD Appendix B.3). Turning one back on is a
// configuration change.

var (
	enabledModules     map[string]bool
	enabledModulesOnce sync.Once
)

// ModuleEnabled reports whether a module is listed in ENABLED_MODULES.
func ModuleEnabled(name string) bool {
	enabledModulesOnce.Do(func() {
		enabledModules = map[string]bool{}
		for _, m := range strings.Split(os.Getenv("ENABLED_MODULES"), ",") {
			if m = strings.TrimSpace(m); m != "" {
				enabledModules[m] = true
			}
		}
	})

	return enabledModules[name]
}

// IsProduction reports APP_ENV=production.
func IsProduction() bool {
	return strings.EqualFold(strings.TrimSpace(os.Getenv("APP_ENV")), "production")
}

// CheckStartupSafety refuses configurations that must never reach production
// (PRD §11.2): RBAC switched off, insecure cookies, missing secrets.
func CheckStartupSafety() error {
	if !IsProduction() {
		return nil
	}

	if strings.EqualFold(strings.TrimSpace(os.Getenv("RBAC_ENABLED")), "false") {
		return fmt.Errorf("RBAC_ENABLED=false is not allowed with APP_ENV=production")
	}

	if strings.EqualFold(strings.TrimSpace(os.Getenv("COOKIE_SECURE")), "false") {
		return fmt.Errorf("COOKIE_SECURE=false is not allowed with APP_ENV=production")
	}

	for _, key := range []string{"JWT_SECRET_TOKEN", "JWT_REFRESH_TOKEN", "USER_DETAILS_PASSPHRASE", "CSRF_AUTH_KEY"} {
		if len(os.Getenv(key)) < 32 {
			return fmt.Errorf("%s must be at least 32 characters with APP_ENV=production", key)
		}
	}

	return nil
}
