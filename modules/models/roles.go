package models

type Roles struct {
	Base
	RoleType int8   `gorm:"column:role_type" json:"role_type"`
	RoleName string `gorm:"column:role_name" json:"role_name"`
}

func (Roles) TableName() string {
	return "roles"
}

// PermissionSubject is the Casbin subject of this role.
func (r Roles) PermissionSubject() string {
	return RolePermissionSubject(r.ID)
}

// RolePermissionSubject builds the Casbin subject for a role ID ("role:12"). IDs
// are unique and survive renames, unlike role names.
func RolePermissionSubject(id IDType) string {
	return "role:" + id.String()
}
