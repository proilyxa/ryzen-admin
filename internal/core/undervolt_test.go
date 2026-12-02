package core_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"ryzen-admin/internal/bench"
	"ryzen-admin/internal/core"
	"ryzen-admin/internal/limits"
	"ryzen-admin/internal/ryzenadj"
	"ryzen-admin/internal/store"
)

func iptr(v int) *int { return &v }

// diskWatch records, at each offset apply, whether the trial marker was already on disk.
type diskWatch struct {
	*board
	dir string

	mu          sync.Mutex
	trialOnDisk []bool
	bootOnDisk  []bool
}

func (d *diskWatch) Apply(c context.Context, s limits.Set) (ryzenadj.ApplyResult, error) {
	if _, ok := s.Values["set-coall"]; ok {
		raw, _ := os.ReadFile(filepath.Join(d.dir, "state.json"))
		var st struct {
			Undervolt struct {
				Trial *json.RawMessage `json:"trial"`
				Boot  *json.RawMessage `json:"boot"`
			} `json:"undervolt"`
		}
		_ = json.Unmarshal(raw, &st)
		d.mu.Lock()
		d.trialOnDisk = append(d.trialOnDisk, st.Undervolt.Trial != nil)
		d.bootOnDisk = append(d.bootOnDisk, st.Undervolt.Boot != nil)
		d.mu.Unlock()
	}
	return d.board.Apply(c, s)
}

func uvService(t *testing.T, a ryzenadj.Adjuster, dir string, extra ...core.Option) (*core.Service, *store.Store) {
	t.Helper()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	opts := bench.Options{Fake: true, StressNgPath: filepath.Join(t.TempDir(), "none"), Second: 2 * time.Millisecond}
	return core.New(a, st, slog.New(slog.NewTextHandler(io.Discard, nil)), append([]core.Option{core.WithBench(opts)}, extra...)...), st
}

func waitUndervolt(t *testing.T, svc *core.Service, status string) core.UndervoltState {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		if u := svc.Undervolt(); u.Status == status {
			return u
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatalf("undervolt status did not become %q: %+v", status, svc.Undervolt())
	return core.UndervoltState{}
}

func (b *board) appliedOffsets() []limits.Set {
	b.mu.Lock()
	defer b.mu.Unlock()
	var out []limits.Set
	for _, s := range b.applies {
		_, all := s.Values["set-coall"]
		_, gfx := s.Values["set-cogfx"]
		if all || gfx {
			out = append(out, s.Clone())
		}
	}
	return out
}

func testReq(all, gfx *int) core.UndervoltTestRequest {
	return core.UndervoltTestRequest{CoAll: all, CoGfx: gfx, DurationSec: 60, Load: bench.LoadBuiltin}
}

func TestUndervoltTestVerifiedSaveAndRestart(t *testing.T) {
	dir := t.TempDir()
	b := newBoard()
	w := &diskWatch{board: b, dir: dir}
	svc, st := uvService(t, w, dir, core.WithBootGrace(time.Second))
	if _, err := svc.ApplyPreset(ctx, "balance"); err != nil {
		t.Fatal(err)
	}

	out, err := svc.UndervoltTest(ctx, testReq(iptr(-20), iptr(-5)))
	if err != nil {
		t.Fatal(err)
	}
	if out.Run == nil || out.Run.Threads != bench.ThreadsAll || out.Run.Undervolt == nil || *out.Run.Undervolt.CoAll != -20 {
		t.Fatalf("run = %+v", out.Run)
	}
	if u := svc.Undervolt(); u.Status != "testing" && u.Status != "verified" {
		t.Fatalf("status right after test = %q", u.Status)
	}
	if len(w.trialOnDisk) != 1 || !w.trialOnDisk[0] {
		t.Fatalf("trial on disk before ryzenadj: %v", w.trialOnDisk)
	}
	sent := b.appliedOffsets()
	if len(sent) != 1 || sent[0].Values["set-coall"] != -20 || sent[0].Values["set-cogfx"] != -5 {
		t.Fatalf("applied offsets = %v", sent)
	}

	u := waitUndervolt(t, svc, "verified")
	if u.Trial == nil || u.Trial.VerifiedAt == nil || u.Saved != nil || u.LastSentAt == nil {
		t.Fatalf("verified state = %+v", u)
	}
	hist := st.Get().BenchHistory
	if len(hist) != 1 || hist[0].Undervolt == nil || *hist[0].Undervolt.CoAll != -20 || *hist[0].Undervolt.CoGfx != -5 {
		t.Fatalf("history = %+v", hist)
	}

	if _, err := svc.UndervoltSave(ctx); err != nil {
		t.Fatal(err)
	}
	u = svc.Undervolt()
	if u.Status != "none" || u.Trial != nil || u.Saved == nil || *u.Saved.CoAll != -20 || *u.Saved.CoGfx != -5 {
		t.Fatalf("after save = %+v", u)
	}

	if bt := st.Get().Undervolt.Boot; bt == nil || *bt.CoAll != -20 {
		t.Fatalf("boot marker after save = %+v", bt)
	}
	for deadline := time.Now().Add(15 * time.Second); st.Get().Undervolt.Boot != nil; time.Sleep(2 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("boot marker after save not cleared after grace")
		}
	}
	b2 := newBoard()
	svc2, _ := uvService(t, b2, dir)
	runFor(svc2, 50*time.Millisecond)
	sent = b2.appliedOffsets()
	if len(sent) != 1 || sent[0].Values["set-coall"] != -20 || sent[0].Values["set-cogfx"] != -5 || sent[0].Values["stapm-limit"] != 35 {
		t.Fatalf("startup applies = %v", b2.applies)
	}
	if svc2.Undervolt().LastCrash != nil {
		t.Fatal("saved offset is not a crash")
	}
}

