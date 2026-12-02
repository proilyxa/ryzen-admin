package web_test

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"ryzen-admin/internal/core"
	"ryzen-admin/internal/ryzenadj"
	"ryzen-admin/internal/store"
	"ryzen-admin/internal/web"
)

func newServer(t *testing.T, a ryzenadj.Adjuster) *httptest.Server {
	t.Helper()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	srv := httptest.NewServer(web.New(core.New(a, st, log), log))
	t.Cleanup(srv.Close)
	return srv
}

func fakeServer(t *testing.T) *httptest.Server {
	return newServer(t, ryzenadj.NewSerialized(ryzenadj.NewFake(), time.Second))
}

func call(t *testing.T, srv *httptest.Server, method, path, body string) (int, map[string]any) {
	t.Helper()
	req, _ := http.NewRequest(method, srv.URL+path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	var m map[string]any
	if len(raw) > 0 && raw[0] == '{' {
		if err := json.Unmarshal(raw, &m); err != nil {
			t.Fatalf("%s %s: bad JSON %q", method, path, raw)
		}
	}
	return resp.StatusCode, m
}

func errCode(m map[string]any) string {
	e, _ := m["error"].(map[string]any)
	c, _ := e["code"].(string)
	return c
}

func TestIndexAndHealthz(t *testing.T) {
	srv := fakeServer(t)
	for path, want := range map[string]string{"/": "<html", "/healthz": "ok"} {
		resp, err := http.Get(srv.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != 200 || !strings.Contains(string(b), want) {
			t.Errorf("GET %s = %d %q", path, resp.StatusCode, b)
		}
	}
}

func TestApplyPresetThenStatus(t *testing.T) {
	srv := fakeServer(t)

	code, out := call(t, srv, "POST", "/api/apply", `{"presetId":"eco"}`)
	if code != 200 {
		t.Fatalf("apply = %d %v", code, out)
	}
	if mm, _ := out["mismatch"].([]any); len(mm) != 0 {
		t.Fatalf("mismatch = %v", out["mismatch"])
	}

	code, st := call(t, srv, "GET", "/api/status", "")
	if code != 200 || st["available"] != true || st["fake"] != true {
		t.Fatalf("status = %d %v", code, st)
	}
	actual := st["actual"].(map[string]any)
	active := st["active"].(map[string]any)
	if actual["stapm-limit"] != 15.0 || active["kind"] != "preset" || active["presetId"] != "eco" || st["appliedAt"] == nil {
		t.Fatalf("status = %v", st)
	}
}

func TestStatusAlwaysCarriesLastManual(t *testing.T) {
	srv := fakeServer(t)

	_, st := call(t, srv, "GET", "/api/status", "")
	m, ok := st["manual"].(map[string]any)
	if !ok {
		t.Fatalf("status has no manual: %v", st)
	}
	if v, ok := m["values"].(map[string]any); !ok || len(v) != 0 {
		t.Fatalf("manual before any manual apply = %v, want {\"values\":{}}", m)
	}

	if code, out := call(t, srv, "POST", "/api/apply", `{"manual":{"values":{"stapm-limit":20,"tctl-temp":85}}}`); code != 200 {
		t.Fatalf("apply manual = %d %v", code, out)
	}
	if code, out := call(t, srv, "POST", "/api/apply", `{"presetId":"eco"}`); code != 200 {
		t.Fatalf("apply preset = %d %v", code, out)
	}

	_, st = call(t, srv, "GET", "/api/status", "")
	if st["active"].(map[string]any)["kind"] != "preset" {
		t.Fatalf("active = %v", st["active"])
	}
	m, _ = st["manual"].(map[string]any)
	v, _ := m["values"].(map[string]any)
	if v["stapm-limit"] != 20.0 || v["tctl-temp"] != 85.0 {
		t.Fatalf("manual under preset mode = %v, want last manual values", st["manual"])
	}
}

func TestApplyManualValidationAndConfirm(t *testing.T) {
	srv := fakeServer(t)

	code, out := call(t, srv, "POST", "/api/apply", `{"manual":{"values":{"stapm-limit":90}}}`)
	if code != 400 || errCode(out) != "validation" {
		t.Fatalf("out of range = %d %v", code, out)
	}
	f := out["error"].(map[string]any)["fields"].([]any)[0].(map[string]any)
	if f["field"] != "stapm-limit" || f["code"] != "out_of_range" || f["min"] != 5.0 || f["max"] != 80.0 {
		t.Fatalf("field error = %v", f)
	}

	code, out = call(t, srv, "POST", "/api/apply", `{"manual":{"values":{"stapm-limit":60,"fast-limit":70}}}`)
	if code != 409 || errCode(out) != "needs_confirm" {
		t.Fatalf("over warn = %d %v", code, out)
	}
	if keys := out["error"].(map[string]any)["keys"].([]any); len(keys) != 2 || keys[0] != "stapm-limit" {
		t.Fatalf("keys = %v", keys)
	}

	code, out = call(t, srv, "POST", "/api/apply", `{"manual":{"values":{"stapm-limit":60,"fast-limit":70}},"confirmed":true}`)
	if code != 200 {
		t.Fatalf("confirmed = %d %v", code, out)
	}
	_, st := call(t, srv, "GET", "/api/status", "")
	if st["active"].(map[string]any)["kind"] != "manual" || st["actual"].(map[string]any)["fast-limit"] != 70.0 {
		t.Fatalf("status = %v", st)
	}

	if code, out := call(t, srv, "POST", "/api/apply", `{}`); code != 400 {
		t.Fatalf("empty body = %d %v", code, out)
	}
	if code, out := call(t, srv, "POST", "/api/apply", `{"presetId":"nope"}`); code != 404 || errCode(out) != "not_found" {
		t.Fatalf("unknown preset = %d %v", code, out)
	}
}

func TestApplyWithoutBinaryIs502AndStatusUnavailable(t *testing.T) {
	srv := newServer(t, ryzenadj.NewSerialized(ryzenadj.NewCLI("/nonexistent/ryzenadj"), time.Second))

	code, out := call(t, srv, "POST", "/api/apply", `{"presetId":"eco"}`)
	if code != 502 || errCode(out) != "adjuster" || out["error"].(map[string]any)["message"] == "" {
		t.Fatalf("apply = %d %v", code, out)
	}
	code, st := call(t, srv, "GET", "/api/status", "")
	if code != 200 || st["available"] != false || st["error"] == "" {
		t.Fatalf("status = %d %v", code, st)
	}
	if code, _ := call(t, srv, "GET", "/api/presets", ""); code != 200 {
		t.Fatalf("presets must stay available, got %d", code)
	}
}

func TestPresetsCRUD(t *testing.T) {
	srv := fakeServer(t)
	body := `{"name":"Тихий","set":{"values":{"stapm-limit":25,"tctl-temp":85}}}`

	code, p := call(t, srv, "POST", "/api/presets", body)
	if code != 201 || p["name"] != "Тихий" || p["builtin"] != false {
		t.Fatalf("create = %d %v", code, p)
	}
	id := p["id"].(string)
	if code, out := call(t, srv, "POST", "/api/presets", body); code != 409 || errCode(out) != "name_taken" {
		t.Fatalf("duplicate = %d %v", code, out)
	}
	if code, out := call(t, srv, "PUT", "/api/presets/"+id, `{"name":"Ночной"}`); code != 200 || out["name"] != "Ночной" {
		t.Fatalf("rename = %d %v", code, out)
	}
	if code, out := call(t, srv, "PUT", "/api/presets/eco", `{"name":"Эко+"}`); code != 409 || errCode(out) != "builtin" {
		t.Fatalf("rename builtin = %d %v", code, out)
	}
	if code, out := call(t, srv, "PUT", "/api/presets/eco", `{"set":{"values":{"stapm-limit":12}}}`); code != 200 || out["set"].(map[string]any)["values"].(map[string]any)["stapm-limit"] != 12.0 {
		t.Fatalf("edit builtin = %d %v", code, out)
	}
	if code, out := call(t, srv, "POST", "/api/presets/eco/reset", ``); code != 200 || out["set"].(map[string]any)["values"].(map[string]any)["stapm-limit"] != 15.0 {
		t.Fatalf("reset = %d %v", code, out)
	}
	if code, out := call(t, srv, "DELETE", "/api/presets/eco", ``); code != 409 || errCode(out) != "builtin" {
		t.Fatalf("delete builtin = %d %v", code, out)
	}
	if code, _ := call(t, srv, "DELETE", "/api/presets/"+id, ``); code != 204 {
		t.Fatalf("delete = %d", code)
	}
	if code, out := call(t, srv, "DELETE", "/api/presets/"+id, ``); code != 404 || errCode(out) != "not_found" {
		t.Fatalf("delete again = %d %v", code, out)
	}

	resp, _ := http.Get(srv.URL + "/api/presets")
	var list []map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&list)
	resp.Body.Close()
	if len(list) != 3 || list[0]["id"] != "eco" {
		t.Fatalf("list = %v", list)
	}
}

func TestSettings(t *testing.T) {
	srv := fakeServer(t)

	code, s := call(t, srv, "GET", "/api/settings", "")
	if code != 200 || s["lang"] != "ru" || s["reconcileSec"] != 60.0 || s["reconcileEnabled"] != true {
		t.Fatalf("get = %d %v", code, s)
	}

	s["lang"] = "en"
	s["bounds"].(map[string]any)["groups"].(map[string]any)["temp"] = map[string]any{"min": 50, "max": 110}
	raw, _ := json.Marshal(s)
	code, out := call(t, srv, "PUT", "/api/settings", string(raw))
	if code != 400 || errCode(out) != "validation" {
		t.Fatalf("over hard ceiling = %d %v", code, out)
	}

	s["bounds"].(map[string]any)["groups"].(map[string]any)["temp"] = map[string]any{"min": 50, "max": 105}
	raw, _ = json.Marshal(s)
	if code, out := call(t, srv, "PUT", "/api/settings", string(raw)); code != 200 || out["lang"] != "en" {
		t.Fatalf("put = %d %v", code, out)
	}
	if _, s := call(t, srv, "GET", "/api/settings", ""); s["lang"] != "en" {
		t.Fatalf("lang not persisted: %v", s)
	}
}

// A foreign page can send a "simple" request without preflight only as text/plain,
// form-urlencoded or multipart (CSRF).
func TestMutatingRequestsRequireJSONContentType(t *testing.T) {
	srv := fakeServer(t)
	do := func(method, path, ctype, body string) int {
		t.Helper()
		req, _ := http.NewRequest(method, srv.URL+path, strings.NewReader(body))
		if ctype != "" {
			req.Header.Set("Content-Type", ctype)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var m map[string]any
		_ = json.NewDecoder(resp.Body).Decode(&m)
		if resp.StatusCode == http.StatusUnsupportedMediaType && errCode(m) != "unsupported_media_type" {
			t.Errorf("%s %s: code = %q", method, path, errCode(m))
		}
		return resp.StatusCode
	}

	cases := []struct{ method, path, ctype, body string }{
		{"POST", "/api/apply", "text/plain", `{"presetId":"eco"}`},
		{"POST", "/api/apply", "text/plain;charset=UTF-8", `{"presetId":"performance"}`},
		{"POST", "/api/apply", "application/x-www-form-urlencoded", `{"presetId":"eco"}`},
		{"POST", "/api/apply", "", `{"presetId":"eco"}`},
		{"POST", "/api/presets", "text/plain", `{"name":"Чужой","set":{"values":{"stapm-limit":25}}}`},
		{"PUT", "/api/presets/eco", "text/plain", `{"set":{"values":{"stapm-limit":70}}}`},
		{"POST", "/api/presets/balance/reset", "multipart/form-data; boundary=x", ``},
		{"DELETE", "/api/presets/eco", "", ``},
		{"PUT", "/api/settings", "text/plain", `{"lang":"en"}`},
	}
	for _, c := range cases {
		if got := do(c.method, c.path, c.ctype, c.body); got != http.StatusUnsupportedMediaType {
			t.Errorf("%s %s (%q) = %d, want 415", c.method, c.path, c.ctype, got)
		}
	}

	_, st := call(t, srv, "GET", "/api/status", "")
	if active := st["active"].(map[string]any); active["kind"] != "none" || st["appliedAt"] != nil {
		t.Fatalf("nothing must be applied: active = %v appliedAt = %v", active, st["appliedAt"])
	}
	_, settings := call(t, srv, "GET", "/api/settings", "")
	if settings["lang"] != "ru" {
		t.Fatalf("settings changed: %v", settings)
	}

	if got := do("POST", "/api/apply", "application/json; charset=utf-8", `{"presetId":"eco"}`); got != 200 {
		t.Fatalf("json apply = %d", got)
	}
	if got := do("POST", "/api/presets/eco/reset", "application/json", ``); got != 200 {
		t.Fatalf("json reset = %d", got)
	}
}

func TestReleaseStopsManaging(t *testing.T) {
	srv := fakeServer(t)
	if code, out := call(t, srv, "POST", "/api/apply", `{"presetId":"eco"}`); code != 200 {
		t.Fatalf("apply = %d %v", code, out)
	}

	code, st := call(t, srv, "POST", "/api/release", `{}`)
	if code != 200 {
		t.Fatalf("release = %d %v", code, st)
	}
	active, _ := st["active"].(map[string]any)
	if active["kind"] != "none" || st["desired"] != nil {
		t.Fatalf("release status = active %v desired %v", st["active"], st["desired"])
	}
	if code, _ := call(t, srv, "GET", "/api/status", ""); code != 200 {
		t.Fatalf("status = %d", code)
	}
}

func TestDefs(t *testing.T) {
	srv := fakeServer(t)
	code, m := call(t, srv, "GET", "/api/defs", "")
	if code != 200 {
		t.Fatalf("defs = %d %v", code, m)
	}
	defs, _ := m["defs"].([]any)
	if len(defs) != 27 {
		t.Fatalf("defs = %d entries, want 27", len(defs))
	}
	first, _ := defs[0].(map[string]any)
	if first["key"] != "stapm-limit" || first["group"] != "power" || first["main"] != true {
		t.Fatalf("defs[0] = %v", first)
	}
	groups, _ := m["groups"].([]any)
	if len(groups) != 7 || groups[0] != "power" || groups[5] != "ramp" || groups[6] != "undervolt" {
		t.Fatalf("groups = %v", groups)
	}
	ceiling, _ := m["ceiling"].(map[string]any)
	if ceiling["power"] != 150.0 || ceiling["temp"] != 105.0 || ceiling["current"] != 250.0 {
		t.Fatalf("ceiling = %v", ceiling)
	}
	db, _ := m["defaultBounds"].(map[string]any)
	dg, _ := db["groups"].(map[string]any)
	power, _ := dg["power"].(map[string]any)
	if power["min"] != 5.0 || power["max"] != 80.0 || db["warnPowerW"] != 54.0 {
		t.Fatalf("defaultBounds = %v", db)
	}
	if m["nameMax"] != 40.0 {
		t.Fatalf("nameMax = %v", m["nameMax"])
	}
}

func TestEmptySetIs400(t *testing.T) {
	srv := fakeServer(t)
	for _, c := range []struct{ method, path, body, field string }{
		{"POST", "/api/apply", `{"manual":{"values":{},"perfMode":""}}`, "manual"},
		{"POST", "/api/presets", `{"name":"Пустой","set":{"values":{}}}`, "set"},
		{"PUT", "/api/presets/eco", `{"set":{"values":{}}}`, "set"},
	} {
		code, m := call(t, srv, c.method, c.path, c.body)
		e, _ := m["error"].(map[string]any)
		fields, _ := e["fields"].([]any)
		var fe map[string]any
		if len(fields) == 1 {
			fe, _ = fields[0].(map[string]any)
		}
		if code != 400 || errCode(m) != "validation" || fe["field"] != c.field || fe["code"] != "empty" {
			t.Errorf("%s %s = %d %v, want 400 validation %s/empty", c.method, c.path, code, m, c.field)
		}
	}
}

// ryzenadj exits 0 but prints no table: the page sees an error.
func TestStatusUnavailableWhenInfoHasNoTable(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("sh stub")
	}
	bin := filepath.Join(t.TempDir(), "ryzenadj")
	script := "#!/bin/sh\necho 'CPU Family: Hawk Point'\necho 'Version: v0.19.0'\nexit 0\n"
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	srv := newServer(t, ryzenadj.NewCLI(bin))

	code, st := call(t, srv, "GET", "/api/status", "")
	msg, _ := st["error"].(string)
	if code != 200 || st["available"] != false || !strings.Contains(msg, "CPU Family: Hawk Point") {
		t.Fatalf("status = %d %v", code, st)
	}
}

// The demo firmware holds Tctl at most 89 °C, like 8845HS: a request for 95 is "limited by
// firmware", not a drift.
func TestFirmwareCapInApplyAndStatus(t *testing.T) {
	srv := fakeServer(t)

	code, out := call(t, srv, "POST", "/api/apply", `{"manual":{"values":{"stapm-limit":30,"tctl-temp":95}}}`)
	if code != 200 {
		t.Fatalf("apply = %d %v", code, out)
	}
	capped, _ := out["capped"].(map[string]any)
	if got, _ := capped["tctl-temp"].(float64); len(capped) != 1 || got < 88.5 || got > 89.5 {
		t.Fatalf("capped = %v, want tctl-temp ≈ 89", out["capped"])
	}
	if mm, _ := out["mismatch"].([]any); len(mm) != 0 {
		t.Fatalf("mismatch = %v", out["mismatch"])
	}

	_, st := call(t, srv, "GET", "/api/status", "")
	capped, _ = st["capped"].(map[string]any)
	if got, _ := capped["tctl-temp"].(float64); got < 88.5 || got > 89.5 {
		t.Fatalf("status capped = %v", st["capped"])
	}
	if mm, _ := st["mismatch"].([]any); len(mm) != 0 {
		t.Fatalf("status mismatch = %v", st["mismatch"])
	}
}
