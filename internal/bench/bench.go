// Package bench runs the benchmark: a load generator (built-in or stress-ng), a sample
// every second and a run summary.
package bench

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"log/slog"
	"maps"
	"math"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"ryzen-admin/internal/cpufreq"
	"ryzen-admin/internal/limits"
	"ryzen-admin/internal/ryzenadj"
)

type Load string

type Threads string

const (
	LoadBuiltin  Load    = "builtin"
	LoadStressNg Load    = "stress-ng"
	ThreadsAll   Threads = "all"
	ThreadsOne   Threads = "one"
)

// The upper bound only guards against overflow (365 days).
const (
	MinDurationSec = 10
	MaxDurationSec = 365 * 24 * 3600
)

const (
	ReasonCompleted = "completed"
	ReasonStopped   = "stopped"
	ReasonOverheat  = "overheat"
	ReasonError     = "error"
)

const (
	UnitOps      = "ops/s"
	UnitBogoOps  = "bogo ops/s"
	defaultStopC = 100
)

const CodeNoTemperature = "no_temperature"

// tempLossSamples: consecutive samples (≈ seconds) without Tctl a run tolerates before
// stopping, since auto-stop has nothing to rely on.
const tempLossSamples = 5

// DefaultFreqGlob files hold kHz.
const DefaultFreqGlob = "/sys/devices/system/cpu/cpu*/cpufreq/scaling_cur_freq"

var (
	ErrRunning         = errors.New("bench: a run is already in progress")
	ErrStressNgMissing = errors.New("bench: stress-ng not found")
	ErrClosed          = errors.New("bench: runner is closed")
)

type ValidationError struct{ Fields []limits.FieldError }

func (e *ValidationError) Error() string {
	parts := make([]string, len(e.Fields))
	for i, f := range e.Fields {
		parts[i] = f.Field + ":" + f.Code
	}
	return "bench validation: " + strings.Join(parts, ", ")
}

type Request struct {
	Load        Load    `json:"load"`
	Threads     Threads `json:"threads"`
	DurationSec int     `json:"durationSec"` // at least 10 s
}

// Sample: nil fields are unavailable.
type Sample struct {
	T       float64     `json:"t"`
	StapmW  *float64    `json:"stapmW"`
	FastW   *float64    `json:"fastW"`
	SlowW   *float64    `json:"slowW"`
	TctlC   *float64    `json:"tctlC"`
	FreqMHz *float64    `json:"freqMHz"`
	Rate    *float64    `json:"rate"`   // null for stress-ng: it reports the score only at the end
	FanRPM  *float64    `json:"fanRPM"` // first connected fan (legacy field)
	FanPct  *float64    `json:"fanPct"`
	Fans    []FanSample `json:"fans,omitempty"`
}

// speed is null when the chip drives the fan
type FanSample struct {
	ID  string   `json:"id"`
	RPM *float64 `json:"rpm"`
	Pct *float64 `json:"pct"`
}

type FanSummary struct {
	ID     string   `json:"id"`
	AvgRPM *float64 `json:"avgRpm"`
	MaxRPM *float64 `json:"maxRpm"`
}

var LimitKeys = []string{"stapm-limit", "fast-limit", "slow-limit", "tctl-temp"}

// StartMeta is filled in by core.
type StartMeta struct {
	Mode      string // preset id / "manual" / "none"
	Limits    map[string]float64
	StopTempC float64           // 0 means 100
	Undervolt *limits.Undervolt // nil if unknown or none
	Fans      []FanMode
	Freq      *cpufreq.Setting // nil without cpufreq
}

type FanMode struct {
	ID       string `json:"id"`
	Mode     string `json:"mode"`
	PresetID string `json:"presetId,omitempty"`
}

// Current excludes limits: a run reads those from each sample's --info.
type Current struct {
	Mode      string
	Undervolt *limits.Undervolt
	Fans      []FanMode
	Freq      *cpufreq.Setting
}

