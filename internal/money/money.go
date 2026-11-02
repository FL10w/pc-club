// Package money centralises everything about monetary values: Go side
// uses float64, PostgreSQL side uses exact NUMERIC(12,2).
package money

import (
	"database/sql"
	"math"
	"strconv"
)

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
