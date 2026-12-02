package core_test

import (
	"context"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"sync"
	"testing"

	"ryzen-admin/internal/core"
	"ryzen-admin/internal/limits"
	"ryzen-admin/internal/store"
)

type logRecorder struct {
	mu   sync.Mutex
	recs []slog.Record
}

func (l *logRecorder) Enabled(context.Context, slog.Level) bool { return true }
func (l *logRecorder) Handle(_ context.Context, r slog.Record) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.recs = append(l.recs, r)
	return nil
}
func (l *logRecorder) WithAttrs([]slog.Attr) slog.Handler { return l }
func (l *logRecorder) WithGroup(string) slog.Handler      { return l }

func (l *logRecorder) loud(from int) []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	var out []string
	for _, r := range l.recs[from:] {
		if r.Level >= slog.LevelInfo {
			out = append(out, r.Message)
		}
	}
	return out
}

func (l *logRecorder) len() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.recs)
}

func (l *logRecorder) count(substr string) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	n := 0
	for _, r := range l.recs {
		if strings.Contains(r.Message, substr) {
			n++
		}
	}
	return n
}

// socBoard: the firmware refuses SoC TDC: 18 A is set, 20 A will be requested.
func socBoard() *board {
	b := newBoard()
	b.limits["vrmsoc-current"] = 18
	b.refuse = map[string]string{"vrmsoc-current": "set_vrmsoc_current is rejected by SMU"}
	return b
}

func socManual() limits.Set {
	return limits.Set{Values: map[string]float64{"stapm-limit": 25, "vrmsoc-current": 20}}
}

func TestReconcileNeverPausesAndKeepsSendingEverything(t *testing.T) {
	b := newBoard()
	svc, _ := newService(t, b)
	if _, err := svc.ApplyPreset(ctx, "eco"); err != nil {
		t.Fatal(err)
	}
	b.set("fast-limit", 30)
	b.frozen["fast-limit"] = true
	n := b.applyCount()

	for range 10 {
		svc.Reconcile(ctx)
	}

	if got := b.applyCount() - n; got != 10 {
		t.Fatalf("sends in 10 passes = %d, want 10", got)
	}
	desired, _ := svc.Desired()
	b.mu.Lock()
	last := b.applies[len(b.applies)-1]
	b.mu.Unlock()
	if !maps.Equal(last.Values, desired.Values) {
		t.Fatalf("last send = %v, want the whole desired set %v", last.Values, desired.Values)
	}
}

func TestNotAcceptedAfterThreeFailuresAndClearedWhenAccepted(t *testing.T) {
	b := socBoard()
	svc, _ := newService(t, b)
	if _, err := svc.ApplyManual(ctx, socManual()); err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 2; i++ {
		svc.Reconcile(ctx)
		if s := svc.Status(ctx); len(s.NotAccepted) != 0 {
			t.Fatalf("pass %d: notAccepted = %+v, want empty before 3 failures", i, s.NotAccepted)
		}
	}
	svc.Reconcile(ctx)
	s := svc.Status(ctx)
	if len(s.NotAccepted) != 1 {
		t.Fatalf("after 3 failures notAccepted = %+v", s.NotAccepted)
	}
	na := s.NotAccepted[0]
	if na.Key != "vrmsoc-current" || na.Requested != 20 || na.Actual != 18 || na.Since.IsZero() {
		t.Fatalf("entry = %+v, want vrmsoc-current requested 20 actual 18 with since", na)
	}
	since := na.Since

	for range 4 {
		svc.Reconcile(ctx)
	}
	if s := svc.Status(ctx); len(s.NotAccepted) != 1 || !s.NotAccepted[0].Since.Equal(since) {
		t.Fatalf("later passes: notAccepted = %+v, want the same entry since %v", s.NotAccepted, since)
	}

	b.mu.Lock()
	b.refuse = nil
	b.mu.Unlock()
	svc.Reconcile(ctx)
	if s := svc.Status(ctx); len(s.NotAccepted) != 0 {
		t.Fatalf("accepted again: notAccepted = %+v, want empty", s.NotAccepted)
	}
	if b.limits["vrmsoc-current"] != 20 {
		t.Fatalf("board = %v", b.limits)
	}
}

