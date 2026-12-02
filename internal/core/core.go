// Package core holds the application rules (apply, reconcile, firmware rollbacks and
// caps); it knows nothing about HTTP.
package core

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"math"
	"os"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"ryzen-admin/internal/bench"
	"ryzen-admin/internal/cpufreq"
	"ryzen-admin/internal/fan"
	"ryzen-admin/internal/limits"
	"ryzen-admin/internal/ryzenadj"
	"ryzen-admin/internal/store"
)

const tolerance = 0.5

const notAcceptedAfter = 3

const (
	nameMin = 1
	NameMax = 40
)

var (
	ErrNotFound       = errors.New("not found")
	ErrBuiltin        = errors.New("builtin preset")
	ErrNameTaken      = errors.New("preset name taken")
	ErrFactoryUnknown = errors.New("factory limits unknown")
)

type ValidationError struct{ Fields []limits.FieldError }

func (e *ValidationError) Error() string {
	parts := make([]string, len(e.Fields))
	for i, f := range e.Fields {
		parts[i] = f.Field + ":" + f.Code
	}
	return "validation: " + strings.Join(parts, ", ")
}

type AdjusterError struct{ Err error }

func (e *AdjusterError) Error() string { return e.Err.Error() }
func (e *AdjusterError) Unwrap() error { return e.Err }

type Status struct {
	Available    bool                         `json:"available"`
	Error        string                       `json:"error,omitempty"`
	Fake         bool                         `json:"fake"`
	Family       string                       `json:"family"`
	Actual       map[string]float64           `json:"actual"`
	Live         ryzenadj.Live                `json:"live"`
	Desired      *limits.Set                  `json:"desired"`
	Manual       limits.Set                   `json:"manual"`   // kept in any mode; {"values":{}} if none
	Mismatch     []string                     `json:"mismatch"` // excludes keys at a firmware cap
	Capped       map[string]float64           `json:"capped"`
	FirmwareCaps map[string]store.FirmwareCap `json:"firmwareCaps"`
	Active       store.Active                 `json:"active"`
	AppliedAt    *time.Time                   `json:"appliedAt"`
	RestoredAt   *time.Time                   `json:"restoredAt"`
	NotAccepted  []NotAccepted                `json:"notAccepted"`
	Fans         []fan.Status                 `json:"fans"`
	Fan          fan.Status                   `json:"fan"` // compatibility: first connected fan
	// hwmon shows none of the fans state knows about: the it87 driver is not loaded.
	FanDriverMissing bool           `json:"fanDriverMissing"`
	Factory          *store.Factory `json:"factory"`
	FactorySet       *limits.Set    `json:"factorySet"`
}

type NotAccepted struct {
	Key           string    `json:"key"`
	Requested     float64   `json:"requested"`
	Actual        float64   `json:"actual"`
	Since         time.Time `json:"since"`
	RequestedText string    `json:"requestedText,omitempty"`
	ActualText    string    `json:"actualText,omitempty"`
}

type ApplyOutcome struct {
	Failed   map[string]string  `json:"failed"`
	Mismatch []string           `json:"mismatch"`
	Capped   map[string]float64 `json:"capped"` // accepted by ryzenadj, then cut by the firmware
}

type Service struct {
	adj  ryzenadj.Adjuster
	st   *store.Store
	log  *slog.Logger
	fake bool

	opMu sync.Mutex // apply and reconcile never interleave

	mu      sync.Mutex // guards reconcile state
	failing map[string]*keyFailure

	wake chan struct{} // settings changed: recompute the reconcile timer

	bench *bench.Runner

	uvOp       sync.Mutex // serializes undervolt Test, Save, Reset and preset Apply
	uvMu       sync.Mutex // guards the fields below; not held across ryzenadj or benchmark calls (except when starting a test run)
	uvRunID    string
	uvResult   string
	uvReason   string
	uvInEffect *limits.Undervolt
	uvSent     bool
	bootGrace  time.Duration

	// guarded by opMu (see undervolt.go)
	bootPhase bootPhase
	bootGen   int
	bootTimer *time.Timer

	// Written to lastApplyBootId before every ryzenadj call; decides whether factory values
	// are read at start.
	bootID  string
	bootErr error

	fans  []*fanUnit
	fanMu sync.Mutex // serializes mode selection and its writes

	// nil if cpufreq is unavailable; freqFailing is guarded by mu.
	freq        *cpufreq.Controller
	freqMu      sync.Mutex // serializes cpufreq writes and snapshots
	freqFailing map[string]*freqFailure
}

