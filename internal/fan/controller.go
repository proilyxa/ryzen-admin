package fan

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"runtime/debug"
	"sync"
	"time"
)

type Options struct {
	Interval time.Duration
	Tau      time.Duration
	Now      func() time.Time
	Tctl     func(ctx context.Context) (float64, error)
	Log      *slog.Logger
	// OnMaxRPM and OnSeen report values to persist in state.
	OnMaxRPM func(rpm float64)
	OnSeen   func()
}

var errNoTctl = errors.New("fan: Tctl source not configured")

// ErrStopped: once the fan is back with the chip, a late request during shutdown must not
// restore a manual speed.
var ErrStopped = errors.New("fan: control stopped")

const stopAttempts = 3

// Controller runs the selected mode on one channel. Until Apply is called the channel is
// never touched, not even on stop. If handing back to the chip fails (pwmN_enable does not
// become 2), the fan goes to full speed and every pass retries: on IT8613E the speed is
// already the curve start (≈12 %). Panics in a pass also hand the fan back to the chip.
type Controller struct {
	dev  Device
	opts Options

	mu       sync.Mutex
	cfg      Config
	bios     *Snapshot
	ema      float64
	emaAt    time.Time
	hasEMA   bool
	applied  float64 // after hysteresis: the speed is computed from it
	fails    int
	fallback *Fallback
	tempC    *float64
	touched  bool // on stop the channel is handed back only if set
	seen     bool
	// chipPending: the hand-back failed; each pass retries until pwmN_enable is 2.
	chipPending bool
	// chipUnverified: the hand-back was written but not read back; the first successful Read
	// verifies it.
	chipUnverified bool
	stopped        bool    // Run has exited: modes are no longer written
	maxRPM         float64 // at 100 % duty; 0 if unknown
}

func NewController(dev Device, opts Options) *Controller {
	if opts.Interval <= 0 {
		opts.Interval = DefaultInterval
	}
	if opts.Tau <= 0 {
		opts.Tau = DefaultTau
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.Tctl == nil {
		opts.Tctl = func(context.Context) (float64, error) { return 0, errNoTctl }
	}
	if opts.Log == nil {
		opts.Log = slog.Default()
	}
	return &Controller{dev: dev, opts: opts, cfg: Config{Mode: ModeBIOS}}
}

func (c *Controller) Connected() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.seen
}

func (c *Controller) SetSeen(seen bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.seen = c.seen || seen
}

func (c *Controller) SetBIOS(s *Snapshot) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if s == nil {
		c.bios = nil
		return
	}
	v := *s
	c.bios = &v
}

// Apply returns ErrStopped without writing once the loop has stopped.
func (c *Controller) Apply(ctx context.Context, cfg Config) (err error) {
	defer func() {
		if r := recover(); r != nil {
			c.recoverPanic(r)
			err = fmt.Errorf("fan: internal error: %v", r)
		}
	}()
	mode, err := c.applyMode(cfg)
	if err != nil || (mode != ModeCurve && mode != ModeFixed) {
		return err
	}
	c.Tick(ctx)
	if fb := c.statusFields().Fallback; fb != nil && fb.Reason == ReasonWriteFailed {
		return errors.New("fan: hwmon refused the speed")
	}
	return nil
}

func (c *Controller) applyMode(cfg Config) (Mode, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.stopped {
		return "", ErrStopped
	}
	c.cfg = cfg.Normalize()
	c.touched = true
	c.hasEMA, c.fails, c.fallback, c.chipPending, c.chipUnverified = false, 0, nil, false, false
	switch c.cfg.Mode {
	case ModeBIOS:
		return c.cfg.Mode, c.restoreLocked()
	case ModeChip:
		return c.cfg.Mode, c.writeChipLocked()
	}
	return c.cfg.Mode, nil
}

