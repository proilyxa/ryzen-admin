package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"ryzen-admin/internal/bench"
	"ryzen-admin/internal/core"
	"ryzen-admin/internal/cpufreq"
	"ryzen-admin/internal/fan"
	"ryzen-admin/internal/ryzenadj"
	"ryzen-admin/internal/store"
	"ryzen-admin/internal/web"
)

// infoTTL lets several tabs share one `ryzenadj --info`; just under the benchmark's 1 s
// sample period so samples never get a stale value.
const infoTTL = 900 * time.Millisecond

type config struct {
	Addr, DataDir, RyzenadjPath string
	StressNgPath                string
	HwmonRoot                   string
	Fake                        bool
}

func main() {
	log := slog.New(slog.NewTextHandler(os.Stdout, nil))
	slog.SetDefault(log)

	// Variables already set in the environment win over .env.
	if dir := exeDir(); dir != "" {
		envFile := filepath.Join(dir, ".env")
		loaded, err := loadDotEnv(envFile)
		if err != nil {
			log.Error("load env file", "path", envFile, "err", err)
			os.Exit(1)
		}
		if loaded {
			log.Info("env file loaded", "path", envFile)
		}
	}
	cfg := loadConfig()

	// ExecStopPost: hand the fans back to the chip after any stop or crash.
	if len(os.Args) > 1 && os.Args[1] == "fan-restore" {
		if err := fanRestore(cfg, log); err != nil {
			log.Error("fan-restore failed", "err", err)
			os.Exit(1)
		}
		return
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := serve(ctx, cfg, log); err != nil {
		log.Error("ryzen-admin stopped", "err", err)
		stop()
		os.Exit(1)
	}
}

func serve(ctx context.Context, cfg config, log *slog.Logger) error {
	var adj ryzenadj.Adjuster
	if cfg.Fake {
		adj = ryzenadj.NewFake()
		log.Warn("RYZENADJ_FAKE=1: demo mode, ryzenadj is simulated")
	} else {
		adj = ryzenadj.NewCLI(cfg.RyzenadjPath)
		log.Info("ryzenadj", "path", cfg.RyzenadjPath)
	}
	adj = ryzenadj.NewSerialized(adj, infoTTL)

	st, err := store.Open(cfg.DataDir)
	if err != nil {
		return fmt.Errorf("open state in %s: %w", cfg.DataDir, err)
	}
	log.Info("state", "dir", cfg.DataDir)

	// Port first: at startup the service sends the saved undervolt and writes the boot marker;
	// failing to start afterwards would leave the marker and fake a crash on the next start.
	ln, err := net.Listen("tcp", cfg.Addr)
	if err != nil {
		return fmt.Errorf("listen %s: %w", cfg.Addr, err)
	}

	// HTTP stops first, then the service loop hands the fans back to the chip; the other way
	// round a late PUT /api/fan/mode could write a manual speed after the restore. Hence the
	// service has its own context.
	svcCtx, cancelSvc := context.WithCancel(context.WithoutCancel(ctx))
	defer cancelSvc()
	svc := core.New(adj, st, log, core.WithBench(bench.Options{StressNgPath: cfg.StressNgPath}), core.WithFans(fanDevices(cfg, adj, log), fan.Options{}),
		core.WithCPUFreq(cpuFreq(cfg, log)))
	runDone := make(chan struct{})
	go func() {
		defer close(runDone)
		svc.Run(svcCtx)
	}()

	srv := &http.Server{
		Addr:              cfg.Addr,
		Handler:           web.New(svc, log),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       120 * time.Second,
	}
	httpDone := make(chan struct{})
	go func() {
		defer close(httpDone)
		<-ctx.Done()
		shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutCtx)
	}()

	log.Info("ryzen-admin listening", "addr", cfg.Addr)
	serveErr := srv.Serve(ln)
	// Wait for Shutdown to drain handlers (up to 5 s). A late handler cannot touch a fan: the
	// stopped controller returns fan.ErrStopped.
	if errors.Is(serveErr, http.ErrServerClosed) {
		<-httpDone
	}
	cancelSvc()
	select {
	case <-runDone:
	case <-time.After(5 * time.Second):
		log.Warn("shutdown: service loop did not stop in time")
	}
	if serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
		return fmt.Errorf("serve %s: %w", cfg.Addr, serveErr)
	}
	return nil
}

// fanDevices returns nil if there are no fans, which hides the fan UI.
func fanDevices(cfg config, adj ryzenadj.Adjuster, log *slog.Logger) []fan.Device {
	if cfg.Fake {
		return fan.NewFakes(func() (float64, bool) {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			info, err := adj.Info(ctx)
			if err != nil || info.Live.TctlC == nil {
				return 0, false
			}
			return *info.Live.TctlC, true
		})
	}
	root := cfg.HwmonRoot
	if root == "" {
		root = fan.DefaultRoot
	}
	devs, err := fan.DiscoverAll(root)
	if err != nil {
		log.Info("fan: not found, fan control disabled (install the it87 driver, see README)", "root", root, "err", err)
		return nil
	}
	for _, d := range devs {
		log.Info("fan", "id", d.ID())
	}
	return devs
}

