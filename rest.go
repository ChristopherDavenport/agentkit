package agentkit

import (
	"context"
	"sync"
)

// inHand counts the inputs a [Control] has taken and is not done with.
type inHand struct {
	mu    sync.Mutex
	n     int
	taken int           // how many it ever took
	none  chan struct{} // closed when n is back at 0, nil while it is 0
}

// take counts one more; the function it returns counts it done, once.
func (h *inHand) take() func() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.taken++
	if h.n++; h.none == nil {
		h.none = make(chan struct{})
	}
	return sync.OnceFunc(func() {
		h.mu.Lock()
		defer h.mu.Unlock()
		if h.n--; h.n == 0 {
			close(h.none)
			h.none = nil
		}
	})
}

// now is a channel closed when nothing is in hand, nil when nothing is, and how
// many inputs were ever taken.
func (h *inHand) now() (left <-chan struct{}, taken int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.none, h.taken
}

// rest waits until nothing is in hand and tasks, the wait for the agent's, has
// returned with nothing taken since it was called: an input taken and done with
// in between may have left a task running.
func (h *inHand) rest(ctx context.Context, tasks func(context.Context) error) error {
	for {
		left, taken := h.now()
		if left != nil {
			select {
			case <-left:
				continue
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		if err := tasks(ctx); err != nil {
			return err
		}
		if _, since := h.now(); since == taken {
			return nil
		}
	}
}

// WaitForRest blocks until the agent has done what it was given, or ctx is
// done: no input this Control took ([Control.Accept], [Control.Deliver],
// [Control.Prompt], [Control.Resume]) is in hand and the agent's tasks are at
// rest ([agentturn.Agent.WaitForTasks]), for a host that ends when its input
// does. WaitForTasks alone does not say this: an input accepted while no run is
// going starts one a moment later, and to WaitForTasks the agent is at rest
// until then.
//
// It counts an input from when its method was called, so a host that calls
// Resume on a goroutine of its own waits for that goroutine first. An input the
// agent leaves queued, as while a call waits for an answer, is not in hand, nor
// is a call that waits, so it returns and [Control.State] says what is pending.
// Watched sources do not count; see [agentturn.Agent.WaitForWatches].
func (c *Control) WaitForRest(ctx context.Context) error {
	return c.hand.rest(ctx, c.agent.WaitForTasks)
}
