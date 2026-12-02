//go:build unix

package bench_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"ryzen-admin/internal/bench"
)

func cpuTime(t *testing.T) time.Duration {
	t.Helper()
	var ru syscall.Rusage
	if err := syscall.Getrusage(syscall.RUSAGE_SELF, &ru); err != nil {
		t.Fatal(err)
	}
	return time.Duration(ru.Utime.Nano() + ru.Stime.Nano())
}

func TestBuiltinThreadsOccupyCPUs(t *testing.T) {
	n := runtime.NumCPU()
	if n < 2 {
		t.Skip("one CPU")
	}
	measure := func(threads bench.Threads) (workers int, ratio float64) {
		r := bench.NewRunner(newStub(40, 70), bench.Options{StressNgPath: noStressNg(t), Second: 25 * time.Millisecond})
		cpu0, wall0 := cpuTime(t), time.Now()
		run, err := r.Start(context.Background(), bench.Request{Load: bench.LoadBuiltin, Threads: threads, DurationSec: 10}, meta)
		if err != nil {
			t.Fatal(err)
		}
		waitDone(t, r, 15*time.Second)
		return run.Workers, float64(cpuTime(t)-cpu0) / float64(time.Since(wall0))
	}
	if w, ratio := measure(bench.ThreadsOne); w != 1 || ratio > 1.6 {
		t.Errorf("one thread: workers = %d, cpu/wall = %.2f", w, ratio)
	}
	// Compare with what the host actually gives right now (calibrated with n busy goroutines):
	// with other packages, containers or emulation running alongside, an absolute "0.5 × n"
	// bar is unreachable.
	var w int
	var ratio, avail float64
	for attempt := 0; attempt < 5; attempt++ {
		avail = availableParallelism(t, n)
		if avail < 1.5 {
			continue // the host is busy, nothing to compare with
		}
		w, ratio = measure(bench.ThreadsAll)
		if w != n || ratio >= avail*0.5 {
			break
		}
	}
	if avail < 1.5 {
		t.Skipf("host gives %.2f CPUs of %d right now, nothing to compare with", avail, n)
	}
	if w != n || ratio < avail*0.5 {
		t.Errorf("all threads: workers = %d, cpu/wall = %.2f, host gives %.2f of %d CPUs", w, ratio, avail, n)
	}
}

// availableParallelism: how many CPUs the host gives the process right now, measured with
// n goroutines busy for 100 ms.
func availableParallelism(t *testing.T, n int) float64 {
	t.Helper()
	stop := make(chan struct{})
	var wg sync.WaitGroup
	cpu0, wall0 := cpuTime(t), time.Now()
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			x := 0
			for {
				select {
				case <-stop:
					return
				default:
				}
				for k := 0; k < 1000; k++ {
					x += k
				}
			}
		}()
	}
	time.Sleep(100 * time.Millisecond)
	close(stop)
	wg.Wait()
	return float64(cpuTime(t)-cpu0) / float64(time.Since(wall0))
}

// fakeStressNg writes a stress-ng stand-in: records args and pid, runs until SIGINT/SIGTERM
// and prints fixture metrics.
func fakeStressNg(t *testing.T, mode string) (path, dir string) {
	t.Helper()
	dir = t.TempDir()
	fixture, err := filepath.Abs("testdata/stress-ng_metrics_0.19.txt")
	if err != nil {
		t.Fatal(err)
	}
	script := `#!/bin/sh
trap 'cat "` + fixture + `"; exit 0' INT TERM
echo "$@" > "` + dir + `/args"
echo $$ > "` + dir + `/pid"
if [ "` + mode + `" = self ]; then
  cat "` + fixture + `"
  exit 0
fi
if [ "` + mode + `" = fail ]; then
  echo "stress-ng: error: [1] cpu: unknown method" >&2
  exit 2
fi
sleep 30 &
echo $! > "` + dir + `/worker"
wait
`
	path = filepath.Join(dir, "stress-ng")
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return path, dir
}

func readPID(t *testing.T, dir string) int { return readPIDFile(t, dir, "pid") }

