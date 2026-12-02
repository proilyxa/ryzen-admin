package core

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"strings"
	"time"
	"unicode/utf8"

	"ryzen-admin/internal/bench"
	"ryzen-admin/internal/limits"
	"ryzen-admin/internal/store"
)

// Undervolt (Curve Optimizer). An unstable offset crashes the whole Proxmox host, and the
// offset cannot be read back, hence:
//   - every send of a new offset is preceded by a marker fsynced to disk (trial marker for
//     Test, boot marker for the saved offset); a marker found at start means the host
//     crashed with it, so that offset is not sent again (crash-loop guard), unless the
//     marker's boot_id is the current one (only the service restarted);
//   - the boot marker is cleared after the grace period or on a clean shutdown;
//   - only the saved offset is sent at start and on reconcile;
//   - state writes and sends happen under opMu, so reconcile cannot overwrite a trial or
//     reset offset with a stale saved one.

var (
	ErrNotVerified = errors.New("undervolt not verified")
	ErrBadFile     = errors.New("bad undervolt presets file")
	// ErrNeedsConfirm: these values already crashed the host (savedCrash).
	ErrNeedsConfirm = errors.New("undervolt needs confirmation")
)

const (
	UndervoltNone       = "none"
	UndervoltTesting    = "testing"
	UndervoltVerified   = "verified"
	UndervoltUnverified = "unverified"
)

const (
	ReasonRefused  = "refused"
	ReasonAdjuster = "adjuster"
	// ReasonRestarted: a service restart interrupted the test (the host did not reboot).
	ReasonRestarted = "restarted"
)

const undervoltMinDurationSec = 60

const (
	ExportFormat  = "ryzen-admin-undervolt"
	ExportVersion = 1
)

type UndervoltState struct {
	Saved      *SavedUndervolt       `json:"saved"`
	Trial      *store.UndervoltTrial `json:"trial"`
	Status     string                `json:"status"`
	Reason     string                `json:"reason,omitempty"`
	RunID      string                `json:"runId,omitempty"`
	LastCrash  *store.UndervoltCrash `json:"lastCrash"`
	SavedCrash *store.UndervoltCrash `json:"savedCrash"`
	LastSent   *limits.Undervolt     `json:"lastSent"`
	LastSentAt *time.Time            `json:"lastSentAt"`
	// false after start even if LastSent is set: that is from the previous boot.
	SentSinceStart bool                    `json:"sentSinceStart"`
	Presets        []store.UndervoltPreset `json:"presets"`
}

type SavedUndervolt struct {
	limits.Undervolt
	Verified   bool       `json:"verified"`
	VerifiedAt *time.Time `json:"verifiedAt"`
}

type UndervoltApplyRequest struct {
	CoAll     *int `json:"coAll"`
	CoGfx     *int `json:"coGfx"`
	Confirmed bool `json:"confirmed"`
}

// UndervoltApply saves without a test, but sends like Apply again: boot marker fsynced
// before ryzenadj, then the grace timer.
func (s *Service) UndervoltApply(ctx context.Context, req UndervoltApplyRequest) (UndervoltOutcome, error) {
	s.uvOp.Lock()
	defer s.uvOp.Unlock()
	st := s.st.Get()
	u := limits.Undervolt{CoAll: req.CoAll, CoGfx: req.CoGfx}.Clone()
	if errs := limits.ValidateUndervolt(u, st.Settings.Bounds); len(errs) > 0 {
		return UndervoltOutcome{}, &ValidationError{Fields: errs}
	}
	if s.checking() {
		return UndervoltOutcome{}, bench.ErrRunning // do not override the test offset
	}
	if !req.Confirmed {
		return UndervoltOutcome{}, ErrNeedsConfirm
	}
	failed, err := s.applyAndSave(ctx, u)
	if err != nil {
		return UndervoltOutcome{}, err
	}
	if len(failed) == 0 {
		s.log.Warn("undervolt: applied and saved without a check", "coAll", fmtOffset(u.CoAll), "coGfx", fmtOffset(u.CoGfx))
	} else {
		s.log.Warn("undervolt: ryzenadj refused the offset, saved one unchanged", "failed", failed)
	}
	return UndervoltOutcome{Failed: failed, Undervolt: s.Undervolt()}, nil
}

