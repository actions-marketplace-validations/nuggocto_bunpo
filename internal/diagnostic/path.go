// Package diagnostic formats untrusted names for human-readable output.
package diagnostic

import (
	"strconv"
	"unicode"
)

// Path returns s unchanged unless it contains a Unicode control character,
// in which case it quotes s so paths cannot inject ANSI escapes or break
// single-line logs and tables.
func Path(s string) string {
	for _, r := range s {
		if unicode.IsControl(r) {
			return strconv.Quote(s)
		}
	}

	return s
}