type keyFailure struct {
	count     int
	since     time.Time
	requested float64
	actual    float64
}

const DefaultBootIDPath = "/proc/sys/kernel/random/boot_id"

// Uptime after sending the saved offset at start before its boot marker is cleared.
const defaultBootGrace = 10 * time.Minute

func New(a ryzenadj.Adjuster, st *store.Store, log *slog.Logger, opts ...Option) *Service {
	if log == nil {
		log = slog.Default()
	}
	s := &Service{adj: a, st: st, log: log, fake: ryzenadj.IsFake(a), wake: make(chan struct{}, 1), failing: map[string]*keyFailure{}, freqFailing: map[string]*freqFailure{}}
	o := options{bootGrace: defaultBootGrace}
	for _, fn := range opts {
		fn(&o)
	}
	s.bootGrace = o.bootGrace
	s.freq = o.freq
	switch {
	case o.bootIDPath != "":
		s.bootID, s.bootErr = readBootID(o.bootIDPath)
	case s.fake:
		// Demo: each process start counts as a new host boot.
		s.bootID, s.bootErr = newID()
		s.bootID = "demo-" + s.bootID
	default:
		s.bootID, s.bootErr = readBootID(DefaultBootIDPath)
	}
	s.initFans(o.fanDevs, o.fan)
	bo := o.bench
	bo.Fake = bo.Fake || s.fake
	if len(s.fans) > 0 {
		bo.Fans = s.benchFans
	}
	bo.Log = log
	if s.fake && s.freq != nil && bo.FreqMHz == nil {
		bo.FreqMHz = func() *float64 { return s.freqRead().CurMHz }
	}
	bo.OnFinish = s.recordBench
	bo.Current = s.benchCurrent
	s.bench = bench.NewRunner(a, bo)
	return s
}

func (s *Service) Run(ctx context.Context) {
	// the fan loops restore BIOS mode on exit
	defer s.waitFan()
	defer func() { _ = s.bench.Close() }()
	defer s.stopBootGuard()
	s.startFan(ctx)
	s.startFreq()
	s.applyOnStart(ctx)
	for {
		sec := s.st.Get().Settings.ReconcileSec
		timer := time.NewTimer(time.Duration(sec) * time.Second)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-s.wake:
			timer.Stop()
		case <-timer.C:
			s.Reconcile(ctx)
		}
	}
}

// applyOnStart never sends an offset whose trial or boot marker is still on disk: the host
// crashed with it (crash-loop guard). The saved offset goes out only after its boot marker
// is fsynced; a ryzenadj error keeps the marker, since the offset may have been sent.
func (s *Service) applyOnStart(ctx context.Context) {
	s.recoverCrashedTrial()
	s.recoverBootCrash()
	s.opMu.Lock()
	defer s.opMu.Unlock()
	s.captureFactoryLocked(ctx)
	uv := s.undervoltToSend()
	if uv != nil && !s.guardSavedLocked(*uv) {
		uv = nil // marker not written: never send the saved offset unguarded
	}
	desired, ok := s.Desired()
	if !ok && uv == nil {
		s.log.Info("startup: nothing selected, nothing applied")
		return
	}
	active := s.st.Get().Active
	set := withUndervolt(desired, uv)
	s.markBootLocked()
	res, err := s.adj.Apply(ctx, set)
	if uv != nil {
		s.savedSentLocked(err == nil)
	}
	if err != nil {
		s.log.Error("startup apply failed", "active", active.Kind, "preset", active.PresetID, "err", err)
		return
	}
	if ok {
		now := time.Now().UTC()
		if err := s.st.Update(func(st *store.State) error { st.AppliedAt = &now; return nil }); err != nil {
			s.log.Error("startup: save state", "err", err)
		}
		if info, err := s.adj.Info(ctx); err == nil {
			if capped := s.noteCaps(desired, res.Failed, info.Limits); len(capped) > 0 {
				s.log.Info("startup: firmware holds less than requested", "capped", capped)
			}
		}
	}
	if uv != nil {
		s.noteSent(*uv, true)
	}
	s.log.Info("startup apply", "active", active.Kind, "preset", active.PresetID, "args", ryzenadj.Args(set), "failed", res.Failed)
}

func withUndervolt(set limits.Set, uv *limits.Undervolt) limits.Set {
	out := set.Clone()
	if uv != nil {
		for k, v := range uv.Values() {
			out.Values[k] = v
		}
	}
	return out
}

