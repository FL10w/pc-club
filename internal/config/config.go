package config

import (
	"fmt"
	"net"
	"net/url"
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
	return &Config{
		PostgresURL: postgresURL(),
		BcryptCost:  mustInt("BCRYPT_COST", 10),
		ServerAddr:  getEnv("SERVER_ADDR", ":8080"),
	}
}

// An explicit URL keeps existing deployments compatible. Separate PG* variables
// support Compose secrets without interpolating an unescaped password into a URI.
func postgresURL() string {
	if value := os.Getenv("POSTGRES_URL"); value != "" {
		return value
	}
	databaseURL := url.URL{Scheme: "postgres", Host: net.JoinHostPort(getEnv("PGHOST", "localhost"), getEnv("PGPORT", "5432")), Path: "/" + getEnv("PGDATABASE", "pcclub")}
	user := getEnv("PGUSER", "pcclub_app")
	if password, present := os.LookupEnv("PGPASSWORD"); present {
		databaseURL.User = url.UserPassword(user, password)
	} else {
		databaseURL.User = url.User(user)
	}
	query := url.Values{"sslmode": {getEnv("PGSSLMODE", "disable")}}
	databaseURL.RawQuery = query.Encode()
	return databaseURL.String()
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
