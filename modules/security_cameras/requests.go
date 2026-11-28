package security_cameras

type RequestListFilter struct {
	Page    int    `json:"page"`
	Limit   int    `json:"limit"`
	OrderBy string `json:"order_by"`
}

// orderByColumns are the only columns a client may sort the list by (order_by).
// Anything else falls back to helpers.DefaultOrderBy. Never add secrets (e.g. password).
var orderByColumns = []string{"id", "user_id", "name", "created_at", "updated_at"}
