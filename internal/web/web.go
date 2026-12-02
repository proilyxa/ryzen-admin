// Package web holds the HTTP routes and the embedded frontend; logic lives in core.
package web

import (
	"embed"
	"encoding/json"
	"errors"
	"io/fs"
	"log/slog"
	"math"
	"mime"
	"net/http"
	"strconv"
	"strings"

	"ryzen-admin/internal/bench"
	"ryzen-admin/internal/core"
	"ryzen-admin/internal/cpufreq"
	"ryzen-admin/internal/limits"
	"ryzen-admin/internal/store"
)

// Only the stub dist/index.html is in git, so Go builds and tests work without node;
// `npm --prefix web run build` writes the real frontend to dist/app.
//
//go:embed all:dist
var distFS embed.FS

func frontend() fs.FS {
	if app, err := fs.Sub(distFS, "dist/app"); err == nil {
		if _, err := fs.Stat(app, "index.html"); err == nil {
			return app
		}
	}
	stub, err := fs.Sub(distFS, "dist")
	if err != nil {
		panic(err) // embed guarantees the directory exists
	}
	return stub
}

const maxBody = 64 << 10

const (
	codeBadRequest   = "bad_request"
	codeValidation   = "validation"
	codeNeedsConfirm = "needs_confirm"
	codeNotFound     = "not_found"
	codeBuiltin      = "builtin"
	codeNameTaken    = "name_taken"
	codeAdjuster     = "adjuster"
	codeInternal     = "internal"
	codeMediaType    = "unsupported_media_type"
	codeBenchRunning = "bench_running"
	codeNoStressNg   = "stress_ng_missing"
	codeNotVerified  = "not_verified"
	codeBadFile      = "bad_file"
	codeFactory      = "factory_unknown"
)

type apiError struct {
	Code   string              `json:"code"`
	Fields []limits.FieldError `json:"fields,omitempty"`
	Keys   []string            `json:"keys,omitempty"`
	// Warnings accompany needs_confirm for manual input.
	Warnings []limits.Warning `json:"warnings,omitempty"`
	Message  string           `json:"message,omitempty"`
}

type handler struct {
	svc *core.Service
	log *slog.Logger
}

