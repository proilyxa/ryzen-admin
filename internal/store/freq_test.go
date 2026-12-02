package store_test

import (
	"testing"
	"time"

	"ryzen-admin/internal/cpufreq"
	"ryzen-admin/internal/store"
)

func fp(v float64) *float64 { return &v }
func bp(v bool) *bool       { return &v }

func TestFreqStatePersists(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if s := st.Get(); !s.Freq.Setting.Empty() || s.Freq.Defaults != nil {
		t.Fatalf("first run: freq = %+v, want empty", s.Freq)
	}
	at := time.Date(2026, 12, 2, 8, 0, 0, 0, time.UTC)
	if err := st.Update(func(s *store.State) error {
		s.Freq.Setting = cpufreq.Setting{MaxMHz: fp(3000), Boost: bp(false), Profile: cpufreq.ProfileBalance}
		s.Freq.Defaults = &store.FreqDefaults{
			Snapshot: cpufreq.Snapshot{Policies: []cpufreq.PolicySnapshot{{Name: "policy0", MaxKHz: 5137904, Boost: bp(true), Governor: "performance", EPP: "performance"}}, GlobalBoost: bp(true)},
			BootID:   "boot-a", At: at,
		}
		s.Freq.WroteBootID = "boot-a"
		s.Presets[0].Freq = &cpufreq.Setting{Profile: cpufreq.ProfileMaxSaving}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	got := st.Get()
	*got.Freq.Setting.MaxMHz = 1
	*got.Freq.Defaults.Policies[0].Boost = false
	got.Presets[0].Freq.Profile = cpufreq.ProfilePerformance
	if s := st.Get(); *s.Freq.Setting.MaxMHz != 3000 || !*s.Freq.Defaults.Policies[0].Boost || s.Presets[0].Freq.Profile != cpufreq.ProfileMaxSaving {
		t.Fatal("Get must return a deep copy of freq state")
	}

	again, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	s := again.Get()
	if s.Freq.Setting.MaxMHz == nil || *s.Freq.Setting.MaxMHz != 3000 || s.Freq.Setting.Profile != cpufreq.ProfileBalance ||
		s.Freq.Defaults == nil || s.Freq.Defaults.BootID != "boot-a" || !s.Freq.Defaults.At.Equal(at) || len(s.Freq.Defaults.Policies) != 1 ||
		s.Freq.WroteBootID != "boot-a" {
		t.Fatalf("after reopen: freq = %+v", s.Freq)
	}
	if s.Presets[0].Freq == nil || s.Presets[0].Freq.Profile != cpufreq.ProfileMaxSaving {
		t.Fatalf("builtin preset freq after reopen = %+v", s.Presets[0].Freq)
	}
}
