// Package config loads service settings from the environment.
package config

import "os"

type Config struct {
	APIAddr       string
	DatabaseURL   string
	RedisURL      string
	ExtractionURL string
}

func Load() Config {
	return Config{
		APIAddr:       env("API_ADDR", ":8080"),
		DatabaseURL:   env("DATABASE_URL", ""),
		RedisURL:      env("REDIS_URL", ""),
		ExtractionURL: env("EXTRACTION_URL", "http://localhost:8000"),
	}
}

func env(key, fallback string) string {
	if v, ok := os.LookupEnv(key); ok && v != "" {
		return v
	}
	return fallback
}
