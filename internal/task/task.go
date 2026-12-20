package task

import (
	"sync"
	"time"

	"github.com/charmbracelet/log"
)

type taskEntry struct {
	name       string
	interval   time.Duration
	fn         func()
	runOnStart bool
	ticker     *time.Ticker
	stopCh     chan struct{}
	updateCh   chan time.Duration
}

var (
	tasks   = make(map[string]*taskEntry)
	tasksMu sync.RWMutex
)

// Register 注册一个定时任务
// runOnStart: 是否在启动时立即执行一次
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
		updateCh:   make(chan time.Duration, 1),
	}
	log.Debugf("task %s registered with interval %v, runOnStart: %v", name, interval, runOnStart)
}

// Update 更新任务的执行间隔
// 当 interval 为 0 时暂停任务, 之后可再用正数间隔恢复, 任务本身保留
func Update(name string, interval time.Duration) {
	if interval < 0 {
		interval = 0
	}
	tasksMu.Lock()
	entry, exists := tasks[name]
	tasksMu.Unlock()
	if !exists {
		log.Warnf("task %s not found", name)
		return
	}

	select {
	case entry.updateCh <- interval:
		if interval == 0 {
			log.Infof("task %s paused", name)
		} else {
			log.Infof("task %s interval updated to %v", name, interval)
		}
	default:
		log.Warnf("task %s update channel full, skipping", name)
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
	// 根据配置决定是否在启动时立即执行
	if entry.runOnStart {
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
		entry.interval = interval
		if interval > 0 {
			ticker = time.NewTicker(interval)
			tick = ticker.C
		}
	}
	applyInterval(entry.interval)
	defer func() {
		if ticker != nil {
			ticker.Stop()
		}
	}()

	for {
		select {
		case <-tick:
			go entry.fn()
		case newInterval := <-entry.updateCh:
			applyInterval(newInterval)
		case <-entry.stopCh:
			return
		}
	}
}
