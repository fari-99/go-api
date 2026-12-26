package tasks

import (
	"path/filepath"
	"slices"
	"testing"

	sqladapter "github.com/Blank-Xu/sql-adapter"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"

	"go-api/modules/configs"
	"go-api/modules/models"
)

func TestMigratePolicySubjects(t *testing.T) {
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

	if err = db.AutoMigrate(&models.Roles{}); err != nil {
		t.Fatal(err)
	}
	// roles 1 and 3 share a label; 4 has the same name but another type
	for _, role := range []models.Roles{
		{Base: models.Base{ID: 1}, RoleName: "admin", RoleType: 1},
		{Base: models.Base{ID: 2}, RoleName: "staff", RoleType: 2},
		{Base: models.Base{ID: 3}, RoleName: "admin", RoleType: 1},
		{Base: models.Base{ID: 4}, RoleName: "admin", RoleType: 2},
	} {
		if err = db.Create(&role).Error; err != nil {
			t.Fatal(err)
		}
	}

	// the real adapter creates the table, so this covers its schema too
	adapter, err := sqladapter.NewAdapter(sqlDB, "sqlite3", policyRule{}.TableName())
	if err != nil {
		t.Fatal(err)
	}
	enforcer, err := configs.NewPermissionEnforcer("../modules/configs/rbac_model.conf", adapter)
	if err != nil {
		t.Fatal(err)
	}
	for _, policy := range [][]string{
		{"admin-Customer", "/.+", ".*"},
		{"staff-Seller", "/users", "GET"},
		{"staff-Seller", "/roles", "GET"},
		{"role:2", "/users", "GET"}, // already migrated
		{"gone-Seller", "/users", "GET"},
	} {
		if _, err = enforcer.AddPolicy(policy); err != nil {
			t.Fatal(err)
		}
	}

	policies := func() []string {
		t.Helper()
		if err := enforcer.LoadPolicy(); err != nil {
			t.Fatal(err)
		}
		rows, err := enforcer.GetPolicy()
		if err != nil {
			t.Fatal(err)
		}
		result := make([]string, 0, len(rows))
		for _, row := range rows {
			result = append(result, row[0]+" "+row[1]+" "+row[2])
		}
		slices.Sort(result)
		return result
	}

	before := policies()
	if err = migratePolicySubjects(db, true); err != nil {
		t.Fatal(err)
	}
	if got := policies(); !slices.Equal(got, before) {
		t.Fatalf("dry run changed policies: %v", got)
	}

	want := []string{
		"gone-Seller /users GET",
		"role:1 /.+ .*",
		"role:2 /roles GET",
		"role:2 /users GET",
		"role:3 /.+ .*",
	}
	for _, run := range []string{"first", "second"} {
		if err = migratePolicySubjects(db, false); err != nil {
			t.Fatal(err)
		}
		if got := policies(); !slices.Equal(got, want) {
			t.Fatalf("%s run: policies = %v, want %v", run, got, want)
		}
	}

	for subject, allowed := range map[string]bool{"role:1": true, "role:3": true, "role:4": false} {
		if got, err := enforcer.Enforce(subject, "/anything", "POST"); err != nil || got != allowed {
			t.Errorf("Enforce(%s) = %v, %v, want %v", subject, got, err, allowed)
		}
	}
}
