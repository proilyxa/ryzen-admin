// Package ryzenadj is the only place that knows the ryzenadj binary.
package ryzenadj

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"ryzen-admin/internal/limits"
)

type Info struct {
	Family, Version string
	// in W / °C / A / s, keyed like limits.Def (the Parameter column)
	Limits map[string]float64
	Live   Live
}

// nil means absent from the output
type Live struct {
	StapmW *float64 `json:"stapmW"`
	FastW  *float64 `json:"fastW"`
	SlowW  *float64 `json:"slowW"`
	TctlC  *float64 `json:"tctlC"`
}

// ApplyResult maps refused options to the ryzenadj line.
type ApplyResult struct {
	Failed map[string]string `json:"failed"`
}

type Adjuster interface {
	Info(ctx context.Context) (Info, error)
	Apply(ctx context.Context, s limits.Set) (ApplyResult, error)
}

// LoadSimulator lets the demo's live readings follow the benchmark load.
type LoadSimulator interface{ SetLoad(on bool) }

type faker interface{ isFake() bool }

func IsFake(a Adjuster) bool {
	f, ok := a.(faker)
	return ok && f.isFake()
}

// ErrNoTable: no recognized limit, usually no access to /dev/mem, even with exit code 0.
var ErrNoTable = errors.New("ryzenadj --info: no limits in output")

// ParseInfo is lenient: it reads `| Name | Value | Parameter |` rows and skips nan and
// unknown ones.
func ParseInfo(out string) (Info, error) {
	info := Info{Limits: map[string]float64{}}
	for line := range strings.Lines(out) {
		line = strings.TrimSpace(line)
		if k, v, ok := strings.Cut(line, ":"); ok && !strings.HasPrefix(line, "|") {
			switch strings.TrimSpace(k) {
			case "CPU Family":
				info.Family = strings.TrimSpace(v)
			case "Version":
				info.Version = strings.TrimSpace(v)
			}
			continue
		}
		if !strings.HasPrefix(line, "|") {
			continue
		}
		cells := strings.Split(strings.Trim(line, "|"), "|")
		if len(cells) < 2 {
			continue
		}
		name := strings.TrimSpace(cells[0])
		value, err := strconv.ParseFloat(strings.TrimSpace(cells[1]), 64)
		if err != nil || math.IsNaN(value) || math.IsInf(value, 0) {
			continue
		}
		if len(cells) >= 3 {
			if param := strings.TrimSpace(cells[2]); param != "" {
				if _, ok := limits.Lookup(param); ok {
					info.Limits[param] = value
				}
			}
		}
		v := value
		switch strings.ToUpper(name) {
		case "STAPM VALUE":
			info.Live.StapmW = &v
		case "PPT VALUE FAST":
			info.Live.FastW = &v
		case "PPT VALUE SLOW":
			info.Live.SlowW = &v
		case "THM VALUE CORE":
			info.Live.TctlC = &v
		}
	}
	if len(info.Limits) == 0 {
		return Info{}, fmt.Errorf("%w: %s", ErrNoTable, truncate(out))
	}
	return info, nil
}

// Args converts power and current to mW and mA (the only place that does); Curve
// Optimizer offsets go last, encoded with EncodeCurveOffset.
func Args(s limits.Set) []string {
	var args []string
	for _, d := range limits.Defs {
		v, ok := s.Values[d.Key]
		if !ok {
			continue
		}
		if d.Group == limits.GroupPower || d.Group == limits.GroupCurrent {
			v *= 1000
		}
		args = append(args, "--"+d.Key+"="+strconv.FormatInt(int64(math.Round(v)), 10))
	}
	switch s.PerfMode {
	case limits.PerfPowerSaving:
		args = append(args, "--power-saving")
	case limits.PerfMaxPerf:
		args = append(args, "--max-performance")
	}
	for _, d := range limits.UndervoltDefs {
		if v, ok := s.Values[d.Key]; ok {
			args = append(args, "--"+d.Key+"="+strconv.FormatUint(uint64(EncodeCurveOffset(int(math.Round(v)))), 10))
		}
	}
	return args
}

// EncodeCurveOffset: ryzenadj parses the value as uint32 (OPT_U32, main.c v0.19.0) and
// passes it to the SMU as is, but the SMU expects a negative offset as a 20-bit
// complement: 0x100000 + n for n < 0. Passing "-21" directly yields 4294967275, which is
// wrong. Same formula as Universal x86 Tuning Utility:
// https://github.com/JamesCJ60/Universal-x86-Tuning-Utility/blob/master/Universal%20x86%20Tuning%20Utility/Services/PresetCommandBuilder.cs
// and https://github.com/FlyGoat/RyzenAdj/issues/296.
func EncodeCurveOffset(n int) uint32 {
	if n < 0 {
		return uint32(0x100000 + n)
	}
	return uint32(n)
}

// ResolvePath: env → next to the service binary → PATH → "ryzenadj".
func ResolvePath(env string) string {
	if env != "" {
		return env
	}
	if exe, err := os.Executable(); err == nil {
		p := filepath.Join(filepath.Dir(exe), "ryzenadj")
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p
		}
	}
	if p, err := exec.LookPath("ryzenadj"); err == nil {
		return p
	}
	return "ryzenadj"
}

const maxErrText = 500

func truncate(s string) string {
	s = strings.TrimSpace(s)
	if r := []rune(s); len(r) > maxErrText {
		return string(r[:maxErrText])
	}
	return s
}
