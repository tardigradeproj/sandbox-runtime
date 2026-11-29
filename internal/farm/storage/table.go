package storage

import (
	"fmt"
	"regexp"

	"github.com/jackc/pgx/v5"
)

var kindPattern = regexp.MustCompile(`^[a-z_][a-z0-9_]*$`)

// tableFor validates kind against kindPattern -- Kind() is always a
// compile-time constant on some Go type, never external input, but this
// is the one place a string gets interpolated into SQL, so it's checked
// anyway -- and safely quotes it.
func tableFor(kind string) (string, error) {
	if !kindPattern.MatchString(kind) {
		return "", fmt.Errorf("storage: invalid kind %q", kind)
	}
	return pgx.Identifier{kind}.Sanitize(), nil
}