// applyAndSave: if ryzenadj did not accept u, the saved offset stays; the boot marker then
// holds whatever of u may have reached the CPU, or reverts to the saved offset.
func (s *Service) applyAndSave(ctx context.Context, u limits.Undervolt) (map[string]string, error) {
	s.opMu.Lock()
	defer s.opMu.Unlock()
	if err := s.st.Update(func(st *store.State) error {
		st.Undervolt.Boot = &store.UndervoltBoot{Undervolt: u.Clone(), At: time.Now().UTC()}
		return nil
	}); err != nil {
		return nil, fmt.Errorf("save state: %w", err)
	}
	s.resetBootGuardLocked()
	s.bootPhase = bootPending
	failed, err := s.sendUndervoltLocked(ctx, u, true)
	s.savedSentLocked(err == nil)
	switch {
	case err != nil:
		err = &AdjusterError{Err: err}
	case len(failed) == 0:
		err = s.st.Update(func(st *store.State) error {
			verified, at := knownVerification(st, u)
			saved := u.Clone()
			st.Undervolt.Saved = &saved
			st.Undervolt.SavedVerifiedAt = at
			st.Undervolt.SavedUnverified = !verified
			st.Undervolt.Trial = nil
			st.Undervolt.SavedCrash = nil
			return nil
		})
		if err != nil {
			err = fmt.Errorf("save state: %w", err)
		}
	}
	if err != nil || len(failed) > 0 {
		if sent := maybeSent(u, failed, err); sent != nil {
			s.keepSentBootMarkerLocked(u, *sent)
		} else {
			s.restoreSavedBootMarkerLocked()
		}
		return failed, err
	}
	s.setUndervoltResult("", "")
	return failed, nil
}

// Older files lack these fields: back then only verified values could be saved.
func savedVerification(st *store.State) (bool, *time.Time) {
	u := st.Undervolt
	switch {
	case u.Saved == nil || u.SavedUnverified:
		return false, nil
	case u.SavedVerifiedAt != nil:
		at := *u.SavedVerifiedAt
		return true, &at
	}
	_, at := presetVerification(st.UndervoltPresets, *u.Saved)
	return true, at
}

func knownVerification(st *store.State, u limits.Undervolt) (bool, *time.Time) {
	verified, at := presetVerification(st.UndervoltPresets, u)
	later := func(t *time.Time) {
		verified = true
		if t != nil && (at == nil || t.After(*at)) {
			v := *t
			at = &v
		}
	}
	if t := st.Undervolt.Trial; t != nil && t.VerifiedAt != nil && t.Undervolt.Equal(u) {
		later(t.VerifiedAt)
	}
	if st.Undervolt.Saved != nil && st.Undervolt.Saved.Equal(u) {
		if ok, t := savedVerification(st); ok {
			later(t)
		}
	}
	return verified, at
}

func presetVerification(ps []store.UndervoltPreset, u limits.Undervolt) (bool, *time.Time) {
	var at *time.Time
	for _, p := range ps {
		if p.VerifiedAt != nil && p.Undervolt.Equal(u) && (at == nil || p.VerifiedAt.After(*at)) {
			v := *p.VerifiedAt
			at = &v
		}
	}
	return at != nil, at
}

type UndervoltTestRequest struct {
	CoAll       *int       `json:"coAll"`
	CoGfx       *int       `json:"coGfx"`
	DurationSec int        `json:"durationSec"`
	Load        bench.Load `json:"load"`
}

type UndervoltOutcome struct {
	Failed    map[string]string `json:"failed"`
	Run       *bench.Run        `json:"run"`
	Undervolt UndervoltState    `json:"undervolt"`
}

type UndervoltExport struct {
	Format  string                `json:"format"`
	Version int                   `json:"version"`
	Presets []UndervoltExportItem `json:"presets"`
}

type UndervoltExportItem struct {
	Name  string `json:"name"`
	CoAll *int   `json:"coAll"`
	CoGfx *int   `json:"coGfx"`
}

func (s *Service) Undervolt() UndervoltState {
	st := s.st.Get()
	s.uvMu.Lock()
	runID, result, reason, sent := s.uvRunID, s.uvResult, s.uvReason, s.uvSent
	s.uvMu.Unlock()
	u := st.Undervolt
	out := UndervoltState{
		Trial: u.Trial, Status: UndervoltNone, LastCrash: u.LastCrash, SavedCrash: u.SavedCrash,
		LastSent: u.LastSent, LastSentAt: u.LastSentAt, SentSinceStart: sent, Presets: st.UndervoltPresets,
	}
	if u.Saved != nil {
		verified, at := savedVerification(&st)
		out.Saved = &SavedUndervolt{Undervolt: u.Saved.Clone(), Verified: verified, VerifiedAt: at}
	}
	switch {
	case u.Trial != nil && u.Trial.VerifiedAt != nil:
		out.Status = UndervoltVerified
	case u.Trial != nil:
		out.Status, out.RunID = UndervoltTesting, runID
	case result == UndervoltUnverified:
		out.Status, out.Reason = UndervoltUnverified, reason
	}
	return out
}