// Reconcile has no back-off: a key that does not stick is retried every pass and only
// reported via Status.NotAccepted. The saved offset cannot be read back, so it is resent
// blindly every pass, even in "Do not manage" mode. The pass holds opMu and re-reads the
// saved offset right before each call, so it cannot overwrite a Test/Reset offset.
func (s *Service) Reconcile(ctx context.Context) {
	if !s.st.Get().Settings.ReconcileEnabled {
		return
	}
	s.reconcileFreq()
	s.opMu.Lock()
	defer s.opMu.Unlock()
	sendOnly := func() {
		uv := s.undervoltToSend()
		if uv == nil || !s.guardSavedLocked(*uv) {
			return
		}
		failed, err := s.sendUndervoltLocked(ctx, *uv, false)
		s.savedSentLocked(err == nil)
		if err == nil && len(failed) > 0 {
			s.log.Warn("reconcile: ryzenadj refused undervolt", "failed", failed)
		}
	}
	desired, ok := s.Desired()
	if !ok {
		s.forgetFailures()
		sendOnly()
		return
	}
	info, err := s.adj.Info(ctx)
	if err != nil {
		s.log.Warn("reconcile: read failed", "err", err)
		sendOnly()
		return
	}
	drift := mismatchBeyondCaps(desired, info.Limits, capValues(s.st.Get().FirmwareCaps))
	if len(drift) == 0 {
		s.trackFailures(desired, nil, info.Limits, true)
		sendOnly()
		return
	}
	// A known rollback (failing since earlier passes) is not news.
	fresh := s.freshKeys(drift)
	s.logNews(len(fresh) > 0, "reconcile: values rolled back, restoring", "keys", drift, "actual", pick(info.Limits, drift))

	uv := s.undervoltToSend()
	if uv != nil && !s.guardSavedLocked(*uv) {
		uv = nil
	}
	s.markBootLocked()
	res, applyErr := s.adj.Apply(ctx, withUndervolt(desired, uv))
	if uv != nil {
		s.savedSentLocked(applyErr == nil)
		if applyErr == nil {
			s.noteSent(*uv, false)
		}
	}
	if applyErr != nil {
		s.log.Error("reconcile: apply failed", "err", applyErr)
		return
	}
	if len(res.Failed) > 0 {
		s.logNews(anyKey(res.Failed, fresh), "reconcile: ryzenadj refused", "failed", res.Failed)
	}
	after, err := s.adj.Info(ctx)
	if err != nil {
		s.log.Warn("reconcile: re-read failed", "err", err)
		return
	}
	// Restore hit a firmware cap: a new cap, not a failure.
	if capped := s.noteCaps(desired, res.Failed, after.Limits); len(capped) > 0 {
		s.log.Info("reconcile: firmware holds less than requested", "capped", capped)
	}
	still := mismatchBeyondCaps(desired, after.Limits, capValues(s.st.Get().FirmwareCaps))
	restored := []string{}
	for _, k := range drift {
		if !slices.Contains(still, k) {
			restored = append(restored, k)
		}
	}
	if len(restored) > 0 {
		now := time.Now().UTC()
		if err := s.st.Update(func(st *store.State) error { st.RestoredAt = &now; return nil }); err != nil {
			s.log.Error("reconcile: save state", "err", err)
		}
		if quiet := s.listedKeys(restored); len(quiet) < len(restored) {
			s.log.Info("reconcile: restored", "keys", withoutKeys(restored, quiet))
		}
	}
	s.trackFailures(desired, still, after.Limits, true)
}

// trackFailures: only reconcile passes (count) accumulate failures; a user apply just
// clears keys that stuck.
func (s *Service) trackFailures(desired limits.Set, still []string, actual map[string]float64, count bool) {
	now := time.Now().UTC()
	s.mu.Lock()
	defer s.mu.Unlock()
	for k, f := range s.failing {
		want, ok := desired.Values[k]
		switch {
		case !ok:
			delete(s.failing, k)
		case !slices.Contains(still, k):
			if f.count >= notAcceptedAfter {
				s.log.Info("reconcile: accepted again", "key", k, "value", want, "attempts", f.count)
			}
			delete(s.failing, k)
		}
	}
	for _, k := range still {
		f := s.failing[k]
		if f == nil && !count {
			continue
		}
		if f == nil {
			f = &keyFailure{since: now}
			s.failing[k] = f
		}
		f.requested, f.actual = desired.Values[k], actual[k]
		if !count {
			continue
		}
		f.count++
		if f.count == notAcceptedAfter {
			s.log.Warn("reconcile: firmware does not accept", "key", k, "requested", f.requested, "actual", f.actual, "attempts", f.count)
		}
	}
}

