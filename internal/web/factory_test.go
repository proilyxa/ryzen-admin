package web_test

import (
	"context"
	"io"
	"log/slog"
	"net/http/httptest"
	"testing"
	"time"

	"ryzen-admin/internal/core"
	"ryzen-admin/internal/ryzenadj"
	"ryzen-admin/internal/store"
	"ryzen-admin/internal/web"
)

// runningFakeServer: factory values come from the fake's initial values (35/45/35 W,
// 95 °C, VDD TDC 80 A).
func runningFakeServer(t *testing.T) *httptest.Server {
	t.Helper()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	svc := core.New(ryzenadj.NewSerialized(ryzenadj.NewFake(), time.Second), st, log)
	c, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { svc.Run(c); close(done) }()
	t.Cleanup(func() { cancel(); <-done })
	srv := httptest.NewServer(web.New(svc, log))
	t.Cleanup(srv.Close)
	deadline := time.Now().Add(15 * time.Second)
	for svc.Factory() == nil {
		if time.Now().After(deadline) {
			t.Fatal("factory limits were not read on start")
		}
		time.Sleep(5 * time.Millisecond)
	}
	return srv
}

func TestStatusHasFactory(t *testing.T) {
	srv := runningFakeServer(t)

	_, st := call(t, srv, "GET", "/api/status", "")

	f, _ := st["factory"].(map[string]any)
	v, _ := f["values"].(map[string]any)
	if v["stapm-limit"] != 35.0 || v["fast-limit"] != 45.0 || f["bootId"] == "" || f["at"] == nil {
		t.Fatalf("factory = %v", st["factory"])
	}
}

// Confirmation is needed even below the global 54 W threshold; a preset needs none.
func TestApplyAboveFactoryNeedsConfirmPresetDoesNot(t *testing.T) {
	srv := runningFakeServer(t)

	code, out := call(t, srv, "POST", "/api/apply", `{"manual":{"values":{"stapm-limit":40,"fast-limit":45,"vrm-current":90}}}`)
	if code != 409 || errCode(out) != "needs_confirm" {
		t.Fatalf("above factory = %d %v", code, out)
	}
	ws, _ := out["error"].(map[string]any)["warnings"].([]any)
	if len(ws) != 2 {
		t.Fatalf("warnings = %v, want stapm-limit and vrm-current", ws)
	}
	w0, w1 := ws[0].(map[string]any), ws[1].(map[string]any)
	if w0["key"] != "stapm-limit" || w0["factory"] != 35.0 || w1["key"] != "vrm-current" || w1["factory"] != 80.0 {
		t.Fatalf("warnings = %v", ws)
	}
	if keys := out["error"].(map[string]any)["keys"].([]any); len(keys) != 2 || keys[0] != "stapm-limit" {
		t.Fatalf("keys = %v", keys)
	}

	if code, out := call(t, srv, "POST", "/api/apply", `{"manual":{"values":{"stapm-limit":30,"fast-limit":45}}}`); code != 200 {
		t.Fatalf("at or below factory = %d %v", code, out)
	}
	if code, out := call(t, srv, "POST", "/api/apply", `{"presetId":"performance"}`); code != 200 {
		t.Fatalf("preset above factory = %d %v, want applied without confirmation", code, out)
	}
}

func TestApplyFactoryPreset(t *testing.T) {
	srv := runningFakeServer(t)
	if code, out := call(t, srv, "POST", "/api/apply", `{"presetId":"performance"}`); code != 200 {
		t.Fatalf("performance = %d %v", code, out)
	}

	code, out := call(t, srv, "POST", "/api/apply", `{"presetId":"factory"}`)
	if code != 200 {
		t.Fatalf("factory = %d %v", code, out)
	}

	_, st := call(t, srv, "GET", "/api/status", "")
	a, _ := st["active"].(map[string]any)
	if a["kind"] != "preset" || a["presetId"] != "factory" {
		t.Fatalf("active = %v, want preset/factory", st["active"])
	}
	fs, _ := st["factorySet"].(map[string]any)
	v, _ := fs["values"].(map[string]any)
	if v["stapm-limit"] != 35.0 || v["fast-limit"] != 45.0 || v["tctl-temp"] != 95.0 {
		t.Fatalf("factorySet = %v", st["factorySet"])
	}
	act, _ := st["actual"].(map[string]any)
	if act["stapm-limit"] != 35.0 || act["fast-limit"] != 45.0 {
		t.Fatalf("actual = %v, want factory 35/45", act)
	}
}

func TestApplyFactoryPresetUnknown(t *testing.T) {
	srv := fakeServer(t) // the service has not started, so factory values were never read

	code, out := call(t, srv, "POST", "/api/apply", `{"presetId":"factory"}`)

	if code != 409 || errCode(out) != "factory_unknown" {
		t.Fatalf("factory unknown = %d %v, want 409 factory_unknown", code, out)
	}
	if _, st := call(t, srv, "GET", "/api/status", ""); st["factorySet"] != nil {
		t.Fatalf("factorySet = %v, want null", st["factorySet"])
	}
}
