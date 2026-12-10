package services

import (
	"errors"
	"testing"
	"time"
)

// fakeEngineReadings replaces the process table: each pid answers with canned
// CPU seconds and resident memory.
func fakeEngineReadings(t *testing.T, cores int, times map[int][2]float64, memory map[int]uint64, children map[int][]int) {
	t.Helper()

	previousCores, previousTimes, previousMemory, previousTree :=
		logicalCores, processTimes, processMemory, treePIDs
	logicalCores = func() (int, error) { return cores, nil }
	processTimes = func(pid int) (float64, float64, error) {
		if reading, known := times[pid]; known {
			return reading[0], reading[1], nil
		}
		return 0, 0, errors.New("no such process")
	}
	processMemory = func(pid int) (uint64, error) {
		if bytes, known := memory[pid]; known {
			return bytes, nil
		}
		return 0, errors.New("no such process")
	}
	treePIDs = func(root int) ([]int, error) {
		return append([]int{root}, children[root]...), nil
	}
	t.Cleanup(func() {
		logicalCores, processTimes, processMemory, treePIDs =
			previousCores, previousTimes, previousMemory, previousTree
	})
}

func TestServiceUsageComputesTheDeltaBetweenSamples(t *testing.T) {
	database, _, _ := setup(t)
	supervisor := NewSupervisor(database, nil)

	live := &liveService{done: make(chan struct{}), pid: 4343}
	supervisor.mu.Lock()
	supervisor.runs["service-1"] = live
	supervisor.mu.Unlock()

	// The engine's tree: root 4343 with one child, 0.1 CPU seconds of work and
	// 48 MiB resident.
	fakeEngineReadings(t, 2,
		map[int][2]float64{4343: {0.04, 0.02}, 4344: {0.02, 0.02}},
		map[int]uint64{4343: 40 << 20, 4344: 8 << 20},
		map[int][]int{4343: {4344}},
	)
	supervisor.recordUsage("service-1", live, 4343)
	// Memory is a direct reading; CPU has no baseline on the first sample.
	if usage, measured := supervisor.usageOf("service-1"); !measured || usage.CPUPercent != 0 {
		t.Fatalf("first sample = %+v %v, want memory with zero CPU and no baseline", usage, measured)
	}

	time.Sleep(30 * time.Millisecond)
	fakeEngineReadings(t, 2,
		map[int][2]float64{4343: {0.07, 0.04}, 4344: {0.03, 0.02}},
		map[int]uint64{4343: 44 << 20, 4344: 8 << 20},
		map[int][]int{4343: {4344}},
	)
	supervisor.recordUsage("service-1", live, 4343)

	usage, measured := supervisor.usageOf("service-1")
	if !measured {
		t.Fatal("no reading after the second sample")
	}
	// 0.06 more CPU seconds over ~30 ms on 2 cores is a plausible share.
	if usage.CPUPercent < 20 || usage.CPUPercent > 500 {
		t.Fatalf("cpu = %v%%, want a share of 0.06s over ~30ms on 2 cores", usage.CPUPercent)
	}
	if usage.MemoryBytes != 52<<20 {
		t.Fatalf("memory = %d, want the tree's resident sum", usage.MemoryBytes)
	}
}

func TestProcessesReportsTheMeasuredUsageOfAService(t *testing.T) {
	database, projectID, root := setup(t)
	instance := create(t, database, root, projectID, "measured")
	// After the supervisor has reconciled, so the running mark stands.
	supervisor := NewSupervisor(database, nil)
	if _, err := database.Exec(`UPDATE services SET status = ?, pid = ? WHERE id = ?`, StatusRunning, 5151, instance.ID); err != nil {
		t.Fatalf("mark running: %v", err)
	}
	supervisor.mu.Lock()
	supervisor.runs[instance.ID] = &liveService{
		done:  make(chan struct{}),
		pid:   5151,
		usage: Usage{CPUPercent: 6.5, MemoryBytes: 64 << 20},
	}
	supervisor.mu.Unlock()

	service := &Service{database: database, supervisor: supervisor}
	processes, err := service.Processes(projectID)
	if err != nil {
		t.Fatalf("processes: %v", err)
	}
	if len(processes) != 1 {
		t.Fatalf("processes = %+v, want the running service", processes)
	}
	if !processes[0].Measured || processes[0].CPUPercent != 6.5 || processes[0].MemoryBytes != 64<<20 {
		t.Fatalf("process = %+v, want the measured reading", processes[0])
	}
}
