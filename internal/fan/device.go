package fan

import (
	"errors"
	"fmt"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
)

const DefaultRoot = "/sys/class/hwmon"

type Reading struct {
	RPM    float64
	PWM    int
	Enable int                // pwmN_enable: 1 manual, 2 chip auto
	Temps  map[string]float64 // readable ones only
}

// Device is a fan channel (fanN_input + pwmN). Methods are safe for concurrent use.
type Device interface {
	ID() string // a second hwmon with the same name gets <chip>-2:<N>
	Chip() string
	Channel() int
	// Path is realpath hwmonN/device, stable across hwmonN renumbering; "" if unknown.
	Path() string
	Read() (Reading, error)
	ReadAuto() (AutoCurve, error)
	WriteAuto(AutoCurve) error
	SetAuto() error
	SetManual(pwm int) error
}

// preferredChannel: on AOOSTAR MACO (IT8613E) the CPU fan is fan2/pwm2; fan3 is not
// connected and pwm3/pwm5 have no fan.
var preferredChannel = map[string]int{"it8613": 2}

const maxChannel = 8

func chipRank(name string) int {
	switch {
	case name == "it8613":
		return 0
	case strings.HasPrefix(name, "it8"):
		return 1
	}
	return 2
}

// DiscoverAll finds every fanN_input + pwmN + pwmN_enable channel. hwmonN numbers change
// across kernel updates, so ids come from the chip name and identical chips are numbered by
// device path, not by hwmonN.
func DiscoverAll(root string) ([]Device, error) {
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrNotFound, err)
	}
	type chip struct {
		dir, name, path string
		chans           []int
	}
	var chips []chip
	for _, e := range entries {
		for _, dir := range []string{filepath.Join(root, e.Name()), filepath.Join(root, e.Name(), "device")} {
			name, err := readString(filepath.Join(dir, "name"))
			if err != nil {
				continue
			}
			if chans := channels(dir); len(chans) > 0 {
				chips = append(chips, chip{dir: dir, name: name, path: devicePath(filepath.Join(root, e.Name())), chans: chans})
				break
			}
		}
	}
	if len(chips) == 0 {
		return nil, ErrNotFound
	}
	slices.SortStableFunc(chips, func(a, b chip) int { return chipRank(a.name) - chipRank(b.name) })
	// legacyID numbered identical chips by hwmonN order; kept to migrate state.json.
	legacy := make([]string, len(chips))
	seen := map[string]int{}
	for i, c := range chips {
		seen[c.name]++
		legacy[i] = twinPrefix(c.name, seen[c.name])
	}
	// Identical chips keep their slots in the list but are ordered by device path.
	byName := map[string][]int{}
	for i, c := range chips {
		byName[c.name] = append(byName[c.name], i)
	}
	for _, idx := range byName {
		if len(idx) < 2 {
			continue
		}
		group := make([]chip, len(idx))
		groupLegacy := make([]string, len(idx))
		for k, i := range idx {
			group[k], groupLegacy[k] = chips[i], legacy[i]
		}
		order := make([]int, len(idx))
		for k := range order {
			order[k] = k
		}
		slices.SortStableFunc(order, func(a, b int) int {
			return strings.Compare(sortKey(group[a].path, group[a].dir), sortKey(group[b].path, group[b].dir))
		})
		for k, i := range idx {
			chips[i], legacy[i] = group[order[k]], groupLegacy[order[k]]
		}
	}
	var out []Device
	seen = map[string]int{}
	for i, c := range chips {
		seen[c.name]++
		prefix := twinPrefix(c.name, seen[c.name])
		for _, n := range c.chans {
			out = append(out, &sysfs{
				dir: c.dir, chip: c.name, ch: n, path: c.path,
				id: fmt.Sprintf("%s:%d", prefix, n), legacyID: fmt.Sprintf("%s:%d", legacy[i], n),
			})
		}
	}
	return out, nil
}

func twinPrefix(name string, n int) string {
	if n > 1 {
		return fmt.Sprintf("%s-%d", name, n)
	}
	return name
}

func sortKey(path, dir string) string {
	if path != "" {
		return "0" + path
	}
	return "1" + dir
}

func devicePath(hwmon string) string {
	p, err := filepath.EvalSymlinks(filepath.Join(hwmon, "device"))
	if err != nil {
		return ""
	}
	return p
}

// ChannelOfID parses N from <chip>[-k]:<N> (also <id>@<device>); 0 if unparseable.
func ChannelOfID(id string) int {
	id, _, _ = strings.Cut(id, "@")
	i := strings.LastIndex(id, ":")
	if i < 0 {
		return 0
	}
	n, err := strconv.Atoi(id[i+1:])
	if err != nil {
		return 0
	}
	return n
}

func ChannelKey(path string, channel int) string {
	if path == "" {
		return ""
	}
	return path + "#" + strconv.Itoa(channel)
}

// LegacyID is the id under the old hwmonN-order rule; only for migrating state.json.
func LegacyID(d Device) string {
	if s, ok := d.(*sysfs); ok && s.legacyID != "" {
		return s.legacyID
	}
	return d.ID()
}

func Discover(root string) (Device, error) {
	devs, err := DiscoverAll(root)
	if err != nil {
		return nil, err
	}
	return Primary(devs), nil
}

