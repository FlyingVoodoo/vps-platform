// Package config reads deployment settings without logging credentials.
package config

import (
	"errors"
	"net"
	"strconv"
	"time"
)

type Config struct {
	HTTPAddr    string
	DatabaseURL string
	JWTSecret   string
	DBMaxConns  int32
	DBTimeout   time.Duration
}

func Load(getenv func(string) string) (Config, error) {
	c := Config{HTTPAddr: ":8080", DatabaseURL: getenv("DATABASE_URL"), JWTSecret: getenv("JWT_SECRET"), DBMaxConns: 10, DBTimeout: 3 * time.Second}
	if c.DatabaseURL == "" {
		return Config{}, errors.New("DATABASE_URL is required")
	}
	if len(c.JWTSecret) < 32 {
		return Config{}, errors.New("JWT_SECRET must contain at least 32 bytes")
	}
	if value := getenv("HTTP_ADDR"); value != "" {
		c.HTTPAddr = value
	}
	_, port, err := net.SplitHostPort(c.HTTPAddr)
	if err != nil {
		return Config{}, errors.New("HTTP_ADDR must be host:port")
	}
	p, err := strconv.Atoi(port)
	if err != nil || p < 1 || p > 65535 {
		return Config{}, errors.New("HTTP_ADDR port must be 1..65535")
	}
	if value := getenv("DB_MAX_CONNS"); value != "" {
		n, err := strconv.ParseInt(value, 10, 32)
		if err != nil || n < 1 || n > 100 {
			return Config{}, errors.New("DB_MAX_CONNS must be 1..100")
		}
		c.DBMaxConns = int32(n)
	}
	if value := getenv("DB_TIMEOUT"); value != "" {
		d, err := time.ParseDuration(value)
		if err != nil || d <= 0 || d > 30*time.Second {
			return Config{}, errors.New("DB_TIMEOUT must be greater than zero and at most 30s")
		}
		c.DBTimeout = d
	}
	return c, nil
}
