package tasks

import (
	"log"
	"strings"

	"gorm.io/gorm"

	"go-api/constant/constant_models"
	"go-api/modules/models"
)

// policyRule is a row of the Casbin policy table, which the SQL adapter creates.
type policyRule struct {
	PType string `gorm:"column:p_type"`
	V0    string `gorm:"column:v0"`
	V1    string `gorm:"column:v1"`
	V2    string `gorm:"column:v2"`
	V3    string `gorm:"column:v3"`
	V4    string `gorm:"column:v4"`
	V5    string `gorm:"column:v5"`
}

func (policyRule) TableName() string {
	return "api_rule_access"
}

// migratePolicySubjects rewrites "p" policies whose subject is a role label
// ("admin-Customer") to role IDs ("role:12"). Roles sharing a label shared their
// policies, so each of them gets a copy and nobody loses access. Subjects matching
// no role are reported and left alone. Running it again changes nothing.
func migratePolicySubjects(db *gorm.DB, dryRun bool) error {
	return db.Transaction(func(tx *gorm.DB) error {
		var roles []models.Roles
		if err := tx.Order("id").Find(&roles).Error; err != nil {
			return err
		}
		subjectsByLabel := make(map[string][]string)
		for _, role := range roles {
			label := constant_models.GetRoleLabel(role.RoleName, role.RoleType)
			subjectsByLabel[label] = append(subjectsByLabel[label], role.PermissionSubject())
		}

		var rules []policyRule
		if err := tx.Where("p_type = ?", "p").Find(&rules).Error; err != nil {
			return err
		}
		existing := make(map[policyRule]bool, len(rules))
		for _, rule := range rules {
			existing[rule] = true
		}

		var added []policyRule
		var oldSubjects []string
		seen := make(map[string]bool)
		for _, rule := range rules {
			if strings.HasPrefix(rule.V0, "role:") {
				continue
			}

			subjects := subjectsByLabel[rule.V0]
			if !seen[rule.V0] {
				seen[rule.V0] = true
				if len(subjects) == 0 {
					log.Printf("WARNING: no role matches subject %q, its policies are left as they are", rule.V0)
				} else {
					log.Printf("%q -> %s", rule.V0, strings.Join(subjects, ", "))
					oldSubjects = append(oldSubjects, rule.V0)
				}
			}

			for _, subject := range subjects {
				migrated := rule
				migrated.V0 = subject
				if !existing[migrated] {
					existing[migrated] = true
					added = append(added, migrated)
				}
			}
		}

		if len(oldSubjects) == 0 {
			log.Println("no policies to migrate")
			return nil
		}
		if dryRun {
			log.Printf("dry run: would add %d policies and remove those of %d old subjects", len(added), len(oldSubjects))
			return nil
		}

		if len(added) > 0 {
			if err := tx.CreateInBatches(&added, 500).Error; err != nil {
				return err
			}
		}
		result := tx.Where("p_type = ? AND v0 IN ?", "p", oldSubjects).Delete(&policyRule{})
		if result.Error != nil {
			return result.Error
		}

		log.Printf("added %d policies, removed %d; restart the API to load them", len(added), result.RowsAffected)
		return nil
	})
}
