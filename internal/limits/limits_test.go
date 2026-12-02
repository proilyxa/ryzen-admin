package limits_test

import (
	"slices"
	"testing"

	"ryzen-admin/internal/limits"
)

func TestValidateRejectsOutOfRangeWithBounds(t *testing.T) {
	b := limits.DefaultBounds()
	s := limits.Set{Values: map[string]float64{"stapm-limit": 90, "tctl-temp": 80}}

	errs := limits.Validate(s, b)

	want := []limits.FieldError{{Field: "stapm-limit", Code: "out_of_range", Min: 5, Max: 80}}
	if !slices.Equal(errs, want) {
		t.Fatalf("Validate = %+v, want %+v", errs, want)
	}
}

func TestValidateUnknownKeyAndBadPerfMode(t *testing.T) {
	s := limits.Set{Values: map[string]float64{"turbo-boost": 1}, PerfMode: "ludicrous"}

	errs := limits.Validate(s, limits.DefaultBounds())

	want := []limits.FieldError{
		{Field: "turbo-boost", Code: "unknown"},
		{Field: "perfMode", Code: "invalid"},
	}
	if !slices.Equal(errs, want) {
		t.Fatalf("Validate = %+v, want %+v", errs, want)
	}
}

func TestValidateAcceptsEdgesAndEmpty(t *testing.T) {
	s := limits.Set{Values: map[string]float64{"stapm-limit": 5, "fast-limit": 80, "vrm-current": 150}, PerfMode: "max-performance"}
	if errs := limits.Validate(s, limits.DefaultBounds()); len(errs) != 0 {
		t.Fatalf("Validate = %+v, want none", errs)
	}
	if errs := limits.Validate(limits.Set{}, limits.DefaultBounds()); len(errs) != 0 {
		t.Fatalf("empty Set: %+v", errs)
	}
}

func TestNeedsWarningAbove54W(t *testing.T) {
	s := limits.Set{Values: map[string]float64{"stapm-limit": 54, "fast-limit": 65, "slow-limit": 55, "tctl-temp": 95}}

	got := limits.NeedsWarning(s, limits.DefaultBounds())

	if want := []string{"fast-limit", "slow-limit"}; !slices.Equal(got, want) {
		t.Fatalf("NeedsWarning = %v, want %v", got, want)
	}
}

func TestBoundsValidateHardCeiling(t *testing.T) {
	b := limits.DefaultBounds()
	if errs := b.Validate(); len(errs) != 0 {
		t.Fatalf("default bounds invalid: %+v", errs)
	}

	b.Groups[limits.GroupPower] = limits.Range{Min: 5, Max: 151}
	b.Groups[limits.GroupTemp] = limits.Range{Min: 90, Max: 60}
	b.Groups[limits.GroupCurrent] = limits.Range{Min: 0, Max: 100}

	errs := b.Validate()

	want := []limits.FieldError{
		{Field: "power", Code: "out_of_range", Min: 0, Max: 150},
		{Field: "temp", Code: "invalid", Min: 90, Max: 60},
		{Field: "current", Code: "out_of_range", Min: 0, Max: 250},
	}
	if !slices.Equal(errs, want) {
		t.Fatalf("Bounds.Validate = %+v, want %+v", errs, want)
	}
}

func TestSetEmpty(t *testing.T) {
	cases := []struct {
		name string
		set  limits.Set
		want bool
	}{
		{"zero", limits.Set{}, true},
		{"empty map", limits.Set{Values: map[string]float64{}}, true},
		{"one value", limits.Set{Values: map[string]float64{"stapm-limit": 15}}, false},
		{"only perf mode", limits.Set{PerfMode: limits.PerfPowerSaving}, false},
	}
	for _, c := range cases {
		if got := c.set.Empty(); got != c.want {
			t.Errorf("%s: Empty() = %v, want %v", c.name, got, c.want)
		}
	}
}

func ptr(v int) *int { return &v }

