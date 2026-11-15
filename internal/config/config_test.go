package config

import (
	"strings"
	"testing"
)

func TestAuditReadTokenDefaultsToDisabledAndAcceptsConfiguredToken(t *testing.T) {
	t.Setenv("BCRYPT_COST", "10")
	for _, token := range []string{"", strings.Repeat("a", 32)} {
		t.Setenv("AUDIT_READ_TOKEN", token)
		if got := MustLoad().AuditReadToken; got != token {
			t.Fatal("configured audit token changed")
		}
	}
}

func TestAuditReadTokenRejectsWeakOrUnusableConfiguration(t *testing.T) {
	t.Setenv("BCRYPT_COST", "10")
	for _, token := range []string{"short", strings.Repeat(" ", 32), strings.Repeat("a", 32) + "\n", strings.Repeat("я", 32)} {
		t.Run("invalid configuration", func(t *testing.T) {
			t.Setenv("AUDIT_READ_TOKEN", token)
			defer func() {
				if recover() == nil {
					t.Fatal("invalid audit token was accepted")
				}
			}()
			MustLoad()
		})
	}
}
