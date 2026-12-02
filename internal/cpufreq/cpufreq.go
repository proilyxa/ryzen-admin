// Package cpufreq controls max frequency, boost and profile (governor + EPP) across all
// cpufreq policies in sysfs.
package cpufreq

import (
	"errors"
	"fmt"
	"math"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"

	"ryzen-admin/internal/limits"
)

const DefaultRoot = "/sys/devices/system/cpu"

type Profile string

const (
	ProfilePerformance Profile = "performance" // the kernel holds EPP at performance itself
	ProfileBalance     Profile = "balance"     // powersave + balance_performance
	ProfileSaving      Profile = "saving"      // powersave + balance_power
	ProfileMaxSaving   Profile = "max-saving"  // powersave + power
)

var AllProfiles = []Profile{ProfilePerformance, ProfileBalance, ProfileSaving, ProfileMaxSaving}

const (
	govPerformance = "performance"
	govPowersave   = "powersave"
)

var profileEPP = map[Profile]string{
	ProfileBalance:   "balance_performance",
	ProfileSaving:    "balance_power",
	ProfileMaxSaving: "power",
}

// kernelEPPs is the EPP list amd-pstate-epp shows under powersave. Under governor
// performance the kernel lists only "performance" (amd-pstate.c,
// show_energy_performance_available_preferences), so the real list is visible only then.
var kernelEPPs = []string{"default", "performance", "balance_performance", "balance_power", "power"}

const (
	CodeOutOfRange  = limits.CodeOutOfRange
	CodeInvalid     = limits.CodeInvalid
	CodeEmpty       = limits.CodeEmpty
	CodeUnsupported = "unsupported" // not supported on this machine (boost, profile)
	CodeUnavailable = "unavailable"
)

var ErrUnavailable = errors.New("cpufreq: not available")

// The kernel may round the requested max frequency.
const ceilingToleranceKHz = 10_000

// Setting: nil / "" means leave alone. Shared by the Frequency tab, limits presets and
// benchmark events.
type Setting struct {
	MaxMHz  *float64 `json:"maxMHz,omitempty"` // MHz
	Boost   *bool    `json:"boost,omitempty"`
	Profile Profile  `json:"profile,omitempty"`
}

func (s Setting) Empty() bool { return s.MaxMHz == nil && s.Boost == nil && s.Profile == "" }

func (s Setting) Clone() Setting {
	if s.MaxMHz != nil {
		v := *s.MaxMHz
		s.MaxMHz = &v
	}
	if s.Boost != nil {
		v := *s.Boost
		s.Boost = &v
	}
	return s
}

func (s Setting) Merge(o Setting) Setting {
	out := s.Clone()
	o = o.Clone()
	if o.MaxMHz != nil {
		out.MaxMHz = o.MaxMHz
	}
	if o.Boost != nil {
		out.Boost = o.Boost
	}
	if o.Profile != "" {
		out.Profile = o.Profile
	}
	return out
}

func (s Setting) Equal(o Setting) bool {
	eqF := func(a, b *float64) bool { return (a == nil) == (b == nil) && (a == nil || math.Abs(*a-*b) < 0.5) }
	eqB := func(a, b *bool) bool { return (a == nil) == (b == nil) && (a == nil || *a == *b) }
	return s.Profile == o.Profile && eqF(s.MaxMHz, o.MaxMHz) && eqB(s.Boost, o.Boost)
}

type State struct {
	Available  bool      `json:"available"`
	Driver     string    `json:"driver,omitempty"`
	Policies   int       `json:"policies"`
	MinMHz     float64   `json:"minMHz"`     // lowest_nonlinear, else cpuinfo_min
	MaxMHz     float64   `json:"maxMHz"`     // the highest frequency with boost
	CeilingMHz float64   `json:"ceilingMHz"` // highest across policies
	CurMHz     *float64  `json:"curMHz"`     // null if unreadable
	Boost      *bool     `json:"boost"`
	Governor   string    `json:"governor"`
	EPP        string    `json:"epp"`
	Profile    Profile   `json:"profile"` // "" if governor/EPP match none of the profiles
	Profiles   []Profile `json:"profiles"`
}

