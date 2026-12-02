package core_test

import (
	"io"
	"log/slog"
	"maps"
	"slices"
	"testing"
	"time"

	"ryzen-admin/internal/core"
	"ryzen-admin/internal/limits"
	"ryzen-admin/internal/store"
)

// Observed on an 8845HS: ryzenadj accepts --tctl-temp=90 and 95 without refusal, yet
// THM LIMIT CORE stays at 89.001.
const hwTctlCeiling = 89.001

func cappedBoard() *board {
	b := newBoard()
	b.ceil = map[string]float64{"tctl-temp": hwTctlCeiling}
	return b
}

func manualSet(kv ...any) limits.Set {
	s := limits.Set{Values: map[string]float64{}}
	for i := 0; i < len(kv); i += 2 {
		s.Values[kv[i].(string)] = float64(kv[i+1].(int))
	}
	return s
}

func TestApplyReportsFirmwareCapInsteadOfMismatch(t *testing.T) {
	b := cappedBoard()
	dir := t.TempDir()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	quiet := slog.New(slog.NewTextHandler(io.Discard, nil))
	svc := core.New(b, st, quiet)

	out, err := svc.ApplyManual(ctx, manualSet("stapm-limit", 40, "tctl-temp", 95))
	if err != nil {
		t.Fatal(err)
	}
	if want := map[string]float64{"tctl-temp": hwTctlCeiling}; !maps.Equal(out.Capped, want) {
		t.Fatalf("capped = %v, want %v", out.Capped, want)
	}
	if len(out.Mismatch) != 0 || len(out.Failed) != 0 {
		t.Fatalf("mismatch = %v failed = %v — a firmware cap is not a mismatch", out.Mismatch, out.Failed)
	}

	s := svc.Status(ctx)
	if !maps.Equal(s.Capped, map[string]float64{"tctl-temp": hwTctlCeiling}) || len(s.Mismatch) != 0 {
		t.Fatalf("status capped = %v mismatch = %v", s.Capped, s.Mismatch)
	}

	reopened, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	again := core.New(b, reopened, quiet)
	if got := again.Status(ctx).Capped; !maps.Equal(got, map[string]float64{"tctl-temp": hwTctlCeiling}) {
		t.Fatalf("after restart capped = %v", got)
	}
}

func TestFirmwareCapIsForgottenWhenFirmwareAcceptsMore(t *testing.T) {
	b := cappedBoard()
	svc, _ := newService(t, b)
	if _, err := svc.ApplyManual(ctx, manualSet("tctl-temp", 95)); err != nil {
		t.Fatal(err)
	}

	out, err := svc.ApplyManual(ctx, manualSet("tctl-temp", 85))
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Capped) != 0 || len(out.Mismatch) != 0 {
		t.Fatalf("85 under the cap: capped = %v mismatch = %v", out.Capped, out.Mismatch)
	}
	if got := svc.Status(ctx).Capped; !maps.Equal(got, map[string]float64{"tctl-temp": hwTctlCeiling}) {
		t.Fatalf("a request under the cap must keep it: capped = %v", got)
	}

	b.mu.Lock()
	b.ceil = nil // e.g. BIOS was updated
	b.mu.Unlock()
	out, err = svc.ApplyManual(ctx, manualSet("tctl-temp", 95))
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Capped) != 0 || len(out.Mismatch) != 0 {
		t.Fatalf("accepted 95: capped = %v mismatch = %v", out.Capped, out.Mismatch)
	}
	if got := svc.Status(ctx).Capped; len(got) != 0 {
		t.Fatalf("cap must be forgotten once the firmware holds 95: %v", got)
	}
}

func TestRefusedKeyIsNotFirmwareCap(t *testing.T) {
	b := cappedBoard()
	b.refuse = map[string]string{"tctl-temp": "Failed to set tctl_temp"}
	svc, _ := newService(t, b)

	out, err := svc.ApplyManual(ctx, manualSet("tctl-temp", 95))
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Capped) != 0 || out.Failed["tctl-temp"] == "" {
		t.Fatalf("capped = %v failed = %v", out.Capped, out.Failed)
	}
}

func TestReconcileLeavesFirmwareCappedKeyAlone(t *testing.T) {
	b := cappedBoard()
	svc, st := newService(t, b)
	if _, err := svc.ApplyManual(ctx, manualSet("stapm-limit", 40, "tctl-temp", 95)); err != nil {
		t.Fatal(err)
	}
	n := b.applyCount()

	for range 5 {
		svc.Reconcile(ctx)
	}
	s := svc.Status(ctx)
	if b.applyCount() != n || len(s.NotAccepted) != 0 || st.Get().RestoredAt != nil {
		t.Fatalf("applies = %d (want %d) notAccepted = %v restoredAt = %v", b.applyCount(), n, s.NotAccepted, st.Get().RestoredAt)
	}

	b.set("stapm-limit", 25)
	svc.Reconcile(ctx)
	if b.applyCount() != n+1 || b.limits["stapm-limit"] != 40 || st.Get().RestoredAt == nil {
		t.Fatalf("applies = %d board = %v", b.applyCount(), b.limits)
	}

	// The capped key dropped below the cap: that is a rollback now and must be restored.
	b.set("tctl-temp", 70)
	svc.Reconcile(ctx)
	if b.applyCount() != n+2 || b.limits["tctl-temp"] != hwTctlCeiling {
		t.Fatalf("applies = %d board = %v", b.applyCount(), b.limits)
	}
	if s := svc.Status(ctx); len(s.NotAccepted) != 0 || len(s.Mismatch) != 0 {
		t.Fatalf("notAccepted = %v mismatch = %v", s.NotAccepted, s.Mismatch)
	}
}

func TestReconcileStillRestoresKeyBelowKnownCap(t *testing.T) {
	b := cappedBoard()
	svc, _ := newService(t, b)
	if _, err := svc.ApplyManual(ctx, manualSet("tctl-temp", 95)); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ApplyManual(ctx, manualSet("tctl-temp", 80)); err != nil {
		t.Fatal(err)
	}
	b.set("tctl-temp", hwTctlCeiling) // the firmware restored its own value
	n := b.applyCount()

	svc.Reconcile(ctx)

	if b.applyCount() != n+1 || b.limits["tctl-temp"] != 80 {
		t.Fatalf("applies = %d board = %v", b.applyCount(), b.limits)
	}
	if got := svc.Status(ctx).Mismatch; !slices.Equal(got, []string{}) {
		t.Fatalf("mismatch = %v", got)
	}
}

func TestStartupApplyLearnsFirmwareCap(t *testing.T) {
	b := cappedBoard()
	svc, st := newService(t, b)
	_ = st.Update(func(s *store.State) error {
		s.Active = store.Active{Kind: store.KindManual}
		s.Manual = manualSet("tctl-temp", 95)
		return nil
	})

	runFor(svc, 50*time.Millisecond)
	n := b.applyCount()
	for range 4 {
		svc.Reconcile(ctx)
	}

	s := svc.Status(ctx)
	if !maps.Equal(s.Capped, map[string]float64{"tctl-temp": hwTctlCeiling}) || len(s.NotAccepted) != 0 || b.applyCount() != n {
		t.Fatalf("capped = %v notAccepted = %v applies = %d (want %d)", s.Capped, s.NotAccepted, b.applyCount(), n)
	}
}
