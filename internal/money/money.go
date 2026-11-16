// Package money centralises everything about monetary values: Go side
// uses float64, PostgreSQL side uses exact NUMERIC(12,2).
package money

import (
	"database/sql"
	"errors"
	"math"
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

// Format renders a monetary value as a fixed 2-decimal string. PostgreSQL
// NUMERIC comparisons (e.g. payment amount vs session total_price) are
// exact, so passing money as a string avoids float64 representation
// errors like 84.48999999999999 != 84.49.
func Format(v float64) string {
	return strconv.FormatFloat(v, 'f', 2, 64)
}

// FormatOrNull formats a nullable monetary value for NUMERIC columns.
func FormatOrNull(v sql.NullFloat64) interface{} {
	if !v.Valid {
		return nil
	}
	return Format(v.Float64)
}

// Round2 mirrors SQL ROUND(x, 2) (half away from zero), keeping Go-side
// discount math consistent with the database calculate_discount_amount().
func Round2(v float64) float64 {
	return math.Round(v*100) / 100
}