// writeChipLocked takes point-1 hysteresis and the temperature channel from BIOS. If the
// curve cannot be built, the fan goes back via the BIOS snapshot rather than staying at the
// previous manual speed.
func (c *Controller) writeChipLocked() error {
	base := AutoCurve{}
	if c.bios != nil {
		base = c.bios.AutoCurve
	} else {
		cur, err := c.dev.ReadAuto()
		if err != nil {
			c.opts.Log.Error("fan: chip curve unavailable, fan handed to the chip", "err", err)
			_ = c.restoreLocked()
			return err
		}
		base = cur
	}
	ch := c.cfg.Chip
	if ch == nil {
		_ = c.restoreLocked()
		return errors.New("fan: chip curve missing")
	}
	hyst := math.Max(0, base.Point1TempC-base.Point1HystC)
	a := AutoCurve{
		Start: ch.Start, Slope: ch.Slope,
		Point1TempC: math.Round(ch.Points[0]), Point1HystC: math.Max(0, math.Round(ch.Points[0])-hyst),
		Point2TempC: math.Round(ch.Points[1]), Point3TempC: math.Round(ch.Points[2]),
		ChannelsTemp: base.ChannelsTemp,
	}
	if err := c.handToChipLocked(func() error { return c.dev.WriteAuto(a) }); err != nil {
		c.opts.Log.Error("fan: chip curve write failed", "err", err)
		return err
	}
	c.opts.Log.Info("fan: chip curve", "start", a.Start, "slope", a.Slope, "points", ch.Points)
	return nil
}

func (c *Controller) RestoreBIOS() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.touched = true
	return c.restoreLocked()
}

func (c *Controller) restoreLocked() error {
	err := c.handToChipLocked(func() error { return RestoreBIOS(c.dev, c.bios) })
	if err != nil {
		c.opts.Log.Error("fan: restore BIOS curve failed", "err", err)
	}
	return err
}

// handToChipLocked: if pwmN_enable does not become 2, go to full speed and set chipPending
// (on IT8613E the fan would otherwise stay at the curve start, ≈12 %). A write that cannot
// be read back is not a refusal, or a persistent read failure would flip chip/100 % forever.
func (c *Controller) handToChipLocked(write func() error) error {
	err := write()
	r, rerr := c.dev.Read()
	c.chipUnverified = false
	if rerr == nil && r.Enable == 2 {
		c.chipPending = false
		return err
	}
	if rerr != nil && err == nil {
		c.chipPending, c.chipUnverified = false, true
		c.opts.Log.Warn("fan: handed to the chip, pwmN_enable not readable back", "id", c.dev.ID(), "err", rerr)
		return nil
	}
	if err == nil {
		err = errors.New("fan: chip did not take the fan (pwmN_enable is not 2)")
	}
	c.chipPending = true
	if serr := c.dev.SetManual(255); serr != nil {
		c.opts.Log.Error("fan: chip did not take the fan and full speed failed", "err", err, "fullSpeedErr", serr)
	} else {
		c.opts.Log.Error("fan: chip did not take the fan, full speed until it does", "err", err)
	}
	return err
}

// retryChipLocked re-applies the chip mode after a failed hand-back or a panic fallback;
// after stop, BIOS snapshot only.
func (c *Controller) retryChipLocked() {
	chipMode := !c.stopped && (c.cfg.Mode == ModeChip || c.cfg.Mode == ModeBIOS)
	if !c.chipPending && !(chipMode && c.fallback != nil) {
		return
	}
	var err error
	if !c.stopped && c.cfg.Mode == ModeChip {
		err = c.writeChipLocked()
	} else {
		err = c.restoreLocked()
	}
	if chipMode && c.fallback != nil && err == nil && !c.chipPending {
		c.opts.Log.Info("fan: chip mode restored after a failure, fallback cleared", "id", c.dev.ID(), "mode", c.cfg.Mode)
		c.fallback = nil
	}
}

func (c *Controller) recoverPanic(r any) {
	c.opts.Log.Error("fan: panic, fan handed to the chip (BIOS curve)", "panic", r, "stack", string(debug.Stack()))
	defer func() {
		if r2 := recover(); r2 != nil {
			c.opts.Log.Error("fan: panic while handing the fan to the chip", "panic", r2)
		}
	}()
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.fallback == nil {
		c.fallback = &Fallback{Reason: ReasonWriteFailed, Since: c.opts.Now().UTC()}
	}
	c.touched = true
	_ = c.restoreLocked()
}

