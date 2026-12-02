package store_test

import (
	"testing"
	"time"

	"ryzen-admin/internal/store"
)

func TestFactoryAndLastApplyBootPersist(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if s := st.Get(); s.Factory != nil || s.LastApplyBootID != "" {
		t.Fatalf("first run: factory=%+v lastApplyBootId=%q, want none", s.Factory, s.LastApplyBootID)
	}
	at := time.Date(2026, 11, 30, 8, 0, 0, 0, time.UTC)
	if err := st.Update(func(s *store.State) error {
		s.Factory = &store.Factory{Values: map[string]float64{"stapm-limit": 45, "fast-limit": 54}, BootID: "boot-a", At: at}
		s.LastApplyBootID = "boot-a"
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	got := st.Get()
	got.Factory.Values["stapm-limit"] = 999
	if st.Get().Factory.Values["stapm-limit"] != 45 {
		t.Fatal("Get must return a deep copy of factory values")
	}

	again, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	s := again.Get()
	if s.Factory == nil || s.Factory.BootID != "boot-a" || !s.Factory.At.Equal(at) ||
		s.Factory.Values["stapm-limit"] != 45 || s.Factory.Values["fast-limit"] != 54 || s.LastApplyBootID != "boot-a" {
		t.Fatalf("after reopen: factory=%+v lastApplyBootId=%q", s.Factory, s.LastApplyBootID)
	}
}

// Without this, startup and reconcile would stop maintaining the factory mode.
func TestFactoryModeSurvivesReopen(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Update(func(s *store.State) error {
		s.Active = store.Active{Kind: store.KindPreset, PresetID: "factory"}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	again, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if a := again.Get().Active; a.Kind != store.KindPreset || a.PresetID != "factory" {
		t.Fatalf("active after reopen = %+v, want preset/factory", a)
	}
}
