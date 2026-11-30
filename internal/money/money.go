// Package money validates input for PostgreSQL NUMERIC(12,2).
package money

import (
	"errors"
	"strconv"
	"strings"
)

var ErrInvalidDecimal = errors.New("expected a non-negative NUMERIC(12,2) decimal")

// ParseCents validates the original decimal text without first rounding it to
// float64. Scientific notation and fractions longer than two digits are rejected.
func ParseCents(value string) (int64, error) {
	whole, fraction, dotted := strings.Cut(value, ".")
	if whole == "" || len(whole) > 10 || (len(whole) > 1 && whole[0] == '0') ||
		(dotted && (len(fraction) < 1 || len(fraction) > 2)) {
		return 0, ErrInvalidDecimal
	}
	for _, part := range []string{whole, fraction} {
		for _, digit := range part {
			if digit < '0' || digit > '9' {
				return 0, ErrInvalidDecimal
			}
		}
	}
	units, err := strconv.ParseInt(whole, 10, 64)
	if err != nil {
		return 0, ErrInvalidDecimal
	}
	var minor int64
	if dotted {
		minor, err = strconv.ParseInt(fraction, 10, 64)
		if err != nil {
			return 0, ErrInvalidDecimal
		}
		if len(fraction) == 1 {
			minor *= 10
		}
	}
	return units*100 + minor, nil
}
