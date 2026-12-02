package core_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"ryzen-admin/internal/core"
	"ryzen-admin/internal/limits"
	"ryzen-admin/internal/ryzenadj"
	"ryzen-admin/internal/store"
)

type board struct {
	mu       sync.Mutex
	limits   map[string]float64
	frozen   map[string]bool
	refuse   map[string]string
	ceil     map[string]float64 // firmware cap: accepts the request but holds no higher (THM LIMIT CORE 89.001)
	applies  []limits.Set
	applyErr error
	infoErr  error
}

func newBoard() *board {
	return &board{limits: map[string]float64{"stapm-limit": 35, "fast-limit": 45, "slow-limit": 35, "tctl-temp": 95}, frozen: map[string]bool{}}
}

func (b *board) Info(context.Context) (ryzenadj.Info, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.infoErr != nil {
		return ryzenadj.Info{}, b.infoErr
	}
	tctl := 60.0
	return ryzenadj.Info{Family: "Hawk Point", Limits: maps.Clone(b.limits), Live: ryzenadj.Live{TctlC: &tctl}}, nil
}

func (b *board) Apply(_ context.Context, s limits.Set) (ryzenadj.ApplyResult, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.applyErr != nil {
		return ryzenadj.ApplyResult{}, b.applyErr
	}
	b.applies = append(b.applies, s.Clone())
	res := ryzenadj.ApplyResult{Failed: map[string]string{}}
	for k, v := range s.Values {
		if msg, ok := b.refuse[k]; ok {
			res.Failed[k] = msg
			continue
		}
		if b.frozen[k] || strings.HasPrefix(k, "set-co") { // offsets are not visible in --info
			continue
		}
		if c, ok := b.ceil[k]; ok && v > c {
			v = c
		}
		b.limits[k] = v
	}
	return res, nil
}

func (b *board) set(key string, v float64) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.limits[key] = v
}

func (b *board) applyCount() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.applies)
}

func newService(t *testing.T, a ryzenadj.Adjuster) (*core.Service, *store.Store) {
	t.Helper()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return core.New(a, st, slog.New(slog.NewTextHandler(io.Discard, nil))), st
}

var ctx = context.Background()

func TestApplyPresetRemembersModeAndTime(t *testing.T) {
	b := newBoard()
	svc, st := newService(t, b)

	out, err := svc.ApplyPreset(ctx, "eco")
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Mismatch) != 0 || len(out.Failed) != 0 {
		t.Fatalf("outcome = %+v", out)
	}
	if b.limits["stapm-limit"] != 15 || b.limits["fast-limit"] != 20 || b.limits["tctl-temp"] != 80 {
		t.Fatalf("board = %v", b.limits)
	}
	s := st.Get()
	if s.Active != (store.Active{Kind: "preset", PresetID: "eco"}) || s.AppliedAt == nil {
		t.Fatalf("active = %+v appliedAt = %v", s.Active, s.AppliedAt)
	}
	if _, err := svc.ApplyPreset(ctx, "nope"); !errors.Is(err, core.ErrNotFound) {
		t.Fatalf("unknown preset err = %v", err)
	}
}

func TestApplyManualStoresLastManualValues(t *testing.T) {
	b := newBoard()
	svc, st := newService(t, b)
	set := limits.Set{Values: map[string]float64{"stapm-limit": 20, "tctl-temp": 85}, PerfMode: limits.PerfPowerSaving}

	if _, err := svc.ApplyManual(ctx, set); err != nil {
		t.Fatal(err)
	}
	s := st.Get()
	if s.Active.Kind != "manual" || !maps.Equal(s.Manual.Values, set.Values) || s.Manual.PerfMode != limits.PerfPowerSaving {
		t.Fatalf("state = %+v / %+v", s.Active, s.Manual)
	}
	if d, ok := svc.Desired(); !ok || !maps.Equal(d.Values, set.Values) {
		t.Fatalf("Desired = %+v %v", d, ok)
	}
}