func (st State) Setting() Setting {
	if !st.Available {
		return Setting{}
	}
	v := st.CeilingMHz
	out := Setting{MaxMHz: &v, Profile: st.Profile}
	if st.Boost != nil {
		b := *st.Boost
		out.Boost = &b
	}
	return out
}

// Snapshot is what resetting to defaults writes back.
type Snapshot struct {
	Policies    []PolicySnapshot `json:"policies"`
	GlobalBoost *bool            `json:"globalBoost,omitempty"` // null if there is no file
}

// An empty field means the file did not exist.
type PolicySnapshot struct {
	Name     string `json:"name"`
	MaxKHz   int64  `json:"maxKHz"`
	Boost    *bool  `json:"boost,omitempty"`
	Governor string `json:"governor,omitempty"`
	EPP      string `json:"epp,omitempty"`
}

// Setting: boost is on if on for any policy or globally; profile is the first policy's.
func (s Snapshot) Setting() Setting {
	out := Setting{}
	if len(s.Policies) == 0 {
		return out
	}
	var maxKHz int64
	var boost *bool
	for _, p := range s.Policies {
		maxKHz = max(maxKHz, p.MaxKHz)
		if p.Boost != nil {
			b := *p.Boost || (boost != nil && *boost)
			boost = &b
		}
	}
	if boost == nil && s.GlobalBoost != nil {
		b := *s.GlobalBoost
		boost = &b
	}
	mhz := khzToMHz(maxKHz)
	out.MaxMHz, out.Boost = &mhz, boost
	out.Profile = profileOf(s.Policies[0].Governor, s.Policies[0].EPP)
	return out
}

func (s Snapshot) Clone() Snapshot {
	out := Snapshot{Policies: make([]PolicySnapshot, len(s.Policies))}
	for i, p := range s.Policies {
		if p.Boost != nil {
			b := *p.Boost
			p.Boost = &b
		}
		out.Policies[i] = p
	}
	if s.GlobalBoost != nil {
		b := *s.GlobalBoost
		out.GlobalBoost = &b
	}
	return out
}

type Drift struct {
	Key     string
	Policy  string
	Want    string // "3000" | "on"/"off" | profile
	Got     string
	WantMHz float64
	GotMHz  float64
}

// Controller serializes writes so two applies never interleave.
type Controller struct {
	fs FS
	mu sync.Mutex
}

func New(fs FS) *Controller { return &Controller{fs: fs} }

// -1 / "" / nil means the file is missing.
type policy struct {
	name                      string
	minKHz, maxKHz, lowestKHz int64
	boostMaxKHz               int64 // the boosted frequency, independent of the boost setting
	scalingMaxKHz, curKHz     int64
	driver, governor, epp     string
	governors, epps           []string
	boost                     *bool
}

func (c *Controller) path(p, file string) string { return "cpufreq/" + p + "/" + file }

func (c *Controller) str(name string) (string, bool) {
	raw, err := c.fs.ReadFile(name)
	if err != nil {
		return "", false
	}
	return strings.TrimSpace(string(raw)), true
}

func (c *Controller) num(name string) int64 {
	s, ok := c.str(name)
	if !ok {
		return -1
	}
	v, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		return -1
	}
	return v
}

func (c *Controller) flag(name string) *bool {
	switch v := c.num(name); v {
	case 0, 1:
		b := v == 1
		return &b
	}
	return nil
}

func (c *Controller) policyNames() []string {
	if c.fs == nil {
		return nil
	}
	entries, err := c.fs.ReadDir("cpufreq")
	if err != nil {
		return nil
	}
	type np struct {
		n    int
		name string
	}
	var found []np
	for _, e := range entries {
		rest, ok := strings.CutPrefix(e, "policy")
		if !ok {
			continue
		}
		n, err := strconv.Atoi(rest)
		if err != nil {
			continue
		}
		if c.num(c.path(e, "scaling_max_freq")) < 0 {
			continue
		}
		found = append(found, np{n, e})
	}
	sort.Slice(found, func(i, j int) bool { return found[i].n < found[j].n })
	out := make([]string, len(found))
	for i, f := range found {
		out[i] = f.name
	}
	return out
}

