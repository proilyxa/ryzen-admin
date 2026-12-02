package web_test

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"ryzen-admin/internal/core"
	"ryzen-admin/internal/cpufreq"
	"ryzen-admin/internal/ryzenadj"
	"ryzen-admin/internal/store"
	"ryzen-admin/internal/web"
)

func freqServer(t *testing.T, fs cpufreq.FS) *httptest.Server {
	t.Helper()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	svc := core.New(ryzenadj.NewSerialized(ryzenadj.NewFake(), time.Second), st, log, core.WithCPUFreq(cpufreq.New(fs)))
	srv := httptest.NewServer(web.New(svc, log))
	t.Cleanup(srv.Close)
	return srv
}

func TestFreqAPI(t *testing.T) {
	srv := freqServer(t, cpufreq.NewFake())

	code, m := call(t, srv, http.MethodGet, "/api/freq", "")
	if code != 200 || m["available"] != true || m["policies"] != 16.0 || m["maxMHz"] != 5137.904 || m["managed"] != false || m["profile"] != "performance" {
		t.Fatalf("GET /api/freq = %d %v", code, m)
	}
	if ps, _ := m["profiles"].([]any); len(ps) != 4 {
		t.Fatalf("profiles = %v", m["profiles"])
	}

	code, m = call(t, srv, http.MethodPut, "/api/freq", `{"maxMHz":3000,"boost":false,"profile":"balance"}`)
	if code != 200 || m["managed"] != true || m["ceilingMHz"] != 3000.0 || m["profile"] != "balance" || m["boost"] != false {
		t.Fatalf("PUT /api/freq = %d %v", code, m)
	}
	if s, _ := m["setting"].(map[string]any); s["maxMHz"] != 3000.0 || s["profile"] != "balance" {
		t.Fatalf("setting = %v", m["setting"])
	}

	code, m = call(t, srv, http.MethodPut, "/api/freq", `{"maxMHz":100}`)
	if code != 400 || errCode(m) != "validation" {
		t.Fatalf("out of range = %d %v", code, m)
	}

	code, m = call(t, srv, http.MethodPost, "/api/freq/reset", `{}`)
	if code != 200 || m["managed"] != false || m["ceilingMHz"] != 5137.904 || m["profile"] != "performance" || m["boost"] != true {
		t.Fatalf("reset = %d %v", code, m)
	}

	req, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/freq/reset", nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnsupportedMediaType {
		t.Fatalf("reset without JSON = %d, want 415", resp.StatusCode)
	}
}

func TestFreqAPIUnavailable(t *testing.T) {
	srv := freqServer(t, cpufreq.DirFS(t.TempDir()))
	code, m := call(t, srv, http.MethodGet, "/api/freq", "")
	if code != 200 || m["available"] != false {
		t.Fatalf("GET = %d %v", code, m)
	}
	code, m = call(t, srv, http.MethodPut, "/api/freq", `{"boost":true}`)
	if code != 409 || errCode(m) != "freq_unavailable" {
		t.Fatalf("PUT = %d %v", code, m)
	}
	code, m = call(t, srv, http.MethodPost, "/api/freq/reset", `{}`)
	if code != 409 || errCode(m) != "freq_unavailable" {
		t.Fatalf("reset = %d %v", code, m)
	}
}

// {} clears the preset's freq field; a missing field leaves it unchanged.
func TestPresetFreqField(t *testing.T) {
	srv := freqServer(t, cpufreq.NewFake())
	code, m := call(t, srv, http.MethodPost, "/api/presets", `{"name":"Тихо","set":{"values":{"stapm-limit":15}},"freq":{"profile":"saving","boost":false}}`)
	if code != 201 {
		t.Fatalf("create = %d %v", code, m)
	}
	id, _ := m["id"].(string)
	if f, _ := m["freq"].(map[string]any); f["profile"] != "saving" || f["boost"] != false {
		t.Fatalf("freq = %v", m["freq"])
	}

	code, m = call(t, srv, http.MethodPut, "/api/presets/"+id, `{"freq":{"maxMHz":50}}`)
	if code != 400 || errCode(m) != "validation" {
		t.Fatalf("bad freq = %d %v", code, m)
	}
	code, m = call(t, srv, http.MethodPut, "/api/presets/"+id, `{"name":"Тише"}`)
	if f, _ := m["freq"].(map[string]any); code != 200 || f["profile"] != "saving" {
		t.Fatalf("rename kept freq? %d %v", code, m)
	}

	code, m = call(t, srv, http.MethodPost, "/api/apply", `{"presetId":"`+id+`"}`)
	if code != 200 {
		t.Fatalf("apply = %d %v", code, m)
	}
	_, f := call(t, srv, http.MethodGet, "/api/freq", "")
	if f["profile"] != "saving" || f["boost"] != false {
		t.Fatalf("freq after preset = %v", f)
	}

	code, m = call(t, srv, http.MethodPut, "/api/presets/"+id, `{"freq":{}}`)
	if _, has := m["freq"]; code != 200 || has {
		t.Fatalf("clear freq = %d %v", code, m)
	}
}