// A ryzenadj refusal of the offset is not an error: Failed is non-empty and no run starts.
func (s *Service) UndervoltTest(ctx context.Context, req UndervoltTestRequest) (UndervoltOutcome, error) {
	s.uvOp.Lock()
	defer s.uvOp.Unlock()

	st := s.st.Get()
	u := limits.Undervolt{CoAll: req.CoAll, CoGfx: req.CoGfx}.Clone()
	errs := limits.ValidateUndervolt(u, st.Settings.Bounds)
	if req.DurationSec < undervoltMinDurationSec || req.DurationSec > bench.MaxDurationSec {
		errs = append(errs, limits.FieldError{Field: "durationSec", Code: limits.CodeOutOfRange, Min: undervoltMinDurationSec, Max: bench.MaxDurationSec})
	}
	load := req.Load
	if load == "" {
		load = bench.LoadBuiltin
		if s.bench.StressNgAvailable() {
			load = bench.LoadStressNg
		}
	}
	if load != bench.LoadBuiltin && load != bench.LoadStressNg {
		errs = append(errs, limits.FieldError{Field: "load", Code: limits.CodeInvalid})
	}
	if len(errs) > 0 {
		return UndervoltOutcome{}, &ValidationError{Fields: errs}
	}
	// Check everything that would prevent the run before touching the CPU.
	if s.bench.Snapshot(maxSince).Running {
		return UndervoltOutcome{}, bench.ErrRunning
	}
	if load == bench.LoadStressNg && !s.bench.StressNgAvailable() {
		return UndervoltOutcome{}, bench.ErrStressNgMissing
	}
	info, err := s.adj.Info(ctx)
	if err != nil {
		return UndervoltOutcome{}, &AdjusterError{Err: err}
	}
	if info.Live.TctlC == nil {
		return UndervoltOutcome{}, &ValidationError{Fields: []limits.FieldError{{Field: "tctlC", Code: bench.CodeNoTemperature}}}
	}

	// Trial marker to disk before ryzenadj, both under opMu so reconcile cannot slip in
	// between with the stale saved offset.
	now := time.Now().UTC()
	s.opMu.Lock()
	if err := s.st.Update(func(st *store.State) error {
		st.Undervolt.Trial = &store.UndervoltTrial{Undervolt: u.Clone(), StartedAt: now, BootID: s.trialBootID()}
		return nil
	}); err != nil {
		s.opMu.Unlock()
		return UndervoltOutcome{}, fmt.Errorf("save undervolt trial: %w", err)
	}
	s.setUndervoltResult("", "")
	s.log.Warn("undervolt: trial started", "coAll", fmtOffset(u.CoAll), "coGfx", fmtOffset(u.CoGfx), "durationSec", req.DurationSec, "load", load)
	failed, err := s.sendUndervoltLocked(ctx, u, true)
	s.opMu.Unlock()
	if err != nil {
		s.dropTrial(ReasonAdjuster)
		return UndervoltOutcome{}, &AdjusterError{Err: err}
	}
	if len(failed) > 0 {
		s.dropTrial(ReasonRefused)
		s.log.Warn("undervolt: ryzenadj refused the offset", "failed", failed)
		return UndervoltOutcome{Failed: failed, Undervolt: s.Undervolt()}, nil
	}

	// While uvMu is held, OnFinish waits, so it can recognize its run.
	s.uvMu.Lock()
	run, err := s.startBench(ctx, bench.Request{Load: load, Threads: bench.ThreadsAll, DurationSec: req.DurationSec}, &u)
	if err == nil {
		s.uvRunID = run.ID
	}
	s.uvMu.Unlock()
	if err != nil {
		s.dropTrial(bench.ReasonError)
		return UndervoltOutcome{}, err
	}
	return UndervoltOutcome{Failed: failed, Run: &run, Undervolt: s.Undervolt()}, nil
}

const maxSince = int(^uint(0) >> 1)

func (s *Service) finishUndervolt(sum bench.Summary) {
	s.uvMu.Lock()
	if s.uvRunID == "" || s.uvRunID != sum.ID {
		s.uvMu.Unlock()
		return
	}
	s.uvRunID = ""
	s.uvMu.Unlock()

	completed := sum.StopReason == bench.ReasonCompleted
	now := time.Now().UTC()
	err := s.st.Update(func(st *store.State) error {
		t := st.Undervolt.Trial
		if t == nil || t.VerifiedAt != nil {
			return nil // reset while the run was in progress
		}
		if !completed {
			st.Undervolt.Trial = nil
			return nil
		}
		t.VerifiedAt = &now
		if sv := st.Undervolt.Saved; sv != nil && sv.Equal(t.Undervolt) {
			at := now
			st.Undervolt.SavedVerifiedAt = &at
			st.Undervolt.SavedUnverified = false
		}
		for i := range st.UndervoltPresets {
			if st.UndervoltPresets[i].Undervolt.Equal(t.Undervolt) {
				st.UndervoltPresets[i].VerifiedAt = &now
			}
		}
		return nil
	})
	if err != nil {
		s.log.Error("undervolt: save trial result", "err", err)
	}
	if completed {
		s.log.Info("undervolt: trial verified", "run", sum.ID, "maxTctlC", sum.MaxTctlC)
		return
	}
	s.setUndervoltResult(UndervoltUnverified, sum.StopReason)
	s.log.Warn("undervolt: trial not verified, offset stays until reboot but is not saved", "run", sum.ID, "reason", sum.StopReason)
}