func (c *Controller) readPolicy(name string) policy {
	p := policy{name: name}
	p.minKHz = c.num(c.path(name, "cpuinfo_min_freq"))
	p.maxKHz = c.num(c.path(name, "cpuinfo_max_freq"))
	p.lowestKHz = c.num(c.path(name, "amd_pstate_lowest_nonlinear_freq"))
	p.boostMaxKHz = c.num(c.path(name, "amd_pstate_max_freq"))
	p.scalingMaxKHz = c.num(c.path(name, "scaling_max_freq"))
	p.curKHz = c.num(c.path(name, "scaling_cur_freq"))
	p.driver, _ = c.str(c.path(name, "scaling_driver"))
	p.governor, _ = c.str(c.path(name, "scaling_governor"))
	p.epp, _ = c.str(c.path(name, "energy_performance_preference"))
	if s, ok := c.str(c.path(name, "scaling_available_governors")); ok {
		p.governors = strings.Fields(s)
	}
	if s, ok := c.str(c.path(name, "energy_performance_available_preferences")); ok {
		p.epps = strings.Fields(s)
	}
	p.boost = c.flag(c.path(name, "boost"))
	return p
}

func (c *Controller) globalBoost() *bool { return c.flag("cpufreq/boost") }

func (c *Controller) Read() State {
	st := State{Profiles: []Profile{}}
	names := c.policyNames()
	if len(names) == 0 {
		return st
	}
	ps := make([]policy, len(names))
	for i, n := range names {
		ps[i] = c.readPolicy(n)
	}
	p0 := ps[0]
	st.Available, st.Policies, st.Driver = true, len(ps), p0.driver
	st.Governor, st.EPP = p0.governor, p0.epp
	st.Profile = profileOf(p0.governor, p0.epp)
	st.Profiles = availableProfiles(p0)

	var minKHz, maxKHz, ceilKHz, curSum int64 = -1, -1, -1, 0
	curN := 0
	for _, p := range ps {
		lo := p.lowestKHz
		if lo <= 0 {
			lo = p.minKHz
		}
		if lo > 0 && (minKHz < 0 || lo > minKHz) {
			minKHz = lo // a max below any policy's lower bound will not stick
		}
		maxKHz = max(maxKHz, p.maxKHz, p.boostMaxKHz)
		ceilKHz = max(ceilKHz, p.scalingMaxKHz)
		if p.curKHz > 0 {
			curSum += p.curKHz
			curN++
		}
	}
	st.MinMHz, st.MaxMHz, st.CeilingMHz = khzToMHz(minKHz), khzToMHz(max(maxKHz, ceilKHz)), khzToMHz(ceilKHz)
	if curN > 0 {
		v := math.Round(float64(curSum)/float64(curN)/100) / 10
		st.CurMHz = &v
	}
	if p0.boost != nil {
		on := false
		for _, p := range ps {
			on = on || (p.boost != nil && *p.boost)
		}
		st.Boost = &on
	} else {
		st.Boost = c.globalBoost()
	}
	return st
}

func availableProfiles(p policy) []Profile {
	out := []Profile{}
	if slices.Contains(p.governors, govPerformance) || (len(p.governors) == 0 && p.governor == govPerformance) {
		out = append(out, ProfilePerformance)
	}
	if !slices.Contains(p.governors, govPowersave) || p.epp == "" {
		return out
	}
	epps := p.epps
	// sysfs may have been read under performance, which hides the real list.
	if slices.Equal(epps, []string{"performance"}) {
		epps = kernelEPPs
	}
	for _, pr := range AllProfiles[1:] {
		if slices.Contains(epps, profileEPP[pr]) {
			out = append(out, pr)
		}
	}
	return out
}

func profileOf(governor, epp string) Profile {
	if governor == govPerformance {
		return ProfilePerformance
	}
	if governor != govPowersave {
		return ""
	}
	for pr, e := range profileEPP {
		if e == epp {
			return pr
		}
	}
	return ""
}

