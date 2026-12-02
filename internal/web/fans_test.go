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

// fansServer: fan2 spins, fan3 reads 0.
func fansServer(t *testing.T) (*httptest.Server, string) {
	t.Helper()
	root := t.TempDir()
	dir := filepath.Join(root, "hwmon6")
	_ = os.MkdirAll(dir, 0o755)
	for name, v := range map[string]string{
		"name": "it8613", "fan2_input": "860", "pwm2": "75", "pwm2_enable": "2",
		"pwm2_auto_start": "30", "pwm2_auto_slope": "24", "pwm2_auto_point1_temp": "30000",
		"pwm2_auto_point1_temp_hyst": "29000", "pwm2_auto_point2_temp": "40000",
		"pwm2_auto_point3_temp": "85000", "pwm2_auto_channels_temp": "3", "temp3_input": "45000",
		"fan3_input": "0", "pwm3": "0", "pwm3_enable": "2",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(v+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	devs, err := fan.DiscoverAll(root)
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	adj := ryzenadj.NewSerialized(ryzenadj.NewFake(), time.Second)
	svc := core.New(adj, st, log, core.WithFans(devs, fan.Options{Interval: 10 * time.Millisecond}))
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { svc.Run(ctx); close(done) }()
	srv := httptest.NewServer(web.New(svc, log))
	t.Cleanup(func() { srv.Close(); cancel(); <-done })
	return srv, dir
}

func attr(t *testing.T, dir, name string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(raw))
}

func TestStatusHasFans(t *testing.T) {
	srv, _ := fansServer(t)

	code, m := call(t, srv, "GET", "/api/status", "")

	fans, _ := m["fans"].([]any)
	if code != 200 || len(fans) != 2 {
		t.Fatalf("status.fans = %d %v", code, m["fans"])
	}
	f2, _ := fans[0].(map[string]any)
	f3, _ := fans[1].(map[string]any)
	for _, key := range []string{"id", "name", "connected", "rpm", "pct", "mode", "presetId", "tempC", "source"} {
		if _, ok := f2[key]; !ok {
			t.Errorf("status.fans[0] has no %s: %v", key, f2)
		}
	}
	if f2["id"] != "it8613:2" || f2["connected"] != true || f2["rpm"] != 860.0 || f2["mode"] != "bios" || f2["presetId"] != "" {
		t.Errorf("fans[0] = %v", f2)
	}
	if f3["id"] != "it8613:3" || f3["connected"] != false {
		t.Errorf("fans[1] = %v, want it8613:3 not connected", f3)
	}
	if f, _ := m["fan"].(map[string]any); f["id"] != "it8613:2" || f["available"] != true {
		t.Errorf("compat status.fan = %v", f)
	}
}

func TestFansAPI(t *testing.T) {
	srv, dir := fansServer(t)

	code, m := call(t, srv, "GET", "/api/fans", "")
	fans, _ := m["fans"].([]any)
	if code != 200 || len(fans) != 2 || m["curvePointsMax"] != 16.0 {
		t.Fatalf("GET /api/fans = %d %v", code, m)
	}
	if ps, ok := m["presets"].([]any); !ok || len(ps) != 0 {
		t.Errorf("presets = %v, want [] (no builtin)", m["presets"])
	}
	f2, _ := fans[0].(map[string]any)
	if a, _ := f2["active"].(map[string]any); a["mode"] != "bios" || f2["chipCurve"] != true {
		t.Errorf("fans[0] = %v", f2)
	}

	code, m = call(t, srv, "PUT", "/api/fans/it8613:2/mode", `{"mode":"curve","source":"chip3","curve":[{"tempC":0,"pct":0},{"tempC":100,"pct":100}]}`)
	fans, _ = m["fans"].([]any)
	if code != 200 || len(fans) != 2 {
		t.Fatalf("PUT curve = %d %v", code, m)
	}
	f2, _ = fans[0].(map[string]any)
	if a, _ := f2["active"].(map[string]any); a["mode"] != "curve" || a["source"] != "chip3" || f2["source"] != "chip3" {
		t.Errorf("after PUT: fans[0] = %v", f2)
	}
	if got := attr(t, dir, "pwm2"); got != "115" { // chip3 45 °C → 45 %
		t.Errorf("pwm2 = %s, want 115", got)
	}
	if got := attr(t, dir, "pwm3_enable"); got != "2" {
		t.Errorf("channel 3 touched: pwm3_enable = %s", got)
	}

	if code, m := call(t, srv, "PUT", "/api/fans/nct:9/mode", `{"mode":"bios"}`); code != 404 || errCode(m) != "not_found" {
		t.Errorf("unknown fan = %d %v", code, m)
	}
	if code, m := call(t, srv, "PUT", "/api/fans/it8613:2/mode", `{"mode":"curve","source":"gpu","curve":[{"tempC":0,"pct":0},{"tempC":100,"pct":100}]}`); code != 400 || errCode(m) != "validation" {
		t.Errorf("bad source = %d %v", code, m)
	}

	code, m = call(t, srv, "PUT", "/api/fans/it8613:2", `{"name":"CPU"}`)
	fans, _ = m["fans"].([]any)
	if f, _ := fans[0].(map[string]any); code != 200 || f["name"] != "CPU" {
		t.Errorf("rename = %d %v", code, m)
	}

	req, _ := http.NewRequest("PUT", srv.URL+"/api/fans/it8613:2", strings.NewReader(`{"name":"x"}`))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnsupportedMediaType {
		t.Errorf("no Content-Type = %d, want 415", resp.StatusCode)
	}

	if code, m := call(t, fakeServer(t), "PUT", "/api/fans/it8613:2/mode", `{"mode":"bios"}`); code != 409 || errCode(m) != "fan_unavailable" {
		t.Errorf("no fans = %d %v", code, m)
	}
}

func TestFanPresetsPerChannelAndLimitsLink(t *testing.T) {
	srv, dir := fansServer(t)

	code, p := call(t, srv, "POST", "/api/fan/presets", `{"name":"Тихо","mode":"fixed","fixedPct":40}`)
	if code != 201 || p["fanId"] != nil {
		t.Fatalf("POST common = %d %v", code, p)
	}
	quiet := p["id"].(string)
	code, p = call(t, srv, "POST", "/api/fan/presets", `{"name":"Третий","fanId":"it8613:3","mode":"fixed","fixedPct":20}`)
	if code != 201 || p["fanId"] != "it8613:3" {
		t.Fatalf("POST for channel = %d %v", code, p)
	}
	only3 := p["id"].(string)
	if code, m := call(t, srv, "PUT", "/api/fans/it8613:2/mode", `{"presetId":"`+only3+`"}`); code != 400 || errCode(m) != "validation" {
		t.Errorf("other channel's preset = %d %v", code, m)
	}

	if code, m := call(t, srv, "PUT", "/api/presets/eco", `{"fans":{"x:1":{"mode":"bios"}}}`); code != 400 || errCode(m) != "validation" {
		t.Errorf("unknown fan link = %d %v", code, m)
	}
	code, m := call(t, srv, "PUT", "/api/presets/eco", `{"fans":{"it8613:2":{"presetId":"`+quiet+`"},"it8613:3":{"mode":"bios"}}}`)
	links, _ := m["fans"].(map[string]any)
	if l2, _ := links["it8613:2"].(map[string]any); code != 200 || l2["presetId"] != quiet {
		t.Fatalf("link = %d %v", code, m)
	}
	if l3, _ := links["it8613:3"].(map[string]any); l3["mode"] != "bios" {
		t.Errorf("link 3 = %v, want mode bios", links["it8613:3"])
	}
	if code, _ := call(t, srv, "POST", "/api/apply", `{"presetId":"eco"}`); code != 200 {
		t.Fatalf("apply eco = %d", code)
	}
	if got := attr(t, dir, "pwm2"); got != "102" {
		t.Errorf("after eco: pwm2 = %s, want 102 (40 %%)", got)
	}
	if code, m := call(t, srv, "PUT", "/api/presets/eco", `{"fans":{}}`); code != 200 || m["fans"] != nil {
		t.Errorf("unlink all = %d %v", code, m)
	}
}

func TestSettingsWithoutFanThresholds(t *testing.T) {
	srv := fakeServer(t)

	code, m := call(t, srv, "PUT", "/api/settings", `{"fanEmergencyC":50,"fanMinPct":30,"fanTempSource":"chip3"}`)

	if code != 200 {
		t.Fatalf("PUT old fan fields = %d %v", code, m)
	}
	for _, key := range []string{"fanEmergencyC", "fanMinPct", "fanTempSource"} {
		if _, ok := m[key]; ok {
			t.Errorf("settings still has %s: %v", key, m)
		}
	}
}