func TestApplyManualOutOfBoundsIsValidationError(t *testing.T) {
	b := newBoard()
	svc, st := newService(t, b)

	_, err := svc.ApplyManual(ctx, limits.Set{Values: map[string]float64{"stapm-limit": 3}})

	var ve *core.ValidationError
	if !errors.As(err, &ve) {
		t.Fatalf("err = %v, want *ValidationError", err)
	}
	if want := []limits.FieldError{{Field: "stapm-limit", Code: "out_of_range", Min: 5, Max: 80}}; !slices.Equal(ve.Fields, want) {
		t.Fatalf("fields = %+v", ve.Fields)
	}
	if b.applyCount() != 0 || st.Get().Active.Kind != "none" {
		t.Fatal("invalid values must not be applied or remembered")
	}
}

func TestApplyReportsMismatchAfterReread(t *testing.T) {
	b := newBoard()
	b.frozen["stapm-limit"] = true // Zen3+ silently clamps it
	svc, _ := newService(t, b)

	out, err := svc.ApplyPreset(ctx, "eco")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(out.Mismatch, []string{"stapm-limit"}) {
		t.Fatalf("mismatch = %v", out.Mismatch)
	}
}

func TestApplyAdjusterErrorKeepsMode(t *testing.T) {
	b := newBoard()
	b.applyErr = errors.New("ryzenadj: Unable to init ryzenadj")
	svc, st := newService(t, b)

	_, err := svc.ApplyPreset(ctx, "eco")

	var ae *core.AdjusterError
	if !errors.As(err, &ae) {
		t.Fatalf("err = %v, want *AdjusterError", err)
	}
	if st.Get().Active.Kind != "none" {
		t.Fatal("failed apply must not change the mode")
	}
}

func TestStatusUnavailableWhenNoBinary(t *testing.T) {
	svc, _ := newService(t, ryzenadj.NewCLI("/nonexistent/ryzenadj"))

	s := svc.Status(ctx)

	if s.Available || s.Error == "" || s.Fake {
		t.Fatalf("status = %+v", s)
	}
}

func TestStatusShowsActualDesiredAndMismatch(t *testing.T) {
	b := newBoard()
	svc, _ := newService(t, ryzenadj.NewSerialized(b, 0))
	if _, err := svc.ApplyPreset(ctx, "balance"); err != nil {
		t.Fatal(err)
	}
	b.set("fast-limit", 60)

	s := svc.Status(ctx)

	if !s.Available || s.Family != "Hawk Point" || s.Actual["fast-limit"] != 60 || s.Desired == nil || s.Desired.Values["fast-limit"] != 45 {
		t.Fatalf("status = %+v", s)
	}
	if !slices.Equal(s.Mismatch, []string{"fast-limit"}) || s.AppliedAt == nil || s.Active.PresetID != "balance" {
		t.Fatalf("mismatch = %v active = %+v", s.Mismatch, s.Active)
	}
	if fs := svcFake(t); !fs.Fake {
		t.Fatal("fake adjuster must be reported as fake")
	}
}

func svcFake(t *testing.T) core.Status {
	svc, _ := newService(t, ryzenadj.NewSerialized(ryzenadj.NewFake(), time.Second))
	return svc.Status(ctx)
}

func TestRunAppliesLastModeOnStart(t *testing.T) {
	b := newBoard()
	svc, st := newService(t, b)
	_ = st.Update(func(s *store.State) error {
		s.Active = store.Active{Kind: "preset", PresetID: "performance"}
		return nil
	})

	runFor(svc, 50*time.Millisecond)

	if b.applyCount() != 1 || b.limits["stapm-limit"] != 54 || b.limits["tctl-temp"] != 89 {
		t.Fatalf("applies = %d board = %v", b.applyCount(), b.limits)
	}
	if st.Get().AppliedAt == nil {
		t.Fatal("startup apply must set AppliedAt")
	}
}

func TestRunWithNothingSelectedAppliesNothing(t *testing.T) {
	b := newBoard()
	svc, _ := newService(t, b)

	runFor(svc, 50*time.Millisecond)

	if b.applyCount() != 0 {
		t.Fatalf("applies = %d, want 0", b.applyCount())
	}
}

func runFor(svc *core.Service, d time.Duration) {
	c, cancel := context.WithTimeout(ctx, d)
	defer cancel()
	svc.Run(c)
}

