package scheduler

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestDAGRunsAfterDeps(t *testing.T) {
	s := New(context.Background(), 2, 8)
	defer s.Stop()
	var mu sync.Mutex
	var order []string
	mark := func(name string) {
		mu.Lock()
		order = append(order, name)
		mu.Unlock()
	}
	if err := s.Submit(Task{ID: "b", Deps: []string{"a"}, Run: func(context.Context) error {
		mark("b-start")
		return nil
	}}); err != nil {
		t.Fatal(err)
	}
	if err := s.Submit(Task{ID: "a", Run: func(context.Context) error {
		mark("a-start")
		mark("a-end")
		return nil
	}}); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, func() bool { return s.Finished() == 2 })
	mu.Lock()
	defer mu.Unlock()
	if len(order) < 3 || order[0] != "a-start" || order[1] != "a-end" || order[2] != "b-start" {
		t.Fatalf("order = %v", order)
	}
}

func TestConcurrencyCap(t *testing.T) {
	s := New(context.Background(), 2, 8)
	defer s.Stop()
	release := make(chan struct{})
	var n atomic.Int32
	var max atomic.Int32
	run := func(context.Context) error {
		cur := n.Add(1)
		for {
			old := max.Load()
			if cur <= old || max.CompareAndSwap(old, cur) {
				break
			}
		}
		<-release
		n.Add(-1)
		return nil
	}
	for i, id := range []string{"a", "b", "c", "d"} {
		if err := s.Submit(Task{ID: id, Run: run}); err != nil {
			t.Fatalf("submit %d: %v", i, err)
		}
	}
	waitUntil(t, func() bool { return n.Load() == 2 })
	time.Sleep(150 * time.Millisecond)
	if got := n.Load(); got != 2 {
		t.Fatalf("running = %d, want 2", got)
	}
	if got := max.Load(); got > 2 {
		t.Fatalf("max = %d", got)
	}
	close(release)
	waitUntil(t, func() bool { return s.Finished() == 4 })
}

func TestCancelPropagates(t *testing.T) {
	parent, cancel := context.WithCancel(context.Background())
	s := New(parent, 2, 8)
	entered := make(chan struct{})
	var child atomic.Bool
	if err := s.Submit(Task{ID: "parent", Run: func(ctx context.Context) error {
		close(entered)
		<-ctx.Done()
		return ctx.Err()
	}}); err != nil {
		t.Fatal(err)
	}
	<-entered
	if err := s.Submit(Task{ID: "child", Deps: []string{"parent"}, Run: func(context.Context) error {
		child.Store(true)
		return nil
	}}); err != nil {
		t.Fatal(err)
	}
	cancel()
	s.Stop()
	if child.Load() {
		t.Fatal("child ran after cancel")
	}
}

func TestBoundedQueueRejects(t *testing.T) {
	s := New(context.Background(), 1, 1)
	defer s.Stop()
	hold := make(chan struct{})
	if err := s.Submit(Task{ID: "hold", Run: func(context.Context) error {
		<-hold
		return nil
	}}); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, func() bool { return s.Finished()+s.runningCount() == 1 })
	done := make(chan error, 1)
	go func() {
		done <- s.Submit(Task{ID: "next", Run: func(context.Context) error { return nil }})
	}()
	select {
	case err := <-done:
		if !errors.Is(err, ErrSaturated) {
			t.Fatalf("err = %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("submit blocked")
	}
	close(hold)
}

func TestSchedulerRace(t *testing.T) {
	s := New(context.Background(), 4, 64)
	var wg sync.WaitGroup
	for i := 0; i < 32; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_ = s.Submit(Task{ID: fmt.Sprintf("t%d", i), Run: func(context.Context) error { return nil }})
		}(i)
	}
	wg.Wait()
	s.Stop()
}

func (s *Scheduler) runningCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.running
}

func waitUntil(t *testing.T, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if ok() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("timeout")
}
