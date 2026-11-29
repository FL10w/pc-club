package money_test

import (
	"errors"
	"testing"

	"myproject/internal/money"
)

func TestParseCentsPreservesExactValuesAndModelRoundTrip(t *testing.T) {
	for _, tc := range []struct {
		input  string
		cents  int64
		stored string
	}{
		{"0", 0, "0.00"}, {"0.29", 29, "0.29"}, {"1.5", 150, "1.50"},
		{"150.00", 15000, "150.00"}, {"9999999999.99", 999999999999, "9999999999.99"},
	} {
		cents, err := money.ParseCents(tc.input)
		if err != nil || cents != tc.cents || money.Format(float64(cents)/100) != tc.stored {
			t.Fatalf("%s: cents=%d err=%v", tc.input, cents, err)
		}
	}
}

func TestParseCentsRejectsPrecisionBeforeFloatConversion(t *testing.T) {
	for _, input := range []string{"", "-1", "NaN", "Infinity", "1e2", "01", ".5", "1.", " 1", "1 ", "1.001", "1.00000000000000001", "10000000000", "1..2"} {
		if _, err := money.ParseCents(input); !errors.Is(err, money.ErrInvalidDecimal) {
			t.Errorf("accepted invalid decimal %q: %v", input, err)
		}
	}
}
