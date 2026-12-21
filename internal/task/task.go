package task

import (
	"sync"
	"time"

	"github.com/charmbracelet/log"
)

type taskEntry struct {
	name       string
	mu         sync.Mutex
	interval   time.Duration
	fn         func()
	runOnStart bool
	stopCh     chan struct{}
	notifyCh   chan struct{} // 缓冲容量为 1, 连续更新间隔时合并通知, 始终应用最后一次设置值。
	stopOnce   sync.Once
}

var (
	tasks   = make(map[string]*taskEntry)
	tasksMu sync.RWMutex
)

// Register 注册一个定时任务。
// interval == 0 表示暂停任务（包括跳过启动时的立即执行）；interval < 0 归一化为 0。
// runOnStart: 是否在启动且间隔大于 0 时立即执行一次。
func Register(name string, interval time.Duration, runOnStart bool, fn func()) {
	if interval < 0 {
		interval = 0
	}

	tasksMu.Lock()
	defer tasksMu.Unlock()

	if _, exists := tasks[name]; exists {
		log.Warnf("task %s already registered, skipping", name)
		return
	}

	tasks[name] = &taskEntry{
		name:       name,
		interval:   interval,
		fn:         fn,
		runOnStart: runOnStart,
		stopCh:     make(chan struct{}),
		notifyCh:   make(chan struct{}, 1),
	}
	log.Debugf("task %s registered with interval %v, runOnStart: %v", name, interval, runOnStart)
}

// Update 更新任务的执行间隔, 连续更新时保留最后一次设置值不丢弃。
// 当 interval 为 0 时暂停任务, 之后可再用正数间隔恢复, 任务本身保留。
func Update(name string, interval time.Duration) {
	if interval < 0 {
		interval = 0
	}
	tasksMu.RLock()
	entry, exists := tasks[name]
	tasksMu.RUnlock()
	if !exists {
		log.Warnf("task %s not found", name)
		return
	}

	entry.mu.Lock()
	entry.interval = interval
	entry.mu.Unlock()

	select {
	case entry.notifyCh <- struct{}{}:
	default:
	}
	if interval == 0 {
		log.Infof("task %s paused", name)
	} else {
		log.Infof("task %s interval updated to %v", name, interval)
	}
}

// Interval 返回指定任务当前生效的调度间隔，未注册时返回 0, false。
func Interval(name string) (time.Duration, bool) {
	tasksMu.RLock()
	entry, exists := tasks[name]
	tasksMu.RUnlock()
	if !exists {
		return 0, false
	}
	entry.mu.Lock()
	defer entry.mu.Unlock()
	return entry.interval, true
}

// Unregister 停止并移除指定任务，供测试隔离注册表与后台协程使用。
func Unregister(name string) {
	tasksMu.Lock()
	entry, exists := tasks[name]
	if exists {
		delete(tasks, name)
	}
	tasksMu.Unlock()
	if exists {
		entry.stopOnce.Do(func() {
			close(entry.stopCh)
		})
	}
}

// RUN 启动所有注册的任务
func RUN() {
	tasksMu.RLock()
	for _, entry := range tasks {
		go runTask(entry)
	}
	tasksMu.RUnlock()

	// 阻塞主协程
	select {}
}

func runTask(entry *taskEntry) {
	entry.mu.Lock()
	initialInterval := entry.interval
	entry.mu.Unlock()

	// 仅在间隔大于 0 时允许启动立即执行，间隔为 0 表示完全暂停。
	if entry.runOnStart && initialInterval > 0 {
		go entry.fn()
	}

	var ticker *time.Ticker
	var tick <-chan time.Time
	applyInterval := func(interval time.Duration) {
		if interval < 0 {
			interval = 0
		}
		if ticker != nil {
			ticker.Stop()
			ticker = nil
			tick = nil
		}
		if interval > 0 {
			ticker = time.NewTicker(interval)
			tick = ticker.C
		}
	}
	applyInterval(initialInterval)
	defer func() {
		if ticker != nil {
			ticker.Stop()
		}
	}()

	for {
		select {
		case <-tick:
			go entry.fn()
		case <-entry.notifyCh:
			entry.mu.Lock()
			latest := entry.interval
			entry.mu.Unlock()
			applyInterval(latest)
		case <-entry.stopCh:
			return
		}
	}
}
