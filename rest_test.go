package agentkit_test

import (
	"context"
	"errors"
	"testing"

	"github.com/ChristopherDavenport/agentkit"
	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agentturn"
	"github.com/ChristopherDavenport/openresponses"
)

// An input accepted by an idle agent is not at rest until the run it starts has
// ended. The run starts on a goroutine of the agent's, so a wait that does not
// count the input misses it now and then: a hundred of them, each answered.
func TestWaitForRestWaitsForAnAcceptedInput(t *testing.T) {
	kit, err := agentkit.New(t.Context(), agentkit.WithModel(&scriptModel{}, "m"))
	if err != nil {
		t.Fatal(err)
	}
	defer kit.Close()
	agent := agentturn.New(kit.Config(), kit.AgentOptions()...)
	defer kit.Attach(agent)()
	ctl, err := kit.Control(agent)
	if err != nil {
		t.Fatal(err)
	}
	if err := ctl.WaitForRest(t.Context()); err != nil {
		t.Fatalf("an agent given nothing: %v", err)
	}
	for i := range 100 {
		if _, err := ctl.Accept(t.Context(), openresponses.UserText("go")); err != nil {
			t.Fatal(err)
		}
		if err := ctl.WaitForRest(t.Context()); err != nil {
			t.Fatal(err)
		}
		if st := agent.State(); st.Running || len(st.Transcript) != 2*(i+1) {
			t.Fatalf("input %d: at rest with %d items, running %v; want the input and its answer", i, len(st.Transcript), st.Running)
		}
	}
	if _, err := ctl.Accept(t.Context()); !errors.Is(err, agentturn.ErrNoPrompt) {
		t.Errorf("an empty Accept: %v", err)
	}
	if err := ctl.WaitForRest(t.Context()); err != nil {
		t.Errorf("a refused input is still in hand: %v", err)
	}
}

// Its context ends the wait, with the input still in hand, and the next wait
// goes on from there.
func TestWaitForRestEndsWithItsContext(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	slow := agenttool.New("slow", "takes its time", func(context.Context, agenttool.NoArgs) (string, error) {
		close(started)
		<-release
		return "finished", nil
	})
	kit, err := agentkit.New(t.Context(), agentkit.WithTools(slow),
		agentkit.WithModel(&scriptModel{turns: []func(*openresponses.Emitter) error{callTurn("slow", `{}`)}}, "m"))
	if err != nil {
		t.Fatal(err)
	}
	defer kit.Close()
	agent := agentturn.New(kit.Config(), kit.AgentOptions()...)
	defer kit.Attach(agent)()
	ctl, err := kit.Control(agent)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ctl.Accept(t.Context(), openresponses.UserText("go")); err != nil {
		t.Fatal(err)
	}
	<-started
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := ctl.WaitForRest(ctx); !errors.Is(err, context.Canceled) {
		t.Errorf("with a call running: %v", err)
	}
	close(release)
	if err := ctl.WaitForRest(t.Context()); err != nil || agent.State().Running {
		t.Errorf("after it: %v, running %v", err, agent.State().Running)
	}
}
