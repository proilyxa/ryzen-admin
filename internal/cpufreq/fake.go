package cpufreq

import (
	"errors"
	"io/fs"
	"math"
	"math/rand/v2"
	"strconv"
	"strings"
	"sync"
)

// Values from the real host (8845HS, amd-pstate-epp active).
const (
	fakePolicies   = 16
	fakeMinKHz     = 419421
	fakeMaxKHz     = 5137904
	fakeNominalKHz = 3800000
	fakeLowestKHz  = 1100980
)

// errBusy mimics the kernel's EBUSY for EPP writes under governor performance.
var errBusy = errors.New("device or resource busy")

// NewFake reproduces the kernel behaviour that matters for write order: EPP is fixed under
// performance, boost off lowers the ceiling, per-policy boost needs global boost.
func NewFake() FS {
	f := &fake{global: true}
	for range fakePolicies {
		f.policies = append(f.policies, fakePolicy{maxKHz: fakeMaxKHz, boost: true, governor: govPerformance, epp: "performance", cachedEPP: "balance_performance"})
	}
	return f
}

type fakePolicy struct {
	maxKHz    int64
	boost     bool
	governor  string
	epp       string
	cachedEPP string // EPP restored when switching to powersave
}

type fake struct {
	mu       sync.Mutex
	global   bool
	policies []fakePolicy
}

func (f *fake) policy(name string) (int, string, bool) {
	rest, ok := strings.CutPrefix(name, "cpufreq/policy")
	if !ok {
		return 0, "", false
	}
	num, file, ok := strings.Cut(rest, "/")
	if !ok {
		return 0, "", false
	}
	i, err := strconv.Atoi(num)
	if err != nil || i < 0 || i >= len(f.policies) {
		return 0, "", false
	}
	return i, file, true
}

func (p fakePolicy) cpuMax() int64 {
	if p.boost {
		return fakeMaxKHz
	}
	return fakeNominalKHz
}

func (f *fake) ReadFile(name string) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	v, ok := f.read(name)
	if !ok {
		return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrNotExist}
	}
	return []byte(v + "\n"), nil
}

func (f *fake) read(name string) (string, bool) {
	switch name {
	case "cpufreq/boost":
		return boolStr(f.global), true
	case "amd_pstate/status":
		return "active", true
	}
	i, file, ok := f.policy(name)
	if !ok {
		return "", false
	}
	p := f.policies[i]
	itoa := func(v int64) string { return strconv.FormatInt(v, 10) }
	switch file {
	case "cpuinfo_min_freq", "scaling_min_freq":
		return itoa(fakeMinKHz), true
	case "cpuinfo_max_freq":
		return itoa(p.cpuMax()), true
	case "amd_pstate_max_freq":
		return itoa(fakeMaxKHz), true
	case "amd_pstate_lowest_nonlinear_freq":
		return itoa(fakeLowestKHz), true
	case "scaling_max_freq":
		return itoa(min(p.maxKHz, p.cpuMax())), true
	case "scaling_cur_freq":
		return itoa(fakeCur(p)), true
	case "scaling_driver":
		return "amd-pstate-epp", true
	case "scaling_governor":
		return p.governor, true
	case "scaling_available_governors":
		return "performance powersave", true
	case "energy_performance_preference":
		return p.epp, true
	case "energy_performance_available_preferences":
		if p.governor == govPerformance {
			return "performance", true
		}
		return strings.Join(kernelEPPs, " "), true
	case "boost":
		return boolStr(p.boost), true
	}
	return "", false
}

func fakeCur(p fakePolicy) int64 {
	ceil := float64(min(p.maxKHz, p.cpuMax()))
	k := 0.93
	switch profileOf(p.governor, p.epp) {
	case ProfileBalance:
		k = 0.82
	case ProfileSaving:
		k = 0.6
	case ProfileMaxSaving:
		k = 0.4
	}
	v := ceil * (k - 0.05*rand.Float64())
	return int64(math.Max(v, fakeMinKHz))
}

func (f *fake) WriteFile(name string, data []byte) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	v := strings.TrimSpace(string(data))
	inval := &fs.PathError{Op: "write", Path: name, Err: fs.ErrInvalid}
	if name == "cpufreq/boost" {
		switch v {
		case "0", "1":
			f.global = v == "1"
			for i := range f.policies {
				f.policies[i].boost = f.global
			}
			return nil
		}
		return inval
	}
	i, file, ok := f.policy(name)
	if !ok {
		return &fs.PathError{Op: "open", Path: name, Err: fs.ErrNotExist}
	}
	p := &f.policies[i]
	switch file {
	case "scaling_max_freq":
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil || n <= 0 {
			return inval
		}
		p.maxKHz = max(n, fakeMinKHz)
	case "scaling_governor":
		switch v {
		case govPerformance:
			if p.governor != govPerformance {
				p.cachedEPP = p.epp
			}
			p.governor, p.epp = v, "performance"
		case govPowersave:
			if p.governor == govPerformance {
				p.epp = p.cachedEPP
			}
			p.governor = v
		default:
			return inval
		}
	case "energy_performance_preference":
		if p.governor == govPerformance && v != "performance" {
			return &fs.PathError{Op: "write", Path: name, Err: errBusy}
		}
		valid := false
		for _, e := range kernelEPPs {
			valid = valid || e == v
		}
		if !valid {
			return inval
		}
		p.epp = v
	case "boost":
		switch {
		case v != "0" && v != "1":
			return inval
		case !f.global:
			return inval
		}
		p.boost = v == "1"
	default:
		return &fs.PathError{Op: "write", Path: name, Err: fs.ErrPermission}
	}
	return nil
}

func (f *fake) ReadDir(name string) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if name != "cpufreq" {
		return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrNotExist}
	}
	out := []string{"boost"}
	for i := range f.policies {
		out = append(out, "policy"+strconv.Itoa(i))
	}
	return out, nil
}
