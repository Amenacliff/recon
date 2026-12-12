// Package config loads service settings from the environment.
package config

import "os"

type Config struct {
	APIAddr       string
	DatabaseURL   string
	RedisURL      string
	ExtractionURL string
	AskURL        string // the Python ask service (ai/rag/service.py)
	InternalToken string // shared with the ask service; it refuses requests without it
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
		AskURL:        env("ASK_URL", "http://127.0.0.1:8001"),
		InternalToken: env("INTERNAL_TOKEN", ""),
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
