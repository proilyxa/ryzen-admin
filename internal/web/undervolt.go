package web

import (
	"io"
	"net/http"

	"ryzen-admin/internal/core"
	"ryzen-admin/internal/limits"
)

func (h *handler) undervoltState(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, h.svc.Undervolt())
}

func (h *handler) undervoltTest(w http.ResponseWriter, r *http.Request) {
	var req core.UndervoltTestRequest
	if !decode(w, r, &req) {
		return
	}
	out, err := h.svc.UndervoltTest(r.Context(), req)
	if err != nil {
		h.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// undervoltApply is "Apply and save" without a test; it needs confirmed.
func (h *handler) undervoltApply(w http.ResponseWriter, r *http.Request) {
	var req core.UndervoltApplyRequest
	if !decode(w, r, &req) {
		return
	}
	out, err := h.svc.UndervoltApply(r.Context(), req)
	if err != nil {
		h.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// Offset refusals go to the log; reconcile sends the saved offset anyway.
func (h *handler) undervoltSave(w http.ResponseWriter, r *http.Request) {
	out, err := h.svc.UndervoltSave(r.Context())
	if err != nil {
		h.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out.Undervolt)
}

func (h *handler) undervoltReset(w http.ResponseWriter, r *http.Request) {
	out, err := h.svc.UndervoltReset(r.Context())
	if err != nil {
		h.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// undervoltReapply resumes a saved offset suspended after a host crash at boot.
func (h *handler) undervoltReapply(w http.ResponseWriter, r *http.Request) {
	out, err := h.svc.UndervoltReapply(r.Context())
	if err != nil {
		h.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (h *handler) undervoltDismissCrash(w http.ResponseWriter, r *http.Request) {
	if err := h.svc.UndervoltDismissCrash(); err != nil {
		h.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, h.svc.Undervolt())
}

type undervoltPresetRequest struct {
	Name  string `json:"name"`
	CoAll *int   `json:"coAll"`
	CoGfx *int   `json:"coGfx"`
}

func (h *handler) createUndervoltPreset(w http.ResponseWriter, r *http.Request) {
	var req undervoltPresetRequest
	if !decode(w, r, &req) {
		return
	}
	p, err := h.svc.CreateUndervoltPreset(req.Name, limits.Undervolt{CoAll: req.CoAll, CoGfx: req.CoGfx})
	if err != nil {
		h.fail(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, p)
}

func (h *handler) renameUndervoltPreset(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name string `json:"name"`
	}
	if !decode(w, r, &req) {
		return
	}
	p, err := h.svc.RenameUndervoltPreset(r.PathValue("id"), req.Name)
	if err != nil {
		h.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, p)
}

func (h *handler) deleteUndervoltPreset(w http.ResponseWriter, r *http.Request) {
	if err := h.svc.DeleteUndervoltPreset(r.PathValue("id")); err != nil {
		h.fail(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// Untested presets and values that crashed the host (savedCrash) need confirmed.
func (h *handler) applyUndervoltPreset(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Confirmed bool `json:"confirmed"`
	}
	if !decode(w, r, &req) {
		return
	}
	out, err := h.svc.ApplyUndervoltPreset(r.Context(), r.PathValue("id"), req.Confirmed)
	if err != nil {
		h.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (h *handler) exportUndervoltPresets(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Disposition", `attachment; filename="ryzen-admin-undervolt.json"`)
	writeJSON(w, http.StatusOK, h.svc.ExportUndervoltPresets())
}

func (h *handler) importUndervoltPresets(w http.ResponseWriter, r *http.Request) {
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBody))
	if err != nil {
		writeError(w, http.StatusBadRequest, apiError{Code: codeBadFile, Message: err.Error()})
		return
	}
	n, err := h.svc.ImportUndervoltPresets(raw)
	if err != nil {
		h.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]int{"added": n})
}
