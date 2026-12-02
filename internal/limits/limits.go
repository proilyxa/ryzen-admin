// Package limits is the catalogue of RyzenAdj options, their bounds and validation. All
// values here are in human units (W, °C, A, s, MHz); ryzenadj.Args converts them.
package limits

import (
	"math"
)

type Group string

const (
	GroupPower   Group = "power"
	GroupTemp    Group = "temp"
	GroupCurrent Group = "current"
	GroupTime    Group = "time"
	GroupFreq    Group = "freq"
	GroupRamp    Group = "ramp" // unitless

	// GroupUndervolt is a Curve Optimizer offset in steps (negative means undervolt), the only
	// group with bounds ≤ 0.
	GroupUndervolt Group = "undervolt"
)

var Groups = []Group{GroupPower, GroupTemp, GroupCurrent, GroupTime, GroupFreq, GroupRamp, GroupUndervolt}

// Def: Key is the ryzenadj option name without "--".
type Def struct {
	Key   string `json:"key"`
	Group Group  `json:"group"`
	Main  bool   `json:"main"`
}

// Defs is in UI order.
var Defs = []Def{
	{Key: "stapm-limit", Group: GroupPower, Main: true},
	{Key: "fast-limit", Group: GroupPower, Main: true},
	{Key: "slow-limit", Group: GroupPower, Main: true},
	{Key: "tctl-temp", Group: GroupTemp, Main: true},

	{Key: "slow-time", Group: GroupTime},
	{Key: "stapm-time", Group: GroupTime},
	{Key: "apu-slow-limit", Group: GroupPower},
	{Key: "skin-temp-limit", Group: GroupPower},
	{Key: "apu-skin-temp", Group: GroupTemp},
	{Key: "dgpu-skin-temp", Group: GroupTemp},
	{Key: "vrm-current", Group: GroupCurrent},
	{Key: "vrmsoc-current", Group: GroupCurrent},
	{Key: "vrmmax-current", Group: GroupCurrent},
	{Key: "vrmsocmax-current", Group: GroupCurrent},
	{Key: "psi0-current", Group: GroupCurrent},
	{Key: "psi0soc-current", Group: GroupCurrent},
	{Key: "max-socclk-frequency", Group: GroupFreq},
	{Key: "min-socclk-frequency", Group: GroupFreq},
	{Key: "max-fclk-frequency", Group: GroupFreq},
	{Key: "min-fclk-frequency", Group: GroupFreq},
	{Key: "max-vcn", Group: GroupFreq},
	{Key: "min-vcn", Group: GroupFreq},
	{Key: "max-lclk", Group: GroupFreq},
	{Key: "min-lclk", Group: GroupFreq},
	{Key: "max-gfxclk", Group: GroupFreq},
	{Key: "min-gfxclk", Group: GroupFreq},
	{Key: "prochot-deassertion-ramp", Group: GroupRamp},
}

const (
	KeyCoAll = "set-coall"
	KeyCoGfx = "set-cogfx"
)

// UndervoltDefs are kept out of Defs: they never enter manual input or limits presets and
// have their own validation and crash-loop protection.
var UndervoltDefs = []Def{
	{Key: KeyCoAll, Group: GroupUndervolt},
	{Key: KeyCoGfx, Group: GroupUndervolt},
}

// Undervolt offsets are in steps; nil means do not set.
type Undervolt struct {
	CoAll *int `json:"coAll"`
	CoGfx *int `json:"coGfx"`
}

func (u Undervolt) Clone() Undervolt {
	return Undervolt{CoAll: cloneInt(u.CoAll), CoGfx: cloneInt(u.CoGfx)}
}

func (u Undervolt) Empty() bool { return u.CoAll == nil && u.CoGfx == nil }

func (u Undervolt) Equal(o Undervolt) bool { return eqInt(u.CoAll, o.CoAll) && eqInt(u.CoGfx, o.CoGfx) }