func (s *Service) forgetFailures() {
	s.mu.Lock()
	defer s.mu.Unlock()
	clear(s.failing)
}

func (s *Service) freshKeys(keys []string) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []string{}
	for _, k := range keys {
		if s.failing[k] == nil {
			out = append(out, k)
		}
	}
	return out
}

func (s *Service) listedKeys(keys []string) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []string{}
	for _, k := range keys {
		if f := s.failing[k]; f != nil && f.count >= notAcceptedAfter {
			out = append(out, k)
		}
	}
	return out
}

// Repeats go to Debug so a not-accepted key does not log a line every pass.
func (s *Service) logNews(news bool, msg string, args ...any) {
	level := slog.LevelDebug
	if news {
		level = slog.LevelWarn
	}
	s.log.Log(context.Background(), level, msg, args...)
}

func anyKey(m map[string]string, keys []string) bool {
	for _, k := range keys {
		if _, ok := m[k]; ok {
			return true
		}
	}
	return false
}

func withoutKeys(keys, drop []string) []string {
	out := []string{}
	for _, k := range keys {
		if !slices.Contains(drop, k) {
			out = append(out, k)
		}
	}
	return out
}

func (s *Service) notAccepted(actual map[string]float64) []NotAccepted {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []NotAccepted{}
	for _, d := range limits.Defs {
		f := s.failing[d.Key]
		if f == nil || f.count < notAcceptedAfter {
			continue
		}
		na := NotAccepted{Key: d.Key, Requested: f.requested, Actual: f.actual, Since: f.since}
		if v, ok := actual[d.Key]; ok {
			na.Actual = v
		}
		out = append(out, na)
	}
	return append(out, s.freqNotAcceptedLocked()...)
}

func (s *Service) Status(ctx context.Context) Status {
	st := s.st.Get()
	out := Status{
		Fake:         s.fake,
		Actual:       map[string]float64{},
		Manual:       st.Manual.Clone(),
		Mismatch:     []string{},
		Capped:       capValues(st.FirmwareCaps),
		FirmwareCaps: st.FirmwareCaps,
		Active:       st.Active,
		AppliedAt:    st.AppliedAt,
		RestoredAt:   st.RestoredAt,
		Factory:      st.Factory,
	}
	if fs, ok := FactorySet(st.Factory); ok {
		out.FactorySet = &fs
	}
	info, err := s.adj.Info(ctx)
	if err != nil {
		out.Error = err.Error()
	} else {
		out.Available = true
		out.Family = info.Family
		out.Live = info.Live
		if info.Limits != nil {
			out.Actual = info.Limits
		}
	}
	if d, ok := desiredOf(st); ok {
		out.Desired = &d
		if out.Available {
			out.Mismatch = mismatchBeyondCaps(d, out.Actual, capValues(st.FirmwareCaps))
		}
	}
	out.NotAccepted = s.notAccepted(out.Actual)
	out.Fans, out.Fan = s.fansStatus(st)
	out.FanDriverMissing = len(s.fans) == 0 && knowsFans(st)
	return out
}

func knowsFans(st store.State) bool {
	if l := st.LegacyFan; l != nil && (l.Seen || l.Selected || l.WroteBootID != "") {
		return true
	}
	for _, ch := range st.Fans {
		if ch.Seen || ch.Selected || ch.WroteBootID != "" {
			return true
		}
	}
	return false
}

// No confirmation needed: preset values were validated when saved.
func (s *Service) ApplyPreset(ctx context.Context, id string) (ApplyOutcome, error) {
	if id == store.FactoryPresetID {
		set, ok := FactorySet(s.st.Get().Factory)
		if !ok {
			return ApplyOutcome{}, ErrFactoryUnknown
		}
		return s.apply(ctx, set, func(st *store.State) {
			st.Active = store.Active{Kind: store.KindPreset, PresetID: store.FactoryPresetID}
		})
	}
	p, ok := findPreset(s.st.Get().Presets, id)
	if !ok {
		return ApplyOutcome{}, ErrNotFound
	}
	if errs := limits.Validate(p.Set, s.st.Get().Settings.Bounds); len(errs) > 0 {
		return ApplyOutcome{}, &ValidationError{Fields: errs}
	}
	out, err := s.apply(ctx, p.Set, func(st *store.State) {
		st.Active = store.Active{Kind: store.KindPreset, PresetID: id}
	})
	if err == nil {
		s.applyLinkedFans(ctx, p)
		s.applyLinkedFreq(p)
	}
	return out, err
}

