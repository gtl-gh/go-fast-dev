package queue

import (
	"errors"
	"sync/atomic"
	"testing"

	"github.com/gtl-gh/go-fast-dev/core/storage"
)

func TestMemoryQueueDrainAndClosed(t *testing.T) {
	q := NewMemory(8)
	var processed atomic.Int32
	q.Register("t", func(storage.Messager) error {
		processed.Add(1)
		return nil
	})
	q.Run()

	for i := 0; i < 4; i++ {
		m := &Message{}
		m.SetStream("t")
		m.SetValues(map[string]any{"i": i})
		if err := q.Append(m); err != nil {
			t.Fatalf("Append %d failed: %v", i, err)
		}
	}
	q.Shutdown()
	if processed.Load() != 4 {
		t.Fatalf("expected 4 messages drained before Shutdown returned, got %d", processed.Load())
	}
	m := &Message{}
	m.SetStream("t")
	if err := q.Append(m); !errors.Is(err, storage.ErrQueueClosed) {
		t.Fatalf("expected ErrQueueClosed after Shutdown, got %v", err)
	}
}
