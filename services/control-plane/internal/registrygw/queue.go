package registrygw

import (
	"context"
	"sync"
	"time"

	"github.com/openagentix/openagentix/services/control-plane/internal/registryctl"
)

// kindGateway is the Kind of a key that names one gateway object by its name (a gateway whose annotations cannot be read and so belongs to no profile).
const kindGateway = "Gateway"

// queue holds the keys that wait for a pass, each at most once: the work is one pass for each profile item, however many events named it. A key that is added
// while it is being handled is handled again. A key can also wait for a time (the backoff after a failure), one timer for each key.
type queue struct {
	mu      sync.Mutex
	pending map[registryctl.Key]struct{}
	order   []registryctl.Key
	timers  map[registryctl.Key]*time.Timer
	wake    chan struct{}
}

func newQueue() *queue {
	return &queue{pending: map[registryctl.Key]struct{}{}, timers: map[registryctl.Key]*time.Timer{}, wake: make(chan struct{}, 1)}
}

func (q *queue) add(k registryctl.Key) {
	q.mu.Lock()
	if _, ok := q.pending[k]; !ok {
		q.pending[k] = struct{}{}
		q.order = append(q.order, k)
	}
	q.mu.Unlock()
	select {
	case q.wake <- struct{}{}:
	default:
	}
}

// addAfter queues k after d. A second call while a timer waits changes nothing.
func (q *queue) addAfter(k registryctl.Key, d time.Duration) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if _, ok := q.timers[k]; ok {
		return
	}
	q.timers[k] = time.AfterFunc(d, func() {
		q.mu.Lock()
		delete(q.timers, k)
		q.mu.Unlock()
		q.add(k)
	})
}

func (q *queue) stopTimers() {
	q.mu.Lock()
	defer q.mu.Unlock()
	for k, t := range q.timers {
		t.Stop()
		delete(q.timers, k)
	}
}

func (q *queue) len() int {
	q.mu.Lock()
	defer q.mu.Unlock()
	return len(q.pending)
}

func (q *queue) pop(ctx context.Context) (registryctl.Key, bool) {
	for {
		q.mu.Lock()
		if len(q.order) > 0 {
			k := q.order[0]
			q.order = q.order[1:]
			delete(q.pending, k)
			q.mu.Unlock()
			return k, true
		}
		q.mu.Unlock()
		select {
		case <-ctx.Done():
			return registryctl.Key{}, false
		case <-q.wake:
		}
	}
}
