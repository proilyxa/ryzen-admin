package core

import (
	"context"
	"errors"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"ryzen-admin/internal/bench"
	"ryzen-admin/internal/fan"
	"ryzen-admin/internal/limits"
	"ryzen-admin/internal/store"
)

// Each fan channel (fanN_input + pwmN) has its own mode and fan.Controller. A channel whose
// mode was never selected is left untouched.

var ErrFanUnavailable = errors.New("fan unavailable")

const CodeUnsupported = "unsupported"

type FanWriteError struct{ Err error }

func (e *FanWriteError) Error() string { return "fan: " + e.Err.Error() }
func (e *FanWriteError) Unwrap() error { return e.Err }

func WithFans(devs []fan.Device, o fan.Options) Option {
	return func(dst *options) { dst.fanDevs, dst.fan = devs, o }
}

func WithFan(dev fan.Device, o fan.Options) Option {
	if dev == nil {
		return WithFans(nil, o)
	}
	return WithFans([]fan.Device{dev}, o)
}

type fanUnit struct {
	dev  fan.Device
	ctl  *fan.Controller
	chip bool
	done chan struct{}
}

func (u *fanUnit) id() string { return u.dev.ID() }

type FanView struct {
	fan.Status
	Active    store.FanActive `json:"active"`
	BIOS      *fan.Snapshot   `json:"bios"`
	ChipCurve bool            `json:"chipCurve"`
}

type FansState struct {
	Fans           []FanView         `json:"fans"`
	Presets        []store.FanPreset `json:"presets"`
	Sources        []string          `json:"sources"`
	CurvePointsMin int               `json:"curvePointsMin"`
	CurvePointsMax int               `json:"curvePointsMax"`
}

// compatibility: the single-fan API (GET /api/fan), first connected fan
type FanState struct {
	Status         fan.Status        `json:"status"`
	Active         store.FanActive   `json:"active"`
	BIOS           *fan.Snapshot     `json:"bios"`
	Presets        []store.FanPreset `json:"presets"`
	ChipCurve      bool              `json:"chipCurve"`
	Sources        []string          `json:"sources"`
	CurvePointsMin int               `json:"curvePointsMin"`
	CurvePointsMax int               `json:"curvePointsMax"`
}

type FanModeRequest struct {
	PresetID string `json:"presetId"`
	fan.Config
}

func (s *Service) initFans(devs []fan.Device, o fan.Options) {
	var live []fan.Device
	for _, d := range devs {
		if d != nil {
			live = append(live, d)
		}
	}
	if len(live) == 0 {
		return
	}
	s.bindFanDevices(live)
	s.migrateLegacyFan(live)
	st := s.st.Get()
	for _, dev := range live {
		id := dev.ID()
		uo := o
		uo.Log = s.log
		if uo.Tctl == nil {
			uo.Tctl = s.tctl
		}
		uo.OnMaxRPM = func(rpm float64) { s.saveFanMaxRPM(id, rpm) }
		uo.OnSeen = func() { s.saveFanSeen(id) }
		u := &fanUnit{dev: dev, ctl: fan.NewController(dev, uo)}
		ch := st.Fans[id]
		u.ctl.SetMaxRPM(ch.MaxRPM)
		u.ctl.SetSeen(ch.Seen)
		_, err := dev.ReadAuto()
		u.chip = err == nil
		s.fans = append(s.fans, u)
	}
}

