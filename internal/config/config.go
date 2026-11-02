package config

import (
	"fmt"
	"os"
	"strconv"
)

// Config holds all application configuration.
type Config struct {
	PostgresURL string
	BcryptCost  int
	ServerAddr  string
}

// MustLoad loads configuration from environment variables and panics on error.
func MustLoad() *Config {
	c := &Config{
		PostgresURL: getEnv("POSTGRES_URL", "postgres://user:password@localhost:5432/pcclub?sslmode=disable"),
		BcryptCost:  mustInt("BCRYPT_COST", 10),
		ServerAddr:  getEnv("SERVER_ADDR", ":8080"),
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
