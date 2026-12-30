package agentkit_test

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ChristopherDavenport/agentkit"
	"github.com/ChristopherDavenport/agentmemory"
	"github.com/ChristopherDavenport/agentpolicy"
	"github.com/ChristopherDavenport/agentsession"
	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agentturn"
	"github.com/ChristopherDavenport/agentturn/session"
	"github.com/ChristopherDavenport/openresponses"
)

// notACaller is a WithMemoryFilter that keeps the memory from a caller.
func notACaller(ctx context.Context) bool { return ctx.Value(callerKey{}) == nil }

func asCaller(ctx context.Context) context.Context {
	return context.WithValue(ctx, callerKey{}, true)
}

// noMemory fails when a request carries anything of the memory: the entry's
// text, in the instructions or in a note, a word on the block, or a tool.
func noMemory(t *testing.T, what string, req openresponses.Request, secrets ...string) {
	t.Helper()
	all, err := json.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range append(secrets, "Memory block", "# Memory") {
		if strings.Contains(string(all), s) || strings.Contains(req.Instructions, s) {
			t.Errorf("%s carries %q:\n%s", what, s, all)
		}
	}
	if tools := asJSON(t, req.Tools); strings.Contains(tools, "memory_") {
		t.Errorf("%s offers a memory tool: %s", what, tools)
	}
}

// Of two conversations one kit serves at once, over a store and over a
// memory server, the filtered one is sent nothing of the memory, and its
// call of a memory tool by name fails; the other has both.
func TestAMemoryFilterKeepsTheMemoryFromOneConversation(t *testing.T) {
	for name, over := range map[string]func(*testing.T, agentmemory.Store) []agentkit.Option{"store": overStore, "server": overServer} {
		t.Run(name, func(t *testing.T) {
			search := callTurn(agentmemory.SearchTool, `{"query":"vim"}`)
			model := &byPrompt{turns: map[string]func(*openresponses.Emitter) error{
				"from a caller": search, "from the person": search,
			}}
			store := memStore(t, agentmemory.Entry{Scope: "user", Name: "editor", Content: "uses vim"})
			kit, err := agentkit.New(t.Context(), append(over(t, store),
				agentkit.WithModel(model, "m"),
				agentkit.WithInstructions("Be brief."),
				agentkit.WithMemoryFilter(notACaller),
			)...)
			if err != nil {
				t.Fatal(err)
			}
			defer kit.Close()
			var wg sync.WaitGroup
			for prompt, ctx := range map[string]context.Context{
				"from a caller": asCaller(t.Context()), "from the person": t.Context(),
			} {
				wg.Go(func() {
					if _, err := agentturn.New(kit.Config()).Prompt(ctx, openresponses.UserText(prompt)); err != nil {
						t.Error(err)
					}
				})
			}
			wg.Wait()
			caller, person := model.requestsFor("from a caller"), model.requestsFor("from the person")
			if len(caller) != 2 || len(person) != 2 {
				t.Fatalf("requests: caller %d, person %d; want 2 each", len(caller), len(person))
			}
			for _, req := range caller {
				noMemory(t, "the caller's request", req, "uses vim")
				if !strings.Contains(req.Instructions, "Be brief.") {
					t.Errorf("the caller's instructions = %q", req.Instructions)
				}
			}
			if !strings.Contains(person[0].Instructions, "uses vim") || len(person[0].Tools) == 0 {
				t.Errorf("the person's request lacks the memory: %q", person[0].Instructions)
			}
			if out := asJSON(t, person[1].Input); !strings.Contains(out, "uses vim") {
				t.Errorf("the person's search found nothing: %s", out)
			}

			// A list a product fixed still holds the tool, which refuses.
			tool, ok := kit.LookupTool(agentmemory.SearchTool)
			if !ok {
				t.Fatal("no memory_search outside a run")
			}
			call := agenttool.Call{ID: "c", Args: json.RawMessage(`{"query":"vim"}`)}
			if res, err := tool.Execute(asCaller(t.Context()), call); err == nil {
				t.Errorf("the caller's call ran: %+v", res)
			}
			if _, err := tool.Execute(t.Context(), call); err != nil {
				t.Errorf("the person's call: %v", err)
			}
			// The list a run is offered, and its record holds, names none.
			for _, offered := range kit.Config().ToolProvider(asCaller(t.Context())) {
				t.Errorf("the caller is offered %s", offered.Name())
			}
		})
	}
}

// Under held instructions a filtered conversation keeps its instructions,
// without the memory, and is told nothing of another session's write.
func TestAFilteredConversationGetsNoMemoryNote(t *testing.T) {
	for _, mode := range heldModes {
		t.Run(mode.name, func(t *testing.T) {
			store := profileStore(t)
			model := &scriptModel{turns: []func(*openresponses.Emitter) error{
				func(e *openresponses.Emitter) error {
					if err := otherWrites(store, "profile", "prefers Go"); err != nil {
						return err
					}
					return callTurn("read", `{}`)(e)
				},
			}}
			reqs, got := heldRun(t, mode.r, newFakeClock(), store, model, nil,
				agentkit.WithMemoryFilter(func(ctx context.Context) bool { return agentturn.RunIDFromContext(ctx) == "" }))
			if len(reqs) != 2 {
				t.Fatalf("the model was sent %d requests, want 2", len(reqs))
			}
			for _, req := range reqs {
				noMemory(t, "the request", req, "prefers Python", "prefers Go")
			}
			if reqs[0].Instructions != reqs[1].Instructions || len(got) != 0 {
				t.Errorf("the held instructions changed, or %d notes were told", len(got))
			}
		})
	}
}