// bindFanDevices makes channel records follow the device path, not the hwmonN number (it
// changes when chips appear or disappear). Old hwmonN-order ids are migrated once; a record
// whose id is taken while its device is absent is parked and comes back with the device.
func (s *Service) bindFanDevices(devs []fan.Device) {
	st := s.st.Get()
	rename := map[string]string{}
	// Channels of one chip share a path: a channel is the pair (path, number), fan.ChannelKey.
	byKey := map[string]string{}
	for _, d := range devs {
		if k := fan.ChannelKey(d.Path(), d.Channel()); k != "" {
			byKey[k] = d.ID()
		}
	}
	at := func(id string, ch store.FanChannel) string {
		return byKey[fan.ChannelKey(ch.Device, fan.ChannelOfID(id))]
	}
	if st.FanIDScheme < store.FanIDSchemeDevice {
		for _, d := range devs {
			if l := fan.LegacyID(d); l != d.ID() {
				rename[l] = d.ID()
			}
		}
	} else {
		moves := map[string]string{}
		for id, ch := range st.Fans {
			if to := at(id, ch); to != "" && to != id {
				moves[id] = to
			}
		}
		maps.Copy(rename, moves)
		for from, to := range moves {
			occ, ok := st.Fans[to]
			if _, moving := moves[to]; !ok || moving {
				continue
			}
			if at(to, occ) == to {
				delete(rename, from) // two records for one channel: the one in place wins
				continue
			}
			rename[to] = parkedFanID(to, occ.Device)
		}
	}
	bind := map[string]string{}
	for _, d := range devs {
		if p := d.Path(); p != "" {
			bind[d.ID()] = p
		}
	}
	unbound := false
	for id, ch := range st.Fans {
		to := id
		if r, ok := rename[id]; ok {
			to = r
		}
		if ch.Device == "" && bind[to] != "" {
			unbound = true
		}
	}
	if len(rename) == 0 && !unbound && st.FanIDScheme >= store.FanIDSchemeDevice {
		return
	}
	if err := s.st.RenameFans(rename, bind); err != nil {
		s.log.Error("fan: bind channels to devices", "err", err)
		return
	}
	if len(rename) > 0 {
		s.log.Info("fan: channel records moved to new ids", "moves", rename)
	}
}

func parkedFanID(id, device string) string {
	if device == "" {
		return id + "@unbound"
	}
	return id + "@" + filepath.Base(device)
}

// A snapshot of a chip or channel that does not exist is dropped: the channel will capture
// its own rather than use another one's curve.
func (s *Service) migrateLegacyFan(devs []fan.Device) {
	st := s.st.Get()
	legacy := st.LegacyFan != nil
	for _, p := range st.Presets {
		legacy = legacy || p.LegacyFanPresetID != ""
	}
	if !legacy {
		return
	}
	target := fan.Primary(devs)
	if snap := legacySnapshot(st); snap != nil {
		var found fan.Device
		for _, d := range devs {
			if snapshotOf(snap, d) {
				found = d
				break
			}
		}
		if found != nil {
			target = found
		} else {
			if err := s.st.Update(func(st *store.State) error {
				if st.LegacyFan != nil {
					st.LegacyFan.BIOS = nil
				}
				return nil
			}); err != nil {
				s.log.Error("fan: drop foreign BIOS curve of single-fan state", "err", err)
				return
			}
			s.log.Warn("fan: single-fan BIOS curve of an absent channel dropped", "chip", snap.Chip, "channel", snap.Channel)
		}
	}
	if err := s.st.MigrateLegacyFan(target.ID()); err != nil {
		s.log.Error("fan: migrate single-fan state", "err", err)
		return
	}
	s.log.Info("fan: single-fan state moved to channel", "id", target.ID())
}

func legacySnapshot(st store.State) *fan.Snapshot {
	if st.LegacyFan == nil || st.LegacyFan.BIOS == nil {
		return nil
	}
	if b := st.LegacyFan.BIOS; b.Chip != "" || b.Channel != 0 {
		return b
	}
	return nil
}

func snapshotOf(snap *fan.Snapshot, d fan.Device) bool {
	return d.Chip() == snap.Chip && d.Channel() == snap.Channel
}

func (s *Service) unit(id string) *fanUnit {
	for _, u := range s.fans {
		if u.id() == id {
			return u
		}
	}
	return nil
}

func fanChannel(st store.State, id string) store.FanChannel {
	if ch, ok := st.Fans[id]; ok {
		return ch
	}
	return store.FanChannel{Active: store.DefaultFanActive()}
}

func (s *Service) updateChannel(id string, fn func(*store.FanChannel) bool) error {
	var path string
	if u := s.unit(id); u != nil {
		path = u.dev.Path()
	}
	return s.st.Update(func(st *store.State) error {
		ch := fanChannel(*st, id)
		if fn(&ch) {
			if ch.Device == "" {
				ch.Device = path
			}
			st.Fans[id] = ch
		}
		return nil
	})
}

func (s *Service) saveFanMaxRPM(id string, rpm float64) {
	saved := false
	if err := s.updateChannel(id, func(ch *store.FanChannel) bool {
		if rpm > ch.MaxRPM {
			ch.MaxRPM, saved = rpm, true
		}
		return saved
	}); err != nil {
		s.log.Error("fan: save max rpm", "id", id, "err", err)
		return
	}
	if saved {
		s.log.Info("fan: max rpm at 100%", "id", id, "rpm", rpm)
	}
}

