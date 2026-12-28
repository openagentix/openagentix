package registryctl

import (
	"context"
	"sync"
)

// Key names one unit of work: an item (a ToolServer or a ToolProfile) with its versions and the approvals that name them.
// Kind is api.ToolServerKind or api.ToolProfileKind, or api.RegistryApprovalKind for an approval that names no version kind
// (Name is then the approval's own name).
type Key struct {
	NS   string
	Kind string
	Name string
}

// queue holds the keys that wait for an evaluation, each at most once. Server items come before profile items, so a profile that
// pins a server version reads a result that is already new. A key that is added while it is being evaluated is evaluated again.
type queue struct {
	mu      sync.Mutex
	pending map[Key]struct{}
	order   [3][]Key // servers, profiles, stray approvals
	wake    chan struct{}
}

func newQueue() *queue {
	return &queue{pending: map[Key]struct{}{}, wake: make(chan struct{}, 1)}
}

func lane(k Key) int {
	switch k.Kind {
	case "ToolServer":
		return 0
	case "ToolProfile":
		return 1
	}
	return 2
}

func (q *queue) add(k Key) {
	q.mu.Lock()
	if _, ok := q.pending[k]; !ok {
		q.pending[k] = struct{}{}
		q.order[lane(k)] = append(q.order[lane(k)], k)
	}
	q.mu.Unlock()
	select {
	case q.wake <- struct{}{}:
	default:
	}
}

// poke wakes the worker without adding a key, so that it looks at the idle state again.
func (q *queue) poke() {
	select {
	case q.wake <- struct{}{}:
	default:
	}
}

func (q *queue) len() int {
	q.mu.Lock()
	defer q.mu.Unlock()
	return len(q.pending)
}

func (q *queue) tryPop() (Key, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	for i := range q.order {
		if len(q.order[i]) > 0 {
			k := q.order[i][0]
			q.order[i] = q.order[i][1:]
			delete(q.pending, k)
			return k, true
		}
	}
	return Key{}, false
}

// pop blocks for the next key. idle is called (without a lock) each time the queue is found empty, before it waits.
func (q *queue) pop(ctx context.Context, idle func()) (Key, bool) {
	for {
		if k, ok := q.tryPop(); ok {
			return k, true
		}
		if idle != nil {
			idle()
		}
		select {
		case <-ctx.Done():
			return Key{}, false
		case <-q.wake:
		}
	}
}