func TestReconcileRestoresRolledBackValue(t *testing.T) {
	b := newBoard()
	svc, st := newService(t, b)
	if _, err := svc.ApplyPreset(ctx, "eco"); err != nil {
		t.Fatal(err)
	}
	b.set("stapm-limit", 35)

	svc.Reconcile(ctx)

	if b.limits["stapm-limit"] != 15 || st.Get().RestoredAt == nil {
		t.Fatalf("board = %v restoredAt = %v", b.limits, st.Get().RestoredAt)
	}

	b.set("stapm-limit", 15.4)
	n := b.applyCount()
	svc.Reconcile(ctx)
	if b.applyCount() != n {
		t.Fatal("difference ≤0.5 must not trigger a restore")
	}
}

func TestReconcileDisabledDoesNothing(t *testing.T) {
	b := newBoard()
	svc, _ := newService(t, b)
	_, _ = svc.ApplyPreset(ctx, "eco")
	set := svc.Settings()
	set.ReconcileEnabled = false
	if _, err := svc.UpdateSettings(set); err != nil {
		t.Fatal(err)
	}
	b.set("stapm-limit", 35)
	n := b.applyCount()

	svc.Reconcile(ctx)

	if b.applyCount() != n {
		t.Fatal("disabled reconcile must not apply")
	}
}

func TestUpdateSettingsValidation(t *testing.T) {
	svc, st := newService(t, newBoard())

	bad := svc.Settings()
	bad.Bounds.Groups[limits.GroupPower] = limits.Range{Min: 5, Max: 200}
	bad.ReconcileSec = 0
	bad.Lang = "de"
	_, err := svc.UpdateSettings(bad)

	var ve *core.ValidationError
	if !errors.As(err, &ve) {
		t.Fatalf("err = %v", err)
	}
	fields := []string{}
	for _, f := range ve.Fields {
		fields = append(fields, f.Field)
	}
	slices.Sort(fields)
	if want := []string{"lang", "power", "reconcileSec"}; !slices.Equal(fields, want) {
		t.Fatalf("fields = %v, want %v", fields, want)
	}

	good := svc.Settings()
	good.Lang = "en"
	good.ReconcileSec = 3600
	good.Bounds.Groups[limits.GroupPower] = limits.Range{Min: 5, Max: 150}
	if _, err := svc.UpdateSettings(good); err != nil {
		t.Fatal(err)
	}
	if s := st.Get().Settings; s.Lang != "en" || s.ReconcileSec != 3600 || s.Bounds.Groups[limits.GroupPower].Max != 150 {
		t.Fatalf("saved = %+v", s)
	}
}

func TestCustomPresetCRUD(t *testing.T) {
	svc, _ := newService(t, newBoard())
	set := limits.Set{Values: map[string]float64{"stapm-limit": 25, "tctl-temp": 85}}

	p, err := svc.CreatePreset("  Тихий  ", set)
	if err != nil {
		t.Fatal(err)
	}
	if p.ID == "" || p.Builtin || p.Name != "Тихий" {
		t.Fatalf("created = %+v", p)
	}
	if _, err := svc.CreatePreset("тихий", set); !errors.Is(err, core.ErrNameTaken) {
		t.Fatalf("duplicate name err = %v", err)
	}
	var ve *core.ValidationError
	if _, err := svc.CreatePreset("", set); !errors.As(err, &ve) {
		t.Fatalf("empty name err = %v", err)
	}
	if _, err := svc.CreatePreset("Слишком", limits.Set{Values: map[string]float64{"stapm-limit": 500}}); !errors.As(err, &ve) {
		t.Fatalf("out-of-range preset err = %v", err)
	}

	name := "Тихий ночной"
	newSet := limits.Set{Values: map[string]float64{"stapm-limit": 18}}
	upd, err := svc.UpdatePreset(p.ID, &name, &newSet)
	if err != nil || upd.Name != name || !maps.Equal(upd.Set.Values, newSet.Values) {
		t.Fatalf("updated = %+v err = %v", upd, err)
	}

	if err := svc.DeletePreset(p.ID); err != nil {
		t.Fatal(err)
	}
	if err := svc.DeletePreset(p.ID); !errors.Is(err, core.ErrNotFound) {
		t.Fatalf("second delete err = %v", err)
	}
	if n := len(svc.Presets()); n != 3 {
		t.Fatalf("presets = %d", n)
	}
}

