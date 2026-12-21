package task

import (
	"sync/atomic"
	"testing"
	"time"
)

func TestRunTaskZeroIntervalSkipsRunOnStart(t *testing.T) {
	const name = "test_zero_skip_run_on_start"
	var runs atomic.Int32
	Register(name, 0, true, func() {
		runs.Add(1)
	})
	t.Cleanup(func() { Unregister(name) })

	tasksMu.RLock()
	entry := tasks[name]
	tasksMu.RUnlock()

	done := make(chan struct{})
	go func() {
		defer close(done)
		runTask(entry)
	}()
	t.Cleanup(func() {
		Unregister(name)
		<-done
	})

	time.Sleep(60 * time.Millisecond)
	if got := runs.Load(); got != 0 {
		t.Fatalf("interval=0 task executed %d times on start, want 0", got)
	}
	if interval, ok := Interval(name); !ok || interval != 0 {
		t.Fatalf("Interval(%q) = (%v, %v), want (0, true)", name, interval, ok)
	}

	// 恢复为正数间隔后应正常按周期触发。
	Update(name, 20*time.Millisecond)
	deadline := time.Now().Add(500 * time.Millisecond)
	for time.Now().Before(deadline) {
		if runs.Load() > 0 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("resumed task never executed after updating interval to 20ms")
}

func TestRunTaskPositiveIntervalRunsOnStart(t *testing.T) {
	const name = "test_positive_run_on_start"
	ran := make(chan struct{}, 4)
	Register(name, time.Hour, true, func() {
		select {
		case ran <- struct{}{}:
		default:
		}
	})
	t.Cleanup(func() { Unregister(name) })

	tasksMu.RLock()
	entry := tasks[name]
	tasksMu.RUnlock()

	done := make(chan struct{})
	go func() {
		defer close(done)
		runTask(entry)
	}()
	t.Cleanup(func() {
		Unregister(name)
		<-done
	})

	select {
	case <-ran:
	case <-time.After(500 * time.Millisecond):
		t.Fatalf("positive interval runOnStart task did not execute immediately")
	}
}

func TestUpdatePreservesLastValueUnderRapidUpdates(t *testing.T) {
	const name = "test_rapid_update_coalesce"
	var runs atomic.Int32
	Register(name, 15*time.Millisecond, false, func() {
		runs.Add(1)
	})
	t.Cleanup(func() { Unregister(name) })

	tasksMu.RLock()
	entry := tasks[name]
	tasksMu.RUnlock()

	done := make(chan struct{})
	go func() {
		defer close(done)
		runTask(entry)
	}()
	t.Cleanup(func() {
		Unregister(name)
		<-done
	})

	// 连续快速修改间隔，最后一次设置为 0（暂停），绝不能因为通道满而丢弃最终值。
	for i := 1; i <= 20; i++ {
		Update(name, time.Duration(10+i)*time.Millisecond)
	}
	Update(name, 0)

	if interval, ok := Interval(name); !ok || interval != 0 {
		t.Fatalf("Interval(%q) = (%v, %v), want (0, true)", name, interval, ok)
	}

	// 等待可能正在排队的回调落地，再确认后续不再触发。
	time.Sleep(40 * time.Millisecond)
	snapshot := runs.Load()
	time.Sleep(80 * time.Millisecond)
	if after := runs.Load(); after != snapshot {
		t.Fatalf("paused task kept ticking after rapid updates: before=%d after=%d", snapshot, after)
	}
}