func (s *Service) UndervoltReapply(ctx context.Context) (UndervoltOutcome, error) {
	s.uvOp.Lock()
	defer s.uvOp.Unlock()
	st := s.st.Get()
	if st.Undervolt.SavedCrash == nil || st.Undervolt.Saved == nil {
		return UndervoltOutcome{}, ErrNotFound
	}
	saved := st.Undervolt.Saved.Clone()
	if errs := limits.ValidateUndervolt(saved, st.Settings.Bounds); len(errs) > 0 {
		return UndervoltOutcome{}, &ValidationError{Fields: errs}
	}
	if s.checking() {
		return UndervoltOutcome{}, bench.ErrRunning // do not override the test offset with the saved one
	}
	// Marker fsynced before ryzenadj, in the same Update that clears the suspension.
	s.opMu.Lock()
	err := s.st.Update(func(st *store.State) error {
		st.Undervolt.SavedCrash = nil
		st.Undervolt.Boot = &store.UndervoltBoot{Undervolt: saved.Clone(), At: time.Now().UTC()}
		return nil
	})
	var failed map[string]string
	if err == nil {
		s.resetBootGuardLocked()
		s.bootPhase = bootPending
		failed, err = s.sendUndervoltLocked(ctx, saved, true)
		s.savedSentLocked(err == nil)
		if err != nil {
			err = &AdjusterError{Err: err}
		}
	} else {
		err = fmt.Errorf("save state: %w", err)
	}
	s.opMu.Unlock()
	if err != nil {
		return UndervoltOutcome{}, err
	}
	s.log.Warn("undervolt: saved offset re-applied after a boot crash", "coAll", fmtOffset(saved.CoAll), "coGfx", fmtOffset(saved.CoGfx), "failed", failed)
	return UndervoltOutcome{Failed: failed, Undervolt: s.Undervolt()}, nil
}

// recoverBootCrash: a boot marker at start means the host crashed with the saved offset,
// so it is suspended. A marker for other values (a partly sent Apply and save) goes to
// LastCrash, and the saved offset is suspended anyway.
func (s *Service) recoverBootCrash() {
	b := s.st.Get().Undervolt.Boot
	if b == nil {
		return
	}
	var other bool
	err := s.st.Update(func(st *store.State) error {
		bt := st.Undervolt.Boot
		if bt == nil {
			return nil
		}
		saved := st.Undervolt.Saved
		other = saved == nil || !saved.Equal(bt.Undervolt)
		switch {
		case !other:
			st.Undervolt.SavedCrash = &store.UndervoltCrash{Undervolt: bt.Undervolt.Clone(), At: bt.At}
		default:
			st.Undervolt.LastCrash = &store.UndervoltCrash{Undervolt: bt.Undervolt.Clone(), At: bt.At, Source: store.CrashSourceApply}
			if saved != nil && st.Undervolt.SavedCrash == nil {
				st.Undervolt.SavedCrash = &store.UndervoltCrash{Undervolt: saved.Clone(), At: bt.At}
			}
		}
		st.Undervolt.Boot = nil
		return nil
	})
	if err != nil {
		s.log.Error("undervolt: record saved-offset crash", "err", err)
		return
	}
	if other {
		s.log.Error("undervolt: host went down soon after an offset that was not saved reached the CPU; saved offset (if any) suspended until re-applied or reset",
			"coAll", fmtOffset(b.CoAll), "coGfx", fmtOffset(b.CoGfx), "sentAt", b.At)
		return
	}
	s.log.Error("undervolt: host went down soon after the saved offset was applied at boot; saved offset suspended until re-applied or reset",
		"coAll", fmtOffset(b.CoAll), "coGfx", fmtOffset(b.CoGfx), "sentAt", b.At)
}

type bootPhase int

const (
	bootIdle    bootPhase = iota
	bootPending           // marker on disk but no send succeeded yet: every attempt restarts the timer
	bootArmed
	bootDone
)

// false: the marker could not be written; never send the saved offset unguarded.
func (s *Service) guardSavedLocked(u limits.Undervolt) bool {
	if s.bootPhase != bootIdle {
		return true
	}
	if !s.writeBootMarker(u) {
		return false
	}
	s.bootPhase = bootPending
	return true
}

// Until the first successful send every attempt restarts the grace timer: the offset may
// go out even on error.
func (s *Service) savedSentLocked(ran bool) {
	if s.bootPhase != bootPending {
		return
	}
	if s.bootTimer != nil {
		s.bootTimer.Stop()
	}
	s.bootGen++
	gen := s.bootGen
	s.bootTimer = time.AfterFunc(s.bootGrace, func() { s.bootGraceElapsed(gen) })
	if ran {
		s.bootPhase = bootArmed
	}
}

// If no send succeeded, the next one goes out with a marker again.
func (s *Service) bootGraceElapsed(gen int) {
	s.opMu.Lock()
	defer s.opMu.Unlock()
	if gen != s.bootGen {
		return
	}
	s.bootTimer = nil
	if s.bootPhase == bootArmed {
		s.bootPhase = bootDone
	} else {
		s.bootPhase = bootIdle
	}
	s.clearBootMarker()
}

