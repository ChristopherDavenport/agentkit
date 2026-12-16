package agentkit_test

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/ChristopherDavenport/agentkit"
	"github.com/ChristopherDavenport/agentpolicy"
	"github.com/ChristopherDavenport/agentsession"
	"github.com/ChristopherDavenport/agentturn"
	"github.com/ChristopherDavenport/agentturn/session"
	"github.com/ChristopherDavenport/openresponses"
)

// recordedLoad runs a conversation that loads the big server's fetch,
// and returns its session and the tools of its last request.
func recordedLoad(t *testing.T, sessions agentsession.Store) (id string, tools []string) {
	t.Helper()
	w, m := web(), mail()
	w.instructions = "Fetch with care."
	model := &scriptModel{turns: []func(*openresponses.Emitter) error{
		callTurn(agentkit.ToolSearchTool, `{"query":"select:mcp__web__fetch"}`),
	}}
	kit := lazyKit(t, model, []*lazyServer{w, m}, agentkit.WithSession(sessions, agentsession.Header{CWD: t.TempDir()}))
	agent := agentturn.New(kit.Config())
	detach := kit.Attach(agent)
	if _, err := agent.Prompt(t.Context(), openresponses.UserText("load it")); err != nil {
		t.Fatal(err)
	}
	detach()
	id = kit.SessionID()
	if err := kit.Close(); err != nil {
		t.Fatal(err)
	}
	tools = requestToolNames(model.requests()[len(model.requests())-1])
	if !slices.Equal(tools, []string{"read", agentkit.ToolSearchTool, "mcp__web__fetch"}) {
		t.Fatalf("the first kit's last request offered %v", tools)
	}
	return id, tools
}

// Design test 6: New starts the servers of the loaded tools, so its
// instructions, LookupTool and the first request are as the conversation
// left them.
func TestAResumedConversationStartsItsServers(t *testing.T) {
	sessions := agentsession.NewMemoryStore()
	id, last := recordedLoad(t, sessions)

	w, m := web(), mail()
	w.instructions = "Fetch with care."
	model := &scriptModel{}
	kit := lazyKit(t, model, []*lazyServer{w, m}, agentkit.WithResumedSession(sessions, id))
	if w.dials.Load() != 1 || m.dials.Load() != 0 {
		t.Fatalf("New dialed %d and %d times, want the loaded tool's server alone", w.dials.Load(), m.dials.Load())
	}
	if _, ok := kit.LookupTool("mcp__web__fetch"); !ok {
		t.Error("LookupTool does not find the loaded tool before a run")
	}
	instructions := kit.Config().Instructions
	if !strings.Contains(instructions, "Fetch with care.") || strings.Contains(instructions, "- mcp__web (server") {
		t.Errorf("New's instructions:\n%s", instructions)
	}
	agent := agentturn.New(kit.Config(), kit.AgentOptions()...)
	defer kit.Attach(agent)()
	if _, err := agent.Prompt(t.Context(), openresponses.UserText("again")); err != nil {
		t.Fatal(err)
	}
	req := model.requests()[0]
	if got := requestToolNames(req); !slices.Equal(got, last) {
		t.Errorf("the resumed first request offers %v, want %v", got, last)
	}
	if req.Instructions != instructions {
		t.Errorf("the first request's instructions are not New's:\n%s\n---\n%s", req.Instructions, instructions)
	}
}

// Design tests 6 and 7: a server that does not start fails neither New
// nor the turns, which do not dial it again, and a fork of the
// conversation does not dial it either.
func TestAResumedConversationWhoseServerFails(t *testing.T) {
	sessions := agentsession.NewMemoryStore()
	id, _ := recordedLoad(t, sessions)

	w := web()
	w.failures.Store(1000)
	model := &scriptModel{turns: []func(*openresponses.Emitter) error{
		callTurn("read", `{}`),
		callTurn("fork", `{"input":"branch"}`),
	}}
	kit := lazyKit(t, model, []*lazyServer{w},
		agentkit.WithResumedSession(sessions, id),
		agentkit.WithForkAgent("fork", "Continue on a branch.", forkInput),
	)
	agent := agentturn.New(kit.Config(), kit.AgentOptions()...)
	defer kit.Attach(agent)()
	if _, err := agent.Prompt(t.Context(), openresponses.UserText("again")); err != nil {
		t.Fatal(err)
	}
	reqs := model.requests()
	if len(reqs) != 4 {
		t.Fatalf("%d requests, want 4", len(reqs))
	}
	for i, req := range reqs {
		if slices.Contains(requestToolNames(req), "mcp__web__fetch") {
			t.Errorf("request %d offers the failed server's tool", i+1)
		}
		if !strings.Contains(req.Instructions, "- mcp__web (server, not started)") {
			t.Errorf("request %d does not list the server:\n%s", i+1, req.Instructions)
		}
	}
	if w.dials.Load() != 1 {
		t.Errorf("%d dials, want New's alone", w.dials.Load())
	}
}

