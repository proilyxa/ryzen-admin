package ryzenadj

import (
	"context"
	"math"
	"math/rand/v2"
	"os"
	"strings"
	"sync"
	"time"

	"ryzen-admin/internal/limits"
)

type fake struct {
	mu     sync.Mutex
	limits map[string]float64
	coAll  float64 // absent from --info, but cools the CPU under load
	start  time.Time
	now    func() time.Time
	reject map[string]bool

	// level moves smoothly to 1 under load and to 0 without
	loaded  bool
	level   float64
	levelAt time.Time
}

// °C cooler under load per negative offset step
const coTempPerStep = 0.3

// As on 8845HS: ryzenadj accepts --tctl-temp=90 and above without refusal, but THM LIMIT
// CORE stays at 89.001.
const fakeTctlCeiling = 89.001

const loadTau = 3 * time.Second

// FakeRejectEnv lists keys the demo refuses like real ryzenadj, to show the "firmware does
// not accept" banner without hardware, e.g. RYZENADJ_FAKE_REJECT=vrmsoc-current.
const FakeRejectEnv = "RYZENADJ_FAKE_REJECT"

// NewFake starts at 35/45/35 W, 95 °C; the fake firmware clips Tctl above 89 °C.
func NewFake() Adjuster {
	reject := map[string]bool{}
	for _, k := range strings.Split(os.Getenv(FakeRejectEnv), ",") {
		if k = strings.TrimSpace(k); k != "" {
			reject[k] = true
		}
	}
	return &fake{
		start:  time.Now(),
		now:    time.Now,
		reject: reject,
		limits: map[string]float64{
			"stapm-limit": 35, "fast-limit": 45, "slow-limit": 35, "tctl-temp": 95,
			"stapm-time": 200, "slow-time": 5, "apu-slow-limit": 54,
			"vrm-current": 80, "vrmsoc-current": 15, "vrmmax-current": 120, "vrmsocmax-current": 20,
			"apu-skin-temp": 50,
		},
	}
}

func (f *fake) isFake() bool { return true }

func (f *fake) Info(ctx context.Context) (Info, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	info := Info{Family: "Hawk Point", Version: "v0.19.0 (demo)", Limits: make(map[string]float64, len(f.limits))}
	for k, v := range f.limits {
		info.Limits[k] = v
	}
	// Idle load "breathes" between 30 and 70 % of the limit; benchmark load approaches it.
	now := f.now()
	level := f.advance(now)
	t := now.Sub(f.start).Seconds()
	breath := 0.5 + 0.2*math.Sin(t/7)
	toward := func(idle float64) float64 { return idle + (0.97-idle)*level }
	below := func(limit, share float64) *float64 {
		noise := 0.03 * (1 - level)
		v := limit * math.Min(0.95+0.04*level, share+noise*rand.Float64())
		v = math.Round(v*1000) / 1000
		return &v
	}
	info.Live = Live{
		StapmW: below(f.limits["stapm-limit"], toward(breath*0.9)),
		FastW:  below(f.limits["fast-limit"], toward(breath)),
		SlowW:  below(f.limits["slow-limit"], toward(breath*0.92)),
		TctlC:  below(f.limits["tctl-temp"], toward(0.45+0.2*breath)),
	}
	if f.coAll < 0 && info.Live.TctlC != nil {
		v := math.Round((*info.Live.TctlC+coTempPerStep*f.coAll*level)*1000) / 1000
		info.Live.TctlC = &v
	}
	return info, nil
}

func (f *fake) Apply(ctx context.Context, s limits.Set) (ApplyResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	failed := map[string]string{}
	for k, v := range s.Values {
		if f.reject[k] {
			failed[k] = "set_" + strings.ReplaceAll(k, "-", "_") + " is rejected by SMU (demo)"
			continue
		}
		switch k {
		case limits.KeyCoAll:
			f.coAll = v
		case limits.KeyCoGfx: // the demo iGPU does not heat up: accept and forget
		case "tctl-temp":
			f.limits[k] = math.Min(v, fakeTctlCeiling)
		default:
			f.limits[k] = v
		}
	}
	return ApplyResult{Failed: failed}, nil
}

func (f *fake) SetLoad(on bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.advance(f.now())
	f.loaded = on
}

// advance must be called under f.mu.
func (f *fake) advance(now time.Time) float64 {
	if !f.levelAt.IsZero() {
		target := 0.0
		if f.loaded {
			target = 1
		}
		dt := now.Sub(f.levelAt)
		if dt > 0 {
			f.level += (target - f.level) * (1 - math.Exp(-float64(dt)/float64(loadTau)))
		}
	}
	f.levelAt = now
	return f.level
}