// Confirming power above the threshold is the caller's job (limits.NeedsWarning).
func (s *Service) ApplyManual(ctx context.Context, set limits.Set) (ApplyOutcome, error) {
	set = set.Clone()
	if set.Empty() {
		return ApplyOutcome{}, &ValidationError{Fields: []limits.FieldError{{Field: "manual", Code: limits.CodeEmpty}}}
	}
	st := s.st.Get()
	errs := limits.Validate(set, st.Settings.Bounds)
	errs = append(errs, limits.CheckCaps(set, manualCaps(st.FirmwareCaps))...)
	if len(errs) > 0 {
		return ApplyOutcome{}, &ValidationError{Fields: errs}
	}
	return s.apply(ctx, set, func(st *store.State) {
		st.Active = store.Active{Kind: store.KindManual}
		st.Manual = set.Clone()
	})
}

// Release stops managing; whatever is set stays until the host reboots.
func (s *Service) Release() error {
	s.opMu.Lock()
	defer s.opMu.Unlock()
	if err := s.st.Update(func(st *store.State) error {
		st.Active = store.Active{Kind: store.KindNone}
		return nil
	}); err != nil {
		return fmt.Errorf("save state: %w", err)
	}
	s.forgetFailures()
	s.log.Info("released: limits are no longer managed")
	return nil
}

func (s *Service) apply(ctx context.Context, set limits.Set, remember func(*store.State)) (ApplyOutcome, error) {
	s.opMu.Lock()
	defer s.opMu.Unlock()
	s.markBootLocked()
	res, err := s.adj.Apply(ctx, set)
	if err != nil {
		s.log.Error("apply failed", "args", ryzenadj.Args(set), "err", err)
		return ApplyOutcome{}, &AdjusterError{Err: err}
	}
	now := time.Now().UTC()
	if err := s.st.Update(func(st *store.State) error {
		remember(st)
		st.AppliedAt = &now
		return nil
	}); err != nil {
		return ApplyOutcome{}, fmt.Errorf("save state: %w", err)
	}

	out := ApplyOutcome{Failed: res.Failed, Mismatch: []string{}, Capped: map[string]float64{}}
	if out.Failed == nil {
		out.Failed = map[string]string{}
	}
	if info, err := s.adj.Info(ctx); err == nil {
		out.Capped = s.noteCaps(set, out.Failed, info.Limits)
		out.Mismatch = mismatchBeyondCaps(set, info.Limits, capValues(s.st.Get().FirmwareCaps))
		s.trackFailures(set, out.Mismatch, info.Limits, false)
	} else {
		s.log.Warn("apply: re-read failed", "err", err)
	}
	s.log.Info("applied", "active", s.st.Get().Active.Kind, "args", ryzenadj.Args(set), "failed", out.Failed, "mismatch", out.Mismatch, "capped", out.Capped)
	return out, nil
}

func (s *Service) Desired() (limits.Set, bool) { return desiredOf(s.st.Get()) }

func desiredOf(st store.State) (limits.Set, bool) {
	switch st.Active.Kind {
	case store.KindManual:
		return st.Manual.Clone(), true
	case store.KindPreset:
		if st.Active.PresetID == store.FactoryPresetID {
			return FactorySet(st.Factory)
		}
		if p, ok := findPreset(st.Presets, st.Active.PresetID); ok {
			return p.Set.Clone(), true
		}
	}
	return limits.Set{}, false
}

func (s *Service) Presets() []store.Preset { return s.st.Get().Presets }

func (s *Service) CreatePreset(name string, set limits.Set) (store.Preset, error) {
	return s.CreatePresetWithFans(name, set, nil)
}

func (s *Service) CreatePresetWithFans(name string, set limits.Set, fans map[string]store.FanChoice) (store.Preset, error) {
	return s.CreatePresetWith(name, set, fans, nil)
}

func (s *Service) UpdatePreset(id string, name *string, set *limits.Set) (store.Preset, error) {
	return s.UpdatePresetWithFans(id, name, set, nil)
}

func (s *Service) UpdatePresetWithFans(id string, name *string, set *limits.Set, fans *map[string]store.FanChoice) (store.Preset, error) {
	return s.UpdatePresetWith(id, name, set, fans, nil)
}

