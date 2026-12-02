package store_test

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"ryzen-admin/internal/store"
)

// Old caps without a timestamp count as learned.
func TestOldFirmwareCapsFormatIsReadAsLearned(t *testing.T) {
	dir := t.TempDir()
	old := `{"settings":{"lang":"en","reconcileEnabled":true,"reconcileSec":60},` +
		`"active":{"kind":"preset","presetId":"eco"},` +
		`"firmwareCaps":{"tctl-temp":89.001,"fast-limit":60}}`
	if err := os.WriteFile(filepath.Join(dir, "state.json"), []byte(old), 0o644); err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	s := st.Get()
	want := map[string]store.FirmwareCap{
		"tctl-temp":  {Value: 89.001, Source: store.CapLearned},
		"fast-limit": {Value: 60, Source: store.CapLearned},
	}
	if len(s.FirmwareCaps) != len(want) {
		t.Fatalf("caps = %+v, want %+v", s.FirmwareCaps, want)
	}
	for k, w := range want {
		if got := s.FirmwareCaps[k]; got.Value != w.Value || got.Source != w.Source || got.At != nil {
			t.Fatalf("caps[%s] = %+v, want %+v", k, got, w)
		}
	}
	if s.Settings.Lang != "en" || s.Active.PresetID != "eco" {
		t.Fatalf("the rest of the old file is lost: settings = %+v active = %+v", s.Settings, s.Active)
	}
}

func TestFirmwareCapsPersistWithSourceAndTime(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	_ = st.Update(func(s *store.State) error {
		s.FirmwareCaps["tctl-temp"] = store.FirmwareCap{Value: 85, Source: store.CapManual, At: &at}
		s.FirmwareCaps["fast-limit"] = store.FirmwareCap{Value: 60.5, Source: store.CapLearned, At: &at}
		return nil
	})
	got := st.Get().FirmwareCaps
	*got["tctl-temp"].At = time.Time{}
	if st.Get().FirmwareCaps["tctl-temp"].At.IsZero() {
		t.Fatal("Get must deep-copy cap times")
	}

	reopened, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	caps := reopened.Get().FirmwareCaps
	if c := caps["tctl-temp"]; c.Value != 85 || c.Source != store.CapManual || c.At == nil || !c.At.Equal(at) {
		t.Fatalf("tctl-temp = %+v", c)
	}
	if c := caps["fast-limit"]; c.Value != 60.5 || c.Source != store.CapLearned || c.At == nil || !c.At.Equal(at) {
		t.Fatalf("fast-limit = %+v", c)
	}
}

func TestOldReconcileAttemptsIgnored(t *testing.T) {
	dir := t.TempDir()
	old := `{"settings":{"lang":"en","reconcileEnabled":true,"reconcileSec":90,"reconcileAttempts":5},"active":{"kind":"none"}}`
	if err := os.WriteFile(filepath.Join(dir, "state.json"), []byte(old), 0o644); err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if s := st.Get().Settings; s.Lang != "en" || s.ReconcileSec != 90 || !s.ReconcileEnabled {
		t.Fatalf("settings = %+v", s)
	}
	if err := st.Update(func(*store.State) error { return nil }); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "reconcileAttempts") {
		t.Fatalf("saved state still has reconcileAttempts: %s", raw)
	}
}

// 0 or less becomes 60; large values are kept.
func TestReconcileSecNormalize(t *testing.T) {
	for _, tc := range []struct {
		sec, want int
	}{{1, 1}, {86400, 86400}, {0, 60}, {-3, 60}} {
		dir := t.TempDir()
		js := fmt.Sprintf(`{"settings":{"lang":"ru","reconcileSec":%d}}`, tc.sec)
		if err := os.WriteFile(filepath.Join(dir, "state.json"), []byte(js), 0o644); err != nil {
			t.Fatal(err)
		}
		st, err := store.Open(dir)
		if err != nil {
			t.Fatal(err)
		}
		if got := st.Get().Settings.ReconcileSec; got != tc.want {
			t.Errorf("reconcileSec %d → %d, want %d", tc.sec, got, tc.want)
		}
	}
}
