package fan

import (
	"fmt"
	"math"
	"math/rand/v2"
	"sync"
)

const fakeRPMPerPct = 30

// fake emulates IT8613E for the demo, including the shared manual/auto-start register;
// chip temperatures are derived from the fake ryzenadj Tctl.
type fake struct {
	temp func() (float64, bool)
	ch   int
	dead bool // header without a fan: RPM is always 0

	mu     sync.Mutex
	enable int
	auto   AutoCurve
}

func NewFake(temp func() (float64, bool)) Device { return newFake(temp, 2, false) }

// NewFakes mirrors AOOSTAR MACO: it8613:2 is the CPU fan, it8613:3 a header without a fan.
func NewFakes(temp func() (float64, bool)) []Device {
	return []Device{newFake(temp, 2, false), newFake(temp, 3, true)}
}

func newFake(temp func() (float64, bool), ch int, dead bool) *fake {
	return &fake{temp: temp, ch: ch, dead: dead, enable: 2, auto: AutoCurve{
		Start: 30, Slope: 24, Point1TempC: 30, Point1HystC: 29, Point2TempC: 40, Point3TempC: 85, ChannelsTemp: 3,
	}}
}

func (f *fake) ID() string   { return fmt.Sprintf("it8613:%d", f.ch) }
func (f *fake) Chip() string { return "it8613" }
func (f *fake) Channel() int { return f.ch }
func (f *fake) Path() string { return "" }

func (f *fake) Read() (Reading, error) {
	tctl, ok := f.temp() // outside the mutex: the fake ryzenadj
	if !ok {
		tctl = 45
	}
	temps := map[string]float64{
		"chip1": math.Round(tctl - 8),
		"chip2": 38,
		"chip3": math.Round(tctl - 4),
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	duty := f.auto.Start
	if f.enable == 2 {
		duty = autoPWM(f.auto, temps["chip3"])
	}
	rpm := 0.0
	if duty > 0 && !f.dead {
		rpm = math.Round(float64(duty) * 100 / 255 * fakeRPMPerPct * (1 + 0.03*(rand.Float64()-0.5)))
	}
	// Like IT8613E: in auto, pwmN returns the curve start, not the actual duty.
	return Reading{RPM: rpm, PWM: f.auto.Start, Enable: f.enable, Temps: temps}, nil
}

// autoPWM: stopped below point 1, then start plus slope (1/8 PWM per °C), full from point 3.
func autoPWM(a AutoCurve, t float64) int {
	switch {
	case t < a.Point1TempC:
		return 0
	case t >= a.Point3TempC:
		return 255
	}
	return min(255, int(math.Round(float64(a.Start)+float64(a.Slope)/8*(t-a.Point1TempC))))
}

func (f *fake) ReadAuto() (AutoCurve, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.auto, nil
}

func (f *fake) WriteAuto(a AutoCurve) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.auto, f.enable = a, 2
	return nil
}

func (f *fake) SetAuto() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.enable = 2
	return nil
}

func (f *fake) SetManual(pwm int) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.enable, f.auto.Start = 1, max(0, min(255, pwm))
	return nil
}
