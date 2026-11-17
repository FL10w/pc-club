package repository

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The executable SQL shown to the examiner must be the same queries whose
// known results are verified by PostgreSQL integration tests through the API.
func TestStandaloneOperationalReportsMatchRepositoryQueries(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "SQL_Scripts", "operational_reports.sql"))
	if err != nil {
		t.Fatal(err)
	}
	parts := strings.Split(string(data), "-- OPERATIONAL_REPORT_")
	if len(parts) != 4 {
		t.Fatalf("expected three operational SQL reports, got %d", len(parts)-1)
	}
	for i, query := range []string{zoneUtilizationSQL, reservationTrendsSQL, tariffUsageSQL} {
		block := parts[i+1]
		newline := strings.IndexByte(block, '\n')
		if newline < 0 {
			t.Fatal("SQL report body missing")
		}
		body := strings.TrimSuffix(strings.TrimSpace(block[newline+1:]), ";")
		for number, param := range []string{"report_from", "report_to", "report_limit", "report_offset"} {
			body = strings.ReplaceAll(body, ":'"+param+"'", "$"+string(rune('1'+number)))
		}
		if strings.Join(strings.Fields(body), " ") != strings.Join(strings.Fields(query), " ") {
			t.Fatalf("standalone SQL report %d differs from tested repository SQL", i+1)
		}
	}
}
