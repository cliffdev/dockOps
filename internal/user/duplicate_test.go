package user

import (
	"errors"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
)

// T2.3: isDuplicate must only return true for unique-violation (23505),
// not for arbitrary DB errors.
func TestIsDuplicateOnlyForUniqueViolation(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want bool
	}{
		{"unique violation 23505", &pgconn.PgError{Code: "23505"}, true},
		{"undefined table 42P01", &pgconn.PgError{Code: "42P01"}, false},
		{"syntax error 42601", &pgconn.PgError{Code: "42601"}, false},
		{"generic connection error", errors.New("connection refused"), false},
		{"nil", nil, false},
		{"wrapped unique violation", errors.Join(&pgconn.PgError{Code: "23505"}, errors.New("ctx")), true},
	}
	for _, c := range cases {
		got := isDuplicate(c.err)
		if got != c.want {
			t.Errorf("isDuplicate(%s) = %v, want %v", c.name, got, c.want)
		}
	}
}
