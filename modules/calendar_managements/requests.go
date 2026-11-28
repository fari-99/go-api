package calendar_managements

import (
	"time"

	validation "github.com/go-ozzo/ozzo-validation/v4"
)

type RequestListFilter struct {
	Page    int    `json:"page"`
	Limit   int    `json:"limit"`
	OrderBy string `json:"order_by"`
}

// orderByColumns are the only columns a client may sort the list by (order_by).
// Anything else falls back to helpers.DefaultOrderBy. Never add secrets (e.g. password).
var orderByColumns = []string{"id", "country_id", "dates", "status", "created_at", "updated_at"}

type CreateCalendarManagementRequest struct {
	CountryID    uint64    `json:"country_id"`
	Date         time.Time `json:"date"`
	Descriptions string    `json:"descriptions"`
}

func (m CreateCalendarManagementRequest) Validate() error {
	return validation.ValidateStruct(&m,
		validation.Field(&m.CountryID, validation.Required),
		validation.Field(&m.Date, validation.Required),
		validation.Field(&m.Descriptions, validation.Required),
	)
}

type UpdateCalendarManagementRequest struct {
	CountryID    uint64    `json:"country_id"`
	Date         time.Time `json:"date"`
	Descriptions string    `json:"descriptions"`
	Status       int8      `json:"status"`
}

func (m UpdateCalendarManagementRequest) Validate() error {
	return validation.ValidateStruct(&m,
		validation.Field(&m.CountryID, validation.Required),
		validation.Field(&m.Date, validation.Required),
		validation.Field(&m.Descriptions, validation.Required),
	)
}
