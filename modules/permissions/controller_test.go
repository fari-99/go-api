package permissions

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	sqladapter "github.com/Blank-Xu/sql-adapter"
	"github.com/alicebob/miniredis/v2"
	"github.com/casbin/casbin/v3"
	"github.com/gin-gonic/gin"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"

	"go-api/helpers"
	"go-api/modules/configs"
	"go-api/modules/models"
)

const testUUID = "test-uuid"

// configs.GetRedis caches its client per process, so all tests share one miniredis.
var sharedRedis *miniredis.Miniredis

func TestMain(m *testing.M) {
	gin.SetMode(gin.TestMode)
	sharedRedis, _ = miniredis.Run()
	_ = os.Setenv("REDIS_SESSION_HOST", sharedRedis.Host())
	_ = os.Setenv("REDIS_SESSION_PORT", sharedRedis.Port())
	_ = os.Setenv("REDIS_SESSION_DB", "0")

	code := m.Run()
	sharedRedis.Close()
	os.Exit(code)
}

// setup returns a router backed by a real Casbin enforcer persisting to SQLite.
func setup(t *testing.T, policies ...[]string) (*gin.Engine, *casbin.SyncedEnforcer) {
	t.Helper()
	sharedRedis.FlushAll()

	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "rbac.db")), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	sqlDB.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = sqlDB.Close() })

	adapter, err := sqladapter.NewAdapter(sqlDB, "sqlite3", "api_rule_access")
	if err != nil {
		t.Fatal(err)
	}
	enforcer, err := configs.NewPermissionEnforcer("../configs/rbac_model.conf", adapter)
	if err != nil {
		t.Fatal(err)
	}
	for _, policy := range policies {
		if _, err = enforcer.AddPolicy(policy); err != nil {
			t.Fatal(err)
		}
	}

	control := controller{enforcer: func() *casbin.SyncedEnforcer { return enforcer }}
	router := gin.New()
	router.Use(func(ctx *gin.Context) { ctx.Set("uuid", testUUID) })
	router.POST("/create", control.CreateAction)
	router.DELETE("/delete", control.DeleteAction)
	router.PUT("/update", control.EditAction)
	router.POST("/check", control.CheckAction)
	return router, enforcer
}

// login stores the access session that helpers.GetCurrentUser reads.
func login(t *testing.T, roleIDs []models.IDType) {
	t.Helper()
	session, err := json.Marshal(helpers.SessionRedisData{UserDetails: helpers.SessionUserData{Username: "u", RoleIDs: roleIDs}})
	if err != nil {
		t.Fatal(err)
	}
	if err = sharedRedis.Set(testUUID+":access_token", string(session)); err != nil {
		t.Fatal(err)
	}
}

func send(router *gin.Engine, method, path, body string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(method, path, strings.NewReader(body)))
	return rec
}

func assertPolicy(t *testing.T, enforcer *casbin.SyncedEnforcer, want bool, policy ...string) {
	t.Helper()
	// reload so this checks what was persisted, not only the in-memory copy
	if err := enforcer.LoadPolicy(); err != nil {
		t.Fatal(err)
	}
	if got, err := enforcer.HasPolicy(policy); err != nil || got != want {
		t.Errorf("HasPolicy(%q) = %v, %v, want %v", policy, got, err, want)
	}
}

func TestCreateActionValidatesInput(t *testing.T) {
	cases := map[string]struct {
		body string
		want int
	}{
		"valid":             {`{"p_type":"p","subject":"role:1","route":"/users/:id","method":"GET"}`, http.StatusCreated},
		"empty method":      {`{"p_type":"p","subject":"role:1","route":"/users/:id","method":""}`, http.StatusBadRequest},
		"empty route":       {`{"p_type":"p","subject":"role:1","route":"","method":"GET"}`, http.StatusBadRequest},
		"empty subject":     {`{"p_type":"p","subject":"","route":"/users/:id","method":"GET"}`, http.StatusBadRequest},
		"role name subject": {`{"p_type":"p","subject":"admin-Customer","route":"/users/:id","method":"GET"}`, http.StatusBadRequest},
		"unknown type":      {`{"p_type":"x","subject":"role:1","route":"/users/:id","method":"GET"}`, http.StatusBadRequest},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			router, enforcer := setup(t)
			rec := send(router, http.MethodPost, "/create", tc.body)
			if rec.Code != tc.want {
				t.Fatalf("status = %d, want %d: %s", rec.Code, tc.want, rec.Body)
			}

			policies, _ := enforcer.GetFilteredPolicy(0)
			if created := len(policies) == 1; created != (tc.want == http.StatusCreated) {
				t.Errorf("policies = %v with status %d", policies, rec.Code)
			}
		})
	}
}

