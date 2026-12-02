// Package fan drives CPU fans through hwmon. All hwmon writes go through this package.
//
// IT8613E trap: manual pwmN and the auto-curve start pwmN_auto_start are one register, so
// BIOS mode writes the whole curve snapshot first and only then pwmN_enable=2.
package fan

import (
	"errors"
	"fmt"
	"math"
	"slices"
	"time"

	"ryzen-admin/internal/limits"
)

type Mode string

const (
	ModeBIOS  Mode = "bios"
	ModeChip  Mode = "chip"
	ModeCurve Mode = "curve" // run by the service, not the chip
	ModeFixed Mode = "fixed"
)

const (
	SourceTctl  = "tctl"
	SourceChip1 = "chip1"
	SourceChip2 = "chip2"
	SourceChip3 = "chip3"
)

var Sources = []string{SourceTctl, SourceChip1, SourceChip2, SourceChip3}

// No minimum speed or emergency threshold: modes run exactly as set. Safety is handing
// back to the chip on sensor failure and on stop, plus the CPU's own Tctl throttling.
const (
	CurvePointsMin = 2
	CurvePointsMax = 16
	TempMaxC       = 100.0
	ChipStartMax   = 255
	ChipSlopeMax   = 127
	HysteresisC    = 2.0 // custom curve: speed drops only after the temperature falls this much
	FailLimit      = 3   // consecutive temperature read failures before handing back to the chip

	DefaultInterval = 2 * time.Second
	DefaultTau      = 5 * time.Second // smoothing time constant (EMA)
)

const (
	CodeNotAscending = "not_ascending" // also used when the curve's speed falls

	ReasonTempUnavailable = "temp_unavailable"
	ReasonWriteFailed     = "write_failed"
)

var (
	ErrNotFound    = errors.New("fan: no hwmon with fanN_input and pwmN")
	ErrNoChipCurve = errors.New("fan: chip has no auto curve attributes")
)

type Point struct {
	TempC float64 `json:"tempC"`
	Pct   float64 `json:"pct"`
}

// ChipCurve: the chip ramps from Start (PWM 0–255) at the first point by Slope
// (pwmN_auto_slope units) to full speed at the third.
type ChipCurve struct {
	Start  int        `json:"start"`
	Slope  int        `json:"slope"`
	Points [3]float64 `json:"points"`
}

type Config struct {
	Mode     Mode       `json:"mode"`
	Chip     *ChipCurve `json:"chip,omitempty"`
	Curve    []Point    `json:"curve,omitempty"`
	Source   string     `json:"source,omitempty"` // empty means tctl
	FixedPct *float64   `json:"fixedPct,omitempty"`
}

func (c Config) Clone() Config {
	if c.Chip != nil {
		v := *c.Chip
		c.Chip = &v
	}
	if c.Curve != nil {
		c.Curve = slices.Clone(c.Curve)
	}
	if c.FixedPct != nil {
		v := *c.FixedPct
		c.FixedPct = &v
	}
	return c
}

func (c Config) Normalize() Config {
	out := Config{Mode: c.Mode}
	c = c.Clone()
	switch c.Mode {
	case ModeChip:
		out.Chip = c.Chip
	case ModeCurve:
		out.Curve, out.Source = c.Curve, c.Source
		if out.Source == "" {
			out.Source = SourceTctl
		}
	case ModeFixed:
		out.FixedPct = c.FixedPct
	}
	return out
}

func (c Config) TempSource() string {
	if c.Mode == ModeCurve && ValidSource(c.Source) {
		return c.Source
	}
	return SourceTctl
}

// AutoCurve: it87 "newer autopwm" registers; temperatures in °C.
type AutoCurve struct {
	Start        int     `json:"start"` // pwmN_auto_start (same register as manual pwmN)
	Slope        int     `json:"slope"`
	Point1TempC  float64 `json:"point1TempC"`
	Point1HystC  float64 `json:"point1HystC"` // pwmN_auto_point1_temp_hyst (absolute)
	Point2TempC  float64 `json:"point2TempC"`
	Point3TempC  float64 `json:"point3TempC"`
	ChannelsTemp int     `json:"channelsTemp"`
}

// Snapshot is the BIOS auto-curve, read before the service first writes to the channel and
// never overwritten.
type Snapshot struct {
	AutoCurve
	Chip    string `json:"chip"`
	Channel int    `json:"channel"`
	// "" in older snapshots
	Device string    `json:"device,omitempty"`
	At     time.Time `json:"at"`
}

