package documents

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"time"
)

const (
	MaxFileBytes      = 20 << 20 // 20 MB per file
	MaxFilesPerUpload = 10
)

// Allowed types, keyed by detected content type, with the extension used in
// the storage key.
var allowedTypes = map[string]string{
	"application/pdf": "pdf",
	"image/jpeg":      "jpg",
	"image/png":       "png",
	"image/heic":      "heic",
}

// UploadFile is one file from the request.
type UploadFile struct {
	Filename string
	Size     int64
	Content  io.ReadSeeker
}

// UploadResult is a stored document, and whether it already existed.
type UploadResult struct {
	Document
	Duplicate bool `json:"duplicate"`
}

// FileError rejects one file; the whole upload is refused.
type FileError struct {
	Filename string
	Code     string // file_too_large | unsupported_type | empty_file
	Message  string
}

func (e *FileError) Error() string { return e.Filename + ": " + e.Message }

type Service struct {
	store   Store
	storage ObjectStorage
	now     func() time.Time
}

func NewService(store Store, storage ObjectStorage) *Service {
	return &Service{store: store, storage: storage, now: time.Now}
}

type checkedFile struct {
	UploadFile
	contentType string
	ext         string
	hash        string
}

// Upload checks every file first and refuses the whole request if any is
// invalid. Then, for each file, it returns the existing document if the user
// already uploaded the same bytes, or stores the file and creates the
// document and its extract job.
func (s *Service) Upload(ctx context.Context, userID string, files []UploadFile) ([]UploadResult, error) {
	if len(files) == 0 {
		return nil, ErrNoFiles
	}
	if len(files) > MaxFilesPerUpload {
		return nil, fmt.Errorf("%w: at most %d files per upload", errTooManyFiles, MaxFilesPerUpload)
	}

	checked := make([]checkedFile, 0, len(files))
	for _, f := range files {
		c, err := check(f)
		if err != nil {
			return nil, err
		}
		checked = append(checked, c)
	}

	results := make([]UploadResult, 0, len(checked))
	for _, f := range checked {
		res, err := s.storeOne(ctx, userID, f)
		if err != nil {
			return nil, err
		}
		results = append(results, res)
	}
	return results, nil
}

var errTooManyFiles = errors.New("too many files")

func (s *Service) storeOne(ctx context.Context, userID string, f checkedFile) (UploadResult, error) {
	existing, err := s.store.FindByHash(ctx, userID, f.hash)
	if err == nil {
		return UploadResult{Document: existing, Duplicate: true}, nil
	}
	if !errors.Is(err, ErrNotFound) {
		return UploadResult{}, err
	}

	// Storage first, database second: a failure in between leaves a harmless
	// orphaned file, never a row pointing at a missing one.
	key := fmt.Sprintf("%s/%s.%s", userID, f.hash, f.ext)
	if _, err := f.Content.Seek(0, io.SeekStart); err != nil {
		return UploadResult{}, err
	}
	if err := s.storage.Upload(ctx, key, f.contentType, f.Content, f.Size); err != nil {
		return UploadResult{}, err
	}

	doc, err := s.store.CreateWithJob(ctx, NewDocument{
		UserID:      userID,
		StorageKey:  key,
		Filename:    cleanFilename(f.Filename),
		ContentType: f.contentType,
		SizeBytes:   f.Size,
		ContentHash: f.hash,
	})
	if errors.Is(err, ErrDuplicate) {
		// The same file arrived in a concurrent request and won the race.
		existing, err := s.store.FindByHash(ctx, userID, f.hash)
		return UploadResult{Document: existing, Duplicate: true}, err
	}
	return UploadResult{Document: doc}, err
}

func (s *Service) Get(ctx context.Context, userID, id string) (Document, error) {
	if !isUUID(id) {
		return Document{}, ErrNotFound
	}
	return s.store.Get(ctx, userID, id)
}

// fileURLTTL is how long a link to an original file works.
const fileURLTTL = 5 * time.Minute

// Detail returns one of the user's documents with its latest extraction.
func (s *Service) Detail(ctx context.Context, userID, id string) (Detail, error) {
	doc, err := s.Get(ctx, userID, id)
	if err != nil {
		return Detail{}, err
	}
	x, err := s.store.Extraction(ctx, doc.ID)
	return Detail{Document: doc, Extraction: x}, err
}

// FileURL returns a short-lived link to one of the user's original files.
func (s *Service) FileURL(ctx context.Context, userID, id string) (FileURL, error) {
	doc, err := s.Get(ctx, userID, id) // ownership check first
	if err != nil {
		return FileURL{}, err
	}
	expires := s.now().Add(fileURLTTL)
	url, err := s.storage.SignedURL(ctx, doc.StorageKey, fileURLTTL)
	if err != nil {
		return FileURL{}, err
	}
	return FileURL{URL: url, ExpiresAt: expires.UTC()}, nil
}

func (s *Service) List(ctx context.Context, userID string, limit int) ([]Document, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	return s.store.List(ctx, userID, limit)
}

// check validates one file and computes its type and SHA-256.
func check(f UploadFile) (checkedFile, error) {
	name := cleanFilename(f.Filename)
	if f.Size > MaxFileBytes {
		return checkedFile{}, &FileError{name, "file_too_large", fmt.Sprintf("is larger than %d MB", MaxFileBytes>>20)}
	}
	if f.Size == 0 {
		return checkedFile{}, &FileError{name, "empty_file", "is empty"}
	}

	head := make([]byte, 512)
	n, err := io.ReadFull(f.Content, head)
	if err != nil && !errors.Is(err, io.ErrUnexpectedEOF) {
		return checkedFile{}, err
	}
	contentType := detectType(head[:n])
	ext, ok := allowedTypes[contentType]
	if !ok {
		return checkedFile{}, &FileError{name, "unsupported_type", "must be a PDF, JPEG, PNG or HEIC file"}
	}

	if _, err := f.Content.Seek(0, io.SeekStart); err != nil {
		return checkedFile{}, err
	}
	h := sha256.New()
	if _, err := io.Copy(h, f.Content); err != nil {
		return checkedFile{}, err
	}

	return checkedFile{UploadFile: f, contentType: contentType, ext: ext, hash: hex.EncodeToString(h.Sum(nil))}, nil
}

// detectType identifies a file from its first bytes. The filename and the
// client's Content-Type header are never trusted.
func detectType(head []byte) string {
	// HEIC (iPhone photos): an ISO-BMFF "ftyp" box with a HEIF brand.
	// http.DetectContentType doesn't know it.
	if len(head) >= 12 && string(head[4:8]) == "ftyp" {
		switch string(head[8:12]) {
		case "heic", "heix", "hevc", "heim", "heis", "mif1", "msf1":
			return "image/heic"
		}
	}
	ct := http.DetectContentType(head)
	if i := strings.IndexByte(ct, ';'); i >= 0 {
		ct = ct[:i]
	}
	return ct
}

// cleanFilename keeps just the base name, without any client-side path.
func cleanFilename(name string) string {
	name = filepath.Base(strings.ReplaceAll(name, "\\", "/"))
	name = strings.TrimSpace(name)
	if name == "" || name == "." || name == "/" {
		return "upload"
	}
	if len(name) > 255 {
		name = name[:255]
	}
	return name
}

func isUUID(s string) bool {
	if len(s) != 36 {
		return false
	}
	for i, c := range []byte(s) {
		switch i {
		case 8, 13, 18, 23:
			if c != '-' {
				return false
			}
		default:
			if !strings.ContainsRune("0123456789abcdefABCDEF", rune(c)) {
				return false
			}
		}
	}
	return true
}