func TestUndervoltCrashedAttemptIsNeverAppliedOnStart(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 12, 1, 9, 30, 0, 0, time.UTC)
	_ = st.Update(func(s *store.State) error {
		s.Undervolt.Trial = &store.UndervoltTrial{Undervolt: limits.Undervolt{CoAll: iptr(-25), CoGfx: iptr(-10)}, StartedAt: at}
		s.Undervolt.Saved = &limits.Undervolt{CoAll: iptr(-10)}
		return nil
	})

	b := newBoard()
	svc, st2 := uvService(t, b, dir)
	runFor(svc, 50*time.Millisecond)

	for _, s := range b.appliedOffsets() {
		if s.Values["set-coall"] == -25 || s.Values["set-cogfx"] == -10 {
			t.Fatalf("crashed attempt applied on start: %v", s.Values)
		}
	}
	if sent := b.appliedOffsets(); len(sent) != 1 || sent[0].Values["set-coall"] != -10 {
		t.Fatalf("saved offset must be applied on start: %v", sent)
	}
	u := svc.Undervolt()
	if u.Trial != nil || st2.Get().Undervolt.Trial != nil {
		t.Fatalf("trial must be removed: %+v", u.Trial)
	}
	if u.LastCrash == nil || *u.LastCrash.CoAll != -25 || *u.LastCrash.CoGfx != -10 || !u.LastCrash.At.Equal(at) {
		t.Fatalf("lastCrash = %+v", u.LastCrash)
	}
	if err := svc.UndervoltDismissCrash(); err != nil {
		t.Fatal(err)
	}
	if svc.Undervolt().LastCrash != nil {
		t.Fatal("dismiss must clear lastCrash")
	}

	dir2 := t.TempDir()
	st3, _ := store.Open(dir2)
	_ = st3.Update(func(s *store.State) error {
		s.Undervolt.Trial = &store.UndervoltTrial{Undervolt: limits.Undervolt{CoAll: iptr(-30)}, StartedAt: at}
		return nil
	})
	b3 := newBoard()
	svc3, _ := uvService(t, b3, dir2)
	runFor(svc3, 50*time.Millisecond)
	if sent := b3.appliedOffsets(); len(sent) != 0 {
		t.Fatalf("unverified offset applied on start: %v", sent)
	}
}

func TestUndervoltStoppedRunIsUnverified(t *testing.T) {
	b := newBoard()
	svc, st := uvService(t, b, t.TempDir())
	req := testReq(iptr(-15), nil)
	req.DurationSec = 3600
	if _, err := svc.UndervoltTest(ctx, req); err != nil {
		t.Fatal(err)
	}
	if u := svc.Undervolt(); u.Status != "testing" || u.Trial == nil || u.RunID == "" {
		t.Fatalf("testing state = %+v", u)
	}
	if _, err := svc.UndervoltTest(ctx, testReq(iptr(-5), nil)); !errors.Is(err, bench.ErrRunning) {
		t.Fatalf("second test err = %v", err)
	}
	svc.BenchStop()

	u := waitUndervolt(t, svc, "unverified")
	if u.Reason != bench.ReasonStopped || u.Trial != nil || u.Saved != nil || st.Get().Undervolt.Trial != nil {
		t.Fatalf("unverified state = %+v", u)
	}
	if _, err := svc.UndervoltSave(ctx); !errors.Is(err, core.ErrNotVerified) {
		t.Fatalf("save unverified err = %v", err)
	}
	if st.Get().Undervolt.Saved != nil {
		t.Fatal("nothing must be saved")
	}
}

func TestUndervoltValidationAndRefusal(t *testing.T) {
	b := newBoard()
	svc, st := uvService(t, b, t.TempDir())

	var ve *core.ValidationError
	if _, err := svc.UndervoltTest(ctx, testReq(iptr(-31), iptr(1))); !errors.As(err, &ve) || len(ve.Fields) != 2 || ve.Fields[0].Field != "coAll" {
		t.Fatalf("out of range err = %v", err)
	}
	if _, err := svc.UndervoltTest(ctx, testReq(nil, nil)); !errors.As(err, &ve) {
		t.Fatalf("empty err = %v", err)
	}
	if len(b.appliedOffsets()) != 0 || st.Get().Undervolt.Trial != nil {
		t.Fatal("invalid request must change nothing")
	}

	set := st.Get().Settings
	set.Bounds.Groups[limits.GroupUndervolt] = limits.Range{Min: -50, Max: 0}
	if _, err := svc.UpdateSettings(set); err != nil {
		t.Fatal(err)
	}
	b.refuse = map[string]string{"set-coall": "set_coall is rejected by SMU"}
	out, err := svc.UndervoltTest(ctx, testReq(iptr(-45), nil))
	if err != nil {
		t.Fatal(err)
	}
	if out.Failed["set-coall"] != "set_coall is rejected by SMU" || out.Run != nil {
		t.Fatalf("refusal outcome = %+v", out)
	}
	if u := svc.Undervolt(); u.Status != "unverified" || u.Trial != nil || svc.BenchSnapshot(0).Running {
		t.Fatalf("after refusal = %+v", u)
	}
}

