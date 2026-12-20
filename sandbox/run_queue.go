package sandbox

import (
	"context"
	"errors"
	"sync"
)

// Each task keeps its existing worker and resource budget. Contiguous commands
// for one assignment can execute in parallel. After another assignment queues,
// new arrivals cannot indefinitely postpone its turn. Never hold a backend
// lifecycle lock while waiting: revocation and timeouts have to make progress.
type runQueue struct {
	mu    sync.Mutex
	tasks map[string][]*runBatch
}

type runBatch struct {
	leaf, scope string
	users       int
	ready       chan struct{}
}

func (q *runQueue) acquire(ctx context.Context, id string, r ExecRequest) (func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !r.restrictRun {
		// Shared Docker exec and MCP still share an egress proxy. Do not
		// change its policy underneath either kind of active request.
		r.RunDir = ""
	}
	scope, err := egressPolicyFingerprint(r.ScopeDomains, r.ScopeCIDRs, r.AllowPublicEgress, r.DenyRules)
	if err != nil {
		return nil, err
	}
	scope = sha256Hex(scope)
	q.mu.Lock()
	if q.tasks == nil {
		q.tasks = make(map[string][]*runBatch)
	}
	batches := q.tasks[id]
	var batch *runBatch
	if len(batches) != 0 {
		batch = batches[len(batches)-1]
	}
	if batch == nil || batch.leaf != r.RunDir || batch.scope != scope {
		if len(batches) >= 1024 {
			q.mu.Unlock()
			return nil, errors.New("too many pending worker assignments")
		}
		batch = &runBatch{leaf: r.RunDir, scope: scope, ready: make(chan struct{})}
		if len(batches) == 0 {
			close(batch.ready)
		}
		q.tasks[id] = append(batches, batch)
	}
	batch.users++
	waiting := q.tasks[id][0] != batch
	q.mu.Unlock()

	release := sync.OnceFunc(func() {
		q.mu.Lock()
		defer q.mu.Unlock()
		batch.users--
		if batch.users > 0 {
			return
		}
		// Cancelled batches can be in the middle of the queue. Remove
		// them immediately without waking anyone behind the active one.
		pending := q.tasks[id]
		for i, current := range pending {
			if current != batch {
				continue
			}
			copy(pending[i:], pending[i+1:])
			pending[len(pending)-1] = nil
			pending = pending[:len(pending)-1]
			if len(pending) == 0 {
				delete(q.tasks, id)
			} else {
				q.tasks[id] = pending
				if i == 0 {
					close(pending[0].ready)
				}
			}
			return
		}
	})
	select {
	case <-ctx.Done():
	case <-batch.ready:
	}
	// Only this path knows that a strict call really queued behind
	// another assignment and never received a worker. A cancellation
	// after acquire returns remains a potentially started command.
	err = ctx.Err()
	if waiting && r.restrictRun {
		if call, ok := ctx.Value(strictQueueCallKey{}).(*policyCall); ok {
			err = call.leaveQueue(ctx)
		}
	}
	if err != nil {
		release()
		return nil, err
	}
	return release, nil
}
