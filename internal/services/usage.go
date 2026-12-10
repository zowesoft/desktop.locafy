package services

import (
	"math"
	"time"

	"github.com/shirou/gopsutil/v4/cpu"
	"github.com/shirou/gopsutil/v4/process"
)

// EventUsage announces a changed per-service reading.
const EventUsage = "service:usage"

// Usage is what one running engine's process tree is consuming right now. CPU
// is normalized to the whole machine (100% = every core), the same scale the
// machine meter and the application sampler use.
type Usage struct {
	CPUPercent  float64
	MemoryBytes uint64
}

// cpuTimes is one sample of a pid's accumulated CPU seconds.
type cpuTimes struct {
	total float64
	at    time.Time
}

// Seams for tests: canned readings instead of a live process table.
var (
	// logicalCores normalizes a tree's CPU seconds to the machine scale.
	logicalCores = func() (int, error) { return cpu.Counts(true) }
	// processTimes reads a pid's accumulated user and system seconds.
	processTimes = func(pid int) (user float64, system float64, err error) {
		p, err := process.NewProcess(int32(pid))
		if err != nil {
			return 0, 0, err
		}
		times, err := p.Times()
		if err != nil {
			return 0, 0, err
		}
		return times.User, times.System, nil
	}
	// processMemory reads a pid's resident memory.
	processMemory = func(pid int) (uint64, error) {
		p, err := process.NewProcess(int32(pid))
		if err != nil {
			return 0, err
		}
		memory, err := p.MemoryInfo()
		if err != nil {
			return 0, err
		}
		return memory.RSS, nil
	}
	// treePIDs lists a root pid and everything below it. An engine is one
	// server process, so the tree is usually the root alone.
	treePIDs = func(root int) ([]int, error) {
		pids := []int{root}
		p, err := process.NewProcess(int32(root))
		if err != nil {
			return pids, nil
		}
		children, err := p.Children()
		if err != nil {
			return pids, nil
		}
		for _, child := range children {
			pids = append(pids, int(child.Pid))
		}
		return pids, nil
	}
)

// round1 keeps one decimal, the precision the machine meter reports at.
func round1(value float64) float64 {
	return math.Round(value*10) / 10
}

// recordUsage measures an engine's tree for one tick and stores the reading.
// It uses the same shape as the application sampler: the first sample after a
// start has no baseline and reports zero CPU, never a guess, while memory is a
// direct reading. The baseline is committed under the same lock that finalises
// a run, so a scan already in flight cannot restore one a stop has dropped.
func (s *Supervisor) recordUsage(id string, live *liveService, root int) {
	if root <= 0 {
		return
	}

	cores, err := logicalCores()
	if err != nil || cores <= 0 {
		return
	}

	pids, err := treePIDs(root)
	if err != nil {
		return
	}
	now := time.Now()
	total := 0.0
	memory := uint64(0)
	for _, pid := range pids {
		if user, system, err := processTimes(pid); err == nil {
			total += user + system
		}
		if bytes, err := processMemory(pid); err == nil {
			memory += bytes
		}
	}

	s.mu.Lock()
	if live.finalised {
		s.mu.Unlock()
		return
	}
	if s.cpuBaseline == nil {
		s.cpuBaseline = map[int]cpuTimes{}
	}
	var percent float64
	if previous, seen := s.cpuBaseline[root]; seen {
		wall := now.Sub(previous.at).Seconds()
		if wall > 0 {
			percent = round1((total - previous.total) / wall / float64(cores) * 100)
		}
	}
	s.cpuBaseline[root] = cpuTimes{total: total, at: now}

	usage := Usage{CPUPercent: percent, MemoryBytes: memory}
	changed := live.usage != usage
	if changed {
		live.usage = usage
	}
	s.mu.Unlock()

	if !changed || s.emit == nil {
		return
	}
	s.emit(EventUsage, map[string]any{
		"serviceId":   id,
		"cpuPercent":  usage.CPUPercent,
		"memoryBytes": usage.MemoryBytes,
	})
}

// dropUsageBaseline forgets a tree's CPU baseline when its process is gone, so
// a recycled pid never inherits the previous tenant's delta.
func (s *Supervisor) dropUsageBaseline(root int) {
	if root <= 0 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.cpuBaseline, root)
}

// usageOf returns the last measured usage of a running engine.
func (s *Supervisor) usageOf(id string) (Usage, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	live, ok := s.runs[id]
	if !ok || live.usage == (Usage{}) {
		return Usage{}, false
	}
	return live.usage, true
}
