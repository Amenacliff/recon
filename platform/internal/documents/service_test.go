package documents

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"testing"
	"time"
)

// Minimal valid file headers for type detection.
var (
	pdfBytes  = []byte("%PDF-1.7\n1 0 obj\n<< /Type /Catalog >>\nendobj\n%%EOF\n")
	pngBytes  = append([]byte("\x89PNG\r\n\x1a\n"), make([]byte, 32)...)
	jpegBytes = append([]byte{0xFF, 0xD8, 0xFF, 0xE0, 0x00, 0x10, 'J', 'F', 'I', 'F', 0x00}, make([]byte, 32)...)
	heicBytes = append([]byte{0x00, 0x00, 0x00, 0x18, 'f', 't', 'y', 'p', 'h', 'e', 'i', 'c'}, make([]byte, 32)...)
)

func file(name string, content []byte) UploadFile {
	return UploadFile{Filename: name, Size: int64(len(content)), Content: bytes.NewReader(content)}
}

// --- fakes ---

type memStore struct {
	mu   sync.Mutex
	docs []Document
	jobs map[string]int // document id -> number of jobs

	extractions map[string]*Extraction
}

func newMemStore() *memStore {
	return &memStore{jobs: map[string]int{}, extractions: map[string]*Extraction{}}
}

func (m *memStore) FindByHash(_ context.Context, userID, hash string) (Document, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, d := range m.docs {
		if d.UserID == userID && d.ContentHash == hash {
			return d, nil
		}
	}
	return Document{}, ErrNotFound
}

func (m *memStore) CreateWithJob(_ context.Context, n NewDocument) (Document, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, d := range m.docs {
		if d.UserID == n.UserID && d.ContentHash == n.ContentHash {
			return Document{}, ErrDuplicate
		}
	}
	d := Document{
		ID: fmt.Sprintf("00000000-0000-0000-0000-%012d", len(m.docs)+1), UserID: n.UserID,
		StorageKey: n.StorageKey, Filename: n.Filename, ContentType: n.ContentType,
		SizeBytes: n.SizeBytes, ContentHash: n.ContentHash, DocType: "unknown", Status: "uploaded",
		CreatedAt: time.Now(), UpdatedAt: time.Now(),
	}
	m.docs = append(m.docs, d)
	m.jobs[d.ID]++
	return d, nil
}

func (m *memStore) Get(_ context.Context, userID, id string) (Document, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, d := range m.docs {
		if d.ID == id && d.UserID == userID {
			return d, nil
		}
	}
	return Document{}, ErrNotFound
}

func (m *memStore) List(_ context.Context, userID string, limit int) ([]Document, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []Document{}
	for i := len(m.docs) - 1; i >= 0 && len(out) < limit; i-- {
		if m.docs[i].UserID == userID {
			out = append(out, m.docs[i])
		}
	}
	return out, nil
}

func (m *memStore) Extraction(_ context.Context, documentID string) (*Extraction, error) {
	return m.extractions[documentID], nil
}

type memStorage struct {
	mu      sync.Mutex
	objects map[string][]byte
	types   map[string]string
	fail    error
}

func newMemStorage() *memStorage {
	return &memStorage{objects: map[string][]byte{}, types: map[string]string{}}
}

