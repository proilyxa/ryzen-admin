package web_test

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"ryzen-admin/internal/core"
	"ryzen-admin/internal/fan"
	"ryzen-admin/internal/ryzenadj"
	"ryzen-admin/internal/store"
	"ryzen-admin/internal/web"
)

func fanServer(t *testing.T) (*httptest.Server, string) {
	t.Helper()
	root := t.TempDir()
	dir := filepath.Join(root, "hwmon6")
	_ = os.MkdirAll(dir, 0o755)
	for name, v := range map[string]string{
		"name": "it8613", "fan2_input": "860", "pwm2": "75", "pwm2_enable": "2",
		"pwm2_auto_start": "30", "pwm2_auto_slope": "24", "pwm2_auto_point1_temp": "30000",
		"pwm2_auto_point1_temp_hyst": "29000", "pwm2_auto_point2_temp": "40000",
		"pwm2_auto_point3_temp": "85000", "pwm2_auto_channels_temp": "3", "temp3_input": "45000",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(v+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	dev, err := fan.Discover(root)
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	adj := ryzenadj.NewSerialized(ryzenadj.NewFake(), time.Second)
	svc := core.New(adj, st, log, core.WithFan(dev, fan.Options{Interval: 10 * time.Millisecond}))
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { svc.Run(ctx); close(done) }()
	srv := httptest.NewServer(web.New(svc, log))
	t.Cleanup(func() { srv.Close(); cancel(); <-done })
	deadline := time.Now().Add(15 * time.Second)
	for st.Get().Fans["it8613:2"].BIOS == nil && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	return srv, dir
}

func TestStatusHasFan(t *testing.T) {
	srv, _ := fanServer(t)
	code, m := call(t, srv, "GET", "/api/status", "")
	f, _ := m["fan"].(map[string]any)
	if code != 200 || f["available"] != true || f["rpm"] != 860.0 || f["pct"] != nil || f["mode"] != "bios" || f["presetId"] != "" || f["source"] != "tctl" {
		t.Fatalf("status.fan = %d %v", code, f)
	}
	if _, ok := f["tempC"]; !ok {
		t.Error("status.fan has no tempC")
	}

	_, m = call(t, fakeServer(t), "GET", "/api/status", "")
	if f, _ := m["fan"].(map[string]any); f["available"] != false || f["rpm"] != nil {
		t.Errorf("no fan: status.fan = %v", f)
	}
}

func TestFanModeAPI(t *testing.T) {
	srv, dir := fanServer(t)

	code, m := call(t, srv, "GET", "/api/fan", "")
	bios, _ := m["bios"].(map[string]any)
	if code != 200 || bios["start"] != 30.0 || bios["point3TempC"] != 85.0 || m["chipCurve"] != true {
		t.Fatalf("GET /api/fan = %d %v", code, m)
	}
	if ps, ok := m["presets"].([]any); !ok || len(ps) != 0 {
		t.Errorf("presets = %v, want [] (no builtin)", m["presets"])
	}

	code, m = call(t, srv, "PUT", "/api/fan/mode", `{"mode":"fixed","fixedPct":40}`)
	active, _ := m["active"].(map[string]any)
	if code != 200 || active["mode"] != "fixed" || active["fixedPct"] != 40.0 || active["presetId"] != "" {
		t.Fatalf("PUT fixed = %d %v", code, m)
	}
	if raw, _ := os.ReadFile(filepath.Join(dir, "pwm2")); strings.TrimSpace(string(raw)) != "102" {
		t.Errorf("pwm2 = %q, want 102", raw)
	}

	code, m = call(t, srv, "PUT", "/api/fan/mode", `{"mode":"curve","curve":[{"tempC":50,"pct":20}]}`)
	if code != 400 || errCode(m) != "validation" {
		t.Errorf("one-point curve = %d %v", code, m)
	}
	code, m = call(t, srv, "PUT", "/api/fan/mode", `{"presetId":"nope"}`)
	if code != 404 || errCode(m) != "not_found" {
		t.Errorf("unknown preset = %d %v", code, m)
	}
	code, m = call(t, srv, "PUT", "/api/fan/mode", `{"mode":"bios"}`)
	if active, _ := m["active"].(map[string]any); code != 200 || active["mode"] != "bios" || active["presetId"] != "" {
		t.Errorf("bios mode = %d %v", code, m)
	}

	req, _ := http.NewRequest("PUT", srv.URL+"/api/fan/mode", strings.NewReader(`{"mode":"bios"}`))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnsupportedMediaType {
		t.Errorf("no Content-Type = %d, want 415", resp.StatusCode)
	}

	code, m = call(t, fakeServer(t), "PUT", "/api/fan/mode", `{"mode":"bios"}`)
	if code != 409 || errCode(m) != "fan_unavailable" {
		t.Errorf("no fan = %d %v", code, m)
	}
}

func TestFanPresetsAPI(t *testing.T) {
	srv, _ := fanServer(t)

	code, p := call(t, srv, "POST", "/api/fan/presets", `{"name":"Тихо","mode":"fixed","fixedPct":40}`)
	if code != 201 || p["id"] == "" || p["mode"] != "fixed" || p["fixedPct"] != 40.0 {
		t.Fatalf("POST = %d %v", code, p)
	}
	id := p["id"].(string)
	if code, m := call(t, srv, "POST", "/api/fan/presets", `{"name":"тихо","mode":"bios"}`); code != 409 || errCode(m) != "name_taken" {
		t.Errorf("duplicate = %d %v", code, m)
	}
	if code, m := call(t, srv, "PUT", "/api/fan/presets/"+id, `{"name":"Ночь"}`); code != 200 || m["name"] != "Ночь" || m["mode"] != "fixed" {
		t.Errorf("rename = %d %v", code, m)
	}
	if code, m := call(t, srv, "DELETE", "/api/fan/presets/bios", ""); code != 404 || errCode(m) != "not_found" {
		t.Errorf("delete bios (no builtin any more) = %d %v", code, m)
	}
	if code, m := call(t, srv, "GET", "/api/fan/presets", ""); code != 200 || m != nil {
		t.Errorf("GET presets = %d (must be an array)", code)
	}

	if code, _ := call(t, srv, "DELETE", "/api/fan/presets/"+id, ""); code != 204 {
		t.Errorf("delete = %d", code)
	}
}
