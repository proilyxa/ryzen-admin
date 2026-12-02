package web

import (
	"net/http"

	"ryzen-admin/internal/cpufreq"
)

const (
	codeFreqUnavailable = "freq_unavailable"
	codeFreqWrite       = "freq_write"
)

func (h *handler) freqState(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, h.svc.Freq())
}

func (h *handler) applyFreq(w http.ResponseWriter, r *http.Request) {
	var req cpufreq.Setting
	if !decode(w, r, &req) {
		return
	}
	out, err := h.svc.ApplyFreq(req)
	if err != nil {
		h.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (h *handler) resetFreq(w http.ResponseWriter, r *http.Request) {
	out, err := h.svc.ResetFreq()
	if err != nil {
		h.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}
