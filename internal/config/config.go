package config

import "os"

type Config struct {
	Listen      string
	DataDir     string
	AccessKey   string
	SecretKey   string
	AuthEnabled bool
	Region      string
}

func Load() *Config {
	authEnabled := true
	if os.Getenv("AUTH_DISABLED") == "true" {
		authEnabled = false
	}

	return &Config{
		Listen:      getEnv("LISTEN", ":9000"),
		DataDir:     getEnv("DATA_DIR", "/data"),
		AccessKey:   getEnv("ACCESS_KEY", "minioadmin"),
		SecretKey:   getEnv("SECRET_KEY", "minioadmin"),
		AuthEnabled: authEnabled,
		Region:      getEnv("REGION", "us-east-1"),
	}
}

func getEnv(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}
