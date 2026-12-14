package core

import (
	"context"
	"errors"
	"sync"
)

var ErrQueueCleared = errors.New("request removed from queue")

type turnTicket struct {
	ready   chan struct{}
	granted bool
	err     error
}

// A FIFO gate keeps one conversation's history and tools in order. Each
// conversation has its own gate, so independent conversations run concurrently.
type turnQueue struct {
	mu      sync.Mutex
	active  bool
	waiting []*turnTicket
}

func (q *turnQueue) Acquire(ctx context.Context, queued func(int)) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	q.mu.Lock()
	if !q.active {
		q.active = true
		q.mu.Unlock()
		return nil
	}
	t := &turnTicket{ready: make(chan struct{})}
	q.waiting = append(q.waiting, t)
	position := len(q.waiting)
	q.mu.Unlock()
	if queued != nil {
		queued(position)
	}
	select {
	case <-t.ready:
	case <-ctx.Done():
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	if err := ctx.Err(); err != nil {
		if t.granted {
			q.advanceLocked()
		} else {
			for i, w := range q.waiting {
				if w == t {
					q.waiting = append(q.waiting[:i], q.waiting[i+1:]...)
					break
				}
			}
		}
		return err
	}
	return t.err
}

func (q *turnQueue) advanceLocked() {
	if len(q.waiting) == 0 {
		q.active = false
		return
	}
	t := q.waiting[0]
	q.waiting[0] = nil
	q.waiting = q.waiting[1:]
	t.granted = true
	close(t.ready)
}
func (q *turnQueue) Unlock() { q.mu.Lock(); defer q.mu.Unlock(); q.advanceLocked() }
func (q *turnQueue) TryLock() bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.active {
		return false
	}
	q.active = true
	return true
}
func (q *turnQueue) State() (bool, int) {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.active, len(q.waiting)
}
func (q *turnQueue) Clear() int {
	q.mu.Lock()
	defer q.mu.Unlock()
	n := len(q.waiting)
	for _, t := range q.waiting {
		t.err = ErrQueueCleared
		close(t.ready)
	}
	q.waiting = nil
	return n
}
