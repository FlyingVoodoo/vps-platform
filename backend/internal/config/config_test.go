package config

import (
	"strings"
	"testing"
	"time"
)

func TestLoad(t *testing.T) {
	env := map[string]string{"DATABASE_URL": "postgres://app:synthetic@localhost/vps", "JWT_SECRET": strings.Repeat("s", 32)}
	get := func(k string) string { return env[k] }
	c, err := Load(get)
	if err != nil || c.HTTPAddr != ":8080" || c.DBMaxConns != 10 || c.DBTimeout != 3*time.Second {
		t.Fatalf("defaults: %+v, %v", c, err)
	}
	env["HTTP_ADDR"], env["DB_MAX_CONNS"], env["DB_TIMEOUT"] = "127.0.0.1:8081", "4", "500ms"
	c, err = Load(get)
	if err != nil || c.HTTPAddr != env["HTTP_ADDR"] || c.DBMaxConns != 4 || c.DBTimeout != 500*time.Millisecond {
		t.Fatalf("overrides: %+v, %v", c, err)
	}
}

func TestInvalidConfig(t *testing.T) {
	for _, tc := range []struct{ key, value string }{
		{"DATABASE_URL", ""}, {"JWT_SECRET", "short"}, {"HTTP_ADDR", "8080"}, {"HTTP_ADDR", ":0"}, {"HTTP_ADDR", ":65536"},
		{"DB_MAX_CONNS", "0"}, {"DB_MAX_CONNS", "101"}, {"DB_MAX_CONNS", "a"},
		{"DB_TIMEOUT", "0s"}, {"DB_TIMEOUT", "-1s"}, {"DB_TIMEOUT", "31s"}, {"DB_TIMEOUT", "a"},
	} {
		t.Run(tc.key+"/"+tc.value, func(t *testing.T) {
			env := map[string]string{"DATABASE_URL": "postgres://app:synthetic@localhost/vps", "JWT_SECRET": strings.Repeat("s", 32)}
			env[tc.key] = tc.value
			if _, err := Load(func(k string) string { return env[k] }); err == nil {
				t.Fatal("invalid config accepted")
			}
		})
	}
}
