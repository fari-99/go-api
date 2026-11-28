package helpers

import (
	"errors"
	"log"
	"runtime"
	"slices"
	"strings"
)

// DefaultOrderBy is used when a requested order_by is empty or not allowed.
const DefaultOrderBy = "created_at desc"

// SafeOrderBy turns a client-supplied order_by into a safe ORDER BY expression.
//
// ORDER BY cannot be bound as a query parameter, so passing request input to
// db.Order() (or paginator's OrderBy) is SQL injection. Accepted forms are
// "column", "column asc" and "column desc" (case-insensitive), where column
// must be in allowedColumns. Anything else (unknown column, extra tokens,
// quotes, functions, sub-queries) returns DefaultOrderBy.
func SafeOrderBy(orderBy string, allowedColumns []string) string {
	parts := strings.Fields(strings.ToLower(orderBy))

	direction := "asc"
	switch len(parts) {
	case 1:
	case 2:
		direction = parts[1]
		if direction != "asc" && direction != "desc" {
			return DefaultOrderBy
		}
	default:
		return DefaultOrderBy
	}

	if !slices.Contains(allowedColumns, parts[0]) {
		return DefaultOrderBy
	}

	return parts[0] + " " + direction
}

// ErrDatabaseQuery is the generic error returned to callers when a database
// query fails. The raw driver error is never returned because it can leak
// schema details (table/column names, SQL fragments) that help an attacker
// refine SQL injection attempts.
var ErrDatabaseQuery = errors.New("failed to run query on database")

// DBError logs the real database error server-side (with the caller's
// location) and returns ErrDatabaseQuery. It returns nil for a nil error, and
// passes an already-sanitized error through without logging it again.
//
// Handle expected cases such as gorm.ErrRecordNotFound before calling this.
func DBError(err error) error {
	if err == nil {
		return nil
	}

	if errors.Is(err, ErrDatabaseQuery) {
		return err
	}

	if _, file, line, ok := runtime.Caller(1); ok {
		log.Printf("error database: %s:%d: %s", file, line, err.Error())
	} else {
		log.Printf("error database: %s", err.Error())
	}

	return ErrDatabaseQuery
}
