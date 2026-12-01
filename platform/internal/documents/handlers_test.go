package documents

import (
	"bytes"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Amenacliff/recon/platform/internal/auth"
)

// fakeAuth stands in for auth.RequireAuth: a request with header
// X-Test-User is that user; anything else is a 401.
func fakeAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := r.Header.Get("X-Test-User")
		if id == "" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		next.ServeHTTP(w, r.WithContext(auth.ContextWithUser(r.Context(), auth.User{ID: id})))
	})
}

func newTestMux() *http.ServeMux {
	mux := http.NewServeMux()
	NewHandler(NewService(newMemStore(), newMemStorage())).Register(mux, fakeAuth)
	return mux
}

type part struct {
	name    string
	content []byte
}

func multipartBody(t *testing.T, field string, parts ...part) (*bytes.Buffer, string) {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	for _, p := range parts {
		w, err := mw.CreateFormFile(field, p.name)
		if err != nil {
			t.Fatal(err)
		}
		w.Write(p.content)
	}
	mw.Close()
	return &buf, mw.FormDataContentType()
}

func send(mux http.Handler, method, path, user string, body *bytes.Buffer, contentType string) *httptest.ResponseRecorder {
	if body == nil {
		body = &bytes.Buffer{}
	}
	req := httptest.NewRequest(method, path, body)
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	if user != "" {
		req.Header.Set("X-Test-User", user)
	}
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec
}

func TestHTTPUploadListGet(t *testing.T) {
	mux := newTestMux()

	body, ct := multipartBody(t, "files", part{"march.pdf", pdfBytes}, part{"receipt.png", pngBytes})
	rec := send(mux, "POST", "/v1/documents", "user-1", body, ct)
	if rec.Code != http.StatusCreated {
		t.Fatalf("upload = %d %s", rec.Code, rec.Body)
	}
	var up struct{ Documents []UploadResult }
	if err := json.Unmarshal(rec.Body.Bytes(), &up); err != nil || len(up.Documents) != 2 {
		t.Fatalf("upload body %s: %v", rec.Body, err)
	}
	if bytes.Contains(rec.Body.Bytes(), []byte("storage_key")) || bytes.Contains(rec.Body.Bytes(), []byte("user-1")) {
		t.Errorf("response leaks internal fields: %s", rec.Body)
	}

	rec = send(mux, "GET", "/v1/documents", "user-1", nil, "")
	var list struct{ Documents []Document }
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil || len(list.Documents) != 2 {
		t.Fatalf("list = %d %s", rec.Code, rec.Body)
	}

	id := up.Documents[0].ID
	if rec = send(mux, "GET", "/v1/documents/"+id, "user-1", nil, ""); rec.Code != http.StatusOK {
		t.Errorf("get own = %d", rec.Code)
	}
	if rec = send(mux, "GET", "/v1/documents/"+id, "user-2", nil, ""); rec.Code != http.StatusNotFound {
		t.Errorf("get someone else's = %d, want 404", rec.Code)
	}
}

func TestHTTPUploadErrors(t *testing.T) {
	mux := newTestMux()

	if rec := send(mux, "POST", "/v1/documents", "", nil, ""); rec.Code != http.StatusUnauthorized {
		t.Errorf("no auth = %d", rec.Code)
	}

	rec := send(mux, "POST", "/v1/documents", "user-1", bytes.NewBufferString(`{"json":true}`), "application/json")
	if rec.Code != http.StatusBadRequest {
		t.Errorf("not multipart = %d %s", rec.Code, rec.Body)
	}

	body, ct := multipartBody(t, "wrong_field", part{"a.pdf", pdfBytes})
	if rec = send(mux, "POST", "/v1/documents", "user-1", body, ct); rec.Code != http.StatusBadRequest {
		t.Errorf("wrong field = %d %s", rec.Code, rec.Body)
	}

	body, ct = multipartBody(t, "files", part{"virus.pdf", []byte("MZ\x90\x00 binary")})
	if rec = send(mux, "POST", "/v1/documents", "user-1", body, ct); rec.Code != http.StatusUnsupportedMediaType {
		t.Errorf("unsupported type = %d %s", rec.Code, rec.Body)
	}
}