func khzToMHz(k int64) float64 {
	if k <= 0 {
		return 0
	}
	return float64(k) / 1000
}

func mhzToKHz(m float64) int64 { return int64(math.Round(m * 1000)) }

func (c *Controller) write(name, v string) error {
	if err := c.fs.WriteFile(name, []byte(v)); err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	return nil
}

// Apply order: boost (it changes the ceiling), governor, EPP (the kernel rejects EPP under
// performance), max frequency. A failed write does not stop the rest.
func (c *Controller) Apply(set Setting) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	names := c.policyNames()
	if len(names) == 0 {
		return ErrUnavailable
	}
	var errs []error
	if set.Boost != nil {
		errs = append(errs, c.writeBoost(names, *set.Boost)...)
	}
	if set.Profile != "" {
		gov, epp := govPerformance, ""
		if set.Profile != ProfilePerformance {
			e, ok := profileEPP[set.Profile]
			if !ok {
				return fmt.Errorf("cpufreq: unknown profile %q", set.Profile)
			}
			gov, epp = govPowersave, e
		}
		for _, n := range names {
			if err := c.write(c.path(n, "scaling_governor"), gov); err != nil {
				errs = append(errs, err)
				continue
			}
			if epp != "" {
				if err := c.write(c.path(n, "energy_performance_preference"), epp); err != nil {
					errs = append(errs, err)
				}
			}
		}
	}
	if set.MaxMHz != nil {
		v := strconv.FormatInt(mhzToKHz(*set.MaxMHz), 10)
		for _, n := range names {
			if err := c.write(c.path(n, "scaling_max_freq"), v); err != nil {
				errs = append(errs, err)
			}
		}
	}
	return errors.Join(errs...)
}

// The kernel rejects per-policy boost while global boost is off.
func (c *Controller) writeBoost(names []string, on bool) []error {
	var errs []error
	v := "0"
	if on {
		v = "1"
	}
	perPolicy := c.flag(c.path(names[0], "boost")) != nil
	global := c.globalBoost()
	if global != nil && (on || !perPolicy) && *global != on {
		if err := c.write("cpufreq/boost", v); err != nil {
			errs = append(errs, err)
		}
	}
	if perPolicy {
		for _, n := range names {
			if err := c.write(c.path(n, "boost"), v); err != nil {
				errs = append(errs, err)
			}
		}
	}
	if !perPolicy && global == nil {
		errs = append(errs, errors.New("cpufreq: boost is not supported"))
	}
	return errs
}

// Check: a max above a policy's ceiling (boost off) counts as applied if the ceiling is set.
func (c *Controller) Check(set Setting) []Drift {
	out := []Drift{}
	names := c.policyNames()
	if len(names) == 0 || set.Empty() {
		return out
	}
	ps := make([]policy, len(names))
	for i, n := range names {
		ps[i] = c.readPolicy(n)
	}
	if set.MaxMHz != nil {
		want := mhzToKHz(*set.MaxMHz)
		for _, p := range ps {
			expect := want
			if p.maxKHz > 0 {
				expect = min(expect, p.maxKHz)
			}
			if p.minKHz > 0 {
				expect = max(expect, p.minKHz)
			}
			if d := p.scalingMaxKHz - expect; d > ceilingToleranceKHz || d < -ceilingToleranceKHz {
				out = append(out, Drift{
					Key: "maxMHz", Policy: p.name, WantMHz: *set.MaxMHz, GotMHz: khzToMHz(p.scalingMaxKHz),
					Want: fmtMHz(*set.MaxMHz), Got: fmtMHz(khzToMHz(p.scalingMaxKHz)),
				})
				break
			}
		}
	}
	if set.Boost != nil {
		for _, p := range ps {
			got := p.boost
			if got == nil {
				got = c.globalBoost()
			}
			if got != nil && *got != *set.Boost {
				out = append(out, Drift{Key: "boost", Policy: p.name, Want: onOff(*set.Boost), Got: onOff(*got)})
				break
			}
		}
	}
	if set.Profile != "" {
		for _, p := range ps {
			if got := profileOf(p.governor, p.epp); got != set.Profile {
				g := string(got)
				if g == "" {
					g = p.governor + "/" + p.epp
				}
				out = append(out, Drift{Key: "profile", Policy: p.name, Want: string(set.Profile), Got: g})
				break
			}
		}
	}
	return out
}