// If the deleted preset was active, the mode becomes manual with the same values.
func (s *Service) DeletePreset(id string) error {
	return s.st.Update(func(st *store.State) error {
		i := indexOf(st.Presets, id)
		if i < 0 {
			return ErrNotFound
		}
		p := st.Presets[i]
		if p.Builtin {
			return ErrBuiltin
		}
		if st.Active.Kind == store.KindPreset && st.Active.PresetID == id {
			st.Active = store.Active{Kind: store.KindManual}
			st.Manual = p.Set.Clone()
		}
		st.Presets = append(st.Presets[:i], st.Presets[i+1:]...)
		return nil
	})
}

// ResetPreset restores a built-in preset to its built-in defaults.
func (s *Service) ResetPreset(id string) (store.Preset, error) {
	def, ok := findPreset(store.BuiltinDefaults(), id)
	if !ok {
		return store.Preset{}, ErrNotFound
	}
	var reset store.Preset
	err := s.st.Update(func(st *store.State) error {
		i := indexOf(st.Presets, id)
		if i < 0 {
			return ErrNotFound
		}
		st.Presets[i].Set = def.Set.Clone()
		reset = st.Presets[i]
		return nil
	})
	return reset, err
}

func (s *Service) Settings() store.Settings { return s.st.Get().Settings }

func (s *Service) UpdateSettings(in store.Settings) (store.Settings, error) {
	var errs []limits.FieldError
	if in.Lang != "ru" && in.Lang != "en" {
		errs = append(errs, limits.FieldError{Field: "lang", Code: limits.CodeInvalid})
	}
	errs = append(errs, in.Bounds.Validate()...)
	if in.ReconcileSec < store.ReconcileSecMin || in.ReconcileSec > store.ReconcileSecMax {
		errs = append(errs, limits.FieldError{Field: "reconcileSec", Code: limits.CodeOutOfRange, Min: store.ReconcileSecMin, Max: store.ReconcileSecMax})
	}
	if in.BenchStopTempC < store.BenchStopTempMin || in.BenchStopTempC > store.BenchStopTempMax {
		errs = append(errs, limits.FieldError{Field: "benchStopTempC", Code: limits.CodeOutOfRange, Min: store.BenchStopTempMin, Max: store.BenchStopTempMax})
	}
	if len(errs) > 0 {
		return store.Settings{}, &ValidationError{Fields: errs}
	}
	if err := s.st.Update(func(st *store.State) error { st.Settings = in; return nil }); err != nil {
		return store.Settings{}, err
	}
	select {
	case s.wake <- struct{}{}:
	default:
	}
	s.log.Info("settings updated", "lang", in.Lang, "reconcile", in.ReconcileEnabled, "reconcileSec", in.ReconcileSec, "benchStopTempC", in.BenchStopTempC)
	return s.Settings(), nil
}

// Empty yields nil so the fans field is omitted.
func cloneLinks(m map[string]store.FanChoice) map[string]store.FanChoice {
	if len(m) == 0 {
		return nil
	}
	return maps.Clone(m)
}

func (s *Service) checkPreset(st *store.State, id string, name *string, set *limits.Set, fans *map[string]store.FanChoice, freq *cpufreq.Setting) error {
	var errs []limits.FieldError
	if fans != nil {
		errs = append(errs, s.checkFanLinks(st, *fans)...)
	}
	errs = append(errs, s.checkPresetFreq(freq)...)
	if name != nil {
		if n := utf8.RuneCountInString(*name); n < nameMin || n > NameMax {
			errs = append(errs, limits.FieldError{Field: "name", Code: limits.CodeInvalid, Min: nameMin, Max: NameMax})
		}
	}
	if set != nil {
		if set.Empty() {
			errs = append(errs, limits.FieldError{Field: "set", Code: limits.CodeEmpty})
		} else {
			errs = append(errs, limits.Validate(*set, st.Settings.Bounds)...)
			errs = append(errs, limits.CheckCaps(*set, manualCaps(st.FirmwareCaps))...)
		}
	}
	if len(errs) > 0 {
		return &ValidationError{Fields: errs}
	}
	if name != nil {
		for _, p := range st.Presets {
			if p.ID != id && !p.Builtin && strings.EqualFold(p.Name, *name) {
				return ErrNameTaken
			}
		}
	}
	return nil
}

// Keys --info does not show cannot be checked and do not count as a mismatch.
func mismatch(desired limits.Set, actual map[string]float64) []string {
	keys := []string{}
	for _, d := range limits.Defs {
		want, ok := desired.Values[d.Key]
		if !ok {
			continue
		}
		got, ok := actual[d.Key]
		if ok && math.Abs(got-want) > tolerance {
			keys = append(keys, d.Key)
		}
	}
	return keys
}

