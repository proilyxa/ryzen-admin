package bench

import (
	"bytes"
	"fmt"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"ryzen-admin/internal/ryzenadj"
)

type load interface {
	// false: no counter (stress-ng)
	ops() (uint64, bool)
	// closed when the load ends on its own (stress-ng); nil for the others
	finished() <-chan struct{}
	stop() loadResult
}

type loadResult struct {
	ops   uint64
	score float64 // ≥0: computed by the load (stress-ng); <0: compute from ops
	unit  string
	err   string
}

// ~tens of microseconds between stop-flag checks
const chunk = 1 << 14

type builtinLoad struct {
	stopFlag atomic.Bool
	counts   []paddedCounter
	wg       sync.WaitGroup
}

// paddedCounter sits on its own cache line so threads don't contend.
type paddedCounter struct {
	n atomic.Uint64
	_ [56]byte
}

var sink atomic.Uint64 // keeps the result so the compiler does not drop the computation

func startBuiltin(workers int) load {
	l := &builtinLoad{counts: make([]paddedCounter, workers)}
	for i := range workers {
		l.wg.Add(1)
		go l.work(i)
	}
	return l
}

// One xorshift64 step with a multiply per op: ops/s is reproducible on the same CPU and
// frequency.
func (l *builtinLoad) work(i int) {
	defer l.wg.Done()
	x := uint64(i+1) * 0x9E3779B97F4A7C15
	for !l.stopFlag.Load() {
		for range chunk {
			x ^= x << 13
			x ^= x >> 7
			x ^= x << 17
			x = x*0x2545F4914F6CDD1D + 1
		}
		l.counts[i].n.Add(chunk)
	}
	sink.Add(x)
}

func (l *builtinLoad) ops() (uint64, bool) {
	var total uint64
	for i := range l.counts {
		total += l.counts[i].n.Load()
	}
	return total, true
}

func (l *builtinLoad) finished() <-chan struct{} { return nil }

func (l *builtinLoad) stop() loadResult {
	l.stopFlag.Store(true)
	l.wg.Wait()
	n, _ := l.ops()
	return loadResult{ops: n, score: -1, unit: UnitOps}
}

const maxOutput = 64 << 10

type stressNgLoad struct {
	cmd      *exec.Cmd
	out      *lockedBuffer
	done     chan struct{}
	waitErr  error
	stopping atomic.Bool
}

func startStressNg(path string, workers, durationSec int) (load, error) {
	cmd := exec.Command(path, "--cpu", strconv.Itoa(workers), "--metrics-brief", "--timeout", strconv.Itoa(durationSec)+"s")
	out := &lockedBuffer{}
	cmd.Stdout, cmd.Stderr = out, out
	cmd.WaitDelay = time.Second
	setProcessGroup(cmd)
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("start stress-ng: %w", err)
	}
	l := &stressNgLoad{cmd: cmd, out: out, done: make(chan struct{})}
	go func() {
		l.waitErr = cmd.Wait()
		close(l.done)
	}()
	return l, nil
}

func (l *stressNgLoad) ops() (uint64, bool)       { return 0, false }
func (l *stressNgLoad) finished() <-chan struct{} { return l.done }

// SIGINT lets stress-ng print metrics; SIGKILL after 1.5 s.
func (l *stressNgLoad) stop() loadResult {
	select {
	case <-l.done:
	default:
		l.stopping.Store(true)
		signalGroup(l.cmd, false)
		select {
		case <-l.done:
		case <-time.After(1500 * time.Millisecond):
			signalGroup(l.cmd, true)
			<-l.done
		}
	}
	// Kill any leftover child processes too.
	signalGroup(l.cmd, true)
	output := l.out.String()
	res := loadResult{score: -1, unit: UnitBogoOps}
	if score, ok := parseStressNgScore(output); ok {
		res.score = score
	}
	if l.waitErr != nil && !l.stopping.Load() {
		res.err = tail(output, l.waitErr)
	}
	if res.score < 0 {
		res.score = 0
	}
	return res
}

// The "bogo ops/s (real time)" column of the cpu stressor line:
// `stress-ng: metrc: [pid] cpu  <bogo ops> <real> <usr> <sys> <bogo ops/s real> <bogo ops/s usr+sys>`
// (older versions print "info:" instead of "metrc:"; the fixture is 0.19.02 output).
func parseStressNgScore(out string) (float64, bool) {
	for line := range strings.Lines(out) {
		_, rest, ok := strings.Cut(line, "] ")
		if !ok {
			continue
		}
		fields := strings.Fields(rest)
		if len(fields) < 6 || fields[0] != "cpu" {
			continue
		}
		var nums []float64
		for _, f := range fields[1:] {
			v, err := strconv.ParseFloat(f, 64)
			if err != nil {
				break
			}
			nums = append(nums, v)
		}
		if len(nums) >= 5 {
			return nums[4], true
		}
	}
	return 0, false
}

func tail(out string, err error) string {
	out = strings.TrimSpace(out)
	if out == "" {
		return err.Error()
	}
	if r := []rune(out); len(r) > 500 {
		out = string(r[len(r)-500:])
	}
	return out
}

type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if room := maxOutput - b.buf.Len(); room > 0 {
		b.buf.Write(p[:min(len(p), room)])
	}
	return len(p), nil
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

const (
	fakeOpsPerWorker  = 2.5e8
	fakeBogoPerWorker = 1500
)

type fakeLoad struct {
	adj     ryzenadj.Adjuster
	began   time.Time
	perSec  float64
	unit    string
	scoreOf func(elapsed time.Duration) float64
}

func startFake(a ryzenadj.Adjuster, workers int, kind Load) load {
	if ls, ok := a.(ryzenadj.LoadSimulator); ok {
		ls.SetLoad(true)
	}
	l := &fakeLoad{adj: a, began: time.Now(), perSec: fakeOpsPerWorker * float64(workers), unit: UnitOps}
	if kind == LoadStressNg {
		l.perSec, l.unit = fakeBogoPerWorker*float64(workers), UnitBogoOps
	}
	return l
}

func (l *fakeLoad) ops() (uint64, bool) {
	jitter := 1 + 0.02*(rand.Float64()-0.5)
	return uint64(l.perSec * time.Since(l.began).Seconds() * jitter), true
}

func (l *fakeLoad) finished() <-chan struct{} { return nil }

func (l *fakeLoad) stop() loadResult {
	if ls, ok := l.adj.(ryzenadj.LoadSimulator); ok {
		ls.SetLoad(false)
	}
	n, _ := l.ops()
	return loadResult{ops: n, score: -1, unit: l.unit}
}

// scaling_cur_freq is in kHz.
func readFreqMHz(glob string) *float64 {
	paths, err := filepath.Glob(glob)
	if err != nil || len(paths) == 0 {
		return nil
	}
	var sum float64
	var n int
	for _, p := range paths {
		raw, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		khz, err := strconv.ParseFloat(strings.TrimSpace(string(raw)), 64)
		if err != nil || khz <= 0 {
			continue
		}
		sum += khz
		n++
	}
	if n == 0 {
		return nil
	}
	v := round(sum/float64(n)/1000, 0)
	return &v
}

// fakeFreqMHz is used when there is no real cpufreq (macOS demo).
func fakeFreqMHz() *float64 {
	v := round(3800+200*rand.Float64(), 0)
	return &v
}