func (m *memStorage) Upload(_ context.Context, key, contentType string, body io.Reader, size int64) error {
	if m.fail != nil {
		return m.fail
	}
	b, err := io.ReadAll(body)
	if err != nil {
		return err
	}
	if int64(len(b)) != size {
		return fmt.Errorf("size mismatch: read %d, declared %d", len(b), size)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.objects[key], m.types[key] = b, contentType
	return nil
}

func (m *memStorage) SignedURL(_ context.Context, key string, ttl time.Duration) (string, error) {
	if m.fail != nil {
		return "", m.fail
	}
	return fmt.Sprintf("https://storage.test/%s?ttl=%d", key, int(ttl.Seconds())), nil
}

// --- tests ---

func TestUploadStoresFileAndQueuesJob(t *testing.T) {
	store, objects := newMemStore(), newMemStorage()
	svc := NewService(store, objects)

	res, err := svc.Upload(context.Background(), "user-1", []UploadFile{file("C:\\scans\\march.pdf", pdfBytes)})
	if err != nil {
		t.Fatal(err)
	}
	if len(res) != 1 || res[0].Duplicate {
		t.Fatalf("results = %+v", res)
	}
	d := res[0].Document
	if d.Filename != "march.pdf" {
		t.Errorf("filename = %q, want client path stripped", d.Filename)
	}
	if d.ContentType != "application/pdf" || d.Status != "uploaded" {
		t.Errorf("doc = %+v", d)
	}
	wantKey := "user-1/" + d.ContentHash + ".pdf"
	if d.StorageKey != wantKey {
		t.Errorf("storage key = %q, want %q", d.StorageKey, wantKey)
	}
	if !bytes.Equal(objects.objects[wantKey], pdfBytes) {
		t.Error("stored bytes differ from upload (was the reader rewound after hashing?)")
	}
	if store.jobs[d.ID] != 1 {
		t.Errorf("jobs for document = %d, want 1", store.jobs[d.ID])
	}
}

func TestUploadDetectsTypeFromBytes(t *testing.T) {
	svc := NewService(newMemStore(), newMemStorage())
	ctx := context.Background()

	for name, tc := range map[string]struct {
		content []byte
		want    string
	}{
		"pdf":  {pdfBytes, "application/pdf"},
		"png":  {pngBytes, "image/png"},
		"jpeg": {jpegBytes, "image/jpeg"},
		"heic": {heicBytes, "image/heic"},
	} {
		t.Run(name, func(t *testing.T) {
			res, err := svc.Upload(ctx, "user-"+name, []UploadFile{file("misnamed.txt", tc.content)})
			if err != nil {
				t.Fatal(err)
			}
			if got := res[0].ContentType; got != tc.want {
				t.Errorf("content type = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestUploadRejectsBadFiles(t *testing.T) {
	ctx := context.Background()
	cases := map[string]struct {
		files []UploadFile
		code  string
	}{
		"exe renamed to pdf": {[]UploadFile{file("invoice.pdf", []byte("MZ\x90\x00 this is a windows binary"))}, "unsupported_type"},
		"plain text":         {[]UploadFile{file("notes.txt", []byte("hello"))}, "unsupported_type"},
		"empty":              {[]UploadFile{file("empty.pdf", nil)}, "empty_file"},
		"too large":          {[]UploadFile{{Filename: "big.pdf", Size: MaxFileBytes + 1, Content: bytes.NewReader(pdfBytes)}}, "file_too_large"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := NewService(newMemStore(), newMemStorage()).Upload(ctx, "user-1", tc.files)
			var fErr *FileError
			if !errors.As(err, &fErr) || fErr.Code != tc.code {
				t.Fatalf("err = %v, want FileError %s", err, tc.code)
			}
		})
	}
}

func TestOneBadFileRejectsWholeUpload(t *testing.T) {
	store, objects := newMemStore(), newMemStorage()
	_, err := NewService(store, objects).Upload(context.Background(), "user-1", []UploadFile{
		file("good.pdf", pdfBytes),
		file("bad.txt", []byte("not a document")),
	})
	var fErr *FileError
	if !errors.As(err, &fErr) {
		t.Fatalf("err = %v, want FileError", err)
	}
	if len(objects.objects) != 0 || len(store.docs) != 0 {
		t.Fatalf("stored %d files and %d docs, want nothing", len(objects.objects), len(store.docs))
	}
}

func TestUploadLimits(t *testing.T) {
	svc := NewService(newMemStore(), newMemStorage())
	ctx := context.Background()

	if _, err := svc.Upload(ctx, "user-1", nil); !errors.Is(err, ErrNoFiles) {
		t.Errorf("no files: err = %v", err)
	}
	many := make([]UploadFile, MaxFilesPerUpload+1)
	for i := range many {
		many[i] = file(fmt.Sprintf("f%d.pdf", i), pdfBytes)
	}
	if _, err := svc.Upload(ctx, "user-1", many); !errors.Is(err, errTooManyFiles) {
		t.Errorf("too many files: err = %v", err)
	}
}

func TestDuplicateUpload(t *testing.T) {
	store, objects := newMemStore(), newMemStorage()
	svc := NewService(store, objects)
	ctx := context.Background()

	first, err := svc.Upload(ctx, "user-1", []UploadFile{file("a.pdf", pdfBytes)})
	if err != nil {
		t.Fatal(err)
	}

	// Same bytes, different name, plus a repeat inside one request.
	again, err := svc.Upload(ctx, "user-1", []UploadFile{file("renamed.pdf", pdfBytes), file("again.pdf", pdfBytes)})
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range again {
		if !r.Duplicate || r.ID != first[0].ID {
			t.Errorf("result %+v, want duplicate of %s", r, first[0].ID)
		}
	}
	if len(store.docs) != 1 || store.jobs[first[0].ID] != 1 {
		t.Errorf("docs = %d, jobs = %d; want 1 and 1", len(store.docs), store.jobs[first[0].ID])
	}

	// Another user uploading the same file gets their own document.
	other, err := svc.Upload(ctx, "user-2", []UploadFile{file("a.pdf", pdfBytes)})
	if err != nil || other[0].Duplicate {
		t.Fatalf("other user: %+v, %v", other, err)
	}
}

func TestStorageFailureCreatesNoDocument(t *testing.T) {
	store, objects := newMemStore(), newMemStorage()
	objects.fail = errors.New("storage down")

	_, err := NewService(store, objects).Upload(context.Background(), "user-1", []UploadFile{file("a.pdf", pdfBytes)})
	if err == nil || !strings.Contains(err.Error(), "storage down") {
		t.Fatalf("err = %v, want storage error", err)
	}
	if len(store.docs) != 0 {
		t.Fatal("document created although the file never reached storage")
	}
}

func TestGetIsScopedToOwner(t *testing.T) {
	svc := NewService(newMemStore(), newMemStorage())
	ctx := context.Background()
	res, err := svc.Upload(ctx, "user-1", []UploadFile{file("a.pdf", pdfBytes)})
	if err != nil {
		t.Fatal(err)
	}

	if _, err := svc.Get(ctx, "user-1", res[0].ID); err != nil {
		t.Errorf("owner: %v", err)
	}
	if _, err := svc.Get(ctx, "user-2", res[0].ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("other user: err = %v, want ErrNotFound", err)
	}
	if _, err := svc.Get(ctx, "user-1", "not-a-uuid"); !errors.Is(err, ErrNotFound) {
		t.Errorf("malformed id: err = %v, want ErrNotFound", err)
	}
}
