package core_test

import (
	"errors"
	"io"
	"log/slog"
	"testing"
	"time"

	"ryzen-admin/internal/bench"
	"ryzen-admin/internal/core"
	"ryzen-admin/internal/limits"
	"ryzen-admin/internal/store"
)

func applyReq(all, gfx *int, confirmed bool) core.UndervoltApplyRequest {
	return core.UndervoltApplyRequest{CoAll: all, CoGfx: gfx, Confirmed: confirmed}
}

func TestUndervoltApplyWritesBootMarkerBeforeSend(t *testing.T) {
	dir := t.TempDir()
	b := newBoard()
	w := &diskWatch{board: b, dir: dir}
	svc, st := uvService(t, w, dir, core.WithBootGrace(time.Second))

	if _, err := svc.UndervoltApply(ctx, applyReq(iptr(-10), nil, false)); !errors.Is(err, core.ErrNeedsConfirm) {
		t.Fatalf("apply without confirm err = %v, want ErrNeedsConfirm", err)
	}
	if n := len(b.appliedOffsets()); n != 0 || st.Get().Undervolt.Saved != nil || st.Get().Undervolt.Boot != nil {
		t.Fatalf("unconfirmed apply changed something: sent %d, %+v", n, st.Get().Undervolt)
	}

	out, err := svc.UndervoltApply(ctx, applyReq(iptr(-10), iptr(-4), true))
	if err != nil {
		t.Fatal(err)
	}
	sent := b.appliedOffsets()
	if len(sent) != 1 || sent[0].Values["set-coall"] != -10 || sent[0].Values["set-cogfx"] != -4 {
		t.Fatalf("sent = %v", sent)
	}
	w.mu.Lock()
	onDisk := append([]bool(nil), w.bootOnDisk...)
	w.mu.Unlock()
	if len(onDisk) != 1 || !onDisk[0] {
		t.Fatalf("boot marker must be on disk before sending: %v", onDisk)
	}
	saved := out.Undervolt.Saved
	if saved == nil || *saved.CoAll != -10 || *saved.CoGfx != -4 || saved.Verified || saved.VerifiedAt != nil {
		t.Fatalf("saved = %+v", saved)
	}
	if !out.Undervolt.SentSinceStart {
		t.Fatal("sentSinceStart must be true after apply")
	}
	u := st.Get().Undervolt
	if u.Boot == nil || *u.Boot.CoAll != -10 || !u.SavedUnverified || u.SavedVerifiedAt != nil {
		t.Fatalf("on disk after apply = %+v", u)
	}

	deadline := time.Now().Add(15 * time.Second)
	for st.Get().Undervolt.Boot != nil {
		if time.Now().After(deadline) {
			t.Fatal("boot marker after apply not cleared after grace")
		}
		time.Sleep(5 * time.Millisecond)
	}
	svc.Reconcile(ctx)
	if n := len(b.appliedOffsets()); n != 2 {
		t.Fatalf("reconcile after apply: %d offsets sent", n)
	}
}

func TestUndervoltApplyCrashAtBootSuspends(t *testing.T) {
	dir := t.TempDir()
	svc, _ := uvService(t, newBoard(), dir, core.WithBootGrace(time.Hour))
	if _, err := svc.UndervoltApply(ctx, applyReq(iptr(-25), nil, true)); err != nil {
		t.Fatal(err)
	}
	// The service did not stop cleanly: the marker remains, as after a host crash.

	st2, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if st2.Get().Undervolt.Boot == nil {
		t.Fatal("boot marker must survive a crash")
	}
	b2 := newBoard()
	svc2 := core.New(b2, st2, slog.New(slog.NewTextHandler(io.Discard, nil)))
	runFor(svc2, 50*time.Millisecond)
	svc2.Reconcile(ctx)
	if sent := b2.appliedOffsets(); len(sent) != 0 {
		t.Fatalf("crashed saved offset sent after restart: %v", sent)
	}
	u := svc2.Undervolt()
	if u.SavedCrash == nil || *u.SavedCrash.CoAll != -25 || u.Saved == nil || *u.Saved.CoAll != -25 {
		t.Fatalf("after restart: savedCrash=%+v saved=%+v", u.SavedCrash, u.Saved)
	}
}

func TestUndervoltApplyDuringCheckIsRefused(t *testing.T) {
	b := newBoard()
	svc, st := uvService(t, b, t.TempDir())
	req := testReq(iptr(-5), nil)
	req.DurationSec = 3600
	if _, err := svc.UndervoltTest(ctx, req); err != nil {
		t.Fatal(err)
	}
	defer svc.BenchStop()
	before := len(b.appliedOffsets())
	if _, err := svc.UndervoltApply(ctx, applyReq(iptr(-10), nil, true)); !errors.Is(err, bench.ErrRunning) {
		t.Fatalf("apply during check err = %v, want bench.ErrRunning", err)
	}
	if n := len(b.appliedOffsets()); n != before {
		t.Fatalf("apply during check sent offsets: %v", b.appliedOffsets()[before:])
	}
	if u := st.Get().Undervolt; u.Saved != nil || u.Boot != nil {
		t.Fatalf("apply during check changed state: %+v", u)
	}
}