func (u Undervolt) Values() map[string]float64 {
	m := map[string]float64{}
	if u.CoAll != nil {
		m[KeyCoAll] = float64(*u.CoAll)
	}
	if u.CoGfx != nil {
		m[KeyCoGfx] = float64(*u.CoGfx)
	}
	return m
}

func cloneInt(p *int) *int {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

func eqInt(a, b *int) bool { return (a == nil) == (b == nil) && (a == nil || *a == *b) }

// ValidateUndervolt reports Field "undervolt", Code "empty" when no offset is set.
func ValidateUndervolt(u Undervolt, b Bounds) []FieldError {
	if u.Empty() {
		return []FieldError{{Field: "undervolt", Code: CodeEmpty}}
	}
	r := b.Groups[GroupUndervolt]
	var errs []FieldError
	for _, f := range []struct {
		name string
		v    *int
	}{{"coAll", u.CoAll}, {"coGfx", u.CoGfx}} {
		if f.v != nil && (float64(*f.v) < r.Min || float64(*f.v) > r.Max) {
			errs = append(errs, FieldError{Field: f.name, Code: CodeOutOfRange, Min: r.Min, Max: r.Max})
		}
	}
	return errs
}

func Lookup(key string) (Def, bool) {
	for _, d := range Defs {
		if d.Key == key {
			return d, true
		}
	}
	return Def{}, false
}

// PerfMode is a ryzenadj flag without a value.
type PerfMode string

const (
	PerfNone        PerfMode = ""
	PerfPowerSaving PerfMode = "power-saving"
	PerfMaxPerf     PerfMode = "max-performance"
)

// Set: a key missing from Values means leave it alone.
type Set struct {
	Values   map[string]float64 `json:"values"`
	PerfMode PerfMode           `json:"perfMode"`
}

// Values is never nil in the copy.
func (s Set) Clone() Set {
	out := Set{Values: make(map[string]float64, len(s.Values)), PerfMode: s.PerfMode}
	for k, v := range s.Values {
		out.Values[k] = v
	}
	return out
}

func (s Set) Empty() bool { return len(s.Values) == 0 && s.PerfMode == PerfNone }

// Range is inclusive.
type Range struct {
	Min float64 `json:"min"`
	Max float64 `json:"max"`
}

type Bounds struct {
	Groups     map[Group]Range `json:"groups"`
	WarnPowerW float64         `json:"warnPowerW"`
}

func DefaultBounds() Bounds {
	return Bounds{
		Groups: map[Group]Range{
			GroupPower:   {Min: 5, Max: 80},
			GroupTemp:    {Min: 50, Max: 100},
			GroupCurrent: {Min: 1, Max: 150},
			GroupTime:    {Min: 1, Max: 1000},
			GroupFreq:    {Min: 100, Max: 4000},
			GroupRamp:    {Min: 1, Max: 1000},

			GroupUndervolt: {Min: -30, Max: 0},
		},
		WarnPowerW: 54,
	}
}

var HardCeiling = map[Group]float64{
	GroupPower:   150,
	GroupTemp:    105,
	GroupCurrent: 250,
	GroupTime:    10000,
	GroupFreq:    6000,
	GroupRamp:    10000,

	GroupUndervolt: 0,
}

var HardFloor = map[Group]float64{
	GroupUndervolt: -50,
}

const (
	CodeUnknown    = "unknown"
	CodeOutOfRange = "out_of_range"
	CodeInvalid    = "invalid"
	CodeEmpty      = "empty"     // field "manual" or "set"
	CodeAboveCap   = "above_cap" // Max is the cap
)

// FieldError: the frontend renders the text from Code.
type FieldError struct {
	Field string  `json:"field"`
	Code  string  `json:"code"`
	Min   float64 `json:"min"`
	Max   float64 `json:"max"`
}

// Validate checks the bounds themselves; Field is the group name or "warnPowerW".
func (b Bounds) Validate() []FieldError {
	var errs []FieldError
	for _, g := range Groups {
		ceil := HardCeiling[g]
		floor, signed := HardFloor[g]
		r, ok := b.Groups[g]
		tooLow := r.Min <= 0
		if signed {
			tooLow = r.Min < floor
		}
		switch {
		case !ok || isBad(r.Min) || isBad(r.Max):
			errs = append(errs, FieldError{Field: string(g), Code: CodeInvalid, Min: floor, Max: ceil})
		case tooLow || r.Max > ceil:
			errs = append(errs, FieldError{Field: string(g), Code: CodeOutOfRange, Min: floor, Max: ceil})
		case r.Min >= r.Max:
			errs = append(errs, FieldError{Field: string(g), Code: CodeInvalid, Min: r.Min, Max: r.Max})
		}
	}
	for g := range b.Groups {
		if _, known := HardCeiling[g]; !known {
			errs = append(errs, FieldError{Field: string(g), Code: CodeUnknown})
		}
	}
	if isBad(b.WarnPowerW) || b.WarnPowerW <= 0 || b.WarnPowerW > HardCeiling[GroupPower] {
		errs = append(errs, FieldError{Field: "warnPowerW", Code: CodeOutOfRange, Min: 0, Max: HardCeiling[GroupPower]})
	}
	return errs
}

// Validate returns errors in Defs order.
func Validate(s Set, b Bounds) []FieldError {
	var errs []FieldError
	for k := range s.Values {
		if _, ok := Lookup(k); !ok {
			errs = append(errs, FieldError{Field: k, Code: CodeUnknown})
		}
	}
	for _, d := range Defs {
		v, ok := s.Values[d.Key]
		if !ok {
			continue
		}
		r := b.Groups[d.Group]
		if isBad(v) || v < r.Min || v > r.Max {
			errs = append(errs, FieldError{Field: d.Key, Code: CodeOutOfRange, Min: r.Min, Max: r.Max})
		}
	}
	switch s.PerfMode {
	case PerfNone, PerfPowerSaving, PerfMaxPerf:
	default:
		errs = append(errs, FieldError{Field: "perfMode", Code: CodeInvalid})
	}
	return errs
}

// CheckCaps: Max is the cap. Errors are in Defs order.
func CheckCaps(s Set, caps map[string]float64) []FieldError {
	var errs []FieldError
	for _, d := range Defs {
		v, ok := s.Values[d.Key]
		c, capped := caps[d.Key]
		if ok && capped && v > c {
			errs = append(errs, FieldError{Field: d.Key, Code: CodeAboveCap, Max: c})
		}
	}
	return errs
}

func NeedsWarning(s Set, b Bounds) []string {
	var keys []string
	for _, d := range Defs {
		if d.Group != GroupPower {
			continue
		}
		if v, ok := s.Values[d.Key]; ok && v > b.WarnPowerW {
			keys = append(keys, d.Key)
		}
	}
	return keys
}

func isBad(v float64) bool { return math.IsNaN(v) || math.IsInf(v, 0) }

// Warning: Factory nil means this key's factory value is unknown and Threshold is the
// global WarnPowerW.
type Warning struct {
	Key       string   `json:"key"`
	Factory   *float64 `json:"factory,omitempty"`
	Threshold float64  `json:"threshold"`
}

// --info prints 45.000 or 89.001; an input of "89" must not count as above 89.001.
const factoryEpsilon = 0.01

var warnGroups = map[Group]bool{GroupPower: true, GroupCurrent: true, GroupTemp: true}

// Warnings: above factory for power, current and temperature keys with a known factory
// value; where it is unknown, only power above WarnPowerW.
func Warnings(s Set, b Bounds, factory map[string]float64) []Warning {
	var out []Warning
	for _, d := range Defs {
		v, ok := s.Values[d.Key]
		if !ok || !warnGroups[d.Group] {
			continue
		}
		if fv, known := factory[d.Key]; known {
			if v > fv+factoryEpsilon {
				out = append(out, Warning{Key: d.Key, Factory: &fv, Threshold: fv})
			}
			continue
		}
		if d.Group == GroupPower && v > b.WarnPowerW {
			out = append(out, Warning{Key: d.Key, Threshold: b.WarnPowerW})
		}
	}
	return out
}
