package web_test

import (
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
	"ryzen-admin/internal/ryzenadj"
	"ryzen-admin/internal/store"
	"ryzen-admin/internal/web"
)

func benchServer(t *testing.T) *httptest.Server {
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
	return srv
}

func TestBenchAPI(t *testing.T) {
	srv := benchServer(t)

	code, idle := call(t, srv, "GET", "/api/bench", "")
	if code != 200 || idle["running"] != false || idle["run"] != nil || idle["summary"] != nil || idle["stressNgAvailable"] != false {
		t.Fatalf("idle = %d %v", code, idle)
	}
	if h, ok := idle["history"].([]any); !ok || len(h) != 0 {
		t.Fatalf("idle history = %v", idle["history"])
	}
	if s, ok := idle["samples"].([]any); !ok || len(s) != 0 || idle["next"] != 0.0 {
		t.Fatalf("idle samples = %v next = %v", idle["samples"], idle["next"])
	}

	if code, out := call(t, srv, "POST", "/api/bench/start", `{"load":"builtin","threads":"one","durationSec":5}`); code != 400 || errCode(out) != "validation" {
		t.Fatalf("short duration = %d %v", code, out)
	}
	if code, out := call(t, srv, "POST", "/api/bench/start", `{"load":"stress-ng","threads":"all","durationSec":60}`); code != 400 || errCode(out) != "stress_ng_missing" {
		t.Fatalf("stress-ng missing = %d %v", code, out)
	}

	code, run := call(t, srv, "POST", "/api/bench/start", `{"load":"builtin","threads":"all","durationSec":86400}`)
	if code != 200 || run["id"] == "" || run["load"] != "builtin" || run["threads"] != "all" || run["durationSec"] != 86400.0 || run["mode"] != "none" || run["stopTempC"] != 100.0 || run["fake"] != true {
		t.Fatalf("start = %d %v", code, run)
	}
	if code, out := call(t, srv, "POST", "/api/bench/start", `{"load":"builtin","threads":"one","durationSec":60}`); code != 409 || errCode(out) != "bench_running" {
		t.Fatalf("second start = %d %v", code, out)
	}

	// Wait for samples, not wall time: on a loaded machine the ticker lags behind the sleep.
	var live map[string]any
	var samples []any
	for deadline := time.Now().Add(15 * time.Second); len(samples) < 2; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("fewer than 2 samples within 15s: %v", live)
		}
		_, live = call(t, srv, "GET", "/api/bench?since=0", "")
		samples, _ = live["samples"].([]any)
	}
	if live["running"] != true || len(samples) < 2 || live["next"] != float64(len(samples)) {
		t.Fatalf("live = running %v samples %d next %v", live["running"], len(samples), live["next"])
	}
	first := samples[0].(map[string]any)
	for _, k := range []string{"t", "stapmW", "fastW", "slowW", "tctlC", "freqMHz", "rate"} {
		if _, ok := first[k]; !ok {
			t.Errorf("sample has no %q: %v", k, first)
		}
	}
	_, tail := call(t, srv, "GET", "/api/bench?since=1", "")
	if got, _ := tail["samples"].([]any); len(got) < len(samples)-1 {
		t.Errorf("since=1 gave %d samples", len(got))
	}

	code, stopped := call(t, srv, "POST", "/api/bench/stop", `{}`)
	summary, _ := stopped["summary"].(map[string]any)
	if code != 200 || stopped["running"] != false || summary == nil || summary["stopReason"] != "stopped" || summary["id"] != run["id"] {
		t.Fatalf("stop = %d %v", code, stopped)
	}
	for _, k := range []string{"startedAt", "durationSec", "avgPowerW", "peakPowerW", "maxTctlC", "avgFreqMHz", "score", "scoreUnit", "mode", "limits", "load", "threads", "workers"} {
		if _, ok := summary[k]; !ok {
			t.Errorf("summary has no %q", k)
		}
	}
	if h, _ := stopped["history"].([]any); len(h) != 1 {
		t.Fatalf("history after stop = %v", stopped["history"])
	}

	if code, _ := call(t, srv, "DELETE", "/api/bench/history", ""); code != 204 {
		t.Fatalf("clear history = %d", code)
	}
	if _, after := call(t, srv, "GET", "/api/bench", ""); len(after["history"].([]any)) != 0 {
		t.Fatalf("history not cleared: %v", after["history"])
	}
}

func TestBenchMutationsRequireJSON(t *testing.T) {
	srv := benchServer(t)
	for _, c := range []struct{ method, path, body string }{
		{"POST", "/api/bench/start", `{"load":"builtin","threads":"one","durationSec":60}`},
		{"POST", "/api/bench/stop", `{}`},
		{"DELETE", "/api/bench/history", ``},
	} {
		req, _ := http.NewRequest(c.method, srv.URL+c.path, strings.NewReader(c.body))
		req.Header.Set("Content-Type", "text/plain")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusUnsupportedMediaType {
			t.Errorf("%s %s = %d, want 415", c.method, c.path, resp.StatusCode)
		}
	}
	if _, s := call(t, srv, "GET", "/api/bench", ""); s["running"] != false {
		t.Fatal("bench must not start without JSON content type")
	}
}

