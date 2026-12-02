package web

import (
	"net/http"

	"ryzen-admin/internal/core"
	"ryzen-admin/internal/fan"
)

// /api/fan and /api/fan/mode address the first connected fan, for the single-fan frontend.

const (
	codeFanUnavailable = "fan_unavailable"
	codeFanWrite       = "fan_write"
)

func (h *handler) fansState(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, h.svc.Fans())
}

func (h *handler) setFansMode(w http.ResponseWriter, r *http.Request) {
	var req core.FanModeRequest
	if !decode(w, r, &req) {
		return
	}
	out, err := h.svc.SetFanMode(r.Context(), r.PathValue("id"), req)
	if err != nil {
		h.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// renameFan: an empty name means the default.
func (h *handler) renameFan(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name string `json:"name"`
	}
	if !decode(w, r, &req) {
		return
	}
	out, err := h.svc.RenameFan(r.PathValue("id"), req.Name)
	if err != nil {
		h.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (h *handler) fanState(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, h.svc.Fan())
}

func (h *handler) setFanMode(w http.ResponseWriter, r *http.Request) {
	var req core.FanModeRequest
	if !decode(w, r, &req) {
		return
	}
	out, err := h.svc.SetCompatFanMode(r.Context(), req)
	if err != nil {
		h.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (h *handler) listFanPresets(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, h.svc.FanPresets())
}

// fanPresetRequest: fan is used only on create; sending mode replaces all parameters.
type fanPresetRequest struct {
	Name  *string `json:"name"`
	FanID string  `json:"fanId"`
	fan.Config
}

func (h *handler) createFanPreset(w http.ResponseWriter, r *http.Request) {
	var req fanPresetRequest
	if !decode(w, r, &req) {
		return
	}
	name := ""
	if req.Name != nil {
		name = *req.Name
	}
	p, err := h.svc.CreateFanPreset(name, req.FanID, req.Config)
	if err != nil {
		h.fail(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, p)
}

func (h *handler) updateFanPreset(w http.ResponseWriter, r *http.Request) {
	var req fanPresetRequest
	if !decode(w, r, &req) {
		return
	}
	var cfg *fan.Config
	if req.Mode != "" {
		cfg = &req.Config
	}
	p, err := h.svc.UpdateFanPreset(r.Context(), r.PathValue("id"), req.Name, cfg)
	if err != nil {
		h.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, p)
}

func (h *handler) deleteFanPreset(w http.ResponseWriter, r *http.Request) {
	if err := h.svc.DeleteFanPreset(r.PathValue("id")); err != nil {
		h.fail(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