// Change: a run's first change is its start (t = 0).
type Change struct {
	T         float64            `json:"t"`
	Mode      string             `json:"mode"`
	Limits    map[string]float64 `json:"limits"`
	Undervolt *limits.Undervolt  `json:"undervolt,omitempty"`
	Fans      []FanMode          `json:"fans,omitempty"`
	Freq      *cpufreq.Setting   `json:"freq,omitempty"`
}

// Segment: null means no value (stress-ng scores are unknown per segment).
type Segment struct {
	From       float64            `json:"from"`
	To         float64            `json:"to"`
	Mode       string             `json:"mode"`
	Limits     map[string]float64 `json:"limits"`
	AvgPowerW  *float64           `json:"avgPowerW"`
	AvgTctlC   *float64           `json:"avgTctlC"`
	AvgFreqMHz *float64           `json:"avgFreqMHz"`
	Score      *float64           `json:"score"`
}

type Run struct {
	ID          string             `json:"id"`
	StartedAt   time.Time          `json:"startedAt"`
	Load        Load               `json:"load"`
	Threads     Threads            `json:"threads"`
	Workers     int                `json:"workers"`
	DurationSec int                `json:"durationSec"`
	Mode        string             `json:"mode"`
	Limits      map[string]float64 `json:"limits"`
	StopTempC   float64            `json:"stopTempC"`
	Fake        bool               `json:"fake"`
	Undervolt   *limits.Undervolt  `json:"undervolt"`
	Freq        *cpufreq.Setting   `json:"freq"`
	Changes     []Change           `json:"changes"`
}

type Summary struct {
	ID          string             `json:"id"`
	StartedAt   time.Time          `json:"startedAt"`
	DurationSec float64            `json:"durationSec"`
	Load        Load               `json:"load"`
	Threads     Threads            `json:"threads"`
	Workers     int                `json:"workers"`
	Mode        string             `json:"mode"`
	Limits      map[string]float64 `json:"limits"`
	AvgPowerW   float64            `json:"avgPowerW"`
	PeakPowerW  float64            `json:"peakPowerW"`
	MaxTctlC    float64            `json:"maxTctlC"`
	AvgFreqMHz  *float64           `json:"avgFreqMHz"`
	Score       float64            `json:"score"`
	ScoreUnit   string             `json:"scoreUnit"`
	StopReason  string             `json:"stopReason"`
	Error       string             `json:"error,omitempty"`
	Undervolt   *limits.Undervolt  `json:"undervolt"`
	AvgFanRPM   *float64           `json:"avgFanRPM"` // legacy field: first fan only
	MaxFanRPM   *float64           `json:"maxFanRPM"`
	Fans        []FanSummary       `json:"fans,omitempty"`
	Freq        *cpufreq.Setting   `json:"freq,omitempty"`
	Changes     []Change           `json:"changes,omitempty"` // absent in older runs
	Segments    []Segment          `json:"segments,omitempty"`
}

func (s Summary) Clone() Summary {
	s.Limits = maps.Clone(s.Limits)
	s.Undervolt = cloneUndervolt(s.Undervolt)
	s.Freq = cloneFreq(s.Freq)
	s.Changes = cloneChanges(s.Changes)
	if s.Segments != nil {
		segs := make([]Segment, len(s.Segments))
		for i, g := range s.Segments {
			g.Limits = maps.Clone(g.Limits)
			g.AvgPowerW, g.AvgTctlC, g.AvgFreqMHz, g.Score = clonePtr(g.AvgPowerW), clonePtr(g.AvgTctlC), clonePtr(g.AvgFreqMHz), clonePtr(g.Score)
			segs[i] = g
		}
		s.Segments = segs
	}
	s.AvgFanRPM, s.MaxFanRPM = clonePtr(s.AvgFanRPM), clonePtr(s.MaxFanRPM)
	if s.Fans != nil {
		fans := make([]FanSummary, len(s.Fans))
		for i, f := range s.Fans {
			fans[i] = FanSummary{ID: f.ID, AvgRPM: clonePtr(f.AvgRPM), MaxRPM: clonePtr(f.MaxRPM)}
		}
		s.Fans = fans
	}
	if s.AvgFreqMHz != nil {
		v := *s.AvgFreqMHz
		s.AvgFreqMHz = &v
	}
	return s
}

