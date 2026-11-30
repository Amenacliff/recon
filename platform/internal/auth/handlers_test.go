package auth

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func newTestMux(t *testing.T) (*http.ServeMux, *captureMailer) {
	t.Helper()
	svc, _, mailer := newTestService(t)
	mux := http.NewServeMux()
	NewHandler(svc).Register(mux)
	return mux, mailer
}

func do(t *testing.T, mux http.Handler, method, path, body, token string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec
}

func errorCode(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	var body struct {
		Error struct{ Code string } `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode error body %q: %v", rec.Body.String(), err)
	}
	return body.Error.Code
}

func TestHTTPAuthFlow(t *testing.T) {
	mux, mailer := newTestMux(t)

	// Sign up.
	rec := do(t, mux, "POST", "/v1/auth/signup", `{"email":"ann@example.com","password":"correct-horse","name":"Ann"}`, "")
	if rec.Code != http.StatusCreated {
		t.Fatalf("signup status = %d, body %s", rec.Code, rec.Body)
	}
	var auth struct {
		User  User   `json:"user"`
		Token string `json:"token"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &auth); err != nil || auth.Token == "" {
		t.Fatalf("signup body %s: %v", rec.Body, err)
	}
	if strings.Contains(rec.Body.String(), "password") {
		t.Fatalf("signup response leaks password data: %s", rec.Body)
	}

	// Duplicate sign-up.
	rec = do(t, mux, "POST", "/v1/auth/signup", `{"email":"ann@example.com","password":"correct-horse"}`, "")
	if rec.Code != http.StatusConflict || errorCode(t, rec) != "email_taken" {
		t.Fatalf("duplicate signup = %d %s", rec.Code, rec.Body)
	}

	// /v1/me needs a token.
	if rec = do(t, mux, "GET", "/v1/me", "", ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("me without token = %d", rec.Code)
	}
	if rec = do(t, mux, "GET", "/v1/me", "", auth.Token); rec.Code != http.StatusOK {
		t.Fatalf("me with token = %d %s", rec.Code, rec.Body)
	}

	// Wrong password.
	rec = do(t, mux, "POST", "/v1/auth/login", `{"email":"ann@example.com","password":"nope-nope"}`, "")
	if rec.Code != http.StatusUnauthorized || errorCode(t, rec) != "invalid_credentials" {
		t.Fatalf("bad login = %d %s", rec.Code, rec.Body)
	}

	// Forgot password: same answer for known and unknown emails.
	for _, email := range []string{"ann@example.com", "nobody@example.com"} {
		rec = do(t, mux, "POST", "/v1/auth/forgot-password", `{"email":"`+email+`"}`, "")
		if rec.Code != http.StatusAccepted {
			t.Fatalf("forgot %s = %d %s", email, rec.Code, rec.Body)
		}
	}

	// Reset, then log in with the new password.
	token := mailer.tokenFor("ann@example.com")
	rec = do(t, mux, "POST", "/v1/auth/reset-password", `{"token":"`+token+`","new_password":"brand-new-pass"}`, "")
	if rec.Code != http.StatusNoContent {
		t.Fatalf("reset = %d %s", rec.Code, rec.Body)
	}
	if rec = do(t, mux, "GET", "/v1/me", "", auth.Token); rec.Code != http.StatusUnauthorized {
		t.Fatalf("old session after reset = %d, want 401", rec.Code)
	}
	rec = do(t, mux, "POST", "/v1/auth/login", `{"email":"ann@example.com","password":"brand-new-pass"}`, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("login with new password = %d %s", rec.Code, rec.Body)
	}
}

func TestHTTPBadInput(t *testing.T) {
	mux, _ := newTestMux(t)

	rec := do(t, mux, "POST", "/v1/auth/signup", `{not json`, "")
	if rec.Code != http.StatusBadRequest || errorCode(t, rec) != "invalid_json" {
		t.Fatalf("bad json = %d %s", rec.Code, rec.Body)
	}

	rec = do(t, mux, "POST", "/v1/auth/signup", `{"email":"ann@example.com","password":"x"}`, "")
	if rec.Code != http.StatusBadRequest || errorCode(t, rec) != "validation_error" {
		t.Fatalf("short password = %d %s", rec.Code, rec.Body)
	}

	rec = do(t, mux, "POST", "/v1/auth/reset-password", `{"token":"bogus","new_password":"long-enough"}`, "")
	if rec.Code != http.StatusBadRequest || errorCode(t, rec) != "invalid_token" {
		t.Fatalf("bogus reset token = %d %s", rec.Code, rec.Body)
	}
}