func TestUndervoltReconcileReleaseAndReset(t *testing.T) {
	b := newBoard()
	svc, st := uvService(t, b, t.TempDir())
	_ = st.Update(func(s *store.State) error {
		s.Undervolt.Saved = &limits.Undervolt{CoAll: iptr(-12), CoGfx: iptr(-3)}
		return nil
	})
	if _, err := svc.ApplyPreset(ctx, "eco"); err != nil {
		t.Fatal(err)
	}

	svc.Reconcile(ctx)
	svc.Reconcile(ctx)
	if sent := b.appliedOffsets(); len(sent) != 2 || sent[1].Values["set-coall"] != -12 || sent[1].Values["set-cogfx"] != -3 {
		t.Fatalf("reconcile offsets = %v", sent)
	}
	b.set("stapm-limit", 50) // the firmware rolled it back; the restore goes in the same call
	svc.Reconcile(ctx)
	sent := b.appliedOffsets()
	if len(sent) != 3 || sent[2].Values["stapm-limit"] != 15 || sent[2].Values["set-coall"] != -12 {
		t.Fatalf("restore with offsets = %v", sent)
	}

	if err := svc.Release(); err != nil {
		t.Fatal(err)
	}
	svc.Reconcile(ctx)
	if sent := b.appliedOffsets(); len(sent) != 4 || sent[3].Values["set-coall"] != -12 {
		t.Fatalf("after release = %v", sent)
	}

	if _, err := svc.UndervoltReset(ctx); err != nil {
		t.Fatal(err)
	}
	sent = b.appliedOffsets()
	if len(sent) != 5 || sent[4].Values["set-coall"] != 0 || sent[4].Values["set-cogfx"] != 0 {
		t.Fatalf("reset = %v", sent)
	}
	if u := svc.Undervolt(); u.Saved != nil || u.Trial != nil {
		t.Fatalf("after reset = %+v", u)
	}
	svc.Reconcile(ctx)
	if n := len(b.appliedOffsets()); n != 5 {
		t.Fatalf("forgotten offset still sent: %d", n)
	}
}

func TestUndervoltPresets(t *testing.T) {
	b := newBoard()
	svc, _ := uvService(t, b, t.TempDir())

	p, err := svc.CreateUndervoltPreset(" мягкий ", limits.Undervolt{CoAll: iptr(-10), CoGfx: iptr(-5)})
	if err != nil {
		t.Fatal(err)
	}
	if p.Name != "мягкий" || p.VerifiedAt != nil {
		t.Fatalf("created = %+v", p)
	}
	if _, err := svc.CreateUndervoltPreset("МЯГКИЙ", limits.Undervolt{CoAll: iptr(-1)}); !errors.Is(err, core.ErrNameTaken) {
		t.Fatalf("duplicate name err = %v", err)
	}
	var ve *core.ValidationError
	if _, err := svc.CreateUndervoltPreset("x", limits.Undervolt{CoAll: iptr(-40)}); !errors.As(err, &ve) {
		t.Fatalf("out of range err = %v", err)
	}
	if _, err := svc.CreateUndervoltPreset("", limits.Undervolt{CoAll: iptr(-1)}); !errors.As(err, &ve) {
		t.Fatalf("empty name err = %v", err)
	}
	other, _ := svc.CreateUndervoltPreset("другой", limits.Undervolt{CoAll: iptr(-10)})

	if _, err := svc.ApplyUndervoltPreset(ctx, p.ID, false); !errors.Is(err, core.ErrNeedsConfirm) {
		t.Fatalf("apply unverified err = %v", err)
	}
	if len(b.appliedOffsets()) != 0 {
		t.Fatal("unconfirmed unverified preset must not be applied")
	}

	if _, err := svc.UndervoltTest(ctx, testReq(iptr(-10), iptr(-5))); err != nil {
		t.Fatal(err)
	}
	waitUndervolt(t, svc, "verified")
	var got, gotOther store.UndervoltPreset
	for _, x := range svc.Undervolt().Presets {
		switch x.ID {
		case p.ID:
			got = x
		case other.ID:
			gotOther = x
		}
	}
	if got.VerifiedAt == nil || gotOther.VerifiedAt != nil {
		t.Fatalf("verified marks: same=%v other=%v", got.VerifiedAt, gotOther.VerifiedAt)
	}

	if _, err := svc.RenameUndervoltPreset(p.ID, "другой"); !errors.Is(err, core.ErrNameTaken) {
		t.Fatalf("rename to taken err = %v", err)
	}
	if r, err := svc.RenameUndervoltPreset(p.ID, "тихий"); err != nil || r.Name != "тихий" || r.VerifiedAt == nil {
		t.Fatalf("rename = %+v %v", r, err)
	}

	before := len(b.appliedOffsets())
	if _, err := svc.ApplyUndervoltPreset(ctx, p.ID, false); err != nil {
		t.Fatal(err)
	}
	sent := b.appliedOffsets()
	if len(sent) != before+1 || sent[len(sent)-1].Values["set-coall"] != -10 || sent[len(sent)-1].Values["set-cogfx"] != -5 {
		t.Fatalf("apply preset sent = %v", sent)
	}
	if u := svc.Undervolt(); u.Saved == nil || *u.Saved.CoAll != -10 || u.Trial != nil {
		t.Fatalf("after apply preset = %+v", u)
	}

	if err := svc.DeleteUndervoltPreset(p.ID); err != nil {
		t.Fatal(err)
	}
	if err := svc.DeleteUndervoltPreset(p.ID); !errors.Is(err, core.ErrNotFound) {
		t.Fatalf("delete twice err = %v", err)
	}
	if _, err := svc.ApplyUndervoltPreset(ctx, "nope", false); !errors.Is(err, core.ErrNotFound) {
		t.Fatalf("apply unknown err = %v", err)
	}
}

