package ble

import (
	"context"
	"errors"
	"log"
	"sync"
	"time"

	"github.com/godbus/dbus/v5"
	"golang.org/x/time/rate"
)

type frameKind int

const (
	orderedCommand frameKind = iota
	colorFrame
	brightnessFrame
)

type pendingWrite struct {
	kind    frameKind
	payload []byte
}

// Each GATT connection owns its queue. Ordered commands delimit animation segments.
type writeSession struct {
	mu     sync.Mutex
	space  *sync.Cond
	ready  chan struct{}
	queue  []pendingWrite
	limit  int
	closed bool
}

func newWriteSession(limit int) *writeSession {
	s := &writeSession{ready: make(chan struct{}, 1), limit: limit}
	s.space = sync.NewCond(&s.mu)
	return s
}

func (s *writeSession) enqueue(cmd pendingWrite) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for !s.closed {
		if cmd.kind != orderedCommand {
			for i := len(s.queue) - 1; i >= 0 && s.queue[i].kind != orderedCommand; i-- {
				if s.queue[i].kind == cmd.kind {
					s.queue[i] = cmd
					return
				}
			}
			// Reserve space for one fresh value of each frame kind after the last barrier.
			break
		}
		if len(s.queue) < s.limit {
			break
		}
		s.space.Wait()
	}
	if s.closed {
		return
	}
	s.queue = append(s.queue, cmd)
	select {
	case s.ready <- struct{}{}:
	default:
	}
}

func (s *writeSession) close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closed = true
	s.space.Broadcast()
}

func (s *writeSession) take(index int) pendingWrite {
	cmd := s.queue[index]
	s.queue = append(s.queue[:index], s.queue[index+1:]...)
	s.space.Broadcast()
	return cmd
}

func (s *writeSession) latestForRetry(cmd pendingWrite) pendingWrite {
	s.mu.Lock()
	defer s.mu.Unlock()
	if cmd.kind != orderedCommand {
		for i, next := range s.queue {
			if next.kind == orderedCommand {
				break
			}
			if next.kind == cmd.kind {
				return s.take(i)
			}
		}
	}
	return cmd
}

func bluezInProgress(err error) bool {
	const name = "org.bluez.Error.InProgress"
	var value dbus.Error
	var pointer *dbus.Error
	return errors.As(err, &value) && value.Name == name || errors.As(err, &pointer) && pointer.Name == name
}

func (s *writeSession) run(ctx context.Context, limiter *rate.Limiter, write func([]byte) (int, error)) error {
	defer s.close()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-s.ready:
		}
		for {
			s.mu.Lock()
			available := len(s.queue) > 0
			s.mu.Unlock()
			if !available {
				break
			}
			if limiter.Wait(ctx) != nil || ctx.Err() != nil {
				return nil
			}
			s.mu.Lock()
			cmd := s.take(0)
			s.mu.Unlock()
			_, err := write(cmd.payload)
			if bluezInProgress(err) {
				select {
				case <-ctx.Done():
					return nil
				case <-time.After(50 * time.Millisecond):
				}
				if limiter.Wait(ctx) != nil || ctx.Err() != nil {
					return nil
				}
				cmd = s.latestForRetry(cmd)
				_, err = write(cmd.payload)
				if bluezInProgress(err) {
					log.Printf("[BLE] Device still busy after one retry, skipping command %x", cmd.payload)
					continue
				}
			}
			if err != nil {
				return err
			}
		}
	}
}