func TestNotAcceptedIgnoresFirmwareCap(t *testing.T) {
	b := cappedBoard()
	svc, _ := newService(t, b)
	if _, err := svc.ApplyManual(ctx, manualSet("tctl-temp", 95)); err != nil {
		t.Fatal(err)
	}
	for range 5 {
		b.set("tctl-temp", 70) // the firmware rolls it back
		svc.Reconcile(ctx)
	}
	if s := svc.Status(ctx); len(s.NotAccepted) != 0 {
		t.Fatalf("capped value counted as not accepted: %+v", s.NotAccepted)
	}
}

func TestReleaseClearsNotAccepted(t *testing.T) {
	b := socBoard()
	svc, _ := newService(t, b)
	if _, err := svc.ApplyManual(ctx, socManual()); err != nil {
		t.Fatal(err)
	}
	for range 3 {
		svc.Reconcile(ctx)
	}
	if len(svc.Status(ctx).NotAccepted) != 1 {
		t.Fatal("precondition: vrmsoc-current must be not accepted")
	}
	if err := svc.Release(); err != nil {
		t.Fatal(err)
	}
	if s := svc.Status(ctx); len(s.NotAccepted) != 0 {
		t.Fatalf("after release notAccepted = %+v", s.NotAccepted)
	}
}

func TestNotAcceptedLogsOnlyStateChanges(t *testing.T) {
	b := socBoard()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	rec := &logRecorder{}
	svc := core.New(b, st, slog.New(rec))
	if _, err := svc.ApplyManual(ctx, socManual()); err != nil {
		t.Fatal(err)
	}
	for range 3 {
		svc.Reconcile(ctx)
	}
	if got := rec.count("firmware does not accept"); got != 1 {
		t.Fatalf("'firmware does not accept' lines = %d, want 1", got)
	}
	from := rec.len()
	for range 7 {
		svc.Reconcile(ctx)
	}
	if loud := rec.loud(from); len(loud) != 0 {
		t.Fatalf("intermediate passes logged %v, want nothing at Info+", loud)
	}
	if got := rec.count("firmware does not accept"); got != 1 {
		t.Fatalf("'firmware does not accept' lines = %d after 10 passes, want 1", got)
	}

	b.mu.Lock()
	b.refuse = nil
	b.mu.Unlock()
	from = rec.len()
	svc.Reconcile(ctx)
	svc.Reconcile(ctx)
	if loud := rec.loud(from); !slices.Equal(loud, []string{"reconcile: accepted again"}) {
		t.Fatalf("accepted pass logged %v, want one 'accepted again'", loud)
	}
}

func TestRestoredAtOnlyWhenSomethingStood(t *testing.T) {
	b := socBoard()
	svc, st := newService(t, b)
	if _, err := svc.ApplyManual(ctx, socManual()); err != nil {
		t.Fatal(err)
	}
	for range 4 {
		svc.Reconcile(ctx)
	}
	if at := st.Get().RestoredAt; at != nil {
		t.Fatalf("restoredAt = %v, want nil: nothing came back", at)
	}

	b.set("stapm-limit", 35) // a rollback that will be restored
	svc.Reconcile(ctx)
	at := st.Get().RestoredAt
	if at == nil {
		t.Fatal("stapm-limit came back — restoredAt must be set")
	}
	for range 3 {
		svc.Reconcile(ctx)
	}
	if now := st.Get().RestoredAt; now == nil || !now.Equal(*at) {
		t.Fatalf("restoredAt changed to %v by passes where nothing stood (was %v)", now, at)
	}
}

func TestReconcileIntervalBounds(t *testing.T) {
	svc, st := newService(t, newBoard())
	for _, sec := range []int{1, 86400, 365 * 86400} {
		set := svc.Settings()
		set.ReconcileSec = sec
		if _, err := svc.UpdateSettings(set); err != nil {
			t.Fatalf("reconcileSec=%d: %v", sec, err)
		}
		if got := st.Get().Settings.ReconcileSec; got != sec {
			t.Fatalf("saved reconcileSec = %d, want %d", got, sec)
		}
	}
	for _, sec := range []int{0, -5} {
		set := svc.Settings()
		set.ReconcileSec = sec
		_, err := svc.UpdateSettings(set)
		if fe := fieldErrs(t, err); len(fe) != 1 || fe[0].Field != "reconcileSec" || fe[0].Code != limits.CodeOutOfRange || fe[0].Min != 1 {
			t.Fatalf("reconcileSec=%d: fields = %+v", sec, fe)
		}
	}
}
