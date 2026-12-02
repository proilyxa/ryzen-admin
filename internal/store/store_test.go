package store_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"ryzen-admin/internal/bench"
	"ryzen-admin/internal/limits"
	"ryzen-admin/internal/store"
)

func TestFirstRunCreatesDefaults(t *testing.T) {
	dir := t.TempDir()

	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}

	raw, err := os.ReadFile(filepath.Join(dir, "state.json"))
	if err != nil {
		t.Fatalf("state.json not written: %v", err)
	}
	var onDisk store.State
	if err := json.Unmarshal(raw, &onDisk); err != nil {
		t.Fatalf("state.json is not JSON: %v", err)
	}

	for name, s := range map[string]store.State{"Get": st.Get(), "disk": onDisk} {
		if s.Active.Kind != "none" || s.AppliedAt != nil || s.RestoredAt != nil {
			t.Errorf("%s: active=%+v appliedAt=%v — nothing must be selected", name, s.Active, s.AppliedAt)
		}
		if s.Settings.Lang != "ru" || !s.Settings.ReconcileEnabled || s.Settings.ReconcileSec != 60 {
			t.Errorf("%s: settings = %+v", name, s.Settings)
		}
		if p := s.Settings.Bounds.Groups[limits.GroupPower]; p != (limits.Range{Min: 5, Max: 80}) || s.Settings.Bounds.WarnPowerW != 54 {
			t.Errorf("%s: bounds = %+v", name, s.Settings.Bounds)
		}
		want := map[string]map[string]float64{
			"eco":         {"stapm-limit": 15, "fast-limit": 20, "slow-limit": 15, "tctl-temp": 80},
			"balance":     {"stapm-limit": 35, "fast-limit": 45, "slow-limit": 35, "tctl-temp": 85},
			"performance": {"stapm-limit": 54, "fast-limit": 65, "slow-limit": 54, "tctl-temp": 89},
		}
		if len(s.Presets) != 3 {
			t.Fatalf("%s: presets = %+v", name, s.Presets)
		}
		for i, id := range []string{"eco", "balance", "performance"} {
			p := s.Presets[i]
			if p.ID != id || !p.Builtin || !maps.Equal(p.Set.Values, want[id]) {
				t.Errorf("%s: preset %d = %+v, want %s %v", name, i, p, id, want[id])
			}
		}
	}
}

func TestUpdatePersistsAndErrorWritesNothing(t *testing.T) {
	dir := t.TempDir()
	st, _ := store.Open(dir)

	err := st.Update(func(s *store.State) error {
		s.Settings.Lang = "en"
		s.Active = store.Active{Kind: "preset", PresetID: "eco"}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	boom := errors.New("boom")
	if err := st.Update(func(s *store.State) error {
		s.Settings.Lang = "de"
		s.Presets = nil
		return boom
	}); !errors.Is(err, boom) {
		t.Fatalf("Update error = %v", err)
	}

	reopened, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	for name, s := range map[string]store.State{"memory": st.Get(), "reopened": reopened.Get()} {
		if s.Settings.Lang != "en" || s.Active.PresetID != "eco" || len(s.Presets) != 3 {
			t.Errorf("%s: lang=%q active=%+v presets=%d", name, s.Settings.Lang, s.Active, len(s.Presets))
		}
	}
}

func TestGetReturnsCopy(t *testing.T) {
	st, _ := store.Open(t.TempDir())

	s := st.Get()
	s.Presets[0].Set.Values["stapm-limit"] = 99
	s.Settings.Bounds.Groups[limits.GroupPower] = limits.Range{Min: 1, Max: 2}

	again := st.Get()
	if again.Presets[0].Set.Values["stapm-limit"] != 15 || again.Settings.Bounds.Groups[limits.GroupPower].Max != 80 {
		t.Fatal("Get must return a deep copy")
	}
}

func TestCorruptFileIsMovedAside(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "state.json"), []byte("{not json"), 0o644); err != nil {
		t.Fatal(err)
	}

	st, err := store.Open(dir)
	if err != nil {
		t.Fatalf("Open on corrupt file: %v", err)
	}
	if st.Get().Active.Kind != "none" || len(st.Get().Presets) != 3 {
		t.Fatalf("want defaults, got %+v", st.Get())
	}
	entries, _ := os.ReadDir(dir)
	var broken string
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "state.json.broken-") {
			broken = e.Name()
		}
	}
	if broken == "" {
		t.Fatalf("corrupt file not moved aside: %v", entries)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, broken)); string(b) != "{not json" {
		t.Fatalf("moved file content = %q", b)
	}
}