// A conversation that had the memory is resumed where it is kept: what its
// session last sent is not sent again, no note is told, and no manifest is
// recorded any more. Resumed once more it holds the instructions without it.
func TestAResumedConversationLosesAFilteredMemory(t *testing.T) {
	for _, r := range []agentkit.Refresh{agentkit.RefreshEachCall(), agentkit.RefreshNever(), agentkit.RefreshWhenCold(time.Hour)} {
		store := profileStore(t)
		sessions := agentsession.NewMemoryStore()
		var sent []openresponses.Request
		manifests := func(s *agentsession.Session) (n int) {
			for _, e := range s.Path(s.Leaf()) {
				if c, ok := e.(*agentsession.CustomEntry); ok && c.NS == agentmemory.ManifestNS {
					n++
				}
			}
			return n
		}
		var sid string
		var recorded []int
		for i, ctx := range []context.Context{t.Context(), asCaller(t.Context()), asCaller(t.Context())} {
			model := &scriptModel{}
			from := agentkit.WithSession(sessions, agentsession.Header{CWD: t.TempDir()})
			if i > 0 {
				from = agentkit.WithResumedSession(sessions, sid)
				if err := otherWrites(store, "profile", "prefers Go"); err != nil {
					t.Fatal(err)
				}
			}
			kit, err := agentkit.New(t.Context(),
				agentkit.WithModel(model, "test-model"), agentkit.WithInstructions("PRODUCT"),
				agentkit.WithTools(namedTool(t, "read")), agentkit.WithMemory(store, "user"),
				agentkit.WithInstructionRefresh(r), agentkit.WithMemoryFilter(notACaller), from)
			if err != nil {
				t.Fatal(err)
			}
			sid = kit.SessionID()
			agent := agentturn.New(kit.Config(), kit.AgentOptions()...)
			detach := kit.Attach(agent)
			if _, err := agent.Prompt(ctx, openresponses.UserText("go")); err != nil {
				t.Fatal(err)
			}
			recorded = append(recorded, manifests(kit.Session()))
			detach()
			_ = kit.Close()
			sent = append(sent, model.requests()...)
		}
		if len(sent) != 3 || !strings.Contains(sent[0].Instructions, "prefers Python") {
			t.Fatalf("%d requests, the first %q", len(sent), sent[0].Instructions)
		}
		for _, req := range sent[1:] {
			noMemory(t, "the resumed request", req, "prefers Python", "prefers Go")
		}
		if sent[1].Instructions != sent[2].Instructions {
			t.Errorf("the second resume changed the instructions:\n%q\n%q", sent[1].Instructions, sent[2].Instructions)
		}
		if recorded[0] != 1 || recorded[2] != 1 {
			t.Errorf("manifests recorded after each run: %v, want the first run's alone", recorded)
		}
	}
}

// A fork the memory is kept from does not begin with what its parent holds.
func TestAFilteredForkBeginsWithoutItsParentsMemory(t *testing.T) {
	for _, mode := range heldModes {
		t.Run(mode.name, func(t *testing.T) {
			store := profileStore(t)
			model := &scriptModel{turns: []func(*openresponses.Emitter) error{
				func(e *openresponses.Emitter) error {
					if err := otherWrites(store, "profile", "prefers Go"); err != nil {
						return err
					}
					return callTurn("fork", `{"input":"look into the other half"}`)(e)
				},
			}}
			var parent string
			kit, err := agentkit.New(t.Context(),
				agentkit.WithModel(model, "test-model"),
				agentkit.WithInstructions("Be brief."),
				agentkit.WithMemory(store, "user"),
				agentkit.WithPolicy(agentpolicy.Policy{Default: agentpolicy.Allow()}, nil),
				agentkit.WithSession(agentsession.NewMemoryStore(), agentsession.Header{CWD: t.TempDir()}),
				agentkit.WithForkAgent("fork", "Continue on a branch.", forkInput),
				agentkit.WithInstructionRefresh(mode.r),
				agentkit.WithClock(newFakeClock().now),
				agentkit.WithMemoryFilter(func(ctx context.Context) bool {
					sid := session.SessionIDFromContext(ctx)
					return sid == "" || sid == parent
				}),
			)
			if err != nil {
				t.Fatal(err)
			}
			defer kit.Close()
			parent = kit.SessionID()
			agent := agentturn.New(kit.Config())
			defer kit.Attach(agent)()
			if _, err := agent.Prompt(t.Context(), openresponses.UserText("go")); err != nil {
				t.Fatal(err)
			}
			reqs := model.requests()
			if len(reqs) != 3 {
				t.Fatalf("the model was sent %d requests, want 3", len(reqs))
			}
			noMemory(t, "the fork's request", reqs[1], "prefers Python", "prefers Go")
			if !strings.Contains(reqs[1].Instructions, "Be brief.") || !strings.Contains(reqs[2].Instructions, "prefers Python") {
				t.Errorf("the fork's instructions %q, its parent's after %q", reqs[1].Instructions, reqs[2].Instructions)
			}
		})
	}
}