func TestBuiltinPresetRules(t *testing.T) {
	svc, _ := newService(t, newBoard())

	if err := svc.DeletePreset("eco"); !errors.Is(err, core.ErrBuiltin) {
		t.Fatalf("delete builtin err = %v", err)
	}
	name := "Эко+"
	if _, err := svc.UpdatePreset("eco", &name, nil); !errors.Is(err, core.ErrBuiltin) {
		t.Fatalf("rename builtin err = %v", err)
	}
	edited := limits.Set{Values: map[string]float64{"stapm-limit": 12, "fast-limit": 18, "slow-limit": 12, "tctl-temp": 75, "vrm-current": 60}}
	if p, err := svc.UpdatePreset("eco", nil, &edited); err != nil || p.Set.Values["vrm-current"] != 60 {
		t.Fatalf("edit builtin = %+v %v", p, err)
	}

	p, err := svc.ResetPreset("eco")
	if err != nil {
		t.Fatal(err)
	}
	if want := map[string]float64{"stapm-limit": 15, "fast-limit": 20, "slow-limit": 15, "tctl-temp": 80}; !maps.Equal(p.Set.Values, want) {
		t.Fatalf("reset = %v", p.Set.Values)
	}
	custom, _ := svc.CreatePreset("Мой", edited)
	if _, err := svc.ResetPreset(custom.ID); !errors.Is(err, core.ErrNotFound) {
		t.Fatalf("reset custom err = %v", err)
	}
}

func TestDeleteActivePresetSwitchesToManual(t *testing.T) {
	b := newBoard()
	svc, st := newService(t, b)
	set := limits.Set{Values: map[string]float64{"stapm-limit": 22, "tctl-temp": 88}}
	p, _ := svc.CreatePreset("Мой", set)
	if _, err := svc.ApplyPreset(ctx, p.ID); err != nil {
		t.Fatal(err)
	}

	if err := svc.DeletePreset(p.ID); err != nil {
		t.Fatal(err)
	}

	s := st.Get()
	if s.Active.Kind != "manual" || !maps.Equal(s.Manual.Values, set.Values) {
		t.Fatalf("active = %+v manual = %+v", s.Active, s.Manual)
	}
}

// ryzenadj v0.19.0 refuses one key with exit code 255: a partial success.
func TestApplyPartialRefusalKeepsMode(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("sh stub")
	}
	bin := filepath.Join(t.TempDir(), "ryzenadj")
	script := `#!/bin/sh
if [ "$1" = "--info" ]; then
  echo "CPU Family: Hawk Point"
  echo "| STAPM LIMIT | 15.000 | stapm-limit |"
  exit 0
fi
echo "Successfully set stapm_limit to 15000"
echo "set_fast_limit is not supported on this family"
echo "Successfully set slow_limit to 15000"
echo "Successfully set tctl_temp to 80"
exit 255
`
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	svc, st := newService(t, ryzenadj.NewCLI(bin))

	out, err := svc.ApplyPreset(ctx, "eco")

	if err != nil {
		t.Fatalf("ApplyPreset err = %v, want partial success", err)
	}
	if want := map[string]string{"fast-limit": "set_fast_limit is not supported on this family"}; !maps.Equal(out.Failed, want) {
		t.Fatalf("Failed = %v, want %v", out.Failed, want)
	}
	if s := st.Get(); s.Active != (store.Active{Kind: "preset", PresetID: "eco"}) || s.AppliedAt == nil {
		t.Fatalf("active = %+v appliedAt = %v, want eco saved", s.Active, s.AppliedAt)
	}
}