// Persisted, so "connected" survives a stop.
func (s *Service) saveFanSeen(id string) {
	if err := s.updateChannel(id, func(ch *store.FanChannel) bool {
		if ch.Seen {
			return false
		}
		ch.Seen = true
		return true
	}); err != nil {
		s.log.Error("fan: save connected", "id", id, "err", err)
	}
}

func (s *Service) tctl(ctx context.Context) (float64, error) {
	info, err := s.adj.Info(ctx)
	if err != nil {
		return 0, err
	}
	if info.Live.TctlC == nil {
		return 0, errors.New("Tctl not in ryzenadj --info")
	}
	return *info.Live.TctlC, nil
}

// On exit the loops hand touched channels back to BIOS mode.
func (s *Service) startFan(ctx context.Context) {
	for _, u := range s.fans {
		s.captureBIOS(u)
		s.fanMu.Lock()
		st := s.st.Get()
		ch := fanChannel(st, u.id())
		u.ctl.SetBIOS(ch.BIOS)
		// A channel the service has written to is enabled again: a crash may have left it in
		// manual mode.
		active, apply := ch.Active, ch.Selected || ch.WroteBootID != ""
		var save func(*store.FanChannel)
		if !ch.Selected && st.Active.Kind == store.KindPreset {
			if p, ok := findPreset(st.Presets, st.Active.PresetID); ok {
				if a, ok := resolveChoice(st, u.id(), p.Fans); ok {
					active, apply = a, true
					save = func(ch *store.FanChannel) { ch.Active = a }
				}
			}
		}
		if apply {
			if err := s.prepareFanWrite(u.id(), save); err != nil {
				s.log.Error("fan: state not saved, channel left alone", "id", u.id(), "mode", active.Mode, "err", err)
			} else if err := u.ctl.Apply(ctx, active.Config); err != nil {
				s.log.Error("fan: startup apply failed", "id", u.id(), "mode", active.Mode, "err", err)
			} else {
				s.log.Info("fan: startup", "id", u.id(), "mode", active.Mode, "preset", active.PresetID)
			}
		} else {
			s.log.Info("fan: not selected, left to the chip", "id", u.id())
		}
		s.fanMu.Unlock()
		u.done = make(chan struct{})
		go func(u *fanUnit) {
			defer close(u.done)
			u.ctl.Run(ctx)
		}(u)
	}
}

func resolveChoice(st store.State, id string, links map[string]store.FanChoice) (store.FanActive, bool) {
	c, ok := links[id]
	if !ok {
		return store.FanActive{}, false
	}
	if c.PresetID == "" {
		return store.DefaultFanActive(), c.Mode == fan.ModeBIOS
	}
	p, ok := findFanPreset(st.FanPresets, c.PresetID)
	if !ok || (p.FanID != "" && p.FanID != id) {
		return store.FanActive{}, false
	}
	return store.FanActive{Config: p.Config.Clone(), PresetID: p.ID}, true
}

const unknownBoot = "unknown"

// captureBIOS snapshots only while the chip drives the channel (pwmN_enable=2) and the
// service has not written to it this boot: in manual mode the auto-curve start is corrupted
// by the manual speed (shared register on the IT8613E). Without boot_id: only if never written.
func (s *Service) captureBIOS(u *fanUnit) {
	id := u.id()
	ch := fanChannel(s.st.Get(), id)
	if ch.BIOS != nil {
		return
	}
	r, err := u.dev.Read()
	if err != nil {
		s.log.Warn("fan: read failed, BIOS curve not captured", "id", id, "err", err)
		return
	}
	if r.Enable != 2 {
		s.log.Warn("fan: not in chip auto mode, BIOS curve not captured until the next host boot", "id", id, "enable", r.Enable)
		return
	}
	if s.bootErr == nil && ch.WroteBootID == s.bootID {
		s.log.Warn("fan: already written in this host boot, BIOS curve not captured until the next host boot", "id", id)
		return
	}
	if s.bootErr != nil && ch.WroteBootID != "" {
		s.log.Warn("fan: host boot unknown and the service has written to this channel before, BIOS curve not captured", "id", id, "err", s.bootErr)
		return
	}
	a, err := u.dev.ReadAuto()
	if err != nil {
		s.log.Info("fan: no chip auto curve to capture", "id", id, "err", err)
		return
	}
	snap := &fan.Snapshot{AutoCurve: a, Chip: u.dev.Chip(), Channel: u.dev.Channel(), Device: u.dev.Path(), At: time.Now().UTC()}
	if err := s.updateChannel(id, func(ch *store.FanChannel) bool {
		if ch.BIOS != nil {
			return false
		}
		ch.BIOS = snap
		return true
	}); err != nil {
		s.log.Error("fan: save BIOS curve", "id", id, "err", err)
		return
	}
	s.log.Info("fan: BIOS curve captured", "id", id, "curve", snap.AutoCurve)
}