// Keys stuck at a known firmware cap are skipped: restoring them is pointless.
func mismatchBeyondCaps(desired limits.Set, actual, caps map[string]float64) []string {
	keys := []string{}
	for _, k := range mismatch(desired, actual) {
		c, known := caps[k]
		if known && desired.Values[k] > c && math.Abs(actual[k]-c) <= tolerance {
			continue
		}
		keys = append(keys, k)
	}
	return keys
}

// noteCaps learns firmware caps: keys ryzenadj accepted that are set more than 0.5 below
// the request. A cap is forgotten once the firmware accepts more; manual caps are removed
// only by ForgetFirmwareCap.
func (s *Service) noteCaps(sent limits.Set, failed map[string]string, actual map[string]float64) map[string]float64 {
	capped := map[string]float64{}
	var forget []string
	known := s.st.Get().FirmwareCaps
	for _, d := range limits.Defs {
		want, ok := sent.Values[d.Key]
		if !ok {
			continue
		}
		got, ok := actual[d.Key]
		if _, refused := failed[d.Key]; !ok || refused {
			continue
		}
		if got < want-tolerance {
			capped[d.Key] = got
		} else if c, ok := known[d.Key]; ok && c.Source != store.CapManual && want > c.Value+tolerance {
			forget = append(forget, d.Key)
		}
	}
	changed := len(forget) > 0
	for k, v := range capped {
		if c, ok := known[k]; !ok || (c.Source != store.CapManual && c.Value != v) {
			changed = true
		}
	}
	if changed {
		now := time.Now().UTC()
		// Re-check on fresh state: a manual cap may have been set while applying.
		if err := s.st.Update(func(st *store.State) error {
			for _, k := range forget {
				if st.FirmwareCaps[k].Source != store.CapManual {
					delete(st.FirmwareCaps, k)
				}
			}
			for k, v := range capped {
				c, ok := st.FirmwareCaps[k]
				if ok && (c.Source == store.CapManual || c.Value == v) {
					continue
				}
				st.FirmwareCaps[k] = store.FirmwareCap{Value: v, Source: store.CapLearned, At: &now}
			}
			return nil
		}); err != nil {
			s.log.Error("save firmware caps", "err", err)
		}
	}
	return capped
}

func capValues(caps map[string]store.FirmwareCap) map[string]float64 {
	out := make(map[string]float64, len(caps))
	for k, c := range caps {
		out[k] = c.Value
	}
	return out
}

func manualCaps(caps map[string]store.FirmwareCap) map[string]float64 {
	out := map[string]float64{}
	for k, c := range caps {
		if c.Source == store.CapManual {
			out[k] = c.Value
		}
	}
	return out
}

func (s *Service) FirmwareCaps() map[string]store.FirmwareCap { return s.st.Get().FirmwareCaps }

// A manual cap bounds manual input and the preset editor; reconcile treats it like a
// learned one.
func (s *Service) SetFirmwareCap(key string, value float64) (map[string]store.FirmwareCap, error) {
	def, ok := limits.Lookup(key)
	if !ok {
		return nil, &ValidationError{Fields: []limits.FieldError{{Field: "key", Code: limits.CodeUnknown}}}
	}
	ceil := limits.HardCeiling[def.Group]
	if math.IsNaN(value) || math.IsInf(value, 0) || value <= 0 || value > ceil {
		return nil, &ValidationError{Fields: []limits.FieldError{{Field: "value", Code: limits.CodeOutOfRange, Min: 0, Max: ceil}}}
	}
	now := time.Now().UTC()
	if err := s.st.Update(func(st *store.State) error {
		st.FirmwareCaps[key] = store.FirmwareCap{Value: value, Source: store.CapManual, At: &now}
		return nil
	}); err != nil {
		return nil, err
	}
	s.log.Info("firmware cap set manually", "key", key, "value", value)
	return s.FirmwareCaps(), nil
}

func (s *Service) ForgetFirmwareCap(key string) (map[string]store.FirmwareCap, error) {
	if err := s.st.Update(func(st *store.State) error {
		delete(st.FirmwareCaps, key)
		return nil
	}); err != nil {
		return nil, err
	}
	s.log.Info("firmware cap forgotten", "key", key)
	return s.FirmwareCaps(), nil
}

func readBootID(path string) (string, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	id := strings.TrimSpace(string(raw))
	if id == "" {
		return "", fmt.Errorf("%s is empty", path)
	}
	return id, nil
}

