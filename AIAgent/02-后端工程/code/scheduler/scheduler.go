// 练习用调度器：DAG、并发上限、取消传播、有界队列。不是生产编排器。
package scheduler

import (
	"context"
	"errors"
	"sync"
)

var (
	ErrSaturated = errors.New("queue saturated")
	ErrDep       = errors.New("dependency failed")
)

type Task struct {
	ID   string
	Deps []string
	Run  func(context.Context) error
}

type Scheduler struct {
	limit    int
	capacity int

	mu       sync.Mutex
	queued   []*Task
	running  int
	done     map[string]struct{}
	failed   map[string]error
	notify   chan struct{}
	ctx      context.Context
	cancel   context.CancelFunc
	wg     sync.WaitGroup
}

func New(parent context.Context, limit, capacity int) *Scheduler {
	if limit < 1 {
		limit = 1
	}
	if capacity < 1 {
		capacity = 1
	}
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithCancel(parent)
	s := &Scheduler{
		limit:    limit,
		capacity: capacity,
		done:     map[string]struct{}{},
		failed:   map[string]error{},
		notify:   make(chan struct{}, 1),
		ctx:      ctx,
		cancel:   cancel,
	}
	go s.dispatch()
	return s
}

func (s *Scheduler) Submit(t Task) error {
	s.mu.Lock()
	if len(s.queued)+s.running >= s.capacity {
		s.mu.Unlock()
		return ErrSaturated
	}
	cp := t
	s.queued = append(s.queued, &cp)
	s.mu.Unlock()
	s.kick()
	return nil
}

func (s *Scheduler) Stop() {
	s.cancel()
	s.kick()
	s.wg.Wait()
}

func (s *Scheduler) Finished() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.done)
}

func (s *Scheduler) kick() {
	select {
	case s.notify <- struct{}{}:
	default:
	}
}

func (s *Scheduler) dispatch() {
	for {
		s.mu.Lock()
		if s.ctx.Err() != nil {
			s.failRest(s.ctx.Err())
			s.mu.Unlock()
			return
		}
		s.sweepLocked()
		if s.running >= s.limit {
			s.mu.Unlock()
			s.wait()
			continue
		}
		task := s.popReadyLocked()
		if task == nil {
			s.mu.Unlock()
			s.wait()
			continue
		}
		s.running++
		s.wg.Add(1)
		s.mu.Unlock()
		go s.run(task)
	}
}

func (s *Scheduler) wait() {
	select {
	case <-s.ctx.Done():
	case <-s.notify:
	}
}

func (s *Scheduler) run(t *Task) {
	defer s.wg.Done()
	err := t.Run(s.ctx)
	s.mu.Lock()
	s.running--
	if err != nil {
		s.failed[t.ID] = err
	} else if s.ctx.Err() != nil {
		s.failed[t.ID] = s.ctx.Err()
	} else {
		s.done[t.ID] = struct{}{}
	}
	s.mu.Unlock()
	s.kick()
}

func (s *Scheduler) popReadyLocked() *Task {
	for i, t := range s.queued {
		if s.depsDoneLocked(t) {
			s.queued = append(s.queued[:i], s.queued[i+1:]...)
			return t
		}
	}
	return nil
}

func (s *Scheduler) depsDoneLocked(t *Task) bool {
	for _, dep := range t.Deps {
		if _, ok := s.done[dep]; !ok {
			return false
		}
	}
	return true
}

func (s *Scheduler) sweepLocked() {
	keep := make([]*Task, 0, len(s.queued))
	for _, t := range s.queued {
		if s.depFailedLocked(t) {
			s.failed[t.ID] = ErrDep
			continue
		}
		keep = append(keep, t)
	}
	s.queued = keep
}

func (s *Scheduler) depFailedLocked(t *Task) bool {
	for _, dep := range t.Deps {
		if _, ok := s.failed[dep]; ok {
			return true
		}
	}
	return false
}

func (s *Scheduler) failRest(err error) {
	for _, t := range s.queued {
		if _, ok := s.failed[t.ID]; !ok {
			s.failed[t.ID] = err
		}
	}
	s.queued = nil
}