// prepareFanWrite persists the boot marker before any channel write. On error do not write
// to the channel, or fan-restore will skip it after a crash.
func (s *Service) prepareFanWrite(id string, fn func(*store.FanChannel)) error {
	if _, mark := s.fanWriteMark(fanChannel(s.st.Get(), id).WroteBootID); fn == nil && !mark {
		return nil // marker already on disk
	}
	return s.updateChannel(id, func(ch *store.FanChannel) bool {
		if fn != nil {
			fn(ch)
		}
		if b, ok := s.fanWriteMark(ch.WroteBootID); ok {
			ch.WroteBootID = b
		}
		return true
	})
}

func (s *Service) fanWriteMark(wrote string) (string, bool) {
	if s.bootErr != nil {
		return unknownBoot, wrote == ""
	}
	return s.bootID, wrote != s.bootID
}

func (s *Service) waitFan() {
	for _, u := range s.fans {
		if u.done != nil {
			<-u.done
		}
	}
}

func (s *Service) fanStatus(st store.State, u *fanUnit) fan.Status {
	out := u.ctl.Status()
	ch := fanChannel(st, u.id())
	out.Name, out.Mode, out.PresetID = ch.Name, ch.Active.Mode, ch.Active.PresetID
	return out
}

func (s *Service) fansStatus(st store.State) ([]fan.Status, fan.Status) {
	all := make([]fan.Status, 0, len(s.fans))
	for _, u := range s.fans {
		all = append(all, s.fanStatus(st, u))
	}
	compat := fan.Status{Source: fan.SourceTctl}
	if len(all) > 0 {
		compat = all[0]
	}
	for _, f := range all {
		if f.Connected {
			compat = f
			break
		}
	}
	return all, compat
}

func (s *Service) compatUnit() *fanUnit {
	for _, u := range s.fans {
		if u.ctl.Connected() {
			return u
		}
	}
	if len(s.fans) > 0 {
		return s.fans[0]
	}
	return nil
}

func (s *Service) benchFans() []bench.FanSample {
	var out []bench.FanSample
	for _, u := range s.fans {
		rpm, pct := u.ctl.Sample()
		if u.ctl.Connected() {
			out = append(out, bench.FanSample{ID: u.id(), RPM: rpm, Pct: pct})
		}
	}
	return out
}

func (s *Service) Fans() FansState {
	st := s.st.Get()
	out := FansState{
		Fans: make([]FanView, 0, len(s.fans)), Presets: st.FanPresets, Sources: fan.Sources,
		CurvePointsMin: fan.CurvePointsMin, CurvePointsMax: fan.CurvePointsMax,
	}
	for _, u := range s.fans {
		ch := fanChannel(st, u.id())
		out.Fans = append(out.Fans, FanView{Status: s.fanStatus(st, u), Active: ch.Active, BIOS: ch.BIOS, ChipCurve: u.chip})
	}
	return out
}

func (s *Service) Fan() FanState {
	st := s.st.Get()
	out := FanState{
		Status: fan.Status{Source: fan.SourceTctl}, Active: store.DefaultFanActive(), Presets: st.FanPresets,
		Sources: fan.Sources, CurvePointsMin: fan.CurvePointsMin, CurvePointsMax: fan.CurvePointsMax,
	}
	if u := s.compatUnit(); u != nil {
		ch := fanChannel(st, u.id())
		out.Status, out.Active, out.BIOS, out.ChipCurve = s.fanStatus(st, u), ch.Active, ch.BIOS, u.chip
	}
	return out
}

func (s *Service) SetCompatFanMode(ctx context.Context, req FanModeRequest) (FanState, error) {
	u := s.compatUnit()
	if u == nil {
		return FanState{}, ErrFanUnavailable
	}
	_, err := s.SetFanMode(ctx, u.id(), req)
	if err != nil && !isWriteError(err) {
		return FanState{}, err
	}
	return s.Fan(), err
}

func isWriteError(err error) bool {
	var fe *FanWriteError
	return errors.As(err, &fe)
}

func (s *Service) FanPresets() []store.FanPreset { return s.st.Get().FanPresets }