// maybeSent: on timeout all of u may have gone out; on refusal, every key without its own
// refusal line (an unrecognized refusal does not exclude a key).
func maybeSent(u limits.Undervolt, failed map[string]string, err error) *limits.Undervolt {
	if err != nil {
		v := u.Clone()
		return &v
	}
	v := u.Clone()
	if _, ok := failed[limits.KeyCoAll]; ok {
		v.CoAll = nil
	}
	if _, ok := failed[limits.KeyCoGfx]; ok {
		v.CoGfx = nil
	}
	if v.CoAll == nil && v.CoGfx == nil {
		return nil
	}
	return &v
}

// keepSentBootMarkerLocked: the boot marker holds sent (which may have reached the CPU),
// not the previous saved offset, so a crash records them in lastCrash. Under opMu.
func (s *Service) keepSentBootMarkerLocked(u, sent limits.Undervolt) {
	if !sent.Equal(u) {
		// If narrowing fails, all of u stays on disk, which is also safe.
		if err := s.st.Update(func(st *store.State) error {
			st.Undervolt.Boot = &store.UndervoltBoot{Undervolt: sent.Clone(), At: time.Now().UTC()}
			return nil
		}); err != nil {
			s.log.Error("undervolt: narrow boot marker to the sent part", "err", err)
		}
	}
	if s.undervoltToSend() != nil {
		s.bootPhase = bootPending
	}
	s.log.Warn("undervolt: offset not saved, but part of it may be in the CPU; boot marker keeps it", "coAll", fmtOffset(sent.CoAll), "coGfx", fmtOffset(sent.CoGfx))
}

// Reconcile keeps sending the saved offset, so the marker reverts to it, or is cleared if
// nothing will be sent. Under opMu.
func (s *Service) restoreSavedBootMarkerLocked() {
	uv := s.undervoltToSend()
	err := s.st.Update(func(st *store.State) error {
		if uv == nil {
			st.Undervolt.Boot = nil
			return nil
		}
		st.Undervolt.Boot = &store.UndervoltBoot{Undervolt: uv.Clone(), At: time.Now().UTC()}
		return nil
	})
	if err != nil {
		// If the marker cannot be fixed, the next send of the saved offset writes its own
		// (and does not send if that fails).
		s.resetBootGuardLocked()
		s.log.Error("undervolt: restore boot marker after failed preset", "err", err)
		return
	}
	if uv == nil {
		s.resetBootGuardLocked()
		return
	}
	s.bootPhase = bootPending
}

func (s *Service) resetBootGuardLocked() {
	if s.bootTimer != nil {
		s.bootTimer.Stop()
		s.bootTimer = nil
	}
	s.bootGen++
	s.bootPhase = bootIdle
}

func (s *Service) stopBootGuard() {
	s.opMu.Lock()
	defer s.opMu.Unlock()
	s.resetBootGuardLocked()
	s.clearBootMarker()
}

func (s *Service) writeBootMarker(u limits.Undervolt) bool {
	now := time.Now().UTC()
	if err := s.st.Update(func(st *store.State) error {
		st.Undervolt.Boot = &store.UndervoltBoot{Undervolt: u.Clone(), At: now}
		return nil
	}); err != nil {
		s.log.Error("undervolt: write boot marker, saved offset not sent", "err", err)
		return false
	}
	return true
}

func (s *Service) clearBootMarker() {
	if s.st.Get().Undervolt.Boot == nil {
		return
	}
	if err := s.st.Update(func(st *store.State) error {
		st.Undervolt.Boot = nil
		return nil
	}); err != nil {
		s.log.Error("undervolt: clear boot marker", "err", err)
		return
	}
	s.log.Info("undervolt: boot marker cleared (grace passed or clean stop)")
}

// UndervoltSave writes the boot marker and restarts the grace timer even if the previous
// saved offset's grace period has passed. On ryzenadj error it is still saved: reconcile
// resends it under the same marker.
func (s *Service) UndervoltSave(ctx context.Context) (UndervoltOutcome, error) {
	s.uvOp.Lock()
	defer s.uvOp.Unlock()
	var saved limits.Undervolt
	s.opMu.Lock()
	err := s.st.Update(func(st *store.State) error {
		t := st.Undervolt.Trial
		if t == nil || t.VerifiedAt == nil {
			return ErrNotVerified
		}
		saved = t.Undervolt.Clone()
		st.Undervolt.Saved = &saved
		at := *t.VerifiedAt
		st.Undervolt.SavedVerifiedAt = &at
		st.Undervolt.SavedUnverified = false
		st.Undervolt.Trial = nil
		st.Undervolt.SavedCrash = nil
		st.Undervolt.Boot = &store.UndervoltBoot{Undervolt: saved.Clone(), At: time.Now().UTC()}
		return nil
	})
	if err != nil {
		s.opMu.Unlock()
		return UndervoltOutcome{}, err
	}
	s.setUndervoltResult("", "")
	s.resetBootGuardLocked()
	s.bootPhase = bootPending
	failed, err := s.sendUndervoltLocked(ctx, saved, true)
	s.savedSentLocked(err == nil)
	s.opMu.Unlock()
	if err != nil {
		return UndervoltOutcome{}, &AdjusterError{Err: err}
	}
	s.log.Info("undervolt: saved and sent with the boot marker", "coAll", fmtOffset(saved.CoAll), "coGfx", fmtOffset(saved.CoGfx), "failed", failed)
	return UndervoltOutcome{Failed: failed, Undervolt: s.Undervolt()}, nil
}

