package server

import (
	"context"
	"testing"
	"time"

	"github.com/Autumn-27/artex/agent"
)

// liveWorkerSeqs returns the seq ids of a task's live worker handles, in order.
func liveWorkerSeqs(e *Engine, taskID string) []int {
	e.runtimeMu.Lock()
	defer e.runtimeMu.Unlock()
	rt := e.runtimes[taskID]
	if rt == nil {
		return nil
	}
	out := make([]int, len(rt.workers))
	for i, h := range rt.workers {
		out[i] = h.seq
	}
	return out
}

// TestTaskWorkerOverrideResolution checks the per-task worker count resolution:
// a set override wins, clearing it falls back to the global setting, and a value
// over the cap is clamped.
func TestTaskWorkerOverrideResolution(t *testing.T) {
	m, task, _ := planningLoopFixture(t)

	if got, ok := m.TaskWorkerOverride(task.ID); ok {
		t.Fatalf("new task already has an override: %d", got)
	}
	if got, want := m.WorkersForTask(task.ID), m.Workers(); got != want {
		t.Fatalf("WorkersForTask without override = %d, want global %d", got, want)
	}

	if err := m.SetTaskWorkerOverride(task.ID, 5); err != nil {
		t.Fatal(err)
	}
	if got, ok := m.TaskWorkerOverride(task.ID); !ok || got != 5 {
		t.Fatalf("override after set = (%d,%v), want (5,true)", got, ok)
	}
	if got := m.WorkersForTask(task.ID); got != 5 {
		t.Fatalf("WorkersForTask with override = %d, want 5", got)
	}

	// Over the cap is clamped to maxTaskWorkers.
	if err := m.SetTaskWorkerOverride(task.ID, maxTaskWorkers+100); err != nil {
		t.Fatal(err)
	}
	if got := m.WorkersForTask(task.ID); got != maxTaskWorkers {
		t.Fatalf("WorkersForTask over cap = %d, want %d", got, maxTaskWorkers)
	}

	// Clearing (<=0) falls back to the global setting.
	if err := m.SetTaskWorkerOverride(task.ID, 0); err != nil {
		t.Fatal(err)
	}
	if _, ok := m.TaskWorkerOverride(task.ID); ok {
		t.Fatal("override not cleared")
	}
	if got, want := m.WorkersForTask(task.ID), m.Workers(); got != want {
		t.Fatalf("WorkersForTask after clear = %d, want global %d", got, want)
	}
}

// TestReconcileTaskWorkersElastic drives the live worker pool up and down and
// checks: grow spawns to the target, shrink retires the highest-seq workers
// (lowest remain), a regrow never reuses a retired seq, and clearing the override
// falls back to the global count. It ends with StopTask to prove the spawned
// goroutines exit (no WaitGroup leak or panic); run with -race.
func TestReconcileTaskWorkersElastic(t *testing.T) {
	m, task, e := planningLoopFixture(t)
	e.idlePoll = 20 * time.Millisecond // retired idle workers re-check retire promptly
	e.SetAuthoritativeAgentResolver(func(*Task) (*agent.Planner, *agent.Worker) { return nil, &agent.Worker{} })

	// Seed a runtime for the task, as runAdmitted would before its first reconcile.
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	e.deleteMu.RLock()
	rt := e.registerTaskRoutines(ctx, task.ID, 0)
	e.deleteMu.RUnlock()
	if rt == nil {
		t.Fatal("no runtime registered")
	}

	equalInts := func(got []int, want ...int) bool {
		if len(got) != len(want) {
			return false
		}
		for i := range got {
			if got[i] != want[i] {
				return false
			}
		}
		return true
	}

	// Grow from zero to 1, then to 4 (seqs 1..4).
	if err := m.SetTaskWorkerOverride(task.ID, 1); err != nil {
		t.Fatal(err)
	}
	e.reconcileTaskWorkers(task)
	if got := liveWorkerSeqs(e, task.ID); !equalInts(got, 1) {
		t.Fatalf("grow to 1: seqs=%v, want [1]", got)
	}
	if err := m.SetTaskWorkerOverride(task.ID, 4); err != nil {
		t.Fatal(err)
	}
	e.reconcileTaskWorkers(task)
	if got := liveWorkerSeqs(e, task.ID); !equalInts(got, 1, 2, 3, 4) {
		t.Fatalf("grow to 4: seqs=%v, want [1 2 3 4]", got)
	}

	// Shrink to 2: the two highest-seq (3,4) retire; the lowest (1,2) remain.
	if err := m.SetTaskWorkerOverride(task.ID, 2); err != nil {
		t.Fatal(err)
	}
	e.reconcileTaskWorkers(task)
	if got := liveWorkerSeqs(e, task.ID); !equalInts(got, 1, 2) {
		t.Fatalf("shrink to 2: seqs=%v, want [1 2]", got)
	}

	// Regrow to 3: the new worker gets a fresh monotonic seq (5), never reusing 3/4.
	if err := m.SetTaskWorkerOverride(task.ID, 3); err != nil {
		t.Fatal(err)
	}
	e.reconcileTaskWorkers(task)
	if got := liveWorkerSeqs(e, task.ID); !equalInts(got, 1, 2, 5) {
		t.Fatalf("regrow to 3: seqs=%v, want [1 2 5] (no seq reuse)", got)
	}

	// Clearing the override falls back to the global worker count.
	if err := m.SetTaskWorkerOverride(task.ID, 0); err != nil {
		t.Fatal(err)
	}
	e.reconcileTaskWorkers(task)
	if got, want := len(liveWorkerSeqs(e, task.ID)), m.Workers(); got != want {
		t.Fatalf("after clearing override: %d live workers, want global %d", got, want)
	}

	// StopTask must cancel and join every spawned worker without panic or hang.
	done := make(chan struct{})
	go func() { e.StopTask(task.ID); close(done) }()
	select {
	case <-done:
	case <-time.After(20 * time.Second):
		t.Fatal("StopTask did not return: a worker goroutine leaked")
	}
}
