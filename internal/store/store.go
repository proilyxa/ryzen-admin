// Package store keeps the state in a single state.json in DATA_DIR, written atomically.
package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"maps"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"time"

	"ryzen-admin/internal/bench"
	"ryzen-admin/internal/cpufreq"
	"ryzen-admin/internal/fan"
	"ryzen-admin/internal/limits"
)

const fileName = "state.json"

const (
	KindNone   = "none"
	KindPreset = "preset"
	KindManual = "manual"
)

// FactoryPresetID selects this machine's factory limits (State.Factory). It is not in
// Presets; user preset ids are random hex and never collide with it.
const FactoryPresetID = "factory"

type Settings struct {
	Lang             string        `json:"lang"`
	Bounds           limits.Bounds `json:"bounds"`
	ReconcileEnabled bool          `json:"reconcileEnabled"`
	ReconcileSec     int           `json:"reconcileSec"`
	BenchStopTempC   int           `json:"benchStopTempC"`
	// Removed fields (fanMinPct, fanEmergencyC, reconcileAttempts) are dropped on the next
	// write; fanTempSource moves into the curves (see parse).
}

// The upper bound only guards against timer overflow (365 days).
const (
	ReconcileSecMin     = 1
	ReconcileSecMax     = 365 * 24 * 60 * 60
	ReconcileSecDefault = 60
)

const (
	CapLearned = "learned" // observed: ryzenadj accepted the value but the CPU holds less
	CapManual  = "manual"
)

// FirmwareCap: learning never overrides a manual cap.
type FirmwareCap struct {
	Value  float64    `json:"value"`
	Source string     `json:"source"`
	At     *time.Time `json:"at"` // null for caps migrated from the old format
}

// UnmarshalJSON also accepts the old format: a bare number for a learned cap.
func (c *FirmwareCap) UnmarshalJSON(raw []byte) error {
	var v float64
	if err := json.Unmarshal(raw, &v); err == nil {
		*c = FirmwareCap{Value: v, Source: CapLearned}
		return nil
	}
	type plain FirmwareCap // no methods, so no recursion
	var p plain
	if err := json.Unmarshal(raw, &p); err != nil {
		return err
	}
	*c = FirmwareCap(p)
	if c.Source != CapManual {
		c.Source = CapLearned
	}
	return nil
}

const (
	BenchStopTempMin     = 60
	BenchStopTempMax     = 105
	BenchStopTempDefault = 100
)

const BenchHistoryMax = 20

type Preset struct {
	ID      string     `json:"id"`
	Name    string     `json:"name"` // empty for built-ins: the frontend translates by ID
	Builtin bool       `json:"builtin"`
	Set     limits.Set `json:"set"`
	// Fans: channels not listed are left alone.
	Fans map[string]FanChoice `json:"fans,omitempty"`
	// LegacyFanPresetID is from the single-fan format; MigrateLegacyFan moves it into Fans.
	LegacyFanPresetID string `json:"fanPresetId,omitempty"`
	// nil leaves frequency unchanged
	Freq *cpufreq.Setting `json:"freq,omitempty"`
}

type FanChoice struct {
	PresetID string   `json:"presetId,omitempty"`
	Mode     fan.Mode `json:"mode,omitempty"`
}

const legacyBIOSPresetID = "bios"

// FanID empty means the preset is shared by all channels.
type FanPreset struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	FanID string `json:"fanId,omitempty"`
	fan.Config
}

type FanActive struct {
	fan.Config
	PresetID string `json:"presetId"`
}

// FanChannel: the BIOS snapshot is valid only if read before the service first wrote to
// the channel; a non-empty WroteBootID makes fan-restore hand it back.
type FanChannel struct {
	Name string `json:"name,omitempty"`
	// Device lets the record follow the device when the channel id changes (an identical chip
	// appeared or vanished). "" means not bound yet.
	Device string    `json:"device,omitempty"`
	Active FanActive `json:"active"`
	// Until Selected the channel is not touched.
	Selected    bool          `json:"selected,omitempty"`
	BIOS        *fan.Snapshot `json:"bios"`
	WroteBootID string        `json:"wroteBootId,omitempty"`
	// at 100 % duty; 0 means unknown
	MaxRPM float64 `json:"maxRpm,omitempty"`
	Seen   bool    `json:"seen,omitempty"`
}

