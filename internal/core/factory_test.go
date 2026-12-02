package core_test

import (
	"io"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"testing"
	"time"

	"ryzen-admin/internal/core"
	"ryzen-admin/internal/limits"
	"ryzen-admin/internal/ryzenadj"
	"ryzen-admin/internal/store"
)

func factoryBoard() *board {
	b := newBoard()
	b.limits = map[string]float64{
		"stapm-limit": 45, "fast-limit": 54, "slow-limit": 45, "tctl-temp": 89.001,
		"apu-slow-limit": 45, "vrm-current": 70, "vrmsoc-current": 18, "vrmmax-current": 140, "vrmsocmax-current": 26,
	}
	return b
}

type host struct{ path string }

func newHost(t *testing.T, id string) *host {
	h := &host{path: filepath.Join(t.TempDir(), "boot_id")}
	h.reboot(t, id)
	return h
}

func (h *host) reboot(t *testing.T, id string) {
	t.Helper()
	if err := os.WriteFile(h.path, []byte(id+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

func startService(t *testing.T, a ryzenadj.Adjuster, st *store.Store, opts ...core.Option) *core.Service {
	t.Helper()
	svc := core.New(a, st, slog.New(slog.NewTextHandler(io.Discard, nil)), opts...)
	runFor(svc, 50*time.Millisecond)
	return svc
}

func openStore(t *testing.T, dir string) *store.Store {
	t.Helper()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	return st
}

func TestFactoryReadOnNewBootBeforeStartupApply(t *testing.T) {
	b := factoryBoard()
	want := maps.Clone(b.limits)
	h := newHost(t, "boot-a")
	dir := t.TempDir()
	st := openStore(t, dir)
	if err := st.Update(func(s *store.State) error {
		s.Active = store.Active{Kind: store.KindPreset, PresetID: "eco"}
		s.LastApplyBootID = "boot-old"
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	startService(t, b, st, core.WithBootIDPath(h.path))

	s := st.Get()
	if s.Factory == nil || !maps.Equal(s.Factory.Values, want) || s.Factory.BootID != "boot-a" || s.Factory.At.IsZero() {
		t.Fatalf("factory = %+v, want %v from boot-a", s.Factory, want)
	}
	if b.limits["stapm-limit"] != 15 {
		t.Fatalf("eco was not applied on start: %v", b.limits)
	}
	if s.LastApplyBootID != "boot-a" {
		t.Fatalf("lastApplyBootId = %q, want boot-a", s.LastApplyBootID)
	}
	if got := svcStatusFactory(t, b, st, h); got == nil || got.Values["fast-limit"] != 54 {
		t.Fatalf("status factory = %+v", got)
	}
}

func svcStatusFactory(t *testing.T, a ryzenadj.Adjuster, st *store.Store, h *host) *store.Factory {
	t.Helper()
	svc := core.New(a, st, slog.New(slog.NewTextHandler(io.Discard, nil)), core.WithBootIDPath(h.path))
	return svc.Status(ctx).Factory
}

func TestFactoryKeptOnRestartSameBootRereadAfterReboot(t *testing.T) {
	b := factoryBoard()
	h := newHost(t, "boot-a")
	dir := t.TempDir()
	st := openStore(t, dir)
	if err := st.Update(func(s *store.State) error {
		s.Active = store.Active{Kind: store.KindPreset, PresetID: "performance"}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	startService(t, b, st, core.WithBootIDPath(h.path))
	first := st.Get().Factory

	st = openStore(t, dir)
	startService(t, b, st, core.WithBootIDPath(h.path))
	if s := st.Get(); s.Factory == nil || s.Factory.Values["fast-limit"] != 54 || !s.Factory.At.Equal(first.At) {
		t.Fatalf("same boot: factory = %+v, want untouched %+v", s.Factory, first)
	}

	h.reboot(t, "boot-b")
	b.mu.Lock()
	b.limits = map[string]float64{"stapm-limit": 35, "fast-limit": 50, "slow-limit": 35, "tctl-temp": 95}
	b.mu.Unlock()
	st = openStore(t, dir)
	startService(t, b, st, core.WithBootIDPath(h.path))
	s := st.Get()
	want := map[string]float64{"stapm-limit": 35, "fast-limit": 50, "slow-limit": 35, "tctl-temp": 95}
	if s.Factory == nil || s.Factory.BootID != "boot-b" || !maps.Equal(s.Factory.Values, want) {
		t.Fatalf("after reboot: factory = %+v, want %v from boot-b", s.Factory, want)
	}
}

func TestFactoryReadFailureKeepsOld(t *testing.T) {
	b := factoryBoard()
	h := newHost(t, "boot-b")
	st := openStore(t, t.TempDir())
	old := &store.Factory{Values: map[string]float64{"fast-limit": 54}, BootID: "boot-a", At: time.Date(2026, 11, 30, 8, 0, 0, 0, time.UTC)}
	if err := st.Update(func(s *store.State) error {
		s.Factory = old
		s.LastApplyBootID = "boot-a"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	b.infoErr = os.ErrPermission

	startService(t, b, st, core.WithBootIDPath(h.path))

	if s := st.Get(); s.Factory == nil || s.Factory.BootID != "boot-a" || s.Factory.Values["fast-limit"] != 54 {
		t.Fatalf("factory = %+v, want old one kept", s.Factory)
	}
}

// Otherwise a service restart would read our own values as factory ones.
func TestEveryApplyRecordsBoot(t *testing.T) {
	cases := map[string]func(t *testing.T, svc *core.Service, b *board, st *store.Store){
		"user preset": func(t *testing.T, svc *core.Service, b *board, st *store.Store) {
			if _, err := svc.ApplyPreset(ctx, "eco"); err != nil {
				t.Fatal(err)
			}
		},
		"user manual": func(t *testing.T, svc *core.Service, b *board, st *store.Store) {
			if _, err := svc.ApplyManual(ctx, limits.Set{Values: map[string]float64{"stapm-limit": 20}}); err != nil {
				t.Fatal(err)
			}
		},
		"reconcile": func(t *testing.T, svc *core.Service, b *board, st *store.Store) {
			if err := st.Update(func(s *store.State) error {
				s.Active = store.Active{Kind: store.KindPreset, PresetID: "eco"}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			svc.Reconcile(ctx)
			if b.applyCount() == 0 {
				t.Fatal("reconcile did not apply")
			}
		},
		"undervolt": func(t *testing.T, svc *core.Service, b *board, st *store.Store) {
			if _, err := svc.UndervoltReset(ctx); err != nil {
				t.Fatal(err)
			}
		},
	}
	for name, act := range cases {
		t.Run(name, func(t *testing.T) {
			b := factoryBoard()
			h := newHost(t, "boot-now")
			st := openStore(t, t.TempDir())
			svc := core.New(b, st, slog.New(slog.NewTextHandler(io.Discard, nil)), core.WithBootIDPath(h.path))

			act(t, svc, b, st)

			if got := st.Get().LastApplyBootID; got != "boot-now" {
				t.Fatalf("lastApplyBootId = %q, want boot-now", got)
			}
		})
	}
}

func TestFakeHasOwnBootPerProcess(t *testing.T) {
	dir := t.TempDir()
	st := openStore(t, dir)
	if err := st.Update(func(s *store.State) error {
		s.Active = store.Active{Kind: store.KindPreset, PresetID: "eco"}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	startService(t, ryzenadj.NewFake(), st)
	first := st.Get()
	if first.Factory == nil || first.Factory.Values["stapm-limit"] != 35 || first.Factory.Values["fast-limit"] != 45 || first.Factory.BootID == "" {
		t.Fatalf("first demo run: factory = %+v, want fake start values", first.Factory)
	}
	if first.LastApplyBootID != first.Factory.BootID {
		t.Fatalf("lastApplyBootId = %q, factory boot = %q", first.LastApplyBootID, first.Factory.BootID)
	}

	st = openStore(t, dir)
	startService(t, ryzenadj.NewFake(), st)
	second := st.Get()
	if second.Factory == nil || second.Factory.BootID == first.Factory.BootID || second.Factory.Values["stapm-limit"] != 35 {
		t.Fatalf("second demo run: factory = %+v, want re-read with a new boot id", second.Factory)
	}
}

func TestFactoryUnknownAfterUpgradeUntilReboot(t *testing.T) {
	b := factoryBoard()
	b.limits["fast-limit"] = 65
	h := newHost(t, "boot-a")
	dir := t.TempDir()
	st := openStore(t, dir)
	applied := time.Date(2026, 11, 29, 8, 0, 0, 0, time.UTC)
	if err := st.Update(func(s *store.State) error { s.AppliedAt = &applied; return nil }); err != nil {
		t.Fatal(err)
	}

	startService(t, b, st, core.WithBootIDPath(h.path))
	if s := st.Get(); s.Factory != nil || s.LastApplyBootID != "boot-a" {
		t.Fatalf("upgrade: factory = %+v lastApplyBootId = %q, want none until reboot", s.Factory, s.LastApplyBootID)
	}

	h.reboot(t, "boot-b")
	b.mu.Lock()
	b.limits["fast-limit"] = 54
	b.mu.Unlock()
	st = openStore(t, dir)
	startService(t, b, st, core.WithBootIDPath(h.path))
	if s := st.Get(); s.Factory == nil || s.Factory.Values["fast-limit"] != 54 {
		t.Fatalf("after reboot: factory = %+v", s.Factory)
	}
}
