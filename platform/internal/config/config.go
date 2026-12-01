// Package config loads service settings from the environment.
package config

import "os"

type Config struct {
	APIAddr       string
	DatabaseURL   string
	RedisURL      string
	ExtractionURL string
	AppBaseURL    string // the web app; password reset links point here

	SupabaseURL       string
	SupabaseSecretKey string // sb_secret_... (or a legacy service_role JWT)
	StorageBucket     string
}

func Load() Config {
	return Config{
		APIAddr:       env("API_ADDR", ":8080"),
		DatabaseURL:   env("DATABASE_URL", ""),
		RedisURL:      env("REDIS_URL", ""),
		ExtractionURL: env("EXTRACTION_URL", "http://localhost:8000"),
		AppBaseURL:    env("APP_BASE_URL", "http://localhost:3000"),

		SupabaseURL:       env("SUPABASE_URL", ""),
		SupabaseSecretKey: env("SUPABASE_SECRET_KEY", env("SUPABASE_SERVICE_ROLE_KEY", "")),
		StorageBucket:     env("SUPABASE_STORAGE_BUCKET", "documents"),
	}
}

func env(key, fallback string) string {
	if v, ok := os.LookupEnv(key); ok && v != "" {
		return v
	}
	return fallback
}