func TestUndervoltApplyValidationAndRefusal(t *testing.T) {
	b := newBoard()
	svc, st := uvService(t, b, t.TempDir())
	var ve *core.ValidationError
	if _, err := svc.UndervoltApply(ctx, applyReq(iptr(-31), nil, true)); !errors.As(err, &ve) || ve.Fields[0].Field != "coAll" {
		t.Fatalf("out of range err = %v", err)
	}
	if _, err := svc.UndervoltApply(ctx, applyReq(nil, nil, true)); !errors.As(err, &ve) {
		t.Fatalf("empty err = %v", err)
	}
	if n := len(b.appliedOffsets()); n != 0 {
		t.Fatalf("invalid apply sent %d", n)
	}

	b.refuse = map[string]string{"set-coall": "set_coall is rejected by SMU"}
	out, err := svc.UndervoltApply(ctx, applyReq(iptr(-10), nil, true))
	if err != nil {
		t.Fatal(err)
	}
	if out.Failed["set-coall"] == "" || out.Undervolt.Saved != nil {
		t.Fatalf("refused apply: failed=%v saved=%+v", out.Failed, out.Undervolt.Saved)
	}
	if st.Get().Undervolt.Boot != nil {
		t.Fatal("refused apply must not leave a boot marker without a saved offset")
	}
}

