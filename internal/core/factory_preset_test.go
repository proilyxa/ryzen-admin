package core_test

import (
	"errors"
	"maps"
	"testing"
	"time"

	"ryzen-admin/internal/core"
	"ryzen-admin/internal/store"
)

// Real host values: times float, skin-temp reads 0, vrmmax-current 300 A exceeds the 250 A limit.
var hostFactory = map[string]float64{
	"stapm-limit": 54, "fast-limit": 65, "slow-limit": 54, "tctl-temp": 89.001,
	"apu-slow-limit": 54, "vrm-current": 70, "vrmsoc-current": 18, "vrmmax-current": 300, "vrmsocmax-current": 26,
	"stapm-time": 210.637, "slow-time": 4.982, "apu-skin-temp": 0, "dgpu-skin-temp": 0,
}

// 89.001 °C becomes 89; the out-of-range key, times and skin-temp are dropped.
var hostFactorySet = map[string]float64{
	"stapm-limit": 54, "fast-limit": 65, "slow-limit": 54, "tctl-temp": 89,
	"apu-slow-limit": 54, "vrm-current": 70, "vrmsoc-current": 18, "vrmsocmax-current": 26,
}

func withFactory(t *testing.T, st *store.Store, values map[string]float64) {
	t.Helper()
	if err := st.Update(func(s *store.State) error {
		s.Factory = &store.Factory{Values: maps.Clone(values), BootID: "boot-a", At: time.Date(2026, 12, 1, 7, 0, 0, 0, time.UTC)}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func lastApply(t *testing.T, b *board) map[string]float64 {
	t.Helper()
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.applies) == 0 {
		t.Fatal("nothing applied")
	}
	return b.applies[len(b.applies)-1].Values
}

func TestFactoryPresetAppliesReadLimitsOnly(t *testing.T) {
	b := newBoard()
	b.ceil = map[string]float64{"tctl-temp": 89.001}
	svc, st := newService(t, b)
	withFactory(t, st, hostFactory)

	out, err := svc.ApplyPreset(ctx, "factory")
	if err != nil {
		t.Fatal(err)
	}

	if got := lastApply(t, b); !maps.Equal(got, hostFactorySet) {
		t.Fatalf("sent %v, want %v", got, hostFactorySet)
	}
	if len(out.Mismatch) != 0 || len(out.Failed) != 0 {
		t.Fatalf("outcome = %+v, want everything accepted", out)
	}
	if a := st.Get().Active; a.Kind != store.KindPreset || a.PresetID != "factory" {
		t.Fatalf("active = %+v, want preset/factory", a)
	}
	s := svc.Status(ctx)
	if s.FactorySet == nil || !maps.Equal(s.FactorySet.Values, hostFactorySet) {
		t.Fatalf("status factorySet = %+v, want %v", s.FactorySet, hostFactorySet)
	}
	if s.Desired == nil || !maps.Equal(s.Desired.Values, hostFactorySet) || len(s.Mismatch) != 0 {
		t.Fatalf("status desired = %+v mismatch = %v", s.Desired, s.Mismatch)
	}
	if ws := svc.Warnings(*s.FactorySet); len(ws) != 0 {
		t.Fatalf("warnings for factory values = %+v, want none", ws)
	}
}

func TestFactoryPresetUnknownUntilRead(t *testing.T) {
	b := newBoard()
	svc, st := newService(t, b)

	_, err := svc.ApplyPreset(ctx, "factory")

	if !errors.Is(err, core.ErrFactoryUnknown) {
		t.Fatalf("err = %v, want ErrFactoryUnknown", err)
	}
	if b.applyCount() != 0 || st.Get().Active.Kind != store.KindNone {
		t.Fatalf("applies = %d active = %+v, want nothing", b.applyCount(), st.Get().Active)
	}
	if s := svc.Status(ctx); s.FactorySet != nil {
		t.Fatalf("factorySet = %+v, want null", s.FactorySet)
	}

	withFactory(t, st, map[string]float64{"stapm-time": 200, "apu-skin-temp": 0})
	if _, err := svc.ApplyPreset(ctx, "factory"); !errors.Is(err, core.ErrFactoryUnknown) {
		t.Fatalf("only times: err = %v, want ErrFactoryUnknown", err)
	}
}

func TestFactoryPresetHeldByReconcile(t *testing.T) {
	b := newBoard()
	svc, st := newService(t, b)
	withFactory(t, st, hostFactory)
	if _, err := svc.ApplyPreset(ctx, "factory"); err != nil {
		t.Fatal(err)
	}

	b.set("stapm-limit", 25)
	svc.Reconcile(ctx)
	if b.limits["stapm-limit"] != 54 {
		t.Fatalf("after reconcile stapm = %v, want 54", b.limits["stapm-limit"])
	}

	newer := maps.Clone(hostFactory)
	newer["stapm-limit"] = 45
	withFactory(t, st, newer)
	if d, ok := svc.Desired(); !ok || d.Values["stapm-limit"] != 45 {
		t.Fatalf("desired = %+v %v, want stapm 45 from the current factory values", d, ok)
	}
	svc.Reconcile(ctx)
	if b.limits["stapm-limit"] != 45 {
		t.Fatalf("after re-read stapm = %v, want 45", b.limits["stapm-limit"])
	}
}

func TestFactoryPresetAppliedOnStart(t *testing.T) {
	b := newBoard()
	h := newHost(t, "boot-a")
	dir := t.TempDir()
	st := openStore(t, dir)
	withFactory(t, st, hostFactory)
	if err := st.Update(func(s *store.State) error {
		s.Active = store.Active{Kind: store.KindPreset, PresetID: "factory"}
		s.LastApplyBootID = "boot-a"
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	startService(t, b, openStore(t, dir), core.WithBootIDPath(h.path))

	if got := lastApply(t, b); !maps.Equal(got, hostFactorySet) {
		t.Fatalf("startup sent %v, want %v", got, hostFactorySet)
	}
}