func TestDeleteActionRemovesLegacyEmptyMethodPolicy(t *testing.T) {
	router, enforcer := setup(t, []string{"admin-Customer", "/users", ""})

	rec := send(router, http.MethodDelete, "/delete", `{"p_type":"p","subject":"admin-Customer","route":"/users","method":""}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body)
	}
	if policies, _ := enforcer.GetFilteredPolicy(0); len(policies) != 0 {
		t.Errorf("policies = %v, want none", policies)
	}
}

func TestEditActionChangesRouteAndMethod(t *testing.T) {
	router, enforcer := setup(t, []string{"role:1", "/users", "GET"})

	rec := send(router, http.MethodPut, "/update", `{
		"old_policy":{"p_type":"p","subject":"role:1","route":"/users","method":"GET"},
		"new_policy":{"p_type":"p","subject":"role:1","route":"/roles","method":"POST"}}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body)
	}
	assertPolicy(t, enforcer, false, "role:1", "/users", "GET")
	assertPolicy(t, enforcer, true, "role:1", "/roles", "POST")
}

func TestEditActionRejects(t *testing.T) {
	cases := map[string]string{
		"unknown old policy": `{"old_policy":{"p_type":"p","subject":"role:2","route":"/nope","method":"GET"},"new_policy":{"p_type":"p","subject":"role:2","route":"/three","method":"GET"}}`,
		"existing target":    `{"old_policy":{"p_type":"p","subject":"role:2","route":"/one","method":"GET"},"new_policy":{"p_type":"p","subject":"role:2","route":"/two","method":"GET"}}`,
		"empty new method":   `{"old_policy":{"p_type":"p","subject":"role:2","route":"/one","method":"GET"},"new_policy":{"p_type":"p","subject":"role:2","route":"/one","method":""}}`,
		"different types":    `{"old_policy":{"p_type":"g","subject":"role:2","route":"/one","method":"GET"},"new_policy":{"p_type":"p","subject":"role:2","route":"/three","method":"GET"}}`,
	}

	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			router, enforcer := setup(t, []string{"role:2", "/one", "GET"}, []string{"role:2", "/two", "GET"})
			if rec := send(router, http.MethodPut, "/update", body); rec.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400: %s", rec.Code, rec.Body)
			}
			assertPolicy(t, enforcer, true, "role:2", "/one", "GET")
			assertPolicy(t, enforcer, true, "role:2", "/two", "GET")
		})
	}
}

func TestCheckActionStatus(t *testing.T) {
	policy := []string{"role:1", "/users/{id}", "GET"}
	const body = `{"path":"/users/7","method":"GET"}`

	cases := map[string]struct {
		roles    []models.IDType
		session  bool
		body     string
		policies [][]string
		want     int
	}{
		"allowed":                  {[]models.IDType{2, 1}, true, body, [][]string{policy}, http.StatusOK},
		"wrong role":               {[]models.IDType{2}, true, body, [][]string{policy}, http.StatusForbidden},
		"wrong method":             {[]models.IDType{1}, true, `{"path":"/users/7","method":"PUT"}`, [][]string{policy}, http.StatusForbidden},
		"no roles, no policies":    {[]models.IDType{}, true, body, nil, http.StatusForbidden},
		"missing path":             {[]models.IDType{1}, true, `{"method":"GET"}`, [][]string{policy}, http.StatusBadRequest},
		"session no longer exists": {nil, false, body, [][]string{policy}, http.StatusUnauthorized},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			router, _ := setup(t, tc.policies...)
			if tc.session {
				login(t, tc.roles)
			}

			rec := send(router, http.MethodPost, "/check", tc.body)
			if rec.Code != tc.want {
				t.Fatalf("status = %d, want %d: %s", rec.Code, tc.want, rec.Body)
			}
			var response helpers.Response
			if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil {
				t.Fatal(err)
			}
			if response.Success != (tc.want == http.StatusOK) {
				t.Errorf("success = %v with status %d", response.Success, rec.Code)
			}
		})
	}
}

// TestEnforcerConcurrentUse is only meaningful with -race.
func TestEnforcerConcurrentUse(t *testing.T) {
	router, enforcer := setup(t, []string{"role:1", "/users", "GET"})

	var wg sync.WaitGroup
	for i := range 8 {
		wg.Add(2)
		go func() {
			defer wg.Done()
			for range 50 {
				if allowed, err := enforcer.Enforce("role:1", "/users", "GET"); err != nil || !allowed {
					t.Errorf("Enforce = %v, %v", allowed, err)
				}
			}
		}()
		go func() {
			defer wg.Done()
			body := fmt.Sprintf(`{"p_type":"p","subject":"role:%d","route":"/users","method":"GET"}`, i+2)
			if rec := send(router, http.MethodPost, "/create", body); rec.Code != http.StatusCreated {
				t.Errorf("create status = %d: %s", rec.Code, rec.Body)
			}
		}()
	}
	wg.Wait()
}