func New(svc *core.Service, log *slog.Logger) http.Handler {
	if log == nil {
		log = slog.Default()
	}
	h := &handler{svc: svc, log: log}
	files := http.FileServerFS(frontend())

	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = w.Write([]byte("ok"))
	})
	mux.HandleFunc("GET /api/status", h.status)
	mux.HandleFunc("GET /api/defs", h.defs)
	mux.HandleFunc("POST /api/apply", h.apply)
	mux.HandleFunc("POST /api/release", h.release)
	mux.HandleFunc("GET /api/presets", h.listPresets)
	mux.HandleFunc("POST /api/presets", h.createPreset)
	mux.HandleFunc("PUT /api/presets/{id}", h.updatePreset)
	mux.HandleFunc("DELETE /api/presets/{id}", h.deletePreset)
	mux.HandleFunc("POST /api/presets/{id}/reset", h.resetPreset)
	mux.HandleFunc("GET /api/settings", h.getSettings)
	mux.HandleFunc("PUT /api/settings", h.putSettings)
	mux.HandleFunc("GET /api/firmware-caps", h.firmwareCaps)
	mux.HandleFunc("PUT /api/firmware-caps/{key}", h.setFirmwareCap)
	mux.HandleFunc("DELETE /api/firmware-caps/{key}", h.forgetFirmwareCap)
	mux.HandleFunc("GET /api/bench", h.benchState)
	mux.HandleFunc("POST /api/bench/start", h.benchStart)
	mux.HandleFunc("POST /api/bench/stop", h.benchStop)
	mux.HandleFunc("DELETE /api/bench/history", h.benchClearHistory)
	mux.HandleFunc("GET /api/undervolt", h.undervoltState)
	mux.HandleFunc("POST /api/undervolt/test", h.undervoltTest)
	mux.HandleFunc("POST /api/undervolt/save", h.undervoltSave)
	mux.HandleFunc("POST /api/undervolt/apply", h.undervoltApply)
	mux.HandleFunc("POST /api/undervolt/reset", h.undervoltReset)
	mux.HandleFunc("POST /api/undervolt/dismiss-crash", h.undervoltDismissCrash)
	mux.HandleFunc("POST /api/undervolt/reapply", h.undervoltReapply)
	mux.HandleFunc("POST /api/undervolt/presets", h.createUndervoltPreset)
	mux.HandleFunc("PUT /api/undervolt/presets/{id}", h.renameUndervoltPreset)
	mux.HandleFunc("DELETE /api/undervolt/presets/{id}", h.deleteUndervoltPreset)
	mux.HandleFunc("POST /api/undervolt/presets/{id}/apply", h.applyUndervoltPreset)
	mux.HandleFunc("GET /api/undervolt/presets/export", h.exportUndervoltPresets)
	mux.HandleFunc("POST /api/undervolt/presets/import", h.importUndervoltPresets)
	mux.HandleFunc("GET /api/fans", h.fansState)
	mux.HandleFunc("PUT /api/fans/{id}/mode", h.setFansMode)
	mux.HandleFunc("PUT /api/fans/{id}", h.renameFan)
	mux.HandleFunc("GET /api/fan", h.fanState)
	mux.HandleFunc("PUT /api/fan/mode", h.setFanMode)
	mux.HandleFunc("GET /api/fan/presets", h.listFanPresets)
	mux.HandleFunc("POST /api/fan/presets", h.createFanPreset)
	mux.HandleFunc("PUT /api/fan/presets/{id}", h.updateFanPreset)
	mux.HandleFunc("DELETE /api/fan/presets/{id}", h.deleteFanPreset)
	mux.HandleFunc("GET /api/freq", h.freqState)
	mux.HandleFunc("PUT /api/freq", h.applyFreq)
	mux.HandleFunc("POST /api/freq/reset", h.resetFreq)
	mux.HandleFunc("/api/", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, http.StatusNotFound, apiError{Code: codeNotFound})
	})
	mux.Handle("/", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		// Files under /assets/ have a hash in the name; everything else is revalidated.
		if strings.HasPrefix(r.URL.Path, "/assets/") {
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		} else {
			w.Header().Set("Cache-Control", "no-cache")
		}
		files.ServeHTTP(w, r)
	}))
	return requireJSON(mux)
}

// requireJSON is CSRF protection without a password (the panel lives on a LAN): without a
// CORS preflight a foreign page can send only text/plain, form-urlencoded or multipart, and
// preflights are never approved, so mutating /api/ requests must be application/json (415).
func requireJSON(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet, http.MethodHead, http.MethodOptions:
		default:
			if strings.HasPrefix(r.URL.Path, "/api/") {
				mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
				if err != nil || mt != "application/json" {
					writeError(w, http.StatusUnsupportedMediaType, apiError{Code: codeMediaType})
					return
				}
			}
		}
		next.ServeHTTP(w, r)
	})
}

func (h *handler) status(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, h.svc.Status(r.Context()))
}

// defsResponse is the only source the frontend builds forms and validation from.
type defsResponse struct {
	Defs          []limits.Def             `json:"defs"`
	UndervoltDefs []limits.Def             `json:"undervoltDefs"`
	Groups        []limits.Group           `json:"groups"`
	Ceiling       map[limits.Group]float64 `json:"ceiling"`
	Floor         map[limits.Group]float64 `json:"floor"`
	DefaultBounds limits.Bounds            `json:"defaultBounds"`
	NameMax       int                      `json:"nameMax"`
}

func (h *handler) defs(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, defsResponse{
		Defs:          limits.Defs,
		UndervoltDefs: limits.UndervoltDefs,
		Groups:        limits.Groups,
		Ceiling:       limits.HardCeiling,
		Floor:         limits.HardFloor,
		DefaultBounds: limits.DefaultBounds(),
		NameMax:       core.NameMax,
	})
}