func TestReleaseStopsManaging(t *testing.T) {
	b := newBoard()
	svc, st := newService(t, b)
	if _, err := svc.ApplyPreset(ctx, "eco"); err != nil {
		t.Fatal(err)
	}
	b.set("fast-limit", 30)
	b.frozen["fast-limit"] = true
	for range 3 {
		svc.Reconcile(ctx)
	}
	if len(svc.Status(ctx).NotAccepted) != 1 {
		t.Fatal("precondition: fast-limit must be not accepted")
	}

	if err := svc.Release(); err != nil {
		t.Fatal(err)
	}

	if a := st.Get().Active; a.Kind != store.KindNone || a.PresetID != "" {
		t.Fatalf("active = %+v, want none", a)
	}
	s := svc.Status(ctx)
	if s.Desired != nil || len(s.Mismatch) != 0 || len(s.NotAccepted) != 0 {
		t.Fatalf("status after release = desired %v mismatch %v notAccepted %v", s.Desired, s.Mismatch, s.NotAccepted)
	}
	n := b.applyCount()
	b.frozen["fast-limit"] = false
	b.set("stapm-limit", 40)
	svc.Reconcile(ctx)
	restarted := core.New(b, st, slog.New(slog.NewTextHandler(io.Discard, nil)))
	runFor(restarted, 50*time.Millisecond)
	if b.applyCount() != n {
		t.Fatalf("applies after release = %d, want %d", b.applyCount(), n)
	}

	if _, err := svc.ApplyPreset(ctx, "balance"); err != nil {
		t.Fatal(err)
	}
	if a := st.Get().Active; a.Kind != store.KindPreset || a.PresetID != "balance" {
		t.Fatalf("apply after release must manage again: %+v", a)
	}
}

func TestEmptySetIsRejected(t *testing.T) {
	b := newBoard()
	svc, st := newService(t, b)
	last := limits.Set{Values: map[string]float64{"stapm-limit": 20}}
	if _, err := svc.ApplyManual(ctx, last); err != nil {
		t.Fatal(err)
	}
	n := b.applyCount()

	fieldsOf := func(err error) []limits.FieldError {
		t.Helper()
		var ve *core.ValidationError
		if !errors.As(err, &ve) {
			t.Fatalf("err = %v, want *ValidationError", err)
		}
		return ve.Fields
	}

	_, err := svc.ApplyManual(ctx, limits.Set{Values: map[string]float64{}})
	if got, want := fieldsOf(err), []limits.FieldError{{Field: "manual", Code: "empty"}}; !slices.Equal(got, want) {
		t.Fatalf("manual fields = %+v, want %+v", got, want)
	}
	if b.applyCount() != n || !maps.Equal(st.Get().Manual.Values, last.Values) {
		t.Fatalf("empty manual must not be applied or overwrite the last values: %+v", st.Get().Manual)
	}

	wantSet := []limits.FieldError{{Field: "set", Code: "empty"}}
	_, err = svc.CreatePreset("Пустой", limits.Set{})
	if got := fieldsOf(err); !slices.Equal(got, wantSet) {
		t.Fatalf("create fields = %+v", got)
	}
	empty := limits.Set{}
	_, err = svc.UpdatePreset("eco", nil, &empty)
	if got := fieldsOf(err); !slices.Equal(got, wantSet) {
		t.Fatalf("update fields = %+v", got)
	}
	if p, _ := svc.UpdatePreset("eco", nil, nil); len(p.Set.Values) == 0 {
		t.Fatal("eco must keep its values")
	}
}

func TestReconcileReadErrorAppliesNothing(t *testing.T) {
	b := newBoard()
	svc, _ := newService(t, b)
	if _, err := svc.ApplyPreset(ctx, "eco"); err != nil {
		t.Fatal(err)
	}
	n := b.applyCount()
	b.mu.Lock()
	b.infoErr = fmt.Errorf("%w: CPU Family: Hawk Point", ryzenadj.ErrNoTable)
	b.mu.Unlock()

	for range 5 {
		svc.Reconcile(ctx)
	}

	s := svc.Status(ctx)
	if b.applyCount() != n || len(s.NotAccepted) != 0 {
		t.Fatalf("applies = %d (want %d), notAccepted = %v", b.applyCount(), n, s.NotAccepted)
	}
	if s.Available || s.Error == "" {
		t.Fatalf("status = available %v error %q", s.Available, s.Error)
	}
}
