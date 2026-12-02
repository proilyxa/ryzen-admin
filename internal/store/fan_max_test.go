package store_test

import (
	"os"
	"path/filepath"
	"testing"

	"ryzen-admin/internal/store"
)

// An invalid value in the file reads as unknown (0).
func TestFanMaxRPMSurvivesReopen(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got := st.Get().Fans["it8613:2"].MaxRPM; got != 0 {
		t.Fatalf("new state: fan.maxRpm = %v, want 0 (unknown)", got)
	}
	if err := st.Update(func(s *store.State) error { s.Fans["it8613:2"] = store.FanChannel{MaxRPM: 3100}; return nil }); err != nil {
		t.Fatal(err)
	}
	again, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got := again.Get().Fans["it8613:2"].MaxRPM; got != 3100 {
		t.Errorf("after reopen: fan.maxRpm = %v, want 3100", got)
	}

	bad := t.TempDir()
	if err := os.WriteFile(filepath.Join(bad, "state.json"), []byte(`{"fans":{"it8613:2":{"maxRpm":-5}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	b, err := store.Open(bad)
	if err != nil {
		t.Fatal(err)
	}
	if got := b.Get().Fans["it8613:2"].MaxRPM; got != 0 {
		t.Errorf("negative in file: fan.maxRpm = %v, want 0", got)
	}
}

// 72 °C → 100 %, 84 °C → 78 % becomes 100 %.
func TestFallingCurveFromOldStateRaised(t *testing.T) {
	dir := t.TempDir()
	curve := `[{"tempC":40,"pct":30},{"tempC":72,"pct":100},{"tempC":84,"pct":78}]`
	raw := `{"fanPresets":[{"id":"loud","name":"Громко","mode":"curve","curve":` + curve + `}],` +
		`"fan":{"active":{"mode":"curve","presetId":"loud","curve":` + curve + `}}}`
	if err := os.WriteFile(filepath.Join(dir, "state.json"), []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	s := st.Get()
	if len(s.FanPresets) != 1 || s.FanPresets[0].ID != "loud" {
		t.Fatalf("fan presets = %+v, want the custom one kept", s.FanPresets)
	}
	if c := s.FanPresets[0].Curve; len(c) != 3 || c[1].Pct != 100 || c[2].Pct != 100 || c[0].Pct != 30 {
		t.Errorf("preset curve = %+v, want 30/100/100", c)
	}
	if a := s.LegacyFan.Active; a.Mode != "curve" || a.PresetID != "loud" || len(a.Curve) != 3 || a.Curve[2].Pct != 100 {
		t.Errorf("active = %+v, want the raised curve kept", a)
	}
}