type Active struct {
	Kind     string `json:"kind"`
	PresetID string `json:"presetId,omitempty"`
}

// UndervoltTrial is fsynced before the offset reaches ryzenadj. If the next start finds it
// with a different BootID, the host crashed mid-test and the offset is not re-applied.
type UndervoltTrial struct {
	limits.Undervolt
	StartedAt  time.Time  `json:"startedAt"`
	VerifiedAt *time.Time `json:"verifiedAt,omitempty"`
	// "" in older files: the marker then always counts as a host crash
	BootID string `json:"bootId,omitempty"`
}

type UndervoltCrash struct {
	limits.Undervolt
	At       time.Time `json:"at"`
	Verified bool      `json:"verified,omitempty"`
	// Source "" is a test; CrashSourceApply is an "Apply and save" or preset that ryzenadj did
	// not fully accept, so part of the offset may have reached the CPU.
	Source string `json:"source,omitempty"`
}

const CrashSourceApply = "apply"

// UndervoltBoot is fsynced before the saved offset is sent at startup and cleared after
// 10 minutes or on a clean stop; found by the next start, it means the saved offset
// crashed the host.
type UndervoltBoot struct {
	limits.Undervolt
	At time.Time `json:"at"`
}

// Undervolt stores only what the service sent: the offset cannot be read back.
type Undervolt struct {
	Saved           *limits.Undervolt `json:"saved"`
	SavedVerifiedAt *time.Time        `json:"savedVerifiedAt,omitempty"`
	// Older files lack this field and could only save tested values, so missing means tested.
	SavedUnverified bool              `json:"savedUnverified,omitempty"`
	Trial           *UndervoltTrial   `json:"trial"`
	LastCrash       *UndervoltCrash   `json:"lastCrash"`
	Boot            *UndervoltBoot    `json:"boot"`       // 10 minutes not yet passed
	SavedCrash      *UndervoltCrash   `json:"savedCrash"` // not sent until "Apply again" / "Reset"
	LastSent        *limits.Undervolt `json:"lastSent"`
	LastSentAt      *time.Time        `json:"lastSentAt"`
}

type UndervoltPreset struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	limits.Undervolt
	VerifiedAt *time.Time `json:"verifiedAt"`
}

type State struct {
	Settings     Settings        `json:"settings"`
	Presets      []Preset        `json:"presets"`
	Active       Active          `json:"active"`
	Manual       limits.Set      `json:"manual"`
	AppliedAt    *time.Time      `json:"appliedAt"`
	RestoredAt   *time.Time      `json:"restoredAt"`
	BenchHistory []bench.Summary `json:"benchHistory"` // ≤20, newest first

	Undervolt        Undervolt         `json:"undervolt"`
	UndervoltPresets []UndervoltPreset `json:"undervoltPresets"`

	// FirmwareCaps: ryzenadj accepted a value but the CPU holds less (8845HS: --tctl-temp=95 →
	// 89.001), or set manually. An old map[string]float64 reads as CapLearned.
	FirmwareCaps map[string]FirmwareCap `json:"firmwareCaps"`

	// Factory is --info read at the first start in a new host boot, before any apply.
	Factory    *Factory    `json:"factory"`
	FanPresets []FanPreset `json:"fanPresets"`
	// a missing channel is in BIOS mode, untouched
	Fans map[string]FanChannel `json:"fans"`
	// FanIDScheme 0 numbered identical chips by hwmonN order.
	FanIDScheme int `json:"fanIdScheme,omitempty"`
	// LegacyFan is moved into Fans at startup; until then fan-restore reads it.
	LegacyFan *FanChannel `json:"fan,omitempty"`

	// LastApplyBootID: if it matches at startup, the CPU holds our values, not factory ones.
	LastApplyBootID string `json:"lastApplyBootId"`

	Freq FreqState `json:"freq"`
}