func TestUndervoltExportImport(t *testing.T) {
	b := newBoard()
	svc, st := uvService(t, b, t.TempDir())
	verified := time.Now().UTC()
	_ = st.Update(func(s *store.State) error {
		s.UndervoltPresets = []store.UndervoltPreset{
			{ID: "a", Name: "мягкий", Undervolt: limits.Undervolt{CoAll: iptr(-10)}, VerifiedAt: &verified},
		}
		return nil
	})

	exp := svc.ExportUndervoltPresets()
	raw, _ := json.Marshal(exp)
	want := `{"format":"ryzen-admin-undervolt","version":1,"presets":[{"name":"мягкий","coAll":-10,"coGfx":null}]}`
	if string(raw) != want {
		t.Fatalf("export = %s\nwant     %s", raw, want)
	}

	file := `{"format":"ryzen-admin-undervolt","version":1,"presets":[
		{"name":"мягкий","coAll":-12,"coGfx":-4,"verifiedAt":"2026-01-01T00:00:00Z"},
		{"name":"мягкий","coAll":-14},
		{"name":"igpu","coGfx":-8}
	]}`
	n, err := svc.ImportUndervoltPresets([]byte(file))
	if err != nil || n != 3 {
		t.Fatalf("import = %d %v", n, err)
	}
	ps := svc.Undervolt().Presets
	names := []string{}
	for _, p := range ps {
		names = append(names, p.Name)
		if p.ID != "a" && p.VerifiedAt != nil {
			t.Fatalf("imported preset must not be verified: %+v", p)
		}
	}
	if strings.Join(names, "|") != "мягкий|мягкий (2)|мягкий (3)|igpu" {
		t.Fatalf("names = %v", names)
	}
	if *ps[1].CoAll != -12 || *ps[1].CoGfx != -4 || ps[3].CoAll != nil || *ps[3].CoGfx != -8 {
		t.Fatalf("values = %+v", ps)
	}

	var ve *core.ValidationError
	bad := `{"format":"ryzen-admin-undervolt","version":1,"presets":[{"name":"ok","coAll":-5},{"name":"x","coAll":-31}]}`
	if _, err := svc.ImportUndervoltPresets([]byte(bad)); !errors.As(err, &ve) || ve.Fields[0].Field != "presets[1].coAll" {
		t.Fatalf("out of range import err = %v", err)
	}
	for _, broken := range []string{
		`{"format":"ryzen-admin-undervolt","version":1,"presets":[`,
		`{"format":"something-else","version":1,"presets":[]}`,
		`{"format":"ryzen-admin-undervolt","version":2,"presets":[]}`,
		`{"format":"ryzen-admin-undervolt","version":1}`,
		`{"format":"ryzen-admin-undervolt","version":1,"presets":[{"name":"half","coAll":-1.5}]}`,
		`[1,2,3]`,
	} {
		if _, err := svc.ImportUndervoltPresets([]byte(broken)); !errors.Is(err, core.ErrBadFile) {
			t.Fatalf("import %s: err = %v, want ErrBadFile", broken, err)
		}
	}
	if got := len(svc.Undervolt().Presets); got != 4 {
		t.Fatalf("failed imports changed presets: %d", got)
	}
}

func TestSavedOffsetBootMarkerWrittenBeforeSendAndCleared(t *testing.T) {
	dir := t.TempDir()
	b := newBoard()
	w := &diskWatch{board: b, dir: dir}
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	_ = st.Update(func(s *store.State) error {
		s.Undervolt.Saved = &limits.Undervolt{CoAll: iptr(-12)}
		return nil
	})
	svc := core.New(w, st, slog.New(slog.NewTextHandler(io.Discard, nil)), core.WithBootGrace(20*time.Millisecond))

	c, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() { svc.Run(c); close(done) }()
	deadline := time.Now().Add(15 * time.Second)
	for st.Get().Undervolt.Boot != nil || len(b.appliedOffsets()) == 0 {
		if time.Now().After(deadline) {
			t.Fatalf("boot marker not cleared after grace: %+v", st.Get().Undervolt.Boot)
		}
		time.Sleep(2 * time.Millisecond)
	}
	cancel()
	<-done
	w.mu.Lock()
	defer w.mu.Unlock()
	if len(w.bootOnDisk) != 1 || !w.bootOnDisk[0] {
		t.Fatalf("boot marker on disk before sending saved: %v", w.bootOnDisk)
	}

	svc2 := core.New(newBoard(), st, slog.New(slog.NewTextHandler(io.Discard, nil)), core.WithBootGrace(time.Hour))
	runFor(svc2, 30*time.Millisecond)
	if st.Get().Undervolt.Boot != nil {
		t.Fatal("graceful stop must clear the boot marker")
	}
}