type Snapshot struct {
	Running           bool     `json:"running"`
	Run               *Run     `json:"run"`
	ElapsedSec        float64  `json:"elapsedSec"`
	Samples           []Sample `json:"samples"`
	Next              int      `json:"next"` // = the run's sample count
	Summary           *Summary `json:"summary"`
	StressNgAvailable bool     `json:"stressNgAvailable"`
}

type Options struct {
	StressNgPath string // empty means look up stress-ng in PATH
	Fake         bool   // demo: no real load; the adapter is told via SetLoad
	FreqGlob     string
	// FreqMHz overrides FreqGlob (demo: simulated cpufreq); nil result falls back to FreqGlob.
	FreqMHz  func() *float64
	Second   time.Duration // 0 means time.Second (tests use milliseconds)
	OnFinish func(Summary)
	Fans     func() []FanSample
	// Current is polled every sample; a difference is recorded as a change. nil tracks only
	// limits.
	Current func() Current
	Log     *slog.Logger
}

type Runner struct {
	adj  ryzenadj.Adjuster
	opts Options

	mu       sync.Mutex
	closed   bool
	running  bool
	run      *Run
	samples  []Sample
	changeAt int // -1 if none
	summary  *Summary
	began    time.Time
	ended    time.Time
	stopReq  chan struct{}
	stopOnce *sync.Once
	cancel   context.CancelFunc
	done     chan struct{}
}

func NewRunner(a ryzenadj.Adjuster, opts Options) *Runner {
	if opts.FreqGlob == "" {
		opts.FreqGlob = DefaultFreqGlob
	}
	if opts.Second <= 0 {
		opts.Second = time.Second
	}
	if opts.Log == nil {
		opts.Log = slog.Default()
	}
	return &Runner{adj: a, opts: opts}
}

func (r *Runner) StressNgAvailable() bool { return r.stressNgPath() != "" }

func (r *Runner) stressNgPath() string {
	if p := r.opts.StressNgPath; p != "" {
		if st, err := os.Stat(p); err == nil && !st.IsDir() && st.Mode()&0o111 != 0 {
			return p
		}
		return ""
	}
	p, err := exec.LookPath("stress-ng")
	if err != nil {
		return ""
	}
	return p
}

func validate(req Request) error {
	var errs []limits.FieldError
	if req.Load != LoadBuiltin && req.Load != LoadStressNg {
		errs = append(errs, limits.FieldError{Field: "load", Code: limits.CodeInvalid})
	}
	if req.Threads != ThreadsAll && req.Threads != ThreadsOne {
		errs = append(errs, limits.FieldError{Field: "threads", Code: limits.CodeInvalid})
	}
	if req.DurationSec < MinDurationSec || req.DurationSec > MaxDurationSec {
		errs = append(errs, limits.FieldError{Field: "durationSec", Code: limits.CodeOutOfRange, Min: MinDurationSec, Max: MaxDurationSec})
	}
	if len(errs) > 0 {
		return &ValidationError{Fields: errs}
	}
	return nil
}

