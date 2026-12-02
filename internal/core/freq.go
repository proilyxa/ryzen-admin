package core

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"ryzen-admin/internal/cpufreq"
	"ryzen-admin/internal/limits"
	"ryzen-admin/internal/store"
)

// The service holds the selected frequency setting and restores it on reconcile, like
// limits. Before its first write in a host boot it snapshots the defaults.

var ErrFreqUnavailable = errors.New("cpufreq unavailable")

type FreqWriteError struct{ Err error }

func (e *FreqWriteError) Error() string { return "cpufreq: " + e.Err.Error() }
func (e *FreqWriteError) Unwrap() error { return e.Err }

func WithCPUFreq(c *cpufreq.Controller) Option {
	return func(dst *options) { dst.freq = c }
}

type FreqDefaults struct {
	cpufreq.Setting
	BootID string    `json:"bootId"`
	At     time.Time `json:"at"`
}

type FreqState struct {
	cpufreq.State
	Setting  cpufreq.Setting `json:"setting"` // {} means the service does not manage frequency
	Managed  bool            `json:"managed"`
	Defaults *FreqDefaults   `json:"defaults"`
	Mismatch []string        `json:"mismatch"`
}

type freqFailure struct {
	count int
	since time.Time
	drift cpufreq.Drift
}

const freqUnknownBoot = "unknown"

func (s *Service) freqRead() cpufreq.State {
	if s.freq == nil {
		return cpufreq.State{Profiles: []cpufreq.Profile{}}
	}
	return s.freq.Read()
}

func (s *Service) freqNow() *cpufreq.Setting {
	st := s.freqRead()
	if !st.Available {
		return nil
	}
	v := st.Setting()
	return &v
}

func (s *Service) Freq() FreqState {
	st := s.st.Get()
	out := FreqState{State: s.freqRead(), Setting: st.Freq.Setting.Clone(), Managed: !st.Freq.Setting.Empty(), Mismatch: []string{}}
	if d := st.Freq.Defaults; d != nil {
		out.Defaults = &FreqDefaults{Setting: d.Snapshot.Setting(), BootID: d.BootID, At: d.At}
	}
	if out.Available && out.Managed {
		for _, d := range s.freq.Check(out.Setting) {
			out.Mismatch = append(out.Mismatch, d.Key)
		}
	}
	return out
}

// Fields absent from set are no longer held.
func (s *Service) ApplyFreq(set cpufreq.Setting) (FreqState, error) {
	set = set.Clone()
	if err := s.checkFreq(set, ""); err != nil {
		return FreqState{}, err
	}
	s.freqMu.Lock()
	err := s.applyFreqLocked(set)
	s.freqMu.Unlock()
	if err != nil {
		return FreqState{}, err
	}
	return s.Freq(), nil
}

func (s *Service) checkFreq(set cpufreq.Setting, prefix string) error {
	cur := s.freqRead()
	if !cur.Available {
		return ErrFreqUnavailable
	}
	if errs := cpufreq.Validate(set, cur, prefix); len(errs) > 0 {
		return &ValidationError{Fields: errs}
	}
	return nil
}

func (s *Service) applyFreqLocked(set cpufreq.Setting) error {
	s.markFreqBootLocked()
	if err := s.freq.Apply(set); err != nil {
		s.log.Error("cpufreq: apply failed", "setting", fmtFreq(set), "err", err)
		return &FreqWriteError{Err: err}
	}
	if err := s.st.Update(func(st *store.State) error { st.Freq.Setting = set.Clone(); return nil }); err != nil {
		return fmt.Errorf("save state: %w", err)
	}
	s.noteFreqDrift(s.freq.Check(set), false)
	s.log.Info("cpufreq: applied", "setting", fmtFreq(set))
	return nil
}

// ResetFreq stops managing even if writing the defaults back partly failed.
func (s *Service) ResetFreq() (FreqState, error) {
	if !s.freqRead().Available {
		return FreqState{}, ErrFreqUnavailable
	}
	s.freqMu.Lock()
	defer s.freqMu.Unlock()
	s.markFreqBootLocked()
	var werr error
	if d := s.st.Get().Freq.Defaults; d != nil {
		werr = s.freq.Restore(d.Snapshot)
	} else {
		werr = s.freq.Apply(fallbackFreq(s.freq.Read()))
	}
	if err := s.st.Update(func(st *store.State) error { st.Freq.Setting = cpufreq.Setting{}; return nil }); err != nil {
		return FreqState{}, fmt.Errorf("save state: %w", err)
	}
	s.forgetFreqFailures()
	if werr != nil {
		s.log.Error("cpufreq: restore defaults failed", "err", werr)
		return FreqState{}, &FreqWriteError{Err: werr}
	}
	s.log.Info("cpufreq: defaults restored, frequency is no longer managed")
	return s.Freq(), nil
}