// Primary is the channel the single-fan version controlled, needed to migrate an old
// state.json; nil if there are no channels.
func Primary(devs []Device) Device {
	if len(devs) == 0 {
		return nil
	}
	hwmon := func(d Device) string { h, _, _ := strings.Cut(d.ID(), ":"); return h }
	var inChip []Device
	for _, d := range devs {
		if hwmon(d) == hwmon(devs[0]) {
			inChip = append(inChip, d)
		}
	}
	if want, ok := preferredChannel[devs[0].Chip()]; ok {
		for _, d := range inChip {
			if d.Channel() == want {
				return d
			}
		}
	}
	for _, d := range inChip {
		if r, err := d.Read(); err == nil && r.RPM > 0 {
			return d
		}
	}
	return inChip[0]
}

func channels(dir string) []int {
	var chans []int
	for n := 1; n <= maxChannel; n++ {
		if exists(filepath.Join(dir, fmt.Sprintf("fan%d_input", n))) &&
			exists(filepath.Join(dir, fmt.Sprintf("pwm%d", n))) &&
			exists(filepath.Join(dir, fmt.Sprintf("pwm%d_enable", n))) {
			chans = append(chans, n)
		}
	}
	return chans
}

type sysfs struct {
	dir      string
	chip     string
	ch       int
	id       string
	legacyID string
	path     string
	mu       sync.Mutex // one write at a time: register order matters
}

func (d *sysfs) ID() string   { return d.id }
func (d *sysfs) Chip() string { return d.chip }
func (d *sysfs) Channel() int { return d.ch }
func (d *sysfs) Path() string { return d.path }

func (d *sysfs) attr(suffix string) string {
	return filepath.Join(d.dir, fmt.Sprintf("pwm%d%s", d.ch, suffix))
}

func (d *sysfs) Read() (Reading, error) {
	rpm, err := readInt(filepath.Join(d.dir, fmt.Sprintf("fan%d_input", d.ch)))
	if err != nil {
		return Reading{}, err
	}
	pwm, err := readInt(d.attr(""))
	if err != nil {
		return Reading{}, err
	}
	enable, err := readInt(d.attr("_enable"))
	if err != nil {
		return Reading{}, err
	}
	r := Reading{RPM: float64(rpm), PWM: pwm, Enable: enable, Temps: map[string]float64{}}
	for n := 1; n <= 3; n++ {
		if v, err := readInt(filepath.Join(d.dir, fmt.Sprintf("temp%d_input", n))); err == nil {
			r.Temps[fmt.Sprintf("chip%d", n)] = float64(v) / 1000
		}
	}
	return r, nil
}

// autoAttrs is in write order: point 1 before its hysteresis (stored relative to it),
// start last before pwmN_enable=2.
var autoAttrs = []string{
	"_auto_channels_temp", "_auto_point1_temp", "_auto_point1_temp_hyst",
	"_auto_point2_temp", "_auto_point3_temp", "_auto_slope", "_auto_start",
}

func (d *sysfs) ReadAuto() (AutoCurve, error) {
	v := map[string]int{}
	for _, s := range autoAttrs {
		n, err := readInt(d.attr(s))
		if errors.Is(err, fs.ErrNotExist) {
			return AutoCurve{}, ErrNoChipCurve
		}
		if err != nil {
			return AutoCurve{}, err
		}
		v[s] = n
	}
	return AutoCurve{
		Start: v["_auto_start"], Slope: v["_auto_slope"],
		Point1TempC: float64(v["_auto_point1_temp"]) / 1000, Point1HystC: float64(v["_auto_point1_temp_hyst"]) / 1000,
		Point2TempC: float64(v["_auto_point2_temp"]) / 1000, Point3TempC: float64(v["_auto_point3_temp"]) / 1000,
		ChannelsTemp: v["_auto_channels_temp"],
	}, nil
}

func (d *sysfs) WriteAuto(a AutoCurve) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if !exists(d.attr("_auto_start")) {
		return ErrNoChipCurve
	}
	milli := func(c float64) int { return int(math.Round(c * 1000)) }
	vals := map[string]int{
		"_auto_channels_temp": a.ChannelsTemp, "_auto_point1_temp": milli(a.Point1TempC),
		"_auto_point1_temp_hyst": milli(a.Point1HystC), "_auto_point2_temp": milli(a.Point2TempC),
		"_auto_point3_temp": milli(a.Point3TempC), "_auto_slope": a.Slope, "_auto_start": a.Start,
	}
	var errs []error
	for _, s := range autoAttrs {
		if err := writeInt(d.attr(s), vals[s]); err != nil {
			errs = append(errs, err) // keep writing the rest: a curve missing one field beats manual mode
		}
	}
	if err := writeInt(d.attr("_enable"), 2); err != nil {
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

func (d *sysfs) SetAuto() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	return writeInt(d.attr("_enable"), 2)
}

func (d *sysfs) SetManual(pwm int) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	pwm = max(0, min(255, pwm))
	enable, err := readInt(d.attr("_enable"))
	if err != nil {
		return err
	}
	if enable != 1 {
		if err := writeInt(d.attr("_enable"), 1); err != nil {
			return err
		}
	} else if cur, err := readInt(d.attr("")); err == nil && cur == pwm {
		return nil
	}
	return writeInt(d.attr(""), pwm)
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func readString(path string) (string, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(raw)), nil
}

func readInt(path string) (int, error) {
	s, err := readString(path)
	if err != nil {
		return 0, err
	}
	n, err := strconv.Atoi(s)
	if err != nil {
		return 0, fmt.Errorf("%s: %w", path, err)
	}
	return n, nil
}

// writeInt omits O_CREATE: a typo in the name must fail, not create a file.
func writeInt(path string, v int) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_TRUNC, 0)
	if err != nil {
		return err
	}
	if _, err := f.WriteString(strconv.Itoa(v)); err != nil {
		f.Close()
		return fmt.Errorf("%s: %w", path, err)
	}
	return f.Close()
}
