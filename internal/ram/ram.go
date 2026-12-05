// Package ram looks after the memory of the Mister. Every agent runs in the
// same process, so memory is shared: the Go runtime gets a soft limit, and a
// new thread only starts while there is room for it, in the process and in
// the machine.
package ram

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"runtime/debug"
	"runtime/metrics"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	// With no limit in the config, the Mister takes 30% of the machine: the
	// browser and the embedding server run in processes of their own.
	autoShare = 0.30
	minLimit  = 256 << 20

	// A new thread waits when it would take the process past this share of
	// its limit.
	busyShare = 0.8

	// reclaimEvery spaces the forced collections: one costs a pause, and a
	// queue that waits for memory asks again every few seconds.
	reclaimEvery = 10 * time.Second
)

// System is the memory of the machine, from /proc/meminfo.
type System struct {
	Total     uint64
	Available uint64
}

// ReadSystem reads the memory of the machine. Linux only.
func ReadSystem() (System, error) {
	f, err := os.Open("/proc/meminfo")
	if err != nil {
		return System{}, fmt.Errorf("lendo a memória da máquina: %w", err)
	}
	defer f.Close()
	return parseMeminfo(f)
}

func parseMeminfo(r io.Reader) (System, error) {
	var s System
	scanner := bufio.NewScanner(r)
	for scanner.Scan() {
		name, rest, ok := strings.Cut(scanner.Text(), ":")
		if !ok {
			continue
		}
		var into *uint64
		switch name {
		case "MemTotal":
			into = &s.Total
		case "MemAvailable":
			into = &s.Available
		default:
			continue
		}
		kb, err := strconv.ParseUint(strings.TrimSuffix(strings.TrimSpace(rest), " kB"), 10, 64)
		if err != nil {
			return System{}, fmt.Errorf("/proc/meminfo: %s ilegível: %w", name, err)
		}
		*into = kb << 10
	}
	if err := scanner.Err(); err != nil {
		return System{}, err
	}
	if s.Total == 0 || s.Available == 0 {
		return System{}, errors.New("/proc/meminfo sem MemTotal ou MemAvailable")
	}
	return s, nil
}

// Limit is the memory limit of the process in bytes: mb from the config, or
// 30% of the machine when mb is 0. It is 0 (no limit) when mb is 0 and the
// machine could not be read.
func Limit(mb int, sys System, sysErr error) int64 {
	if mb > 0 {
		return int64(mb) << 20
	}
	if sysErr != nil || sys.Total == 0 {
		return 0
	}
	return max(int64(float64(sys.Total)*autoShare), minLimit)
}

// Apply sets limit as the soft memory limit of the Go runtime: near it the
// garbage collector works harder to stay under it. Nothing is refused or
// killed. A GOMEMLIMIT in the environment wins over limit. It returns the
// limit in force, math.MaxInt64 meaning none.
func Apply(limit int64) int64 {
	if os.Getenv("GOMEMLIMIT") != "" || limit <= 0 {
		return debug.SetMemoryLimit(-1)
	}
	debug.SetMemoryLimit(limit)
	return limit
}

// Guard decides whether one more thread fits.
type Guard struct {
	// Limit is the limit of the process, as Apply returned it.
	Limit int64
	// FreeMin is the share of the machine's RAM that must stay available
	// after the new thread, from 0 to 1.
	FreeMin float64
	// Used is the memory the process holds, measured the way the limit is.
	Used   func() uint64
	System func() (System, error)
	// Reclaim frees what the process no longer uses. Check calls it before
	// saying no, so memory the runtime merely kept does not count as taken.
	Reclaim func()
	// Now is the clock that spaces the collections; nil is time.Now.
	Now func() time.Time

	mu        sync.Mutex
	reclaimed time.Time
}

// NewGuard builds the guard of the process: limit as Apply returned it, and
// freeMinPct the percentage of the machine's RAM that must stay available.
func NewGuard(limit int64, freeMinPct int) *Guard {
	return &Guard{Limit: limit, FreeMin: float64(freeMinPct) / 100, Used: Used, System: ReadSystem, Reclaim: debug.FreeOSMemory}
}

// Check reports why a new thread that needs about need bytes does not fit,
// or nil when it does.
func (g *Guard) Check(need uint64) error {
	err := g.check(need)
	if err == nil || g.Reclaim == nil || !g.mayReclaim() {
		return err
	}
	g.Reclaim()
	return g.check(need)
}

func (g *Guard) mayReclaim() bool {
	now := time.Now
	if g.Now != nil {
		now = g.Now
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if !g.reclaimed.IsZero() && now().Sub(g.reclaimed) < reclaimEvery {
		return false
	}
	g.reclaimed = now()
	return true
}

func (g *Guard) check(need uint64) error {
	if g.Limit > 0 && g.Limit < math.MaxInt64 {
		if used := g.Used(); float64(used+need) >= busyShare*float64(g.Limit) {
			return fmt.Errorf("o Mister está usando %s, e com mais um thread (cerca de %s) passaria de %d%% do teto de %s",
				Format(used), Format(need), int(busyShare*100), Format(uint64(g.Limit)))
		}
	}
	// A machine that cannot be read does not stop the work.
	sys, err := g.System()
	if err != nil {
		return nil
	}
	if left := float64(sys.Available) - float64(need); left < g.FreeMin*float64(sys.Total) {
		return fmt.Errorf("a máquina está com %s de RAM livre, de %s, e precisa manter %d%% livre depois de mais um thread (cerca de %s)",
			Format(sys.Available), Format(sys.Total), int(g.FreeMin*100+0.5), Format(need))
	}
	return nil
}

// Used is the memory the Go runtime holds from the system, minus what it has
// already handed back: the measure the soft limit applies to.
func Used() uint64 {
	samples := []metrics.Sample{
		{Name: "/memory/classes/total:bytes"},
		{Name: "/memory/classes/heap/released:bytes"},
	}
	metrics.Read(samples)
	return samples[0].Value.Uint64() - samples[1].Value.Uint64()
}

// Format writes a size in MB, or GB from 1 GB up.
func Format(n uint64) string {
	if n >= 1<<30 {
		return fmt.Sprintf("%.1f GB", float64(n)/(1<<30))
	}
	return fmt.Sprintf("%d MB", n>>20)
}