func TestBuiltinPresetMissingIsRestoredOnOpen(t *testing.T) {
	dir := t.TempDir()
	st, _ := store.Open(dir)
	_ = st.Update(func(s *store.State) error {
		s.Presets = append(s.Presets[1:], store.Preset{ID: "abc", Name: "Мой", Set: limits.Set{Values: map[string]float64{"stapm-limit": 20}}})
		return nil
	})

	reopened, _ := store.Open(dir)
	ids := []string{}
	for _, p := range reopened.Get().Presets {
		ids = append(ids, p.ID)
	}
	if strings.Join(ids, ",") != "eco,balance,performance,abc" {
		t.Fatalf("preset ids = %v, want builtins first then custom", ids)
	}
}

// 90 / 95 °C were above the 8845HS firmware cap.
func TestOldBuiltinDefaultsAreUpgradedOnOpen(t *testing.T) {
	old := map[string]map[string]float64{
		"balance":     {"stapm-limit": 35, "fast-limit": 45, "slow-limit": 35, "tctl-temp": 90},
		"performance": {"stapm-limit": 54, "fast-limit": 65, "slow-limit": 54, "tctl-temp": 95},
	}
	want := map[string]map[string]float64{
		"balance":     {"stapm-limit": 35, "fast-limit": 45, "slow-limit": 35, "tctl-temp": 85},
		"performance": {"stapm-limit": 54, "fast-limit": 65, "slow-limit": 54, "tctl-temp": 89},
	}
	edited := map[string]float64{"stapm-limit": 54, "fast-limit": 65, "slow-limit": 54, "tctl-temp": 92}

	for _, tc := range []struct {
		name        string
		balance     map[string]float64
		performance map[string]float64
		perfMode    limits.PerfMode
		wantBalance map[string]float64
		wantPerf    map[string]float64
	}{
		{"both old", old["balance"], old["performance"], "", want["balance"], want["performance"]},
		{"performance edited", old["balance"], edited, "", want["balance"], edited},
		{"old values but perf mode set", old["balance"], old["performance"], limits.PerfMaxPerf, old["balance"], old["performance"]},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			st, _ := store.Open(dir)
			_ = st.Update(func(s *store.State) error {
				s.Presets[1].Set = limits.Set{Values: maps.Clone(tc.balance), PerfMode: tc.perfMode}
				s.Presets[2].Set = limits.Set{Values: maps.Clone(tc.performance), PerfMode: tc.perfMode}
				return nil
			})

			reopened, err := store.Open(dir)
			if err != nil {
				t.Fatal(err)
			}
			ps := reopened.Get().Presets
			if !maps.Equal(ps[1].Set.Values, tc.wantBalance) || !maps.Equal(ps[2].Set.Values, tc.wantPerf) {
				t.Fatalf("balance = %v, performance = %v; want %v, %v", ps[1].Set.Values, ps[2].Set.Values, tc.wantBalance, tc.wantPerf)
			}
			if ps[1].Set.PerfMode != tc.perfMode || ps[2].Set.PerfMode != tc.perfMode {
				t.Fatalf("perf mode lost: %+v", ps)
			}
		})
	}
}

// History beyond 20 entries is trimmed (oldest last).
func TestBenchSettingsAndHistory(t *testing.T) {
	dir := t.TempDir()
	old := `{"settings":{"lang":"en","reconcileEnabled":true,"reconcileSec":60},"active":{"kind":"none"}}`
	if err := os.WriteFile(filepath.Join(dir, "state.json"), []byte(old), 0o644); err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if s := st.Get(); s.Settings.BenchStopTempC != 100 || s.BenchHistory == nil || len(s.BenchHistory) != 0 {
		t.Fatalf("stop temp = %d history = %v", s.Settings.BenchStopTempC, s.BenchHistory)
	}
	if store.DefaultSettings().BenchStopTempC != 100 {
		t.Fatal("default bench stop temperature must be 100")
	}

	freq := 3500.0
	_ = st.Update(func(s *store.State) error {
		for i := range 25 {
			s.BenchHistory = append(s.BenchHistory, bench.Summary{ID: fmt.Sprint(i), Limits: map[string]float64{"stapm-limit": 35}, AvgFreqMHz: &freq})
		}
		return nil
	})
	got := st.Get().BenchHistory
	got[0].Limits["stapm-limit"] = 1
	if st.Get().BenchHistory[0].Limits["stapm-limit"] != 35 {
		t.Fatal("Get must deep-copy bench history")
	}

	reopened, _ := store.Open(dir)
	h := reopened.Get().BenchHistory
	if len(h) != 20 || h[0].ID != "0" || h[19].ID != "19" || h[0].AvgFreqMHz == nil || *h[0].AvgFreqMHz != 3500 {
		t.Fatalf("history after reopen: len=%d first=%+v", len(h), h[0])
	}
}