func TestSavedOffsetCrashAtBootIsSuspended(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 12, 1, 3, 0, 0, 0, time.UTC)
	_ = st.Update(func(s *store.State) error {
		s.Active = store.Active{Kind: "preset", PresetID: "eco"}
		s.Undervolt.Saved = &limits.Undervolt{CoAll: iptr(-12), CoGfx: iptr(-3)}
		s.Undervolt.Boot = &store.UndervoltBoot{Undervolt: limits.Undervolt{CoAll: iptr(-12), CoGfx: iptr(-3)}, At: at}
		return nil
	})
	b := newBoard()
	svc := core.New(b, st, slog.New(slog.NewTextHandler(io.Discard, nil)))
	runFor(svc, 50*time.Millisecond)
	svc.Reconcile(ctx)
	svc.Reconcile(ctx)

	if sent := b.appliedOffsets(); len(sent) != 0 {
		t.Fatalf("suspended saved offset sent: %v", sent)
	}
	if b.applyCount() == 0 {
		t.Fatal("limits must still be applied on start")
	}
	u := svc.Undervolt()
	if u.SavedCrash == nil || *u.SavedCrash.CoAll != -12 || !u.SavedCrash.At.Equal(at) || u.Saved == nil {
		t.Fatalf("savedCrash = %+v saved = %+v", u.SavedCrash, u.Saved)
	}
	if st.Get().Undervolt.Boot != nil {
		t.Fatal("boot marker must be consumed")
	}

	if _, err := svc.UndervoltReapply(ctx); err != nil {
		t.Fatal(err)
	}
	sent := b.appliedOffsets()
	if len(sent) != 1 || sent[0].Values["set-coall"] != -12 {
		t.Fatalf("reapply sent = %v", sent)
	}
	if svc.Undervolt().SavedCrash != nil {
		t.Fatal("reapply must clear savedCrash")
	}
	svc.Reconcile(ctx)
	if n := len(b.appliedOffsets()); n != 2 {
		t.Fatalf("reconcile after reapply: %d offsets sent", n)
	}

	_ = st.Update(func(s *store.State) error {
		s.Undervolt.SavedCrash = &store.UndervoltCrash{Undervolt: limits.Undervolt{CoAll: iptr(-12)}, At: at}
		return nil
	})
	if _, err := svc.UndervoltReset(ctx); err != nil {
		t.Fatal(err)
	}
	if u := svc.Undervolt(); u.SavedCrash != nil || u.Saved != nil {
		t.Fatalf("after reset = %+v", u)
	}
}

// gate blocks Apply with stapm-limit=21 so the test can hold opMu and order the calls.
type gate struct {
	*board
	release chan struct{}
	entered chan struct{}
}

func (g *gate) Apply(c context.Context, s limits.Set) (ryzenadj.ApplyResult, error) {
	if s.Values["stapm-limit"] == 21 {
		close(g.entered)
		<-g.release
	}
	return g.board.Apply(c, s)
}

// reconcile starts before the trial marker is written, yet must not send the stale saved
// offset after the trial offset.
func TestReconcileDoesNotOverrideTrialOffset(t *testing.T) {
	g := &gate{board: newBoard(), release: make(chan struct{}), entered: make(chan struct{})}
	svc, st := uvService(t, g, t.TempDir())
	_ = st.Update(func(s *store.State) error {
		s.Undervolt.Saved = &limits.Undervolt{CoAll: iptr(-12)}
		return nil
	})

	// 1. A user apply holds opMu (Apply waits on the gate).
	applied := make(chan error, 1)
	go func() {
		_, err := svc.ApplyManual(ctx, limits.Set{Values: map[string]float64{"stapm-limit": 21}})
		applied <- err
	}()
	<-g.entered
	// 2. Reconcile starts and waits for opMu.
	reconciled := make(chan struct{})
	go func() { svc.Reconcile(ctx); close(reconciled) }()
	waitBlockedIn(t, "core.(*Service).Reconcile(")
	// 3. Test starts and waits too.
	tested := make(chan error, 1)
	go func() {
		_, err := svc.UndervoltTest(ctx, core.UndervoltTestRequest{CoAll: iptr(-7), DurationSec: 3600, Load: bench.LoadBuiltin})
		tested <- err
	}()
	waitBlockedIn(t, "core.(*Service).UndervoltTest(")
	time.Sleep(5 * time.Millisecond) // over 1 ms in the queue: the mutex switches to handoff mode
	close(g.release)
	if err := <-applied; err != nil {
		t.Fatal(err)
	}
	<-reconciled
	if err := <-tested; err != nil {
		t.Fatal(err)
	}
	svc.BenchStop()

	sent := g.appliedOffsets()
	trialAt := -1
	for i, s := range sent {
		if s.Values["set-coall"] == -7 {
			trialAt = i
		}
	}
	if trialAt < 0 {
		t.Fatalf("trial offset not sent: %v", sent)
	}
	for _, s := range sent[trialAt+1:] {
		if s.Values["set-coall"] == -12 {
			t.Fatalf("saved offset sent after the trial offset: %v", sent)
		}
	}
}