// A composed child of a caller's conversation has none of the memory either,
// with its instructions as composed or rewritten by the product, though its
// own list names a memory tool; a person's child has it.
func TestAFilteredChildHasNoMemory(t *testing.T) {
	for _, r := range []agentkit.Refresh{agentkit.RefreshEachCall(), agentkit.RefreshNever()} {
		model := &scriptModel{}
		kit, err := agentkit.New(t.Context(),
			agentkit.WithModel(stubModel{}, "m"),
			agentkit.WithInstructions("Be the parent."),
			agentkit.WithMemory(profileStore(t), "user"),
			agentkit.WithInstructionRefresh(r),
			agentkit.WithMemoryFilter(notACaller),
		)
		if err != nil {
			t.Fatal(err)
		}
		defer kit.Close()
		tool, _ := kit.LookupTool(agentmemory.SearchTool)
		composed, err := kit.ChildConfig(agentturn.Config{
			Name: "explore", Instructions: "Explore.", Model: model, ModelName: "m", Tools: []agenttool.Tool{tool},
		}, agentkit.PartMemory)
		if err != nil {
			t.Fatal(err)
		}
		rewritten := composed
		rewritten.Instructions += "\n\nAnswer in French."
		for _, cfg := range []agentturn.Config{composed, rewritten} {
			for _, ctx := range []context.Context{t.Context(), asCaller(t.Context())} {
				if _, err := agentturn.New(cfg).Prompt(ctx, openresponses.UserText("go")); err != nil {
					t.Fatal(err)
				}
			}
		}
		reqs := model.requests()
		if len(reqs) != 4 {
			t.Fatalf("%d requests, want 4", len(reqs))
		}
		for i, req := range reqs {
			if !strings.Contains(req.Instructions, "Explore.") || (i > 1) != strings.Contains(req.Instructions, "Answer in French.") {
				t.Errorf("request %d lost the child's own words: %q", i, req.Instructions)
			}
			if i%2 == 1 {
				noMemory(t, "the caller's child's request", req, "prefers Python")
			} else if !strings.Contains(req.Instructions, "prefers Python") || len(req.Tools) != 1 {
				t.Errorf("the person's child's request %d lacks the memory: %q", i, req.Instructions)
			}
		}
	}
}

// A kit made for a caller, New's context one the filter refuses, holds
// nothing of the memory in its configuration, so the record of its runs does
// not either; a conversation the memory is for still has it.
func TestAKitMadeForACallerRecordsNoMemory(t *testing.T) {
	for name, over := range map[string]func(*testing.T, agentmemory.Store) []agentkit.Option{"store": overStore, "server": overServer} {
		for _, r := range []agentkit.Refresh{agentkit.RefreshEachCall(), agentkit.RefreshNever()} {
			model := &scriptModel{}
			store := memStore(t, agentmemory.Entry{Scope: "user", Name: "editor", Content: "uses vim"})
			kit, err := agentkit.New(asCaller(t.Context()), append(over(t, store),
				agentkit.WithModel(model, "m"),
				agentkit.WithInstructions("Be brief."),
				agentkit.WithInstructionRefresh(r),
				agentkit.WithMemoryFilter(notACaller),
				agentkit.WithSession(agentsession.NewMemoryStore(), agentsession.Header{CWD: t.TempDir()}),
			)...)
			if err != nil {
				t.Fatal(err)
			}
			defer kit.Close()
			noMemory(t, name+": the configuration", openresponses.Request{Instructions: kit.Config().Instructions}, "uses vim")
			agent := agentturn.New(kit.Config())
			defer kit.Attach(agent)()
			if _, err := agent.Prompt(asCaller(t.Context()), openresponses.UserText("go")); err != nil {
				t.Fatal(err)
			}
			for _, e := range kit.Session().Entries() {
				if data := asJSON(t, e); strings.Contains(data, "uses vim") || strings.Contains(data, "editor") {
					t.Errorf("%s: the caller's record holds the memory: %s", name, data)
				}
			}
			if _, err := agentturn.New(kit.Config()).Prompt(t.Context(), openresponses.UserText("go")); err != nil {
				t.Fatal(err)
			}
			if reqs := model.requests(); !strings.Contains(reqs[1].Instructions, "Be brief.") || !strings.Contains(reqs[1].Instructions, "uses vim") {
				t.Errorf("%s: the person's instructions = %q", name, reqs[1].Instructions)
			}
		}
	}
}