// An old file without the undervolt bounds group gets −30…0.
func TestUndervoltStatePersists(t *testing.T) {
	dir := t.TempDir()
	old := `{"settings":{"lang":"ru","reconcileEnabled":true,"reconcileSec":60,"bounds":{"groups":{"power":{"min":5,"max":80}},"warnPowerW":54}},"active":{"kind":"none"}}`
	if err := os.WriteFile(filepath.Join(dir, "state.json"), []byte(old), 0o644); err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	s := st.Get()
	if s.Undervolt.Saved != nil || s.Undervolt.Trial != nil || s.UndervoltPresets == nil || len(s.UndervoltPresets) != 0 {
		t.Fatalf("old file: undervolt = %+v presets = %v", s.Undervolt, s.UndervoltPresets)
	}
	if r := s.Settings.Bounds.Groups[limits.GroupUndervolt]; r != (limits.Range{Min: -30, Max: 0}) {
		t.Fatalf("undervolt bounds = %+v", r)
	}

	n, g := -20, -5
	at := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	_ = st.Update(func(s *store.State) error {
		s.Undervolt.Trial = &store.UndervoltTrial{Undervolt: limits.Undervolt{CoAll: &n, CoGfx: &g}, StartedAt: at}
		s.Undervolt.Saved = &limits.Undervolt{CoAll: &n}
		s.UndervoltPresets = append(s.UndervoltPresets, store.UndervoltPreset{ID: "a", Name: "мягкий", Undervolt: limits.Undervolt{CoAll: &n}, VerifiedAt: &at})
		return nil
	})
	cp := st.Get()
	*cp.Undervolt.Trial.CoAll = 0
	*cp.UndervoltPresets[0].CoAll = 0
	if *st.Get().Undervolt.Trial.CoAll != -20 || *st.Get().UndervoltPresets[0].CoAll != -20 {
		t.Fatal("Get must deep-copy undervolt")
	}

	reopened, _ := store.Open(dir)
	r := reopened.Get()
	if r.Undervolt.Trial == nil || *r.Undervolt.Trial.CoAll != -20 || *r.Undervolt.Trial.CoGfx != -5 || !r.Undervolt.Trial.StartedAt.Equal(at) {
		t.Fatalf("trial after reopen = %+v", r.Undervolt.Trial)
	}
	if r.Undervolt.Saved == nil || *r.Undervolt.Saved.CoAll != -20 || r.Undervolt.Saved.CoGfx != nil {
		t.Fatalf("saved after reopen = %+v", r.Undervolt.Saved)
	}
	if len(r.UndervoltPresets) != 1 || r.UndervoltPresets[0].Name != "мягкий" || r.UndervoltPresets[0].VerifiedAt == nil {
		t.Fatalf("presets after reopen = %+v", r.UndervoltPresets)
	}
}

// An old file without the field reads as "not marked untested".
func TestSavedVerificationPersists(t *testing.T) {
	dir := t.TempDir()
	legacy := `{"settings":{"lang":"ru","reconcileEnabled":true,"reconcileSec":60},"active":{"kind":"none"},"undervolt":{"saved":{"coAll":-12,"coGfx":null}}}`
	if err := os.WriteFile(filepath.Join(dir, "state.json"), []byte(legacy), 0o644); err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if u := st.Get().Undervolt; u.Saved == nil || u.SavedUnverified || u.SavedVerifiedAt != nil {
		t.Fatalf("legacy saved = %+v", u)
	}

	at := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	_ = st.Update(func(s *store.State) error {
		s.Undervolt.SavedVerifiedAt = &at
		return nil
	})
	cp := st.Get()
	*cp.Undervolt.SavedVerifiedAt = time.Time{}
	if !st.Get().Undervolt.SavedVerifiedAt.Equal(at) {
		t.Fatal("Get must copy savedVerifiedAt")
	}
	_ = st.Update(func(s *store.State) error {
		s.Undervolt.SavedUnverified = true
		return nil
	})
	r, _ := store.Open(dir)
	if u := r.Get().Undervolt; !u.SavedUnverified || u.SavedVerifiedAt == nil || !u.SavedVerifiedAt.Equal(at) {
		t.Fatalf("after reopen = %+v", u)
	}
}