func cpuFreq(cfg config, log *slog.Logger) *cpufreq.Controller {
	if cfg.Fake {
		return cpufreq.New(cpufreq.NewFake())
	}
	c := cpufreq.New(cpufreq.DirFS(cpufreq.DefaultRoot))
	if st := c.Read(); st.Available {
		log.Info("cpufreq", "driver", st.Driver, "policies", st.Policies, "profiles", st.Profiles)
	} else {
		log.Info("cpufreq: not found, frequency tab disabled", "root", cpufreq.DefaultRoot)
	}
	return c
}

// An empty value counts as unset.
func loadConfig() config {
	c := config{
		Addr:         os.Getenv("ADDR"),
		DataDir:      os.Getenv("DATA_DIR"),
		RyzenadjPath: ryzenadj.ResolvePath(os.Getenv("RYZENADJ_PATH")),
		StressNgPath: os.Getenv("STRESS_NG_PATH"),
		Fake:         os.Getenv("RYZENADJ_FAKE") == "1",
	}
	if c.Addr == "" {
		c.Addr = ":3007"
	}
	if c.DataDir == "" {
		c.DataDir = exeDir()
	}
	if c.DataDir == "" {
		c.DataDir = "."
	}
	return c
}

func exeDir() string {
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		exe = resolved
	}
	return filepath.Dir(exe)
}

// loadDotEnv sets only variables not already in the environment.
func loadDotEnv(path string) (bool, error) {
	f, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer f.Close()

	sc := bufio.NewScanner(f)
	for n := 1; sc.Scan(); n++ {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		line = strings.TrimPrefix(line, "export ")
		key, val, ok := strings.Cut(line, "=")
		key = strings.TrimSpace(key)
		if !ok || key == "" || strings.ContainsAny(key, " \t") {
			slog.Warn("env file: skipped malformed line", "path", path, "line", n)
			continue
		}
		val = strings.TrimSpace(val)
		if len(val) >= 2 && (val[0] == '"' || val[0] == '\'') && val[len(val)-1] == val[0] {
			val = val[1 : len(val)-1]
		}
		if _, set := os.LookupEnv(key); set {
			continue
		}
		if err := os.Setenv(key, val); err != nil {
			return true, fmt.Errorf("set %s: %w", key, err)
		}
	}
	return true, sc.Err()
}

// fanRestore (ExecStopPost) hands back to the chip every channel the service touched,
// using its BIOS snapshot. If state.json is unreadable, every channel in manual mode is
// handed back. One channel failing does not stop the others.
func fanRestore(cfg config, log *slog.Logger) error {
	if cfg.Fake {
		log.Info("fan-restore: demo mode, hwmon is not touched")
		return nil
	}
	root := cfg.HwmonRoot
	if root == "" {
		root = fan.DefaultRoot
	}
	devs, err := fan.DiscoverAll(root)
	if errors.Is(err, fan.ErrNotFound) {
		log.Info("fan-restore: no fan found, nothing to restore")
		return nil
	}
	if err != nil {
		return err
	}
	var errs []error
	restore := func(dev fan.Device, snap *fan.Snapshot) {
		if err := fan.RestoreBIOS(dev, snap); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", dev.ID(), err))
			return
		}
		log.Info("fan-restore: fan handed to the chip", "id", dev.ID(), "biosCurve", snap != nil)
	}
	st, err := store.Read(cfg.DataDir)
	if err != nil {
		log.Warn("fan-restore: state not readable, handing every manual channel to the chip as is", "err", err)
		for _, dev := range devs {
			if r, rerr := dev.Read(); rerr != nil || r.Enable == 1 {
				restore(dev, nil)
			}
		}
		return errors.Join(errs...)
	}
	// Match by (device path, channel number): the second identical chip's id may have changed
	// since the last start.
	touched := map[string]*fan.Snapshot{}
	byKey := map[string]string{}
	for _, d := range devs {
		if k := fan.ChannelKey(d.Path(), d.Channel()); k != "" {
			byKey[k] = d.ID()
		}
	}
	for id, ch := range st.Fans {
		if ch.WroteBootID == "" {
			continue
		}
		if to, ok := byKey[fan.ChannelKey(ch.Device, fan.ChannelOfID(id))]; ok {
			id = to
		}
		touched[id] = ch.BIOS
	}
	if l := st.LegacyFan; l != nil {
		target := fan.Primary(devs)
		if l.BIOS != nil {
			for _, d := range devs {
				if d.Chip() == l.BIOS.Chip && d.Channel() == l.BIOS.Channel {
					target = d
				}
			}
		}
		if _, ok := touched[target.ID()]; !ok {
			touched[target.ID()] = l.BIOS
		}
	}
	for _, dev := range devs {
		if snap, ok := touched[dev.ID()]; ok {
			restore(dev, snap)
		}
	}
	if err := errors.Join(errs...); err != nil {
		return fmt.Errorf("fan-restore: %w", err)
	}
	return nil
}