// Forgetting happens before sending 0/0: even if ryzenadj does not respond, the offset is
// no longer applied at start.
func (s *Service) UndervoltReset(ctx context.Context) (UndervoltOutcome, error) {
	s.uvOp.Lock()
	defer s.uvOp.Unlock()
	s.uvMu.Lock()
	testing := s.uvRunID != ""
	s.uvMu.Unlock()
	if testing {
		_ = s.bench.Stop()
	}
	s.opMu.Lock()
	if err := s.st.Update(func(st *store.State) error {
		st.Undervolt.Saved = nil
		st.Undervolt.SavedVerifiedAt = nil
		st.Undervolt.SavedUnverified = false
		st.Undervolt.Trial = nil
		st.Undervolt.SavedCrash = nil
		st.Undervolt.Boot = nil
		return nil
	}); err != nil {
		s.opMu.Unlock()
		return UndervoltOutcome{}, fmt.Errorf("save state: %w", err)
	}
	s.resetBootGuardLocked()
	zero := 0
	failed, err := s.sendUndervoltLocked(ctx, limits.Undervolt{CoAll: &zero, CoGfx: &zero}, true)
	s.opMu.Unlock()
	s.setUndervoltResult("", "")
	if err != nil {
		return UndervoltOutcome{}, &AdjusterError{Err: err}
	}
	s.log.Info("undervolt: reset to 0/0, saved offset forgotten", "failed", failed)
	return UndervoltOutcome{Failed: failed, Undervolt: s.Undervolt()}, nil
}

func (s *Service) UndervoltDismissCrash() error {
	return s.st.Update(func(st *store.State) error {
		st.Undervolt.LastCrash = nil
		return nil
	})
}

// If exactly these values are currently verified, the preset is marked verified.
func (s *Service) CreateUndervoltPreset(name string, u limits.Undervolt) (store.UndervoltPreset, error) {
	name = strings.TrimSpace(name)
	u = u.Clone()
	var created store.UndervoltPreset
	err := s.st.Update(func(st *store.State) error {
		if err := checkUndervoltPreset(st, "", &name, &u); err != nil {
			return err
		}
		id, err := newID()
		if err != nil {
			return err
		}
		created = store.UndervoltPreset{ID: id, Name: name, Undervolt: u}
		if t := st.Undervolt.Trial; t != nil && t.VerifiedAt != nil && t.Undervolt.Equal(u) {
			at := *t.VerifiedAt
			created.VerifiedAt = &at
		}
		st.UndervoltPresets = append(st.UndervoltPresets, created)
		return nil
	})
	return created, err
}

func (s *Service) RenameUndervoltPreset(id, name string) (store.UndervoltPreset, error) {
	name = strings.TrimSpace(name)
	var updated store.UndervoltPreset
	err := s.st.Update(func(st *store.State) error {
		i := undervoltPresetIndex(st.UndervoltPresets, id)
		if i < 0 {
			return ErrNotFound
		}
		if err := checkUndervoltPreset(st, id, &name, nil); err != nil {
			return err
		}
		st.UndervoltPresets[i].Name = name
		updated = st.UndervoltPresets[i]
		return nil
	})
	return updated, err
}

func (s *Service) DeleteUndervoltPreset(id string) error {
	return s.st.Update(func(st *store.State) error {
		i := undervoltPresetIndex(st.UndervoltPresets, id)
		if i < 0 {
			return ErrNotFound
		}
		st.UndervoltPresets = append(st.UndervoltPresets[:i], st.UndervoltPresets[i+1:]...)
		return nil
	})
}

// Requires confirmed if the preset is unverified or its values already crashed the host.
func (s *Service) ApplyUndervoltPreset(ctx context.Context, id string, confirmed bool) (UndervoltOutcome, error) {
	s.uvOp.Lock()
	defer s.uvOp.Unlock()
	st := s.st.Get()
	i := undervoltPresetIndex(st.UndervoltPresets, id)
	if i < 0 {
		return UndervoltOutcome{}, ErrNotFound
	}
	p := st.UndervoltPresets[i]
	if errs := limits.ValidateUndervolt(p.Undervolt, st.Settings.Bounds); len(errs) > 0 {
		return UndervoltOutcome{}, &ValidationError{Fields: errs}
	}
	if s.checking() {
		return UndervoltOutcome{}, bench.ErrRunning
	}
	crashed := st.Undervolt.SavedCrash != nil && st.Undervolt.SavedCrash.Undervolt.Equal(p.Undervolt)
	if (crashed || p.VerifiedAt == nil) && !confirmed {
		return UndervoltOutcome{}, ErrNeedsConfirm
	}
	failed, err := s.applyAndSave(ctx, p.Undervolt)
	if err != nil {
		return UndervoltOutcome{}, err
	}
	if len(failed) == 0 {
		s.log.Info("undervolt: preset applied and saved", "preset", p.ID, "coAll", fmtOffset(p.CoAll), "coGfx", fmtOffset(p.CoGfx), "verified", p.VerifiedAt != nil, "confirmed", confirmed)
	} else {
		s.log.Warn("undervolt: ryzenadj refused preset", "preset", p.ID, "failed", failed)
	}
	return UndervoltOutcome{Failed: failed, Undervolt: s.Undervolt()}, nil
}