// captureFactoryLocked reads --info as factory values only if nothing was sent to ryzenadj
// in this host boot (boot_id ≠ lastApplyBootId). Call under opMu.
func (s *Service) captureFactoryLocked(ctx context.Context) {
	if s.bootErr != nil {
		s.log.Warn("factory limits: boot id unknown, not read", "err", s.bootErr)
		return
	}
	st := s.st.Get()
	if st.LastApplyBootID == s.bootID {
		s.log.Info("factory limits: already applied in this boot, kept", "boot", s.bootID)
		return
	}
	if st.Factory != nil && st.Factory.BootID == s.bootID {
		return // already read in this boot, nothing sent since
	}
	if st.LastApplyBootID == "" && (st.AppliedAt != nil || st.RestoredAt != nil || st.Undervolt.LastSentAt != nil) {
		// Older versions did not record the boot: assume this one, so factory values are re-read
		// after the next reboot.
		if err := s.st.Update(func(st *store.State) error { st.LastApplyBootID = s.bootID; return nil }); err != nil {
			s.log.Error("factory limits: save boot", "err", err)
		}
		s.log.Info("factory limits: unknown whether applied in this boot, will be read after the next host boot")
		return
	}
	info, err := s.adj.Info(ctx)
	if err != nil {
		s.log.Error("factory limits: read failed, previous kept", "err", err)
		return
	}
	if len(info.Limits) == 0 {
		s.log.Warn("factory limits: --info has no limits, previous kept")
		return
	}
	f := &store.Factory{Values: maps.Clone(info.Limits), BootID: s.bootID, At: time.Now().UTC()}
	if err := s.st.Update(func(st *store.State) error { st.Factory = f; return nil }); err != nil {
		s.log.Error("factory limits: save", "err", err)
		return
	}
	s.log.Info("factory limits read", "boot", s.bootID, "values", f.Values)
}

// markBootLocked records the boot before every ryzenadj call so a restart in the same boot
// does not take our values for factory ones. A failed write does not block the call:
// factory values are a hint, not a safeguard. Call under opMu.
func (s *Service) markBootLocked() {
	if s.bootErr != nil || s.st.Get().LastApplyBootID == s.bootID {
		return
	}
	if err := s.st.Update(func(st *store.State) error { st.LastApplyBootID = s.bootID; return nil }); err != nil {
		s.log.Error("save last apply boot", "err", err)
	}
}

func (s *Service) Factory() *store.Factory { return s.st.Get().Factory }

// Times (stapm-time, slow-time) float and skin-temp reads as zero, so they are not applied.
var factoryKeys = []string{
	"stapm-limit", "fast-limit", "slow-limit", "tctl-temp", "apu-slow-limit",
	"vrm-current", "vrmsoc-current", "vrmmax-current", "vrmsocmax-current",
}

// Temperature is rounded to whole degrees: --info prints 89.001, ryzenadj takes integers,
// and a sent 89 must not count as "did not stick". Settings bounds do not apply here.
func FactorySet(f *store.Factory) (limits.Set, bool) {
	if f == nil {
		return limits.Set{}, false
	}
	out := limits.Set{Values: map[string]float64{}}
	for _, k := range factoryKeys {
		v, ok := f.Values[k]
		def, known := limits.Lookup(k)
		if !ok || !known || math.IsNaN(v) || math.IsInf(v, 0) {
			continue
		}
		if def.Group == limits.GroupTemp {
			v = math.Round(v)
		} else {
			v = math.Round(v*1000) / 1000
		}
		if v <= 0 || v > limits.HardCeiling[def.Group] {
			continue
		}
		out.Values[k] = v
	}
	return out, !out.Empty()
}

// Above factory values, or power above WarnPowerW where factory values are unknown.
func (s *Service) Warnings(set limits.Set) []limits.Warning {
	st := s.st.Get()
	var factory map[string]float64
	if st.Factory != nil {
		factory = st.Factory.Values
	}
	return limits.Warnings(set, st.Settings.Bounds, factory)
}

func pick(m map[string]float64, keys []string) map[string]float64 {
	out := make(map[string]float64, len(keys))
	for _, k := range keys {
		out[k] = m[k]
	}
	return out
}

func findPreset(ps []store.Preset, id string) (store.Preset, bool) {
	if i := indexOf(ps, id); i >= 0 {
		return ps[i], true
	}
	return store.Preset{}, false
}

func indexOf(ps []store.Preset, id string) int {
	for i, p := range ps {
		if p.ID == id {
			return i
		}
	}
	return -1
}

func newID() (string, error) {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}
