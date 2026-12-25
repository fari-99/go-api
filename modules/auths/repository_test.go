package auths

import (
	"net/http/httptest"
	"path/filepath"
	"slices"
	"testing"

	"github.com/gin-gonic/gin"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"

	"go-api/helpers"
	"go-api/modules/configs"
	"go-api/modules/models"
)

// Login copies the user through JSON before storing the session, so this checks
// the role IDs RBAC needs reach the session, with the labels kept for JWT claims.
func TestLoginSessionStoresRoleIDs(t *testing.T) {
	sharedRedis.FlushAll()
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "auth.db")), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if err = db.AutoMigrate(&models.Users{}, &models.Roles{}, &models.UserRoles{}); err != nil {
		t.Fatal(err)
	}
	for _, row := range []any{
		&models.Users{Base: models.Base{ID: 7}, Username: "with-roles", Email: "a@b.co"},
		&models.Users{Base: models.Base{ID: 8}, Username: "no-roles", Email: "c@d.co"},
		&models.Roles{Base: models.Base{ID: 12}, RoleName: "admin", RoleType: 1},
		&models.Roles{Base: models.Base{ID: 13}, RoleName: "staff", RoleType: 2},
		&models.UserRoles{Base: models.Base{ID: 1}, UserID: 7, RoleID: 12},
		&models.UserRoles{Base: models.Base{ID: 2}, UserID: 7, RoleID: 13},
	} {
		if err = db.Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}

	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctx.Request = httptest.NewRequest("POST", "/users/auth", nil)
	repo := NewRepository(&configs.DI{DB: db})
	svc := service{repo: repo}

	for id, want := range map[uint64]struct {
		roleIDs []models.IDType
		labels  string
	}{
		7: {[]models.IDType{12, 13}, "admin-Customer,staff-Seller"},
		8: {[]models.IDType{}, ""},
	} {
		user, err := repo.GetUserDetails(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		token, err := svc.generateToken(ctx, user)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = svc.setRedisSession(ctx, token, &user); err != nil {
			t.Fatal(err)
		}

		current, err := helpers.GetCurrentUser(ctx, token.Uuid)
		if err != nil {
			t.Fatal(err)
		}
		// nil would mean "old session" and lock the user in a 401 loop
		if current.RoleIDs == nil || !slices.Equal(current.RoleIDs, want.roleIDs) {
			t.Errorf("user %d: RoleIDs = %#v, want %v", id, current.RoleIDs, want.roleIDs)
		}
		if current.Roles != want.labels {
			t.Errorf("user %d: Roles = %q, want %q", id, current.Roles, want.labels)
		}
	}
}