// worker is the stub's child, like real stress-ng's --cpu N children.
func readPIDFile(t *testing.T, dir, name string) int {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		if b, err := os.ReadFile(filepath.Join(dir, name)); err == nil && len(b) > 1 {
			pid, err := strconv.Atoi(strings.TrimSpace(string(b)))
			if err == nil {
				return pid
			}
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("stress-ng did not start")
	return 0
}

func TestStressNgRunAndStop(t *testing.T) {
	path, dir := fakeStressNg(t, "ok")
	r := bench.NewRunner(newStub(40, 70), bench.Options{StressNgPath: path, Second: 20 * time.Millisecond})
	if !r.StressNgAvailable() {
		t.Fatal("stress-ng must be available")
	}
	run, err := r.Start(context.Background(), bench.Request{Load: bench.LoadStressNg, Threads: bench.ThreadsOne, DurationSec: 600}, meta)
	if err != nil {
		t.Fatal(err)
	}
	pid := readPID(t, dir)
	worker := readPIDFile(t, dir, "worker")
	args, _ := os.ReadFile(filepath.Join(dir, "args"))
	if got := strings.TrimSpace(string(args)); got != "--cpu 1 --metrics-brief --timeout 600s" {
		t.Errorf("args = %q", got)
	}
	if run.Workers != 1 {
		t.Errorf("workers = %d", run.Workers)
	}

	time.Sleep(50 * time.Millisecond)
	began := time.Now()
	if err := r.Stop(); err != nil {
		t.Fatal(err)
	}
	if took := time.Since(began); took > 15*time.Second {
		t.Fatalf("stop took %v", took)
	}
	sum := r.Snapshot(0).Summary
	if sum == nil || sum.StopReason != "stopped" || sum.Score != 180.85 || sum.ScoreUnit != "bogo ops/s" {
		t.Fatalf("summary = %+v", sum)
	}
	for _, s := range r.Snapshot(0).Samples {
		if s.Rate != nil {
			t.Fatalf("stress-ng samples have no per-second rate, got %v", *s.Rate)
		}
	}
	if err := syscall.Kill(pid, 0); !errors.Is(err, syscall.ESRCH) {
		t.Errorf("stress-ng process still alive after stop: %v", err)
	}
	// The worker (sleep, which ignores SIGINT) is gone too; init reaps the orphan quickly.
	deadline := time.Now().Add(15 * time.Second)
	for syscall.Kill(worker, 0) == nil && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if err := syscall.Kill(worker, 0); !errors.Is(err, syscall.ESRCH) {
		t.Errorf("stress-ng worker %d still alive after stop: %v", worker, err)
	}
}

func TestStressNgCompletesWithAllThreads(t *testing.T) {
	path, dir := fakeStressNg(t, "self")
	r := bench.NewRunner(newStub(40, 70), bench.Options{StressNgPath: path, Second: 30 * time.Millisecond})
	if _, err := r.Start(context.Background(), bench.Request{Load: bench.LoadStressNg, Threads: bench.ThreadsAll, DurationSec: 600}, meta); err != nil {
		t.Fatal(err)
	}
	sum := waitDone(t, r, 15*time.Second)
	args, _ := os.ReadFile(filepath.Join(dir, "args"))
	if want := "--cpu " + strconv.Itoa(runtime.NumCPU()) + " --metrics-brief --timeout 600s"; strings.TrimSpace(string(args)) != want {
		t.Errorf("args = %q, want %q", args, want)
	}
	if sum.StopReason != "completed" || sum.Score != 180.85 {
		t.Fatalf("summary = %+v", sum)
	}
}

func TestStressNgFailureIsError(t *testing.T) {
	path, _ := fakeStressNg(t, "fail")
	r := bench.NewRunner(newStub(40, 70), bench.Options{StressNgPath: path, Second: 10 * time.Millisecond})
	if _, err := r.Start(context.Background(), bench.Request{Load: bench.LoadStressNg, Threads: bench.ThreadsOne, DurationSec: 600}, meta); err != nil {
		t.Fatal(err)
	}
	sum := waitDone(t, r, 15*time.Second)
	if sum.StopReason != "error" || !strings.Contains(sum.Error, "unknown method") {
		t.Fatalf("summary = %+v", sum)
	}
}

func TestFakeModeDoesNotLoadCPU(t *testing.T) {
	adj := newStub(40, 70)
	r := bench.NewRunner(adj, bench.Options{Fake: true, StressNgPath: noStressNg(t), Second: 20 * time.Millisecond})
	cpu0 := cpuTime(t)
	wall0 := time.Now()
	run, err := r.Start(context.Background(), bench.Request{Load: bench.LoadBuiltin, Threads: bench.ThreadsAll, DurationSec: 10}, meta)
	if err != nil {
		t.Fatal(err)
	}
	sum := waitDone(t, r, 15*time.Second)
	wall := time.Since(wall0)
	if used := cpuTime(t) - cpu0; used > wall/2 {
		t.Errorf("fake run used %v CPU in %v wall, want almost none", used, wall)
	}
	if run.Workers != runtime.NumCPU() || sum.StopReason != "completed" || sum.Score <= 0 {
		t.Errorf("workers = %d reason = %q score = %v", run.Workers, sum.StopReason, sum.Score)
	}
	adj.mu.Lock()
	defer adj.mu.Unlock()
	if len(adj.loads) != 2 || !adj.loads[0] || adj.loads[1] {
		t.Errorf("SetLoad calls = %v, want [true false]", adj.loads)
	}
}