func (c *Controller) Tick(ctx context.Context) {
	defer func() {
		if r := recover(); r != nil {
			c.recoverPanic(r)
		}
	}()
	c.tick(ctx)
}

func (c *Controller) source() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.cfg.TempSource()
}

func (c *Controller) tick(ctx context.Context) {
	source := c.source()

	// Reads happen outside the mutex: ryzenadj --info is an external process.
	tctl, tctlErr := c.opts.Tctl(ctx)
	srcTemp, srcErr := tctl, tctlErr
	r, readErr := c.dev.Read()
	if readErr == nil {
		c.observe(r)
	}
	if source != SourceTctl {
		srcErr = errors.New("fan: chip temperature unavailable")
		if readErr == nil {
			if v, ok := r.Temps[source]; ok {
				srcTemp, srcErr = v, nil
			}
		}
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	if source != c.cfg.TempSource() {
		return
	}
	if srcErr == nil {
		v := srcTemp
		c.tempC = &v
	} else {
		c.tempC = nil
	}
	mode := c.cfg.Mode
	chipHasFan := c.stopped || (mode != ModeCurve && mode != ModeFixed) || c.fallback != nil
	if c.chipUnverified && readErr == nil {
		c.chipUnverified = false
		if chipHasFan && r.Enable != 2 {
			c.opts.Log.Error("fan: chip did not take the fan after all (pwmN_enable is not 2), handing it over again", "id", c.dev.ID(), "enable", r.Enable)
			c.chipPending = true
		}
	}
	if c.stopped || (mode != ModeCurve && mode != ModeFixed) {
		c.retryChipLocked()
		return
	}
	// Only the mode's sensor counts: a chip-sensor curve does not need Tctl.
	failed := srcErr != nil
	if failed {
		c.fails++
		if c.fails >= FailLimit && (c.fallback == nil || c.fallback.Reason != ReasonTempUnavailable) {
			c.opts.Log.Warn("fan: temperature unavailable, fan handed to the chip (BIOS curve)", "failures", c.fails, "tctlErr", tctlErr, "sourceErr", srcErr, "source", source)
			c.fallback = &Fallback{Reason: ReasonTempUnavailable, Since: c.opts.Now().UTC()}
			_ = c.restoreLocked()
		} else if c.fallback != nil {
			c.retryChipLocked()
		}
		return
	}
	c.fails = 0
	if c.fallback != nil && c.fallback.Reason == ReasonTempUnavailable {
		c.opts.Log.Info("fan: temperature back, returning to the selected mode", "id", c.dev.ID(), "mode", mode)
		c.fallback = nil
	}

	var pct float64
	switch mode {
	case ModeFixed:
		if c.cfg.FixedPct != nil {
			pct = *c.cfg.FixedPct
		}
	case ModeCurve:
		pct = Interpolate(c.cfg.Curve, c.smoothLocked(srcTemp))
	}
	if err := c.dev.SetManual(pctToPWM(pct)); err != nil {
		c.opts.Log.Error("fan: write speed failed, fan handed to the chip", "err", err)
		if c.fallback == nil {
			c.fallback = &Fallback{Reason: ReasonWriteFailed, Since: c.opts.Now().UTC()}
		}
		_ = c.restoreLocked()
		return
	}
	c.chipPending, c.chipUnverified = false, false // the service holds the speed by design
	if c.fallback != nil {
		c.opts.Log.Info("fan: speed written again, fallback cleared")
		c.fallback = nil
	}
}

// smoothLocked: EMA over real elapsed time, then hysteresis — rises pass at once, falls
// only beyond HysteresisC.
func (c *Controller) smoothLocked(t float64) float64 {
	now := c.opts.Now()
	if !c.hasEMA {
		c.ema, c.applied, c.hasEMA = t, t, true
	} else {
		dt := now.Sub(c.emaAt)
		if dt > 0 {
			c.ema += (t - c.ema) * (1 - math.Exp(-float64(dt)/float64(c.opts.Tau)))
		}
	}
	c.emaAt = now
	switch {
	case c.ema > c.applied:
		c.applied = c.ema
	case c.ema < c.applied-HysteresisC:
		c.applied = c.ema + HysteresisC
	}
	return c.applied
}

func (c *Controller) Run(ctx context.Context) {
	tick := time.NewTicker(c.opts.Interval)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			c.stop()
			return
		case <-tick.C:
			c.Tick(ctx)
		}
	}
}