func fallbackFreq(cur cpufreq.State) cpufreq.Setting {
	maxMHz := cur.MaxMHz
	out := cpufreq.Setting{MaxMHz: &maxMHz}
	if cur.Boost != nil {
		on := true
		out.Boost = &on
	}
	if slices.Contains(cur.Profiles, cpufreq.ProfilePerformance) {
		out.Profile = cpufreq.ProfilePerformance
	}
	return out
}

func (s *Service) startFreq() {
	if s.freq == nil {
		return
	}
	s.freqMu.Lock()
	defer s.freqMu.Unlock()
	if !s.freq.Read().Available {
		if !s.st.Get().Freq.Setting.Empty() {
			s.log.Warn("cpufreq: not available, frequency setting not applied")
		}
		return
	}
	s.captureFreqDefaultsLocked()
	set := s.st.Get().Freq.Setting
	if set.Empty() {
		return
	}
	s.markFreqBootLocked()
	if err := s.freq.Apply(set); err != nil {
		s.log.Error("startup: cpufreq apply failed", "setting", fmtFreq(set), "err", err)
		return
	}
	s.log.Info("startup: cpufreq applied", "setting", fmtFreq(set))
}

// captureFreqDefaultsLocked snapshots only before the service's first write in this host
// boot; without boot_id, only while there is neither a snapshot nor any write. Under freqMu.
func (s *Service) captureFreqDefaultsLocked() {
	f := s.st.Get().Freq
	boot := s.bootID
	switch {
	case s.bootErr != nil:
		if f.Defaults != nil || f.WroteBootID != "" {
			return
		}
		boot = freqUnknownBoot
	case f.WroteBootID == s.bootID:
		return // sysfs already holds our values
	case f.Defaults != nil && f.Defaults.BootID == s.bootID:
		return
	}
	snap, err := s.freq.Snapshot()
	if err != nil {
		s.log.Warn("cpufreq: defaults not read", "err", err)
		return
	}
	d := &store.FreqDefaults{Snapshot: snap, BootID: boot, At: time.Now().UTC()}
	if err := s.st.Update(func(st *store.State) error { st.Freq.Defaults = d; return nil }); err != nil {
		s.log.Error("cpufreq: save defaults", "err", err)
		return
	}
	s.log.Info("cpufreq: defaults read", "boot", boot, "setting", fmtFreq(snap.Setting()))
}

// Records the boot before every cpufreq write so a restart in the same boot does not take
// our values for the defaults. Under freqMu.
func (s *Service) markFreqBootLocked() {
	boot := s.bootID
	if s.bootErr != nil {
		boot = freqUnknownBoot
	}
	if s.st.Get().Freq.WroteBootID == boot {
		return
	}
	if err := s.st.Update(func(st *store.State) error { st.Freq.WroteBootID = boot; return nil }); err != nil {
		s.log.Error("cpufreq: save boot", "err", err)
	}
}

// No back-off, same as limits reconcile.
func (s *Service) reconcileFreq() {
	if s.freq == nil {
		return
	}
	s.freqMu.Lock()
	defer s.freqMu.Unlock()
	set := s.st.Get().Freq.Setting
	if set.Empty() || !s.freq.Read().Available {
		s.forgetFreqFailures()
		return
	}
	drift := s.freq.Check(set)
	if len(drift) == 0 {
		s.noteFreqDrift(nil, true)
		return
	}
	fresh := s.freshFreq(drift)
	s.logNews(fresh, "reconcile: cpufreq changed, restoring", "drift", fmtDrift(drift))
	s.markFreqBootLocked()
	if err := s.freq.Apply(set); err != nil {
		s.logNews(fresh, "reconcile: cpufreq write failed", "err", err)
	}
	s.noteFreqDrift(s.freq.Check(set), true)
}

func (s *Service) noteFreqDrift(still []cpufreq.Drift, count bool) {
	now := time.Now().UTC()
	s.mu.Lock()
	defer s.mu.Unlock()
	keys := map[string]cpufreq.Drift{}
	for _, d := range still {
		keys[d.Key] = d
	}
	for k, f := range s.freqFailing {
		if _, ok := keys[k]; !ok {
			if f.count >= notAcceptedAfter {
				s.log.Info("reconcile: cpufreq accepted again", "key", k, "attempts", f.count)
			}
			delete(s.freqFailing, k)
		}
	}
	for _, d := range still {
		f := s.freqFailing[d.Key]
		if f == nil && !count {
			continue
		}
		if f == nil {
			f = &freqFailure{since: now}
			s.freqFailing[d.Key] = f
		}
		f.drift = d
		if !count {
			continue
		}
		f.count++
		if f.count == notAcceptedAfter {
			s.log.Warn("reconcile: cpufreq does not accept", "key", d.Key, "want", d.Want, "got", d.Got, "policy", d.Policy, "attempts", f.count)
		}
	}
}

func (s *Service) freshFreq(drift []cpufreq.Drift) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, d := range drift {
		if s.freqFailing[d.Key] == nil {
			return true
		}
	}
	return false
}