type flaky struct {
	ryzenadj.Adjuster
	mu       sync.Mutex
	fails    int
	attempts int
}

func (f *flaky) Apply(c context.Context, s limits.Set) (ryzenadj.ApplyResult, error) {
	f.mu.Lock()
	f.attempts++
	fail := f.fails > 0
	if fail {
		f.fails--
	}
	f.mu.Unlock()
	if fail {
		return ryzenadj.ApplyResult{}, errors.New("ryzenadj: timeout")
	}
	return f.Adjuster.Apply(c, s)
}

func (f *flaky) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.attempts
}

// The failed start apply may still have sent the offset, so the boot marker stays.
func TestSavedOffsetStartupApplyErrorKeepsBootMarker(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	_ = st.Update(func(s *store.State) error {
		s.Active = store.Active{Kind: "preset", PresetID: "eco"}
		s.Undervolt.Saved = &limits.Undervolt{CoAll: iptr(-12)}
		return nil
	})
	b := newBoard()
	w := &diskWatch{board: b, dir: dir}
	f := &flaky{Adjuster: w, fails: 1}
	svc := core.New(f, st, slog.New(slog.NewTextHandler(io.Discard, nil)), core.WithBootGrace(time.Second))

	c, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() { svc.Run(c); close(done) }()
	defer func() { cancel(); <-done }()
	for f.count() == 0 {
		time.Sleep(time.Millisecond)
	}
	time.Sleep(20 * time.Millisecond)
	if st.Get().Undervolt.Boot == nil {
		t.Fatal("startup apply error must not clear the boot marker: saved is still sent by reconcile")
	}

	svc.Reconcile(ctx)
	w.mu.Lock()
	onDisk := append([]bool(nil), w.bootOnDisk...)
	w.mu.Unlock()
	if sent := b.appliedOffsets(); len(sent) != 1 || sent[0].Values["set-coall"] != -12 {
		t.Fatalf("reconcile must send saved: %v", sent)
	}
	if len(onDisk) != 1 || !onDisk[0] {
		t.Fatalf("first saved send after start must go with the boot marker on disk: %v", onDisk)
	}
	deadline := time.Now().Add(15 * time.Second)
	for st.Get().Undervolt.Boot != nil {
		if time.Now().After(deadline) {
			t.Fatal("boot marker not cleared after grace while the service runs")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestUndervoltReapplyDuringTestIsRefused(t *testing.T) {
	b := newBoard()
	svc, st := uvService(t, b, t.TempDir())
	at := time.Date(2026, 12, 1, 3, 0, 0, 0, time.UTC)
	_ = st.Update(func(s *store.State) error {
		s.Undervolt.Saved = &limits.Undervolt{CoAll: iptr(-12)}
		s.Undervolt.SavedCrash = &store.UndervoltCrash{Undervolt: limits.Undervolt{CoAll: iptr(-12)}, At: at}
		return nil
	})
	req := testReq(iptr(-5), nil)
	req.DurationSec = 3600
	if _, err := svc.UndervoltTest(ctx, req); err != nil {
		t.Fatal(err)
	}
	defer svc.BenchStop()
	before := len(b.appliedOffsets())

	if _, err := svc.UndervoltReapply(ctx); !errors.Is(err, bench.ErrRunning) {
		t.Fatalf("reapply during test err = %v, want bench.ErrRunning", err)
	}
	if n := len(b.appliedOffsets()); n != before {
		t.Fatalf("reapply during test sent offsets: %v", b.appliedOffsets()[before:])
	}
	if st.Get().Undervolt.SavedCrash == nil {
		t.Fatal("reapply during test must keep the suspension")
	}
}

func TestUndervoltReapplyWritesBootMarkerAndStartsGrace(t *testing.T) {
	dir := t.TempDir()
	b := newBoard()
	w := &diskWatch{board: b, dir: dir}
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 12, 1, 3, 0, 0, 0, time.UTC)
	_ = st.Update(func(s *store.State) error {
		s.Undervolt.Saved = &limits.Undervolt{CoAll: iptr(-12)}
		s.Undervolt.SavedCrash = &store.UndervoltCrash{Undervolt: limits.Undervolt{CoAll: iptr(-12)}, At: at}
		return nil
	})
	svc := core.New(w, st, slog.New(slog.NewTextHandler(io.Discard, nil)), core.WithBootGrace(time.Second))

	if _, err := svc.UndervoltReapply(ctx); err != nil {
		t.Fatal(err)
	}
	w.mu.Lock()
	onDisk := append([]bool(nil), w.bootOnDisk...)
	w.mu.Unlock()
	if len(onDisk) != 1 || !onDisk[0] {
		t.Fatalf("reapply must write the boot marker before sending: %v", onDisk)
	}
	if b := st.Get().Undervolt.Boot; b == nil || *b.CoAll != -12 {
		t.Fatalf("boot marker after reapply = %+v", b)
	}
	deadline := time.Now().Add(15 * time.Second)
	for st.Get().Undervolt.Boot != nil {
		if time.Now().After(deadline) {
			t.Fatal("boot marker after reapply not cleared after grace")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestUndervoltPresetWithCrashValuesNeedsConfirm(t *testing.T) {
	b := newBoard()
	svc, st := uvService(t, b, t.TempDir())
	at := time.Date(2026, 12, 1, 3, 0, 0, 0, time.UTC)
	_ = st.Update(func(s *store.State) error {
		s.Undervolt.Saved = &limits.Undervolt{CoAll: iptr(-12), CoGfx: iptr(-3)}
		s.Undervolt.SavedCrash = &store.UndervoltCrash{Undervolt: limits.Undervolt{CoAll: iptr(-12), CoGfx: iptr(-3)}, At: at}
		s.UndervoltPresets = []store.UndervoltPreset{
			{ID: "crash", Name: "уронивший", Undervolt: limits.Undervolt{CoAll: iptr(-12), CoGfx: iptr(-3)}, VerifiedAt: &at},
			{ID: "soft", Name: "мягче", Undervolt: limits.Undervolt{CoAll: iptr(-7), CoGfx: iptr(-3)}, VerifiedAt: &at},
		}
		return nil
	})

	if _, err := svc.ApplyUndervoltPreset(ctx, "crash", false); !errors.Is(err, core.ErrNeedsConfirm) {
		t.Fatalf("apply crash preset without confirm err = %v, want ErrNeedsConfirm", err)
	}
	if n := len(b.appliedOffsets()); n != 0 || st.Get().Undervolt.SavedCrash == nil {
		t.Fatalf("unconfirmed apply changed something: sent %d, savedCrash %+v", n, st.Get().Undervolt.SavedCrash)
	}

	if _, err := svc.ApplyUndervoltPreset(ctx, "crash", true); err != nil {
		t.Fatal(err)
	}
	if sent := b.appliedOffsets(); len(sent) != 1 || sent[0].Values["set-coall"] != -12 || st.Get().Undervolt.SavedCrash != nil {
		t.Fatalf("confirmed apply: sent %v, savedCrash %+v", sent, st.Get().Undervolt.SavedCrash)
	}

	_ = st.Update(func(s *store.State) error {
		s.Undervolt.SavedCrash = &store.UndervoltCrash{Undervolt: limits.Undervolt{CoAll: iptr(-12), CoGfx: iptr(-3)}, At: at}
		return nil
	})
	if _, err := svc.ApplyUndervoltPreset(ctx, "soft", false); err != nil {
		t.Fatalf("apply other preset err = %v", err)
	}
}

func TestUndervoltSentSinceStart(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 12, 1, 3, 0, 0, 0, time.UTC)
	_ = st.Update(func(s *store.State) error {
		s.Undervolt.Saved = &limits.Undervolt{CoAll: iptr(-12)}
		s.Undervolt.LastSent = &limits.Undervolt{CoAll: iptr(-12)}
		s.Undervolt.LastSentAt = &at
		s.Undervolt.Boot = &store.UndervoltBoot{Undervolt: limits.Undervolt{CoAll: iptr(-12)}, At: at}
		return nil
	})
	b := newBoard()
	svc := core.New(b, st, slog.New(slog.NewTextHandler(io.Discard, nil)))
	runFor(svc, 30*time.Millisecond)

	u := svc.Undervolt()
	if u.SavedCrash == nil || u.LastSent == nil || u.SentSinceStart {
		t.Fatalf("after start with suspended saved: savedCrash %+v lastSent %+v sentSinceStart %v", u.SavedCrash, u.LastSent, u.SentSinceStart)
	}
	if _, err := svc.UndervoltReapply(ctx); err != nil {
		t.Fatal(err)
	}
	if !svc.Undervolt().SentSinceStart {
		t.Fatal("after reapply sentSinceStart must be true")
	}
}

func TestUndervoltSaveAfterGraceWritesBootMarker(t *testing.T) {
	dir := t.TempDir()
	b := newBoard()
	w := &diskWatch{board: b, dir: dir}
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	_ = st.Update(func(s *store.State) error {
		s.Undervolt.Saved = &limits.Undervolt{CoAll: iptr(-12)}
		return nil
	})
	opts := bench.Options{Fake: true, StressNgPath: filepath.Join(t.TempDir(), "none"), Second: 2 * time.Millisecond}
	svc := core.New(w, st, slog.New(slog.NewTextHandler(io.Discard, nil)), core.WithBench(opts), core.WithBootGrace(time.Second))

	svc.Reconcile(ctx)
	deadline := time.Now().Add(15 * time.Second)
	for st.Get().Undervolt.Boot != nil {
		if time.Now().After(deadline) {
			t.Fatal("boot marker not cleared after grace")
		}
		time.Sleep(2 * time.Millisecond)
	}

	if _, err := svc.UndervoltTest(ctx, testReq(iptr(-20), nil)); err != nil {
		t.Fatal(err)
	}
	waitUndervolt(t, svc, "verified")
	w.mu.Lock()
	n := len(w.bootOnDisk)
	w.mu.Unlock()

	if _, err := svc.UndervoltSave(ctx); err != nil {
		t.Fatal(err)
	}
	if bt := st.Get().Undervolt.Boot; bt == nil || bt.CoAll == nil || *bt.CoAll != -20 {
		t.Fatalf("boot marker right after save = %+v, want coAll -20", bt)
	}
	svc.Reconcile(ctx)
	sent := b.appliedOffsets()
	w.mu.Lock()
	onDisk := append([]bool(nil), w.bootOnDisk[n:]...)
	w.mu.Unlock()
	if len(onDisk) == 0 || sent[len(sent)-1].Values["set-coall"] != -20 {
		t.Fatalf("new saved not sent after save: %v", sent)
	}
	for i, ok := range onDisk {
		if !ok {
			t.Fatalf("send #%d of the new saved went without the boot marker on disk: %v", i, onDisk)
		}
	}
	deadline = time.Now().Add(15 * time.Second)
	for st.Get().Undervolt.Boot != nil {
		if time.Now().After(deadline) {
			t.Fatal("boot marker after save not cleared after grace")
		}
		time.Sleep(2 * time.Millisecond)
	}
}

// After a failed preset Apply the boot marker must hold what actually goes out.
func TestUndervoltPresetFailureRestoresBootMarker(t *testing.T) {
	at := time.Date(2026, 12, 1, 3, 0, 0, 0, time.UTC)
	preset := store.UndervoltPreset{ID: "deep", Name: "глубокий", Undervolt: limits.Undervolt{CoAll: iptr(-25)}, VerifiedAt: &at}
	cases := []struct {
		name    string
		saved   *limits.Undervolt
		refuse  bool
		wantErr bool
	}{
		{"refused with saved", &limits.Undervolt{CoAll: iptr(-12)}, true, false},
		{"adjuster error with saved", &limits.Undervolt{CoAll: iptr(-12)}, false, true},
		{"refused without saved", nil, true, false},
		{"adjuster error without saved", nil, false, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			b := newBoard()
			svc, st := uvService(t, b, t.TempDir())
			_ = st.Update(func(s *store.State) error {
				s.Undervolt.Saved = tc.saved
				s.UndervoltPresets = []store.UndervoltPreset{preset}
				return nil
			})
			b.mu.Lock()
			if tc.refuse {
				b.refuse = map[string]string{"set-coall": "set_coall is not supported on this family"}
			} else {
				b.applyErr = errors.New("ryzenadj: timeout")
			}
			b.mu.Unlock()

			out, err := svc.ApplyUndervoltPreset(ctx, preset.ID, false)
			if tc.wantErr != (err != nil) {
				t.Fatalf("err = %v, wantErr %v", err, tc.wantErr)
			}
			if !tc.wantErr && len(out.Failed) == 0 {
				t.Fatal("refusal not reported")
			}
			// Refusal: the offset did not go out, the marker is about the saved offset (cleared if
			// none). ryzenadj did not respond: the preset offset may have gone out, the marker holds it.
			want := -12
			if tc.wantErr {
				want = -25
			}
			bt := st.Get().Undervolt.Boot
			if tc.saved == nil && !tc.wantErr {
				if bt != nil {
					t.Fatalf("no saved to send, boot marker must be cleared: %+v", bt)
				}
				return
			}
			if bt == nil || bt.CoAll == nil || *bt.CoAll != want {
				t.Fatalf("boot marker after failed preset = %+v, want coAll %d", bt, want)
			}
			if tc.saved == nil {
				return
			}
			// Reconcile sends the saved offset: the marker is unchanged.
			b.mu.Lock()
			b.refuse, b.applyErr = nil, nil
			b.mu.Unlock()
			svc.Reconcile(ctx)
			sent := b.appliedOffsets()
			if len(sent) == 0 || sent[len(sent)-1].Values["set-coall"] != -12 {
				t.Fatalf("reconcile must send saved: %v", sent)
			}
			if bt := st.Get().Undervolt.Boot; bt == nil || *bt.CoAll != want {
				t.Fatalf("boot marker after reconcile = %+v, want coAll %d", bt, want)
			}
		})
	}
}

func TestUndervoltTestDurationBounds(t *testing.T) {
	for _, sec := range []int{7201, 86400} {
		svc, _ := uvService(t, newBoard(), t.TempDir())
		req := testReq(iptr(-5), nil)
		req.DurationSec = sec
		if _, err := svc.UndervoltTest(ctx, req); err != nil {
			t.Fatalf("%d s: %v", sec, err)
		}
		svc.BenchStop()
	}
	svc, _ := uvService(t, newBoard(), t.TempDir())
	for _, sec := range []int{59, 365*86400 + 1} {
		req := testReq(iptr(-5), nil)
		req.DurationSec = sec
		if _, err := svc.UndervoltTest(ctx, req); err == nil {
			t.Errorf("%d s accepted", sec)
		}
	}
}