// nil Setting means frequency is not managed.
type FreqState struct {
	Setting cpufreq.Setting `json:"setting"`
	// Defaults are captured at the first start in a new host boot, before any write.
	Defaults *FreqDefaults `json:"defaults"`
	// WroteBootID: if it matches at startup, sysfs holds our values; keep the snapshot.
	WroteBootID string `json:"wroteBootId,omitempty"`
}

type FreqDefaults struct {
	cpufreq.Snapshot
	BootID string    `json:"bootId"`
	At     time.Time `json:"at"`
}

type Factory struct {
	Values map[string]float64 `json:"values"`
	BootID string             `json:"bootId"`
	At     time.Time          `json:"at"`
}

// Read never writes (for fan-restore); a missing or corrupt file is an error.
func Read(dir string) (State, error) {
	raw, err := os.ReadFile(filepath.Join(dir, fileName))
	if err != nil {
		return State{}, fmt.Errorf("store: %w", err)
	}
	st, err := parse(raw)
	if err != nil {
		return State{}, fmt.Errorf("store: %s: %w", fileName, err)
	}
	return st, nil
}

// The single-fan global fanTempSource becomes the sensor of curves that have none.
func parse(raw []byte) (State, error) {
	var st State
	if err := json.Unmarshal(raw, &st); err != nil {
		return State{}, err
	}
	var probe struct {
		Settings struct {
			FanTempSource string `json:"fanTempSource"`
		} `json:"settings"`
	}
	if err := json.Unmarshal(raw, &probe); err == nil && fan.ValidSource(probe.Settings.FanTempSource) {
		src := probe.Settings.FanTempSource
		setSource := func(c *fan.Config) {
			if c.Mode == fan.ModeCurve && c.Source == "" {
				c.Source = src
			}
		}
		for i := range st.FanPresets {
			setSource(&st.FanPresets[i].Config)
		}
		if st.LegacyFan != nil {
			setSource(&st.LegacyFan.Active.Config)
		}
	}
	return normalize(st), nil
}

type Store struct {
	path string
	mu   sync.Mutex
	st   State
}

func DefaultSettings() Settings {
	return Settings{
		Lang: "ru", Bounds: limits.DefaultBounds(), ReconcileEnabled: true, ReconcileSec: ReconcileSecDefault,
		BenchStopTempC: BenchStopTempDefault,
	}
}

func DefaultFanActive() FanActive {
	return FanActive{Config: fan.Config{Mode: fan.ModeBIOS}}
}

func BuiltinDefaults() []Preset {
	mk := func(id string, stapm, fast, slow, tctl float64) Preset {
		return Preset{ID: id, Builtin: true, Set: limits.Set{Values: map[string]float64{
			"stapm-limit": stapm, "fast-limit": fast, "slow-limit": slow, "tctl-temp": tctl,
		}}}
	}
	return []Preset{
		mk("eco", 15, 20, 15, 80),
		mk("balance", 35, 45, 35, 85),
		mk("performance", 54, 65, 54, 89),
	}
}

// oldBuiltinValues: 90 / 95 °C exceeded the 8845HS firmware cap (89 °C). Presets exactly
// equal to them are upgraded at startup; user-modified ones are not.
var oldBuiltinValues = map[string]map[string]float64{
	"balance":     {"stapm-limit": 35, "fast-limit": 45, "slow-limit": 35, "tctl-temp": 90},
	"performance": {"stapm-limit": 54, "fast-limit": 65, "slow-limit": 54, "tctl-temp": 95},
}

func isOldBuiltin(p Preset) bool {
	old, ok := oldBuiltinValues[p.ID]
	return ok && p.Set.PerfMode == limits.PerfNone && maps.Equal(p.Set.Values, old)
}

