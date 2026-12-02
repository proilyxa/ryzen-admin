package web_test

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"ryzen-admin/internal/bench"
	"ryzen-admin/internal/core"
	"ryzen-admin/internal/limits"
	"ryzen-admin/internal/ryzenadj"
	"ryzen-admin/internal/store"
	"ryzen-admin/internal/web"
)

func waitStatus(t *testing.T, srv interface{ Close() }, get func() map[string]any, want string) map[string]any {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		if m := get(); m["status"] == want {
			return m
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("undervolt status did not become %q", want)
	return nil
}

func TestUndervoltAPI(t *testing.T) {
	srv := benchServer(t)
	get := func() map[string]any {
		_, m := call(t, srv, "GET", "/api/undervolt", "")
		return m
	}

	code, m := call(t, srv, "GET", "/api/undervolt", "")
	if code != 200 || m["status"] != "none" || m["saved"] != nil || m["lastCrash"] != nil {
		t.Fatalf("initial = %d %v", code, m)
	}
	if ps, ok := m["presets"].([]any); !ok || len(ps) != 0 {
		t.Fatalf("presets = %v", m["presets"])
	}

	code, m = call(t, srv, "POST", "/api/undervolt/test", `{"coAll":-31,"durationSec":60,"load":"builtin"}`)
	if code != 400 || errCode(m) != "validation" || !strings.Contains(mustJSON(m), `"field":"coAll"`) {
		t.Fatalf("out of range = %d %v", code, m)
	}
	if code, m = call(t, srv, "POST", "/api/undervolt/save", `{}`); code != 409 || errCode(m) != "not_verified" {
		t.Fatalf("save unverified = %d %v", code, m)
	}

	code, m = call(t, srv, "POST", "/api/undervolt/test", `{"coAll":-20,"coGfx":-5,"durationSec":60,"load":"builtin"}`)
	if code != 200 || m["run"] == nil {
		t.Fatalf("test = %d %v", code, m)
	}
	run := m["run"].(map[string]any)
	if uv, _ := run["undervolt"].(map[string]any); uv["coAll"] != -20.0 || uv["coGfx"] != -5.0 {
		t.Fatalf("run.undervolt = %v", run["undervolt"])
	}
	if code, m = call(t, srv, "POST", "/api/bench/start", `{"load":"builtin","threads":"one","durationSec":10}`); code != 409 || errCode(m) != "bench_running" {
		t.Fatalf("bench during test = %d %v", code, m)
	}

	u := waitStatus(t, srv, get, "verified")
	if u["lastSentAt"] == nil {
		t.Fatalf("lastSentAt = %v", u)
	}
	if code, m = call(t, srv, "POST", "/api/undervolt/save", `{}`); code != 200 || m["status"] != "none" {
		t.Fatalf("save = %d %v", code, m)
	}
	saved, _ := m["saved"].(map[string]any)
	if saved["coAll"] != -20.0 || saved["coGfx"] != -5.0 {
		t.Fatalf("saved = %v", m["saved"])
	}
	_, b := call(t, srv, "GET", "/api/bench", "")
	hist, _ := b["history"].([]any)
	if len(hist) == 0 || hist[0].(map[string]any)["undervolt"] == nil {
		t.Fatalf("history[0].undervolt missing: %v", hist)
	}

	if code, m = call(t, srv, "POST", "/api/undervolt/reset", `{}`); code != 200 {
		t.Fatalf("reset = %d %v", code, m)
	}
	if uv := m["undervolt"].(map[string]any); uv["saved"] != nil {
		t.Fatalf("after reset = %v", uv)
	}
	if code, _ = call(t, srv, "POST", "/api/undervolt/dismiss-crash", `{}`); code != 200 {
		t.Fatalf("dismiss = %d", code)
	}
}

func TestUndervoltPresetsAPI(t *testing.T) {
	srv := benchServer(t)

	code, p := call(t, srv, "POST", "/api/undervolt/presets", `{"name":"мягкий","coAll":-10}`)
	if code != 201 || p["name"] != "мягкий" || p["verifiedAt"] != nil {
		t.Fatalf("create = %d %v", code, p)
	}
	id := p["id"].(string)
	if code, m := call(t, srv, "POST", "/api/undervolt/presets", `{"name":"МЯГКИЙ","coAll":-5}`); code != 409 || errCode(m) != "name_taken" {
		t.Fatalf("dup = %d %v", code, m)
	}
	if code, m := call(t, srv, "POST", "/api/undervolt/presets", `{"name":"x","coAll":-40}`); code != 400 || errCode(m) != "validation" {
		t.Fatalf("out of range = %d %v", code, m)
	}
	if code, m := call(t, srv, "POST", "/api/undervolt/presets/"+id+"/apply", `{}`); code != 409 || errCode(m) != "needs_confirm" {
		t.Fatalf("apply unverified = %d %v", code, m)
	}
	if code, m := call(t, srv, "POST", "/api/undervolt/presets/"+id+"/apply", `{"confirmed":true}`); code != 200 {
		t.Fatalf("apply unverified confirmed = %d %v", code, m)
	} else if saved, _ := m["undervolt"].(map[string]any)["saved"].(map[string]any); saved["coAll"] != -10.0 || saved["verified"] != false || saved["verifiedAt"] != nil {
		t.Fatalf("saved after unverified preset = %v", m["undervolt"])
	}
	if code, m := call(t, srv, "PUT", "/api/undervolt/presets/"+id, `{"name":"тихий"}`); code != 200 || m["name"] != "тихий" {
		t.Fatalf("rename = %d %v", code, m)
	}
	if code, m := call(t, srv, "PUT", "/api/undervolt/presets/nope", `{"name":"a"}`); code != 404 || errCode(m) != "not_found" {
		t.Fatalf("rename unknown = %d %v", code, m)
	}

	resp, err := http.Get(srv.URL + "/api/undervolt/presets/export")
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 || !strings.HasPrefix(resp.Header.Get("Content-Disposition"), "attachment;") {
		t.Fatalf("export = %d %q", resp.StatusCode, resp.Header.Get("Content-Disposition"))
	}
	var file map[string]any
	if err := json.Unmarshal(raw, &file); err != nil || file["format"] != "ryzen-admin-undervolt" || file["version"] != 1.0 {
		t.Fatalf("export body = %s", raw)
	}

	// The name is taken → " (2)", and the verified mark is not imported.
	code, m := call(t, srv, "POST", "/api/undervolt/presets/import", string(raw))
	if code != 200 || m["added"] != 1.0 {
		t.Fatalf("import = %d %v", code, m)
	}
	_, u := call(t, srv, "GET", "/api/undervolt", "")
	ps := u["presets"].([]any)
	if len(ps) != 2 || ps[1].(map[string]any)["name"] != "тихий (2)" || ps[1].(map[string]any)["verifiedAt"] != nil {
		t.Fatalf("presets after import = %v", ps)
	}
	if code, m := call(t, srv, "POST", "/api/undervolt/presets/import", `{"format":"nope"`); code != 400 || errCode(m) != "bad_file" {
		t.Fatalf("broken import = %d %v", code, m)
	}
	if code, m := call(t, srv, "POST", "/api/undervolt/presets/import", `{"format":"ryzen-admin-undervolt","version":1,"presets":[{"name":"a","coAll":-99}]}`); code != 400 || errCode(m) != "validation" {
		t.Fatalf("out of range import = %d %v", code, m)
	}
	if code, _ := call(t, srv, "DELETE", "/api/undervolt/presets/"+id, ""); code != 204 {
		t.Fatalf("delete = %d", code)
	}
	_, u = call(t, srv, "GET", "/api/undervolt", "")
	if ps := u["presets"].([]any); len(ps) != 1 {
		t.Fatalf("presets after delete = %v", ps)
	}
}

func TestUndervoltMutationsRequireJSON(t *testing.T) {
	srv := benchServer(t)
	for _, path := range []string{"/api/undervolt/test", "/api/undervolt/save", "/api/undervolt/reset", "/api/undervolt/dismiss-crash", "/api/undervolt/presets/import"} {
		req, _ := http.NewRequest("POST", srv.URL+path, strings.NewReader(`{}`))
		req.Header.Set("Content-Type", "text/plain")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != 415 {
			t.Fatalf("%s text/plain = %d, want 415", path, resp.StatusCode)
		}
	}
}

func TestDefsUndervolt(t *testing.T) {
	srv := fakeServer(t)
	_, m := call(t, srv, "GET", "/api/defs", "")
	uv, _ := m["undervoltDefs"].([]any)
	if len(uv) != 2 || uv[0].(map[string]any)["key"] != "set-coall" || uv[1].(map[string]any)["key"] != "set-cogfx" {
		t.Fatalf("undervoltDefs = %v", m["undervoltDefs"])
	}
	floor, _ := m["floor"].(map[string]any)
	ceiling, _ := m["ceiling"].(map[string]any)
	if floor["undervolt"] != -50.0 || ceiling["undervolt"] != 0.0 {
		t.Fatalf("floor = %v ceiling = %v", floor, ceiling)
	}
}

func mustJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

// savedCrash is always in the response.
func TestUndervoltReapplyAPI(t *testing.T) {
	srv := benchServer(t)
	_, m := call(t, srv, "GET", "/api/undervolt", "")
	if v, ok := m["savedCrash"]; !ok || v != nil {
		t.Fatalf("savedCrash = %v (present %v)", v, ok)
	}
	if code, m := call(t, srv, "POST", "/api/undervolt/reapply", `{}`); code != 404 || errCode(m) != "not_found" {
		t.Fatalf("reapply = %d %v", code, m)
	}
}

func uvServer(t *testing.T) (*httptest.Server, *store.Store) {
	t.Helper()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	opts := bench.Options{StressNgPath: filepath.Join(t.TempDir(), "none"), Second: 10 * time.Millisecond}
	svc := core.New(ryzenadj.NewSerialized(ryzenadj.NewFake(), 0), st, log, core.WithBench(opts))
	srv := httptest.NewServer(web.New(svc, log))
	t.Cleanup(srv.Close)
	return srv, st
}

// suspendSaved: saved -12/-3 suspended after a host crash at boot.
func suspendSaved(t *testing.T, st *store.Store) {
	t.Helper()
	all, gfx := -12, -3
	at := time.Date(2026, 12, 1, 3, 0, 0, 0, time.UTC)
	if err := st.Update(func(s *store.State) error {
		s.Undervolt.Saved = &limits.Undervolt{CoAll: &all, CoGfx: &gfx}
		s.Undervolt.SavedCrash = &store.UndervoltCrash{Undervolt: limits.Undervolt{CoAll: &all, CoGfx: &gfx}, At: at}
		s.UndervoltPresets = []store.UndervoltPreset{
			{ID: "crash", Name: "уронивший", Undervolt: limits.Undervolt{CoAll: &all, CoGfx: &gfx}, VerifiedAt: &at},
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestUndervoltReapplyDuringTestAPI(t *testing.T) {
	srv, st := uvServer(t)
	suspendSaved(t, st)
	if code, m := call(t, srv, "POST", "/api/undervolt/test", `{"coAll":-5,"durationSec":3600,"load":"builtin"}`); code != 200 {
		t.Fatalf("test = %d %v", code, m)
	}
	defer call(t, srv, "POST", "/api/bench/stop", `{}`)
	sentAt := st.Get().Undervolt.LastSentAt

	code, m := call(t, srv, "POST", "/api/undervolt/reapply", `{}`)
	if code != 409 || errCode(m) != "bench_running" {
		t.Fatalf("reapply during test = %d %v", code, m)
	}
	if u := st.Get().Undervolt; u.SavedCrash == nil || !u.LastSentAt.Equal(*sentAt) {
		t.Fatalf("reapply during test changed state: %+v", u)
	}
}

func TestUndervoltPresetCrashValuesNeedConfirmAPI(t *testing.T) {
	srv, st := uvServer(t)
	suspendSaved(t, st)

	code, m := call(t, srv, "POST", "/api/undervolt/presets/crash/apply", `{}`)
	if code != 409 || errCode(m) != "needs_confirm" {
		t.Fatalf("apply crash preset = %d %v", code, m)
	}
	if st.Get().Undervolt.SavedCrash == nil || st.Get().Undervolt.LastSentAt != nil {
		t.Fatal("unconfirmed apply must change nothing")
	}
	code, m = call(t, srv, "POST", "/api/undervolt/presets/crash/apply", `{"confirmed":true}`)
	if code != 200 {
		t.Fatalf("confirmed apply = %d %v", code, m)
	}
	if uv := m["undervolt"].(map[string]any); uv["savedCrash"] != nil || uv["sentSinceStart"] != true {
		t.Fatalf("after confirmed apply = %v", uv)
	}
}

func TestUndervoltApplyAPI(t *testing.T) {
	srv, st := uvServer(t)
	if code, m := call(t, srv, "POST", "/api/undervolt/apply", `{"coAll":-10}`); code != 409 || errCode(m) != "needs_confirm" {
		t.Fatalf("apply without confirmed = %d %v", code, m)
	}
	if code, m := call(t, srv, "POST", "/api/undervolt/apply", `{"coAll":-31,"confirmed":true}`); code != 400 || errCode(m) != "validation" || !strings.Contains(mustJSON(m), `"field":"coAll"`) {
		t.Fatalf("apply out of range = %d %v", code, m)
	}
	if u := st.Get().Undervolt; u.LastSentAt != nil || u.Saved != nil {
		t.Fatalf("rejected apply changed state: %+v", u)
	}
	code, m := call(t, srv, "POST", "/api/undervolt/apply", `{"coAll":-10,"coGfx":-3,"confirmed":true}`)
	if code != 200 {
		t.Fatalf("apply = %d %v", code, m)
	}
	uv := m["undervolt"].(map[string]any)
	saved, _ := uv["saved"].(map[string]any)
	if saved["coAll"] != -10.0 || saved["coGfx"] != -3.0 || saved["verified"] != false {
		t.Fatalf("saved = %v", uv["saved"])
	}
	if v, ok := saved["verifiedAt"]; !ok || v != nil {
		t.Fatalf("saved.verifiedAt = %v (present %v)", v, ok)
	}
	if uv["sentSinceStart"] != true || st.Get().Undervolt.Boot == nil {
		t.Fatalf("after apply = %v, boot = %+v", uv, st.Get().Undervolt.Boot)
	}
}

func TestUndervoltApplyDuringTestAPI(t *testing.T) {
	srv, st := uvServer(t)
	if code, m := call(t, srv, "POST", "/api/undervolt/test", `{"coAll":-5,"durationSec":3600,"load":"builtin"}`); code != 200 {
		t.Fatalf("test = %d %v", code, m)
	}
	defer call(t, srv, "POST", "/api/bench/stop", `{}`)
	sentAt := st.Get().Undervolt.LastSentAt

	code, m := call(t, srv, "POST", "/api/undervolt/apply", `{"coAll":-10,"confirmed":true}`)
	if code != 409 || errCode(m) != "bench_running" {
		t.Fatalf("apply during test = %d %v", code, m)
	}
	if u := st.Get().Undervolt; u.Saved != nil || !u.LastSentAt.Equal(*sentAt) {
		t.Fatalf("apply during test changed state: %+v", u)
	}
}