func TestUndervoltBounds(t *testing.T) {
	b := limits.DefaultBounds()
	if r := b.Groups[limits.GroupUndervolt]; r != (limits.Range{Min: -30, Max: 0}) {
		t.Fatalf("default undervolt range = %+v", r)
	}
	if errs := b.Validate(); len(errs) != 0 {
		t.Fatalf("default bounds invalid: %+v", errs)
	}

	b.Groups[limits.GroupUndervolt] = limits.Range{Min: -50, Max: 0}
	if errs := b.Validate(); len(errs) != 0 {
		t.Fatalf("−50…0 must be allowed: %+v", errs)
	}
	for _, r := range []limits.Range{{Min: -51, Max: 0}, {Min: -30, Max: 1}} {
		b.Groups[limits.GroupUndervolt] = r
		want := []limits.FieldError{{Field: "undervolt", Code: "out_of_range", Min: -50, Max: 0}}
		if errs := b.Validate(); !slices.Equal(errs, want) {
			t.Fatalf("%+v: Validate = %+v, want %+v", r, errs, want)
		}
	}
	b.Groups[limits.GroupUndervolt] = limits.Range{Min: -10, Max: -20}
	if errs := b.Validate(); len(errs) != 1 || errs[0].Code != "invalid" {
		t.Fatalf("min > max: %+v", errs)
	}
}

func TestValidateUndervolt(t *testing.T) {
	b := limits.DefaultBounds()
	if errs := limits.ValidateUndervolt(limits.Undervolt{CoAll: ptr(-30), CoGfx: ptr(0)}, b); len(errs) != 0 {
		t.Fatalf("edges: %+v", errs)
	}
	if errs := limits.ValidateUndervolt(limits.Undervolt{CoGfx: ptr(-5)}, b); len(errs) != 0 {
		t.Fatalf("one value: %+v", errs)
	}
	errs := limits.ValidateUndervolt(limits.Undervolt{CoAll: ptr(-31), CoGfx: ptr(1)}, b)
	want := []limits.FieldError{
		{Field: "coAll", Code: "out_of_range", Min: -30, Max: 0},
		{Field: "coGfx", Code: "out_of_range", Min: -30, Max: 0},
	}
	if !slices.Equal(errs, want) {
		t.Fatalf("ValidateUndervolt = %+v, want %+v", errs, want)
	}
	if errs := limits.ValidateUndervolt(limits.Undervolt{}, b); !slices.Equal(errs, []limits.FieldError{{Field: "undervolt", Code: "empty"}}) {
		t.Fatalf("empty: %+v", errs)
	}
}

func TestUndervoltKeysAreNotManualOptions(t *testing.T) {
	if _, ok := limits.Lookup("set-coall"); ok {
		t.Fatal("set-coall must not be in Defs")
	}
	keys := []string{}
	for _, d := range limits.UndervoltDefs {
		keys = append(keys, d.Key)
	}
	if !slices.Equal(keys, []string{"set-coall", "set-cogfx"}) {
		t.Fatalf("UndervoltDefs = %v", keys)
	}
	errs := limits.Validate(limits.Set{Values: map[string]float64{"set-coall": -10}}, limits.DefaultBounds())
	if len(errs) != 1 || errs[0].Code != "unknown" {
		t.Fatalf("Validate(set-coall) = %+v", errs)
	}
}

// The cap itself is allowed; keys without a cap are untouched.
func TestCheckCaps(t *testing.T) {
	caps := map[string]float64{"tctl-temp": 85, "fast-limit": 60}
	set := limits.Set{Values: map[string]float64{"stapm-limit": 70, "fast-limit": 60, "tctl-temp": 86}}

	errs := limits.CheckCaps(set, caps)
	if len(errs) != 1 || errs[0] != (limits.FieldError{Field: "tctl-temp", Code: "above_cap", Max: 85}) {
		t.Fatalf("errs = %+v", errs)
	}
	set.Values["tctl-temp"] = 85
	if errs := limits.CheckCaps(set, caps); len(errs) != 0 {
		t.Fatalf("value equal to the cap must pass: %+v", errs)
	}
	set.Values["fast-limit"] = 61
	set.Values["tctl-temp"] = 90
	if errs := limits.CheckCaps(set, caps); len(errs) != 2 || errs[0].Field != "fast-limit" || errs[1].Field != "tctl-temp" {
		t.Fatalf("errs = %+v, want fast-limit then tctl-temp (Defs order)", errs)
	}
	if errs := limits.CheckCaps(set, nil); len(errs) != 0 {
		t.Fatalf("no caps — no errors: %+v", errs)
	}
}