// Start: the run outlives the request ctx. Without readable Tctl it fails with
// tctlC:no_temperature, since auto-stop would have nothing to rely on.
func (r *Runner) Start(ctx context.Context, req Request, meta StartMeta) (Run, error) {
	if err := validate(req); err != nil {
		return Run{}, err
	}
	if err := ctx.Err(); err != nil {
		return Run{}, err
	}
	// Outside the mutex: ryzenadj --info is an external process.
	info, infoErr := r.adj.Info(ctx)
	hasTemp := infoErr == nil && info.Live.TctlC != nil
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return Run{}, ErrClosed
	}
	if r.running {
		return Run{}, ErrRunning
	}
	stressNg := ""
	if req.Load == LoadStressNg {
		if stressNg = r.stressNgPath(); stressNg == "" {
			return Run{}, ErrStressNgMissing
		}
	}
	if !hasTemp {
		return Run{}, &ValidationError{Fields: []limits.FieldError{{Field: "tctlC", Code: CodeNoTemperature}}}
	}
	workers := 1
	if req.Threads == ThreadsAll {
		workers = runtime.NumCPU()
	}
	stopC := meta.StopTempC
	if stopC <= 0 {
		stopC = defaultStopC
	}
	run := Run{
		ID: newID(), StartedAt: time.Now().UTC(), Load: req.Load, Threads: req.Threads, Workers: workers,
		DurationSec: req.DurationSec, Mode: meta.Mode, Limits: maps.Clone(meta.Limits), StopTempC: stopC, Fake: r.opts.Fake,
		Undervolt: cloneUndervolt(meta.Undervolt), Freq: cloneFreq(meta.Freq),
	}
	if run.Limits == nil {
		run.Limits = map[string]float64{}
	}
	run.Changes = []Change{{Mode: run.Mode, Limits: maps.Clone(run.Limits), Undervolt: cloneUndervolt(run.Undervolt), Fans: slices.Clone(meta.Fans), Freq: cloneFreq(meta.Freq)}}

	var (
		ld  load
		err error
	)
	switch {
	case r.opts.Fake:
		ld = startFake(r.adj, workers, req.Load)
	case req.Load == LoadStressNg:
		ld, err = startStressNg(stressNg, workers, req.DurationSec)
	default:
		ld = startBuiltin(workers)
	}
	if err != nil {
		return Run{}, err
	}

	runCtx, cancel := context.WithCancel(context.Background())
	r.running = true
	r.run = &run
	r.samples = nil
	r.changeAt = -1
	r.began, r.ended = time.Now(), time.Time{}
	r.stopReq = make(chan struct{})
	r.stopOnce = &sync.Once{}
	r.cancel = cancel
	r.done = make(chan struct{})
	go r.loop(runCtx, run, ld, r.stopReq, r.done)
	r.opts.Log.Info("bench started", "id", run.ID, "load", run.Load, "workers", workers, "durationSec", run.DurationSec, "mode", run.Mode, "fake", run.Fake)
	return cloneRun(run), nil
}

// Stop waits until the load is gone (≤2 s).
func (r *Runner) Stop() error {
	r.mu.Lock()
	if !r.running {
		r.mu.Unlock()
		return nil
	}
	done := r.done
	r.stopOnce.Do(func() { close(r.stopReq); r.cancel() })
	r.mu.Unlock()
	<-done
	return nil
}

func (r *Runner) Close() error {
	r.mu.Lock()
	r.closed = true
	r.mu.Unlock()
	return r.Stop()
}

// ForgetSummary leaves a running run alone: its summary appears when it finishes.
func (r *Runner) ForgetSummary() { r.ForgetSummaryUnless(nil) }

func (r *Runner) ForgetSummaryUnless(keep map[string]bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.summary != nil && keep[r.summary.ID] {
		return
	}
	r.summary = nil
}

func (r *Runner) Snapshot(since int) Snapshot {
	avail := r.StressNgAvailable()
	r.mu.Lock()
	defer r.mu.Unlock()
	out := Snapshot{Running: r.running, Samples: []Sample{}, Next: len(r.samples), StressNgAvailable: avail}
	if r.run != nil {
		run := cloneRun(*r.run)
		out.Run = &run
		end := r.ended
		if r.running {
			end = time.Now()
		}
		out.ElapsedSec = round(float64(end.Sub(r.began))/float64(r.opts.Second), 1)
	}
	if since < 0 {
		since = 0
	}
	if since < len(r.samples) {
		out.Samples = append(out.Samples, r.samples[since:]...)
	}
	if r.summary != nil {
		s := r.summary.Clone()
		out.Summary = &s
	}
	return out
}