func TestUndervoltSavedVerifiedMark(t *testing.T) {
	b := newBoard()
	svc, st := uvService(t, b, t.TempDir())
	at := time.Date(2026, 11, 20, 3, 0, 0, 0, time.UTC)
	_ = st.Update(func(s *store.State) error {
		s.UndervoltPresets = []store.UndervoltPreset{
			{ID: "ok", Name: "проверенный", Undervolt: limits.Undervolt{CoAll: iptr(-8)}, VerifiedAt: &at},
		}
		return nil
	})
	out, err := svc.UndervoltApply(ctx, applyReq(iptr(-8), nil, true))
	if err != nil {
		t.Fatal(err)
	}
	if s := out.Undervolt.Saved; s == nil || !s.Verified || s.VerifiedAt == nil || !s.VerifiedAt.Equal(at) {
		t.Fatalf("saved with verified values = %+v", s)
	}

	if _, err := svc.UndervoltApply(ctx, applyReq(iptr(-12), nil, true)); err != nil {
		t.Fatal(err)
	}
	if s := svc.Undervolt().Saved; s.Verified || s.VerifiedAt != nil {
		t.Fatalf("saved unverified values = %+v", s)
	}
	if _, err := svc.UndervoltTest(ctx, testReq(iptr(-12), nil)); err != nil {
		t.Fatal(err)
	}
	u := waitUndervolt(t, svc, "verified")
	if u.Saved == nil || !u.Saved.Verified || u.Saved.VerifiedAt == nil || !u.Saved.VerifiedAt.Equal(*u.Trial.VerifiedAt) {
		t.Fatalf("saved after check = %+v trial = %+v", u.Saved, u.Trial)
	}
	if _, err := svc.UndervoltApply(ctx, applyReq(iptr(-14), nil, true)); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.UndervoltTest(ctx, testReq(iptr(-15), nil)); err != nil {
		t.Fatal(err)
	}
	u = waitUndervolt(t, svc, "verified")
	if u.Saved.Verified {
		t.Fatalf("check of other values marked saved: %+v", u.Saved)
	}
	out, err = svc.UndervoltSave(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if s := out.Undervolt.Saved; s == nil || *s.CoAll != -15 || !s.Verified || s.VerifiedAt == nil || !s.VerifiedAt.Equal(*u.Trial.VerifiedAt) {
		t.Fatalf("saved after Save = %+v", s)
	}
	if d := st.Get().Undervolt; d.SavedUnverified || d.SavedVerifiedAt == nil {
		t.Fatalf("on disk after Save = %+v", d)
	}
	if _, err := svc.UndervoltReset(ctx); err != nil {
		t.Fatal(err)
	}
	if d := st.Get().Undervolt; d.SavedUnverified || d.SavedVerifiedAt != nil {
		t.Fatalf("after reset = %+v", d)
	}
}

// Older files lack verification fields; back then only verified values could be saved.
func TestUndervoltLegacySavedIsVerified(t *testing.T) {
	svc, st := uvService(t, newBoard(), t.TempDir())
	at := time.Date(2026, 11, 20, 3, 0, 0, 0, time.UTC)
	_ = st.Update(func(s *store.State) error {
		s.Undervolt.Saved = &limits.Undervolt{CoAll: iptr(-9)}
		return nil
	})
	if s := svc.Undervolt().Saved; s == nil || !s.Verified || s.VerifiedAt != nil {
		t.Fatalf("legacy saved without preset = %+v", s)
	}
	_ = st.Update(func(s *store.State) error {
		s.UndervoltPresets = []store.UndervoltPreset{
			{ID: "other", Name: "другой", Undervolt: limits.Undervolt{CoAll: iptr(-9), CoGfx: iptr(-1)}, VerifiedAt: &at},
			{ID: "same", Name: "тот же", Undervolt: limits.Undervolt{CoAll: iptr(-9)}, VerifiedAt: &at},
		}
		return nil
	})
	if s := svc.Undervolt().Saved; !s.Verified || s.VerifiedAt == nil || !s.VerifiedAt.Equal(at) {
		t.Fatalf("legacy saved with preset = %+v", s)
	}
}

func TestUndervoltUnverifiedPresetNeedsConfirm(t *testing.T) {
	dir := t.TempDir()
	b := newBoard()
	w := &diskWatch{board: b, dir: dir}
	svc, st := uvService(t, w, dir)
	at := time.Date(2026, 11, 20, 3, 0, 0, 0, time.UTC)
	_ = st.Update(func(s *store.State) error {
		s.UndervoltPresets = []store.UndervoltPreset{
			{ID: "raw", Name: "сырой", Undervolt: limits.Undervolt{CoAll: iptr(-20)}},
			{ID: "ok", Name: "проверенный", Undervolt: limits.Undervolt{CoAll: iptr(-6)}, VerifiedAt: &at},
		}
		return nil
	})
	if _, err := svc.ApplyUndervoltPreset(ctx, "raw", false); !errors.Is(err, core.ErrNeedsConfirm) {
		t.Fatalf("unverified preset without confirm err = %v", err)
	}
	if n := len(b.appliedOffsets()); n != 0 {
		t.Fatalf("unconfirmed preset sent %d", n)
	}
	out, err := svc.ApplyUndervoltPreset(ctx, "raw", true)
	if err != nil {
		t.Fatal(err)
	}
	if s := out.Undervolt.Saved; s == nil || *s.CoAll != -20 || s.Verified {
		t.Fatalf("saved after unverified preset = %+v", s)
	}
	out, err = svc.ApplyUndervoltPreset(ctx, "ok", false)
	if err != nil {
		t.Fatal(err)
	}
	if s := out.Undervolt.Saved; s == nil || *s.CoAll != -6 || !s.Verified || !s.VerifiedAt.Equal(at) {
		t.Fatalf("saved after verified preset = %+v", s)
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	for i, on := range w.bootOnDisk {
		if !on {
			t.Fatalf("preset send %d without boot marker on disk", i)
		}
	}
}

// A partial refusal: the accepted part is already in the CPU, so the boot marker must hold it.
func TestUndervoltPartialRefusalMarkerKeepsSentValues(t *testing.T) {
	dir := t.TempDir()
	b := newBoard()
	svc, st := uvService(t, b, dir, core.WithBootGrace(time.Hour))
	if _, err := svc.UndervoltApply(ctx, applyReq(iptr(-12), nil, true)); err != nil {
		t.Fatal(err)
	}
	b.mu.Lock()
	b.refuse = map[string]string{"set-cogfx": "set_cogfx is rejected by SMU"}
	b.mu.Unlock()
	out, err := svc.UndervoltApply(ctx, applyReq(iptr(-25), iptr(-10), true))
	if err != nil {
		t.Fatal(err)
	}
	if out.Failed["set-cogfx"] == "" || out.Undervolt.Saved == nil || *out.Undervolt.Saved.CoAll != -12 {
		t.Fatalf("partial refusal: failed=%v saved=%+v", out.Failed, out.Undervolt.Saved)
	}
	bt := st.Get().Undervolt.Boot
	if bt == nil || bt.CoAll == nil || *bt.CoAll != -25 || bt.CoGfx != nil {
		t.Fatalf("boot marker after partial refusal = %+v, want coAll -25 (sent part only)", bt)
	}

	// The host crashed: the service did not stop cleanly.
	st2, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	b2 := newBoard()
	svc2 := core.New(b2, st2, slog.New(slog.NewTextHandler(io.Discard, nil)))
	runFor(svc2, 50*time.Millisecond)
	if sent := b2.appliedOffsets(); len(sent) != 0 {
		t.Fatalf("offset sent after a crash in the grace window: %v", sent)
	}
	u := svc2.Undervolt()
	if c := u.LastCrash; c == nil || c.CoAll == nil || *c.CoAll != -25 || c.CoGfx != nil || c.Source != store.CrashSourceApply {
		t.Fatalf("lastCrash = %+v, want coAll -25 from apply", c)
	}
	if c := u.SavedCrash; c == nil || c.CoAll == nil || *c.CoAll != -12 {
		t.Fatalf("savedCrash = %+v, want saved -12 suspended", c)
	}
}
