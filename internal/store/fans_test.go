package store_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"ryzen-admin/internal/fan"
	"ryzen-admin/internal/store"
)

const singleFanState = `{
 "settings":{"lang":"ru","reconcileEnabled":true,"reconcileSec":60,"benchStopTempC":100,
  "fanTempSource":"chip3","fanMinPct":30,"fanEmergencyC":80},
 "presets":[
  {"id":"eco","builtin":true,"set":{"values":{"stapm-limit":15},"perfMode":""},"fanPresetId":"bios"},
  {"id":"p1","name":"Мой","builtin":false,"set":{"values":{"stapm-limit":20},"perfMode":""},"fanPresetId":"quiet"}],
 "active":{"kind":"none"},
 "fanPresets":[
  {"id":"bios","name":"","builtin":true,"mode":"bios"},
  {"id":"quiet","name":"Тихо","builtin":false,"mode":"curve","curve":[{"tempC":40,"pct":20},{"tempC":80,"pct":70}]}],
 "fan":{"active":{"mode":"curve","curve":[{"tempC":40,"pct":20},{"tempC":80,"pct":70}],"presetId":"quiet"},
  "selected":true,"bios":{"start":30,"slope":24,"point1TempC":30,"point1HystC":29,"point2TempC":40,"point3TempC":85,"channelsTemp":3,"chip":"it8613","channel":2,"at":"2026-12-01T10:00:00Z"},
  "wroteBootId":"b1","maxRpm":3000}
}`

func openRaw(t *testing.T, raw string) (*store.Store, string) {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "state.json"), []byte(raw), 0o644); err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	return st, dir
}

// After MigrateLegacyFan the fan block is channel it8613:2 and limits-preset references
// become that fan's setting ("bios" becomes BIOS mode).
func TestMigrateSingleFanState(t *testing.T) {
	st, dir := openRaw(t, singleFanState)

	s := st.Get()
	settings, _ := json.Marshal(s.Settings)
	for _, key := range []string{"fanMinPct", "fanEmergencyC", "fanTempSource"} {
		if strings.Contains(string(settings), key) {
			t.Errorf("settings still has %s: %s", key, settings)
		}
	}
	if len(s.FanPresets) != 1 || s.FanPresets[0].ID != "quiet" || s.FanPresets[0].Source != fan.SourceChip3 || s.FanPresets[0].FanID != "" {
		t.Errorf("fan presets = %+v, want quiet only (common, source chip3)", s.FanPresets)
	}

	if err := st.MigrateLegacyFan("it8613:2"); err != nil {
		t.Fatal(err)
	}

	again, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	s = again.Get()
	ch, ok := s.Fans["it8613:2"]
	if !ok {
		t.Fatalf("fans = %+v, want it8613:2", s.Fans)
	}
	if ch.Active.Mode != fan.ModeCurve || ch.Active.Source != fan.SourceChip3 || ch.Active.PresetID != "quiet" || !ch.Selected {
		t.Errorf("channel active = %+v selected %v, want curve chip3 preset quiet, selected", ch.Active, ch.Selected)
	}
	if ch.BIOS == nil || ch.BIOS.Start != 30 || ch.WroteBootID != "b1" || ch.MaxRPM != 3000 {
		t.Errorf("channel = %+v, want BIOS snapshot, wroteBootId b1, maxRpm 3000", ch)
	}
	if got := s.Presets[0].Fans["it8613:2"]; got.Mode != fan.ModeBIOS || got.PresetID != "" {
		t.Errorf("eco fans = %+v, want it8613:2 → mode bios", s.Presets[0].Fans)
	}
	if got := s.Presets[3].Fans["it8613:2"]; got.PresetID != "quiet" {
		t.Errorf("p1 fans = %+v, want it8613:2 → quiet", s.Presets[3].Fans)
	}
	raw, _ := os.ReadFile(filepath.Join(dir, "state.json"))
	if strings.Contains(string(raw), `"fanPresetId"`) || strings.Contains(string(raw), `"fan":`) {
		t.Errorf("state.json still has legacy fan fields:\n%s", raw)
	}
}

func TestMigrateBIOSPresetToMode(t *testing.T) {
	st, _ := openRaw(t, `{"active":{"kind":"none"},"fanPresets":[{"id":"bios","builtin":true,"mode":"bios"}],
	"fan":{"active":{"mode":"bios","presetId":"bios"},"bios":null}}`)

	if err := st.MigrateLegacyFan("it8613:2"); err != nil {
		t.Fatal(err)
	}

	s := st.Get()
	if ch := s.Fans["it8613:2"]; ch.Active.Mode != fan.ModeBIOS || ch.Active.PresetID != "" {
		t.Errorf("channel active = %+v, want bios without preset", ch.Active)
	}
	if len(s.FanPresets) != 0 {
		t.Errorf("fan presets = %+v, want none (no builtin)", s.FanPresets)
	}
}

func TestFansSurviveReopenAndDanglingDropped(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	fixed := 40.0
	err = st.Update(func(s *store.State) error {
		s.FanPresets = append(s.FanPresets,
			store.FanPreset{ID: "quiet", Name: "Тихо", Config: fan.Config{Mode: fan.ModeFixed, FixedPct: &fixed}},
			store.FanPreset{ID: "f3", Name: "Третий", FanID: "it8613:3", Config: fan.Config{Mode: fan.ModeFixed, FixedPct: &fixed}})
		s.Fans = map[string]store.FanChannel{"it8613:2": {Name: "CPU", Active: store.FanActive{Config: fan.Config{Mode: fan.ModeFixed, FixedPct: &fixed}, PresetID: "quiet"}, Seen: true}}
		s.Presets[0].Fans = map[string]store.FanChoice{
			"it8613:2": {PresetID: "quiet"}, "it8613:3": {PresetID: "gone"}, "nct:1": {PresetID: "f3"}, "x:1": {Mode: fan.ModeFixed},
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	again, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}

	s := again.Get()
	if ch := s.Fans["it8613:2"]; ch.Name != "CPU" || !ch.Seen || ch.Active.PresetID != "quiet" {
		t.Errorf("channel = %+v", ch)
	}
	if len(s.FanPresets) != 2 || s.FanPresets[1].FanID != "it8613:3" {
		t.Errorf("fan presets = %+v", s.FanPresets)
	}
	if got := s.Presets[0].Fans; len(got) != 1 || got["it8613:2"].PresetID != "quiet" {
		t.Errorf("eco fans = %+v, want only it8613:2 → quiet", got)
	}
}