func (r *Runner) loop(ctx context.Context, run Run, ld load, stopReq <-chan struct{}, done chan struct{}) {
	sec := r.opts.Second
	tick := time.NewTicker(sec)
	defer tick.Stop()
	began := r.began
	prevOps, prevAt := uint64(0), began
	reason, errText := "", ""
	noTemp := 0
	var ended time.Time
	for reason == "" {
		select {
		case <-stopReq:
			reason = ReasonStopped
		case <-ld.finished():
			reason = ReasonCompleted
		case now := <-tick.C:
			s, lim := r.sample(ctx, run, ld, now, began, &prevOps, &prevAt)
			var cur *Current
			if r.opts.Current != nil {
				c := r.opts.Current()
				cur = &c
			}
			r.mu.Lock()
			r.samples = append(r.samples, s)
			r.noteChangeLocked(s.T, lim, cur)
			r.mu.Unlock()
			if s.TctlC == nil {
				noTemp++
			} else {
				noTemp = 0
			}
			switch {
			case noTemp >= tempLossSamples:
				reason, errText = ReasonError, CodeNoTemperature
				r.opts.Log.Warn("bench: Tctl unavailable, stopping", "id", run.ID, "samples", noTemp)
			case s.TctlC != nil && *s.TctlC >= run.StopTempC:
				reason = ReasonOverheat
				r.opts.Log.Warn("bench: overheat, stopping", "id", run.ID, "tctlC", *s.TctlC, "stopTempC", run.StopTempC)
			case now.Sub(began) >= time.Duration(run.DurationSec)*sec:
				reason, ended = ReasonCompleted, now
				// stress-ng exits on its own at --timeout: let it finish writing metrics.
				if fin := ld.finished(); fin != nil {
					select {
					case <-fin:
					case <-stopReq:
					case <-time.After(2 * sec):
					}
				}
			}
		}
	}
	if ended.IsZero() {
		ended = time.Now()
	}
	res := ld.stop()
	elapsed := float64(ended.Sub(began)) / float64(sec)

	r.mu.Lock()
	run.Changes = cloneChanges(r.run.Changes)
	sum := summarize(run, r.samples, elapsed)
	r.mu.Unlock()
	switch {
	case res.err != "":
		sum.StopReason, sum.Error = ReasonError, res.err
	case errText != "":
		sum.StopReason, sum.Error = reason, errText
	default:
		sum.StopReason = reason
	}
	if res.score >= 0 {
		sum.Score = round(res.score, 2)
	} else if elapsed > 0 {
		sum.Score = round(float64(res.ops)/elapsed, 0)
	}
	sum.ScoreUnit = res.unit

	// The summary goes to history (OnFinish) before the run counts as finished: whoever sees
	// running=false already sees the history entry.
	if r.opts.OnFinish != nil {
		r.opts.OnFinish(sum.Clone())
	}
	r.mu.Lock()
	r.summary = &sum
	r.running = false
	r.ended = ended
	r.mu.Unlock()
	r.opts.Log.Info("bench finished", "id", run.ID, "reason", sum.StopReason, "score", sum.Score, "unit", sum.ScoreUnit, "avgPowerW", sum.AvgPowerW, "maxTctlC", sum.MaxTctlC, "err", sum.Error)
	close(done)
}

func (r *Runner) sample(ctx context.Context, run Run, ld load, now, began time.Time, prevOps *uint64, prevAt *time.Time) (Sample, map[string]float64) {
	s := Sample{T: round(float64(now.Sub(began))/float64(r.opts.Second), 3)}
	var lim map[string]float64
	if info, err := r.adj.Info(ctx); err == nil {
		s.StapmW, s.FastW, s.SlowW, s.TctlC = info.Live.StapmW, info.Live.FastW, info.Live.SlowW, info.Live.TctlC
		lim = info.Limits
	}
	if r.opts.Fans != nil {
		s.Fans = r.opts.Fans()
		if len(s.Fans) > 0 {
			s.FanRPM, s.FanPct = s.Fans[0].RPM, s.Fans[0].Pct
		}
	}
	if r.opts.FreqMHz != nil {
		s.FreqMHz = r.opts.FreqMHz()
	}
	if s.FreqMHz == nil {
		s.FreqMHz = readFreqMHz(r.opts.FreqGlob)
	}
	if s.FreqMHz == nil && run.Fake {
		s.FreqMHz = fakeFreqMHz()
	}
	if ops, ok := ld.ops(); ok {
		// The counter went backwards (demo load jitter): skip the rate rather than overflow uint64.
		if dt := float64(now.Sub(*prevAt)) / float64(r.opts.Second); dt > 0 && ops >= *prevOps {
			rate := round(float64(ops-*prevOps)/dt, 0)
			s.Rate = &rate
		}
		*prevOps, *prevAt = ops, now
	}
	return s, lim
}