func (h *handler) release(w http.ResponseWriter, r *http.Request) {
	if err := h.svc.Release(); err != nil {
		h.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, h.svc.Status(r.Context()))
}

type applyRequest struct {
	PresetID  string      `json:"presetId"`
	Manual    *limits.Set `json:"manual"`
	Confirmed bool        `json:"confirmed"`
}

func (h *handler) apply(w http.ResponseWriter, r *http.Request) {
	var req applyRequest
	if !decode(w, r, &req) {
		return
	}
	var (
		out core.ApplyOutcome
		err error
	)
	switch {
	case req.PresetID != "":
		out, err = h.svc.ApplyPreset(r.Context(), req.PresetID)
	case req.Manual != nil:
		// Ask only for values that would otherwise pass validation.
		bounds := h.svc.Settings().Bounds
		if len(limits.Validate(*req.Manual, bounds)) == 0 && !req.Confirmed {
			if ws := h.svc.Warnings(*req.Manual); len(ws) > 0 {
				keys := make([]string, len(ws))
				for i, wr := range ws {
					keys[i] = wr.Key
				}
				writeError(w, http.StatusConflict, apiError{Code: codeNeedsConfirm, Keys: keys, Warnings: ws})
				return
			}
		}
		out, err = h.svc.ApplyManual(r.Context(), *req.Manual)
	default:
		writeError(w, http.StatusBadRequest, apiError{Code: codeBadRequest})
		return
	}
	if err != nil {
		h.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (h *handler) listPresets(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, h.svc.Presets())
}

type presetRequest struct {
	Name *string     `json:"name"`
	Set  *limits.Set `json:"set"`
	// a missing field means unchanged, {} clears all
	Fans *map[string]store.FanChoice `json:"fans"`
	// a missing field means unchanged, {} clears it
	Freq *cpufreq.Setting `json:"freq"`
}

func (h *handler) createPreset(w http.ResponseWriter, r *http.Request) {
	var req presetRequest
	if !decode(w, r, &req) {
		return
	}
	var name string
	if req.Name != nil {
		name = *req.Name
	}
	var set limits.Set
	if req.Set != nil {
		set = *req.Set
	}
	var fans map[string]store.FanChoice
	if req.Fans != nil {
		fans = *req.Fans
	}
	p, err := h.svc.CreatePresetWith(name, set, fans, req.Freq)
	if err != nil {
		h.fail(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, p)
}

func (h *handler) updatePreset(w http.ResponseWriter, r *http.Request) {
	var req presetRequest
	if !decode(w, r, &req) {
		return
	}
	p, err := h.svc.UpdatePresetWith(r.PathValue("id"), req.Name, req.Set, req.Fans, req.Freq)
	if err != nil {
		h.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, p)
}

func (h *handler) deletePreset(w http.ResponseWriter, r *http.Request) {
	if err := h.svc.DeletePreset(r.PathValue("id")); err != nil {
		h.fail(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *handler) resetPreset(w http.ResponseWriter, r *http.Request) {
	p, err := h.svc.ResetPreset(r.PathValue("id"))
	if err != nil {
		h.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, p)
}

func (h *handler) getSettings(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, h.svc.Settings())
}

func (h *handler) putSettings(w http.ResponseWriter, r *http.Request) {
	// Fields an older frontend does not send stay as is; bound groups merge into the current
	// map.
	in := h.svc.Settings()
	if !decode(w, r, &in) {
		return
	}
	out, err := h.svc.UpdateSettings(in)
	if err != nil {
		h.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (h *handler) firmwareCaps(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, h.svc.FirmwareCaps())
}

func (h *handler) setFirmwareCap(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Value *float64 `json:"value"`
	}
	if !decode(w, r, &req) {
		return
	}
	v := math.NaN()
	if req.Value != nil {
		v = *req.Value
	}
	caps, err := h.svc.SetFirmwareCap(r.PathValue("key"), v)
	if err != nil {
		h.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, caps)
}

func (h *handler) forgetFirmwareCap(w http.ResponseWriter, r *http.Request) {
	caps, err := h.svc.ForgetFirmwareCap(r.PathValue("key"))
	if err != nil {
		h.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, caps)
}

func (h *handler) benchState(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, h.svc.BenchSnapshot(sinceParam(r)))
}

func (h *handler) benchStart(w http.ResponseWriter, r *http.Request) {
	var req bench.Request
	if !decode(w, r, &req) {
		return
	}
	run, err := h.svc.BenchStart(r.Context(), req)
	if err != nil {
		h.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, run)
}

// benchStop waits until the load is gone.
func (h *handler) benchStop(w http.ResponseWriter, r *http.Request) {
	h.svc.BenchStop()
	writeJSON(w, http.StatusOK, h.svc.BenchSnapshot(sinceParam(r)))
}

func (h *handler) benchClearHistory(w http.ResponseWriter, r *http.Request) {
	// ?seen=<id> is the newest summary the client has seen: later ones are not cleared.
	if err := h.svc.BenchClearHistory(r.URL.Query().Get("seen")); err != nil {
		h.fail(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func sinceParam(r *http.Request) int {
	n, err := strconv.Atoi(r.URL.Query().Get("since"))
	if err != nil || n < 0 {
		return 0
	}
	return n
}

func (h *handler) fail(w http.ResponseWriter, err error) {
	var ve *core.ValidationError
	var ae *core.AdjusterError
	var fe *core.FanWriteError
	var qe *core.FreqWriteError
	switch {
	case errors.As(err, &ve):
		writeError(w, http.StatusBadRequest, apiError{Code: codeValidation, Fields: ve.Fields})
	case errors.Is(err, core.ErrNotFound):
		writeError(w, http.StatusNotFound, apiError{Code: codeNotFound})
	case errors.Is(err, core.ErrBuiltin):
		writeError(w, http.StatusConflict, apiError{Code: codeBuiltin})
	case errors.Is(err, core.ErrNameTaken):
		writeError(w, http.StatusConflict, apiError{Code: codeNameTaken})
	case errors.Is(err, bench.ErrRunning):
		writeError(w, http.StatusConflict, apiError{Code: codeBenchRunning})
	case errors.Is(err, bench.ErrStressNgMissing):
		writeError(w, http.StatusBadRequest, apiError{Code: codeNoStressNg})
	case errors.Is(err, core.ErrNeedsConfirm):
		writeError(w, http.StatusConflict, apiError{Code: codeNeedsConfirm})
	case errors.Is(err, core.ErrFactoryUnknown):
		writeError(w, http.StatusConflict, apiError{Code: codeFactory})
	case errors.Is(err, core.ErrNotVerified):
		writeError(w, http.StatusConflict, apiError{Code: codeNotVerified})
	case errors.Is(err, core.ErrBadFile):
		writeError(w, http.StatusBadRequest, apiError{Code: codeBadFile, Message: err.Error()})
	case errors.Is(err, core.ErrFanUnavailable):
		writeError(w, http.StatusConflict, apiError{Code: codeFanUnavailable})
	case errors.As(err, &fe):
		writeError(w, http.StatusBadGateway, apiError{Code: codeFanWrite, Message: fe.Error()})
	case errors.Is(err, core.ErrFreqUnavailable):
		writeError(w, http.StatusConflict, apiError{Code: codeFreqUnavailable})
	case errors.As(err, &qe):
		writeError(w, http.StatusBadGateway, apiError{Code: codeFreqWrite, Message: qe.Error()})
	case errors.As(err, &ae):
		writeError(w, http.StatusBadGateway, apiError{Code: codeAdjuster, Message: ae.Error()})
	default:
		h.log.Error("request failed", "err", err)
		writeError(w, http.StatusInternalServerError, apiError{Code: codeInternal})
	}
}

func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, maxBody)
	if err := json.NewDecoder(r.Body).Decode(v); err != nil {
		writeError(w, http.StatusBadRequest, apiError{Code: codeBadRequest, Message: err.Error()})
		return false
	}
	return true
}

func writeError(w http.ResponseWriter, status int, e apiError) {
	writeJSON(w, status, map[string]apiError{"error": e})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
