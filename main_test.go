package main

import (
	"context"
	"io"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"ryzen-admin/internal/limits"
	"ryzen-admin/internal/store"
)

func TestLoadDotEnvDoesNotOverrideEnvironment(t *testing.T) {
	p := filepath.Join(t.TempDir(), ".env")
	content := "# comment\nADDR=:4000\nexport DATA_DIR=\"/srv/ryzen admin\"\n\nRYZENADJ_FAKE='1'\nBROKEN LINE\n"
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ADDR", ":5000")
	t.Setenv("DATA_DIR", "")
	os.Unsetenv("DATA_DIR")
	t.Setenv("RYZENADJ_FAKE", "")
	os.Unsetenv("RYZENADJ_FAKE")

	loaded, err := loadDotEnv(p)

	if err != nil || !loaded {
		t.Fatalf("loadDotEnv = %v, %v", loaded, err)
	}
	if got := os.Getenv("ADDR"); got != ":5000" {
		t.Errorf("ADDR = %q, environment must win", got)
	}
	if got := os.Getenv("DATA_DIR"); got != "/srv/ryzen admin" {
		t.Errorf("DATA_DIR = %q", got)
	}
	if got := os.Getenv("RYZENADJ_FAKE"); got != "1" {
		t.Errorf("RYZENADJ_FAKE = %q", got)
	}
}

func TestLoadDotEnvMissingFileIsFine(t *testing.T) {
	loaded, err := loadDotEnv(filepath.Join(t.TempDir(), ".env"))
	if err != nil || loaded {
		t.Fatalf("loadDotEnv(missing) = %v, %v", loaded, err)
	}
}

func TestConfigDefaults(t *testing.T) {
	for _, k := range []string{"ADDR", "DATA_DIR", "RYZENADJ_PATH", "RYZENADJ_FAKE"} {
		t.Setenv(k, "")
	}
	c := loadConfig()
	if c.Addr != ":3007" || c.DataDir == "" || c.Fake {
		t.Fatalf("config = %+v", c)
	}
	t.Setenv("RYZENADJ_FAKE", "1")
	t.Setenv("ADDR", ":9999")
	if c := loadConfig(); !c.Fake || c.Addr != ":9999" {
		t.Fatalf("config = %+v", c)
	}
}

// Otherwise the boot marker would stay on disk and the next start would wrongly conclude
// the offset crashed the host.
func TestServePortBusyWritesNoBootMarker(t *testing.T) {
	busy, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer busy.Close()

	dir := t.TempDir()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	n := -12
	if err := st.Update(func(s *store.State) error {
		s.Undervolt.Saved = &limits.Undervolt{CoAll: &n}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	err = serve(ctx, config{Addr: busy.Addr().String(), DataDir: dir, Fake: true}, log)
	if err == nil {
		t.Fatal("serve on a busy port must fail")
	}
	time.Sleep(100 * time.Millisecond) // let background work (if any) reach the disk

	again, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	u := again.Get().Undervolt
	if u.Boot != nil || u.LastSentAt != nil {
		t.Fatalf("failed start left boot marker %+v / sent at %v", u.Boot, u.LastSentAt)
	}
}
