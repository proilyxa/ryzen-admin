package core_test

import (
	"errors"
	"slices"
	"testing"

	"ryzen-admin/internal/core"
	"ryzen-admin/internal/limits"
	"ryzen-admin/internal/store"
)

func fieldErrs(t *testing.T, err error) []limits.FieldError {
	t.Helper()
	var ve *core.ValidationError
	if !errors.As(err, &ve) {
		t.Fatalf("err = %v, want ValidationError", err)
	}
	return ve.Fields
}

func TestManualCapBoundsManualInputAndPresets(t *testing.T) {
	b := newBoard()
	svc, st := newService(t, b)
	if _, err := svc.SetFirmwareCap("tctl-temp", 85); err != nil {
		t.Fatal(err)
	}
	c := st.Get().FirmwareCaps["tctl-temp"]
	if c.Value != 85 || c.Source != store.CapManual || c.At == nil {
		t.Fatalf("cap = %+v, want 85 manual with time", c)
	}
	n := b.applyCount()

	want := limits.FieldError{Field: "tctl-temp", Code: limits.CodeAboveCap, Max: 85}
	_, err := svc.ApplyManual(ctx, manualSet("stapm-limit", 30, "tctl-temp", 86))
	if fe := fieldErrs(t, err); !slices.Equal(fe, []limits.FieldError{want}) {
		t.Fatalf("manual: fields = %+v", fe)
	}
	if b.applyCount() != n {
		t.Fatal("rejected manual input must not reach ryzenadj")
	}
	if _, err := svc.ApplyManual(ctx, manualSet("tctl-temp", 85)); err != nil {
		t.Fatalf("value equal to the cap: %v", err)
	}

	_, err = svc.CreatePreset("Жарко", manualSet("tctl-temp", 90))
	if fe := fieldErrs(t, err); !slices.Equal(fe, []limits.FieldError{want}) {
		t.Fatalf("create preset: fields = %+v", fe)
	}
	set := manualSet("stapm-limit", 15, "tctl-temp", 88)
	_, err = svc.UpdatePreset("eco", nil, &set)
	if fe := fieldErrs(t, err); !slices.Equal(fe, []limits.FieldError{want}) {
		t.Fatalf("update preset: fields = %+v", fe)
	}
}

// Nothing was applied before reconcile, so only the manual cap can explain the mismatch.
func TestReconcileTreatsManualCapAsCap(t *testing.T) {
	b := newBoard()
	b.limits = map[string]float64{"stapm-limit": 54, "fast-limit": 65, "slow-limit": 54, "tctl-temp": 85}
	b.frozen["tctl-temp"] = true // the firmware holds 85 whatever you ask
	svc, st := newService(t, b)
	if _, err := svc.SetFirmwareCap("tctl-temp", 85); err != nil {
		t.Fatal(err)
	}
	_ = st.Update(func(s *store.State) error {
		s.Active = store.Active{Kind: store.KindPreset, PresetID: "performance"}
		return nil
	})
	if s := svc.Status(ctx); len(s.Mismatch) != 0 {
		t.Fatalf("status mismatch = %v — the manual cap explains tctl-temp", s.Mismatch)
	}
	for range 5 {
		svc.Reconcile(ctx)
	}
	if s := svc.Status(ctx); b.applyCount() != 0 || len(s.NotAccepted) != 0 || st.Get().RestoredAt != nil {
		t.Fatalf("applies = %d notAccepted = %v restoredAt = %v", b.applyCount(), s.NotAccepted, st.Get().RestoredAt)
	}
}

func TestLearningLeavesManualCapAlone(t *testing.T) {
	b := cappedBoard() // the firmware cuts tctl-temp to 89.001
	svc, st := newService(t, b)
	if _, err := svc.SetFirmwareCap("tctl-temp", 89.5); err != nil {
		t.Fatal(err)
	}
	before := st.Get().FirmwareCaps["tctl-temp"]

	// Request exactly the manual cap: the firmware holds 89.001, learning would have recorded it.
	if _, err := svc.ApplyManual(ctx, manualSet("tctl-temp", 89)); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ApplyPreset(ctx, "performance"); err != nil {
		t.Fatal(err)
	}
	b.mu.Lock()
	b.ceil = map[string]float64{"tctl-temp": 85}
	b.mu.Unlock()
	if _, err := svc.ApplyManual(ctx, manualSet("tctl-temp", 89)); err != nil {
		t.Fatal(err)
	}
	if c := st.Get().FirmwareCaps["tctl-temp"]; c.Source != store.CapManual || c.Value != 89.5 || !c.At.Equal(*before.At) {
		t.Fatalf("manual cap overwritten by learning: %+v", c)
	}

	b.mu.Lock()
	b.ceil = nil
	b.mu.Unlock()
	if _, err := svc.SetFirmwareCap("tctl-temp", 80); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ApplyPreset(ctx, "performance"); err != nil { // 89 > 80, the firmware holds 89
		t.Fatal(err)
	}
	if c, ok := st.Get().FirmwareCaps["tctl-temp"]; !ok || c.Source != store.CapManual || c.Value != 80 {
		t.Fatalf("manual cap forgotten by learning: %+v ok=%v", c, ok)
	}
}

func TestForgetFirmwareCapRemovesAny(t *testing.T) {
	b := cappedBoard()
	svc, st := newService(t, b)
	if _, err := svc.ApplyManual(ctx, manualSet("tctl-temp", 95)); err != nil { // learns 89.001
		t.Fatal(err)
	}
	if _, err := svc.SetFirmwareCap("fast-limit", 60); err != nil {
		t.Fatal(err)
	}
	if c := st.Get().FirmwareCaps; c["tctl-temp"].Source != store.CapLearned || c["fast-limit"].Source != store.CapManual {
		t.Fatalf("caps = %+v", c)
	}

	left, err := svc.ForgetFirmwareCap("tctl-temp")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := left["tctl-temp"]; ok || len(left) != 1 {
		t.Fatalf("after forgetting learned: %+v", left)
	}
	left, err = svc.ForgetFirmwareCap("fast-limit")
	if err != nil {
		t.Fatal(err)
	}
	if len(left) != 0 || len(st.Get().FirmwareCaps) != 0 || len(svc.Status(ctx).Capped) != 0 {
		t.Fatalf("after forgetting manual: %+v / %+v", left, st.Get().FirmwareCaps)
	}
	if _, err := svc.ApplyManual(ctx, manualSet("fast-limit", 70)); err != nil {
		t.Fatalf("forgotten cap still bounds input: %v", err)
	}
}

func TestSetFirmwareCapValidation(t *testing.T) {
	svc, st := newService(t, newBoard())
	for _, tc := range []struct {
		key   string
		value float64
		field string
		code  string
	}{
		{"no-such-option", 50, "key", limits.CodeUnknown},
		{limits.KeyCoAll, -10, "key", limits.CodeUnknown},
		{"tctl-temp", 0, "value", limits.CodeOutOfRange},
		{"tctl-temp", 106, "value", limits.CodeOutOfRange}, // above the temperature HardCeiling
	} {
		_, err := svc.SetFirmwareCap(tc.key, tc.value)
		fe := fieldErrs(t, err)
		if len(fe) != 1 || fe[0].Field != tc.field || fe[0].Code != tc.code {
			t.Errorf("%s=%v: fields = %+v, want %s/%s", tc.key, tc.value, fe, tc.field, tc.code)
		}
	}
	if len(st.Get().FirmwareCaps) != 0 {
		t.Fatalf("rejected caps were saved: %+v", st.Get().FirmwareCaps)
	}
}
