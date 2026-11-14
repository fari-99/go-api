package configs

import (
	"errors"
	"fmt"
	"os"
	"regexp"
	"strings"
	"sync"

	sqladapter "github.com/Blank-Xu/sql-adapter"
	"github.com/casbin/casbin/v3"
)

type permissionUtil struct {
	enforcer *casbin.Enforcer
}

var permissionInstance *permissionUtil
var permissionMutex sync.Mutex

// GetPermissionInstance lazily builds the enforcer. A failed init is not cached,
// so the next call retries instead of dereferencing a nil instance.
func GetPermissionInstance() *casbin.Enforcer {
	permissionMutex.Lock()
	defer permissionMutex.Unlock()

	if permissionInstance != nil {
		return permissionInstance.enforcer
	}

	// Postgres only (PRD §12); policies are seeded by SQL migration 0004.
	db := DatabaseBase(PostgresType).GetPostgresConnection(true)
	if db == nil {
		panic(errors.New("permission enforcer: postgres connection unavailable"))
	}

	sqlDB, err := db.DB()
	if err != nil {
		panic(err)
	}

	adapterSQL, err := sqladapter.NewAdapter(sqlDB, "postgres", "api_rule_access")
	if err != nil {
		panic(err)
	}

	modelPath := os.Getenv("RBAC_MODEL_PATH")
	if modelPath == "" {
		modelPath = "./modules/configs/rbac_model.conf"
	}

	enforcer, err := casbin.NewEnforcer(modelPath, adapterSQL)
	if err != nil {
		panic(err)
	}

	// Load the policy from DB.
	if err = enforcer.LoadPolicy(); err != nil {
		fmt.Println("LoadPolicy failed, err: ", err)
	}

	enforcer.AddFunction("RouteMatch", RouteMatchFunction)

	permissionInstance = &permissionUtil{
		enforcer: enforcer,
	}

	return permissionInstance.enforcer
}

func routeMatch(key1 string, key2 string) bool {
	key2 = normalizeTemplateUrl(key2)
	key2 = strings.Replace(key2, "/*", "/.*", -1)

	var tokens []string

	re := regexp.MustCompile(`\{([^/]+)\}`)
	key2 = re.ReplaceAllStringFunc(key2, func(s string) string {
		tokens = append(tokens, s[1:len(s)-1])
		return "([^/]+)"
	})

	re = regexp.MustCompile("^" + key2 + "$")
	matches := re.FindStringSubmatch(key1)
	if matches == nil {
		return false
	}
	matches = matches[1:]

	if len(tokens) != len(matches) {
		panic(errors.New("RouteMatch: number of tokens is not equal to number of values"))
	}

	values := map[string]string{}

	for key, token := range tokens {
		if _, ok := values[token]; !ok {
			values[token] = matches[key]
		}
		if values[token] != matches[key] {
			return false
		}
	}
	return true
}

func normalizeTemplateUrl(key2 string) string {
	key2 = strings.TrimRight(key2, "*")
	template, start, end := "", -1, -1
	for i := 0; i < len(key2); i++ {
		if key2[i] == '<' && start < 0 {
			start = i
		} else if key2[i] == '>' && start >= 0 {
			name := key2[start+1 : i]
			for j := start + 1; j < i; j++ {
				if key2[j] == ':' {
					name = key2[start+1 : j]
					break
				}
			}
			template += key2[end+1:start] + "{" + name + "}"
			end = i
			start = -1
		}
	}
	if end < 0 {
		template = key2
	} else if end < len(key2)-1 {
		template += key2[end+1:]
	}

	return template
}

func RouteMatchFunction(args ...interface{}) (interface{}, error) {
	name1 := args[0].(string)
	name2 := args[1].(string)

	return routeMatch(name1, name2), nil
}
