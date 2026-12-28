package agentkit_test

import (
	"context"
	"strings"
	"sync"
	"testing"

	"github.com/ChristopherDavenport/agentkit"
	"github.com/ChristopherDavenport/agentmemory"
	"github.com/ChristopherDavenport/agentsession"
	"github.com/ChristopherDavenport/agentturn"
	"github.com/ChristopherDavenport/openresponses"
)

// partsInForce is the instruction parts in force in session id.
func partsInForce(t *testing.T, sessions agentsession.Store, id string) []agentkit.Part {
	t.Helper()
	s := openSession(t, sessions, id)
	c, err := agentsession.BuildContext(s.Path(s.Leaf()))
	if err != nil {
		t.Fatal(err)
	}
	return c.Settings.InstructionsParts
}

// startedChild is an agent of kit in a context of its own, which each
// prompt continues.
func startedChild(t *testing.T, kit *agentkit.Kit) (*agentturn.Agent, context.Context, string) {
	t.Helper()
	spawn := agentsession.NewSpawnID()
	ctx, err := kit.StartChild(t.Context(), spawn)
	if err != nil {
		t.Fatal(err)
	}
	agent := agentturn.New(kit.Config())
	t.Cleanup(kit.AttachChild(agent))
	return agent, ctx, agentsession.SpawnedSessionID(kit.Recorder().SessionID(), spawn)
}

// A recorder one kit opened records the runs of a kit built later, while
// the session goes on, with that kit's own parts and their trust.
func TestARequestIsRecordedWithThePartsOfTheKitThatRuns(t *testing.T) {
	sessions := agentsession.NewMemoryStore()
	mem := memStore(t, agentmemory.Entry{Scope: "pass", Name: "seen", Content: "seen it"})
	primary, err := agentkit.New(t.Context(),
		agentkit.WithModel(&scriptModel{}, "m"),
		agentkit.WithInstructions("Be the first."),
		agentkit.WithSession(sessions, agentsession.Header{}),
	)
	if err != nil {
		t.Fatal(err)
	}
	defer primary.Close()
	agent := agentturn.New(primary.Config())
	defer primary.Attach(agent)()
	if _, err := agent.Prompt(t.Context(), openresponses.UserText("hi")); err != nil {
		t.Fatal(err)
	}

	later, err := agentkit.New(t.Context(),
		agentkit.WithModel(&scriptModel{}, "m"),
		agentkit.WithInstructions("Be the second."),
		agentkit.WithMemory(mem, "pass"),
		agentkit.WithRecorder(primary.Recorder()),
	)
	if err != nil {
		t.Fatal(err)
	}
	defer later.Close()
	child, ctx, id := startedChild(t, later)
	if _, err := child.Prompt(ctx, openresponses.UserText("hi")); err != nil {
		t.Fatal(err)
	}
	parts := partsInForce(t, sessions, id)
	entry, ok := partByID(parts, "memory/pass/seen")
	if !ok || entry.Trust == nil || len(entry.Trust.Reads) == 0 {
		t.Fatalf("the later kit's request is recorded as %+v, want its parts, the memory entry labelled", parts)
	}
	if p, _ := partByID(parts, agentkit.PartProduct); p.Text != "Be the second." {
		t.Errorf("the prompt recorded is %q", p.Text)
	}
	if got := partsInForce(t, sessions, primary.SessionID()); len(got) != 1 || got[0].Text != "Be the first." {
		t.Errorf("the first kit's own parts are %+v", got)
	}
}

type contextName struct{}

// Two contexts of one kit that render different instructions at once are
// each recorded with their own parts: what one renders between another's
// render and its record does not cost the other its parts.
func TestConcurrentContextsAreRecordedWithTheirOwnParts(t *testing.T) {
	sessions := agentsession.NewMemoryStore()
	var both sync.WaitGroup
	both.Add(2)
	kit, err := agentkit.New(t.Context(),
		agentkit.WithModel(&scriptModel{}, "m"),
		agentkit.WithInstructions("Be brief."),
		agentkit.WithPart("who", "test", func(ctx context.Context) (agentkit.PartRender, error) {
			name, _ := ctx.Value(contextName{}).(string)
			return agentkit.PartRender{Text: "You are " + name + "."}, nil
		}),
		// Both have rendered before either is sent and recorded.
		agentkit.WithBeforeModelCall(func(context.Context, *openresponses.Request) error {
			both.Done()
			both.Wait()
			return nil
		}),
		agentkit.WithSession(sessions, agentsession.Header{}),
	)
	if err != nil {
		t.Fatal(err)
	}
	defer kit.Close()
	ids := map[string]string{}
	var runs sync.WaitGroup
	for _, name := range []string{"one", "two"} {
		agent, ctx, id := startedChild(t, kit)
		ids[name] = id
		runs.Add(1)
		go func() {
			defer runs.Done()
			if _, err := agent.Prompt(context.WithValue(ctx, contextName{}, name), openresponses.UserText("hi")); err != nil {
				t.Error(err)
			}
		}()
	}
	runs.Wait()
	for name, id := range ids {
		if p, ok := partByID(partsInForce(t, sessions, id), "who"); !ok || !strings.Contains(p.Text, name) {
			t.Errorf("context %s is recorded with the part %+v", name, p)
		}
	}
}