func (s *Service) SetFanMode(ctx context.Context, id string, req FanModeRequest) (FansState, error) {
	if len(s.fans) == 0 {
		return FansState{}, ErrFanUnavailable
	}
	u := s.unit(id)
	if u == nil {
		return FansState{}, ErrNotFound
	}
	active := store.FanActive{Config: req.Config.Normalize()}
	if req.PresetID != "" {
		p, ok := findFanPreset(s.st.Get().FanPresets, req.PresetID)
		if !ok {
			return FansState{}, ErrNotFound
		}
		if p.FanID != "" && p.FanID != id {
			return FansState{}, &ValidationError{Fields: []limits.FieldError{{Field: "presetId", Code: limits.CodeInvalid}}}
		}
		active = store.FanActive{Config: p.Config.Clone(), PresetID: p.ID}
	}
	if err := checkFanConfig(active.Config, u.chip); err != nil {
		return FansState{}, err
	}
	if err := s.applyFan(ctx, u, active); err != nil {
		return s.Fans(), err
	}
	return s.Fans(), nil
}

func (s *Service) RenameFan(id, name string) (FansState, error) {
	if s.unit(id) == nil {
		return FansState{}, ErrNotFound
	}
	name = strings.TrimSpace(name)
	if utf8.RuneCountInString(name) > NameMax {
		return FansState{}, &ValidationError{Fields: []limits.FieldError{{Field: "name", Code: limits.CodeInvalid, Min: 0, Max: NameMax}}}
	}
	if err := s.updateChannel(id, func(ch *store.FanChannel) bool { ch.Name = name; return true }); err != nil {
		return FansState{}, err
	}
	return s.Fans(), nil
}

func checkFanConfig(c fan.Config, chip bool) error {
	if errs := fan.ValidateConfig(c); len(errs) > 0 {
		return &ValidationError{Fields: errs}
	}
	if c.Mode == fan.ModeChip && !chip {
		return &ValidationError{Fields: []limits.FieldError{{Field: "mode", Code: CodeUnsupported}}}
	}
	return nil
}

func (s *Service) applyFan(ctx context.Context, u *fanUnit, active store.FanActive) error {
	s.fanMu.Lock()
	defer s.fanMu.Unlock()
	return s.applyFanLocked(ctx, u, active)
}

func (s *Service) applyFanLocked(ctx context.Context, u *fanUnit, active store.FanActive) error {
	if err := s.prepareFanWrite(u.id(), func(ch *store.FanChannel) {
		ch.Active, ch.Selected = active, true
	}); err != nil {
		return err
	}
	if err := u.ctl.Apply(ctx, active.Config); err != nil {
		return &FanWriteError{Err: err}
	}
	s.log.Info("fan: mode", "id", u.id(), "mode", active.Mode, "preset", active.PresetID)
	return nil
}

func (s *Service) applyLinkedFans(ctx context.Context, p store.Preset) {
	st := s.st.Get()
	for id := range p.Fans {
		u := s.unit(id)
		if u == nil {
			continue
		}
		active, ok := resolveChoice(st, id, p.Fans)
		if !ok {
			continue
		}
		if err := s.applyFan(ctx, u, active); err != nil {
			s.log.Error("fan: linked setting failed", "id", id, "preset", active.PresetID, "err", err)
		}
	}
}

func (s *Service) CreateFanPreset(name, fanID string, cfg fan.Config) (store.FanPreset, error) {
	name = strings.TrimSpace(name)
	cfg = cfg.Normalize()
	var created store.FanPreset
	err := s.st.Update(func(st *store.State) error {
		if err := s.checkFanPreset(st, "", fanID, &name, &cfg); err != nil {
			return err
		}
		id, err := newID()
		if err != nil {
			return err
		}
		created = store.FanPreset{ID: id, Name: name, FanID: fanID, Config: cfg.Clone()}
		st.FanPresets = append(st.FanPresets, created)
		return nil
	})
	return created, err
}

