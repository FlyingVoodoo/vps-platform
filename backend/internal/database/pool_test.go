package database

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestPoolConfiguration(t *testing.T) {
	pool, err := Open(context.Background(), "postgres://synthetic:synthetic@127.0.0.1:1/vps?timezone=Europe%2FMoscow", 4, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	cfg := pool.Config()
	if cfg.MaxConns != 4 || cfg.MinConns != 0 || cfg.ConnConfig.ConnectTimeout != time.Second || cfg.ConnConfig.RuntimeParams["timezone"] != "UTC" {
		t.Fatalf("unexpected pool settings")
	}
	if pool.Stat().TotalConns() != 0 {
		t.Fatal("pool must be lazy")
	}
}

func TestPoolInvalidDSNDoesNotLeak(t *testing.T) {
	_, err := Open(context.Background(), "postgres://secret@%invalid", 4, time.Second)
	if err == nil || strings.Contains(err.Error(), "secret") {
		t.Fatalf("unsafe config error: %v", err)
	}
}
