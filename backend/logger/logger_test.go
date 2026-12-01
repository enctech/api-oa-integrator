package logger

import (
	"testing"
	"time"
)

// A full batch and a timed-out partial batch both leave the buffer empty.
func TestBatcherFlushes(t *testing.T) {
	b := &LogBatcher{batchSize: 3, flushDelay: 20 * time.Millisecond}
	pending := func() int { b.mu.Lock(); defer b.mu.Unlock(); return len(b.buffer) }
	waitEmpty := func(what string) {
		deadline := time.Now().Add(time.Second)
		for pending() != 0 {
			if time.Now().After(deadline) {
				t.Fatalf("%s: %d entries still buffered", what, pending())
			}
			time.Sleep(5 * time.Millisecond)
		}
	}

	for i := 0; i < 3; i++ {
		b.add(logEntry{message: "full"})
	}
	waitEmpty("full batch")

	b.add(logEntry{message: "partial"})
	waitEmpty("timer")
}