// --info values are rounded, as in reconcile.
const limitTolerance = 0.5

// noteChangeLocked merges a change into the previous one if it comes right after it:
// applying a preset changes limits and mode at different moments, and a sample in between
// would see half the change. nil lim means --info was unread, so limits are unchanged.
func (r *Runner) noteChangeLocked(t float64, lim map[string]float64, cur *Current) {
	if r.run == nil || len(r.run.Changes) == 0 {
		return
	}
	changes := r.run.Changes
	last := changes[len(changes)-1]
	next := Change{T: t, Mode: last.Mode, Limits: maps.Clone(last.Limits), Undervolt: last.Undervolt, Fans: last.Fans, Freq: last.Freq}
	if cur != nil {
		next.Mode, next.Undervolt, next.Fans = cur.Mode, cloneUndervolt(cur.Undervolt), slices.Clone(cur.Fans)
		next.Freq = cloneFreq(cur.Freq)
	}
	if next.Limits == nil {
		next.Limits = map[string]float64{}
	}
	for _, k := range LimitKeys {
		if v, ok := lim[k]; ok {
			next.Limits[k] = v
		}
	}
	if sameState(last, next) {
		return
	}
	at := len(r.samples) - 1
	if n := len(changes); n > 1 && at == r.changeAt+1 {
		next.T = last.T
		changes[n-1] = next
		if sameState(changes[n-2], next) { // back to how it was: no change
			changes = changes[:n-1]
		}
		r.run.Changes = changes
		r.changeAt = at
		return
	}
	r.run.Changes = append(changes, next)
	r.changeAt = at
}

func sameState(a, b Change) bool {
	if a.Mode != b.Mode || !slices.Equal(a.Fans, b.Fans) || !sameUndervolt(a.Undervolt, b.Undervolt) || !sameFreq(a.Freq, b.Freq) {
		return false
	}
	for k, av := range a.Limits {
		if bv, ok := b.Limits[k]; ok && math.Abs(av-bv) > limitTolerance {
			return false
		}
	}
	return true
}

func sameFreq(a, b *cpufreq.Setting) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.Equal(*b)
}

func sameUndervolt(a, b *limits.Undervolt) bool {
	off := func(u *limits.Undervolt, all bool) int {
		if u == nil {
			return 0
		}
		p := u.CoGfx
		if all {
			p = u.CoAll
		}
		if p == nil {
			return 0
		}
		return *p
	}
	return off(a, true) == off(b, true) && off(a, false) == off(b, false)
}

