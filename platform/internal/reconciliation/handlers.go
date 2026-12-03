package reconciliation

import (
	"errors"
	"io"
	"log/slog"
	"net/http"

	"github.com/Amenacliff/recon/platform/internal/auth"
	"github.com/Amenacliff/recon/platform/internal/httpx"
)

type Handler struct {
	svc *Service
}

func NewHandler(svc *Service) *Handler { return &Handler{svc: svc} }

// Register adds the review routes to mux, all behind requireAuth.
func (h *Handler) Register(mux *http.ServeMux, requireAuth func(http.Handler) http.Handler) {
	route := func(pattern string, fn http.HandlerFunc) { mux.Handle(pattern, requireAuth(fn)) }
	route("GET /v1/reconciliation", h.view)
	route("POST /v1/reconciliation/confirm", h.confirm)
	route("POST /v1/reconciliation/lines/{id}/reject", h.reject)
	route("POST /v1/reconciliation/lines/{id}/match", h.match)
	route("POST /v1/reconciliation/lines/{id}/reset", h.reset)
	route("POST /v1/reconciliation/flags/{id}/dismiss", h.dismissFlag)
	route("POST /v1/reconciliation/flags/{id}/reopen", h.reopenFlag)
}

func userID(r *http.Request) string {
	user, _ := auth.UserFromContext(r.Context())
	return user.ID
}

func (h *Handler) view(w http.ResponseWriter, r *http.Request) {
	var needsReview bool
	switch r.URL.Query().Get("status") {
	case "", "all":
	case "needs_review":
		needsReview = true
	default:
		httpx.WriteError(w, http.StatusBadRequest, "invalid_status", `status must be "all" or "needs_review"`)
		return
	}
	v, err := h.svc.View(r.Context(), userID(r), needsReview)
	if err != nil {
		writeError(w, r, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, v)
}

func (h *Handler) confirm(w http.ResponseWriter, r *http.Request) {
	var body struct {
		MatchIDs []string `json:"match_ids"`
	}
	if !decode(w, r, &body) {
		return
	}
	n, err := h.svc.Confirm(r.Context(), userID(r), body.MatchIDs)
	if err != nil {
		writeError(w, r, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"confirmed_lines": n})
}

func (h *Handler) reject(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Note string `json:"note"`
	}
	if !decodeOptional(w, r, &body) {
		return
	}
	if err := h.svc.Reject(r.Context(), userID(r), r.PathValue("id"), body.Note); err != nil {
		writeError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) match(w http.ResponseWriter, r *http.Request) {
	var body ManualMatch
	if !decode(w, r, &body) {
		return
	}
	if err := h.svc.Match(r.Context(), userID(r), r.PathValue("id"), body); err != nil {
		writeError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) reset(w http.ResponseWriter, r *http.Request) {
	if err := h.svc.Reset(r.Context(), userID(r), r.PathValue("id")); err != nil {
		writeError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) dismissFlag(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Note string `json:"note"`
	}
	if !decodeOptional(w, r, &body) {
		return
	}
	if err := h.svc.DismissFlag(r.Context(), userID(r), r.PathValue("id"), body.Note); err != nil {
		writeError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) reopenFlag(w http.ResponseWriter, r *http.Request) {
	if err := h.svc.ReopenFlag(r.Context(), userID(r), r.PathValue("id")); err != nil {
		writeError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func decode(w http.ResponseWriter, r *http.Request, dst any) bool {
	if err := httpx.DecodeJSON(w, r, dst); err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "invalid_json", "request body must be valid JSON: "+err.Error())
		return false
	}
	return true
}

// decodeOptional is decode for bodies that may be left out entirely (also
// when sent chunked, without a Content-Length).
func decodeOptional(w http.ResponseWriter, r *http.Request, dst any) bool {
	err := httpx.DecodeJSON(w, r, dst)
	if err == nil || errors.Is(err, io.EOF) {
		return true
	}
	httpx.WriteError(w, http.StatusBadRequest, "invalid_json", "request body must be valid JSON: "+err.Error())
	return false
}

func writeError(w http.ResponseWriter, r *http.Request, err error) {
	var inv *InvalidError
	switch {
	case errors.As(err, &inv):
		httpx.WriteError(w, http.StatusUnprocessableEntity, "invalid_request", inv.Msg)
	case errors.Is(err, ErrNotFound):
		httpx.WriteError(w, http.StatusNotFound, "not_found", "not found")
	case errors.Is(err, ErrMatchesChanged):
		httpx.WriteError(w, http.StatusConflict, "matches_changed", err.Error())
	case errors.Is(err, ErrNothingProposed):
		httpx.WriteError(w, http.StatusConflict, "nothing_proposed", err.Error())
	case errors.Is(err, ErrAlreadyConfirmed):
		httpx.WriteError(w, http.StatusConflict, "already_confirmed", err.Error())
	default:
		slog.Error("reconciliation request failed", "path", r.URL.Path, "err", err)
		httpx.WriteError(w, http.StatusInternalServerError, "internal_error", "something went wrong")
	}
}
