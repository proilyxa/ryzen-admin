package ryzenadj

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"

	"ryzen-admin/internal/limits"
)

const callTimeout = 10 * time.Second

type cli struct{ path string }

// NewCLI limits every call to 10 s.
func NewCLI(path string) Adjuster { return &cli{path: path} }

func (c *cli) run(ctx context.Context, args ...string) (stdout, stderr string, err error) {
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	var out, errb bytes.Buffer
	cmd := exec.CommandContext(ctx, c.path, args...)
	cmd.Stdout, cmd.Stderr = &out, &errb
	err = cmd.Run()
	if err != nil && ctx.Err() != nil {
		err = fmt.Errorf("%w: %w", ctx.Err(), err) // a timeout or cancellation, not a ryzenadj answer
	}
	return out.String(), errb.String(), err
}

// at most 500 characters, stderr preferred
func callError(err error, stdout, stderr string) error {
	text := strings.TrimSpace(stderr)
	if text == "" {
		text = strings.TrimSpace(stdout)
	}
	var exitErr *exec.ExitError
	if text == "" || !errors.As(err, &exitErr) {
		if text == "" {
			text = err.Error()
		} else {
			text = err.Error() + ": " + text
		}
	}
	return fmt.Errorf("ryzenadj: %s", truncate(text))
}

func (c *cli) Info(ctx context.Context) (Info, error) {
	stdout, stderr, err := c.run(ctx, "--info")
	if err != nil {
		return Info{}, callError(err, stdout, stderr)
	}
	info, perr := ParseInfo(stdout)
	if errors.Is(perr, ErrNoTable) {
		// Exit code 0 without a table: the cause is often in stderr (no access to /dev/mem).
		return Info{}, fmt.Errorf("%w: %s", ErrNoTable, truncate(strings.TrimSpace(stdout)+"\n"+strings.TrimSpace(stderr)))
	}
	return info, perr
}

func (c *cli) Apply(ctx context.Context, s limits.Set) (ApplyResult, error) {
	res := ApplyResult{Failed: map[string]string{}}
	args := Args(s)
	if len(args) == 0 {
		return res, nil
	}
	stdout, stderr, err := c.run(ctx, args...)
	for line := range strings.Lines(stdout + "\n" + stderr) {
		line = strings.TrimSpace(line)
		if name, ok := refusedName(line); ok {
			key, text := failedKey(name), truncate(line)
			if prev, seen := res.Failed[key]; seen && key == UnknownFailure {
				text = prev + "\n" + text
			}
			res.Failed[key] = text
		}
	}
	// A non-zero exit with per-line refusals is how ryzenadj reports them; the other options
	// are already applied. A timeout is always a general error.
	var exitErr *exec.ExitError
	interrupted := errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled)
	if err != nil && (len(res.Failed) == 0 || !errors.As(err, &exitErr) || interrupted) {
		return ApplyResult{}, callError(err, stdout, stderr)
	}
	return res, nil
}

// ryzenadj v0.19.0 refusal lines (main.c, _do_adjust and _do_enable):
//
//	set_<arg> is not supported on this family
//	set_<arg> is not supported on this SMU
//	set_<arg> is rejected by SMU
//	Failed to set<arg>            — no space, other errors
//
// <arg> is the variable name from main.c. "Failed to set <arg> …" with a space is accepted too.
var refusalSuffixes = []string{
	" is not supported on this family",
	" is not supported on this SMU",
	" is rejected by SMU",
}

func refusedName(line string) (string, bool) {
	if rest, ok := strings.CutPrefix(line, "set_"); ok {
		for _, suf := range refusalSuffixes {
			if name, ok := strings.CutSuffix(rest, suf); ok && name != "" && !strings.ContainsAny(name, " \t") {
				return name, true
			}
		}
		return "", false
	}
	const failed = "failed to set"
	if len(line) < len(failed) || !strings.EqualFold(line[:len(failed)], failed) {
		return "", false
	}
	fields := strings.Fields(line[len(failed):])
	if len(fields) == 0 {
		return "", true
	}
	return fields[0], true
}

// cNames are main.c variable names that are not the option key with "_" for "-".
var cNames = map[string][]string{
	"max-socclk-frequency": {"max_socclk_freq"},
	"min-socclk-frequency": {"min_socclk_freq"},
	"max-fclk-frequency":   {"max_fclk_freq"},
	"min-fclk-frequency":   {"min_fclk_freq"},
	"max-gfxclk":           {"max_gfxclk_freq"},
	"min-gfxclk":           {"min_gfxclk_freq"},
	"apu-skin-temp":        {"apu_skin_temp_limit"},
	"dgpu-skin-temp":       {"dgpu_skin_temp_limit"},
	"skin-temp-limit":      {"skin_temp_power_limit"},
	"perfMode":             {"power_saving", "max_performance"},
	limits.KeyCoAll:        {"coall"},
	limits.KeyCoGfx:        {"cogfx"},
}

const UnknownFailure = "unknown"

var cNameToKey = func() map[string]string {
	m := map[string]string{}
	for _, d := range limits.Defs {
		m[strings.ReplaceAll(d.Key, "-", "_")] = d.Key
	}
	for key, aliases := range cNames {
		for _, a := range aliases {
			m[a] = key
		}
	}
	return m
}()

func failedKey(name string) string {
	name = strings.ToLower(strings.TrimSpace(name))
	if key, ok := cNameToKey[strings.ReplaceAll(name, "-", "_")]; ok {
		return key
	}
	return UnknownFailure
}
