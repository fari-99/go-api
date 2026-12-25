package permissions

import (
	"errors"
	"fmt"
	"regexp"

	validation "github.com/go-ozzo/ozzo-validation/v4"
)

type Policy struct {
	PType   string `json:"p_type"`
	Subject string `json:"subject"`
	Route   string `json:"route"`
	Method  string `json:"method"`
}

// subjectPattern is the format of models.RolePermissionSubject. A policy with any
// other subject would be stored but never match a role.
var subjectPattern = regexp.MustCompile(`^role:[1-9][0-9]*$`)

type CreatePermissions Policy

func (m CreatePermissions) Validate() error {
	return validation.ValidateStruct(&m,
		validation.Field(&m.PType, validation.Required, validation.In("p", "g")),
		validation.Field(&m.Subject, validation.Required,
			validation.Match(subjectPattern).Error("must be a role subject, for example role:12")),
		validation.Field(&m.Route, validation.Required),
		validation.Field(&m.Method, validation.Required),
	)
}

type DeletePermissions Policy

// Validate leaves Method optional and accepts any subject, so policies created
// before those rules existed stay removable.
func (m DeletePermissions) Validate() error {
	return validation.ValidateStruct(&m,
		validation.Field(&m.PType, validation.Required, validation.In("p", "g")),
		validation.Field(&m.Subject, validation.Required),
		validation.Field(&m.Route, validation.Required),
	)
}

type EditPermissions struct {
	NewPolicy Policy `json:"new_policy"`
	OldPolicy Policy `json:"old_policy"`
}

// Validate applies the delete rules to the old policy and the create rules to the
// new one, since an update replaces one with the other.
func (m EditPermissions) Validate() error {
	if err := DeletePermissions(m.OldPolicy).Validate(); err != nil {
		return fmt.Errorf("old_policy: %w", err)
	}
	if err := CreatePermissions(m.NewPolicy).Validate(); err != nil {
		return fmt.Errorf("new_policy: %w", err)
	}
	if m.OldPolicy.PType != m.NewPolicy.PType {
		return errors.New("old_policy and new_policy must have the same p_type")
	}

	return nil
}

type CheckPermissions struct {
	Path   string `json:"path"`
	Method string `json:"method"`
}

func (m CheckPermissions) Validate() error {
	return validation.ValidateStruct(&m,
		validation.Field(&m.Path, validation.Required),
		validation.Field(&m.Method, validation.Required),
	)
}