func fmtMHz(v float64) string { return strconv.FormatFloat(v, 'f', -1, 64) }

func onOff(b bool) string {
	if b {
		return "on"
	}
	return "off"
}

func (c *Controller) Snapshot() (Snapshot, error) {
	names := c.policyNames()
	if len(names) == 0 {
		return Snapshot{}, ErrUnavailable
	}
	out := Snapshot{GlobalBoost: c.globalBoost()}
	for _, n := range names {
		p := c.readPolicy(n)
		out.Policies = append(out.Policies, PolicySnapshot{Name: n, MaxKHz: p.scalingMaxKHz, Boost: p.boost, Governor: p.governor, EPP: p.epp})
	}
	return out, nil
}

// Restore follows Apply's order; policies that no longer exist are skipped.
func (c *Controller) Restore(s Snapshot) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	names := c.policyNames()
	if len(names) == 0 {
		return ErrUnavailable
	}
	var errs []error
	if g := s.GlobalBoost; g != nil && *g && c.globalBoost() != nil {
		if err := c.write("cpufreq/boost", "1"); err != nil {
			errs = append(errs, err)
		}
	}
	for _, p := range s.Policies {
		if !slices.Contains(names, p.Name) {
			continue
		}
		if p.Boost != nil {
			if err := c.write(c.path(p.Name, "boost"), boolStr(*p.Boost)); err != nil {
				errs = append(errs, err)
			}
		}
		if p.Governor != "" {
			if err := c.write(c.path(p.Name, "scaling_governor"), p.Governor); err != nil {
				errs = append(errs, err)
			} else if p.Governor != govPerformance && p.EPP != "" {
				if err := c.write(c.path(p.Name, "energy_performance_preference"), p.EPP); err != nil {
					errs = append(errs, err)
				}
			}
		}
		if p.MaxKHz > 0 {
			if err := c.write(c.path(p.Name, "scaling_max_freq"), strconv.FormatInt(p.MaxKHz, 10)); err != nil {
				errs = append(errs, err)
			}
		}
	}
	if g := s.GlobalBoost; g != nil && !*g && c.globalBoost() != nil {
		if err := c.write("cpufreq/boost", "0"); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func boolStr(b bool) string {
	if b {
		return "1"
	}
	return "0"
}

// prefix goes before field names ("freq." in a preset).
func Validate(set Setting, st State, prefix string) []limits.FieldError {
	whole := strings.TrimSuffix(prefix, ".")
	if whole == "" {
		whole = "freq"
	}
	if set.Empty() {
		return []limits.FieldError{{Field: whole, Code: CodeEmpty}}
	}
	if !st.Available {
		return []limits.FieldError{{Field: whole, Code: CodeUnavailable}}
	}
	var errs []limits.FieldError
	if m := set.MaxMHz; m != nil {
		if math.IsNaN(*m) || math.IsInf(*m, 0) || *m < st.MinMHz-0.5 || *m > st.MaxMHz+0.5 {
			errs = append(errs, limits.FieldError{Field: prefix + "maxMHz", Code: CodeOutOfRange, Min: st.MinMHz, Max: st.MaxMHz})
		}
	}
	if set.Boost != nil && st.Boost == nil {
		errs = append(errs, limits.FieldError{Field: prefix + "boost", Code: CodeUnsupported})
	}
	if set.Profile != "" {
		switch {
		case !slices.Contains(AllProfiles, set.Profile):
			errs = append(errs, limits.FieldError{Field: prefix + "profile", Code: CodeInvalid})
		case !slices.Contains(st.Profiles, set.Profile):
			errs = append(errs, limits.FieldError{Field: prefix + "profile", Code: CodeUnsupported})
		}
	}
	return errs
}