func defaultState() State {
	return State{
		Settings: DefaultSettings(),
		Presets:  BuiltinDefaults(),
		Active:   Active{Kind: KindNone},
		Manual:   limits.Set{Values: map[string]float64{}},

		BenchHistory: []bench.Summary{},

		UndervoltPresets: []UndervoltPreset{},

		FirmwareCaps: map[string]FirmwareCap{},

		FanPresets: []FanPreset{},
		Fans:       map[string]FanChannel{},
	}
}

// Open moves a corrupt file to state.json.broken-<time> and starts with defaults.
func Open(dir string) (*Store, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, fmt.Errorf("store: %w", err)
	}
	s := &Store{path: filepath.Join(dir, fileName)}
	raw, err := os.ReadFile(s.path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		s.st = defaultState()
	case err != nil:
		return nil, fmt.Errorf("store: read %s: %w", s.path, err)
	default:
		st, jerr := parse(raw)
		if jerr != nil {
			broken := s.path + ".broken-" + time.Now().UTC().Format("20060102T150405Z")
			if rerr := os.Rename(s.path, broken); rerr != nil {
				return nil, fmt.Errorf("store: move corrupt %s aside: %w", s.path, rerr)
			}
			slog.Warn("state.json is corrupt, starting with defaults", "moved_to", broken, "err", jerr)
			s.st = defaultState()
		} else {
			s.st = st
		}
	}
	if err := s.write(s.st); err != nil {
		return nil, err
	}
	return s, nil
}

func normalize(st State) State {
	def := DefaultSettings()
	if st.Settings.Lang != "ru" && st.Settings.Lang != "en" {
		st.Settings.Lang = def.Lang
	}
	if st.Settings.ReconcileSec < ReconcileSecMin || st.Settings.ReconcileSec > ReconcileSecMax {
		st.Settings.ReconcileSec = def.ReconcileSec
	}
	if st.Settings.BenchStopTempC < BenchStopTempMin || st.Settings.BenchStopTempC > BenchStopTempMax {
		st.Settings.BenchStopTempC = def.BenchStopTempC
	}
	if st.UndervoltPresets == nil {
		st.UndervoltPresets = []UndervoltPreset{}
	}
	if st.FirmwareCaps == nil {
		st.FirmwareCaps = map[string]FirmwareCap{}
	}
	if d := st.Freq.Defaults; d != nil && len(d.Policies) == 0 {
		st.Freq.Defaults = nil // an empty snapshot has nothing to restore: treat as not captured
	}
	if st.Factory != nil && len(st.Factory.Values) == 0 {
		st.Factory = nil // empty factory values say nothing: treat as not read
	}
	if len(st.BenchHistory) > BenchHistoryMax {
		st.BenchHistory = st.BenchHistory[:BenchHistoryMax]
	}
	if st.Settings.Bounds.Groups == nil {
		st.Settings.Bounds.Groups = map[limits.Group]limits.Range{}
	}
	for g, r := range def.Bounds.Groups {
		if _, ok := st.Settings.Bounds.Groups[g]; !ok {
			st.Settings.Bounds.Groups[g] = r
		}
	}
	if st.Settings.Bounds.WarnPowerW <= 0 {
		st.Settings.Bounds.WarnPowerW = def.Bounds.WarnPowerW
	}
	if len(st.Settings.Bounds.Validate()) > 0 {
		slog.Warn("state.json: invalid bounds, using defaults")
		st.Settings.Bounds = def.Bounds
	}

	// A missing built-in is restored with defaults.
	byID := map[string]Preset{}
	var custom []Preset
	for _, p := range st.Presets {
		if p.Builtin {
			byID[p.ID] = p
		} else {
			custom = append(custom, p)
		}
	}
	presets := make([]Preset, 0, len(st.Presets)+3)
	for _, def := range BuiltinDefaults() {
		if p, ok := byID[def.ID]; ok {
			if !isOldBuiltin(p) {
				def.Set = p.Set
			}
			def.Fans, def.LegacyFanPresetID, def.Freq = p.Fans, p.LegacyFanPresetID, p.Freq
		}
		presets = append(presets, def)
	}
	st.Presets = append(presets, custom...)
	for i := range st.Presets {
		st.Presets[i].Set = st.Presets[i].Set.Clone()
	}
	st.Manual = st.Manual.Clone()
	st = normalizeFan(st)

	switch st.Active.Kind {
	case KindManual:
		st.Active.PresetID = ""
	case KindPreset:
		found := st.Active.PresetID == FactoryPresetID
		for _, p := range st.Presets {
			found = found || p.ID == st.Active.PresetID
		}
		if !found {
			st.Active = Active{Kind: KindNone}
		}
	default:
		st.Active = Active{Kind: KindNone}
	}
	return st
}

