package core_test

import (
	"path/filepath"
	"testing"
	"time"

	"ryzen-admin/internal/core"
	"ryzen-admin/internal/limits"
	"ryzen-admin/internal/store"
)

// A service restart without a host reboot (same boot_id) is not a host crash.

func seedTrial(t *testing.T, dir, bootID string, verified bool) {
	t.Helper()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)
	tr := &store.UndervoltTrial{Undervolt: limits.Undervolt{CoAll: iptr(-20), CoGfx: iptr(-5)}, StartedAt: at, BootID: bootID}
	if verified {
		v := at.Add(2 * time.Minute)
		tr.VerifiedAt = &v
	}
	if err := st.Update(func(s *store.State) error { s.Undervolt.Trial = tr; return nil }); err != nil {
		t.Fatal(err)
	}
}

func TestUndervoltVerifiedTrialSurvivesServiceRestart(t *testing.T) {
	dir := t.TempDir()
	boot := core.WithBootIDPath(writeBootID(t, "boot-1"))
	svc, st := uvService(t, newBoard(), dir, boot)
	if _, err := svc.UndervoltTest(ctx, testReq(iptr(-20), iptr(-5))); err != nil {
		t.Fatal(err)
	}
	waitUndervolt(t, svc, "verified")
	if tr := st.Get().Undervolt.Trial; tr == nil || tr.BootID != "boot-1" {
		t.Fatalf("trial on disk must carry boot id: %+v", tr)
	}

	b2 := newBoard()
	svc2, st2 := uvService(t, b2, dir, boot)
	runFor(svc2, 50*time.Millisecond)
	u := svc2.Undervolt()
	if u.LastCrash != nil {
		t.Fatalf("service restart is not a host crash: lastCrash = %+v", u.LastCrash)
	}
	if u.Status != "verified" || u.Trial == nil || *u.Trial.CoAll != -20 || st2.Get().Undervolt.Trial == nil {
		t.Fatalf("verified trial must stay: %+v", u)
	}
	if sent := b2.appliedOffsets(); len(sent) != 0 {
		t.Fatalf("nothing to re-send, the offset is still in the CPU: %v", sent)
	}
	if _, err := svc2.UndervoltSave(ctx); err != nil {
		t.Fatalf("save after restart: %v", err)
	}
}

func TestUndervoltUnverifiedTrialDroppedOnServiceRestart(t *testing.T) {
	dir := t.TempDir()
	seedTrial(t, dir, "boot-1", false)
	svc, st := uvService(t, newBoard(), dir, core.WithBootIDPath(writeBootID(t, "boot-1")))
	runFor(svc, 50*time.Millisecond)
	u := svc.Undervolt()
	if u.LastCrash != nil {
		t.Fatalf("service restart is not a host crash: lastCrash = %+v", u.LastCrash)
	}
	if u.Trial != nil || st.Get().Undervolt.Trial != nil {
		t.Fatalf("interrupted trial must be removed: %+v", u.Trial)
	}
	if u.Status != "unverified" || u.Reason != core.ReasonRestarted {
		t.Fatalf("status = %q, reason = %q", u.Status, u.Reason)
	}
}

func TestUndervoltTrialFromOtherBootIsCrash(t *testing.T) {
	cases := []struct {
		name      string
		trialBoot string
		bootPath  func(t *testing.T) string
	}{
		{"other boot", "boot-1", func(t *testing.T) string { return writeBootID(t, "boot-2") }},
		{"empty boot id", "", func(t *testing.T) string { return writeBootID(t, "boot-1") }},
		{"boot id unreadable", "", func(t *testing.T) string { return filepath.Join(t.TempDir(), "missing") }},
	}
	for _, tc := range cases {
		for _, verified := range []bool{false, true} {
			t.Run(tc.name, func(t *testing.T) {
				dir := t.TempDir()
				seedTrial(t, dir, tc.trialBoot, verified)
				b := newBoard()
				svc, st := uvService(t, b, dir, core.WithBootIDPath(tc.bootPath(t)))
				runFor(svc, 50*time.Millisecond)
				u := svc.Undervolt()
				if u.LastCrash == nil || *u.LastCrash.CoAll != -20 || u.LastCrash.Verified != verified {
					t.Fatalf("lastCrash = %+v", u.LastCrash)
				}
				if u.Trial != nil || st.Get().Undervolt.Trial != nil {
					t.Fatalf("crashed trial must be removed: %+v", u.Trial)
				}
				if sent := b.appliedOffsets(); len(sent) != 0 {
					t.Fatalf("crashed attempt applied on start: %v", sent)
				}
			})
		}
	}
}
