package agentkit

import (
	"context"
	"testing"
)

// An input taken and done with while the agent's tasks were waited for may have
// left one running, so they are waited for again.
func TestRestWaitsAgainForWhatAnInputLeft(t *testing.T) {
	var h inHand
	waits := 0
	if err := h.rest(t.Context(), func(context.Context) error {
		if waits++; waits == 1 {
			h.take()()
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if waits != 2 {
		t.Errorf("the tasks were waited for %d times, want 2", waits)
	}
}
