package store_test

import (
	"os"
	"path/filepath"
	"testing"

	"ryzen-admin/internal/fan"
	"ryzen-admin/internal/store"
)

// BIOS is a mode now, not a built-in fan preset.
func TestOldStateGetsFanDefaults(t *testing.T) {
	dir := t.TempDir()
	old := `{"settings":{"lang":"en","reconcileEnabled":true,"reconcileSec":60,"benchStopTempC":100},
	"presets":[{"id":"eco","builtin":true,"set":{"values":{"stapm-limit":15},"perfMode":""}}],
	"active":{"kind":"none"}}`
	if err := os.WriteFile(filepath.Join(dir, "state.json"), []byte(old), 0o644); err != nil {
		t.Fatal(err)
	}

	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}

	s := st.Get()
	if len(s.FanPresets) != 0 || len(s.Fans) != 0 || s.LegacyFan != nil {
		t.Errorf("fan presets %+v, fans %+v, legacy %+v — want none", s.FanPresets, s.Fans, s.LegacyFan)
	}
}

func TestDanglingFanPresetLinksDropped(t *testing.T) {
	dir := t.TempDir()
	raw := `{"presets":[{"id":"eco","builtin":true,"fanPresetId":"gone","set":{"values":{"stapm-limit":15}}}],
	"active":{"kind":"none"},"fan":{"active":{"mode":"curve","curve":[{"tempC":30,"pct":20},{"tempC":80,"pct":100}],"presetId":"gone"}}}`
	if err := os.WriteFile(filepath.Join(dir, "state.json"), []byte(raw), 0o644); err != nil {
		t.Fatal(err)
	}

	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}

	s := st.Get()
	if s.Presets[0].LegacyFanPresetID != "" {
		t.Errorf("eco fanPresetId = %q, want empty", s.Presets[0].LegacyFanPresetID)
	}
	if a := s.LegacyFan.Active; a.PresetID != "" || a.Mode != fan.ModeCurve || len(a.Curve) != 2 || a.Source != fan.SourceTctl {
		t.Errorf("legacy active = %+v, want the curve kept without the preset, source tctl", a)
	}
}

func TestReadDoesNotWrite(t *testing.T) {
	dir := t.TempDir()
	if _, err := store.Read(dir); err == nil {
		t.Fatal("Read of a missing state.json must fail")
	}
	if _, err := os.Stat(filepath.Join(dir, "state.json")); !os.IsNotExist(err) {
		t.Fatalf("Read created state.json: %v", err)
	}
	st, _ := store.Open(dir)
	_ = st.Update(func(s *store.State) error {
		s.Fans["it8613:2"] = store.FanChannel{BIOS: &fan.Snapshot{AutoCurve: fan.AutoCurve{Start: 30}}}
		return nil
	})
	s, err := store.Read(dir)
	if b := s.Fans["it8613:2"].BIOS; err != nil || b == nil || b.Start != 30 {
		t.Fatalf("Read = %+v, %v", s.Fans, err)
	}
}
