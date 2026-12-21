package config

import (
	"fmt"
	"math"
	"os"
	"strconv"
	"time"
)

type CacheConfig struct {
	TTL        time.Duration
	Shards     int
	MaxEntries int
}

func loadLab5(cfg *Config) error {
	var err error
	for _, item := range []struct {
		key      string
		fallback string
		target   *int
	}{
		{"PUSH_RETRY_MAX_ATTEMPTS", "3", &cfg.Push.Retry.Attempts},
		{"PUSH_RATE_LIMIT_BURST", "5", &cfg.Push.Burst},
		{"CACHE_SHARDS", "16", &cfg.Cache.Shards},
		{"CACHE_MAX_ENTRIES", "1024", &cfg.Cache.MaxEntries},
	} {
		*item.target, err = strconv.Atoi(setting(item.key, item.fallback))
		if err != nil || *item.target <= 0 {
			return fmt.Errorf("%s must be a positive integer", item.key)
		}
	}
	for _, item := range []struct {
		key      string
		fallback string
		target   *time.Duration
	}{
		{"PUSH_BACKOFF_INITIAL", "100ms", &cfg.Push.Retry.Initial},
		{"PUSH_BACKOFF_MAX", "2s", &cfg.Push.Retry.Max},
		{"CACHE_TTL", "30s", &cfg.Cache.TTL},
	} {
		*item.target, err = time.ParseDuration(setting(item.key, item.fallback))
		if err != nil || *item.target <= 0 {
			return fmt.Errorf("%s must be a positive duration", item.key)
		}
	}
	for _, item := range []struct {
		key      string
		fallback string
		target   *float64
	}{
		{"PUSH_BACKOFF_MULTIPLIER", "2.0", &cfg.Push.Retry.Multiplier},
		{"PUSH_BACKOFF_JITTER", "0.2", &cfg.Push.Retry.Jitter},
		{"PUSH_RATE_LIMIT_RPS", "10", &cfg.Push.RPS},
	} {
		*item.target, err = strconv.ParseFloat(setting(item.key, item.fallback), 64)
		if err != nil || math.IsNaN(*item.target) || math.IsInf(*item.target, 0) {
			return fmt.Errorf("%s must be a finite number", item.key)
		}
	}
	if cfg.Push.RPS <= 0 || cfg.Push.Retry.Multiplier < 1 ||
		cfg.Push.Retry.Jitter <= 0 || cfg.Push.Retry.Jitter > 1 || cfg.Push.Retry.Initial > cfg.Push.Retry.Max {
		return fmt.Errorf("invalid push rate limit or backoff parameters")
	}
	if cfg.Cache.Shards > cfg.Cache.MaxEntries {
		return fmt.Errorf("CACHE_SHARDS must not exceed CACHE_MAX_ENTRIES")
	}
	cfg.Broker.Retry = cfg.Push.Retry
	return nil
}

func setting(key, fallback string) string {
	if value, ok := os.LookupEnv(key); ok {
		return value
	}
	return fallback
}
