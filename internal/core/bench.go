package core

import (
	"context"
	"errors"
	"slices"
	"time"

	"ryzen-admin/internal/bench"
	"ryzen-admin/internal/cpufreq"
	"ryzen-admin/internal/fan"
	"ryzen-admin/internal/limits"
	"ryzen-admin/internal/store"
)

type Option func(*options)

type options struct {
	bench      bench.Options
	bootGrace  time.Duration
	bootIDPath string
	fanDevs    []fan.Device
	fan        fan.Options
	freq       *cpufreq.Controller
}

func WithBench(o bench.Options) Option {
	return func(dst *options) { dst.bench = o }
}

func WithBootGrace(d time.Duration) Option {
	return func(dst *options) { dst.bootGrace = d }
}

func WithBootIDPath(path string) Option {
	return func(dst *options) { dst.bootIDPath = path }
}

type BenchState struct {
	bench.Snapshot
	History []bench.Summary `json:"history"` // ≤20, newest first
}

func (s *Service) BenchStart(ctx context.Context, req bench.Request) (bench.Run, error) {
	return s.startBench(ctx, req, s.inEffect())
}

// Does not take uvMu: an undervolt test run is started while holding it.
func (s *Service) startBench(ctx context.Context, req bench.Request, uv *limits.Undervolt) (bench.Run, error) {
	st := s.st.Get()
	meta := bench.StartMeta{Mode: modeName(st.Active), Limits: map[string]float64{}, StopTempC: float64(st.Settings.BenchStopTempC), Undervolt: uv, Fans: s.benchFanModes(st), Freq: s.freqNow()}
	// Actual values from --info; the desired ones if unreadable.
	if info, err := s.adj.Info(ctx); err == nil {
		for _, k := range bench.LimitKeys {
			if v, ok := info.Limits[k]; ok {
				meta.Limits[k] = v
			}
		}
	} else if d, ok := desiredOf(st); ok {
		for _, k := range bench.LimitKeys {
			if v, ok := d.Values[k]; ok {
				meta.Limits[k] = v
			}
		}
	}
	run, err := s.bench.Start(ctx, req, meta)
	var ve *bench.ValidationError
	if errors.As(err, &ve) {
		return bench.Run{}, &ValidationError{Fields: ve.Fields}
	}
	return run, err
}

// Takes uvMu, so it must only be called from the run loop.
func (s *Service) benchCurrent() bench.Current {
	st := s.st.Get()
	return bench.Current{Mode: modeName(st.Active), Undervolt: s.inEffect(), Fans: s.benchFanModes(st), Freq: s.freqNow()}
}

func (s *Service) benchFanModes(st store.State) []bench.FanMode {
	var out []bench.FanMode
	for _, u := range s.fans {
		a := fanChannel(st, u.id()).Active
		out = append(out, bench.FanMode{ID: u.id(), Mode: string(a.Mode), PresetID: a.PresetID})
	}
	return out
}

func (s *Service) BenchStop() { _ = s.bench.Stop() }

// With no runs since start, the summary is the latest one from history.
func (s *Service) BenchSnapshot(since int) BenchState {
	out := BenchState{Snapshot: s.bench.Snapshot(since), History: s.st.Get().BenchHistory}
	if out.Summary == nil && len(out.History) > 0 {
		last := out.History[0].Clone()
		out.Summary = &last
	}
	return out
}

// BenchClearHistory clears seen and older summaries; runs that finished after seen (the
// client has not seen them yet) remain. "" clears everything.
func (s *Service) BenchClearHistory(seen string) error {
	keep := map[string]bool{}
	err := s.st.Update(func(st *store.State) error {
		kept := []bench.Summary{}
		if seen != "" {
			i := slices.IndexFunc(st.BenchHistory, func(b bench.Summary) bool { return b.ID == seen })
			if i < 0 {
				i = len(st.BenchHistory)
			}
			kept = slices.Clone(st.BenchHistory[:i])
		}
		for _, b := range kept {
			keep[b.ID] = true
		}
		st.BenchHistory = kept
		return nil
	})
	if err != nil {
		return err
	}
	s.bench.ForgetSummaryUnless(keep)
	return nil
}

func (s *Service) recordBench(sum bench.Summary) {
	err := s.st.Update(func(st *store.State) error {
		st.BenchHistory = slices.Insert(st.BenchHistory, 0, sum)
		if len(st.BenchHistory) > store.BenchHistoryMax {
			st.BenchHistory = st.BenchHistory[:store.BenchHistoryMax]
		}
		return nil
	})
	if err != nil {
		s.log.Error("bench: save history", "err", err)
	}
	s.finishUndervolt(sum)
}

func modeName(a store.Active) string {
	if a.Kind == store.KindPreset {
		return a.PresetID
	}
	return a.Kind
}
