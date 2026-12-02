package limits_test

import (
	"slices"
	"strconv"
	"testing"

	"ryzen-admin/internal/limits"
)

// 8845HS factory values read from the host before any apply.
var factory8845HS = map[string]float64{
	"stapm-limit": 45, "fast-limit": 54, "slow-limit": 45, "tctl-temp": 89.001,
	"apu-slow-limit": 45, "vrm-current": 70, "vrmsoc-current": 18, "vrmmax-current": 140, "vrmsocmax-current": 26,
	"stapm-time": 200, "slow-time": 5,
}

func f(v float64) *float64 { return &v }

func TestWarningsAboveFactoryPerKey(t *testing.T) {
	s := limits.Set{Values: map[string]float64{
		"stapm-limit":   45, // exactly the factory value is not above it
		"fast-limit":    65, // above factory 54
		"slow-limit":    50, // above factory 45 but below the global threshold 54
		"tctl-temp":     95,
		"vrm-current":   80,
		"slow-time":     10, // time is never warned about
		"apu-skin-temp": 90, // temperature without a factory value: there is no global threshold
	}}

	got := limits.Warnings(s, limits.DefaultBounds(), factory8845HS)

	want := []limits.Warning{
		{Key: "fast-limit", Factory: f(54), Threshold: 54},
		{Key: "slow-limit", Factory: f(45), Threshold: 45},
		{Key: "tctl-temp", Factory: f(89.001), Threshold: 89.001},
		{Key: "vrm-current", Factory: f(70), Threshold: 70},
	}
	if !equalWarnings(got, want) {
		t.Fatalf("Warnings = %s, want %s", fmtWarnings(got), fmtWarnings(want))
	}
}

func TestWarningsFallBackToWarnPowerWWithoutFactory(t *testing.T) {
	s := limits.Set{Values: map[string]float64{"stapm-limit": 54, "fast-limit": 65, "skin-temp-limit": 60, "vrm-current": 140, "tctl-temp": 99}}

	got := limits.Warnings(s, limits.DefaultBounds(), nil)
	want := []limits.Warning{{Key: "fast-limit", Threshold: 54}, {Key: "skin-temp-limit", Threshold: 54}}
	if !equalWarnings(got, want) {
		t.Fatalf("no factory: Warnings = %s, want %s", fmtWarnings(got), fmtWarnings(want))
	}

	// skin-temp-limit is missing from --info: the global threshold applies to it.
	got = limits.Warnings(s, limits.DefaultBounds(), factory8845HS)
	want = []limits.Warning{
		{Key: "stapm-limit", Factory: f(45), Threshold: 45},
		{Key: "fast-limit", Factory: f(54), Threshold: 54},
		{Key: "tctl-temp", Factory: f(89.001), Threshold: 89.001},
		{Key: "skin-temp-limit", Threshold: 54},
		{Key: "vrm-current", Factory: f(70), Threshold: 70},
	}
	if !equalWarnings(got, want) {
		t.Fatalf("partial factory: Warnings = %s, want %s", fmtWarnings(got), fmtWarnings(want))
	}
}

func equalWarnings(a, b []limits.Warning) bool {
	return slices.EqualFunc(a, b, func(x, y limits.Warning) bool {
		return x.Key == y.Key && x.Threshold == y.Threshold && (x.Factory == nil) == (y.Factory == nil) &&
			(x.Factory == nil || *x.Factory == *y.Factory)
	})
}

func fmtWarnings(ws []limits.Warning) string {
	out := "["
	for _, w := range ws {
		fv := "nil"
		if w.Factory != nil {
			fv = fmtFloat(*w.Factory)
		}
		out += w.Key + "(factory=" + fv + ",threshold=" + fmtFloat(w.Threshold) + ") "
	}
	return out + "]"
}

func fmtFloat(v float64) string { return strconv.FormatFloat(v, 'g', -1, 64) }