// raiseFalling keeps curves saved before the non-decreasing check instead of dropping
// the preset.
func raiseFalling(c fan.Config) fan.Config {
	if c.Mode == fan.ModeCurve && len(c.Curve) > 0 {
		c.Curve = fan.RaiseFalling(c.Curve)
	}
	return c
}

func normalizeFan(st State) State {
	fanPresets := []FanPreset{}
	for _, p := range st.FanPresets {
		if p.ID == "" || p.ID == legacyBIOSPresetID {
			continue
		}
		p.Config = raiseFalling(p.Config)
		if errs := fan.ValidateConfig(p.Config); len(errs) > 0 {
			slog.Warn("state.json: invalid fan preset dropped", "id", p.ID, "errors", errs)
			continue
		}
		p.Config = p.Config.Normalize()
		fanPresets = append(fanPresets, p)
	}
	st.FanPresets = fanPresets
	preset := func(id string) (FanPreset, bool) {
		for _, p := range fanPresets {
			if p.ID == id {
				return p, true
			}
		}
		return FanPreset{}, false
	}
	channel := func(id string, ch FanChannel) FanChannel {
		ch.Active.Config = raiseFalling(ch.Active.Config)
		if errs := fan.ValidateConfig(ch.Active.Config); len(errs) > 0 {
			ch.Active = DefaultFanActive()
		}
		ch.Active.Config = ch.Active.Config.Normalize()
		if p, ok := preset(ch.Active.PresetID); !ok || (id != "" && p.FanID != "" && p.FanID != id) {
			ch.Active.PresetID = ""
		}
		if m := ch.MaxRPM; math.IsNaN(m) || math.IsInf(m, 0) || m < 0 {
			ch.MaxRPM = 0
		}
		return ch
	}
	fans := make(map[string]FanChannel, len(st.Fans))
	for id, ch := range st.Fans {
		if id != "" {
			fans[id] = channel(id, ch)
		}
	}
	st.Fans = fans
	if st.LegacyFan != nil {
		v := channel("", *st.LegacyFan)
		st.LegacyFan = &v
	}
	for i := range st.Presets {
		p := &st.Presets[i]
		if id := p.LegacyFanPresetID; id != "" && id != legacyBIOSPresetID {
			if _, ok := preset(id); !ok {
				p.LegacyFanPresetID = ""
			}
		}
		if st.LegacyFan == nil && len(st.Fans) > 0 {
			p.LegacyFanPresetID = ""
		}
		var links map[string]FanChoice
		for fid, c := range p.Fans {
			if !validChoice(fid, c, preset) {
				continue
			}
			if links == nil {
				links = map[string]FanChoice{}
			}
			links[fid] = c
		}
		p.Fans = links
	}
	return st
}

func validChoice(fid string, c FanChoice, preset func(string) (FanPreset, bool)) bool {
	if fid == "" {
		return false
	}
	if c.PresetID == "" {
		return c.Mode == fan.ModeBIOS
	}
	p, ok := preset(c.PresetID)
	return ok && c.Mode == "" && (p.FanID == "" || p.FanID == fid)
}

