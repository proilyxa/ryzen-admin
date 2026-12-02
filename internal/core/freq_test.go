package core_test

import (
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"ryzen-admin/internal/bench"
	"ryzen-admin/internal/core"
	"ryzen-admin/internal/cpufreq"
	"ryzen-admin/internal/limits"
	"ryzen-admin/internal/store"
)

// 4 policies instead of the host's 16: enough for the rules.
type cpuTree struct{ root string }

const cpuPolicies = 4

func newCPUTree(t *testing.T) cpuTree {
	t.Helper()
	tr := cpuTree{root: t.TempDir()}
	for i := range cpuPolicies {
		d := "cpufreq/policy" + strconv.Itoa(i) + "/"
		for name, v := range map[string]string{
			"cpuinfo_min_freq": "419421", "cpuinfo_max_freq": "5137904", "amd_pstate_lowest_nonlinear_freq": "1100980",
			"scaling_max_freq": "5137904", "scaling_cur_freq": "3000000", "scaling_driver": "amd-pstate-epp",
			"scaling_governor": "performance", "scaling_available_governors": "performance powersave",
			"energy_performance_preference": "performance", "energy_performance_available_preferences": "performance",
			"boost": "1",
		} {
			tr.put(t, d+name, v)
		}
	}
	tr.put(t, "cpufreq/boost", "1")
	return tr
}

