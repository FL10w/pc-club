package config

import (
	"fmt"
	"os"
	"strconv"
	"strings"
)

// Config holds all application configuration.
type Config struct {
	PostgresURL    string
	BcryptCost     int
	ServerAddr     string
	AuditReadToken string
}

// MustLoad loads configuration from environment variables and panics on error.
func MustLoad() *Config {
	c := &Config{
		PostgresURL:    getEnv("POSTGRES_URL", "postgres://user:password@localhost:5432/pcclub?sslmode=disable"),
		BcryptCost:     mustInt("BCRYPT_COST", 10),
		ServerAddr:     getEnv("SERVER_ADDR", ":8080"),
		AuditReadToken: os.Getenv("AUDIT_READ_TOKEN"),
	}
	if c.AuditReadToken != "" && (len(c.AuditReadToken) < 32 || strings.IndexFunc(c.AuditReadToken, func(r rune) bool { return r <= 32 || r >= 127 }) >= 0) {
		panic("AUDIT_READ_TOKEN must contain at least 32 printable ASCII characters without whitespace")
	}
	return c
}

func getEnv(key, defaultValue string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return defaultValue
}

func mustInt(key string, defaultValue int) int {
	if v := os.Getenv(key); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil {
			panic(fmt.Sprintf("invalid %s: %v", key, err))
		}
		return n
	}
	return defaultValue
}