type Fallback struct {
	Reason string    `json:"reason"`
	Since  time.Time `json:"since"`
}

// Status: core fills Name, Mode and PresetID.
type Status struct {
	Available bool      `json:"available"`
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Chip      string    `json:"chip"`
	Channel   int       `json:"channel"`
	Connected bool      `json:"connected"`
	RPM       *float64  `json:"rpm"`
	Pct       *float64  `json:"pct"`    // null while the chip drives the fan: it does not report duty
	MaxRPM    *float64  `json:"maxRpm"` // at 100 % duty; null until known
	Mode      Mode      `json:"mode"`
	PresetID  string    `json:"presetId"`
	TempC     *float64  `json:"tempC"`
	Source    string    `json:"source"`
	Fallback  *Fallback `json:"fallback,omitempty"`
}

func ValidSource(s string) bool { return slices.Contains(Sources, s) }

// RaiseFalling makes a curve non-decreasing by raising points (the safe side); for curves
// saved before that check existed.
func RaiseFalling(curve []Point) []Point {
	out := slices.Clone(curve)
	for i := 1; i < len(out); i++ {
		if out[i].Pct < out[i-1].Pct {
			out[i].Pct = out[i-1].Pct
		}
	}
	return out
}

func ValidateConfig(c Config) []limits.FieldError {
	var errs []limits.FieldError
	rng := func(field string, v, lo, hi float64) {
		if math.IsNaN(v) || v < lo || v > hi {
			errs = append(errs, limits.FieldError{Field: field, Code: limits.CodeOutOfRange, Min: lo, Max: hi})
		}
	}
	switch c.Mode {
	case ModeBIOS:
	case ModeChip:
		if c.Chip == nil {
			return []limits.FieldError{{Field: "chip", Code: limits.CodeEmpty}}
		}
		rng("chip.start", float64(c.Chip.Start), 0, ChipStartMax)
		rng("chip.slope", float64(c.Chip.Slope), 0, ChipSlopeMax)
		for i, t := range c.Chip.Points {
			rng(fmt.Sprintf("chip.points.%d", i), t, 0, TempMaxC)
			if i > 0 && !(t > c.Chip.Points[i-1]) {
				errs = append(errs, limits.FieldError{Field: fmt.Sprintf("chip.points.%d", i), Code: CodeNotAscending})
			}
		}
	case ModeCurve:
		if n := len(c.Curve); n < CurvePointsMin || n > CurvePointsMax {
			return []limits.FieldError{{Field: "curve", Code: limits.CodeInvalid, Min: CurvePointsMin, Max: CurvePointsMax}}
		}
		if c.Source != "" && !ValidSource(c.Source) {
			errs = append(errs, limits.FieldError{Field: "source", Code: limits.CodeInvalid})
		}
		for i, p := range c.Curve {
			rng(fmt.Sprintf("curve.%d.tempC", i), p.TempC, 0, TempMaxC)
			rng(fmt.Sprintf("curve.%d.pct", i), p.Pct, 0, 100)
			if i > 0 && !(p.TempC > c.Curve[i-1].TempC) {
				errs = append(errs, limits.FieldError{Field: fmt.Sprintf("curve.%d.tempC", i), Code: CodeNotAscending})
			}
			if i > 0 && p.Pct < c.Curve[i-1].Pct {
				errs = append(errs, limits.FieldError{Field: fmt.Sprintf("curve.%d.pct", i), Code: CodeNotAscending})
			}
		}
	case ModeFixed:
		if c.FixedPct == nil {
			return []limits.FieldError{{Field: "fixedPct", Code: limits.CodeEmpty}}
		}
		rng("fixedPct", *c.FixedPct, 0, 100)
	default:
		return []limits.FieldError{{Field: "mode", Code: limits.CodeInvalid}}
	}
	return errs
}

func Interpolate(curve []Point, tempC float64) float64 {
	if len(curve) == 0 {
		return 100
	}
	if tempC <= curve[0].TempC {
		return curve[0].Pct
	}
	for i := 1; i < len(curve); i++ {
		a, b := curve[i-1], curve[i]
		if tempC <= b.TempC {
			return a.Pct + (b.Pct-a.Pct)*(tempC-a.TempC)/(b.TempC-a.TempC)
		}
	}
	return curve[len(curve)-1].Pct
}

func pctToPWM(pct float64) int {
	return int(math.Round(math.Max(0, math.Min(100, pct)) * 255 / 100))
}

func pwmToPct(pwm int) float64 { return math.Round(float64(pwm) * 100 / 255) }
