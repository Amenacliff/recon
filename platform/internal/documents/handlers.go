package documents

import (
	"errors"
	"log/slog"
	"net/http"
	"strconv"

	"github.com/Amenacliff/recon/platform/internal/auth"
	"github.com/Amenacliff/recon/platform/internal/httpx"
)

const (
	maxRequestBytes = MaxFilesPerUpload*MaxFileBytes + 1<<20 // all files plus form overhead
	multipartMemory = 32 << 20                               // bigger uploads spill to temp files
	uploadFormField = "files"
)

type Handler struct {
	svc *Service
}

func NewHandler(svc *Service) *Handler { return &Handler{svc: svc} }

// Register adds the document routes to mux, all behind requireAuth.
func (h *Handler) Register(mux *http.ServeMux, requireAuth func(http.Handler) http.Handler) {
	mux.Handle("POST /v1/documents", requireAuth(http.HandlerFunc(h.upload)))
	mux.Handle("GET /v1/documents", requireAuth(http.HandlerFunc(h.list)))
	mux.Handle("GET /v1/documents/{id}", requireAuth(http.HandlerFunc(h.get)))
	mux.Handle("GET /v1/documents/{id}/file", requireAuth(http.HandlerFunc(h.file)))
}

func (h *Handler) upload(w http.ResponseWriter, r *http.Request) {
	user, _ := auth.UserFromContext(r.Context())

	r.Body = http.MaxBytesReader(w, r.Body, maxRequestBytes)
	if err := r.ParseMultipartForm(multipartMemory); err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			httpx.WriteError(w, http.StatusRequestEntityTooLarge, "request_too_large", "upload is too large")
			return
		}
		httpx.WriteError(w, http.StatusBadRequest, "invalid_multipart",
			`send files as multipart/form-data in the "files" field`)
		return
	}
	defer r.MultipartForm.RemoveAll()

	headers := r.MultipartForm.File[uploadFormField]
	files := make([]UploadFile, 0, len(headers))
	for _, fh := range headers {
		f, err := fh.Open()
		if err != nil {
			slog.Error("open uploaded file", "err", err)
			httpx.WriteError(w, http.StatusInternalServerError, "internal_error", "something went wrong")
			return
		}
		defer f.Close()
		files = append(files, UploadFile{Filename: fh.Filename, Size: fh.Size, Content: f})
	}

	results, err := h.svc.Upload(r.Context(), user.ID, files)
	if err != nil {
		writeError(w, r, err)
		return
	}
	httpx.WriteJSON(w, http.StatusCreated, map[string]any{"documents": results})
}

func (h *Handler) list(w http.ResponseWriter, r *http.Request) {
	user, _ := auth.UserFromContext(r.Context())
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))

	docs, err := h.svc.List(r.Context(), user.ID, limit)
	if err != nil {
		writeError(w, r, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"documents": docs})
}

func (h *Handler) get(w http.ResponseWriter, r *http.Request) {
	user, _ := auth.UserFromContext(r.Context())

	doc, err := h.svc.Detail(r.Context(), user.ID, r.PathValue("id"))
	if err != nil {
		writeError(w, r, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, doc)
}

func (h *Handler) file(w http.ResponseWriter, r *http.Request) {
	user, _ := auth.UserFromContext(r.Context())

	f, err := h.svc.FileURL(r.Context(), user.ID, r.PathValue("id"))
	if err != nil {
		writeError(w, r, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, f)
}

func writeError(w http.ResponseWriter, r *http.Request, err error) {
	var fErr *FileError
	switch {
	case errors.As(err, &fErr):
		status := http.StatusBadRequest
		switch fErr.Code {
		case "file_too_large":
			status = http.StatusRequestEntityTooLarge
		case "unsupported_type":
			status = http.StatusUnsupportedMediaType
		}
		httpx.WriteError(w, status, fErr.Code, fErr.Error())
	case errors.Is(err, ErrNoFiles):
		httpx.WriteError(w, http.StatusBadRequest, "no_files", `no files found in the "files" field`)
	case errors.Is(err, errTooManyFiles):
		httpx.WriteError(w, http.StatusBadRequest, "too_many_files", err.Error())
	case errors.Is(err, ErrNotFound):
		httpx.WriteError(w, http.StatusNotFound, "not_found", "document not found")
	default:
		slog.Error("documents request failed", "path", r.URL.Path, "err", err)
		httpx.WriteError(w, http.StatusInternalServerError, "internal_error", "something went wrong")
	}
}
