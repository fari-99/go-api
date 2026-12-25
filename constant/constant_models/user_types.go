package constant_models

import (
	"fmt"

	"go-api/constant"
)

func GetUserTypes() map[int]string {
	userTypes := make(map[int]string)

	userTypes[constant.UserTypeCustomer] = "Customer"
	userTypes[constant.UserTypeSeller] = "Seller"

	return userTypes
}

// GetRoleLabel is the display name of a role, "{RoleName}-{UserType}". It is not
// unique and changes on rename, so never use it as a Casbin subject.
func GetRoleLabel(roleName string, roleType int8) string {
	return fmt.Sprintf("%s-%s", roleName, GetUserTypes()[int(roleType)])
}