func (s *Service) ExportUndervoltPresets() UndervoltExport {
	ps := s.st.Get().UndervoltPresets
	out := UndervoltExport{Format: ExportFormat, Version: ExportVersion, Presets: make([]UndervoltExportItem, 0, len(ps))}
	for _, p := range ps {
		out.Presets = append(out.Presets, UndervoltExportItem{Name: p.Name, CoAll: p.CoAll, CoGfx: p.CoGfx})
	}
	return out
}

// The verified mark is never imported (another machine or firmware). On any error nothing
// changes.
func (s *Service) ImportUndervoltPresets(raw []byte) (int, error) {
	var file struct {
		Format  string                 `json:"format"`
		Version int                    `json:"version"`
		Presets *[]UndervoltExportItem `json:"presets"`
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	if err := dec.Decode(&file); err != nil {
		return 0, fmt.Errorf("%w: %v", ErrBadFile, err)
	}
	if dec.More() {
		return 0, fmt.Errorf("%w: trailing data", ErrBadFile)
	}
	if file.Format != ExportFormat || file.Version != ExportVersion || file.Presets == nil {
		return 0, fmt.Errorf("%w: format %q version %d", ErrBadFile, file.Format, file.Version)
	}
	items := *file.Presets
	added := 0
	err := s.st.Update(func(st *store.State) error {
		var errs []limits.FieldError
		for i, it := range items {
			name := strings.TrimSpace(it.Name)
			if n := utf8.RuneCountInString(name); n < nameMin || n > NameMax {
				errs = append(errs, limits.FieldError{Field: fmt.Sprintf("presets[%d].name", i), Code: limits.CodeInvalid, Min: nameMin, Max: NameMax})
			}
			for _, fe := range limits.ValidateUndervolt(limits.Undervolt{CoAll: it.CoAll, CoGfx: it.CoGfx}, st.Settings.Bounds) {
				fe.Field = fmt.Sprintf("presets[%d].%s", i, fe.Field)
				errs = append(errs, fe)
			}
		}
		if len(errs) > 0 {
			return &ValidationError{Fields: errs}
		}
		taken := map[string]bool{}
		for _, p := range st.UndervoltPresets {
			taken[strings.ToLower(p.Name)] = true
		}
		for _, it := range items {
			id, err := newID()
			if err != nil {
				return err
			}
			name := uniqueName(strings.TrimSpace(it.Name), taken)
			taken[strings.ToLower(name)] = true
			st.UndervoltPresets = append(st.UndervoltPresets, store.UndervoltPreset{
				ID: id, Name: name, Undervolt: limits.Undervolt{CoAll: it.CoAll, CoGfx: it.CoGfx}.Clone(),
			})
			added++
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	s.log.Info("undervolt: presets imported", "added", added)
	return added, nil
}

func uniqueName(name string, taken map[string]bool) string {
	if !taken[strings.ToLower(name)] {
		return name
	}
	for n := 2; ; n++ {
		suffix := fmt.Sprintf(" (%d)", n)
		base := []rune(name)
		if max := NameMax - utf8.RuneCountInString(suffix); len(base) > max {
			base = base[:max]
		}
		cand := strings.TrimSpace(string(base)) + suffix
		if !taken[strings.ToLower(cand)] {
			return cand
		}
	}
}

func checkUndervoltPreset(st *store.State, id string, name *string, u *limits.Undervolt) error {
	var errs []limits.FieldError
	if name != nil {
		if n := utf8.RuneCountInString(*name); n < nameMin || n > NameMax {
			errs = append(errs, limits.FieldError{Field: "name", Code: limits.CodeInvalid, Min: nameMin, Max: NameMax})
		}
	}
	if u != nil {
		errs = append(errs, limits.ValidateUndervolt(*u, st.Settings.Bounds)...)
	}
	if len(errs) > 0 {
		return &ValidationError{Fields: errs}
	}
	if name != nil {
		for _, p := range st.UndervoltPresets {
			if p.ID != id && strings.EqualFold(p.Name, *name) {
				return ErrNameTaken
			}
		}
	}
	return nil
}

func undervoltPresetIndex(ps []store.UndervoltPreset, id string) int {
	for i, p := range ps {
		if p.ID == id {
			return i
		}
	}
	return -1
}

// persist is false for reconcile passes: they repeat the saved offset and do not touch disk.
func (s *Service) sendUndervoltLocked(ctx context.Context, u limits.Undervolt, persist bool) (map[string]string, error) {
	s.markBootLocked()
	res, err := s.adj.Apply(ctx, limits.Set{Values: u.Values()})
	if err != nil {
		s.log.Error("undervolt: apply failed", "coAll", fmtOffset(u.CoAll), "coGfx", fmtOffset(u.CoGfx), "err", err)
		return nil, err
	}
	s.noteSent(u, persist)
	return undervoltFailures(res.Failed), nil
}

// The first send of this run is always persisted, or the panel would show the time from
// the previous boot.
func (s *Service) noteSent(u limits.Undervolt, persist bool) {
	s.uvMu.Lock()
	persist = persist || !s.uvSent
	s.uvSent = true
	if isZero(u) {
		s.uvInEffect = nil
	} else {
		v := u.Clone()
		s.uvInEffect = &v
	}
	s.uvMu.Unlock()
	if !persist {
		return
	}
	now := time.Now().UTC()
	if err := s.st.Update(func(st *store.State) error {
		v := u.Clone()
		st.Undervolt.LastSent = &v
		st.Undervolt.LastSentAt = &now
		return nil
	}); err != nil {
		s.log.Error("undervolt: save last sent", "err", err)
	}
}

// undervoltToSend returns nil while a trial is running or awaiting Save, or while the saved
// offset is suspended after a crash. Call under opMu right before calling ryzenadj.
func (s *Service) undervoltToSend() *limits.Undervolt {
	u := s.st.Get().Undervolt
	if u.Saved == nil || u.Trial != nil || u.SavedCrash != nil {
		return nil
	}
	s.uvMu.Lock()
	testing := s.uvRunID != ""
	s.uvMu.Unlock()
	if testing {
		return nil
	}
	v := u.Saved.Clone()
	return &v
}

func (s *Service) inEffect() *limits.Undervolt {
	s.uvMu.Lock()
	defer s.uvMu.Unlock()
	if s.uvInEffect == nil {
		return nil
	}
	v := s.uvInEffect.Clone()
	return &v
}

func (s *Service) checking() bool {
	s.uvMu.Lock()
	defer s.uvMu.Unlock()
	return s.uvRunID != ""
}

func (s *Service) setUndervoltResult(result, reason string) {
	s.uvMu.Lock()
	s.uvResult, s.uvReason = result, reason
	s.uvMu.Unlock()
}

func (s *Service) dropTrial(reason string) {
	if err := s.st.Update(func(st *store.State) error {
		st.Undervolt.Trial = nil
		return nil
	}); err != nil {
		s.log.Error("undervolt: drop trial", "err", err)
	}
	s.setUndervoltResult(UndervoltUnverified, reason)
}

// "" if unreadable; a marker without boot_id always counts as a host crash at start.
func (s *Service) trialBootID() string {
	if s.bootErr != nil {
		return ""
	}
	return s.bootID
}

// recoverCrashedTrial: a trial marker with the current boot_id means only the service
// restarted; otherwise the host crashed during the test and the offset is not applied.
func (s *Service) recoverCrashedTrial() {
	t := s.st.Get().Undervolt.Trial
	if t == nil {
		return
	}
	if cur := s.trialBootID(); cur != "" && t.BootID == cur {
		s.recoverRestartedTrial(t)
		return
	}
	err := s.st.Update(func(st *store.State) error {
		tr := st.Undervolt.Trial
		if tr == nil {
			return nil
		}
		st.Undervolt.LastCrash = &store.UndervoltCrash{Undervolt: tr.Undervolt.Clone(), At: tr.StartedAt, Verified: tr.VerifiedAt != nil}
		st.Undervolt.Trial = nil
		return nil
	})
	if err != nil {
		s.log.Error("undervolt: clear crashed trial", "err", err)
		return
	}
	s.log.Error("undervolt: attempt found at startup — host went down during the check; offset NOT applied",
		"coAll", fmtOffset(t.CoAll), "coGfx", fmtOffset(t.CoGfx), "startedAt", t.StartedAt, "verified", t.VerifiedAt != nil)
}

func (s *Service) recoverRestartedTrial(t *store.UndervoltTrial) {
	if t.VerifiedAt != nil {
		s.log.Info("undervolt: verified attempt kept after service restart (same boot), offset is still in the CPU",
			"coAll", fmtOffset(t.CoAll), "coGfx", fmtOffset(t.CoGfx), "verifiedAt", t.VerifiedAt)
		return
	}
	s.dropTrial(ReasonRestarted)
	s.log.Warn("undervolt: check interrupted by service restart (same boot), attempt not verified",
		"coAll", fmtOffset(t.CoAll), "coGfx", fmtOffset(t.CoGfx), "startedAt", t.StartedAt)
}

// Any refusal line, including unrecognized ones, belongs to the offsets.
func undervoltFailures(failed map[string]string) map[string]string {
	out := maps.Clone(failed)
	if out == nil {
		out = map[string]string{}
	}
	return out
}

func isZero(u limits.Undervolt) bool {
	return (u.CoAll == nil || *u.CoAll == 0) && (u.CoGfx == nil || *u.CoGfx == 0)
}

func fmtOffset(p *int) any {
	if p == nil {
		return "-"
	}
	return *p
}