// MigrateLegacyFan writes nothing if there is nothing to migrate.
func (s *Store) MigrateLegacyFan(id string) error {
	s.mu.Lock()
	legacy := s.st.LegacyFan != nil
	for _, p := range s.st.Presets {
		legacy = legacy || p.LegacyFanPresetID != ""
	}
	s.mu.Unlock()
	if !legacy || id == "" {
		return nil
	}
	return s.Update(func(st *State) error {
		if st.LegacyFan != nil {
			if _, ok := st.Fans[id]; !ok {
				st.Fans[id] = *st.LegacyFan
			}
			st.LegacyFan = nil
		}
		for i := range st.Presets {
			p := &st.Presets[i]
			switch old := p.LegacyFanPresetID; {
			case old == "":
				continue
			case old == legacyBIOSPresetID:
				p.Fans = withChoice(p.Fans, id, FanChoice{Mode: fan.ModeBIOS})
			default:
				p.Fans = withChoice(p.Fans, id, FanChoice{PresetID: old})
			}
			p.LegacyFanPresetID = ""
		}
		return nil
	})
}

const FanIDSchemeDevice = 1

// RenameFans applies one permutation of ids (swaps and chains allowed; new ids must not
// collide with ids that stay put), binds device paths from bind and switches FanIDScheme
// to FanIDSchemeDevice.
func (s *Store) RenameFans(rename, bind map[string]string) error {
	mv := func(id string) string {
		if to, ok := rename[id]; ok && to != "" {
			return to
		}
		return id
	}
	return s.Update(func(st *State) error {
		fans := make(map[string]FanChannel, len(st.Fans))
		for id, ch := range st.Fans {
			fans[mv(id)] = ch
		}
		for id, path := range bind {
			if ch, ok := fans[id]; ok && ch.Device == "" && path != "" {
				ch.Device = path
				fans[id] = ch
			}
		}
		st.Fans = fans
		for i := range st.Presets {
			p := &st.Presets[i]
			if len(p.Fans) == 0 {
				continue
			}
			links := make(map[string]FanChoice, len(p.Fans))
			for id, c := range p.Fans {
				links[mv(id)] = c
			}
			p.Fans = links
		}
		for i := range st.FanPresets {
			if id := st.FanPresets[i].FanID; id != "" {
				st.FanPresets[i].FanID = mv(id)
			}
		}
		st.FanIDScheme = FanIDSchemeDevice
		return nil
	})
}

func withChoice(m map[string]FanChoice, id string, c FanChoice) map[string]FanChoice {
	if _, ok := m[id]; ok {
		return m
	}
	if m == nil {
		m = map[string]FanChoice{}
	}
	m[id] = c
	return m
}

func (s *Store) Get() State {
	s.mu.Lock()
	defer s.mu.Unlock()
	return clone(s.st)
}

// Update changes nothing if fn or the write fails.
func (s *Store) Update(fn func(*State) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	next := clone(s.st)
	if err := fn(&next); err != nil {
		return err
	}
	if err := s.write(next); err != nil {
		return err
	}
	s.st = next
	return nil
}

func (s *Store) write(st State) error {
	raw, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return fmt.Errorf("store: encode: %w", err)
	}
	tmp, err := os.CreateTemp(filepath.Dir(s.path), fileName+".tmp-*")
	if err != nil {
		return fmt.Errorf("store: %w", err)
	}
	defer os.Remove(tmp.Name()) // after a successful rename the temp file is gone
	if _, err := tmp.Write(append(raw, '\n')); err != nil {
		tmp.Close()
		return fmt.Errorf("store: write: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return fmt.Errorf("store: sync: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("store: close: %w", err)
	}
	if err := os.Rename(tmp.Name(), s.path); err != nil {
		return fmt.Errorf("store: rename: %w", err)
	}
	// The rename survives a host crash only once the directory is synced too; the undervolt
	// trial marker must be on disk before ryzenadj runs.
	if err := syncDir(filepath.Dir(s.path)); err != nil {
		return fmt.Errorf("store: sync dir: %w", err)
	}
	return nil
}

func syncDir(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	if err := d.Sync(); err != nil && runtime.GOOS != "windows" {
		return err
	}
	return nil
}