func (c *Controller) stop() {
	for i := range stopAttempts {
		if i > 0 {
			time.Sleep(100 * time.Millisecond)
		}
		if ok, touched := c.stopOnce(); ok {
			if touched {
				c.opts.Log.Info("fan: stopped, fan handed to the chip (BIOS curve)", "id", c.dev.ID())
			}
			return
		}
	}
	c.opts.Log.Error("fan: stopped, but the chip did not take the fan (full speed); fan-restore will retry", "id", c.dev.ID())
}

func (c *Controller) stopOnce() (ok, touched bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.stopped = true
	if !c.touched {
		return true, false
	}
	_ = c.restoreLocked()
	return !c.chipPending, true
}

// SetMaxRPM never lowers an already observed larger value.
func (c *Controller) SetMaxRPM(rpm float64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if rpm > c.maxRPM {
		c.maxRPM = rpm
	}
}

// observe: only readings at 100 % duty (PWM 255 in manual mode) feed the max RPM.
// Callbacks run outside the mutex.
func (c *Controller) observe(r Reading) {
	if !(r.RPM > 0) {
		return
	}
	c.mu.Lock()
	first := !c.seen
	c.seen = true
	c.mu.Unlock()
	if first && c.opts.OnSeen != nil {
		c.opts.OnSeen()
	}
	if r.Enable != 1 || r.PWM < 255 {
		return
	}
	c.mu.Lock()
	if !(r.RPM > c.maxRPM) {
		c.mu.Unlock()
		return
	}
	c.maxRPM = r.RPM
	c.mu.Unlock()
	if c.opts.OnMaxRPM != nil {
		c.opts.OnMaxRPM(r.RPM)
	}
}

func (c *Controller) Status() Status {
	rpm, pct := c.Sample() // read first: the first RPM marks the fan connected
	out := c.statusFields()
	out.RPM, out.Pct = rpm, pct
	return out
}

func (c *Controller) statusFields() Status {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := Status{
		Available: true, ID: c.dev.ID(), Chip: c.dev.Chip(), Channel: c.dev.Channel(),
		Connected: c.seen, Source: c.cfg.TempSource(),
	}
	if c.maxRPM > 0 {
		v := c.maxRPM
		out.MaxRPM = &v
	}
	if c.tempC != nil {
		v := *c.tempC
		out.TempC = &v
	}
	if c.fallback != nil {
		fb := *c.fallback
		out.Fallback = &fb
	}
	return out
}

// Sample: speed is known only in manual mode; in chip auto pwmN on IT8613E reads as the
// curve start, so speed is nil.
func (c *Controller) Sample() (rpm, pct *float64) {
	r, err := c.dev.Read()
	if err != nil {
		return nil, nil
	}
	c.observe(r)
	rv := r.RPM
	if r.Enable != 1 {
		return &rv, nil
	}
	pv := pwmToPct(r.PWM)
	return &rv, &pv
}

// RestoreBIOS writes this channel's BIOS snapshot in full, then pwmN_enable=2; a snapshot
// from another chip, channel or device is skipped. Shared with the fan-restore subcommand.
func RestoreBIOS(dev Device, snap *Snapshot) error {
	if SnapshotOf(snap, dev) {
		return dev.WriteAuto(snap.AutoCurve)
	}
	return dev.SetAuto()
}

// SnapshotOf skips fields missing from older snapshots or unknown for the channel.
func SnapshotOf(snap *Snapshot, dev Device) bool {
	return snap != nil &&
		(snap.Chip == "" || snap.Chip == dev.Chip()) &&
		(snap.Channel == 0 || snap.Channel == dev.Channel()) &&
		(snap.Device == "" || dev.Path() == "" || snap.Device == dev.Path())
}