func (s *Service) forgetFreqFailures() {
	s.mu.Lock()
	defer s.mu.Unlock()
	clear(s.freqFailing)
}

func (s *Service) freqNotAcceptedLocked() []NotAccepted {
	out := []NotAccepted{}
	for _, k := range []string{"maxMHz", "boost", "profile"} {
		f := s.freqFailing[k]
		if f == nil || f.count < notAcceptedAfter {
			continue
		}
		na := NotAccepted{Key: "freq." + k, Since: f.since, RequestedText: f.drift.Want, ActualText: f.drift.Got}
		switch k {
		case "maxMHz":
			na.Requested, na.Actual = f.drift.WantMHz, f.drift.GotMHz
		case "boost":
			na.Requested, na.Actual = boolNum(f.drift.Want == "on"), boolNum(f.drift.Got == "on")
		}
		out = append(out, na)
	}
	return out
}

func boolNum(b bool) float64 {
	if b {
		return 1
	}
	return 0
}

// Fields the preset lacks are left unchanged.
func (s *Service) applyLinkedFreq(p store.Preset) {
	if p.Freq == nil || p.Freq.Empty() || s.freq == nil {
		return
	}
	s.freqMu.Lock()
	defer s.freqMu.Unlock()
	merged := s.st.Get().Freq.Setting.Merge(*p.Freq)
	cur := s.freq.Read()
	if !cur.Available {
		s.log.Warn("cpufreq: not available, preset frequency skipped", "preset", p.ID)
		return
	}
	if errs := cpufreq.Validate(merged, cur, ""); len(errs) > 0 {
		s.log.Warn("cpufreq: preset frequency not valid on this machine", "preset", p.ID, "errors", errs)
		return
	}
	if err := s.applyFreqLocked(merged); err != nil {
		s.log.Error("cpufreq: preset frequency failed", "preset", p.ID, "err", err)
	}
}

func (s *Service) CreatePresetWith(name string, set limits.Set, fans map[string]store.FanChoice, freq *cpufreq.Setting) (store.Preset, error) {
	name = strings.TrimSpace(name)
	if freq != nil && freq.Empty() {
		freq = nil
	}
	var created store.Preset
	err := s.st.Update(func(st *store.State) error {
		if err := s.checkPreset(st, "", &name, &set, &fans, freq); err != nil {
			return err
		}
		id, err := newID()
		if err != nil {
			return err
		}
		created = store.Preset{ID: id, Name: name, Set: set.Clone(), Fans: cloneLinks(fans), Freq: cloneFreq(freq)}
		st.Presets = append(st.Presets, created)
		return nil
	})
	return created, err
}

func (s *Service) UpdatePresetWith(id string, name *string, set *limits.Set, fans *map[string]store.FanChoice, freq *cpufreq.Setting) (store.Preset, error) {
	var check *cpufreq.Setting
	if freq != nil && !freq.Empty() {
		check = freq
	}
	var updated store.Preset
	err := s.st.Update(func(st *store.State) error {
		i := indexOf(st.Presets, id)
		if i < 0 {
			return ErrNotFound
		}
		p := &st.Presets[i]
		if name != nil {
			n := strings.TrimSpace(*name)
			name = &n
			if p.Builtin {
				if n != "" {
					return ErrBuiltin
				}
				name = nil
			}
		}
		if err := s.checkPreset(st, id, name, set, fans, check); err != nil {
			return err
		}
		if name != nil {
			p.Name = *name
		}
		if fans != nil {
			p.Fans = cloneLinks(*fans)
		}
		if set != nil {
			p.Set = set.Clone()
		}
		if freq != nil {
			p.Freq = cloneFreq(freq)
		}
		updated = *p
		return nil
	})
	return updated, err
}

func (s *Service) checkPresetFreq(freq *cpufreq.Setting) []limits.FieldError {
	if freq == nil {
		return nil
	}
	return cpufreq.Validate(*freq, s.freqRead(), "freq.")
}

func cloneFreq(f *cpufreq.Setting) *cpufreq.Setting {
	if f == nil || f.Empty() {
		return nil
	}
	v := f.Clone()
	return &v
}

func fmtFreq(set cpufreq.Setting) string {
	var parts []string
	if set.MaxMHz != nil {
		parts = append(parts, fmt.Sprintf("maxMHz=%g", *set.MaxMHz))
	}
	if set.Boost != nil {
		parts = append(parts, fmt.Sprintf("boost=%t", *set.Boost))
	}
	if set.Profile != "" {
		parts = append(parts, "profile="+string(set.Profile))
	}
	return strings.Join(parts, " ")
}

func fmtDrift(ds []cpufreq.Drift) string {
	parts := make([]string, len(ds))
	for i, d := range ds {
		parts[i] = d.Key + ":" + d.Want + "→" + d.Got + "@" + d.Policy
	}
	return strings.Join(parts, " ")
}
