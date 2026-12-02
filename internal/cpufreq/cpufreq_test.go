package cpufreq_test

import (
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"ryzen-admin/internal/cpufreq"
)

// tree is a read-only fixture from the real host: amd-pstate-epp active, 16 policies,
// governor performance.
type tree struct {
	root     string
	policies int
	// perPolicyBoost: policyN/boost exists only on kernel ≥ 6.11.
	perPolicyBoost bool
	globalBoost    bool
}

func hostTree(t *testing.T) tree {
	t.Helper()
	tr := tree{root: t.TempDir(), policies: 16, perPolicyBoost: true, globalBoost: true}
	tr.write(t)
	return tr
}

func (tr tree) write(t *testing.T) {
	t.Helper()
	put := func(rel, v string) {
		p := filepath.Join(tr.root, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(v+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for i := range tr.policies {
		d := "cpufreq/policy" + strconv.Itoa(i) + "/"
		put(d+"cpuinfo_min_freq", "419421")
		put(d+"cpuinfo_max_freq", "5137904")
		put(d+"amd_pstate_lowest_nonlinear_freq", "1100980")
		put(d+"scaling_min_freq", "419421")
		put(d+"scaling_max_freq", "5137904")
		put(d+"scaling_cur_freq", strconv.Itoa(3000000+i*1000))
		put(d+"scaling_driver", "amd-pstate-epp")
		put(d+"scaling_governor", "performance")
		put(d+"scaling_available_governors", "performance powersave")
		put(d+"energy_performance_preference", "performance")
		put(d+"energy_performance_available_preferences", "performance")
		if tr.perPolicyBoost {
			put(d+"boost", "1")
		}
	}
	if tr.globalBoost {
		put("cpufreq/boost", "1")
	}
	put("amd_pstate/status", "active")
}

func (tr tree) get(t *testing.T, rel string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(tr.root, rel))
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(raw))
}

func (tr tree) set(t *testing.T, rel, v string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(tr.root, rel), []byte(v+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

func (tr tree) each(t *testing.T, name string) string {
	t.Helper()
	first := tr.get(t, "cpufreq/policy0/"+name)
	for i := 1; i < tr.policies; i++ {
		if v := tr.get(t, "cpufreq/policy"+strconv.Itoa(i)+"/"+name); v != first {
			t.Fatalf("policy%d/%s = %q, policy0 = %q", i, name, v, first)
		}
	}
	return first
}

func ptr[T any](v T) *T { return &v }

func TestReadHostTree(t *testing.T) {
	tr := hostTree(t)
	c := cpufreq.New(cpufreq.DirFS(tr.root))

	st := c.Read()

	if !st.Available || st.Policies != 16 || st.Driver != "amd-pstate-epp" {
		t.Fatalf("state = %+v, want available amd-pstate-epp with 16 policies", st)
	}
	if st.MinMHz != 1100.98 || st.MaxMHz != 5137.904 || st.CeilingMHz != 5137.904 {
		t.Fatalf("range %v–%v, ceiling %v; want 1100.98–5137.904, ceiling 5137.904", st.MinMHz, st.MaxMHz, st.CeilingMHz)
	}
	if st.Boost == nil || !*st.Boost || st.Profile != cpufreq.ProfilePerformance || st.Governor != "performance" {
		t.Fatalf("boost %v, profile %q, governor %q", st.Boost, st.Profile, st.Governor)
	}
	// Under performance the kernel lists only the performance EPP; power-saving profiles must
	// still be offered.
	want := []cpufreq.Profile{cpufreq.ProfilePerformance, cpufreq.ProfileBalance, cpufreq.ProfileSaving, cpufreq.ProfileMaxSaving}
	if !slices.Equal(st.Profiles, want) {
		t.Fatalf("profiles = %v, want %v", st.Profiles, want)
	}
	// Average frequency: 3000…3015 MHz → 3007.5.
	if st.CurMHz == nil || *st.CurMHz != 3007.5 {
		t.Fatalf("curMHz = %v, want 3007.5", st.CurMHz)
	}
}

func TestReadUnavailableWithoutDriver(t *testing.T) {
	c := cpufreq.New(cpufreq.DirFS(t.TempDir()))
	if st := c.Read(); st.Available || st.Profiles == nil || len(st.Profiles) != 0 {
		t.Fatalf("state = %+v, want available=false and no profiles", st)
	}
}

func TestReadFallbacks(t *testing.T) {
	tr := hostTree(t)
	for i := range tr.policies {
		d := filepath.Join(tr.root, "cpufreq", "policy"+strconv.Itoa(i))
		_ = os.Remove(filepath.Join(d, "amd_pstate_lowest_nonlinear_freq"))
		tr.set(t, "cpufreq/policy"+strconv.Itoa(i)+"/scaling_available_governors", "performance")
	}
	st := cpufreq.New(cpufreq.DirFS(tr.root)).Read()
	if st.MinMHz != 419.421 {
		t.Fatalf("minMHz = %v, want 419.421", st.MinMHz)
	}
	if !slices.Equal(st.Profiles, []cpufreq.Profile{cpufreq.ProfilePerformance}) {
		t.Fatalf("profiles = %v, want only performance", st.Profiles)
	}
}

func TestApplyWritesEveryPolicy(t *testing.T) {
	tr := hostTree(t)
	c := cpufreq.New(cpufreq.DirFS(tr.root))

	if err := c.Apply(cpufreq.Setting{MaxMHz: ptr(3000.0), Boost: ptr(false), Profile: cpufreq.ProfileBalance}); err != nil {
		t.Fatal(err)
	}

	if v := tr.each(t, "scaling_max_freq"); v != "3000000" {
		t.Fatalf("scaling_max_freq = %s, want 3000000", v)
	}
	if v := tr.each(t, "boost"); v != "0" {
		t.Fatalf("boost = %s, want 0", v)
	}
	if v := tr.each(t, "scaling_governor"); v != "powersave" {
		t.Fatalf("governor = %s, want powersave", v)
	}
	if v := tr.each(t, "energy_performance_preference"); v != "balance_performance" {
		t.Fatalf("epp = %s, want balance_performance", v)
	}

	if err := c.Apply(cpufreq.Setting{Profile: cpufreq.ProfileMaxSaving}); err != nil {
		t.Fatal(err)
	}
	if v := tr.each(t, "energy_performance_preference"); v != "power" {
		t.Fatalf("epp = %s, want power", v)
	}
	if v := tr.each(t, "scaling_max_freq"); v != "3000000" {
		t.Fatalf("scaling_max_freq = %s, want untouched 3000000", v)
	}
}

// Global boost first: without it the kernel rejects per-policy boost.
func TestApplyBoostGlobalAndPerPolicy(t *testing.T) {
	tr := hostTree(t)
	tr.set(t, "cpufreq/boost", "0")
	for i := range tr.policies {
		tr.set(t, "cpufreq/policy"+strconv.Itoa(i)+"/boost", "0")
	}
	c := cpufreq.New(cpufreq.DirFS(tr.root))
	if err := c.Apply(cpufreq.Setting{Boost: ptr(true)}); err != nil {
		t.Fatal(err)
	}
	if tr.get(t, "cpufreq/boost") != "1" || tr.each(t, "boost") != "1" {
		t.Fatalf("global boost %s, policy boost %s; want 1 and 1", tr.get(t, "cpufreq/boost"), tr.each(t, "boost"))
	}
}

func TestBoostGlobalOnly(t *testing.T) {
	tr := tree{root: t.TempDir(), policies: 4, globalBoost: true}
	tr.write(t)
	c := cpufreq.New(cpufreq.DirFS(tr.root))
	if st := c.Read(); st.Boost == nil || !*st.Boost {
		t.Fatalf("boost = %v, want on from cpufreq/boost", st.Boost)
	}
	if err := c.Apply(cpufreq.Setting{Boost: ptr(false)}); err != nil {
		t.Fatal(err)
	}
	if v := tr.get(t, "cpufreq/boost"); v != "0" {
		t.Fatalf("cpufreq/boost = %s, want 0", v)
	}
}

func TestNoBoost(t *testing.T) {
	tr := tree{root: t.TempDir(), policies: 2}
	tr.write(t)
	c := cpufreq.New(cpufreq.DirFS(tr.root))
	st := c.Read()
	if st.Boost != nil {
		t.Fatalf("boost = %v, want null", *st.Boost)
	}
	errs := cpufreq.Validate(cpufreq.Setting{Boost: ptr(true)}, st, "")
	if len(errs) != 1 || errs[0].Field != "boost" || errs[0].Code != cpufreq.CodeUnsupported {
		t.Fatalf("errors = %+v, want boost unsupported", errs)
	}
}

func TestSnapshotRestore(t *testing.T) {
	tr := hostTree(t)
	tr.set(t, "cpufreq/policy3/scaling_max_freq", "4000000") // policies may differ
	c := cpufreq.New(cpufreq.DirFS(tr.root))
	snap, err := c.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	if len(snap.Policies) != 16 || snap.Policies[3].MaxKHz != 4000000 || snap.GlobalBoost == nil || !*snap.GlobalBoost {
		t.Fatalf("snapshot = %+v", snap)
	}
	if err := c.Apply(cpufreq.Setting{MaxMHz: ptr(2000.0), Boost: ptr(false), Profile: cpufreq.ProfileSaving}); err != nil {
		t.Fatal(err)
	}

	if err := c.Restore(snap); err != nil {
		t.Fatal(err)
	}

	if v := tr.get(t, "cpufreq/policy3/scaling_max_freq"); v != "4000000" {
		t.Fatalf("policy3 max = %s, want 4000000", v)
	}
	if v := tr.get(t, "cpufreq/policy0/scaling_max_freq"); v != "5137904" {
		t.Fatalf("policy0 max = %s, want 5137904", v)
	}
	if tr.each(t, "boost") != "1" || tr.each(t, "scaling_governor") != "performance" {
		t.Fatalf("boost %s governor %s, want 1 performance", tr.each(t, "boost"), tr.each(t, "scaling_governor"))
	}
	sum := snap.Setting()
	if sum.MaxMHz == nil || *sum.MaxMHz != 5137.904 || sum.Boost == nil || !*sum.Boost || sum.Profile != cpufreq.ProfilePerformance {
		t.Fatalf("snapshot setting = %+v", sum)
	}
}

func TestCheckFindsDrift(t *testing.T) {
	tr := hostTree(t)
	c := cpufreq.New(cpufreq.DirFS(tr.root))
	set := cpufreq.Setting{MaxMHz: ptr(3000.0), Boost: ptr(true), Profile: cpufreq.ProfileBalance}
	if err := c.Apply(set); err != nil {
		t.Fatal(err)
	}
	if d := c.Check(set); len(d) != 0 {
		t.Fatalf("drift right after apply = %+v", d)
	}
	tr.set(t, "cpufreq/policy5/scaling_max_freq", "5137904")
	tr.set(t, "cpufreq/policy7/scaling_governor", "performance")

	d := c.Check(set)

	keys := []string{}
	for _, x := range d {
		keys = append(keys, x.Key)
	}
	if !slices.Equal(keys, []string{"maxMHz", "profile"}) {
		t.Fatalf("drift = %+v, want maxMHz and profile", d)
	}
	if d[0].WantMHz != 3000 || d[0].GotMHz != 5137.904 {
		t.Fatalf("maxMHz drift = %+v", d[0])
	}
}

// With boost off the CPU cannot exceed nominal, so a higher max counts as applied.
func TestCheckCeilingAboveBoostlessMax(t *testing.T) {
	tr := hostTree(t)
	for i := range tr.policies {
		p := "cpufreq/policy" + strconv.Itoa(i) + "/"
		tr.set(t, p+"boost", "0")
		tr.set(t, p+"cpuinfo_max_freq", "3800000")
		tr.set(t, p+"scaling_max_freq", "3800000")
	}
	c := cpufreq.New(cpufreq.DirFS(tr.root))
	if d := c.Check(cpufreq.Setting{MaxMHz: ptr(5137.904), Boost: ptr(false)}); len(d) != 0 {
		t.Fatalf("drift = %+v, want none", d)
	}
}

func TestValidate(t *testing.T) {
	tr := hostTree(t)
	st := cpufreq.New(cpufreq.DirFS(tr.root)).Read()
	cases := []struct {
		set   cpufreq.Setting
		field string
		code  string
	}{
		{cpufreq.Setting{MaxMHz: ptr(1000.0)}, "freq.maxMHz", cpufreq.CodeOutOfRange},
		{cpufreq.Setting{MaxMHz: ptr(6000.0)}, "freq.maxMHz", cpufreq.CodeOutOfRange},
		{cpufreq.Setting{Profile: "turbo"}, "freq.profile", cpufreq.CodeInvalid},
		{cpufreq.Setting{}, "freq", cpufreq.CodeEmpty},
	}
	for _, tc := range cases {
		errs := cpufreq.Validate(tc.set, st, "freq.")
		if len(errs) != 1 || errs[0].Field != tc.field || errs[0].Code != tc.code {
			t.Errorf("Validate(%+v) = %+v, want %s %s", tc.set, errs, tc.field, tc.code)
		}
	}
	if errs := cpufreq.Validate(cpufreq.Setting{MaxMHz: ptr(1100.98), Profile: cpufreq.ProfileMaxSaving}, st, ""); len(errs) != 0 {
		t.Fatalf("valid setting: %+v", errs)
	}
	if errs := cpufreq.Validate(cpufreq.Setting{Boost: ptr(true)}, cpufreq.State{}, ""); len(errs) != 1 || errs[0].Code != cpufreq.CodeUnavailable {
		t.Fatalf("unavailable: %+v", errs)
	}
}

// The fake rejects EPP under performance like the kernel, so the write order (governor,
// then EPP) is checked against it.
func TestFakeBehavesLikeHost(t *testing.T) {
	c := cpufreq.New(cpufreq.NewFake())
	st := c.Read()
	if !st.Available || st.Policies != 16 || st.MaxMHz != 5137.904 || st.MinMHz != 1100.98 || st.Profile != cpufreq.ProfilePerformance {
		t.Fatalf("fake state = %+v", st)
	}
	if err := c.Apply(cpufreq.Setting{MaxMHz: ptr(3000.0), Boost: ptr(false), Profile: cpufreq.ProfileSaving}); err != nil {
		t.Fatal(err)
	}
	st = c.Read()
	if st.Profile != cpufreq.ProfileSaving || st.Boost == nil || *st.Boost || st.CeilingMHz != 3000 {
		t.Fatalf("after apply = %+v", st)
	}
	if st.CurMHz == nil || *st.CurMHz > 3000 {
		t.Fatalf("curMHz = %v, want ≤ ceiling", st.CurMHz)
	}
	if d := c.Check(cpufreq.Setting{MaxMHz: ptr(3000.0), Boost: ptr(false), Profile: cpufreq.ProfileSaving}); len(d) != 0 {
		t.Fatalf("drift = %+v", d)
	}
	fs := cpufreq.NewFake()
	if err := fs.WriteFile("cpufreq/policy0/energy_performance_preference", []byte("power")); err == nil {
		t.Fatal("fake accepted EPP under performance governor")
	}
}
