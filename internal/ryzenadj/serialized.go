package ryzenadj

import (
	"context"
	"sync"
	"time"

	"ryzen-admin/internal/limits"
)

type serialized struct {
	inner Adjuster
	ttl   time.Duration

	mu        sync.Mutex
	cached    Info
	cachedErr error
	cachedAt  time.Time
	valid     bool
}

// NewSerialized runs all calls under one mutex and caches Info for infoTTL; Apply
// invalidates the cache.
func NewSerialized(a Adjuster, infoTTL time.Duration) Adjuster {
	return &serialized{inner: a, ttl: infoTTL}
}

func (s *serialized) isFake() bool { return IsFake(s.inner) }

func (s *serialized) Info(ctx context.Context) (Info, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.valid || time.Since(s.cachedAt) >= s.ttl {
		s.cached, s.cachedErr = s.inner.Info(ctx)
		s.cachedAt, s.valid = time.Now(), true
	}
	return cloneInfo(s.cached), s.cachedErr
}

func (s *serialized) Apply(ctx context.Context, set limits.Set) (ApplyResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.valid = false
	return s.inner.Apply(ctx, set)
}

func cloneInfo(in Info) Info {
	out := in
	if in.Limits != nil {
		out.Limits = make(map[string]float64, len(in.Limits))
		for k, v := range in.Limits {
			out.Limits[k] = v
		}
	}
	cp := func(p *float64) *float64 {
		if p == nil {
			return nil
		}
		v := *p
		return &v
	}
	out.Live = Live{StapmW: cp(in.Live.StapmW), FastW: cp(in.Live.FastW), SlowW: cp(in.Live.SlowW), TctlC: cp(in.Live.TctlC)}
	return out
}

func (s *serialized) SetLoad(on bool) {
	if ls, ok := s.inner.(LoadSimulator); ok {
		ls.SetLoad(on)
	}
}
