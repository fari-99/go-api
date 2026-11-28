package locations

import (
	"fmt"

	"gorm.io/gorm"

	"go-api/helpers"
	"go-api/modules/models"
)

// Columns a client may sort by (order_by). Anything else falls back to
// helpers.DefaultOrderBy. Never add secrets (e.g. password).
var (
	locationOrderByColumns      = []string{"id", "code", "name", "complete_name", "parent_id", "level_id", "status", "created_at", "updated_at"}
	locationLevelOrderByColumns = []string{"id", "name", "status", "created_at", "updated_at"}
)

type FilterQueryLocations struct {
	Code string `json:"code"`
	Name string `json:"name"`

	Order   string `json:"order"`    // desc/asc
	OrderBy string `json:"order_by"` // column name
}

// FilterLocations applies the filter to db and returns the new query. gorm
// chain methods return a new *gorm.DB, so the result must be used.
func (r repository) FilterLocations(db *gorm.DB, filter FilterQueryLocations, limit, offset int) *gorm.DB {
	locationTable := (models.Locations{}).TableName()

	if filter.Name != "" {
		db = db.Where(fmt.Sprintf("%s.complete_name = ?", locationTable), filter.Name)
	}

	if filter.Code != "" {
		db = db.Where(fmt.Sprintf("%s.code = ?", locationTable), filter.Code)
	}

	db = db.Order(helpers.SafeOrderBy(filter.OrderBy+" "+filter.Order, locationOrderByColumns))

	if limit != 0 {
		db = db.Limit(limit)
	}

	if offset != 0 {
		db = db.Offset(offset)
	}

	return db
}

type FilterQueryLocationLevel struct {
	Name string `json:"name"`

	Order   string `json:"order"`    // desc/asc
	OrderBy string `json:"order_by"` // column name
}

// FilterLocationLevels applies the filter to db and returns the new query.
func (r repository) FilterLocationLevels(db *gorm.DB, filter FilterQueryLocationLevel, limit, offset int) *gorm.DB {
	levelTable := (models.LocationLevels{}).TableName()

	if filter.Name != "" {
		db = db.Where(fmt.Sprintf("%s.name = ?", levelTable), filter.Name)
	}

	db = db.Order(helpers.SafeOrderBy(filter.OrderBy+" "+filter.Order, locationLevelOrderByColumns))

	if limit != 0 {
		db = db.Limit(limit)
	}

	if offset != 0 {
		db = db.Offset(offset)
	}

	return db
}
