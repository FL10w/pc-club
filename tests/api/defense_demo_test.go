//go:build integration

package api_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// This optional test exercises the exact demonstration script against the
// production router and real isolated PostgreSQL, without a background server.
func TestDefenseDemoScriptCompletesThreeWorkflows(t *testing.T) {
	python := os.Getenv("COURSE_PYTHON")
	if python == "" {
		t.Skip("set COURSE_PYTHON to a Python 3 executable to check the demonstration script")
	}
	c, server := setupAPI(t)
	command := exec.CommandContext(t.Context(), python, filepath.Join("..", "..", "tests", "scripts", "verify_demo.py"), "--base-url", server.URL)
	output, err := command.CombinedOutput()
	if err != nil || !strings.Contains(string(output), `"result": "PASS"`) {
		t.Fatalf("demonstration failed: %v\n%s", err, output)
	}
	var sessions, payments, ledger, paidOrders int
	if err := c.DB.QueryRow(t.Context(), `SELECT (SELECT count(*) FROM sessions WHERE status='completed'),(SELECT count(*) FROM payments),(SELECT count(*) FROM balance_transactions),(SELECT count(*) FROM food_orders WHERE status='paid')`).Scan(&sessions, &payments, &ledger, &paidOrders); err != nil || sessions != 1 || payments != 3 || ledger != 3 || paidOrders != 1 {
		t.Fatalf("demo state sessions/payments/ledger/orders=%d/%d/%d/%d err=%v", sessions, payments, ledger, paidOrders, err)
	}
}
