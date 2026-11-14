// Package confighistory records wording and settings changes (PRD §9.9).
//
// Every change bumps the global config_version and writes a config_history row
// with the old and new value, the user and the time, in the caller's
// transaction. Each invoice stores the config_version it was extracted with.
package confighistory

import (
	"encoding/json"

	"gorm.io/gorm"
)

const (
	EntityWording         = "wording"
	EntityHospitalSetting = "hospital_setting"
	EntityAppSetting      = "app_setting"
)

// Record bumps config_version and writes the history row. userID nil = system.
func Record(tx *gorm.DB, hospitalID *uint64, entity string, oldValue, newValue interface{}, userID *uint64) (int, error) {
	var version int
	if err := tx.Raw("UPDATE app_settings SET config_version = config_version + 1, updated_at = now() RETURNING config_version").
		Scan(&version).Error; err != nil {
		return 0, err
	}

	toJSON := func(v interface{}) interface{} {
		if v == nil {
			return nil
		}
		b, _ := json.Marshal(v)
		return string(b)
	}

	err := tx.Exec(
		"INSERT INTO config_history (config_version, hospital_id, entity, old_value, new_value, user_id) VALUES (?, ?, ?, ?::jsonb, ?::jsonb, ?)",
		version, hospitalID, entity, toJSON(oldValue), toJSON(newValue), userID,
	).Error
	return version, err
}