func (tr cpuTree) put(t *testing.T, rel, v string) {
	t.Helper()
	p := filepath.Join(tr.root, rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(v+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

func (tr cpuTree) all(t *testing.T, name string) string {
	t.Helper()
	var first string
	for i := range cpuPolicies {
		raw, err := os.ReadFile(filepath.Join(tr.root, "cpufreq", "policy"+strconv.Itoa(i), name))
		if err != nil {
			t.Fatal(err)
		}
		v := strings.TrimSpace(string(raw))
		if i == 0 {
			first = v
		} else if v != first {
			return "mixed"
		}
	}
	return first
}

func (tr cpuTree) setAll(t *testing.T, name, v string) {
	t.Helper()
	for i := range cpuPolicies {
		tr.put(t, "cpufreq/policy"+strconv.Itoa(i)+"/"+name, v)
	}
}

func limitsSet(stapm, fast, slow, tctl float64) limits.Set {
	return limits.Set{Values: map[string]float64{"stapm-limit": stapm, "fast-limit": fast, "slow-limit": slow, "tctl-temp": tctl}}
}

func fptr(v float64) *float64 { return &v }
func bptr(v bool) *bool       { return &v }

func freqService(t *testing.T, st *store.Store, fs cpufreq.FS, h *host) *core.Service {
	t.Helper()
	return core.New(newBoard(), st, slog.New(slog.NewTextHandler(io.Discard, nil)),
		core.WithBootIDPath(h.path), core.WithCPUFreq(cpufreq.New(fs)))
}

func TestFreqDefaultsCapturedBeforeFirstWrite(t *testing.T) {
	tr := newCPUTree(t)
	h := newHost(t, "boot-a")
	st := openStore(t, t.TempDir())
	if err := st.Update(func(s *store.State) error {
		s.Freq.Setting = cpufreq.Setting{MaxMHz: fptr(3000)}
		s.Freq.WroteBootID = "boot-old"
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	runFor(freqService(t, st, cpufreq.DirFS(tr.root), h), 50*time.Millisecond)

	d := st.Get().Freq.Defaults
	if d == nil || d.BootID != "boot-a" || len(d.Policies) != cpuPolicies || d.Policies[0].MaxKHz != 5137904 || d.At.IsZero() {
		t.Fatalf("defaults = %+v, want snapshot of boot-a with 5137904", d)
	}
	if v := tr.all(t, "scaling_max_freq"); v != "3000000" {
		t.Fatalf("scaling_max_freq = %s, want saved 3000 MHz applied on start", v)
	}
	if w := st.Get().Freq.WroteBootID; w != "boot-a" {
		t.Fatalf("wroteBootId = %q, want boot-a", w)
	}
	at := d.At

	// Restart in the same boot: sysfs already holds our 3000, which are not the defaults.
	runFor(freqService(t, st, cpufreq.DirFS(tr.root), h), 50*time.Millisecond)
	if d := st.Get().Freq.Defaults; d.Policies[0].MaxKHz != 5137904 || !d.At.Equal(at) {
		t.Fatalf("defaults after restart = %+v, want kept", d)
	}

	h.reboot(t, "boot-b")
	tr.setAll(t, "scaling_max_freq", "4500000")
	runFor(freqService(t, st, cpufreq.DirFS(tr.root), h), 50*time.Millisecond)
	if d := st.Get().Freq.Defaults; d.BootID != "boot-b" || d.Policies[0].MaxKHz != 4500000 {
		t.Fatalf("defaults after reboot = %+v, want 4500000 from boot-b", d)
	}
	if v := tr.all(t, "scaling_max_freq"); v != "3000000" {
		t.Fatalf("scaling_max_freq after reboot = %s, want 3000000", v)
	}
}

func TestFreqApplySurvivesRestart(t *testing.T) {
	tr := newCPUTree(t)
	h := newHost(t, "boot-a")
	st := openStore(t, t.TempDir())
	svc := freqService(t, st, cpufreq.DirFS(tr.root), h)
	runFor(svc, 20*time.Millisecond)

	set := cpufreq.Setting{MaxMHz: fptr(3500), Boost: bptr(false), Profile: cpufreq.ProfileSaving}
	out, err := svc.ApplyFreq(set)
	if err != nil {
		t.Fatal(err)
	}
	if !out.Managed || !out.Setting.Equal(set) || out.Profile != cpufreq.ProfileSaving || len(out.Mismatch) != 0 {
		t.Fatalf("apply result = %+v", out)
	}
	if tr.all(t, "scaling_max_freq") != "3500000" || tr.all(t, "boost") != "0" || tr.all(t, "scaling_governor") != "powersave" ||
		tr.all(t, "energy_performance_preference") != "balance_power" {
		t.Fatalf("sysfs: max %s boost %s gov %s epp %s", tr.all(t, "scaling_max_freq"), tr.all(t, "boost"),
			tr.all(t, "scaling_governor"), tr.all(t, "energy_performance_preference"))
	}

	h.reboot(t, "boot-b")
	tr = newCPUTree(t) // after boot the kernel has its own values
	runFor(freqService(t, st, cpufreq.DirFS(tr.root), h), 50*time.Millisecond)
	if tr.all(t, "scaling_max_freq") != "3500000" || tr.all(t, "energy_performance_preference") != "balance_power" {
		t.Fatalf("after reboot: max %s epp %s, want saved setting", tr.all(t, "scaling_max_freq"), tr.all(t, "energy_performance_preference"))
	}
}

func TestFreqApplyValidation(t *testing.T) {
	tr := newCPUTree(t)
	svc := freqService(t, openStore(t, t.TempDir()), cpufreq.DirFS(tr.root), newHost(t, "boot-a"))
	_, err := svc.ApplyFreq(cpufreq.Setting{MaxMHz: fptr(9000)})
	if !hasField(err, "maxMHz", "out_of_range") {
		t.Fatalf("err = %v, want maxMHz out_of_range", err)
	}
	if v := tr.all(t, "scaling_max_freq"); v != "5137904" {
		t.Fatalf("written despite validation: %s", v)
	}
	noFreq := core.New(newBoard(), openStore(t, t.TempDir()), nil, core.WithCPUFreq(cpufreq.New(cpufreq.DirFS(t.TempDir()))))
	if _, err := noFreq.ApplyFreq(cpufreq.Setting{Boost: bptr(true)}); !errors.Is(err, core.ErrFreqUnavailable) {
		t.Fatalf("err = %v, want ErrFreqUnavailable", err)
	}
	if st := noFreq.Freq(); st.Available {
		t.Fatalf("freq without cpufreq = %+v", st)
	}
}

func TestFreqResetRestoresDefaultsAndStopsManaging(t *testing.T) {
	tr := newCPUTree(t)
	h := newHost(t, "boot-a")
	st := openStore(t, t.TempDir())
	svc := freqService(t, st, cpufreq.DirFS(tr.root), h)
	runFor(svc, 20*time.Millisecond)
	if _, err := svc.ApplyFreq(cpufreq.Setting{MaxMHz: fptr(2500), Boost: bptr(false), Profile: cpufreq.ProfileMaxSaving}); err != nil {
		t.Fatal(err)
	}

	out, err := svc.ResetFreq()
	if err != nil {
		t.Fatal(err)
	}

	if out.Managed || !out.Setting.Empty() || !st.Get().Freq.Setting.Empty() {
		t.Fatalf("after reset managed=%v setting=%+v", out.Managed, st.Get().Freq.Setting)
	}
	if tr.all(t, "scaling_max_freq") != "5137904" || tr.all(t, "boost") != "1" || tr.all(t, "scaling_governor") != "performance" {
		t.Fatalf("sysfs after reset: max %s boost %s gov %s", tr.all(t, "scaling_max_freq"), tr.all(t, "boost"), tr.all(t, "scaling_governor"))
	}
	if out.Defaults == nil || out.Defaults.MaxMHz == nil || *out.Defaults.MaxMHz != 5137.904 || out.Defaults.BootID != "boot-a" {
		t.Fatalf("defaults view = %+v", out.Defaults)
	}

	tr.setAll(t, "scaling_max_freq", "2000000") // someone else
	runFor(freqService(t, st, cpufreq.DirFS(tr.root), h), 50*time.Millisecond)
	svc2 := freqService(t, st, cpufreq.DirFS(tr.root), h)
	svc2.Reconcile(ctx)
	if v := tr.all(t, "scaling_max_freq"); v != "2000000" {
		t.Fatalf("scaling_max_freq = %s, want untouched after reset", v)
	}
}

func TestFreqResetWithoutSnapshotFallsBack(t *testing.T) {
	tr := newCPUTree(t)
	tr.setAll(t, "scaling_max_freq", "2000000")
	tr.setAll(t, "boost", "0")
	tr.setAll(t, "scaling_governor", "powersave")
	tr.setAll(t, "energy_performance_preference", "power")
	st := openStore(t, t.TempDir())
	svc := freqService(t, st, cpufreq.DirFS(tr.root), newHost(t, "boot-a"))

	if _, err := svc.ResetFreq(); err != nil {
		t.Fatal(err)
	}

	if tr.all(t, "scaling_max_freq") != "5137904" || tr.all(t, "boost") != "1" || tr.all(t, "scaling_governor") != "performance" {
		t.Fatalf("sysfs: max %s boost %s gov %s", tr.all(t, "scaling_max_freq"), tr.all(t, "boost"), tr.all(t, "scaling_governor"))
	}
	if !st.Get().Freq.Setting.Empty() {
		t.Fatalf("setting = %+v, want empty", st.Get().Freq.Setting)
	}
}

// stuckFS silently ignores scaling_max_freq writes, like refusing firmware.
type stuckFS struct {
	cpufreq.FS
	mu    sync.Mutex
	stuck bool
}

func (s *stuckFS) WriteFile(name string, data []byte) error {
	s.mu.Lock()
	stuck := s.stuck
	s.mu.Unlock()
	if stuck && strings.HasSuffix(name, "/scaling_max_freq") {
		return nil
	}
	return s.FS.WriteFile(name, data)
}

func TestFreqReconcileRestoresAndReportsNotAccepted(t *testing.T) {
	tr := newCPUTree(t)
	fs := &stuckFS{FS: cpufreq.DirFS(tr.root)}
	svc := freqService(t, openStore(t, t.TempDir()), fs, newHost(t, "boot-a"))
	if _, err := svc.ApplyFreq(cpufreq.Setting{MaxMHz: fptr(3000), Profile: cpufreq.ProfileBalance}); err != nil {
		t.Fatal(err)
	}
	tr.put(t, "cpufreq/policy2/scaling_max_freq", "5137904")
	tr.put(t, "cpufreq/policy1/scaling_governor", "performance")

	svc.Reconcile(ctx)

	if tr.all(t, "scaling_max_freq") != "3000000" || tr.all(t, "scaling_governor") != "powersave" {
		t.Fatalf("not restored: max %s gov %s", tr.all(t, "scaling_max_freq"), tr.all(t, "scaling_governor"))
	}

	fs.mu.Lock()
	fs.stuck = true
	fs.mu.Unlock()
	tr.setAll(t, "scaling_max_freq", "5137904")
	for range 2 {
		svc.Reconcile(ctx)
	}
	if na := svc.Status(ctx).NotAccepted; len(na) != 0 {
		t.Fatalf("not accepted after 2 passes = %+v, want none yet", na)
	}
	svc.Reconcile(ctx)
	na := svc.Status(ctx).NotAccepted
	if len(na) != 1 || na[0].Key != "freq.maxMHz" || na[0].Requested != 3000 || na[0].Actual != 5137.904 || na[0].Since.IsZero() {
		t.Fatalf("not accepted = %+v, want freq.maxMHz 3000 → 5137.904", na)
	}

	fs.mu.Lock()
	fs.stuck = false
	fs.mu.Unlock()
	svc.Reconcile(ctx)
	if na := svc.Status(ctx).NotAccepted; len(na) != 0 {
		t.Fatalf("not accepted after it took = %+v", na)
	}
}

func TestPresetWithFreq(t *testing.T) {
	tr := newCPUTree(t)
	st := openStore(t, t.TempDir())
	svc := freqService(t, st, cpufreq.DirFS(tr.root), newHost(t, "boot-a"))
	if _, err := svc.ApplyFreq(cpufreq.Setting{MaxMHz: fptr(4000), Boost: bptr(true), Profile: cpufreq.ProfilePerformance}); err != nil {
		t.Fatal(err)
	}
	p, err := svc.CreatePresetWith("Тихо", limitsSet(15, 20, 15, 80), nil, &cpufreq.Setting{Profile: cpufreq.ProfileSaving, Boost: bptr(false)})
	if err != nil {
		t.Fatal(err)
	}

	if _, err := svc.ApplyPreset(ctx, p.ID); err != nil {
		t.Fatal(err)
	}

	if tr.all(t, "scaling_governor") != "powersave" || tr.all(t, "energy_performance_preference") != "balance_power" || tr.all(t, "boost") != "0" {
		t.Fatalf("sysfs: gov %s epp %s boost %s", tr.all(t, "scaling_governor"), tr.all(t, "energy_performance_preference"), tr.all(t, "boost"))
	}
	want := cpufreq.Setting{MaxMHz: fptr(4000), Boost: bptr(false), Profile: cpufreq.ProfileSaving}
	if got := svc.Freq().Setting; !got.Equal(want) {
		t.Fatalf("held setting = %+v, want %+v", got, want)
	}

	if _, err := svc.CreatePresetWith("Плохой", limitsSet(15, 20, 15, 80), nil, &cpufreq.Setting{MaxMHz: fptr(100)}); !hasField(err, "freq.maxMHz", "out_of_range") {
		t.Fatalf("err = %v, want freq.maxMHz out_of_range", err)
	}
	empty := cpufreq.Setting{}
	up, err := svc.UpdatePresetWith(p.ID, nil, nil, nil, &empty)
	if err != nil || up.Freq != nil {
		t.Fatalf("clear freq: %+v, %v", up.Freq, err)
	}
	if b, err := svc.UpdatePresetWith("eco", nil, nil, nil, &cpufreq.Setting{Profile: cpufreq.ProfileMaxSaving}); err != nil || b.Freq == nil || b.Freq.Profile != cpufreq.ProfileMaxSaving {
		t.Fatalf("builtin freq: %+v, %v", b.Freq, err)
	}
}

func TestBenchRecordsFreqChange(t *testing.T) {
	tr := newCPUTree(t)
	st := openStore(t, t.TempDir())
	opts := bench.Options{Fake: true, StressNgPath: filepath.Join(t.TempDir(), "none"), Second: 5 * time.Millisecond}
	svc := core.New(newBoard(), st, slog.New(slog.NewTextHandler(io.Discard, nil)), core.WithBench(opts), core.WithCPUFreq(cpufreq.New(cpufreq.DirFS(tr.root))))

	run, err := svc.BenchStart(ctx, bench.Request{Load: bench.LoadBuiltin, Threads: bench.ThreadsOne, DurationSec: 7200})
	if err != nil {
		t.Fatal(err)
	}
	if run.Freq == nil || run.Freq.MaxMHz == nil || *run.Freq.MaxMHz != 5137.904 || run.Freq.Profile != cpufreq.ProfilePerformance ||
		len(run.Changes) != 1 || run.Changes[0].Freq == nil || run.Changes[0].Freq.Profile != cpufreq.ProfilePerformance {
		t.Fatalf("start: freq %+v changes %+v", run.Freq, run.Changes)
	}
	waitFor(t, func() bool { return svc.BenchSnapshot(0).Next >= 3 })
	if _, err := svc.ApplyFreq(cpufreq.Setting{MaxMHz: fptr(3000), Profile: cpufreq.ProfileBalance}); err != nil {
		t.Fatal(err)
	}
	// Frequency is written in parts: if the write takes longer than one sample (slow machine;
	// a sample here is 5 ms), there may be an intermediate record between start and final
	// state. Wait until the last record is the final state.
	isTarget := func(c bench.Change) bool {
		return c.Freq != nil && c.Freq.MaxMHz != nil && *c.Freq.MaxMHz == 3000 && c.Freq.Profile == cpufreq.ProfileBalance
	}
	waitFor(t, func() bool {
		r := svc.BenchSnapshot(0).Run
		return r != nil && len(r.Changes) >= 2 && isTarget(r.Changes[len(r.Changes)-1])
	})
	svc.BenchStop()

	changes := svc.BenchSnapshot(0).Run.Changes
	if len(changes) < 2 || changes[0].Freq == nil || changes[0].Freq.Profile != cpufreq.ProfilePerformance {
		t.Fatalf("changes = %+v", changes)
	}
	if c := changes[len(changes)-1]; c.T <= 0 || !isTarget(c) {
		t.Fatalf("change = %+v freq %+v", c, c.Freq)
	}
	if sum := st.Get().BenchHistory[0]; sum.Freq == nil || *sum.Freq.MaxMHz != 5137.904 || len(sum.Changes) < 2 || !isTarget(sum.Changes[len(sum.Changes)-1]) {
		t.Fatalf("summary freq = %+v changes %+v", sum.Freq, sum.Changes)
	}
}
