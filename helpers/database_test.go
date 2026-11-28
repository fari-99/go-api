package helpers

import (
	"errors"
	"testing"
)

func TestSafeOrderBy(t *testing.T) {
	allowed := []string{"id", "name", "created_at"}

	cases := map[string]string{
		"":                             DefaultOrderBy,
		"   ":                          DefaultOrderBy,
		"name":                         "name asc",
		"name desc":                    "name desc",
		"  NAME   DESC ":               "name desc",
		"created_at asc":               "created_at asc",
		"password":                     DefaultOrderBy,
		"name sideways":                DefaultOrderBy,
		"name desc, id":                DefaultOrderBy,
		"name desc extra":              DefaultOrderBy,
		"name;drop table users":        DefaultOrderBy,
		"(select 1)":                   DefaultOrderBy,
		"id desc; drop table users --": DefaultOrderBy,
		"case when 1=1 then id end":    DefaultOrderBy,
		"locations.name":               DefaultOrderBy,
		"name desc--":                  DefaultOrderBy,
		"extractvalue(1,concat(0x7e))": DefaultOrderBy,
		"id\tdesc":                     "id desc",
		"\"name\"":                     DefaultOrderBy,
		"name asc limit 1":             DefaultOrderBy,
		"1":                            DefaultOrderBy,
	}

	for input, want := range cases {
		if got := SafeOrderBy(input, allowed); got != want {
			t.Errorf("SafeOrderBy(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestDBError(t *testing.T) {
	if DBError(nil) != nil {
		t.Fatal("DBError(nil) should be nil")
	}

	raw := errors.New(`ERROR: column "passwrd" does not exist (SQLSTATE 42703)`)
	got := DBError(raw)
	if !errors.Is(got, ErrDatabaseQuery) || got.Error() != "failed to run query on database" {
		t.Fatalf("DBError leaked or changed message: %v", got)
	}

	if DBError(got) != got {
		t.Fatal("DBError should pass an already-sanitized error through")
	}
}
