//go:build linux

package bench_test

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"ryzen-admin/internal/bench"
)

// helperEnv marks the child test process that plays the "service".
const helperEnv = "BENCH_PDEATH_HELPER"

func TestStressNgDiesWithService(t *testing.T) {
	if path := os.Getenv(helperEnv); path != "" {
		r := bench.NewRunner(newStub(40, 70), bench.Options{StressNgPath: path, Second: 50 * time.Millisecond})
		if _, err := r.Start(context.Background(), bench.Request{Load: bench.LoadStressNg, Threads: bench.ThreadsOne, DurationSec: 600}, meta); err != nil {
			os.Exit(3)
		}
		select {} // wait for SIGKILL from the test
	}

	path, dir := fakeStressNg(t, "ok")
	helper := exec.Command(os.Args[0], "-test.run=^TestStressNgDiesWithService$")
	helper.Env = append(os.Environ(), helperEnv+"="+path)
	if err := helper.Start(); err != nil {
		t.Fatal(err)
	}
	pid := readPID(t, dir)
	_ = helper.Process.Kill()
	_ = helper.Wait()

	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		if !alive(pid) {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	_ = syscall.Kill(pid, syscall.SIGKILL)
	t.Fatalf("stress-ng (pid %d) outlived the service", pid)
}

// alive: not a zombie either (an orphan in a container may never be reaped).
func alive(pid int) bool {
	if err := syscall.Kill(pid, 0); errors.Is(err, syscall.ESRCH) {
		return false
	}
	stat, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "stat"))
	if err != nil {
		return false
	}
	// pid (comm) S ...: the state follows the last ")".
	s := string(stat)
	if i := strings.LastIndexByte(s, ')'); i >= 0 && i+2 < len(s) {
		return s[i+2] != 'Z' && s[i+2] != 'X'
	}
	return true
}