// Power is PPT FAST, else SLOW, else STAPM.
func summarize(run Run, samples []Sample, elapsed float64) Summary {
	sum := Summary{
		ID: run.ID, StartedAt: run.StartedAt, DurationSec: round(elapsed, 1), Load: run.Load, Threads: run.Threads,
		Workers: run.Workers, Mode: run.Mode, Limits: maps.Clone(run.Limits), Undervolt: cloneUndervolt(run.Undervolt), Freq: cloneFreq(run.Freq),
	}
	var pSum, fSum float64
	var pN, fN int
	type acc struct {
		sum, max float64
		n        int
	}
	var fanOrder []string
	fans := map[string]*acc{}
	for _, s := range samples {
		if p := firstOf(s.FastW, s.SlowW, s.StapmW); p != nil {
			pSum += *p
			pN++
			sum.PeakPowerW = math.Max(sum.PeakPowerW, *p)
		}
		if s.TctlC != nil {
			sum.MaxTctlC = math.Max(sum.MaxTctlC, *s.TctlC)
		}
		if s.FreqMHz != nil {
			fSum += *s.FreqMHz
			fN++
		}
		for _, f := range s.Fans {
			a, ok := fans[f.ID]
			if !ok {
				a = &acc{}
				fans[f.ID] = a
				fanOrder = append(fanOrder, f.ID)
			}
			if f.RPM != nil {
				a.sum += *f.RPM
				a.max = math.Max(a.max, *f.RPM)
				a.n++
			}
		}
	}
	for _, id := range fanOrder {
		f := FanSummary{ID: id}
		if a := fans[id]; a.n > 0 {
			avg, peak := round(a.sum/float64(a.n), 0), round(a.max, 0)
			f.AvgRPM, f.MaxRPM = &avg, &peak
		}
		sum.Fans = append(sum.Fans, f)
	}
	if len(sum.Fans) > 0 {
		sum.AvgFanRPM, sum.MaxFanRPM = clonePtr(sum.Fans[0].AvgRPM), clonePtr(sum.Fans[0].MaxRPM)
	}
	if pN > 0 {
		sum.AvgPowerW = round(pSum/float64(pN), 2)
	}
	sum.PeakPowerW = round(sum.PeakPowerW, 2)
	sum.MaxTctlC = round(sum.MaxTctlC, 1)
	if fN > 0 {
		f := round(fSum/float64(fN), 0)
		sum.AvgFreqMHz = &f
	}
	sum.Changes = cloneChanges(run.Changes)
	if len(run.Changes) > 1 {
		sum.Segments = segments(run.Changes, samples, sum.DurationSec)
	}
	return sum
}

// A sample with t ≥ the change time belongs to the new segment.
func segments(changes []Change, samples []Sample, end float64) []Segment {
	out := make([]Segment, len(changes))
	for i, c := range changes {
		to := end
		if i+1 < len(changes) {
			to = changes[i+1].T
		}
		var p, tc, f, rate mean
		for _, s := range samples {
			if s.T < c.T || (i+1 < len(changes) && s.T >= to) {
				continue
			}
			p.add(firstOf(s.FastW, s.SlowW, s.StapmW))
			tc.add(s.TctlC)
			f.add(s.FreqMHz)
			rate.add(s.Rate)
		}
		out[i] = Segment{
			From: c.T, To: round(math.Max(to, c.T), 3), Mode: c.Mode, Limits: maps.Clone(c.Limits),
			AvgPowerW: p.get(2), AvgTctlC: tc.get(1), AvgFreqMHz: f.get(0), Score: rate.get(0),
		}
	}
	return out
}

type mean struct {
	sum float64
	n   int
}

func (m *mean) add(p *float64) {
	if p != nil {
		m.sum += *p
		m.n++
	}
}

func (m *mean) get(digits int) *float64 {
	if m.n == 0 {
		return nil
	}
	v := round(m.sum/float64(m.n), digits)
	return &v
}

func firstOf(ps ...*float64) *float64 {
	for _, p := range ps {
		if p != nil {
			return p
		}
	}
	return nil
}

func cloneRun(r Run) Run {
	r.Limits = maps.Clone(r.Limits)
	r.Undervolt = cloneUndervolt(r.Undervolt)
	r.Freq = cloneFreq(r.Freq)
	r.Changes = cloneChanges(r.Changes)
	return r
}

func cloneFreq(f *cpufreq.Setting) *cpufreq.Setting {
	if f == nil {
		return nil
	}
	v := f.Clone()
	return &v
}

func cloneChanges(cs []Change) []Change {
	if cs == nil {
		return nil
	}
	out := make([]Change, len(cs))
	for i, c := range cs {
		c.Limits = maps.Clone(c.Limits)
		c.Undervolt = cloneUndervolt(c.Undervolt)
		c.Fans = slices.Clone(c.Fans)
		c.Freq = cloneFreq(c.Freq)
		out[i] = c
	}
	return out
}

func cloneUndervolt(u *limits.Undervolt) *limits.Undervolt {
	if u == nil {
		return nil
	}
	v := u.Clone()
	return &v
}

func clonePtr(p *float64) *float64 {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

func round(v float64, digits int) float64 {
	p := math.Pow(10, float64(digits))
	return math.Round(v*p) / p
}

func newID() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b) // crypto/rand.Read never returns an error
	return hex.EncodeToString(b)
}