// A changed mode is applied immediately on every fan where this preset is selected.
func (s *Service) UpdateFanPreset(ctx context.Context, id string, name *string, cfg *fan.Config) (store.FanPreset, error) {
	if name != nil {
		n := strings.TrimSpace(*name)
		name = &n
	}
	if cfg != nil {
		c := cfg.Normalize()
		cfg = &c
	}
	var updated store.FanPreset
	var active []string
	err := s.st.Update(func(st *store.State) error {
		i := fanPresetIndex(st.FanPresets, id)
		if i < 0 {
			return ErrNotFound
		}
		if err := s.checkFanPreset(st, id, st.FanPresets[i].FanID, name, cfg); err != nil {
			return err
		}
		p := &st.FanPresets[i]
		if name != nil {
			p.Name = *name
		}
		if cfg != nil {
			p.Config = cfg.Clone()
			for fid, ch := range st.Fans {
				if ch.Active.PresetID == id {
					active = append(active, fid)
				}
			}
		}
		updated = *p
		updated.Config = p.Config.Clone()
		return nil
	})
	if err != nil {
		return store.FanPreset{}, err
	}
	var errs []error
	slices.Sort(active)
	for _, fid := range active {
		if u := s.unit(fid); u != nil {
			errs = append(errs, s.reapplyFanPreset(ctx, u, id))
		}
	}
	return updated, errors.Join(errs...)
}

// If the user picked something else meanwhile (or the preset was deleted), leave the
// channel alone. Under fanMu.
func (s *Service) reapplyFanPreset(ctx context.Context, u *fanUnit, id string) error {
	s.fanMu.Lock()
	defer s.fanMu.Unlock()
	st := s.st.Get()
	if fanChannel(st, u.id()).Active.PresetID != id {
		return nil
	}
	p, ok := findFanPreset(st.FanPresets, id)
	if !ok {
		return nil
	}
	return s.applyFanLocked(ctx, u, store.FanActive{Config: p.Config.Clone(), PresetID: id})
}

func (s *Service) DeleteFanPreset(id string) error {
	return s.st.Update(func(st *store.State) error {
		i := fanPresetIndex(st.FanPresets, id)
		if i < 0 {
			return ErrNotFound
		}
		st.FanPresets = append(st.FanPresets[:i], st.FanPresets[i+1:]...)
		for j := range st.Presets {
			maps.DeleteFunc(st.Presets[j].Fans, func(_ string, c store.FanChoice) bool { return c.PresetID == id })
			if len(st.Presets[j].Fans) == 0 {
				st.Presets[j].Fans = nil
			}
		}
		for fid, ch := range st.Fans {
			if ch.Active.PresetID == id {
				ch.Active.PresetID = ""
				st.Fans[fid] = ch
			}
		}
		return nil
	})
}

func (s *Service) checkFanPreset(st *store.State, id, fanID string, name *string, cfg *fan.Config) error {
	var errs []limits.FieldError
	if name != nil {
		if n := utf8.RuneCountInString(*name); n < nameMin || n > NameMax {
			errs = append(errs, limits.FieldError{Field: "name", Code: limits.CodeInvalid, Min: nameMin, Max: NameMax})
		}
	}
	chip := len(s.fans) == 0 // no fans, nothing to check against
	if fanID != "" {
		u := s.unit(fanID)
		if u == nil {
			errs = append(errs, limits.FieldError{Field: "fanId", Code: limits.CodeUnknown})
		} else {
			chip = u.chip
		}
	} else {
		for _, u := range s.fans {
			chip = chip || u.chip
		}
	}
	if cfg != nil {
		var ve *ValidationError
		if err := checkFanConfig(*cfg, chip); errors.As(err, &ve) {
			errs = append(errs, ve.Fields...)
		}
	}
	if len(errs) > 0 {
		return &ValidationError{Fields: errs}
	}
	if name != nil {
		for _, p := range st.FanPresets {
			if p.ID != id && strings.EqualFold(p.Name, *name) {
				return ErrNameTaken
			}
		}
	}
	return nil
}

func (s *Service) checkFanLinks(st *store.State, links map[string]store.FanChoice) []limits.FieldError {
	var errs []limits.FieldError
	for _, id := range slices.Sorted(maps.Keys(links)) {
		c := links[id]
		field := "fans." + id
		u := s.unit(id)
		if u == nil {
			errs = append(errs, limits.FieldError{Field: field, Code: limits.CodeUnknown})
			continue
		}
		a, ok := resolveChoice(*st, id, links)
		if !ok || (c.PresetID != "" && c.Mode != "") || (a.Mode == fan.ModeChip && !u.chip) {
			errs = append(errs, limits.FieldError{Field: field, Code: limits.CodeInvalid})
		}
	}
	return errs
}

func findFanPreset(ps []store.FanPreset, id string) (store.FanPreset, bool) {
	if i := fanPresetIndex(ps, id); i >= 0 {
		return ps[i], true
	}
	return store.FanPreset{}, false
}

func fanPresetIndex(ps []store.FanPreset, id string) int {
	for i, p := range ps {
		if p.ID == id {
			return i
		}
	}
	return -1
}