// Design test 7: a fork whose prefix loaded a tool holds it, with its
// server running for the whole kit.
func TestAForkHoldsADeferredServersTool(t *testing.T) {
	sessions := agentsession.NewMemoryStore()
	w := web()
	model := &scriptModel{turns: []func(*openresponses.Emitter) error{
		callTurn(agentkit.ToolSearchTool, `{"query":"select:mcp__web__fetch"}`),
		callTurn("fork", `{"input":"branch"}`),
	}}
	kit := lazyKit(t, model, []*lazyServer{w},
		agentkit.WithSession(sessions, agentsession.Header{CWD: t.TempDir()}),
		agentkit.WithForkAgent("fork", "Continue on a branch.", forkInput),
	)
	agent := agentturn.New(kit.Config())
	defer kit.Attach(agent)()
	if _, err := agent.Prompt(t.Context(), openresponses.UserText("go")); err != nil {
		t.Fatal(err)
	}
	reqs := model.requests()
	if len(reqs) != 4 {
		t.Fatalf("%d requests, want 4", len(reqs))
	}
	if !slices.Contains(requestToolNames(reqs[2]), "mcp__web__fetch") {
		t.Errorf("the fork is offered %v", requestToolNames(reqs[2]))
	}
	sameBeginning(t, reqs[1], reqs[2])
	if w.dials.Load() != 1 {
		t.Errorf("%d dials, want 1", w.dials.Load())
	}
}

// Design test 7: a conversation New did not open starts its servers with
// StartLoaded, and goes without their tools otherwise.
func TestAnAttachedConversationStartsItsServers(t *testing.T) {
	sessions := agentsession.NewMemoryStore()
	id, last := recordedLoad(t, sessions)

	w := web()
	model := &scriptModel{}
	kit := lazyKit(t, model, []*lazyServer{w})
	rec, _, err := session.Resume(t.Context(), sessions, id)
	if err != nil {
		t.Fatal(err)
	}
	ctx := agentkit.ContextWithRecorder(session.ContextWithSessionID(t.Context(), id), rec)
	prompt := func(ctx context.Context) []string {
		t.Helper()
		agent := agentturn.New(kit.Config())
		if _, err := agent.Prompt(ctx, openresponses.UserText("go on")); err != nil {
			t.Fatal(err)
		}
		reqs := model.requests()
		return requestToolNames(reqs[len(reqs)-1])
	}
	if got := prompt(ctx); slices.Contains(got, "mcp__web__fetch") || w.dials.Load() != 0 {
		t.Errorf("without StartLoaded: offered %v after %d dials", got, w.dials.Load())
	}
	kit.ToolSearch().StartLoaded(ctx)
	if w.dials.Load() != 1 {
		t.Fatalf("StartLoaded dialed %d times, want 1", w.dials.Load())
	}
	if got := prompt(ctx); !slices.Equal(got, last) {
		t.Errorf("with StartLoaded: offered %v, want %v", got, last)
	}
}

// Design test 7: a server a child starts changes nothing of what its
// parent is offered.
func TestAChildStartsAServer(t *testing.T) {
	m := mail()
	kit := lazyKit(t, stubModel{}, []*lazyServer{m})
	before := toolNames(kit.Config().ResolveTools(t.Context()))
	child := childContext(t, kit, "1")
	if _, err := load(child, kit, "select:mcp__mail"); err != nil {
		t.Fatal(err)
	}
	if got := toolNames(kit.Config().ResolveTools(child)); !slices.Equal(got, append(slices.Clone(before), "mcp__mail__send")) {
		t.Errorf("the child is offered %v", got)
	}
	if got := toolNames(kit.Config().ResolveTools(t.Context())); !slices.Equal(got, before) {
		t.Errorf("the parent is offered %v, want %v", got, before)
	}
}

// Design test 10: a policy deny bounds a resume's start too.
func TestAResumeStartsNoDeniedServer(t *testing.T) {
	for _, deny := range []string{"mcp__web", "mcp__web__*"} {
		sessions := agentsession.NewMemoryStore()
		id, _ := recordedLoad(t, sessions)
		w := web()
		lazyKit(t, stubModel{}, []*lazyServer{w},
			agentkit.WithResumedSession(sessions, id),
			agentkit.WithPolicy(agentpolicy.Policy{Default: agentpolicy.Allow(), Deny: []agentpolicy.Rule{{Tool: deny}}}, nil))
		if w.dials.Load() != 0 {
			t.Errorf("deny %s: New dialed the denied server", deny)
		}
	}
}
