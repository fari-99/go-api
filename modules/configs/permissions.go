package configs

import (
	"errors"
	"regexp"
	"strings"
	"sync"

	sqladapter "github.com/Blank-Xu/sql-adapter"
	"github.com/casbin/casbin/v3"
	"github.com/casbin/casbin/v3/persist"
)

type permissionUtil struct {
	enforcer *casbin.SyncedEnforcer
}

var permissionInstance *permissionUtil
var permissionMutex sync.Mutex

// GetPermissionInstance lazily builds the enforcer. A failed init is not cached,
// so the next call retries instead of dereferencing a nil instance.
func GetPermissionInstance() *casbin.SyncedEnforcer {
	permissionMutex.Lock()
	defer permissionMutex.Unlock()

	if permissionInstance != nil {
		return permissionInstance.enforcer
	}

	db := DatabaseBase(MySQLType).GetMysqlConnection(true)
	if db == nil {
		panic(errors.New("permission enforcer: mysql connection unavailable"))
	}

	sqlDB, err := db.DB()
	if err != nil {
		panic(err)
	}

	adapterSQL, err := sqladapter.NewAdapter(sqlDB, "mysql", "api_rule_access")
	if err != nil {
		panic(err)
	}

	enforcer, err := NewPermissionEnforcer("./modules/configs/rbac_model.conf", adapterSQL)
	if err != nil {
		panic(err)
	}

	permissionInstance = &permissionUtil{
		enforcer: enforcer,
	}

	return permissionInstance.enforcer
}

// NewPermissionEnforcer builds the RBAC enforcer and loads its policies from the
// adapter; a failed load is returned as an error. It is a SyncedEnforcer because
// requests enforce concurrently while the permissions API edits policies.
func NewPermissionEnforcer(modelPath string, adapter persist.Adapter) (*casbin.SyncedEnforcer, error) {
	enforcer, err := casbin.NewSyncedEnforcer(modelPath, adapter)
	if err != nil {
		return nil, err
	}

	enforcer.AddFunction("RouteMatch", RouteMatchFunction)
	return enforcer, nil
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
