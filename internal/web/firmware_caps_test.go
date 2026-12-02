package web_test

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
)

func TestFirmwareCapsAPI(t *testing.T) {
	srv := fakeServer(t)

	code, caps := call(t, srv, "GET", "/api/firmware-caps", "")
	if code != 200 || caps == nil || len(caps) != 0 {
		t.Fatalf("get empty = %d %v", code, caps)
	}

	code, caps = call(t, srv, "PUT", "/api/firmware-caps/tctl-temp", `{"value":85}`)
	if code != 200 {
		t.Fatalf("put = %d %v", code, caps)
	}
	c, _ := caps["tctl-temp"].(map[string]any)
	if c["value"] != 85.0 || c["source"] != "manual" || c["at"] == nil {
		t.Fatalf("put caps = %v", caps)
	}

	_, st := call(t, srv, "GET", "/api/status", "")
	if capped, _ := st["capped"].(map[string]any); capped["tctl-temp"] != 85.0 {
		t.Fatalf("status capped = %v", st["capped"])
	}
	if fc, _ := st["firmwareCaps"].(map[string]any); fc["tctl-temp"] == nil {
		t.Fatalf("status firmwareCaps = %v", st["firmwareCaps"])
	}
	code, out := call(t, srv, "POST", "/api/apply", `{"manual":{"values":{"tctl-temp":86}}}`)
	fields, _ := out["error"].(map[string]any)["fields"].([]any)
	if code != 400 || errCode(out) != "validation" || len(fields) != 1 {
		t.Fatalf("apply above manual cap = %d %v", code, out)
	}
	if fe := fields[0].(map[string]any); fe["field"] != "tctl-temp" || fe["code"] != "above_cap" || fe["max"] != 85.0 {
		t.Fatalf("field error = %v", fe)
	}

	for _, bad := range []struct{ path, body string }{
		{"/api/firmware-caps/no-such-option", `{"value":50}`},
		{"/api/firmware-caps/tctl-temp", `{"value":0}`},
		{"/api/firmware-caps/tctl-temp", `{}`},
	} {
		if code, out := call(t, srv, "PUT", bad.path, bad.body); code != 400 || errCode(out) != "validation" {
			t.Errorf("PUT %s %s = %d %v", bad.path, bad.body, code, out)
		}
	}
	if code, out := call(t, srv, "PUT", "/api/firmware-caps/tctl-temp", `{"value":`); code != 400 || errCode(out) != "bad_request" {
		t.Errorf("broken JSON = %d %v", code, out)
	}

	code, caps = call(t, srv, "DELETE", "/api/firmware-caps/tctl-temp", "")
	if code != 200 || caps == nil || len(caps) != 0 {
		t.Fatalf("delete = %d %v", code, caps)
	}
	if code, _ := call(t, srv, "POST", "/api/apply", `{"manual":{"values":{"tctl-temp":86}}}`); code != 200 {
		t.Fatalf("apply after forgetting = %d", code)
	}
}

// No reconcile pause anymore: no resume route, notAccepted is [] not null, no attempts
// field in settings.
func TestNoReconcilePause(t *testing.T) {
	srv := fakeServer(t)
	if code, out := call(t, srv, "POST", "/api/reconcile/resume", `{}`); code != 404 || errCode(out) != "not_found" {
		t.Fatalf("resume = %d %v, want 404", code, out)
	}
	_, st := call(t, srv, "GET", "/api/status", "")
	if na, ok := st["notAccepted"].([]any); !ok || len(na) != 0 {
		t.Fatalf("notAccepted = %#v, want []", st["notAccepted"])
	}
	for _, k := range []string{"reconcilePaused", "pausedKeys"} {
		if _, ok := st[k]; ok {
			t.Fatalf("status still has %s: %v", k, st)
		}
	}
	if _, s := call(t, srv, "GET", "/api/settings", ""); s["reconcileAttempts"] != nil {
		t.Fatalf("settings still has reconcileAttempts: %v", s)
	}
	if code, out := call(t, srv, "PUT", "/api/settings", `{"reconcileAttempts":11}`); code != 200 || out["reconcileAttempts"] != nil {
		t.Fatalf("old client sending reconcileAttempts = %d %v, want 200 and ignored", code, out)
	}
}

func TestSettingsReconcileInterval(t *testing.T) {
	srv := fakeServer(t)
	for _, sec := range []string{"1", "86400"} {
		if code, out := call(t, srv, "PUT", "/api/settings", `{"reconcileSec":`+sec+`}`); code != 200 || fmt.Sprint(out["reconcileSec"]) != sec {
			t.Fatalf("reconcileSec %s = %d %v", sec, code, out)
		}
	}
	if code, out := call(t, srv, "PUT", "/api/settings", `{"reconcileSec":0}`); code != 400 || errCode(out) != "validation" {
		t.Fatalf("reconcileSec 0 = %d %v", code, out)
	}
}

func TestFirmwareCapsRequireJSON(t *testing.T) {
	srv := fakeServer(t)
	for _, c := range []struct{ method, path, body string }{
		{"PUT", "/api/firmware-caps/tctl-temp", `{"value":85}`},
		{"DELETE", "/api/firmware-caps/tctl-temp", ``},
	} {
		req, _ := http.NewRequest(c.method, srv.URL+c.path, strings.NewReader(c.body))
		req.Header.Set("Content-Type", "text/plain")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusUnsupportedMediaType {
			t.Errorf("%s %s text/plain = %d, want 415", c.method, c.path, resp.StatusCode)
		}
	}
	if _, caps := call(t, srv, "GET", "/api/firmware-caps", ""); len(caps) != 0 {
		t.Fatalf("a 415 request changed caps: %v", caps)
	}
}
