package config

import (
	"os"
	"strconv"
)

type Config struct {
	Listen          string
	DataDir         string
	AccessKey       string
	SecretKey       string
	AuthEnabled     bool
	Region          string
	MaxObjectSize   int64   // 0 = unlimited
	RateLimitRPS    float64 // requests/sec per AWS key (0 = disabled)
	RateLimitBurst  int     // burst size (defaults to 2× RPS)
}

func Load() *Config {
	authEnabled := true
	if os.Getenv("AUTH_DISABLED") == "true" {
		authEnabled = false
	}

	var maxObjectSize int64
	if v := os.Getenv("MAX_OBJECT_SIZE"); v != "" {
		if n, err := strconv.ParseInt(v, 10, 64); err == nil && n > 0 {
			maxObjectSize = n
		}
	}

	var rlRPS float64
	var rlBurst int
	if v := os.Getenv("RATE_LIMIT_RPS"); v != "" {
		if n, err := strconv.ParseFloat(v, 64); err == nil && n > 0 {
			rlRPS = n
			rlBurst = int(n * 2) // default burst = 2× RPS
		}
	}
	if v := os.Getenv("RATE_LIMIT_BURST"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			rlBurst = n
		}
	}

	return &Config{
		Listen:         getEnv("LISTEN", ":9000"),
		DataDir:        getEnv("DATA_DIR", "/data"),
		AccessKey:      getEnv("ACCESS_KEY", "minioadmin"),
		SecretKey:      getEnv("SECRET_KEY", "minioadmin"),
		AuthEnabled:    authEnabled,
		Region:         getEnv("REGION", "us-east-1"),
		MaxObjectSize:  maxObjectSize,
		RateLimitRPS:   rlRPS,
		RateLimitBurst: rlBurst,
	}
}

func getEnv(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}
