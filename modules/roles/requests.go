package roles

import (
	validation "github.com/go-ozzo/ozzo-validation/v4"

	"go-api/constant"
)

type RequestListFilter struct {
	Page    int    `json:"page"`
	Limit   int    `json:"limit"`
	OrderBy string `json:"order_by"`
}

// orderByColumns are the only columns a client may sort the list by (order_by).
// Anything else falls back to helpers.DefaultOrderBy. Never add secrets (e.g. password).
var orderByColumns = []string{"id", "role_type", "role_name", "created_at", "updated_at"}

type RequestRole struct {
	RoleType int8   `json:"role_type"`
	RoleName string `json:"role_name"`
}

func (request RequestRole) Validate() error {
	return validation.ValidateStruct(&request,
		validation.Field(&request.RoleName, validation.Required),
		validation.Field(&request.RoleType, validation.Required,
			validation.In(int8(constant.UserTypeCustomer), int8(constant.UserTypeSeller))),
	)
}
