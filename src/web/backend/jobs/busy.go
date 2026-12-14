package jobs

import (
	"sync"
	"time"
)

var busyPoll = time.Second

// Busy marks names being worked on (a playlist's refresh, queued or running) so another job
// can wait for them. The zero value is ready to use.
type Busy struct {
	mu    sync.Mutex
	names map[string]int
}

// Hold marks name busy until the returned func is called.
func (b *Busy) Hold(name string) (release func()) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.names == nil {
		b.names = map[string]int{}
	}
	b.names[name]++
	return func() {
		b.mu.Lock()
		defer b.mu.Unlock()
		if b.names[name]--; b.names[name] <= 0 {
			delete(b.names, name)
		}
	}
}

// Wait waits until name isn't busy; false when it still is after max.
func (b *Busy) Wait(name string, max time.Duration) bool {
	for deadline := time.Now().Add(max); ; time.Sleep(busyPoll) {
		b.mu.Lock()
		busy := b.names[name] > 0
		b.mu.Unlock()
		if !busy {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
	}
}
