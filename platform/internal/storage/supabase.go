// Package storage uploads files to Supabase Storage.
package storage

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Supabase talks to the Supabase Storage REST API with the project's secret
// key. The key bypasses all access rules, so this runs server-side only.
type Supabase struct {
	baseURL string
	key     string
	bucket  string
	http    *http.Client
}

func NewSupabase(baseURL, secretKey, bucket string) *Supabase {
	return &Supabase{
		baseURL: strings.TrimRight(baseURL, "/"),
		key:     secretKey,
		bucket:  bucket,
		http:    &http.Client{Timeout: 2 * time.Minute},
	}
}

// Upload stores body at key. An existing object at key is overwritten, which
// keeps retries idempotent: keys are derived from the file's hash, so a
// rewrite always carries the same bytes.
func (s *Supabase) Upload(ctx context.Context, key, contentType string, body io.Reader, size int64) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.objectURL(key), body)
	if err != nil {
		return err
	}
	req.ContentLength = size
	req.Header.Set("Content-Type", contentType)
	req.Header.Set("x-upsert", "true")
	s.authorize(req)

	resp, err := s.http.Do(req)
	if err != nil {
		return fmt.Errorf("storage upload %s: %w", key, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 300 {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		return fmt.Errorf("storage upload %s: %s: %s", key, resp.Status, strings.TrimSpace(string(msg)))
	}
	return nil
}

// SignedURL returns a link to key that works for ttl, for showing a file
// to its owner without exposing the secret key.
func (s *Supabase) SignedURL(ctx context.Context, key string, ttl time.Duration) (string, error) {
	body, _ := json.Marshal(map[string]int{"expiresIn": int(ttl.Seconds())})
	signURL := strings.Replace(s.objectURL(key), "/storage/v1/object/", "/storage/v1/object/sign/", 1)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, signURL, bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	s.authorize(req)

	resp, err := s.http.Do(req)
	if err != nil {
		return "", fmt.Errorf("storage sign %s: %w", key, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		return "", fmt.Errorf("storage sign %s: %s: %s", key, resp.Status, strings.TrimSpace(string(msg)))
	}
	var out struct {
		SignedURL string `json:"signedURL"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&out); err != nil || out.SignedURL == "" {
		return "", fmt.Errorf("storage sign %s: unexpected response", key)
	}
	// The API answers with a path relative to /storage/v1.
	return s.baseURL + "/storage/v1" + out.SignedURL, nil
}

func (s *Supabase) objectURL(key string) string {
	parts := strings.Split(key, "/")
	for i, p := range parts {
		parts[i] = url.PathEscape(p)
	}
	return fmt.Sprintf("%s/storage/v1/object/%s/%s", s.baseURL, url.PathEscape(s.bucket), strings.Join(parts, "/"))
}

// authorize adds the key. New-style keys (sb_secret_...) go in the apikey
// header only: they aren't JWTs, so they must not be sent as a Bearer token.
// Legacy service_role keys are JWTs and go in both.
func (s *Supabase) authorize(req *http.Request) {
	req.Header.Set("apikey", s.key)
	if !strings.HasPrefix(s.key, "sb_") {
		req.Header.Set("Authorization", "Bearer "+s.key)
	}
}