// An older frontend omits benchStopTempC; saving settings must not reset it.
func TestSettingsBenchStopTemp(t *testing.T) {
	srv := benchServer(t)
	_, s := call(t, srv, "GET", "/api/settings", "")
	if s["benchStopTempC"] != 100.0 {
		t.Fatalf("default benchStopTempC = %v", s["benchStopTempC"])
	}
	body := `{"lang":"en","bounds":{"groups":{"power":{"min":5,"max":80},"temp":{"min":50,"max":100},"current":{"min":1,"max":150},"time":{"min":1,"max":1000},"freq":{"min":100,"max":4000},"ramp":{"min":1,"max":1000}},"warnPowerW":54},"reconcileEnabled":true,"reconcileSec":60`
	if code, out := call(t, srv, "PUT", "/api/settings", body+`,"benchStopTempC":59}`); code != 400 || errCode(out) != "validation" {
		t.Fatalf("59 °C = %d %v", code, out)
	}
	if code, out := call(t, srv, "PUT", "/api/settings", body+`,"benchStopTempC":90}`); code != 200 || out["benchStopTempC"] != 90.0 {
		t.Fatalf("90 °C = %d %v", code, out)
	}
	if code, out := call(t, srv, "PUT", "/api/settings", body+`}`); code != 200 || out["benchStopTempC"] != 90.0 || out["lang"] != "en" {
		t.Fatalf("without field = %d %v", code, out)
	}
}

func TestBenchAPIModeChanges(t *testing.T) {
	srv := benchServer(t)
	if code, out := call(t, srv, "POST", "/api/apply", `{"presetId":"performance"}`); code != 200 {
		t.Fatalf("apply = %d %v", code, out)
	}
	if code, out := call(t, srv, "POST", "/api/bench/start", `{"load":"builtin","threads":"one","durationSec":7200}`); code != 200 {
		t.Fatalf("start = %d %v", code, out)
	}
	changesOf := func(m map[string]any) []any {
		r, _ := m["run"].(map[string]any)
		c, _ := r["changes"].([]any)
		return c
	}
	pollState := func(ok func(map[string]any) bool) map[string]any {
		t.Helper()
		deadline := time.Now().Add(15 * time.Second)
		for time.Now().Before(deadline) {
			if _, st := call(t, srv, "GET", "/api/bench", ""); ok(st) {
				return st
			}
			time.Sleep(5 * time.Millisecond)
		}
		t.Fatal("bench state not reached")
		return nil
	}
	pollState(func(st map[string]any) bool { return st["next"].(float64) >= 2 })
	if c := changesOf(pollState(func(map[string]any) bool { return true })); len(c) != 1 || c[0].(map[string]any)["mode"] != "performance" {
		t.Fatalf("start changes = %v", c)
	}
	if code, out := call(t, srv, "POST", "/api/apply", `{"presetId":"balance"}`); code != 200 {
		t.Fatalf("apply = %d %v", code, out)
	}
	// A change spanning more than one sample (slow machine) may split mode and limits across
	// entries: wait until the last entry reflects the final state.
	isBalance := func(c any) bool {
		ch, _ := c.(map[string]any)
		lim, _ := ch["limits"].(map[string]any)
		return ch["mode"] == "balance" && lim["fast-limit"] == 45.0
	}
	lastOf := func(c []any) any {
		if len(c) == 0 {
			return nil
		}
		return c[len(c)-1]
	}
	checkChanges := func(what string, c []any) {
		t.Helper()
		if len(c) < 2 {
			t.Fatalf("%s changes = %v", what, c)
		}
		first, _ := c[0].(map[string]any)
		last, _ := c[len(c)-1].(map[string]any)
		if first["mode"] != "performance" || !isBalance(last) || last["t"].(float64) <= 0 {
			t.Fatalf("%s changes = %v", what, c)
		}
	}
	st := pollState(func(st map[string]any) bool { return isBalance(lastOf(changesOf(st))) })
	checkChanges("run", changesOf(st))
	pollState(func(st map[string]any) bool { return st["next"].(float64) >= 6 })
	if code, _ := call(t, srv, "POST", "/api/bench/stop", `{}`); code != 200 {
		t.Fatalf("stop = %d", code)
	}
	_, st = call(t, srv, "GET", "/api/bench", "")
	sum := st["summary"].(map[string]any)
	h := st["history"].([]any)[0].(map[string]any)
	sumChanges, _ := sum["changes"].([]any)
	checkChanges("summary", sumChanges)
	histChanges, _ := h["changes"].([]any)
	checkChanges("history", histChanges)
	segs, _ := sum["segments"].([]any)
	if len(segs) != len(sumChanges) || segs[len(segs)-1].(map[string]any)["mode"] != "balance" {
		t.Fatalf("segments = %v", sum["segments"])
	}
	for _, k := range []string{"from", "to", "avgPowerW", "avgTctlC", "avgFreqMHz", "score", "limits"} {
		if _, ok := segs[0].(map[string]any)[k]; !ok {
			t.Fatalf("segment has no %q: %v", k, segs[0])
		}
	}
}
