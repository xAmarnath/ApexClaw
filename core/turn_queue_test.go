package core

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestTurnQueueFIFOAndClear(t *testing.T) {
	var q turnQueue
	if err := q.Acquire(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	entered := make(chan int, 3)
	finished := make(chan error, 3)
	release := make(chan struct{})
	for i := 1; i <= 3; i++ {
		queued := make(chan int, 1)
		go func(n int) {
			err := q.Acquire(context.Background(), func(p int) { queued <- p })
			if err == nil {
				entered <- n
				<-release
				q.Unlock()
			}
			finished <- err
		}(i)
		if p := <-queued; p != i {
			t.Fatalf("position %d != %d", p, i)
		}
	}
	q.Unlock()
	select {
	case n := <-entered:
		if n != 1 {
			t.Fatal(n)
		}
	case <-time.After(time.Second):
		t.Fatal("no handoff")
	}
	if n := q.Clear(); n != 2 {
		t.Fatal(n)
	}
	for i := 0; i < 2; i++ {
		if err := <-finished; !errors.Is(err, ErrQueueCleared) {
			t.Fatal(err)
		}
	}
	if active, pending := q.State(); !active || pending != 0 {
		t.Fatal(active, pending)
	}
	close(release)
	if err := <-finished; err != nil {
		t.Fatal(err)
	}
	if !q.TryLock() {
		t.Fatal("queue stuck")
	}
	q.Unlock()
}

func TestTurnQueueCancellationDuringHandoff(t *testing.T) {
	for i := 0; i < 100; i++ {
		var q turnQueue
		q.TryLock()
		ctx, cancel := context.WithCancel(context.Background())
		queued := make(chan struct{})
		done := make(chan error, 1)
		go func() {
			err := q.Acquire(ctx, func(int) { close(queued) })
			if err == nil {
				q.Unlock()
			}
			done <- err
		}()
		<-queued
		cancel()
		q.Unlock()
		<-done
		if !q.TryLock() {
			t.Fatal("canceled ticket stranded queue")
		}
		q.Unlock()
	}
}

func TestTurnQueueIndependentConversations(t *testing.T) {
	var a, b turnQueue
	a.TryLock()
	defer a.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := b.Acquire(ctx, nil); err != nil {
		t.Fatal(err)
	}
	b.Unlock()
}
