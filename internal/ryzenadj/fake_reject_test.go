package ryzenadj_test

import (
	"context"
	"testing"

	"ryzen-admin/internal/limits"
	"ryzen-admin/internal/ryzenadj"
)

// RYZENADJ_FAKE_REJECT makes the fake refuse these options like ryzenadj does and apply
// the rest.
func TestFakeRejectsKeysFromEnv(t *testing.T) {
	t.Setenv("RYZENADJ_FAKE_REJECT", "vrmsoc-current, apu-skin-temp")
	a := ryzenadj.NewFake()
	ctx := context.Background()
	before, _ := a.Info(ctx)

	res, err := a.Apply(ctx, limits.Set{Values: map[string]float64{"vrmsoc-current": 20, "apu-skin-temp": 45, "stapm-limit": 25}})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Failed) != 2 || res.Failed["vrmsoc-current"] == "" || res.Failed["apu-skin-temp"] == "" {
		t.Fatalf("failed = %v, want both rejected keys", res.Failed)
	}
	after, _ := a.Info(ctx)
	if after.Limits["vrmsoc-current"] != before.Limits["vrmsoc-current"] || after.Limits["apu-skin-temp"] != before.Limits["apu-skin-temp"] {
		t.Fatalf("rejected values changed: %v", after.Limits)
	}
	if after.Limits["stapm-limit"] != 25 {
		t.Fatalf("stapm-limit = %v, want 25", after.Limits["stapm-limit"])
	}
}

func TestFakeAcceptsEverythingWithoutEnv(t *testing.T) {
	t.Setenv("RYZENADJ_FAKE_REJECT", "")
	res, err := ryzenadj.NewFake().Apply(context.Background(), limits.Set{Values: map[string]float64{"vrmsoc-current": 20}})
	if err != nil || len(res.Failed) != 0 {
		t.Fatalf("apply = %v %v", res.Failed, err)
	}
}