func clone(st State) State {
	out := st
	out.Settings.Bounds.Groups = make(map[limits.Group]limits.Range, len(st.Settings.Bounds.Groups))
	for g, r := range st.Settings.Bounds.Groups {
		out.Settings.Bounds.Groups[g] = r
	}
	out.Presets = make([]Preset, len(st.Presets))
	for i, p := range st.Presets {
		p.Set = p.Set.Clone()
		p.Fans = maps.Clone(p.Fans)
		p.Freq = cloneFreqSetting(p.Freq)
		out.Presets[i] = p
	}
	out.Manual = st.Manual.Clone()
	out.AppliedAt = cloneTime(st.AppliedAt)
	out.RestoredAt = cloneTime(st.RestoredAt)
	out.BenchHistory = make([]bench.Summary, 0, len(st.BenchHistory))
	for _, b := range st.BenchHistory {
		out.BenchHistory = append(out.BenchHistory, b.Clone())
	}
	out.Undervolt = cloneUndervolt(st.Undervolt)
	out.FirmwareCaps = make(map[string]FirmwareCap, len(st.FirmwareCaps))
	for k, c := range st.FirmwareCaps {
		c.At = cloneTime(c.At)
		out.FirmwareCaps[k] = c
	}
	if st.Factory != nil {
		f := *st.Factory
		f.Values = maps.Clone(st.Factory.Values)
		out.Factory = &f
	}
	out.FanPresets = make([]FanPreset, len(st.FanPresets))
	for i, p := range st.FanPresets {
		p.Config = p.Config.Clone()
		out.FanPresets[i] = p
	}
	out.Fans = make(map[string]FanChannel, len(st.Fans))
	for id, ch := range st.Fans {
		out.Fans[id] = cloneChannel(ch)
	}
	if st.LegacyFan != nil {
		v := cloneChannel(*st.LegacyFan)
		out.LegacyFan = &v
	}
	out.Freq.Setting = st.Freq.Setting.Clone()
	if st.Freq.Defaults != nil {
		d := *st.Freq.Defaults
		d.Snapshot = d.Snapshot.Clone()
		out.Freq.Defaults = &d
	}
	out.UndervoltPresets = make([]UndervoltPreset, len(st.UndervoltPresets))
	for i, p := range st.UndervoltPresets {
		p.Undervolt = p.Undervolt.Clone()
		p.VerifiedAt = cloneTime(p.VerifiedAt)
		out.UndervoltPresets[i] = p
	}
	return out
}

// cloneFreqSetting returns nil for an empty setting so the field is omitted.
func cloneFreqSetting(f *cpufreq.Setting) *cpufreq.Setting {
	if f == nil || f.Empty() {
		return nil
	}
	v := f.Clone()
	return &v
}

func cloneChannel(ch FanChannel) FanChannel {
	ch.Active.Config = ch.Active.Config.Clone()
	if ch.BIOS != nil {
		b := *ch.BIOS
		ch.BIOS = &b
	}
	return ch
}

func cloneUndervolt(u Undervolt) Undervolt {
	out := Undervolt{LastSentAt: cloneTime(u.LastSentAt), SavedVerifiedAt: cloneTime(u.SavedVerifiedAt), SavedUnverified: u.SavedUnverified}
	if u.Saved != nil {
		v := u.Saved.Clone()
		out.Saved = &v
	}
	if u.LastSent != nil {
		v := u.LastSent.Clone()
		out.LastSent = &v
	}
	if u.Trial != nil {
		v := *u.Trial
		v.Undervolt = v.Undervolt.Clone()
		v.VerifiedAt = cloneTime(v.VerifiedAt)
		out.Trial = &v
	}
	if u.LastCrash != nil {
		v := *u.LastCrash
		v.Undervolt = v.Undervolt.Clone()
		out.LastCrash = &v
	}
	if u.SavedCrash != nil {
		v := *u.SavedCrash
		v.Undervolt = v.Undervolt.Clone()
		out.SavedCrash = &v
	}
	if u.Boot != nil {
		v := *u.Boot
		v.Undervolt = v.Undervolt.Clone()
		out.Boot = &v
	}
	return out
}

func cloneTime(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	v := *t
	return &v
}
